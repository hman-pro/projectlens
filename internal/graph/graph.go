// Package graph builds call graphs from type-checked Go packages and extracts
// dependency edges using SSA and CHA analysis.
package graph

import (
	"context"
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"os"
	"strings"

	"github.com/hman-pro/projectlens/internal/parser"

	"golang.org/x/tools/go/callgraph"
	"golang.org/x/tools/go/callgraph/cha"
	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/ssa"
	"golang.org/x/tools/go/ssa/ssautil"
)

// Edge represents a dependency relationship between two symbols.
type Edge struct {
	SourceName    string // declared identifier, e.g. "Bar"
	SourceRecv    string // receiver as parser.ReceiverString writes it; "" for functions and types
	SourcePackage string // e.g., "example.com/test/pkg/foo"
	SourceFile    string // absolute path of the declaring file
	TargetName    string
	TargetRecv    string
	TargetPackage string
	TargetFile    string
	EdgeType      string // "calls", "implements", "imports"
}

// BuildResult holds the edges extracted from call graph analysis.
type BuildResult struct {
	Edges []Edge
}

// Build loads Go packages from dir matching the given patterns, builds an SSA
// program, runs CHA call graph analysis, and extracts dependency edges.
func Build(ctx context.Context, dir string, patterns []string) (*BuildResult, error) {
	if _, err := os.Stat(dir); err != nil {
		return nil, fmt.Errorf("graph: directory %q: %w", dir, err)
	}

	fset := token.NewFileSet()
	cfg := &packages.Config{
		Mode: packages.NeedName |
			packages.NeedFiles |
			packages.NeedSyntax |
			packages.NeedTypes |
			packages.NeedTypesInfo |
			packages.NeedImports |
			packages.NeedDeps |
			packages.NeedModule,
		Context: ctx,
		Dir:     dir,
		Fset:    fset,
	}

	pkgs, err := packages.Load(cfg, patterns...)
	if err != nil {
		return nil, fmt.Errorf("graph: loading packages: %w", err)
	}

	// Check for package-level errors.
	for _, pkg := range pkgs {
		for _, e := range pkg.Errors {
			return nil, fmt.Errorf("graph: package %s: %s", pkg.PkgPath, e)
		}
	}

	// Determine the module path for filtering.
	modulePath := ""
	for _, pkg := range pkgs {
		if pkg.Module != nil {
			modulePath = pkg.Module.Path
			break
		}
	}
	if modulePath == "" {
		// No module found — return empty result.
		return &BuildResult{}, nil
	}

	result := &BuildResult{}

	// Build SSA program.
	prog, ssaPkgs := ssautil.AllPackages(pkgs, ssa.InstantiateGenerics)
	prog.Build()

	// Run CHA call graph analysis.
	cg := cha.CallGraph(prog)

	// Extract "calls" edges from the call graph.
	extractCallEdges(cg, modulePath, fset, result)

	// Extract "implements" edges from type info.
	_ = ssaPkgs // SSA packages used above; types come from go/packages.
	extractImplementsEdges(pkgs, modulePath, fset, result)

	// Extract "imports" edges from package imports.
	extractImportEdges(pkgs, modulePath, result)

	return result, nil
}

// extractCallEdges walks the CHA call graph and extracts "calls" edges.
func extractCallEdges(cg *callgraph.Graph, modulePath string, fset *token.FileSet, result *BuildResult) {
	for fn, node := range cg.Nodes {
		if fn == nil {
			continue
		}

		callerPkg := originOf(fn).Package()
		if callerPkg == nil || !isInModule(callerPkg.Pkg.Path(), modulePath) {
			continue
		}

		// Skip init functions, closures, wrappers and other synthetics.
		if isInitFunc(fn.Name()) {
			continue
		}
		callerName, callerRecv, callerFile, ok := declOf(fn, fset)
		if !ok {
			continue
		}

		for _, edge := range node.Out {
			calleeFn := edge.Callee.Func
			if calleeFn == nil {
				continue
			}

			calleePkg := originOf(calleeFn).Package()
			if calleePkg == nil || !isInModule(calleePkg.Pkg.Path(), modulePath) {
				continue
			}

			if isInitFunc(calleeFn.Name()) {
				continue
			}
			calleeName, calleeRecv, calleeFile, ok := declOf(calleeFn, fset)
			if !ok {
				continue
			}

			e := Edge{
				SourceName:    callerName,
				SourceRecv:    callerRecv,
				SourcePackage: callerPkg.Pkg.Path(),
				SourceFile:    callerFile,
				TargetName:    calleeName,
				TargetRecv:    calleeRecv,
				TargetPackage: calleePkg.Pkg.Path(),
				TargetFile:    calleeFile,
				EdgeType:      "calls",
			}
			result.Edges = append(result.Edges, e)
		}
	}
}

// extractImplementsEdges finds all named types that implement interfaces
// within the loaded packages.
func extractImplementsEdges(pkgs []*packages.Package, modulePath string, fset *token.FileSet, result *BuildResult) {
	// Collect all named types and interfaces from the loaded packages.
	type namedInfo struct {
		named   *types.Named
		pkgPath string
		file    string
	}

	var namedTypes []namedInfo
	var ifaces []namedInfo

	for _, pkg := range pkgs {
		if pkg.TypesInfo == nil {
			continue
		}
		if !isInModule(pkg.PkgPath, modulePath) {
			continue
		}

		scope := pkg.Types.Scope()
		for _, name := range scope.Names() {
			obj := scope.Lookup(name)
			tn, ok := obj.(*types.TypeName)
			if !ok {
				continue
			}
			named, ok := tn.Type().(*types.Named)
			if !ok {
				continue
			}

			pos := fset.Position(obj.Pos())
			info := namedInfo{
				named:   named,
				pkgPath: pkg.PkgPath,
				file:    pos.Filename,
			}

			if types.IsInterface(named.Underlying()) {
				// Only consider non-empty interfaces.
				iface := named.Underlying().(*types.Interface)
				if iface.NumMethods() > 0 {
					ifaces = append(ifaces, info)
				}
			} else {
				namedTypes = append(namedTypes, info)
			}
		}
	}

	// Check each named type against each interface.
	for _, nt := range namedTypes {
		for _, iface := range ifaces {
			ifaceType := iface.named.Underlying().(*types.Interface)

			// Check T or *T implements the interface.
			if types.Implements(nt.named, ifaceType) || types.Implements(types.NewPointer(nt.named), ifaceType) {
				e := Edge{
					SourceName:    nt.named.Obj().Name(),
					SourcePackage: nt.pkgPath,
					SourceFile:    nt.file,
					TargetName:    iface.named.Obj().Name(),
					TargetPackage: iface.pkgPath,
					TargetFile:    iface.file,
					EdgeType:      "implements",
				}
				result.Edges = append(result.Edges, e)
			}
		}
	}
}

// extractImportEdges creates edges for each in-module import relationship.
func extractImportEdges(pkgs []*packages.Package, modulePath string, result *BuildResult) {
	// Build a set of packages that were directly loaded (not just deps).
	visited := make(map[string]bool)

	var walk func(pkg *packages.Package)
	walk = func(pkg *packages.Package) {
		if visited[pkg.PkgPath] {
			return
		}
		visited[pkg.PkgPath] = true

		if !isInModule(pkg.PkgPath, modulePath) {
			return
		}

		sourceFile := ""
		if len(pkg.GoFiles) > 0 {
			sourceFile = pkg.GoFiles[0]
		}

		for importPath, importedPkg := range pkg.Imports {
			if !isInModule(importPath, modulePath) {
				continue
			}

			targetFile := ""
			if len(importedPkg.GoFiles) > 0 {
				targetFile = importedPkg.GoFiles[0]
			}

			e := Edge{
				SourceName:    pkg.Name,
				SourcePackage: pkg.PkgPath,
				SourceFile:    sourceFile,
				TargetName:    importedPkg.Name,
				TargetPackage: importPath,
				TargetFile:    targetFile,
				EdgeType:      "imports",
			}
			result.Edges = append(result.Edges, e)

			// Walk imported packages too.
			walk(importedPkg)
		}
	}

	for _, pkg := range pkgs {
		walk(pkg)
	}
}

// isInModule checks if a package path belongs to the given module.
func isInModule(pkgPath, modulePath string) bool {
	return pkgPath == modulePath ||
		(len(pkgPath) > len(modulePath) && pkgPath[:len(modulePath)] == modulePath && pkgPath[len(modulePath)] == '/')
}

// isInitFunc returns true for init and init$N function names.
func isInitFunc(name string) bool {
	return name == "init" || strings.HasPrefix(name, "init$") || strings.HasPrefix(name, "init#")
}

// declOf resolves an SSA function to the identity of its declaration: the
// declared name, the receiver as parser.ReceiverString writes it, and the
// absolute path of the declaring file. Generic instances resolve through
// Origin. It reports ok=false for closures and for functions without a
// *ast.FuncDecl (wrappers, bound methods and other synthetics).
func declOf(fn *ssa.Function, fset *token.FileSet) (name, recv, file string, ok bool) {
	o := originOf(fn)
	if o.Parent() != nil {
		return "", "", "", false
	}
	decl, isDecl := o.Syntax().(*ast.FuncDecl)
	if !isDecl {
		return "", "", "", false
	}
	name = decl.Name.Name
	if decl.Recv != nil && len(decl.Recv.List) > 0 {
		recv = parser.ReceiverString(decl.Recv.List[0].Type)
	}
	return name, recv, fset.Position(decl.Pos()).Filename, true
}

// originOf returns the generic function a generic instance was made from, or
// fn itself when it is not an instance.
func originOf(fn *ssa.Function) *ssa.Function {
	if o := fn.Origin(); o != nil {
		return o
	}
	return fn
}
