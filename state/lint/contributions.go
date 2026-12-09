/*
Copyright The Kubernetes Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package lint

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"strings"
)

// checkContributions reports each type of the package that implements state.Contribution without a
// statetest.ExpectContribution or ExpectContributionWith call in the package's tests. It reads the test files of the
// package's directory, so a Contribution an external test checks through an export_test.go alias counts too. A shared
// contribution, such as state.Count, is checked once, in the package that declares it, the state package included; a
// package that only uses one declares no Contribution and owes no test of it.
func checkContributions(c *checker) {
	pass := c.pass
	if len(pass.Files) == 0 {
		return
	}
	covered := testedNames(c)
	for _, name := range pass.Pkg.Scope().Names() {
		tn, ok := pass.Pkg.Scope().Lookup(name).(*types.TypeName)
		if !ok || tn.IsAlias() || isTest(pass, tn.Pos()) || covered[tn.Name()] || !contribution(tn) {
			continue
		}
		c.reportf(tn.Pos(), "%s is a Contribution without a statetest.ExpectContribution test in its package", tn.Name())
	}
}

// testedNames returns the names in the arguments of the statetest.ExpectContribution and ExpectContributionWith calls
// of the test files in the package's directory, and the types the test files alias them to.
func testedNames(c *checker) map[string]bool {
	pass := c.pass
	names := map[string]bool{}
	aliases := map[string]string{}
	dir := filepath.Dir(pass.Fset.File(pass.Files[0].Pos()).Name())
	entries, err := os.ReadDir(dir)
	if err != nil {
		return names
	}
	fset := token.NewFileSet()
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(dir, e.Name()), nil, parser.SkipObjectResolution)
		if err != nil {
			continue
		}
		// A law check names the contributions it checks in its call or in the test function around it, such as a
		// table of contributions it ranges over.
		var funcs []ast.Node
		ast.Inspect(f, func(n ast.Node) bool {
			if n == nil {
				funcs = funcs[:len(funcs)-1]
				return true
			}
			funcs = append(funcs, n)
			switch n := n.(type) {
			case *ast.TypeSpec:
				if id, ok := n.Type.(*ast.Ident); ok && n.Assign.IsValid() {
					aliases[n.Name.Name] = id.Name
				}
			case *ast.CallExpr:
				fun := n.Fun
				if index, ok := fun.(*ast.IndexListExpr); ok {
					fun = index.X
				}
				if index, ok := fun.(*ast.IndexExpr); ok {
					fun = index.X
				}
				if sel, ok := fun.(*ast.SelectorExpr); !ok || !strings.HasPrefix(sel.Sel.Name, "ExpectContribution") {
					return true
				}
				var scope ast.Node = n
				for i := len(funcs) - 1; i >= 0; i-- {
					if _, ok := funcs[i].(*ast.FuncLit); ok {
						scope = funcs[i]
						break
					}
					if _, ok := funcs[i].(*ast.FuncDecl); ok {
						scope = funcs[i]
						break
					}
				}
				ast.Inspect(scope, func(n ast.Node) bool {
					switch n := n.(type) {
					case *ast.Ident:
						names[n.Name] = true
					case *ast.SelectorExpr:
						names[n.Sel.Name] = true
					}
					return true
				})
			}
			return true
		})
	}
	for alias, target := range aliases {
		if names[alias] {
			names[target] = true
		}
	}
	return names
}

// contribution returns whether the named type implements state.Contribution's Update(F, Self) F.
func contribution(tn *types.TypeName) bool {
	n, ok := tn.Type().(*types.Named)
	if !ok {
		return false
	}
	if _, ok := n.Underlying().(*types.Interface); ok {
		return false
	}
	var update *types.Signature
	for i := range n.NumMethods() {
		if m := n.Method(i); m.Name() == "Update" {
			update = m.Type().(*types.Signature)
		}
	}
	if update == nil || update.Params().Len() != 2 || update.Results().Len() != 1 {
		return false
	}
	self, ok := types.Unalias(update.Params().At(1).Type()).(*types.Named)
	return ok && self.Origin() == n.Origin() && types.Identical(update.Results().At(0).Type(), update.Params().At(0).Type())
}

// checkBounded reports a map or slice field, declared in the package, of a type the package uses as a store's Derived
// fields, without a // bounded: comment, and of the structs those fields nest.
func checkBounded(c *checker) {
	pass := c.pass
	fields := map[*types.Var]*ast.Field{}
	for _, f := range pass.Files {
		ast.Inspect(f, func(n ast.Node) bool {
			if field, ok := n.(*ast.Field); ok {
				for _, name := range field.Names {
					if v, ok := pass.TypesInfo.Defs[name].(*types.Var); ok {
						fields[v] = field
					}
				}
			}
			return true
		})
	}
	seen := map[types.Type]bool{}
	var check func(t types.Type)
	check = func(t types.Type) {
		t = types.Unalias(t)
		if seen[t] {
			return
		}
		seen[t] = true
		n, ok := t.(*types.Named)
		if !ok || n.Obj().Pkg() == nil {
			return
		}
		if n.Obj().Pkg().Path() == statePkg {
			// A state type, such as a Value[V], holds its type arguments.
			for i := range n.TypeArgs().Len() {
				check(n.TypeArgs().At(i))
			}
			return
		}
		s, ok := n.Underlying().(*types.Struct)
		if !ok || n.Obj().Pkg() != pass.Pkg {
			return
		}
		for i := range s.NumFields() {
			v := s.Field(i)
			switch types.Unalias(v.Type()).Underlying().(type) {
			case *types.Map, *types.Slice:
				if field, ok := fields[v]; ok && !bounded(field) && !isTest(pass, v.Pos()) {
					c.reportf(v.Pos(), "%s.%s is a collection in a store's fields: say what bounds it with a // bounded: <what> comment", n.Obj().Name(), v.Name())
				}
			}
			check(v.Type())
		}
	}
	for _, inst := range pass.TypesInfo.Instances {
		n, ok := types.Unalias(inst.Type).(*types.Named)
		if !ok || n.Obj().Pkg() == nil || n.Obj().Pkg().Path() != statePkg {
			continue
		}
		switch n.Obj().Name() {
		case "Store", "Reader", "Entry":
		default:
			continue
		}
		// Store and Reader are [K, O, D]; Entry is [O, D].
		if args := n.TypeArgs(); args.Len() > 0 {
			check(args.At(args.Len() - 1))
		}
	}
}

func bounded(field *ast.Field) bool {
	for _, group := range []*ast.CommentGroup{field.Doc, field.Comment} {
		if group != nil && strings.Contains(group.Text(), "bounded:") {
			return true
		}
	}
	return false
}
