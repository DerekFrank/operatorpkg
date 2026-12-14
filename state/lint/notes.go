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
	"golang.org/x/tools/go/types/typeutil"
)

// Notes' names in the state package.
const (
	noteFieldType    = "NoteField"
	notetakerOf      = "NotetakerOf"
	invalidatedBy    = "InvalidatedBy"
	sinceOption      = "Since"
	jotMethod        = "Jot"
	notetakerTypeArg = 5 // C, a NoteField's or a Notetaker's contribution type argument
)

// invalidates is the fact of a variable or field a NotetakerOf is assigned to: whether it was built with InvalidatedBy,
// so that each Jot of it takes Since, and only then.
type invalidates struct{ By bool }

func (*invalidates) AFact() {}
func (f *invalidates) String() string {
	if f.By {
		return "invalidatedBy"
	}
	return "uninvalidated"
}

// noteContributions returns the package's named types that are the contribution C of a NoteField or a Notetaker the
// package names, and not the contribution of anything else of the state package it names: a note's contribution, which
// its Notetaker folds in, merging or replacing, under its own laws rather than a Deriver's.
func noteContributions(pass *analysis.Pass) map[*types.TypeName]bool {
	notes, others := map[*types.TypeName]bool{}, map[*types.TypeName]bool{}
	visit := func(t types.Type) {
		n, ok := types.Unalias(t).(*types.Named)
		if !ok || n.Obj().Pkg() == nil || n.Obj().Pkg().Path() != statePkg || n.TypeArgs() == nil {
			return
		}
		args := n.TypeArgs()
		for i := range args.Len() {
			arg, ok := types.Unalias(args.At(i)).(*types.Named)
			if !ok || arg.Obj().Pkg() != pass.Pkg {
				continue
			}
			note := n.Obj().Name() == noteFieldType || n.Obj().Name() == "Notetaker"
			switch {
			case note && i == notetakerTypeArg:
				notes[arg.Origin().Obj()] = true
			case note && i == notetakerTypeArg-1:
				// The note's field type F, which a contribution of itself is too.
			default:
				others[arg.Origin().Obj()] = true
			}
		}
	}
	for _, tv := range pass.TypesInfo.Types {
		visit(tv.Type)
	}
	for _, obj := range pass.TypesInfo.Defs {
		if obj != nil {
			visit(obj.Type())
		}
	}
	for tn := range others {
		delete(notes, tn)
	}
	return notes
}

// checkPureNotes reports, outside tests, a note contribution's Update and an InvalidatedBy sub that read a store or the
// clock: each runs under the store's lock, Update on the field the store holds and the previous Jot, and the sub on
// the entries a Jot compares, so each is a function of what it's given alone, and a Jot's caller reads the clock, as
// an Until's deadline or a contribution's field, before it Jots.
func checkPureNotes(c *checker) {
	pass := c.pass
	for tn := range noteContributions(pass) {
		n := tn.Type().(*types.Named)
		for i := range n.NumMethods() {
			m := n.Method(i)
			if m.Name() != "Update" || isTest(pass, m.Pos()) {
				continue
			}
			if decl := funcDecl(pass, m); decl != nil && decl.Body != nil {
				c.impure(decl.Body, "the Update of "+tn.Name()+", a note's contribution,")
			}
		}
	}
	c.in.WithStack([]ast.Node{(*ast.CallExpr)(nil)}, func(n ast.Node, push bool, stack []ast.Node) bool {
		if !push || isTest(pass, n.Pos()) {
			return true
		}
		call := n.(*ast.CallExpr)
		if !stateFunc(pass, call, invalidatedBy) || len(call.Args) != 1 {
			return true
		}
		if _, body := funcOf(pass, call.Args[0], stack); body != nil {
			c.impure(body, "the sub of state.InvalidatedBy")
		}
		return true
	})
}

// impure reports each read of a store or the clock in body, what's.
func (c *checker) impure(body *ast.BlockStmt, what string) {
	pass := c.pass
	ast.Inspect(body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		fn, ok := typeutil.Callee(pass.TypesInfo, call).(*types.Func)
		if !ok || fn.Pkg() == nil {
			return true
		}
		recv := fn.Type().(*types.Signature).Recv()
		switch {
		case recv != nil && fn.Pkg().Path() == statePkg && storeReads[fn.Name()]:
			c.reportf(call.Pos(), "%s reads a store through %s: it runs under the store's lock on what it's given, so it reads nothing else", what, types.ExprString(call.Fun))
		case recv == nil && fn.Pkg().Path() == "time" && (fn.Name() == "Now" || fn.Name() == "Since" || fn.Name() == "Until"),
			recv != nil && fn.Name() == "Now":
			c.reportf(call.Pos(), "%s reads the clock through %s: it runs under the store's lock on what it's given, so read the clock before the Jot and pass the time in", what, types.ExprString(call.Fun))
		}
		return true
	})
}

// checkNotetakers exports the invalidates fact of each variable or field a NotetakerOf is assigned to, and reports,
// outside the state package and tests, a second NotetakerOf of a note field, which has one Notetaker, and a Jot whose
// Since doesn't match its Notetaker: one without Since of a Notetaker built with InvalidatedBy, or one with Since of a
// Notetaker built without, each of which panics. A NotetakerOf whose options are spread, or a Jot whose options are,
// isn't checked; nor is a Jot of a Notetaker the package can't trace to the NotetakerOf it's assigned from.
func checkNotetakers(c *checker) {
	pass := c.pass
	if inState(pass.Pkg.Path()) {
		return
	}
	built := map[types.Object]bool{}
	fields := map[types.Object]ast.Expr{}
	c.in.WithStack([]ast.Node{(*ast.CallExpr)(nil)}, func(n ast.Node, push bool, stack []ast.Node) bool {
		call := n.(*ast.CallExpr)
		if !push || isTest(pass, call.Pos()) || !stateFunc(pass, call, notetakerOf) || len(call.Args) == 0 {
			return true
		}
		if field := handleOf(pass, call.Args[0]); field != nil {
			if prev, ok := fields[field]; ok {
				c.reportf(call.Pos(), "a second NotetakerOf %s, which NotetakerOf %s at %s makes already: a note field has one Notetaker, which every Jot of it goes through",
					types.ExprString(call.Args[0]), types.ExprString(prev), pass.Fset.Position(prev.Pos()))
			} else {
				fields[field] = call.Args[0]
			}
		}
		if call.Ellipsis.IsValid() {
			return true
		}
		by := false
		for _, opt := range call.Args[1:] {
			if opt, ok := ast.Unparen(opt).(*ast.CallExpr); ok && stateFunc(pass, opt, invalidatedBy) {
				by = true
			}
		}
		if obj := assignedTo(pass, call, stack); obj != nil {
			built[obj] = by
			if obj.Pkg() == pass.Pkg && (obj.Parent() == pass.Pkg.Scope() || isField(obj)) {
				pass.ExportObjectFact(obj, &invalidates{By: by})
			}
		}
		return true
	})
	c.in.Preorder([]ast.Node{(*ast.CallExpr)(nil)}, func(n ast.Node) {
		call := n.(*ast.CallExpr)
		if isTest(pass, call.Pos()) || call.Ellipsis.IsValid() {
			return
		}
		fn, ok := typeutil.Callee(pass.TypesInfo, call).(*types.Func)
		if !ok || fn.Name() != jotMethod || fn.Pkg() == nil || fn.Pkg().Path() != statePkg {
			return
		}
		sel, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr)
		if !ok {
			return
		}
		obj := objectOf(pass, sel.X)
		if obj == nil {
			return
		}
		by, ok := built[obj]
		if !ok {
			var fact invalidates
			if !pass.ImportObjectFact(obj, &fact) {
				return
			}
			by = fact.By
		}
		since := false
		for _, opt := range call.Args[min(2, len(call.Args)):] {
			if opt, ok := ast.Unparen(opt).(*ast.CallExpr); ok && stateFunc(pass, opt, sinceOption) {
				since = true
			}
		}
		switch {
		case by && !since:
			c.reportf(call.Pos(), "a Jot of %s, which InvalidatedBy builds, without Since: pass Since of the entry the note was decided on", types.ExprString(sel.X))
		case !by && since:
			c.reportf(call.Pos(), "a Jot of %s Since an entry, which no InvalidatedBy builds: nothing compares it, so build the Notetaker InvalidatedBy what invalidates the note, or drop Since", types.ExprString(sel.X))
		}
	})
}

// handleOf returns the variable or field a note field's handle expression names, such as Fields.Drift's Drift.
func handleOf(pass *analysis.Pass, e ast.Expr) types.Object {
	switch e := ast.Unparen(e).(type) {
	case *ast.Ident:
		return pass.TypesInfo.Uses[e]
	case *ast.SelectorExpr:
		return pass.TypesInfo.Uses[e.Sel]
	}
	return nil
}

// isField returns whether obj is a struct field.
func isField(obj types.Object) bool {
	v, ok := obj.(*types.Var)
	return ok && v.IsField()
}
