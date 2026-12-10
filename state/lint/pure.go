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
	"go/types"

	"golang.org/x/tools/go/analysis"
)

// checkPureValues reports a builder's key or value func, DerivedFieldOf's or DeriveFromSelf's key or contribution, that
// reads a store's entries through a method of a store, Reader or Index: a value reads only its source, and nothing
// recomputes it when another store changes, so what it needs of another store a DerivedField of that store carries
// onto the source's own entry. It skips tests, and a func it can't resolve to a func literal or a declared func,
// directly or through a variable, local or package-level, defined as one and assigned nothing else.
func checkPureValues(c *checker) {
	pass := c.pass
	c.in.WithStack([]ast.Node{(*ast.CallExpr)(nil)}, func(n ast.Node, push bool, stack []ast.Node) bool {
		if !push || isTest(pass, n.Pos()) {
			return true
		}
		call := n.(*ast.CallExpr)
		name, args, ok := builder(pass, call)
		if !ok {
			return true
		}
		for _, i := range []int{args.key, args.value} {
			if i < 0 || len(call.Args) <= i {
				continue
			}
			_, body := funcOf(pass, call.Args[i], stack)
			if body == nil {
				continue
			}
			ast.Inspect(body, func(n ast.Node) bool {
				read, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := ast.Unparen(read.Fun).(*ast.SelectorExpr)
				if !ok || !storeReads[sel.Sel.Name] {
					return true
				}
				// A store read is a method, of a store, Reader or Index; the state package's own funcs, such as Get of a
				// field of the entry in hand, read no store.
				if fn, ok := pass.TypesInfo.Uses[sel.Sel].(*types.Func); ok && fn.Pkg() != nil && fn.Pkg().Path() == statePkg &&
					fn.Type().(*types.Signature).Recv() != nil {
					c.reportf(read.Pos(), "a key or value of state.%s reads a store through %s: read only the source entry, and carry what it needs of another store onto it with a DerivedField of that store", name, types.ExprString(read.Fun))
				}
				return true
			})
		}
		return true
	})
}

// funcOf resolves a func argument to its literal's or declaration's type and body, or nil.
func funcOf(pass *analysis.Pass, arg ast.Expr, stack []ast.Node) (*ast.FuncType, *ast.BlockStmt) {
	switch arg := ast.Unparen(arg).(type) {
	case *ast.FuncLit:
		return arg.Type, arg.Body
	case *ast.Ident:
		switch obj := pass.TypesInfo.Uses[arg].(type) {
		case *types.Func:
			if decl := funcDecl(pass, obj); decl != nil && decl.Body != nil {
				return decl.Type, decl.Body
			}
		case *types.Var:
			if lit := assignedFuncLit(pass, obj, stack); lit != nil {
				return lit.Type, lit.Body
			}
		}
	}
	return nil, nil
}

// funcDecl returns the declaration of fn among the package's files.
func funcDecl(pass *analysis.Pass, fn *types.Func) *ast.FuncDecl {
	for _, f := range pass.Files {
		for _, d := range f.Decls {
			if decl, ok := d.(*ast.FuncDecl); ok && pass.TypesInfo.Defs[decl.Name] == fn {
				return decl
			}
		}
	}
	return nil
}

// assignedFuncLit returns the func literal a variable is assigned, a local in the function enclosing the call and a
// package-level one anywhere in the package, or nil if it's assigned anything else, or more than once.
func assignedFuncLit(pass *analysis.Pass, v *types.Var, stack []ast.Node) *ast.FuncLit {
	var scopes []ast.Node
	if v.Parent() == v.Pkg().Scope() {
		for _, f := range pass.Files {
			scopes = append(scopes, f)
		}
	} else if fn := enclosingFunc(stack); fn != nil {
		scopes = append(scopes, fn)
	}
	var lit *ast.FuncLit
	assigned := 0
	assign := func(id *ast.Ident, rhs ast.Expr) {
		if pass.TypesInfo.Defs[id] != v && pass.TypesInfo.Uses[id] != v {
			return
		}
		assigned++
		lit, _ = ast.Unparen(rhs).(*ast.FuncLit)
	}
	inspect := func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.AssignStmt:
			if len(n.Rhs) != len(n.Lhs) {
				return true
			}
			for i, lhs := range n.Lhs {
				if id, ok := lhs.(*ast.Ident); ok {
					assign(id, n.Rhs[i])
				}
			}
		case *ast.ValueSpec:
			if len(n.Values) != len(n.Names) {
				return true
			}
			for i, id := range n.Names {
				assign(id, n.Values[i])
			}
		}
		return true
	}
	for _, scope := range scopes {
		ast.Inspect(scope, inspect)
	}
	if assigned != 1 {
		return nil
	}
	return lit
}
