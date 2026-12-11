package gen

import (
	"bytes"
	"fmt"
	"go/types"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const timePath = "time"

// contribution is a +state:contribution, resolved: what its type T folds into, F, and how.
type contribution struct {
	kind string
	into types.Type
	// covers is whether T has its own Covers, which the generated code leaves it.
	covers bool

	// terms are a sum's fields, each added to F's field of its name.
	terms []sumTerm

	// by, tiebreak and count are a latest's order, its identity, and F's count field, empty for none.
	by, tiebreak *types.Var
	count        string
	// sampled are a latest's fields, each copied into F's of its name, ignoring case, by intoName.
	sampled  []*types.Var
	intoName map[string]string
}

// sumTerm is one field of a sum: into is F's field it adds to; conv is the type its value converts to, empty if it's
// F's own.
type sumTerm struct {
	field *types.Var
	into  string
	conv  string
}

// contributionKinds are the kinds of +state:contribution and the options each takes.
var contributionKinds = map[string][]string{
	"sum":    {"into"},
	"value":  {},
	"latest": {"into", "by", "tiebreak", "count"},
}

// contributionOf resolves m's +state:contribution, reporting a kind that's unknown or doesn't fit its types.
func (g *pkgGen) contributionOf(m *marked) *contribution {
	mk := m.contribution
	name := m.obj.Name()
	allowed, ok := contributionKinds[mk.kind]
	if !ok {
		g.errorf(mk.pos, "+state:contribution=%s is no kind; the kinds are latest, sum and value", mk.kind)
		return nil
	}
	opts := make([]string, 0, len(mk.opts))
	for opt := range mk.opts {
		opts = append(opts, opt)
	}
	slices.Sort(opts)
	for _, opt := range opts {
		if !slices.Contains(allowed, opt) {
			g.errorf(mk.pos, "+state:contribution=%s takes no %s=", mk.kind, opt)
			return nil
		}
	}
	c := &contribution{kind: mk.kind, into: m.obj.Type()}
	if n, ok := m.obj.Type().(*types.Named); ok {
		for i := range n.NumMethods() {
			switch fn := n.Method(i); fn.Name() {
			case "Update":
				g.errorf(m.obj.Pos(), "%s has its own Update method, at %s; remove it, or the +state:contribution that generates one",
					name, g.pkg.Fset.Position(fn.Pos()))
				return nil
			case "Covers":
				c.covers = true
			}
		}
	}
	if expr, ok := mk.opts["into"]; ok {
		if c.into, ok = g.resolveType(mk.pos, m.obj.Pos(), "contribution", "into", expr); !ok {
			return nil
		}
	} else if mk.kind == "latest" {
		g.errorf(mk.pos, "+state:contribution=%s needs into=, the type it folds into", mk.kind)
		return nil
	}
	var fields []*types.Var
	for i := range m.st.NumFields() {
		f := m.st.Field(i)
		if f.Name() == "_" {
			g.errorf(f.Pos(), "field %d of %s is blank; a contribution's fields each contribute", i, name)
			return nil
		}
		if g.invalid(f.Type(), f.Pos(), "field "+name+"."+f.Name()) {
			return nil
		}
		fields = append(fields, f)
	}
	fail := func(format string, args ...any) *contribution {
		g.errorf(mk.pos, "+state:contribution=%s of %s: %s", mk.kind, name, fmt.Sprintf(format, args...))
		return nil
	}
	switch mk.kind {
	case "sum":
		return g.sumOf(c, m, fields, fail)
	case "value":
		return c
	default:
		return g.latestOf(c, m, fields, fail)
	}
}

// sumOf resolves a sum, whose fields add to F's of their names.
func (g *pkgGen) sumOf(c *contribution, m *marked, fields []*types.Var, fail func(string, ...any) *contribution) *contribution {
	if len(fields) == 0 {
		return fail("it has no fields to add")
	}
	self := types.Identical(c.into, m.obj.Type())
	into, ok := c.into.Underlying().(*types.Struct)
	if !ok {
		return fail("a sum adds to a struct with fields of its fields' names, and %s is not one; a sum into a number is a state.Sum",
			g.typeString(c.into))
	}
	for _, f := range fields {
		term := sumTerm{field: f, into: f.Name()}
		target := f.Type()
		if !self {
			match, n := matchField(into, f.Name())
			switch {
			case n > 1:
				return fail("%s has %d fields that field %s matches, ignoring case", g.typeString(c.into), n, f.Name())
			case match == nil:
				return fail("%s has no field %s to add field %s to", g.typeString(c.into), upperFirst(f.Name()), f.Name())
			}
			term.into, target = match.Name(), match.Type()
		}
		tb, ok1 := f.Type().Underlying().(*types.Basic)
		fb, ok2 := target.Underlying().(*types.Basic)
		if !ok1 || !ok2 || tb.Info()&types.IsNumeric == 0 || !types.Identical(tb, fb) {
			return fail("field %s, a %s, doesn't add to a %s: a sum adds numbers of one underlying type",
				f.Name(), g.typeString(f.Type()), g.typeString(target))
		}
		if !types.Identical(f.Type(), target) {
			term.conv = g.typeString(target)
		}
		c.terms = append(c.terms, term)
	}
	return c
}

func isInteger(t types.Type) bool {
	b, ok := t.Underlying().(*types.Basic)
	return ok && b.Info()&types.IsInteger != 0
}

func isOrdered(t types.Type) bool {
	b, ok := t.Underlying().(*types.Basic)
	return ok && b.Info()&types.IsOrdered != 0
}

func upperFirst(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	return string(unicode.ToUpper(r)) + s[n:]
}

// latestOf resolves a latest, whose fields sample the newest contribution into F's fields of their names, ignoring
// case.
func (g *pkgGen) latestOf(c *contribution, m *marked, fields []*types.Var, fail func(string, ...any) *contribution) *contribution {
	into, ok := c.into.Underlying().(*types.Struct)
	if !ok {
		return fail("a latest folds into a struct, and %s is not one", g.typeString(c.into))
	}
	field := func(opt string) *types.Var {
		for _, f := range fields {
			if f.Name() == m.contribution.opts[opt] {
				return f
			}
		}
		return nil
	}
	for _, opt := range []string{"by", "tiebreak"} {
		if m.contribution.opts[opt] == "" {
			return fail("a latest needs %s=, a field of %s", opt, m.obj.Name())
		}
		if field(opt) == nil {
			return fail("%s=%s is no field of %s", opt, m.contribution.opts[opt], m.obj.Name())
		}
	}
	c.by, c.tiebreak = field("by"), field("tiebreak")
	if !isNamed(c.by.Type(), timePath, "Time") && !isOrdered(c.by.Type()) {
		return fail("by=%s is a %s, and a latest orders by a time.Time or an ordered type", c.by.Name(), g.typeString(c.by.Type()))
	}
	if !types.Comparable(c.tiebreak.Type()) || !g.orderedFields(c.tiebreak.Type()) {
		return fail("tiebreak=%s is a %s, and a latest breaks ties by an ordered type or a struct of them", c.tiebreak.Name(), g.typeString(c.tiebreak.Type()))
	}
	intoField := func(name string) *types.Var {
		for i := range into.NumFields() {
			if f := into.Field(i); f.Name() == name {
				return f
			}
		}
		return nil
	}
	c.intoName = map[string]string{}
	for _, f := range fields {
		ff, n := matchField(into, f.Name())
		switch {
		case n > 1:
			return fail("%s has %d fields that field %s matches, ignoring case", g.typeString(c.into), n, f.Name())
		case ff == nil || !types.Identical(ff.Type(), f.Type()):
			return fail("%s has no field %s %s to sample field %s into", g.typeString(c.into), upperFirst(f.Name()), g.typeString(f.Type()), f.Name())
		}
		c.intoName[f.Name()] = ff.Name()
	}
	if count, ok := m.contribution.opts["count"]; ok {
		if ff := intoField(count); ff == nil || !isInteger(ff.Type()) {
			return fail("count=%s is no integer field of %s", count, g.typeString(c.into))
		}
		c.count = count
	}
	c.sampled = fields
	return c
}

// matchField returns the field of st whose name is name, ignoring case, so that a field id matches Id and ID, and how
// many match.
func matchField(st *types.Struct, name string) (*types.Var, int) {
	var match *types.Var
	n := 0
	for i := range st.NumFields() {
		if f := st.Field(i); strings.EqualFold(f.Name(), name) {
			match, n = f, n+1
		}
	}
	return match, n
}

// orderedFields reports whether t is ordered, or a struct of ordered fields.
func (g *pkgGen) orderedFields(t types.Type) bool {
	if isOrdered(t) {
		return true
	}
	st, ok := t.Underlying().(*types.Struct)
	if !ok || st.NumFields() == 0 {
		return false
	}
	for i := range st.NumFields() {
		if !isOrdered(st.Field(i).Type()) {
			return false
		}
	}
	return true
}

// writeContribution writes m's Update and Covers.
func (g *pkgGen) writeContribution(w *bytes.Buffer, m *marked) {
	c := m.contrib
	t, f := m.obj.Name(), g.typeString(c.into)
	switch c.kind {
	case "sum":
		g.writeSum(w, t, f, c)
	case "value":
		fmt.Fprintf(w, "// Update returns x, which sets the field: the zero %s, which removes a source, zeroes it.\n", t)
		fmt.Fprintf(w, "func (x %s) Update(%s, %s) %s {\n\treturn x\n}\n\n", t, f, t, f)
		g.writeCovers(w, c, t, "x isn't the zero "+t+", compared as Equal compares", "!x.Equal("+t+"{})")
	case "latest":
		g.writeLatest(w, t, f, c)
	}
}

// writeCovers writes T's Covers, returning expr, which what explains, unless T has its own.
func (g *pkgGen) writeCovers(w *bytes.Buffer, c *contribution, t, what, expr string) {
	if c.covers {
		return
	}
	fmt.Fprintf(w, "// Covers returns whether %s.\nfunc (x %s) Covers(%s) bool {\n\treturn %s\n}\n\n", what, t, t, expr)
}

func (g *pkgGen) writeSum(w *bytes.Buffer, t, f string, c *contribution) {
	fmt.Fprintf(w, "// Update returns f with x in place of prev, field by field: the zero %s contributes nothing.\n", t)
	fmt.Fprintf(w, "func (x %s) Update(f %s, prev %s) %s {\n", t, f, t, f)
	var covers []string
	for _, term := range c.terms {
		xv, pv := "x."+term.field.Name(), "prev."+term.field.Name()
		if term.conv != "" {
			xv, pv = term.conv+"("+xv+")", term.conv+"("+pv+")"
		}
		fmt.Fprintf(w, "\tf.%s = f.%s + (%s - %s)\n", term.into, term.into, xv, pv)
		covers = append(covers, "x."+term.field.Name()+" != 0")
	}
	w.WriteString("\treturn f\n}\n\n")
	g.writeCovers(w, c, t, "x adds anything", strings.Join(covers, " ||\n\t\t"))
}

func (g *pkgGen) writeLatest(w *bytes.Buffer, t, f string, c *contribution) {
	id := c.tiebreak.Name()
	idType := g.typeString(c.tiebreak.Type())
	fID := "f." + c.intoName[id]
	fmt.Fprintf(w, "// Update returns f with x in place of prev: the sample is the newest contribution seen, by %s and then\n", c.by.Name())
	fmt.Fprintf(w, "// %s, and is kept until a contribution at least as new replaces it, so the removal of the sampled one\n", id)
	if c.count != "" {
		fmt.Fprintf(w, "// leaves the sample on it. f.%s counts the contributions, and at 0 f is the zero %s. A contribution\n", c.count, f)
		fmt.Fprintf(w, "// whose %s is zero is none.\n", id)
	} else {
		fmt.Fprintf(w, "// leaves the sample on it. A contribution whose %s is zero is none.\n", id)
	}
	fmt.Fprintf(w, "func (x %s) Update(f %s, prev %s) %s {\n\tvar none %s\n", t, f, t, f, idType)
	if c.count != "" {
		fmt.Fprintf(w, "\tif x.%s != none {\n\t\tf.%s++\n\t}\n", id, c.count)
		fmt.Fprintf(w, "\tif prev.%s != none {\n\t\tf.%s--\n\t}\n", id, c.count)
		fmt.Fprintf(w, "\tif f.%s <= 0 {\n\t\treturn %s{}\n\t}\n", c.count, f)
	}
	var dsts, srcs []string
	for _, field := range c.sampled {
		dsts = append(dsts, "f."+c.intoName[field.Name()])
		srcs = append(srcs, "x."+field.Name())
	}
	fmt.Fprintf(w, "\tif x.%s != none && (%s == none || %s) {\n\t\t%s = %s\n\t}\n\treturn f\n}\n\n",
		id, fID, g.newer(c), strings.Join(dsts, ", "), strings.Join(srcs, ", "))
	if !c.covers {
		fmt.Fprintf(w, "// Covers returns whether x is a contribution: its %s isn't zero.\n", id)
		fmt.Fprintf(w, "func (x %s) Covers(%s) bool {\n\tvar none %s\n\treturn x.%s != none\n}\n\n", t, t, idType, id)
	}
}

// newer returns whether x is at least as new as f's sample: later by by, or as late and at least as great by
// tiebreak, field by field.
func (g *pkgGen) newer(c *contribution) string {
	by, fBy := "x."+c.by.Name(), "f."+c.intoName[c.by.Name()]
	later, same := by+" > "+fBy, by+" == "+fBy
	if isNamed(c.by.Type(), timePath, "Time") {
		later, same = by+".After("+fBy+")", by+".Equal("+fBy+")"
	}
	tb, fTB := "x."+c.tiebreak.Name(), "f."+c.intoName[c.tiebreak.Name()]
	var ge string
	if st, ok := c.tiebreak.Type().Underlying().(*types.Struct); ok && !isOrdered(c.tiebreak.Type()) {
		for i := st.NumFields() - 1; i >= 0; i-- {
			a, b := tb+"."+st.Field(i).Name(), fTB+"."+st.Field(i).Name()
			if ge == "" {
				ge = a + " >= " + b
				continue
			}
			ge = fmt.Sprintf("%s > %s || %s == %s && (%s)", a, b, a, b, ge)
		}
	} else {
		ge = tb + " >= " + fTB
	}
	return fmt.Sprintf("%s || %s && (%s)", later, same, ge)
}
