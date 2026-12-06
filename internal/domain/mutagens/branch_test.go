package mutagens

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	mgen "gooze.dev/pkg/gooze/pkg/mutagen"
	rpt "gooze.dev/pkg/gooze/pkg/report"
)

func TestGenerateBranchMutations_IfStatement(t *testing.T) {
	source := `package main

func foo(x int) int {
	if x > 5 {
		return 10
	}
	return 0
}
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "test.go", source, 0)
	if err != nil {
		t.Fatalf("failed to parse source: %v", err)
	}

	src := rpt.Source{
		Origin: &rpt.File{FullPath: "test.go"},
	}

	mutations := inspectAll(GenerateBranchMutations, file, fset, []byte(source), src)

	if len(mutations) == 0 {
		t.Fatal("expected mutations, got none")
	}

	// Should generate mutations: 3 for condition (inverted, forced true, false) + 1 to remove if block
	expectedMin := 4
	if len(mutations) < expectedMin {
		t.Fatalf("expected at least %d mutations for if statement, got %d", expectedMin, len(mutations))
	}

	// Check mutation types
	for i, mutation := range mutations {
		if mutation.Type != mgen.Branch {
			t.Errorf("mutation %d: expected type MutationBranch, got %v", i, mutation.Type)
		}
		if len(mutation.ID) == 0 {
			t.Errorf("mutation %d: expected non-empty ID", i)
		}
		if len(mutation.MutatedCode) == 0 {
			t.Errorf("mutation %d: expected non-empty mutated code", i)
		}
	}

	// Check that mutations include expected variations
	foundInverted := false
	foundTrue := false
	foundFalse := false
	foundRemoved := false

	for _, mutation := range mutations {
		code := string(mutation.MutatedCode)
		if strings.Contains(code, "!(x > 5)") {
			foundInverted = true
		}
		if strings.Contains(code, "if true {") {
			foundTrue = true
		}
		if strings.Contains(code, "if false {") {
			foundFalse = true
		}
		// Check if the if block was removed (no "if x" but still has "return 0")
		if !strings.Contains(code, "if x") && !strings.Contains(code, "if true") &&
			!strings.Contains(code, "if false") && !strings.Contains(code, "!(x") &&
			strings.Contains(code, "return 0") {
			foundRemoved = true
		}
	}

	if !foundInverted {
		t.Error("expected mutation with inverted condition")
	}
	if !foundTrue {
		t.Error("expected mutation with forced true")
	}
	if !foundFalse {
		t.Error("expected mutation with forced false")
	}
	if !foundRemoved {
		t.Error("expected mutation with if block removed")
	}
}

func TestGenerateBranchMutations_ForLoop(t *testing.T) {
	source := `package main

func bar() {
	for i := 0; i < 10; i++ {
		println(i)
	}
}
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "test.go", source, 0)
	if err != nil {
		t.Fatalf("failed to parse source: %v", err)
	}

	src := rpt.Source{
		Origin: &rpt.File{FullPath: "test.go"},
	}

	mutations := inspectAll(GenerateBranchMutations, file, fset, []byte(source), src)

	if len(mutations) == 0 {
		t.Fatal("expected mutations for for loop, got none")
	}

	// The condition is inverted and forced false; forcing it true would
	// loop until the test times out.
	if len(mutations) != 2 {
		t.Fatalf("expected 2 mutations for for loop, got %d", len(mutations))
	}

	for i, mutation := range mutations {
		if mutation.Type != mgen.Branch {
			t.Errorf("mutation %d: expected type MutationBranch, got %v", i, mutation.Type)
		}
	}

	code0 := string(mutations[0].MutatedCode)
	if !strings.Contains(code0, "!(i < 10)") {
		t.Errorf("expected inverted condition in for loop mutation, got: %s", code0)
	}
}

func TestGenerateBranchMutations_MultipleConditions(t *testing.T) {
	source := `package main

func baz(a, b int) int {
	if a > 0 {
		if b < 10 {
			return a + b
		}
	}
	return 0
}
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "test.go", source, 0)
	if err != nil {
		t.Fatalf("failed to parse source: %v", err)
	}

	src := rpt.Source{
		Origin: &rpt.File{FullPath: "test.go"},
	}

	mutations := inspectAll(GenerateBranchMutations, file, fset, []byte(source), src)

	// Should generate 6 mutations: 3 for each if statement (inverted, true, false) + 1 removal each
	if len(mutations) != 8 {
		t.Fatalf("expected 8 mutations (2 if statements with nested structure), got %d", len(mutations))
	}

	for i, mutation := range mutations {
		if mutation.Type != mgen.Branch {
			t.Errorf("mutation %d: expected type MutationBranch, got %v", i, mutation.Type)
		}
	}
}

func TestGenerateBranchMutations_NoConditions(t *testing.T) {
	source := `package main

func simple() int {
	x := 5
	return x + 10
}
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "test.go", source, 0)
	if err != nil {
		t.Fatalf("failed to parse source: %v", err)
	}

	src := rpt.Source{
		Origin: &rpt.File{FullPath: "test.go"},
	}

	mutations := inspectAll(GenerateBranchMutations, file, fset, []byte(source), src)

	if len(mutations) != 0 {
		t.Fatalf("expected no mutations for code without conditionals, got %d", len(mutations))
	}
}

func TestGenerateBranchMutations_ComplexCondition(t *testing.T) {
	source := `package main

func complex(x, y int) bool {
	if x > 0 && y < 100 {
		return true
	}
	return false
}
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "test.go", source, 0)
	if err != nil {
		t.Fatalf("failed to parse source: %v", err)
	}

	src := rpt.Source{
		Origin: &rpt.File{FullPath: "test.go"},
	}

	mutations := inspectAll(GenerateBranchMutations, file, fset, []byte(source), src)

	if len(mutations) != 4 {
		t.Fatalf("expected 4 mutations for complex condition (3 condition + 1 removal), got %d", len(mutations))
	}

	code0 := string(mutations[0].MutatedCode)
	// Should wrap the entire complex condition in parentheses and negate
	if !strings.Contains(code0, "!(x > 0 && y < 100)") {
		t.Errorf("expected negated complex condition, got: %s", code0)
	}
}

func TestInvertCondition_PreservesFormatting(t *testing.T) {
	source := `package main

func test() {
	if true {
		println("test")
	}
}
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "test.go", source, 0)
	if err != nil {
		t.Fatalf("failed to parse source: %v", err)
	}

	var ifStmt *ast.IfStmt
	ast.Inspect(file, func(n ast.Node) bool {
		if stmt, ok := n.(*ast.IfStmt); ok {
			ifStmt = stmt
			return false
		}
		return true
	})

	if ifStmt == nil {
		t.Fatal("could not find if statement")
	}

	src := rpt.Source{
		Origin: &rpt.File{FullPath: "test.go"},
	}

	mutations := invertCondition(ifStmt.Cond, fset, []byte(source), src, "!", "true", "false")

	// Forcing true to true changes nothing, so it is not a mutation.
	if len(mutations) != 2 {
		t.Fatalf("expected 2 mutations, got %d", len(mutations))
	}

	// Verify each mutation is valid Go code
	for i, mutation := range mutations {
		_, err := parser.ParseFile(token.NewFileSet(), "mutated.go", mutation.MutatedCode, 0)
		if err != nil {
			t.Errorf("mutation %d produced invalid Go code: %v\n%s", i, err, string(mutation.MutatedCode))
		}
	}
}

func TestGenerateBranchMutations_IfElseStatement(t *testing.T) {
	source := `package main

func test(x int) int {
	if x > 0 {
		return 1
	} else {
		return -1
	}
}
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "test.go", source, 0)
	if err != nil {
		t.Fatalf("failed to parse source: %v", err)
	}

	src := rpt.Source{
		Origin: &rpt.File{FullPath: "test.go"},
	}

	mutations := inspectAll(GenerateBranchMutations, file, fset, []byte(source), src)

	// Should have: 3 condition mutations + 1 remove if block + 1 remove else block
	expectedMin := 5
	if len(mutations) < expectedMin {
		t.Fatalf("expected at least %d mutations for if-else, got %d", expectedMin, len(mutations))
	}

	foundRemovedIf := false
	foundRemovedElse := false

	for _, mutation := range mutations {
		code := string(mutation.MutatedCode)

		// Check for mutation that removes if block (keeps else)
		if !strings.Contains(code, "if x > 0") && strings.Contains(code, "return -1") && !strings.Contains(code, "return 1") {
			foundRemovedIf = true
		}

		// Check for mutation that removes else block (keeps if)
		if strings.Contains(code, "if") && strings.Contains(code, "return 1") && !strings.Contains(code, "else") && !strings.Contains(code, "return -1") {
			foundRemovedElse = true
		}
	}

	if !foundRemovedIf {
		t.Error("expected mutation with if block removed (keeping else)")
	}
	if !foundRemovedElse {
		t.Error("expected mutation with else block removed")
	}
}

func TestGenerateBranchMutations_ElseIfStatement(t *testing.T) {
	source := `package main

func test(x int) string {
	if x > 10 {
		return "high"
	} else if x > 0 {
		return "low"
	} else {
		return "negative"
	}
}
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "test.go", source, 0)
	if err != nil {
		t.Fatalf("failed to parse source: %v", err)
	}

	src := rpt.Source{
		Origin: &rpt.File{FullPath: "test.go"},
	}

	mutations := inspectAll(GenerateBranchMutations, file, fset, []byte(source), src)

	// Should have mutations for both if statements (outer and else if)
	if len(mutations) < 8 {
		t.Fatalf("expected at least 8 mutations for else-if chain, got %d", len(mutations))
	}

	// Verify all mutations are valid
	for i, mutation := range mutations {
		if mutation.Type != mgen.Branch {
			t.Errorf("mutation %d: expected type MutationBranch", i)
		}
	}
}

func TestGenerateBranchMutations_SwitchStatement(t *testing.T) {
	source := `package main

func test(x int) string {
	name := ""
	switch x {
	case 1:
		name = "one"
	case 2:
		name = "two"
	default:
		name = "other"
	}

	return name
}
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "test.go", source, 0)
	if err != nil {
		t.Fatalf("failed to parse source: %v", err)
	}

	src := rpt.Source{
		Origin: &rpt.File{FullPath: "test.go"},
	}

	mutations := inspectAll(GenerateBranchMutations, file, fset, []byte(source), src)

	// Should have mutations for each case body (3 cases)
	if len(mutations) < 3 {
		t.Fatalf("expected at least 3 mutations for switch statement, got %d", len(mutations))
	}

	foundRemovedCase := false
	for _, mutation := range mutations {
		code := string(mutation.MutatedCode)

		// Check that at least one case body was removed
		if strings.Contains(code, "case 1:") && !strings.Contains(code, `name = "one"`) {
			foundRemovedCase = true
		}
	}

	if !foundRemovedCase {
		t.Error("expected mutation with case body removed")
	}
}

func TestRemoveCaseBody_PreservesStructure(t *testing.T) {
	source := `package main

func test(x int) {
	switch x {
	case 1:
		println("one")
		println("first")
	case 2:
		println("two")
	}
}
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "test.go", source, 0)
	if err != nil {
		t.Fatalf("failed to parse source: %v", err)
	}

	src := rpt.Source{
		Origin: &rpt.File{FullPath: "test.go"},
	}

	mutations := inspectAll(GenerateBranchMutations, file, fset, []byte(source), src)

	if len(mutations) < 2 {
		t.Fatalf("expected at least 2 mutations, got %d", len(mutations))
	}

	// Verify mutations are syntactically valid
	for i, mutation := range mutations {
		_, err := parser.ParseFile(token.NewFileSet(), "mutated.go", mutation.MutatedCode, 0)
		if err != nil {
			t.Errorf("mutation %d produced invalid Go code: %v\n%s", i, err, string(mutation.MutatedCode))
		}
	}
}

func TestGenerateBranchMutations_NestedIf(t *testing.T) {
	source := `package main

func test(a, b int) int {
	if a > 0 {
		if b > 0 {
			return 1
		}
		return 2
	}
	return 3
}
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "test.go", source, 0)
	if err != nil {
		t.Fatalf("failed to parse source: %v", err)
	}

	src := rpt.Source{
		Origin: &rpt.File{FullPath: "test.go"},
	}

	mutations := inspectAll(GenerateBranchMutations, file, fset, []byte(source), src)

	// Should have mutations for both outer and inner if statements
	// Each if gets: 3 condition mutations + 1 remove if block
	expectedMin := 8
	if len(mutations) < expectedMin {
		t.Fatalf("expected at least %d mutations for nested ifs, got %d", expectedMin, len(mutations))
	}
}

func TestGenerateBranchMutations_EachMutantOnce(t *testing.T) {
	body := "if a > 0 {\nif b > 0 {\nn = 1\n}\n}"

	// Four mutants per if statement, each generated once though the inner
	// if is inside the outer one: removed, inverted, forced false and forced
	// true.
	assert.Equal(t, []string{
		"-if a > 0 {; if b > 0 {; n = 1; }; }", "-if b > 0 {; n = 1; }",
		"if !(a > 0) {", "if !(b > 0) {",
		"if false {", "if false {",
		"if true {", "if true {",
	}, mutantsOf(t, GenerateBranchMutations, body))
}

func TestGenerateBranchMutations_KeepsInitVariablesUsed(t *testing.T) {
	// ok is used by the condition only: forcing it would leave ok unused.
	assert.Equal(t, []string{
		"-if v, ok := m[a]; ok {; n = v; }",
		"if v, ok := m[a]; !(ok) {",
	}, mutantsOf(t, GenerateBranchMutations, "m := map[int]int{}\nif v, ok := m[a]; ok {\nn = v\n}"))

	// err is used by the body too, so the condition can be forced.
	assert.Equal(t, []string{
		"-if err := g(); err != nil {; _ = err; }",
		"if err := g(); !(err != nil) {",
		"if err := g(); false {",
		"if err := g(); true {",
	}, mutantsOf(t, GenerateBranchMutations, "g := func() error { return nil }\nif err := g(); err != nil {\n_ = err\n}"))

	// An upper-case name is checked too.
	assert.Equal(t, []string{
		"-if v, OK := m[a]; OK {; n = v; }",
		"if v, OK := m[a]; !(OK) {",
	}, mutantsOf(t, GenerateBranchMutations, "m := map[int]int{}\nif v, OK := m[a]; OK {\nn = v\n}"))

	// An init that assigns declares nothing, so the condition is forced.
	assert.Equal(t, []string{
		"-if a = b; a > 0 {; n = 1; }",
		"if a = b; !(a > 0) {",
		"if a = b; false {",
		"if a = b; true {",
	}, mutantsOf(t, GenerateBranchMutations, "if a = b; a > 0 {\nn = 1\n}"))
}

func TestGenerateBranchMutations_TypeSwitch(t *testing.T) {
	body := "var x any = n\nswitch v := x.(type) {\ncase int:\nn = v\ncase string:\ns = v\ndefault:\nn = 0\n}\nswitch x.(type) {\ncase bool:\nn = 1\n}"

	assert.Equal(t, []string{"-n = 1", "_ = v", "_ = v", "_ = v"}, mutantsOf(t, GenerateBranchMutations, body),
		"each clause's body, default too; v stays used")
	assertMutantsBuild(t, body)
}

func TestGenerateBranchMutations_Select(t *testing.T) {
	body := "select {\ncase v, ok := <-c:\nn = v\n_ = ok\ncase c <- 1:\nn = 2\ncase <-c:\nn = 3\ndefault:\nn = 4\n}"

	assert.Equal(t, []string{"-n = 2", "-n = 3", "-n = 4", "_ = v"}, mutantsOf(t, GenerateBranchMutations, body),
		"each clause's body, default too; v and ok stay used")
	assertMutantsBuild(t, body)
}

// assertMutantsBuild type-checks each branch mutant of body, the body of the
// function mutantsOf wraps it in.
func assertMutantsBuild(t *testing.T, body string) {
	t.Helper()

	code := "package p\n\nfunc f(a, b, n int, s string, c chan int) {\n" + body + "\n}\n"

	for _, mutation := range generateAll(t, GenerateBranchMutations, code) {
		fset := token.NewFileSet()

		file, err := parser.ParseFile(fset, "p.go", mutation.MutatedCode, 0)
		require.NoError(t, err)

		_, err = (&types.Config{}).Check("p", fset, []*ast.File{file}, nil)
		assert.NoError(t, err, string(mutation.MutatedCode))
	}
}

func TestGenerateBranchMutations_ClauseNames(t *testing.T) {
	body := "var x any = n\nswitch Val := x.(type) {\ncase int:\nn = Val\ncase bool:\n}\nselect {\ncase _, ok := <-c:\nb = 1\n_ = ok\ncase n = <-c:\nb = n\n}"

	assert.Equal(t, []string{"-b = 1", "-b = n", "_ = Val"}, mutantsOf(t, GenerateBranchMutations, body),
		"Val stays used, ok but not _, nothing that = only assigns; an empty clause has no mutant")
	assertMutantsBuild(t, body)
}

func TestGenerateBranchMutations_IfElseMutantsBuild(t *testing.T) {
	body := "if a > b {\nn = 1\n} else {\nn = 2\n}"

	assert.Equal(t, []string{
		"; n = 2; ", // the else block takes the if's place
		"if !(a > b) {",
		"if false {",
		"if true {",
		"}", // the else block goes
	}, mutantsOf(t, GenerateBranchMutations, body))
	assertMutantsBuild(t, body)
}

// assertCodeMutantsBuild type-checks each branch mutant of code, a file.
func assertCodeMutantsBuild(t *testing.T, code string) []string {
	t.Helper()

	var mutated []string

	for _, mutation := range generateAll(t, GenerateBranchMutations, code) {
		fset := token.NewFileSet()

		file, err := parser.ParseFile(fset, "p.go", mutation.MutatedCode, 0)
		require.NoError(t, err, string(mutation.MutatedCode))

		_, err = (&types.Config{}).Check("p", fset, []*ast.File{file}, nil)
		assert.NoError(t, err, string(mutation.MutatedCode))

		mutated = append(mutated, string(mutation.MutatedCode))
	}

	return mutated
}

func TestGenerateBranchMutations_ClausesThatMustStay(t *testing.T) {
	code := `package p

func Kind(x any) int {
	switch x.(type) {
	case int:
		return 1
	default:
		return 0
	}
}

func Recv(c chan int, done chan bool) (int, bool) {
	select {
	case v := <-c:
		return v, true
	case <-done:
		return 0, false
	}
}

func Drain(c chan int, done chan bool) int {
	n := 0
loop:
	for {
		select {
		case <-done:
			break loop
		case v := <-c:
			n += v
		}
	}

	return n
}

func Jump(x any) int {
	switch x.(type) {
	case int:
		goto end
	}

	return 1
end:
	return 0
}

func Else(a, b int) int {
	n := 0
	if a > b {
		n = 1
	} /* or else */ else {
		n = 2
	}

	return n
}
`

	mutated := assertCodeMutantsBuild(t, code)
	assert.NotEmpty(t, mutated, "the clauses that may go still do")
}

func TestTerminating(t *testing.T) {
	for stmt, want := range map[string]bool{
		"return":                          true,
		"goto end":                        true,
		"fallthrough":                     true,
		"break":                           false,
		"continue":                        false,
		"panic(1)":                        true,
		"f(1)":                            false,
		"x.panic(1)":                      false,
		"print(1)":                        false,
		"<-c":                             false,
		"x := 1":                          false,
		"{ return }":                      true,
		"{}":                              false,
		"{ return; f() }":                 false,
		"if a { return } else { return }": true,
		"if a { return }":                 false,
		"if a { f() } else { return }":    false,
		"if a { return } else { f() }":    false,
		"for {}":                          true,
		"for a {}":                        false,
		"l: return":                       true,
		"l: f()":                          false,
		"switch { case a: return; default: return }":              true,
		"switch { case a: return }":                               false,
		"switch { case a: f(); default: return }":                 false,
		"switch { default: return; case a: f() }":                 false,
		"switch x.(type) { case int: return; default: panic(1) }": true,
		"switch x.(type) { case int: return }":                    false,
		"select { case <-c: return }":                             true,
		"select { case <-c: f() }":                                false,
		"select {}":                                               true,
	} {
		file, err := parser.ParseFile(token.NewFileSet(), "p.go", "package p\nfunc f() {\n"+stmt+"\n}\n", 0)
		require.NoError(t, err, stmt)

		body := file.Decls[0].(*ast.FuncDecl).Body.List
		assert.Equal(t, want, terminating(body[0]), stmt)
	}
}

func TestJumpsOut(t *testing.T) {
	for body, want := range map[string]bool{
		"break":                      false,
		"break loop":                 true,
		"continue loop":              true,
		"goto end":                   true,
		"if a { break loop }":        true,
		"inner: for { break inner }": false,
		"f()":                        false,
	} {
		file, err := parser.ParseFile(token.NewFileSet(), "p.go", "package p\nfunc f() {\n"+body+"\n}\n", 0)
		require.NoError(t, err, body)

		assert.Equal(t, want, jumpsOut(file.Decls[0].(*ast.FuncDecl).Body.List), body)
	}
}
