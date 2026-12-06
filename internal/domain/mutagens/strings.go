package mutagens

import (
	"go/ast"
	"go/token"

	m "gooze.dev/pkg/gooze/internal/model"
	mgen "gooze.dev/pkg/gooze/pkg/mutagen"
	rpt "gooze.dev/pkg/gooze/pkg/report"
)

// stringPlaceholder is the text an empty string literal becomes.
const stringPlaceholder = `"gooze"`

// GenerateStringMutations replaces a string literal with "", and an empty one
// with "gooze". A function that builds a message, a key or a path can then
// return the wrong text, which a test that never compares it lets survive.
// The literals that must stay as they are (import paths, struct tags) are
// left to the build checks.
func GenerateStringMutations(n ast.Node, fset *token.FileSet, content []byte, source rpt.Source) []m.Mutation {
	lit, ok := n.(*ast.BasicLit)
	// Equivalent mutant: STRING is the last literal kind, so != is <.
	if !ok || lit.Kind != token.STRING { //gooze:ignore comparison
		return nil
	}

	start, ok := offsetForPos(fset, lit.Pos())
	if !ok {
		return nil
	}

	end, ok := offsetForPos(fset, lit.End())
	if !ok {
		return nil
	}

	replacement := `""`
	if lit.Value == `""` || lit.Value == "``" {
		replacement = stringPlaceholder
	}

	mutated := replaceRange(content, start, end, replacement)

	return []m.Mutation{{ID: mutationID(mutated), Source: source, Type: mgen.Strings, MutatedCode: mutated}}
}
