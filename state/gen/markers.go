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
	markerPrefix  = "+state:"
	permitsMarker = "+state:permits"
	notesMarker   = "+state:notes"
	// fieldMarkers names the markers a field takes, for a message.
	fieldMarkers = permitsMarker + " or " + notesMarker
)

// fieldMarkerOf returns the field marker text is, +state:permits or +state:notes, and what follows it.
func fieldMarkerOf(text string) (string, string, bool) {
	for _, m := range []string{permitsMarker, notesMarker} {
		if rest, ok := strings.CutPrefix(text, m); ok {
			return m, rest, true
		}
	}
	return "", "", false
}

// marked is a type and its markers, at most one of each kind.
type marked struct {
	obj     *types.TypeName
	st      *types.Struct
	equal   *marker
	derived *marker
	// contribution is the type's +state:contribution, and contrib what it resolves to.
	contribution *marker
	contrib      *contribution
	// writers are the fields of a +state:derived struct marked +state:permits, or of a Notes struct marked
	// +state:notes, and their markers.
	writers map[*types.Var]fieldMarker
	// notes is whether the type is a Notes struct: one with a field marked +state:notes, which a +state:derived names
	// with notes=.
	notes bool
}

// hasEqual reports whether the generated file declares the type's Equal.
func (m *marked) hasEqual() bool { return m.equal != nil || m.contribution != nil }

// marker is one +state: comment line.
type marker struct {
	pos token.Pos
	// kind is a contribution marker's kind.
	kind string
	// opts are a derived or contribution marker's key=value options.
	opts map[string]string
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
					g.errorf(c.Pos(), "%s is not in the doc comment of a type declaration, nor a %s of a struct field", text, fieldMarkers)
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

// fieldMarker is a +state:permits or +state:notes of a field, by name, which marker it is, a permit field's source key
// type expression, empty for the store's key, and a note field's contribution type expression, empty for the default.
type fieldMarker struct {
	name         string
	pos          token.Pos
	marker       string
	source       string
	contribution string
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
			if fm, _, ok := fieldMarkerOf(text); ok {
				g.errorf(c.Pos(), "%s marks a field, not a type", fm)
				continue
			}
			g.parseMarker(m, c.Pos(), strings.TrimPrefix(text, markerPrefix))
		}
	}
	var writers []fieldMarker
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
					fm, rest, ok := fieldMarkerOf(text)
					switch {
					case !ok:
						g.errorf(c.Pos(), "%s marks a type; a field takes only %s", text, fieldMarkers)
					case rest == "":
						for _, name := range fieldNames(f) {
							writers = append(writers, fieldMarker{name: name, pos: c.Pos(), marker: fm})
						}
					case fm == permitsMarker && strings.HasPrefix(rest, ",source="):
						source := strings.TrimPrefix(rest, ",source=")
						for _, name := range fieldNames(f) {
							writers = append(writers, fieldMarker{name: name, pos: c.Pos(), marker: fm, source: source})
						}
					case fm == notesMarker && strings.HasPrefix(rest, ",contribution="):
						contribution := strings.TrimPrefix(rest, ",contribution=")
						for _, name := range fieldNames(f) {
							writers = append(writers, fieldMarker{name: name, pos: c.Pos(), marker: fm, contribution: contribution})
						}
					case fm == permitsMarker:
						g.errorf(c.Pos(), "%s takes only source=<KeyType>", fm)
					default:
						g.errorf(c.Pos(), "%s takes only contribution=<Type>", fm)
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
	m.writers = map[*types.Var]fieldMarker{}
	for _, h := range writers {
		switch {
		case h.marker == notesMarker && m.derived != nil:
			g.errorf(h.pos, "%s marks a field of a kind's Notes struct, and %s is its +state:derived struct, whose fields "+
				"a rebuild from the objects reproduces: move %s.%s to the struct its notes= names", h.marker, obj.Name(), obj.Name(), h.name)
			continue
		case h.marker == notesMarker:
			m.notes = true
		case m.derived == nil:
			g.errorf(h.pos, "%s marks a field of a +state:derived struct, and %s has no +state:derived", h.marker, obj.Name())
			continue
		}
		for i := range st.NumFields() {
			if f := st.Field(i); f.Name() == h.name && f.Name() != "_" {
				if prev, ok := m.writers[f]; ok {
					g.errorf(h.pos, "%s marks field %s.%s, which %s marks already: a field has one kind of writer", h.marker, obj.Name(), f.Name(), prev.marker)
					continue
				}
				m.writers[f] = h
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
		opts, ok := g.parseOpts(pos, "derived", args, []string{"store", "key", "object", "notes"})
		if !ok {
			return
		}
		for _, req := range []string{"key", "object"} {
			if opts[req] == "" {
				g.errorf(pos, "+state:derived needs %s=", req)
				return
			}
		}
		for _, opt := range []string{"store", "notes"} {
			if s, ok := opts[opt]; ok && !token.IsIdentifier(s) {
				g.errorf(pos, "+state:derived %s=%q is not an identifier", opt, s)
				return
			}
		}
		set(&m.derived, &marker{pos: pos, opts: opts})
	case "contribution":
		kindName, rest, _ := strings.Cut(args, ",")
		kindName = strings.TrimSpace(kindName)
		if sep != '=' || kindName == "" {
			g.errorf(pos, "+state:contribution needs its kind: +state:contribution=sum, value or latest")
			return
		}
		opts, ok := g.parseOpts(pos, "contribution", rest, []string{"into", "by", "tiebreak", "count"})
		if !ok {
			return
		}
		set(&m.contribution, &marker{pos: pos, kind: kindName, opts: opts})
	default:
		g.errorf(pos, "unknown marker +state:%s; the markers are +state:equal, +state:derived, "+
			"+state:contribution, and %s on a field", name, fieldMarkers)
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
