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
)

// checkPureValues reports a builder's key or value func, DerivedFieldOf's or DeriveFromSelf's key or contribution, that
// reads a store's entries: a value reads only its source, and nothing recomputes it when another store changes, so
// what it needs of another store a DerivedField of that store carries onto the source's own entry. It skips tests,
// and a func it can't resolve to a func
// literal or a declared func, directly or through a variable defined as one.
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
			_, body := fieldFunc(pass, call.Args[i], stack)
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
				if fn, ok := pass.TypesInfo.Uses[sel.Sel].(*types.Func); ok && fn.Pkg() != nil && fn.Pkg().Path() == statePkg {
					c.reportf(read.Pos(), "a key or value of state.%s reads a store through %s: read only the source entry, and carry what it needs of another store onto it with a DerivedField of that store", name, types.ExprString(read.Fun))
				}
				return true
			})
		}
		return true
	})
}
