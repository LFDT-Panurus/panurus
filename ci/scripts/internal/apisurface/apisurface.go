/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

// Package apisurface implements the API-surface guardrails of `make api-surface-check`
// (issue #2738). It loads every Go module of the repository with golang.org/x/tools/go/packages
// and runs three checks:
//
//   - internal-types: no exported identifier of a public package names a type declared in an
//     `internal/` package. Such code builds, but callers outside the module cannot declare a
//     variable of that type.
//   - own-package-only: the exported package-level identifiers of public packages that no other
//     package names (tests of other packages included) must match a checked-in baseline, so the
//     surface cannot grow back unnoticed.
//   - public-mocks: the counterfeiter outputs that `//go:generate` writes into public packages
//     must match a checked-in baseline, so no new public mock package appears.
//
// See docs/development/api-surface.md.
package apisurface

import (
	"bufio"
	"go/ast"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"golang.org/x/tools/go/packages"
)

// Report is the outcome of a run over a set of modules.
type Report struct {
	// InternalTypes lists, one per line, the exported identifiers of public packages that name a
	// type of an internal package.
	InternalTypes []string
	// OwnPackageOnly lists the exported package-level identifiers of public packages that no other
	// package names, as `<package path>.<name>`.
	OwnPackageOnly []string
	// PublicMocks lists the counterfeiter output files, relative to the repository root, that a
	// `//go:generate` directive writes into a public package.
	PublicMocks []string
}

// Analyze loads the modules (directories relative to root) and computes the report.
func Analyze(root string, modules []string) (*Report, error) {
	var all []*packages.Package
	for _, m := range modules {
		pkgs, err := load(filepath.Join(root, m))
		if err != nil {
			return nil, errors.Wrapf(err, "module %s", m)
		}
		all = append(all, pkgs...)
	}

	r := &Report{
		InternalTypes:  internalTypes(root, all),
		OwnPackageOnly: ownPackageOnly(all),
	}
	mocks, err := publicMocks(root, all)
	if err != nil {
		return nil, err
	}
	r.PublicMocks = mocks

	return r, nil
}

func load(dir string) ([]*packages.Package, error) {
	cfg := &packages.Config{
		Mode: packages.NeedName | packages.NeedFiles | packages.NeedSyntax |
			packages.NeedTypes | packages.NeedTypesInfo | packages.NeedModule,
		Dir:   dir,
		Tests: true,
		Env:   append(os.Environ(), "GOWORK=off"),
	}
	pkgs, err := packages.Load(cfg, "./...")
	if err != nil {
		return nil, err
	}
	var msgs []string
	packages.Visit(pkgs, nil, func(p *packages.Package) {
		for _, e := range p.Errors {
			msgs = append(msgs, e.Error())
		}
	})
	if len(msgs) > 0 {
		sort.Strings(msgs)
		msgs = slices.Compact(msgs)

		return nil, errors.Errorf("packages do not load:\n  %s", strings.Join(msgs, "\n  "))
	}

	return pkgs, nil
}

// isInternal reports whether the import path has an `internal` element, which restricts who may
// import it.
func isInternal(path string) bool {
	return slices.Contains(strings.Split(path, "/"), "internal")
}

// isPlain reports whether p is a package itself, not one of the test variants go/packages adds
// with Tests set (`p [p.test]`, `p_test`, `p.test`).
func isPlain(p *packages.Package) bool {
	return p.ID == p.PkgPath
}

// isPublic reports whether p is a plain, importable package outside `internal/`.
func isPublic(p *packages.Package) bool {
	return isPlain(p) && p.Name != "main" && !isInternal(p.PkgPath)
}

// --------------------------------------------------------------- internal-types

func internalTypes(root string, pkgs []*packages.Package) []string {
	var out []string
	for _, p := range pkgs {
		if !isPublic(p) {
			continue
		}
		scope := p.Types.Scope()
		for _, name := range scope.Names() {
			obj := scope.Lookup(name)
			if !obj.Exported() || isTestFile(p.Fset, obj.Pos()) {
				continue
			}
			for _, f := range checkObject(obj) {
				pos := p.Fset.Position(obj.Pos())
				file, err := filepath.Rel(root, pos.Filename)
				if err != nil {
					file = pos.Filename
				}
				out = append(out, file+": "+p.PkgPath+"."+f)
			}
		}
	}
	sort.Strings(out)

	return slices.Compact(out)
}

// checkObject returns, for an exported package-level object, the parts of its API that name an
// internal type, as `<name>[.<member>]: <internal type>`.
func checkObject(obj types.Object) []string {
	var out []string
	add := func(member string, t types.Type) {
		for _, n := range internalNames(t) {
			out = append(out, obj.Name()+member+": "+n)
		}
	}

	switch o := obj.(type) {
	case *types.Func:
		add("", o.Type())
	case *types.Var, *types.Const:
		add("", o.Type())
	case *types.TypeName:
		if o.IsAlias() {
			// an exported alias is how a public package re-exports an internal type on purpose
			return nil
		}
		named, ok := o.Type().(*types.Named)
		if !ok {
			return nil
		}
		for tp := range named.TypeParams().TypeParams() {
			add("["+tp.Obj().Name()+"]", tp.Constraint())
		}
		switch u := named.Underlying().(type) {
		case *types.Struct:
			for f := range u.Fields() {
				if f.Exported() {
					add("."+f.Name(), f.Type())
				}
			}
		case *types.Interface:
			for m := range u.Methods() {
				if m.Exported() {
					add("."+m.Name(), m.Type())
				}
			}
		default:
			add("", u)
		}
		if _, isIface := named.Underlying().(*types.Interface); !isIface {
			// the method set of *T includes T's and the promoted ones
			ms := types.NewMethodSet(types.NewPointer(named))
			for sel := range ms.Methods() {
				if sel.Obj().Exported() {
					add("."+sel.Obj().Name(), sel.Type())
				}
			}
		}
	}

	return out
}

// internalNames returns the internal types that t names, without descending into the definition
// of a named type (each is checked where it is declared).
func internalNames(t types.Type) []string {
	var out []string
	seen := map[types.Type]bool{}
	var visit func(types.Type)
	visitTuple := func(tup *types.Tuple) {
		for v := range tup.Variables() {
			visit(v.Type())
		}
	}
	visit = func(t types.Type) {
		if t == nil || seen[t] {
			return
		}
		seen[t] = true
		switch t := t.(type) {
		case *types.Alias:
			// the type arguments are named at the use site, as in L[in.T], whoever declares L
			for a := range t.TypeArgs().Types() {
				visit(a)
			}
			if pkg := t.Obj().Pkg(); pkg != nil && !isInternal(pkg.Path()) {
				// a public alias: callers name the alias, not what it stands for
				return
			}
			visit(t.Rhs())
		case *types.Named:
			if pkg := t.Obj().Pkg(); pkg != nil && isInternal(pkg.Path()) {
				out = append(out, pkg.Path()+"."+t.Obj().Name())
			}
			for a := range t.TypeArgs().Types() {
				visit(a)
			}
		case *types.Pointer:
			visit(t.Elem())
		case *types.Slice:
			visit(t.Elem())
		case *types.Array:
			visit(t.Elem())
		case *types.Chan:
			visit(t.Elem())
		case *types.Map:
			visit(t.Key())
			visit(t.Elem())
		case *types.Signature:
			for tp := range t.TypeParams().TypeParams() {
				visit(tp.Constraint())
			}
			visitTuple(t.Params())
			visitTuple(t.Results())
		case *types.Struct:
			for f := range t.Fields() {
				if f.Exported() {
					visit(f.Type())
				}
			}
		case *types.Interface:
			for m := range t.Methods() {
				if m.Exported() {
					visit(m.Type())
				}
			}
			for e := range t.EmbeddedTypes() {
				if _, ok := e.Underlying().(*types.Interface); !ok {
					visit(e) // a type-set term, as in interface{ ~int | T }
				}
			}
		case *types.Union:
			for term := range t.Terms() {
				visit(term.Type())
			}
		case *types.TypeParam:
			visit(t.Constraint())
		}
	}
	visit(t)

	return out
}

// --------------------------------------------------------------- own-package-only

// ownPackageOnly returns the exported package-level identifiers of public packages, declared
// outside _test.go files, that no file of another package names. The tests of the declaring
// package, internal (`package p`) or external (`package p_test`), do not count as other packages.
func ownPackageOnly(pkgs []*packages.Package) []string {
	declared := map[string]bool{}
	for _, p := range pkgs {
		if !isPublic(p) {
			continue
		}
		scope := p.Types.Scope()
		for _, name := range scope.Names() {
			obj := scope.Lookup(name)
			if obj.Exported() && !isTestFile(p.Fset, obj.Pos()) {
				declared[p.PkgPath+"."+name] = true
			}
		}
	}

	for _, p := range pkgs {
		self := strings.TrimSuffix(p.PkgPath, "_test")
		for _, obj := range p.TypesInfo.Uses {
			pkg := obj.Pkg()
			if pkg == nil || pkg.Path() == self || obj.Parent() != pkg.Scope() {
				continue
			}
			delete(declared, pkg.Path()+"."+obj.Name())
		}
	}

	out := make([]string, 0, len(declared))
	for k := range declared {
		out = append(out, k)
	}
	sort.Strings(out)

	return out
}

func isTestFile(fset *token.FileSet, pos token.Pos) bool {
	return strings.HasSuffix(fset.Position(pos).Filename, "_test.go")
}

// --------------------------------------------------------------- public-mocks

// publicMocks returns the counterfeiter outputs that `//go:generate` directives write outside
// `internal/` and outside _test.go files. Directives in _test.go files count too: where a directive
// sits does not decide whether its output is public. The test variants of a package are walked
// for their _test.go files, so a plain file is seen more than once; the result is deduplicated.
func publicMocks(root string, pkgs []*packages.Package) ([]string, error) {
	var out []string
	for _, p := range pkgs {
		for _, f := range p.Syntax {
			file := p.Fset.Position(f.Pos()).Filename
			for _, o := range counterfeiterOutputs(f, filepath.Dir(file)) {
				rel, err := filepath.Rel(root, o)
				if err != nil {
					return nil, err
				}
				rel = filepath.ToSlash(rel)
				if strings.HasSuffix(rel, "_test.go") || isInternal(filepath.ToSlash(filepath.Dir(rel))) {
					continue
				}
				out = append(out, rel)
			}
		}
	}
	sort.Strings(out)

	return slices.Compact(out), nil
}

// counterfeiterOutputs returns the output files of the counterfeiter directives of f, as absolute
// paths. A directive without -o writes `<dir>/<pkg>fakes/fake_<iface>.go`, and so it is public too;
// it is reported as that directory.
func counterfeiterOutputs(f *ast.File, dir string) []string {
	var out []string
	for _, cg := range f.Comments {
		for _, c := range cg.List {
			line, ok := strings.CutPrefix(c.Text, "//go:generate ")
			if !ok {
				continue
			}
			args := strings.Fields(line)
			i := slices.IndexFunc(args, func(a string) bool {
				return a == "counterfeiter" || strings.HasSuffix(a, "/counterfeiter") ||
					strings.Contains(a, "counterfeiter/v6")
			})
			if i < 0 {
				continue
			}
			args = args[i+1:]
			o := ""
			for j, a := range args {
				switch {
				case a == "-o" && j+1 < len(args):
					o = args[j+1]
				case strings.HasPrefix(a, "-o="):
					o = strings.TrimPrefix(a, "-o=")
				}
			}
			if o == "" {
				o = f.Name.Name + "fakes"
			}
			if !filepath.IsAbs(o) {
				o = filepath.Join(dir, o)
			}
			out = append(out, filepath.Clean(o))
		}
	}

	return out
}

// --------------------------------------------------------------- baselines

// ReadBaseline reads a baseline file: one entry per line, `#` comments and blank lines ignored.
// A missing file is an empty baseline.
func ReadBaseline(path string) ([]string, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	var out []string
	s := bufio.NewScanner(f)
	for s.Scan() {
		line := strings.TrimSpace(s.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		out = append(out, line)
	}
	if err := s.Err(); err != nil {
		return nil, err
	}
	sort.Strings(out)

	return slices.Compact(out), nil
}

// WriteBaseline writes entries to path under a header comment.
func WriteBaseline(path, header string, entries []string) error {
	var b strings.Builder
	for l := range strings.SplitSeq(strings.TrimSpace(header), "\n") {
		b.WriteString("# " + l + "\n")
	}
	for _, e := range entries {
		b.WriteString(e + "\n")
	}

	return os.WriteFile(path, []byte(b.String()), 0o644)
}

// Diff returns the entries of got missing from want (added) and of want missing from got
// (removed). Both inputs must be sorted.
func Diff(want, got []string) (added, removed []string) {
	i, j := 0, 0
	for i < len(want) || j < len(got) {
		switch {
		case j == len(got) || (i < len(want) && want[i] < got[j]):
			removed = append(removed, want[i])
			i++
		case i == len(want) || got[j] < want[i]:
			added = append(added, got[j])
			j++
		default:
			i++
			j++
		}
	}

	return added, removed
}
