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
	"go/token"
	"go/types"
	"path/filepath"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/types/typeutil"
)

// equalMarkers are the markers of a type state-gen writes the Equal of.
var equalMarkers = []string{"+state:equal", "+state:contribution"}

// equalMarked is the fact of a type whose doc comment carries a marker state-gen writes the Equal of.
type equalMarked struct{}

func (*equalMarked) AFact()         {}
func (*equalMarked) String() string { return "equal" }

// checkSubsetValues exports the equalMarked fact of the package's types marked +state:equal or +state:contribution,
// and reports, outside the state package, a SubsetOf whose value isn't such a type, and a hand-written Equal, one
// outside a file state-gen wrote, of a type a SubsetOf's value is: at the Equal if the package declares it, else at the
// SubsetOf. A value of a type parameter, which the instantiation picks, and one of the state package's types are
// exempt.
func checkSubsetValues(c *checker) {
	pass := c.pass
	for _, f := range pass.Files {
		for _, decl := range f.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.TYPE {
				continue
			}
			for _, spec := range gd.Specs {
				ts := spec.(*ast.TypeSpec)
				doc := ts.Doc
				if doc == nil && len(gd.Specs) == 1 {
					doc = gd.Doc
				}
				tn, ok := pass.TypesInfo.Defs[ts.Name].(*types.TypeName)
				if !ok {
					continue
				}
				for _, m := range equalMarkers {
					if docHas(doc, m) {
						pass.ExportObjectFact(tn, new(equalMarked))
						break
					}
				}
			}
		}
	}
	if inState(pass.Pkg.Path()) {
		return
	}
	reported := map[*types.Func]bool{}
	c.in.Preorder([]ast.Node{(*ast.CallExpr)(nil)}, func(n ast.Node) {
		call := n.(*ast.CallExpr)
		fn, ok := typeutil.Callee(pass.TypesInfo, call).(*types.Func)
		if !ok || !stateFunc(pass, call, "SubsetOf") {
			return
		}
		sig := fn.Type().(*types.Signature)
		if inst, ok := pass.TypesInfo.Types[call.Fun]; ok {
			if s, ok := inst.Type.(*types.Signature); ok {
				sig = s
			}
		}
		if sig.Params().Len() < 2 {
			return
		}
		value, ok := types.Unalias(sig.Params().At(1).Type()).(*types.Signature)
		if !ok || value.Results().Len() != 1 {
			return
		}
		t := value.Results().At(0).Type()
		if _, param := types.Unalias(t).(*types.TypeParam); param {
			return
		}
		nt, ok := types.Unalias(t).(*types.Named)
		if ok && nt.Obj().Pkg() != nil && nt.Obj().Pkg().Path() == statePkg {
			return
		}
		if !ok || !pass.ImportObjectFact(nt.Origin().Obj(), new(equalMarked)) {
			c.reportf(call.Pos(), "state.SubsetOf's value %s isn't a +state:equal type: mark it +state:equal, whose Equal state-gen writes", types.TypeString(t, types.RelativeTo(pass.Pkg)))
			return
		}
		equal, _, _ := types.LookupFieldOrMethod(nt, true, nt.Obj().Pkg(), "Equal")
		m, ok := equal.(*types.Func)
		if !ok || reported[m] || generatedAt(pass, m.Pos()) {
			return
		}
		reported[m] = true
		at := call.Pos()
		if m.Pkg() == pass.Pkg {
			at = m.Pos()
		}
		c.reportf(at, "%s.Equal is hand-written, and %s is a SubsetOf's value: let state-gen write it from +state:equal", nt.Obj().Name(), nt.Obj().Name())
	})
}

// generatedFile is the file state-gen writes in a package.
const generatedFile = "zz_generated.state.go"

// generatedAt returns whether pos, of the package or another, is in a file state-gen wrote.
func generatedAt(pass *analysis.Pass, pos token.Pos) bool {
	f := pass.Fset.File(pos)
	return f != nil && filepath.Base(f.Name()) == generatedFile
}
