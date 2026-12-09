package gen

import (
	"go/ast"
	"go/token"
	"go/types"
	"path/filepath"
	"slices"
	"strings"
)

const (
	markerPrefix = "+state:"
	holdsMarker  = "+state:holds"
)

// marked is a type and its markers, at most one of each kind.
type marked struct {
	obj     *types.TypeName
	st      *types.Struct
	equal   *marker
	derived *marker
	subset  *marker
	// contribution is the type's +state:contribution, and contrib what it resolves to.
	contribution *marker
	contrib      *contribution
	// holds are the fields of a +state:derived struct marked +state:holds, and their markers.
	holds map[*types.Var]fieldMarker
}

// hasEqual reports whether the generated file declares the type's Equal.
func (m *marked) hasEqual() bool { return m.equal != nil || m.subset != nil || m.contribution != nil }

// marker is one +state: comment line.
type marker struct {
	pos token.Pos
	// kind is a contribution marker's kind.
	kind string
	// opts are a derived or contribution marker's key=value options, and a subset marker's store=.
	opts map[string]string
	// paths are a subset marker's paths, in order.
	paths []string
}

// markers returns the package's marked types in source order, reporting markers that are malformed or mark a type
// that can't have them.
func (g *pkgGen) markers() []*marked {
	files := slices.Clone(g.pkg.Syntax)
	slices.SortFunc(files, func(a, b *ast.File) int {
		return strings.Compare(g.pkg.Fset.Position(a.Package).Filename, g.pkg.Fset.Position(b.Package).Filename)
	})
	var out []*marked
	// seen are the marker comments of types and fields, each of which marks what it's on.
	seen := map[*ast.Comment]bool{}
	for _, f := range files {
		if filepath.Base(g.pkg.Fset.Position(f.Package).Filename) == g.cfg.OutputFile {
			continue
		}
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
				if m := g.markType(ts, doc, seen); m != nil {
					out = append(out, m)
				}
			}
		}
		// A marker anywhere else does nothing, which is a mistake to report.
		for _, cg := range f.Comments {
			for _, c := range cg.List {
				if text, ok := markerText(c); ok && !seen[c] {
					g.errorf(c.Pos(), "%s is not in the doc comment of a type declaration, nor a %s of a struct field", text, holdsMarker)
				}
			}
		}
	}
	return out
}

func markerText(c *ast.Comment) (string, bool) {
	text, ok := strings.CutPrefix(c.Text, "//")
	if !ok {
		return "", false
	}
	text = strings.TrimSpace(text)
	return text, strings.HasPrefix(text, markerPrefix)
}

// fieldMarker is a +state:holds of a field, by name, and its source key type expression, empty for the store's key.
type fieldMarker struct {
	name   string
	pos    token.Pos
	source string
}

// markType returns ts's markers, of the type and of its fields, nil for none.
func (g *pkgGen) markType(ts *ast.TypeSpec, doc *ast.CommentGroup, seen map[*ast.Comment]bool) *marked {
	m := &marked{}
	found := false
	if doc != nil {
		for _, c := range doc.List {
			text, ok := markerText(c)
			if !ok {
				continue
			}
			seen[c], found = true, true
			if text == holdsMarker {
				g.errorf(c.Pos(), "%s marks a field of a +state:derived struct, not a type", holdsMarker)
				continue
			}
			g.parseMarker(m, c.Pos(), strings.TrimPrefix(text, markerPrefix))
		}
	}
	var holds []fieldMarker
	if st, ok := ts.Type.(*ast.StructType); ok {
		for _, f := range st.Fields.List {
			for _, cg := range []*ast.CommentGroup{f.Doc, f.Comment} {
				if cg == nil {
					continue
				}
				for _, c := range cg.List {
					text, ok := markerText(c)
					if !ok {
						continue
					}
					seen[c], found = true, true
					switch {
					case text == holdsMarker:
						for _, name := range fieldNames(f) {
							holds = append(holds, fieldMarker{name: name, pos: c.Pos()})
						}
					case strings.HasPrefix(text, holdsMarker+",source="):
						source := strings.TrimPrefix(text, holdsMarker+",source=")
						for _, name := range fieldNames(f) {
							holds = append(holds, fieldMarker{name: name, pos: c.Pos(), source: source})
						}
					case strings.HasPrefix(text, holdsMarker):
						g.errorf(c.Pos(), "%s takes only source=<KeyType>", holdsMarker)
					default:
						g.errorf(c.Pos(), "%s marks a type; a field takes only %s", text, holdsMarker)
					}
				}
			}
		}
	}
	if !found {
		return nil
	}
	obj, _ := g.pkg.TypesInfo.Defs[ts.Name].(*types.TypeName)
	if obj == nil {
		g.errorf(ts.Pos(), "type %s didn't type-check: %s", ts.Name.Name, g.typeErr)
		return nil
	}
	m.obj = obj
	switch {
	case ts.Assign.IsValid():
		g.errorf(ts.Pos(), "+state markers mark a defined struct type, and %s is an alias", ts.Name.Name)
		return nil
	case ts.TypeParams != nil:
		g.errorf(ts.Pos(), "+state markers mark a non-generic struct type, and %s is generic", ts.Name.Name)
		return nil
	}
	st, ok := obj.Type().Underlying().(*types.Struct)
	if !ok {
		g.errorf(ts.Pos(), "+state markers mark a struct type, and %s is a %s", ts.Name.Name, g.typeString(obj.Type().Underlying()))
		return nil
	}
	m.st = st
	m.holds = map[*types.Var]fieldMarker{}
	for _, h := range holds {
		if m.derived == nil {
			g.errorf(h.pos, "%s marks a field of a +state:derived struct, and %s has no +state:derived", holdsMarker, obj.Name())
			continue
		}
		for i := range st.NumFields() {
			if f := st.Field(i); f.Name() == h.name && f.Name() != "_" {
				m.holds[f] = h
			}
		}
	}
	return m
}

// fieldNames returns the names of the fields f declares: its names, or its embedded type's name.
func fieldNames(f *ast.Field) []string {
	if len(f.Names) > 0 {
		names := make([]string, len(f.Names))
		for i, n := range f.Names {
			names[i] = n.Name
		}
		return names
	}
	t := f.Type
	for {
		switch e := t.(type) {
		case *ast.StarExpr:
			t = e.X
		case *ast.IndexExpr:
			t = e.X
		case *ast.IndexListExpr:
			t = e.X
		case *ast.SelectorExpr:
			return []string{e.Sel.Name}
		case *ast.Ident:
			return []string{e.Name}
		default:
			return nil
		}
	}
}

// parseMarker parses one marker, the text after "+state:", onto m.
func (g *pkgGen) parseMarker(m *marked, pos token.Pos, text string) {
	name, sep, args := text, byte(0), ""
	if i := strings.IndexAny(text, ":="); i >= 0 {
		name, sep, args = text[:i], text[i], text[i+1:]
	}
	hasArgs := sep != 0
	set := func(slot **marker, mk *marker) {
		if *slot != nil {
			g.errorf(pos, "duplicate +state:%s marker; the first is at %s", name, g.pkg.Fset.Position((*slot).pos))
			return
		}
		*slot = mk
	}
	switch name {
	case "equal":
		if hasArgs {
			g.errorf(pos, "+state:equal takes no arguments")
			return
		}
		set(&m.equal, &marker{pos: pos})
	case "derived":
		if sep == '=' {
			g.errorf(pos, "+state:derived takes its options after a colon: +state:derived:key=K,object=O")
			return
		}
		opts, ok := g.parseOpts(pos, "derived", args, []string{"store", "key", "object"})
		if !ok {
			return
		}
		for _, req := range []string{"key", "object"} {
			if opts[req] == "" {
				g.errorf(pos, "+state:derived needs %s=", req)
				return
			}
		}
		if s, ok := opts["store"]; ok && !token.IsIdentifier(s) {
			g.errorf(pos, "+state:derived store=%q is not an identifier", s)
			return
		}
		set(&m.derived, &marker{pos: pos, opts: opts})
	case "subset":
		if sep != '=' || strings.TrimSpace(args) == "" {
			g.errorf(pos, "+state:subset needs its paths: +state:subset=Object.A.B,Derived.C")
			return
		}
		mk := &marker{pos: pos, opts: map[string]string{}}
		for _, item := range strings.Split(args, ",") {
			item = strings.TrimSpace(item)
			if store, ok := strings.CutPrefix(item, "store="); ok {
				if _, dup := mk.opts["store"]; dup {
					g.errorf(pos, "+state:subset has store= twice")
					return
				}
				mk.opts["store"] = store
				continue
			}
			if strings.Contains(item, "=") {
				g.errorf(pos, "+state:subset has an unknown option %q; it takes paths and store=", item)
				return
			}
			mk.paths = append(mk.paths, item)
		}
		set(&m.subset, mk)
	case "contribution":
		kindName, rest, _ := strings.Cut(args, ",")
		kindName = strings.TrimSpace(kindName)
		if sep != '=' || kindName == "" {
			g.errorf(pos, "+state:contribution needs its kind: +state:contribution=sum, count, value, keyed or latest")
			return
		}
		opts, ok := g.parseOpts(pos, "contribution", rest, []string{"into", "by", "tiebreak", "count"})
		if !ok {
			return
		}
		set(&m.contribution, &marker{pos: pos, kind: kindName, opts: opts})
	default:
		g.errorf(pos, "unknown marker +state:%s; the markers are +state:equal, +state:derived, +state:subset, "+
			"+state:contribution, and %s on a field", name, holdsMarker)
	}
}

// splitOpts splits comma-separated options, rejoining a piece without "=" to the one before it, so that a type's
// own commas, such as state.Map[string, V]'s, stay in its option.
func splitOpts(args string) []string {
	var out []string
	for _, piece := range strings.Split(args, ",") {
		if len(out) > 0 && !strings.Contains(piece, "=") {
			out[len(out)-1] += "," + piece
			continue
		}
		out = append(out, piece)
	}
	return out
}

// parseOpts parses comma-separated key=value options, each of known at most once.
func (g *pkgGen) parseOpts(pos token.Pos, marker, args string, known []string) (map[string]string, bool) {
	opts := map[string]string{}
	if strings.TrimSpace(args) == "" {
		return opts, true
	}
	for _, item := range splitOpts(args) {
		k, v, ok := strings.Cut(strings.TrimSpace(item), "=")
		switch {
		case !ok:
			g.errorf(pos, "+state:%s option %q is not key=value", marker, item)
			return nil, false
		case !slices.Contains(known, k):
			g.errorf(pos, "+state:%s has an unknown option %q; its options are %s", marker, k, strings.Join(known, ", "))
			return nil, false
		}
		if _, dup := opts[k]; dup {
			g.errorf(pos, "+state:%s has %s= twice", marker, k)
			return nil, false
		}
		opts[k] = strings.TrimSpace(v)
	}
	return opts, true
}
