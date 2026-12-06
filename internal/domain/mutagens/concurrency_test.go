package mutagens

import (
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGenerateConcurrencyMutations_LockPairs(t *testing.T) {
	body := "mu.Lock()\ndefer mu.Unlock()\nn++\nrw.RLock()\nn--\nrw.RUnlock()\nother.Lock()\nmu.Unlock()"

	assert.Equal(t, []string{
		"-mu.Lock(); defer mu.Unlock()", // both lines go
		"n--",                           // rw.RLock() and rw.RUnlock() go
		"rw.Lock(); n--; rw.Unlock()",
	}, mutantsOf(t, GenerateConcurrencyMutations, body), "a lock and its unlock on the same receiver; other.Lock has none")
}

func TestGenerateConcurrencyMutations_Atomics(t *testing.T) {
	body := "atomic.AddInt64(&n, 2)\natomic.StoreUint32(&s.v, 7)\natomic.LoadInt64(&n)\natomic.AddInt64(p, 1)\nother.AddInt64(&n, 1)"

	assert.Equal(t, []string{"n += 2", "s.v = 7"}, mutantsOf(t, GenerateConcurrencyMutations, body),
		"Add and Store of an address; not Load, a pointer variable or another package")
}

func TestGenerateConcurrencyMutations_Channels(t *testing.T) {
	body := "c = make(chan int)\nc = make(chan int, 4)\nc = make(chan int, 0)\nm := make(map[int]int)\n_ = m"

	assert.Equal(t, []string{"c = make(chan int)", "c = make(chan int, 1)"}, mutantsOf(t, GenerateConcurrencyMutations, body),
		"buffered and back; a size of 0 is unbuffered already; not a map")
}

// concurrencySrc uses locks, atomics and channels as real code does.
const concurrencySrc = `package p

import (
	"sync"
	"sync/atomic"
)

type counter struct {
	mu sync.Mutex
	rw sync.RWMutex
	n  int64
	v  uint32
}

func (c *counter) Inc() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	atomic.AddInt64(&c.n, 1)
	atomic.StoreUint32(&c.v, 2)

	return c.n
}

func (c *counter) Read() uint32 {
	c.rw.RLock()
	v := c.v
	c.rw.RUnlock()

	return v
}

func Pipe() (chan int, chan int) {
	return make(chan int), make(chan int, 3)
}
`

func TestGenerateConcurrencyMutations_MutantsBuild(t *testing.T) {
	mutations := generateAll(t, GenerateConcurrencyMutations, concurrencySrc)
	assert.Len(t, mutations, 7, "the Mutex pair, the RWMutex pair twice, two atomics, two channels")

	for _, mutation := range mutations {
		fset := token.NewFileSet()

		file, err := parser.ParseFile(fset, "p.go", mutation.MutatedCode, 0)
		require.NoError(t, err)

		_, err = (&types.Config{Importer: importer.ForCompiler(fset, "source", nil)}).Check("p", fset, []*ast.File{file}, nil)
		assert.NoError(t, err, string(mutation.MutatedCode))
	}
}

func TestGenerateConcurrencyMutations_NotLockPairs(t *testing.T) {
	for name, body := range map[string]string{
		"another receiver, after":     "a.Lock()\nb.Unlock()",
		"another receiver, before":    "b.Lock()\na.Unlock()",
		"a read lock, a write unlock": "rw.RLock()\nrw.Unlock()",
		"a write lock, a read unlock": "rw.Lock()\nrw.RUnlock()",
		"a lock with an argument":     "mu.Lock(n)\nmu.Unlock()",
		"a function, not a method":    "Lock()\nUnlock()",
		"no unlock":                   "mu.Lock()\nn++",
	} {
		assert.Empty(t, mutantsOf(t, GenerateConcurrencyMutations, body), name)
	}
}

func TestGenerateConcurrencyMutations_NotAtomics(t *testing.T) {
	for name, body := range map[string]string{
		"one argument":        "atomic.AddInt64(&n)",
		"three arguments":     "atomic.AddInt64(&n, 1, 2)",
		"a negated argument":  "atomic.AddInt64(-n, 1)",
		"a received argument": "atomic.AddInt64(<-c, 1)",
		"a receive":           "<-c",
		"a function of two":   "copy(a, b)",
		"a function":          "close(c)",
		"a package before":    "abc.AddInt64(&n, 1)",
		"a package after":     "zed.AddInt64(&n, 1)",
		"a method of a value": "x.y.AddInt64(&n, 1)",
	} {
		assert.Empty(t, mutantsOf(t, GenerateConcurrencyMutations, body), name)
	}
}

func TestGenerateConcurrencyMutations_NotChannels(t *testing.T) {
	for name, body := range map[string]string{
		"a function before make": "c = abc(chan int)",
		"a function after make":  "c = zed(chan int)",
		"no argument":            "c = make()",
		"another call":           "f()",
		"a method":               "c = x.make(chan int)",
	} {
		assert.Empty(t, mutantsOf(t, GenerateConcurrencyMutations, body), name)
	}
}
