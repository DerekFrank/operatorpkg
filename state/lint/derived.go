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
)

// checkDerivedWrites reports, outside the state package, tests included, an assignment to an entry's Derived or Notes
// or a part of either, or a delete or clear of one: e.Derived, e.Derived.X, through a pointer to the entry, through a
// local defined as &e.Derived or &e.Derived.X, or through a map or slice of a local copy of either, which shares the
// entry's, and the same of e.Notes. Only the Derivers the state package runs write Derived, and only its Notetakers
// Notes.
func checkDerivedWrites(c *checker) {
	if inState(c.pass.Pkg.Path()) {
		return
	}
	h := c.h
	c.in.Preorder([]ast.Node{(*ast.AssignStmt)(nil), (*ast.IncDecStmt)(nil), (*ast.CallExpr)(nil)}, func(n ast.Node) {
		var lhs []ast.Expr
		switch n := n.(type) {
		case *ast.AssignStmt:
			if n.Tok != token.DEFINE {
				lhs = n.Lhs
			}
		case *ast.IncDecStmt:
			lhs = []ast.Expr{n.X}
		case *ast.CallExpr:
			// delete and clear write the map or slice they're given, which a copy shares.
			if id, ok := ast.Unparen(n.Fun).(*ast.Ident); ok && len(n.Args) > 0 {
				if b, ok := c.pass.TypesInfo.Uses[id].(*types.Builtin); ok && (b.Name() == "delete" || b.Name() == "clear") {
					for _, part := range entryParts {
						if _, _, ok := h.entryPartRef(n.Args[0], part.name, 0, true); ok {
							c.reportf(n.Pos(), "%s writes an entry's %s: %s", types.ExprString(n), part.name, part.writers)
						}
					}
				}
			}
		}
		for _, l := range lhs {
			for _, part := range entryParts {
				if _, _, ok := h.entryPartWrite(l, part.name, 0); ok {
					c.reportf(l.Pos(), "%s writes an entry's %s: %s", types.ExprString(l), part.name, part.writers)
				}
			}
		}
	})
}

// entryParts are the parts of an entry only the state package writes, and who writes each.
var entryParts = []struct{ name, writers string }{
	{name: "Derived", writers: "only Derivers write Derived"},
	{name: "Notes", writers: "only Notetakers write Notes"},
}

// entryPartWrite returns the field of an entry's part named part, such as its Derived, an assignment to e writes, as
// D.X, and the entry, or the pointer to it, it writes through, if e is that part or a part of it: e.Derived.X, a local
// defined as &e.Derived or &e.Derived.X, or a part of one. The field is "" for e.Derived itself.
func (h *held) entryPartWrite(e ast.Expr, part string, depth int) (field string, base ast.Expr, ok bool) {
	return h.entryPartRef(e, part, depth, false)
}

// entryPartRef is entryPartWrite of e, shared is whether e is reached through a map, a slice or a pointer an
// assignment writes the contents of, which a local copy of the part shares with the entry.
func (h *held) entryPartRef(e ast.Expr, part string, depth int, shared bool) (field string, base ast.Expr, ok bool) {
	if depth > 8 {
		return "", nil, false
	}
	switch e := ast.Unparen(e).(type) {
	case *ast.SelectorExpr:
		s, isSel := h.pass.TypesInfo.Selections[e]
		if !isSel || s.Kind() != types.FieldVal {
			return "", nil, false
		}
		if s.Obj().Name() == part && named(s.Recv(), statePkg, "Entry") {
			return "", e.X, true
		}
		field, base, ok := h.entryPartRef(e.X, part, depth+1, shared)
		if ok && field == "" {
			field = typeKey(s.Recv()) + "." + e.Sel.Name
		}
		return field, base, ok
	case *ast.IndexExpr:
		_, isArray := h.pass.TypesInfo.TypeOf(e.X).Underlying().(*types.Array)
		return h.entryPartRef(e.X, part, depth+1, shared || !isArray)
	case *ast.StarExpr:
		return h.entryPartRef(e.X, part, depth+1, true)
	case *ast.Ident:
		v, isVar := h.pass.TypesInfo.ObjectOf(e).(*types.Var)
		if !isVar {
			return "", nil, false
		}
		d, has := h.defs[v]
		if !has || d.param || d.ranged || d.rhs == nil || d.index != 0 {
			return "", nil, false
		}
		if u, isAddr := ast.Unparen(d.rhs).(*ast.UnaryExpr); isAddr && u.Op == token.AND {
			return h.entryPartRef(u.X, part, depth+1, shared)
		}
		if shared {
			// A copy of the part shares its maps, slices and pointers with the entry.
			return h.entryPartRef(d.rhs, part, depth+1, shared)
		}
	}
	return "", nil, false
}

// typeKey names t, or what it points to, by its package path.
func typeKey(t types.Type) string {
	if p, ok := types.Unalias(t).(*types.Pointer); ok {
		t = p.Elem()
	}
	return types.TypeString(types.Unalias(t), func(p *types.Package) string { return p.Path() })
}
