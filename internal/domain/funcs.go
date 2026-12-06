package domain

import (
	"context"
	"crypto/sha256"
	"fmt"
	"go/ast"
	"go/token"

	m "gooze.dev/pkg/gooze/internal/model"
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

// maxNamedSource is the largest source file FuncNames reads.
const maxNamedSource = 10 << 20

// FuncNames reads and parses source when it still has its report's hash:
// first at its short path from the working directory, since reports from CI
// name the CI's full paths, then at its full path. It reads only a regular
// file of at most maxNamedSource bytes, so a report can't point it at a pipe
// or a device.
func (mg *mutagen) FuncNames(ctx context.Context, source rpt.Source) (func(line int) string, bool) {
	if source.Origin == nil {
		return nil, false
	}

	for _, path := range []string{source.Origin.ShortPath, source.Origin.FullPath} {
		content := mg.readNamedSource(ctx, path)
		if content == nil || fmt.Sprintf("%x", sha256.Sum256(content)) != source.Origin.Hash {
			continue
		}

		fset := token.NewFileSet()

		file, err := mg.Parse(ctx, fset, path, content)
		if err != nil {
			return nil, false
		}

		return buildFuncIndex(file, fset).name, true
	}

	return nil, false
}

// readNamedSource reads path when it is a regular file small enough to name,
// or returns nil.
func (mg *mutagen) readNamedSource(ctx context.Context, path string) []byte {
	info, err := mg.FileInfo(ctx, m.Path(path))
	// Equivalent mutant: a file of exactly the cap is read either way.
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxNamedSource { //gooze:ignore comparison
		return nil
	}

	content, err := mg.ReadFile(ctx, m.Path(path))
	if err != nil {
		return nil
	}

	return content
}

// name returns the name of the function around line, Type.Name for a
// method, or "" outside any function.
//
// A file may declare several init or _ functions, so those are named with
// their line too, e.g. init:12.
func (ix funcIndex) name(line int) string {
	for _, span := range ix {
		if line < span.start || line > span.end {
			continue
		}

		name := span.names[len(span.names)-1]
		if name == "init" || name == "_" {
			return fmt.Sprintf("%s:%d", name, span.start)
		}

		return name
	}

	return ""
}
