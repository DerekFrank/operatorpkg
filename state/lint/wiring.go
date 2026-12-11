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
	"strings"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/types/typeutil"
)

// builderDirective marks a function or method as a builder: one that builds a store, a DerivedField or an index, itself
// or through what it calls, which a controller calls from its Register with its policy.
const builderDirective = "//statelint:builder"

// wiringDirective marks a function that builds the state once where the operator is wired, such as a consumer's
// constructor of its stores: it runs before any Register, and isn't a builder.
const wiringDirective = "//statelint:wiring"

// builds is the fact of a function or method marked //statelint:builder.
type builds struct{}

func (*builds) AFact()         {}
func (*builds) String() string { return "builds" }

// checkStoreAdds reports, outside the state package and tests, a manager's Add of a store: a Gate's RegisterHydrators
// adds the stores that joined it.
func checkStoreAdds(c *checker) {
	if inState(c.pass.Pkg.Path()) {
		return
	}
	c.in.Preorder([]ast.Node{(*ast.CallExpr)(nil)}, func(n ast.Node) {
		call := n.(*ast.CallExpr)
		fn, ok := typeutil.Callee(c.pass.TypesInfo, call).(*types.Func)
		if !ok || fn.Name() != "Add" || fn.Pkg() == nil || fn.Pkg().Path() != managerPkg || len(call.Args) != 1 || isTest(c.pass, call.Pos()) {
			return
		}
		if named(c.pass.TypesInfo.TypeOf(call.Args[0]), statePkg, "Store") {
			c.reportf(call.Pos(), "%s is a store: a Gate's RegisterHydrators adds it to the manager", types.ExprString(call.Args[0]))
		}
	})
}

// checkBuilderCalls exports the builds fact of the package's functions marked //statelint:builder, and reports, outside
// the state package and tests, a call of another package's marked builder anywhere but a Register, a builder or wiring,
// and an exported function that calls a state builder or a marked one of its own package but is marked neither a
// builder nor wiring, nor is a Register, nor calls another package's builder, which is reported instead.
func checkBuilderCalls(c *checker) {
	pass := c.pass
	if inState(pass.Pkg.Path()) {
		return
	}
	for _, file := range pass.Files {
		for _, decl := range file.Decls {
			if fd, ok := decl.(*ast.FuncDecl); ok && docHas(fd.Doc, builderDirective) {
				if obj, ok := pass.TypesInfo.Defs[fd.Name].(*types.Func); ok {
					pass.ExportObjectFact(obj, new(builds))
				}
			}
		}
	}
	// A call of another package's builder is reported as one to call from a Register first: the function it's in is
	// then no builder to mark, but a controller's constructor, say, that builds what its Register should.
	type site struct {
		call *ast.CallExpr
		decl *ast.FuncDecl
	}
	var foreign, own []site
	misplaced := map[*ast.FuncDecl]bool{}
	c.in.WithStack([]ast.Node{(*ast.CallExpr)(nil)}, func(n ast.Node, push bool, stack []ast.Node) bool {
		call := n.(*ast.CallExpr)
		if !push || isTest(pass, call.Pos()) {
			return true
		}
		_, _, direct := builder(pass, call)
		callee, marked := markedBuilder(pass, call)
		if !direct && !marked {
			return true
		}
		decl := enclosingFunc(stack)
		if decl == nil || docHas(decl.Doc, builderDirective) || docHas(decl.Doc, wiringDirective) || inRegister(pass.TypesInfo, stack) {
			return true
		}
		if marked && callee.Pkg() != pass.Pkg {
			foreign = append(foreign, site{call, decl})
			misplaced[decl] = true
		} else {
			own = append(own, site{call, decl})
		}
		return true
	})
	for _, s := range foreign {
		c.reportf(s.call.Pos(), "%s is a builder of a store, a DerivedField or an index: call it from a controller's Register(context.Context, manager.Manager) error", types.ExprString(s.call.Fun))
	}
	reported := map[*ast.FuncDecl]bool{}
	for _, s := range own {
		if !s.decl.Name.IsExported() || misplaced[s.decl] || reported[s.decl] {
			continue
		}
		reported[s.decl] = true
		c.reportf(s.decl.Name.Pos(), "%s builds a store, a DerivedField or an index: mark it %s, or %s if it builds the state where the operator is wired", s.decl.Name.Name, builderDirective, wiringDirective)
	}
}

// markedBuilder returns the function or method call calls, if it's marked //statelint:builder.
func markedBuilder(pass *analysis.Pass, call *ast.CallExpr) (*types.Func, bool) {
	fn, ok := typeutil.Callee(pass.TypesInfo, call).(*types.Func)
	if !ok || fn.Pkg() == nil {
		return nil, false
	}
	return fn, pass.ImportObjectFact(fn.Origin(), new(builds))
}

// docHas returns whether a doc comment carries a line that starts with directive: a //-directive, such as
// //statelint:builder, as the comment itself, or a marker, such as +state:equal, as its text.
func docHas(doc *ast.CommentGroup, directive string) bool {
	if doc == nil {
		return false
	}
	for _, c := range doc.List {
		text := c.Text
		if !strings.HasPrefix(directive, "//") {
			text = strings.TrimSpace(strings.TrimPrefix(text, "//"))
		}
		if text == directive || strings.HasPrefix(text, directive+" ") || strings.HasPrefix(text, directive+",") || strings.HasPrefix(text, directive+":") || strings.HasPrefix(text, directive+"=") {
			return true
		}
	}
	return false
}
