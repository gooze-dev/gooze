package mutagens

import (
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	m "gooze.dev/pkg/gooze/internal/model"
	mgen "gooze.dev/pkg/gooze/pkg/mutagen"
	rpt "gooze.dev/pkg/gooze/pkg/report"
)

func TestGenerateComparisonMutations(t *testing.T) {
	tests := []struct {
		name          string
		code          string
		expectedCount int
		expectedType  mgen.Type
	}{
		{
			name:          "less than operator",
			code:          "package main\nfunc test() { x := 5 < 10 }",
			expectedCount: 5, // <, >, <=, >=, ==, != minus original <
			expectedType:  mgen.Comparison,
		},
		{
			name:          "greater than operator",
			code:          "package main\nfunc test() { x := 5 > 10 }",
			expectedCount: 5,
			expectedType:  mgen.Comparison,
		},
		{
			name:          "less than or equal operator",
			code:          "package main\nfunc test() { x := 5 <= 10 }",
			expectedCount: 5,
			expectedType:  mgen.Comparison,
		},
		{
			name:          "greater than or equal operator",
			code:          "package main\nfunc test() { x := 5 >= 10 }",
			expectedCount: 5,
			expectedType:  mgen.Comparison,
		},
		{
			name:          "equal operator",
			code:          "package main\nfunc test() { x := 5 == 10 }",
			expectedCount: 5,
			expectedType:  mgen.Comparison,
		},
		{
			name:          "not equal operator",
			code:          "package main\nfunc test() { x := 5 != 10 }",
			expectedCount: 5,
			expectedType:  mgen.Comparison,
		},
		{
			name:          "non-comparison operator",
			code:          "package main\nfunc test() { x := 5 + 10 }",
			expectedCount: 0,
			expectedType:  mgen.Comparison,
		},
		{
			name:          "multiple comparison operators",
			code:          "package main\nfunc test() { x := 5 < 10 && 20 > 15 }",
			expectedCount: 10, // 5 mutations for each operator
			expectedType:  mgen.Comparison,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, "test.go", tt.code, parser.AllErrors)
			if err != nil {
				t.Fatalf("Failed to parse code: %v", err)
			}

			content := []byte(tt.code)
			source := rpt.Source{
				Origin: &rpt.File{FullPath: "test.go"},
			}
			mutations := []m.Mutation{}

			// Traverse AST and collect mutations
			ast.Inspect(file, func(n ast.Node) bool {
				mutations = append(mutations, GenerateComparisonMutations(n, fset, content, source)...)
				return true
			})

			if len(mutations) != tt.expectedCount {
				t.Errorf("Expected %d mutations, got %d", tt.expectedCount, len(mutations))
			}

			for _, mut := range mutations {
				if mut.Type != tt.expectedType {
					t.Errorf("Expected mutation type %v, got %v", tt.expectedType, mut.Type)
				}
			}
		})
	}
}

func TestBuiltinArg(t *testing.T) {
	x := ast.NewIdent("x")

	tests := []struct {
		name string
		expr ast.Expr
		want ast.Expr
	}{
		{"not a call", ast.NewIdent("len"), nil},
		{"cap(x)", &ast.CallExpr{Fun: ast.NewIdent("cap"), Args: []ast.Expr{x}}, x},
		{"len(x)", &ast.CallExpr{Fun: ast.NewIdent("len"), Args: []ast.Expr{x}}, x},
		{"zero-arg len", &ast.CallExpr{Fun: ast.NewIdent("len")}, nil},
		{"zero-arg cap", &ast.CallExpr{Fun: ast.NewIdent("cap")}, nil},
		{"two-arg len", &ast.CallExpr{Fun: ast.NewIdent("len"), Args: []ast.Expr{x, ast.NewIdent("y")}}, nil},
		{"shadowed len", &ast.CallExpr{Fun: &ast.Ident{Name: "len", Obj: ast.NewObj(ast.Var, "len")}, Args: []ast.Expr{x}}, nil},
		{"shadowed cap", &ast.CallExpr{Fun: &ast.Ident{Name: "cap", Obj: ast.NewObj(ast.Var, "cap")}, Args: []ast.Expr{x}}, nil},
		{"selector call", &ast.CallExpr{Fun: &ast.SelectorExpr{X: ast.NewIdent("pkg"), Sel: ast.NewIdent("len")}, Args: []ast.Expr{x}}, nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := builtinArg(tt.expr, "len", "cap"); got != tt.want {
				t.Errorf("builtinArg(%s) = %v, want %v", tt.name, got, tt.want)
			}
		})
	}
}

func TestIsComparisonOp(t *testing.T) {
	tests := []struct {
		name     string
		op       token.Token
		expected bool
	}{
		{"less than", token.LSS, true},
		{"greater than", token.GTR, true},
		{"less than or equal", token.LEQ, true},
		{"greater than or equal", token.GEQ, true},
		{"equal", token.EQL, true},
		{"not equal", token.NEQ, true},
		{"addition", token.ADD, false},
		{"subtraction", token.SUB, false},
		{"logical and", token.LAND, false},
		{"logical or", token.LOR, false},
		{"define, above every comparison", token.DEFINE, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := isComparisonOp(tt.op)
			if result != tt.expected {
				t.Errorf("isComparisonOp(%v) = %v, expected %v", tt.op, result, tt.expected)
			}
		})
	}
}

func TestGetComparisonAlternatives(t *testing.T) {
	tests := []struct {
		name             string
		original         token.Token
		expectedCount    int
		shouldNotInclude token.Token
	}{
		{"less than", token.LSS, 5, token.LSS},
		{"greater than", token.GTR, 5, token.GTR},
		{"less than or equal", token.LEQ, 5, token.LEQ},
		{"greater than or equal", token.GEQ, 5, token.GEQ},
		{"equal", token.EQL, 5, token.EQL},
		{"not equal", token.NEQ, 5, token.NEQ},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			alternatives := getComparisonAlternatives(tt.original)

			if len(alternatives) != tt.expectedCount {
				t.Errorf("Expected %d alternatives, got %d", tt.expectedCount, len(alternatives))
			}

			for _, alt := range alternatives {
				if alt == tt.shouldNotInclude {
					t.Errorf("Alternatives should not include original operator %v", tt.original)
				}
			}
		})
	}
}

func TestGenerateComparisonMutations_SkipsEquivalentMutantsAgainstTypeBounds(t *testing.T) {
	tests := []struct {
		name    string
		x, op   string
		y       string
		bound   Orderings
		skipped string // the equivalent mutant; "" keeps all five
	}{
		// Less impossible (minimum on right or maximum on left).
		{name: "== min", x: "v", op: "==", y: "math.MinInt64", bound: Less, skipped: "v <= math.MinInt64"},
		{name: "!= min", x: "v", op: "!=", y: "math.MinInt64", bound: Less, skipped: "v > math.MinInt64"},
		{name: "> min", x: "v", op: ">", y: "math.MinInt64", bound: Less, skipped: "v != math.MinInt64"},
		{name: "<= min", x: "v", op: "<=", y: "math.MinInt64", bound: Less, skipped: "v == math.MinInt64"},
		{name: "< min", x: "v", op: "<", y: "math.MinInt64", bound: Less},
		// Greater impossible (minimum on left or maximum on right).
		{name: "== max", x: "v", op: "==", y: "math.MaxInt64", bound: Greater, skipped: "v >= math.MaxInt64"},
		{name: "!= max", x: "v", op: "!=", y: "math.MaxInt64", bound: Greater, skipped: "v < math.MaxInt64"},
		{name: "< max", x: "v", op: "<", y: "math.MaxInt64", bound: Greater, skipped: "v != math.MaxInt64"},
		{name: ">= max", x: "v", op: ">=", y: "math.MaxInt64", bound: Greater, skipped: "v == math.MaxInt64"},
		{name: "> max", x: "v", op: ">", y: "math.MaxInt64", bound: Greater},
		// No bound known.
		{name: "no bound", x: "v", op: "==", y: "math.MinInt32"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			expr := tt.x + " " + tt.op + " " + tt.y
			src := "package p\n\nimport \"math\"\n\nfunc f(v int64) bool {\n\treturn " + expr + "\n}\n"

			fset := token.NewFileSet()

			file, err := parser.ParseFile(fset, "p.go", src, 0)
			if err != nil {
				t.Fatal(err)
			}

			facts := Facts{Index: NewFileIndex(file), TypeBounds: map[[2]int]Orderings{}}
			if tt.bound != 0 {
				start := strings.Index(src, expr)
				facts.TypeBounds[[2]int{start, start + len(expr)}] = tt.bound
			}

			var mutations []m.Mutation

			ast.Inspect(file, func(n ast.Node) bool {
				mutations = append(mutations, GenerateComparisonMutationsWith(n, fset, []byte(src), rpt.Source{}, facts)...)
				return true
			})

			want := 5
			if tt.skipped != "" {
				want = 4
			}

			if len(mutations) != want {
				t.Fatalf("%s: got %d mutants, want %d", expr, len(mutations), want)
			}

			for _, mutation := range mutations {
				if tt.skipped != "" && strings.Contains(string(mutation.MutatedCode), "return "+tt.skipped+"\n") {
					t.Fatalf("%s: equivalent mutant %q was generated", expr, tt.skipped)
				}
			}
		})
	}
}

func TestGenerateComparisonMutations_TypedFactsAuthoritativeForLenAndNonNegative(t *testing.T) {
	const src = `package p

func f(s []int, u int) bool {
	for i := 0; i < len(s); i++ {
	}
	n := count()
	n++
	return len(s) > 0 && u > 0 && n > 0
}
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "p.go", src, 0)
	require.NoError(t, err)

	spanOf := func(sub string) [2]int {
		i := strings.Index(src, sub)
		require.GreaterOrEqual(t, i, 0, sub)

		return [2]int{i, i + len(sub)}
	}

	firstLen := spanOf("len(s)")
	secondLenStart := strings.LastIndex(src, "len(s)")
	secondLen := [2]int{secondLenStart, secondLenStart + len("len(s)")}

	// ShadowedLenCap marks len(s) as shadowed in another file, so no equivalent
	// mutants are skipped for it.
	shadowedFacts := Facts{
		Index:          NewFileIndex(file),
		ShadowedLenCap: map[[2]int]bool{firstLen: true, secondLen: true},
	}

	var shadowed []string
	ast.Inspect(file, func(n ast.Node) bool {
		for _, mut := range GenerateComparisonMutationsWith(n, fset, []byte(src), rpt.Source{}, shadowedFacts) {
			shadowed = append(shadowed, string(mut.MutatedCode))
		}

		return true
	})
	assert.True(t, slices.ContainsFunc(shadowed, func(s string) bool { return strings.Contains(s, "i != len(s)") }))
	assert.True(t, slices.ContainsFunc(shadowed, func(s string) bool { return strings.Contains(s, "len(s) != 0") }))

	// Without ShadowedLenCap, len(s) is built-in and NonNegative covers u and count().
	uStart := strings.Index(src, "u > 0")
	typedFacts := Facts{
		Index: NewFileIndex(file),
		NonNegative: map[[2]int]bool{
			spanOf("count()"):    true,
			{uStart, uStart + 1}: true,
		},
	}

	var typed []string
	ast.Inspect(file, func(n ast.Node) bool {
		for _, mut := range GenerateComparisonMutationsWith(n, fset, []byte(src), rpt.Source{}, typedFacts) {
			typed = append(typed, string(mut.MutatedCode))
		}

		return true
	})
	assert.False(t, slices.ContainsFunc(typed, func(s string) bool { return strings.Contains(s, "i != len(s)") }))
	assert.False(t, slices.ContainsFunc(typed, func(s string) bool { return strings.Contains(s, "len(s) != 0") }))
	assert.False(t, slices.ContainsFunc(typed, func(s string) bool { return strings.Contains(s, "u != 0") }))
	assert.False(t, slices.ContainsFunc(typed, func(s string) bool { return strings.Contains(s, "n != 0") }))
}

// rangeKeyMutants returns the conditions the comparison mutants of body turn
// its if statements into, sorted. The ranges over the expressions named in
// indexed get Facts that say so, as type information would.
func rangeKeyMutants(t *testing.T, body string, indexed ...string) []string {
	t.Helper()

	code := "package main\n\nfunc f(xs []int, m map[int]int, ys []int) {\n" + body + "\n}\n"
	fset := token.NewFileSet()

	file, err := parser.ParseFile(fset, "test.go", code, parser.AllErrors)
	require.NoError(t, err)

	facts := Facts{Indexed: map[[2]int]bool{}, Index: NewFileIndex(file)}

	ast.Inspect(file, func(n ast.Node) bool {
		if r, ok := n.(*ast.RangeStmt); ok {
			start, end := fset.Position(r.X.Pos()).Offset, fset.Position(r.X.End()).Offset
			if slices.Contains(indexed, code[start:end]) {
				facts.Indexed[[2]int{start, end}] = true
			}
		}

		return true
	})

	var conditions []string

	ast.Inspect(file, func(n ast.Node) bool {
		for _, mutation := range GenerateComparisonMutationsWith(n, fset, []byte(code), rpt.Source{}, facts) {
			for line := range strings.Lines(string(mutation.MutatedCode)) {
				if cond, ok := strings.CutPrefix(strings.TrimSpace(line), "if "); ok && !strings.Contains(code, line) {
					conditions = append(conditions, strings.TrimSuffix(cond, " {}"))
				}
			}
		}

		return true
	})

	slices.Sort(conditions)

	return conditions
}

func TestGenerateComparisonMutations_RangeKeys(t *testing.T) {
	cases := map[string]struct {
		body    string
		indexed []string
		has     []string // mutants that must be generated
		hasNot  []string // equivalent mutants that must not be
	}{
		"key of a slice is never negative": {
			body: "for i := range xs {\nif i == 0 {}\n}", indexed: []string{"xs"},
			has: []string{"i != 0", "i < 0", "i > 0", "i >= 0"}, hasNot: []string{"i <= 0"},
		},
		"key with a value": {
			body: "for i, x := range xs {\nif i > 0 {}\n_ = x\n}", indexed: []string{"xs"},
			has: []string{"i < 0", "i <= 0", "i == 0", "i >= 0"}, hasNot: []string{"i != 0"},
		},
		"key of an integer": {
			body: "for i := range 10 {\nif i == 0 {}\n}", indexed: []string{"10"},
			hasNot: []string{"i <= 0"},
		},
		"without type information": {
			body: "for i := range xs {\nif i == 0 {}\n}",
			has:  []string{"i <= 0"},
		},
		"key of a map can be negative": {
			body: "for k := range m {\nif k == 0 {}\n}", indexed: []string{"xs"},
			has: []string{"k <= 0"},
		},
		"the value is not the key": {
			body: "for _, v := range xs {\nif v == 0 {}\n}", indexed: []string{"xs"},
			has: []string{"v <= 0"},
		},
		"a key the loop writes": {
			body: "for i := range xs {\ni--\nif i == 0 {}\n}", indexed: []string{"xs"},
			has: []string{"i <= 0"},
		},
		"key below len minus one": {
			body: "for i := range xs {\nif i < len(xs)-1 {}\n}", indexed: []string{"xs"},
			has: []string{"i <= len(xs)-1", "i == len(xs)-1", "i > len(xs)-1", "i >= len(xs)-1"}, hasNot: []string{"i != len(xs)-1"},
		},
		"key at len minus one": {
			body: "for i := range xs {\nif i == len(xs)-1 {}\n}", indexed: []string{"xs"},
			hasNot: []string{"i >= len(xs)-1"},
		},
		"len minus one on the left": {
			body: "for i := range xs {\nif len(xs)-1 > i {}\n}", indexed: []string{"xs"},
			hasNot: []string{"len(xs)-1 != i"},
		},
		"cap minus one can be past the last key": {
			body: "for i := range xs {\nif i < cap(xs)-1 {}\n}", indexed: []string{"xs"},
			has: []string{"i != cap(xs)-1"},
		},
		"len of another slice": {
			body: "for i := range xs {\nif i < len(ys)-1 {}\n}", indexed: []string{"xs", "ys"},
			has: []string{"i != len(ys)-1"},
		},
		"a slice the loop grows": {
			body: "for i := range xs {\nxs = append(xs, 1)\nif i < len(xs)-1 {}\n}", indexed: []string{"xs"},
			has: []string{"i != len(xs)-1"},
		},
		"a value named before the key": {
			body: "for i, a := range xs {\nif a == 0 {}\n_ = i\n}", indexed: []string{"xs"},
			has: []string{"a <= 0"},
		},
		"a key a later range assigns": {
			body: "for i := range xs {\nfor i = range ys {}\nif i == 0 {}\n}", indexed: []string{"xs", "ys"},
			has: []string{"i <= 0"},
		},
		"a key a later range assigns as its value": {
			body: "for i := range xs {\nfor _, i = range ys {}\nif i == 0 {}\n}", indexed: []string{"xs", "ys"},
			has: []string{"i <= 0"},
		},
		"len bound of a range over a literal": {
			body: "for i := range 10 {\nif i < len(xs)-1 {}\n}", indexed: []string{"10"},
			has: []string{"i != len(xs)-1"},
		},
		"len bound of a package-level slice": {
			body: "for i := range other {\nif i < len(other)-1 {}\n}", indexed: []string{"other"},
			has: []string{"i != len(other)-1"},
		},
		"len plus one": {
			body: "for i := range xs {\nif i < len(xs)+1 {}\n}", indexed: []string{"xs"},
			has: []string{"i != len(xs)+1"},
		},
		"len divided": {
			body: "for i := range xs {\nif i < len(xs)/1 {}\n}", indexed: []string{"xs"},
			has: []string{"i != len(xs)/1"},
		},
		"len minus two": {
			body: "for i := range xs {\nif i < len(xs)-2 {}\n}", indexed: []string{"xs"},
			has: []string{"i != len(xs)-2"},
		},
		"len itself": {
			body: "for i := range xs {\nif i < len(xs) {}\n}", indexed: []string{"xs"},
			has: []string{"i != len(xs)"},
		},
		"another builtin": {
			body: "for i := range xs {\nif i < min(xs)-1 {}\n}", indexed: []string{"xs"},
			has: []string{"i != min(xs)-1"},
		},
		"shadowed len with zero arguments": {
			body: "for i := range xs {\nif i < len()-1 {}\n}", indexed: []string{"xs"},
			has: []string{"i != len()-1"},
		},
		"shadowed len with two arguments": {
			body: "for i := range xs {\nif i < len(xs, ys)-1 {}\n}", indexed: []string{"xs"},
			has: []string{"i != len(xs, ys)-1"},
		},
		"locally shadowed len with zero arguments": {
			body: "len := func() int { return 5 }\nfor i := range xs {\nif i < len()-1 {}\n}", indexed: []string{"xs"},
			has: []string{"i != len()-1"},
		},
		"nested keys": {
			body: "for i := range xs {\nfor j := range ys {\nif i == 0 && j == 0 {}\n}\n}", indexed: []string{"xs", "ys"},
			hasNot: []string{"i <= 0 && j == 0", "i == 0 && j <= 0"},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := rangeKeyMutants(t, tc.body, tc.indexed...)

			for _, want := range tc.has {
				assert.Contains(t, got, want)
			}

			for _, unwanted := range tc.hasNot {
				assert.NotContains(t, got, unwanted)
			}
		})
	}
}

func TestSufficientComparisons(t *testing.T) {
	for _, tc := range []struct {
		op         token.Token
		impossible Orderings
		want       []token.Token
	}{
		{token.LSS, 0, []token.Token{token.LEQ, token.NEQ}},
		{token.GTR, 0, []token.Token{token.GEQ, token.NEQ}},
		{token.LEQ, 0, []token.Token{token.LSS, token.EQL}},
		{token.GEQ, 0, []token.Token{token.GTR, token.EQL}},
		{token.EQL, 0, []token.Token{token.LEQ, token.GEQ}},
		{token.NEQ, 0, []token.Token{token.LSS, token.GTR}},
		// len(x) != 0: nothing is below 0, so > behaves as != and the other
		// replacements are told apart on equal and greater alone.
		{token.NEQ, Less, []token.Token{token.LSS, token.GEQ}},
		// i < n in a counting loop: i never passes n.
		{token.LSS, Greater, []token.Token{token.GTR, token.LEQ}},
		// < and != both differ on equal alone, >= and == on less alone: the
		// first of each is kept.
		{token.LEQ, Greater, []token.Token{token.LSS, token.GEQ}},
	} {
		got := SufficientComparisons(tc.op, getComparisonAlternatives(tc.op), tc.impossible)
		assert.Equal(t, tc.want, got, "%s without %03b", tc.op, tc.impossible)
	}

	// Operands without an order: only == and != build.
	assert.Equal(t, []token.Token{token.NEQ}, SufficientComparisons(token.EQL, []token.Token{token.NEQ}, 0))
}

// TestSufficientComparisons_SubsumeTheRest proves, for every operator and
// every impossible ordering, that a test telling a kept replacement from the
// original also tells apart each one left out: on the orderings that can
// occur, every left-out replacement differs wherever some kept one does.
func TestSufficientComparisons_SubsumeTheRest(t *testing.T) {
	for _, op := range []token.Token{token.LSS, token.GTR, token.LEQ, token.GEQ, token.EQL, token.NEQ} {
		for _, impossible := range []Orderings{0, Less, Equal, Greater} {
			kept := SufficientComparisons(op, getComparisonAlternatives(op), impossible)
			require.NotEmpty(t, kept, "%s without %03b", op, impossible)

			for _, alt := range getComparisonAlternatives(op) {
				d := Differs(op, alt) &^ impossible
				if slices.Contains(kept, alt) || d == 0 {
					continue
				}

				assert.True(t, slices.ContainsFunc(kept, func(k token.Token) bool {
					return (Differs(op, k)&^impossible)&^d == 0
				}), "%s -> %s (differs on %03b) is subsumed by none of %v", op, alt, d, kept)
			}
		}
	}
}
