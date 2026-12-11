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

// definition is where a local variable gets its value: the expression of an assignment or a declaration, the i-th of
// its results, or the range expression of a range statement's value. A parameter has none, and is held: its caller may
// pass a store's own object.
type definition struct {
	rhs   ast.Expr
	index int
	// ranged is whether rhs is the expression a range statement ranges over, of which the variable is an element.
	ranged bool
	param  bool
}

// definitions maps each local variable and parameter of the package's files to where it gets its value. A variable
// assigned more than once keeps its first definition.
func definitions(pass *analysis.Pass) map[*types.Var]definition {
	defs := map[*types.Var]definition{}
	add := func(ident ast.Expr, d definition) {
		id, ok := ident.(*ast.Ident)
		if !ok {
			return
		}
		v, ok := pass.TypesInfo.ObjectOf(id).(*types.Var)
		if !ok {
			return
		}
		if _, seen := defs[v]; !seen {
			defs[v] = d
		}
	}
	for _, f := range pass.Files {
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.FuncType:
				if n.Params != nil {
					for _, field := range n.Params.List {
						for _, name := range field.Names {
							add(name, definition{param: true})
						}
					}
				}
			case *ast.AssignStmt:
				for i, lhs := range n.Lhs {
					if len(n.Rhs) == len(n.Lhs) {
						add(lhs, definition{rhs: n.Rhs[i]})
					} else if len(n.Rhs) == 1 {
						add(lhs, definition{rhs: n.Rhs[0], index: i})
					}
				}
			case *ast.ValueSpec:
				for i, name := range n.Names {
					if len(n.Values) == len(n.Names) {
						add(name, definition{rhs: n.Values[i]})
					} else if len(n.Values) == 1 {
						add(name, definition{rhs: n.Values[0], index: i})
					}
				}
			case *ast.RangeStmt:
				if n.Value != nil {
					add(n.Value, definition{rhs: n.X, ranged: true})
				}
			}
			return true
		})
	}
	return defs
}

// Shared names what else hands out the objects a store holds, uncopied, besides a read of the state package that
// disables the deep copy: a consumer's own package that wraps its stores, say, whose functions return the entries they
// read, and whose values keep the objects of the entries they're built from. AnalyzersWith and AnalyzerWith follow it
// in every rule that follows the objects a store holds: clientwrite, statusconditions and heldwrite. A nil func names
// nothing.
type Shared struct {
	// Object reports whether e, an expression other than a local variable, such as a field selection or a call, is an
	// object a store holds, or a part of one: a field of a wrapper's value, say, or a view's accessor of the object it
	// views.
	Object func(pass *analysis.Pass, e ast.Expr) bool
	// Returns reports whether call returns what a store holds, uncopied: entries, whose Objects are a store's, or
	// objects, the pointers to which a range over what it returns yields.
	Returns func(pass *analysis.Pass, call *ast.CallExpr) bool
	// Exempt reports whether fn, a Set* method, writes no object a store holds, as the state package's own don't: one
	// of a wrapper's own types, say, whose fields Object names.
	Exempt func(pass *analysis.Pass, fn *types.Func) bool
}

func (s Shared) object(pass *analysis.Pass, e ast.Expr) bool {
	return s.Object != nil && s.Object(pass, e)
}

func (s Shared) returns(pass *analysis.Pass, call *ast.CallExpr) bool {
	return s.Returns != nil && s.Returns(pass, call)
}

func (s Shared) exempt(pass *analysis.Pass, fn *types.Func) bool {
	return s.Exempt != nil && s.Exempt(pass, fn)
}

// held decides whether an expression is an object a store holds, which a client write or StatusConditions() would
// change for every reader.
type held struct {
	pass *analysis.Pass
	defs map[*types.Var]definition
	// shared names what else hands out a store's objects.
	shared Shared
	// assigns, if set, is every assignment of each local, for checkHeldWrites to read a local as its last assignment
	// before its use.
	assigns map[*types.Var][]assignment
}

func newHeld(pass *analysis.Pass, shared Shared) *held {
	return &held{pass: pass, defs: definitions(pass), shared: shared}
}

// object returns whether e is an object a store holds: the Object of an entry a read returned without a copy, of an
// entry a function was passed or a struct field holds, one Shared's Object names, a pointer a range over what a call
// Shared's Returns names yields, or a local variable holding one of those.
func (h *held) object(e ast.Expr) bool { return h.objectDepth(e, 0) }

func (h *held) objectDepth(e ast.Expr, depth int) bool {
	if depth > 8 {
		return false
	}
	e = ast.Unparen(e)
	if _, local := e.(*ast.Ident); !local && h.shared.object(h.pass, e) {
		return true
	}
	switch e := e.(type) {
	case *ast.SelectorExpr:
		s, ok := h.pass.TypesInfo.Selections[e]
		if !ok || s.Kind() != types.FieldVal || s.Obj().Pkg() == nil || s.Obj().Pkg().Path() != statePkg {
			return false
		}
		return s.Obj().Name() == "Object" && h.sharedEntry(e.X, depth+1)
	case *ast.Ident:
		v, ok := h.pass.TypesInfo.ObjectOf(e).(*types.Var)
		if !ok {
			return false
		}
		d, ok := h.defs[v]
		if !ok || d.param || d.rhs == nil {
			return false
		}
		if d.ranged {
			return h.rangedObject(v, d, depth+1)
		}
		return d.index == 0 && h.objectDepth(d.rhs, depth+1)
	}
	return false
}

// rangedObject returns whether v, a range statement's value d defines, is an object a store holds: a pointer, which
// what a call Shared's Returns names returned holds.
func (h *held) rangedObject(v *types.Var, d definition, depth int) bool {
	_, ptr := types.Unalias(v.Type()).(*types.Pointer)
	return ptr && h.returned(d.rhs, depth)
}

// returned returns whether e is what a call Shared's Returns names returned, an element of it, or a local defined as
// either.
func (h *held) returned(e ast.Expr, depth int) bool {
	if depth > 8 {
		return false
	}
	switch e := ast.Unparen(e).(type) {
	case *ast.CallExpr:
		return h.shared.returns(h.pass, e)
	case *ast.IndexExpr:
		return h.returned(e.X, depth+1)
	case *ast.Ident:
		v, ok := h.pass.TypesInfo.ObjectOf(e).(*types.Var)
		if !ok {
			return false
		}
		if d, ok := h.defs[v]; ok && !d.param && d.rhs != nil {
			return h.returned(d.rhs, depth+1)
		}
	}
	return false
}

// sharedEntry returns whether e is a state.Entry, or holds entries, whose objects are a store's own: one a read
// returned with client.UnsafeDisableDeepCopy, or a call Shared's Returns names returned; a parameter, which a caller may pass from one; a field of a struct built
// from shared reads; or an element of any of those. An entry a read returned as a copy is the caller's own.
func (h *held) sharedEntry(e ast.Expr, depth int) bool {
	if depth > 8 {
		return false
	}
	switch e := ast.Unparen(e).(type) {
	case *ast.Ident:
		v, ok := h.pass.TypesInfo.ObjectOf(e).(*types.Var)
		if !ok {
			return false
		}
		d, ok := h.defs[v]
		if !ok || d.param {
			return holdsEntry(v.Type())
		}
		if d.rhs == nil {
			return false
		}
		if call, ok := ast.Unparen(d.rhs).(*ast.CallExpr); ok {
			return h.sharedRead(call)
		}
		return h.sharedEntry(d.rhs, depth+1)
	case *ast.SelectorExpr:
		if s, ok := h.pass.TypesInfo.Selections[e]; ok && s.Kind() == types.FieldVal {
			return holdsEntry(s.Type())
		}
	case *ast.IndexExpr:
		return h.sharedEntry(e.X, depth+1)
	case *ast.CallExpr:
		return h.sharedRead(e)
	}
	return false
}

// sharedRead returns whether a call returns entries whose objects are a store's own: a Get or List of the state
// package, of a store, Reader or Index, passed client.UnsafeDisableDeepCopy, or a call Shared's Returns names.
func (h *held) sharedRead(call *ast.CallExpr) bool {
	if h.shared.returns(h.pass, call) {
		return true
	}
	fn, ok := typeutil.Callee(h.pass.TypesInfo, call).(*types.Func)
	if !ok || fn.Pkg() == nil || fn.Pkg().Path() != statePkg {
		return false
	}
	return (fn.Name() == "Get" || fn.Name() == "List") && h.disablesDeepCopy(call)
}

// disablesDeepCopy returns whether one of call's options is client.UnsafeDisableDeepCopy.
func (h *held) disablesDeepCopy(call *ast.CallExpr) bool {
	for _, arg := range options(h.pass, call) {
		sel, ok := ast.Unparen(arg).(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "UnsafeDisableDeepCopy" {
			continue
		}
		if obj := h.pass.TypesInfo.ObjectOf(sel.Sel); obj != nil && obj.Pkg() != nil && obj.Pkg().Path() == clientPkg {
			return true
		}
	}
	return false
}

// options returns the arguments of call that are its variadic options, such as a Get's or a List's: a store's or a
// Reader's List(opts...) and Get(key, opts...), and an Index's List(store, v, opts...). A call that spreads a slice
// into them, or of a func that takes none, has none.
func options(pass *analysis.Pass, call *ast.CallExpr) []ast.Expr {
	sig, ok := types.Unalias(pass.TypesInfo.TypeOf(call.Fun)).(*types.Signature)
	if !ok || !sig.Variadic() || call.Ellipsis.IsValid() {
		return nil
	}
	if first := sig.Params().Len() - 1; len(call.Args) > first {
		return call.Args[first:]
	}
	return nil
}

// holdsEntry returns whether t is a state.Entry, or a pointer, slice, array or map of them.
func holdsEntry(t types.Type) bool {
	for {
		switch u := types.Unalias(t).(type) {
		case *types.Pointer:
			t = u.Elem()
		case *types.Slice:
			t = u.Elem()
		case *types.Array:
			t = u.Elem()
		case *types.Map:
			t = u.Elem()
		case *types.Named:
			return u.Obj().Pkg() != nil && u.Obj().Pkg().Path() == statePkg && u.Obj().Name() == "Entry"
		default:
			return false
		}
	}
}
