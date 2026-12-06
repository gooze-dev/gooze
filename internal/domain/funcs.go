package domain

import (
	"context"
	"crypto/sha256"
	"fmt"
	"go/ast"
	"go/token"

	rpt "gooze.dev/pkg/gooze/pkg/report"
)

// funcSpan is the line range of one function declaration and the names a
// --run pattern can match it by.
type funcSpan struct {
	start, end int
	names      []string
}

// funcIndex locates the function declaration around a line.
type funcIndex []funcSpan

// buildFuncIndex lists the file's function declarations. A function is named
// "Name"; a method both "Name" and "Type.Name", whatever its receiver form.
func buildFuncIndex(file *ast.File, fset *token.FileSet) funcIndex {
	var index funcIndex

	for _, decl := range file.Decls {
		fd, ok := decl.(*ast.FuncDecl)
		if !ok {
			continue
		}

		names := []string{fd.Name.Name}
		if recv := receiverTypeName(fd); recv != "" {
			names = append(names, recv+"."+fd.Name.Name)
		}

		index = append(index, funcSpan{
			start: fset.Position(fd.Pos()).Line,
			end:   fset.Position(fd.End()).Line,
			names: names,
		})
	}

	return index
}

// receiverTypeName returns the receiver's type name without pointer or type
// parameters (Parser for *Parser, Gen for Gen[T]), or "" for a function.
func receiverTypeName(fd *ast.FuncDecl) string {
	// Equivalent: a list length is never negative.
	if fd.Recv == nil || len(fd.Recv.List) == 0 { //gooze:ignore comparison
		return ""
	}

	expr := fd.Recv.List[0].Type
	for {
		switch t := expr.(type) {
		case *ast.StarExpr:
			expr = t.X
		case *ast.IndexExpr:
			expr = t.X
		case *ast.IndexListExpr:
			expr = t.X
		case *ast.Ident:
			return t.Name
		default:
			return ""
		}
	}
}

// at returns the names of the function declared around line, or nil outside
// any function.
func (ix funcIndex) at(line int) []string {
	for _, span := range ix {
		if line >= span.start && line <= span.end {
			return span.names
		}
	}

	return nil
}

// FuncLocator names the functions of a source, for report view --stats.
type FuncLocator interface {
	// FuncNames returns the name of the function around a line of source,
	// "" outside any, or false when source is gone or changed since its
	// report.
	FuncNames(ctx context.Context, source rpt.Source) (func(line int) string, bool)
}

var _ FuncLocator = (*mutagen)(nil)

// FuncNames reads and parses source when it still has its report's hash.
func (mg *mutagen) FuncNames(ctx context.Context, source rpt.Source) (func(line int) string, bool) {
	if source.Origin == nil {
		return nil, false
	}

	content, fset, file, err := mg.loadSourceAST(ctx, source)
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(content)) != source.Origin.Hash {
		return nil, false
	}

	return buildFuncIndex(file, fset).name, true
}

// name returns the name of the function around line, Type.Name for a
// method, or "" outside any function.
func (ix funcIndex) name(line int) string {
	names := ix.at(line)
	// Equivalent mutant: a length is never negative.
	if len(names) == 0 { //gooze:ignore comparison
		return ""
	}

	return names[len(names)-1]
}
