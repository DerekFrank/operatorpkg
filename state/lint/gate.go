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

	"golang.org/x/tools/go/types/typeutil"
)

const (
	controllerPkg = "github.com/awslabs/operatorpkg/controller"
	managerPkg    = "sigs.k8s.io/controller-runtime/pkg/manager"
	contextPkg    = "context"
)

// gateOption is the store option that makes a store join a Gate.
const gateOption = "WithGate"

// checkGateRegister reports, outside the state package and tests, a call of a controller's Register(context.Context,
// manager.Manager) error, of operatorpkg's controller.Controller or of a type declared in a package that depends on the
// state package, unless it's in such a Register method itself, which passes on the manager it was given, and with it
// the gate it came through: a controller that reads stores is registered only through a Gate's Register, or a
// hydrator through its RegisterHydrators.
func checkGateRegister(c *checker) {
	if inState(c.pass.Pkg.Path()) {
		return
	}
	c.in.WithStack([]ast.Node{(*ast.CallExpr)(nil)}, func(n ast.Node, push bool, stack []ast.Node) bool {
		call := n.(*ast.CallExpr)
		if !push || isTest(c.pass, call.Pos()) {
			return true
		}
		fn, ok := typeutil.Callee(c.pass.TypesInfo, call).(*types.Func)
		if !ok || fn.Name() != "Register" || fn.Pkg() == nil || !registerSignature(fn.Type().(*types.Signature)) {
			return true
		}
		if !readsState(fn) || inRegister(c.pass.TypesInfo, stack) {
			return true
		}
		c.reportf(call.Pos(), "%s registers a controller outside the gate: register it through state.Gate.Register, or a hydrator through state.Gate.RegisterHydrators", types.ExprString(call.Fun))
		return true
	})
}

// readsState returns whether fn, a Register method, is controller.Controller's, or of a type of a package that depends
// on the state package.
func readsState(fn *types.Func) bool {
	if fn.Pkg().Path() == controllerPkg {
		return true
	}
	return fn.Pkg().Path() == statePkg || dependsOn(fn.Pkg(), statePkg, map[*types.Package]bool{})
}

// registerSignature returns whether sig is a method's Register(context.Context, manager.Manager) error.
func registerSignature(sig *types.Signature) bool {
	if sig.Recv() == nil || sig.Params().Len() != 2 || sig.Results().Len() != 1 {
		return false
	}
	return named(sig.Params().At(0).Type(), contextPkg, "Context") && named(sig.Params().At(1).Type(), managerPkg, "Manager") &&
		types.Identical(sig.Results().At(0).Type(), types.Universe.Lookup("error").Type())
}

// inRegister returns whether the innermost function declaration of stack is a Register method.
func inRegister(info *types.Info, stack []ast.Node) bool {
	decl := enclosingFunc(stack)
	if decl == nil || decl.Recv == nil {
		return false
	}
	fn, ok := info.Defs[decl.Name].(*types.Func)
	return ok && fn.Name() == "Register" && registerSignature(fn.Type().(*types.Signature))
}

// checkGatedStores reports, outside the state package and tests, a NewObjectStore call whose options hold no WithGate:
// the gate doesn't wait for the store, so a controller registered through it may act before the store syncs. Options
// passed on with ... may hold one, and aren't reported.
func checkGatedStores(c *checker) {
	if inState(c.pass.Pkg.Path()) {
		return
	}
	c.calls(func(call *ast.CallExpr) {
		if name, _, ok := builder(c.pass, call); !ok || name != "NewObjectStore" || call.Ellipsis.IsValid() {
			return
		}
		for _, arg := range call.Args[1:] {
			if inner, ok := ast.Unparen(arg).(*ast.CallExpr); ok && stateFunc(c.pass, inner, gateOption) {
				return
			}
		}
		c.reportf(call.Pos(), "an object store built without WithGate, which the gate doesn't wait for: build it WithGate")
	})
}
