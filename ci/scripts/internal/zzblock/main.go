// Temporary analyzer, not committed.
package main

import (
	"bufio"
	"fmt"
	"go/types"
	"os"
	"strings"

	"golang.org/x/tools/go/packages"
)

func main() {
	// args: dir, then baseline file; reads keep list from env KEEP (pkg.Name,...)
	dir := os.Args[1]
	base := os.Args[2]
	prefixes := os.Args[3:]
	keep := map[string]bool{}
	for _, k := range strings.Split(os.Getenv("KEEP"), ",") {
		keep[k] = true
	}
	cands := map[string]map[string]bool{}
	f, _ := os.Open(base)
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		l := sc.Text()
		if strings.HasPrefix(l, "#") {
			continue
		}
		i := strings.LastIndex(l, ".")
		p, n := l[:i], l[i+1:]
		for _, pre := range prefixes {
			if p == pre {
				if cands[p] == nil {
					cands[p] = map[string]bool{}
				}
				if !keep[p+"."+n] {
					cands[p][n] = true
				}
			}
		}
	}
	cfg := &packages.Config{Dir: dir, Mode: packages.NeedTypes | packages.NeedName | packages.NeedSyntax | packages.NeedTypesInfo | packages.NeedFiles}
	var pats []string
	for p := range cands {
		pats = append(pats, p)
	}
	pkgs, err := packages.Load(cfg, pats...)
	if err != nil {
		panic(err)
	}
	for _, pkg := range pkgs {
		c := cands[pkg.PkgPath]
		if c == nil {
			continue
		}
		for {
			blocked := map[string]string{}
			sc := pkg.Types.Scope()
			check := func(who string, t types.Type) {
				seen := map[types.Type]bool{}
				var walk func(t types.Type)
				walk = func(t types.Type) {
					if t == nil || seen[t] {
						return
					}
					seen[t] = true
					switch tt := t.(type) {
					case *types.Named:
						o := tt.Obj()
						if o.Pkg() == pkg.Types && c[o.Name()] {
							if _, ok := blocked[o.Name()]; !ok {
								blocked[o.Name()] = who
							}
						}
						if ta := tt.TypeArgs(); ta != nil {
							for i := 0; i < ta.Len(); i++ {
								walk(ta.At(i))
							}
						}
					case *types.Alias:
						walk(types.Unalias(tt))
					case *types.Pointer:
						walk(tt.Elem())
					case *types.Slice:
						walk(tt.Elem())
					case *types.Array:
						walk(tt.Elem())
					case *types.Map:
						walk(tt.Key())
						walk(tt.Elem())
					case *types.Chan:
						walk(tt.Elem())
					case *types.Signature:
						for i := 0; i < tt.Params().Len(); i++ {
							walk(tt.Params().At(i).Type())
						}
						for i := 0; i < tt.Results().Len(); i++ {
							walk(tt.Results().At(i).Type())
						}
					case *types.Struct:
						for i := 0; i < tt.NumFields(); i++ {
							if tt.Field(i).Exported() {
								walk(tt.Field(i).Type())
							}
						}
					case *types.Interface:
						for i := 0; i < tt.NumMethods(); i++ {
							walk(tt.Method(i).Type())
						}
						for i := 0; i < tt.NumEmbeddeds(); i++ {
							walk(tt.EmbeddedType(i))
						}
					case *types.TypeParam:
						walk(tt.Constraint())
					}
				}
				walk(t)
			}
			for _, n := range sc.Names() {
				o := sc.Lookup(n)
				if !o.Exported() || c[n] {
					continue
				}
				switch ob := o.(type) {
				case *types.TypeName:
					if ob.IsAlias() {
						check(n, types.Unalias(ob.Type()))
						continue
					}
					nt := ob.Type().(*types.Named)
					check(n, nt.Underlying())
					ms := types.NewMethodSet(types.NewPointer(nt))
					for i := 0; i < ms.Len(); i++ {
						m := ms.At(i).Obj()
						if m.Exported() {
							check(n+"."+m.Name(), m.Type())
						}
					}
					if tp := nt.TypeParams(); tp != nil {
						for i := 0; i < tp.Len(); i++ {
							check(n, tp.At(i).Constraint())
						}
					}
				default:
					check(n, o.Type())
				}
			}
			if len(blocked) == 0 {
				break
			}
			for n, who := range blocked {
				fmt.Printf("BLOCKED %s.%s by %s\n", pkg.PkgPath, n, who)
				delete(c, n)
			}
		}
		var ok []string
		for n := range c {
			ok = append(ok, n)
		}
		fmt.Printf("OK %s: %v\n", pkg.PkgPath, ok)
		for _, n := range ok {
			pos := pkg.Fset.Position(pkg.Types.Scope().Lookup(n).Pos())
			fmt.Printf("POS %s:#%d %s\n", pos.Filename, pos.Offset, n)
		}
	}
}
