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
	body := "s.mu.Lock()\ndefer s.mu.Unlock()\nn++\ns.rw.RLock()\nn--\ns.rw.RUnlock()\ns.other.Lock()\nx.Unlock()"

	assert.Equal(t, []string{
		"-s.mu.Lock(); defer s.mu.Unlock()", // both lines go
		"n--",                               // rw.RLock() and rw.RUnlock() go
	}, mutantsOf(t, GenerateConcurrencyMutations, body), "a lock and its unlock on the same receiver; other.Lock has none")
}

func TestGenerateConcurrencyMutations_Atomics(t *testing.T) {
	body := "atomic.AddInt64(&n, 2)\natomic.StoreUint32(&s.v, 7)\natomic.LoadInt64(&n)\natomic.AddInt64(p, 1)\nother.AddInt64(&n, 1)"

	assert.Equal(t, []string{"n += 2", "s.v = 7"}, mutantsOf(t, GenerateConcurrencyMutations, body),
		"Add and Store of an address; not Load, a pointer variable or another package")
}

func TestGenerateConcurrencyMutations_Channels(t *testing.T) {
	body := "c = make(chan int)\nc = make(chan int, 4)\nc = make(chan int, 0)\nm := make(map[int]int)\n_ = m"

	assert.Equal(t, []string{"c = make(chan int, 1)"}, mutantsOf(t, GenerateConcurrencyMutations, body),
		"an unbuffered channel made buffered; numbers changes a size; not a map")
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
	assert.Len(t, mutations, 5, "the Mutex pair, the RWMutex pair, two atomics, the unbuffered channel")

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
		"another receiver, after":     "s.a.Lock()\ns.b.Unlock()",
		"another receiver, before":    "s.b.Lock()\ns.a.Unlock()",
		"a read lock, a write unlock": "s.rw.RLock()\ns.rw.Unlock()",
		"a write lock, a read unlock": "s.rw.Lock()\ns.rw.RUnlock()",
		"a lock with an argument":     "s.mu.Lock(n)\ns.mu.Unlock()",
		"a function, not a method":    "Lock()\nUnlock()",
		"no unlock":                   "s.mu.Lock()\nn++",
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

func TestGenerateConcurrencyMutations_PairsThatMustStay(t *testing.T) {
	for name, body := range map[string]string{
		"an unlock in between":              "s.mu.Lock()\nif n > 0 {\ns.mu.Unlock()\nreturn\n}\nn++\ns.mu.Unlock()",
		"a read unlock later":               "s.mu.Lock()\ndefer s.mu.Unlock()\nif n > 0 {\ns.mu.RUnlock()\n}",
		"a read lock later":                 "s.mu.Lock()\ndefer s.mu.Unlock()\nif n > 0 {\ns.mu.RLock()\n}",
		"a lock later":                      "s.mu.Lock()\ndefer s.mu.Unlock()\nif n > 0 {\ns.mu.Lock()\n}",
		"a wait in between":                 "s.c.L.Lock()\nfor n > 0 {\ns.c.Wait()\n}\ns.c.L.Unlock()",
		"a mutex in a variable":             "var mu sync.Mutex\nmu.Lock()\nn++\nmu.Unlock()\n_ = &mu",
		"a deferred unlock, then an unlock": "s.mu.Lock()\ndefer s.mu.Unlock()\ns.mu.Unlock()\nn++\ns.mu.Lock()",
		"a local mutex used only there":     "var mu sync.Mutex\nmu.Lock()\nn++\nmu.Unlock()",
	} {
		assert.Empty(t, mutantsOf(t, GenerateConcurrencyMutations, body), name)
	}

	for name, body := range map[string]string{
		"another receiver in between": "s.mu.Lock()\ns.other.Lock()\nn++\ns.mu.Unlock()",
		"another receiver before it":  "s.mu.Lock()\ns.a.Lock()\nn++\ns.mu.Unlock()",
		"another call in between":     "s.mu.Lock()\nf()\ns.mu.Unlock()",
		"another method in between":   "s.mu.Lock()\ns.mu.String()\ns.mu.Unlock()",
	} {
		assert.Len(t, mutantsOf(t, GenerateConcurrencyMutations, body), 1, name)
	}
}

func TestGenerateConcurrencyMutations_Clauses(t *testing.T) {
	body := "switch n {\ncase 1:\ns.mu.Lock()\nn++\ns.mu.Unlock()\n}\nselect {\ncase <-c:\ns.mu.Lock()\ndefer s.mu.Unlock()\n}"

	assert.Len(t, mutantsOf(t, GenerateConcurrencyMutations, body), 2, "a pair in a case clause and in a select clause")
}
