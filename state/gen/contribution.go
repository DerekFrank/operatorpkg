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

const (
	corev1Path = "k8s.io/api/core/v1"
	timePath   = "time"
)

// contribution is a +state:contribution, resolved: what its type T folds into, F, and how.
type contribution struct {
	kind string
	into types.Type

	// terms are a sum's or a count's fields, each added to F's field of its name, or to F itself, a scalar.
	terms  []sumTerm
	scalar bool

	// valueField is the field of T a value sets F to, nil if F is T, which a value sets F to whole.
	valueField *types.Var

	// key, value and set are a keyed's fields, and persistent is whether F is a persistent map, with Set and Delete,
	// rather than a Go map.
	key, value, set *types.Var
	persistent      bool

	// by, tiebreak and count are a latest's order, its identity, and F's count field, empty for none.
	by, tiebreak *types.Var
	count        string
	// sampled are a latest's fields, each copied into F's of its name, ignoring case, by intoName.
	sampled  []*types.Var
	intoName map[string]string
}

// sumTerm is one field of a sum or count: into is F's field it adds to, empty for a scalar F; conv is the type its
// value converts to, empty if it's F's own.
type sumTerm struct {
	field *types.Var
	into  string
	kind  termKind
	conv  string
}

type termKind int

const (
	termNumber termKind = iota
	termQuantity
	termResources
)

// contributionKinds are the kinds of +state:contribution and the options each takes.
var contributionKinds = map[string][]string{
	"sum":    {"into"},
	"count":  {"into"},
	"value":  {"into"},
	"keyed":  {"into"},
	"latest": {"into", "by", "tiebreak", "count"},
}

// contributionOf resolves m's +state:contribution, reporting a kind that's unknown or doesn't fit its types.
func (g *pkgGen) contributionOf(m *marked) *contribution {
	mk := m.contribution
	name := m.obj.Name()
	allowed, ok := contributionKinds[mk.kind]
	if !ok {
		g.errorf(mk.pos, "+state:contribution=%s is no kind; the kinds are count, keyed, latest, sum and value", mk.kind)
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
	if n, ok := m.obj.Type().(*types.Named); ok {
		for i := range n.NumMethods() {
			if fn := n.Method(i); fn.Name() == "Update" || fn.Name() == "Covers" {
				g.errorf(m.obj.Pos(), "%s has its own %s method, at %s; remove it, or the +state:contribution that generates one",
					name, fn.Name(), g.pkg.Fset.Position(fn.Pos()))
				return nil
			}
		}
	}
	c := &contribution{kind: mk.kind, into: m.obj.Type()}
	if expr, ok := mk.opts["into"]; ok {
		if c.into, ok = g.resolveType(mk.pos, m.obj.Pos(), "contribution", "into", expr); !ok {
			return nil
		}
	} else if mk.kind == "keyed" || mk.kind == "latest" {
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
	case "sum", "count":
		return g.sumOf(c, m, fields, fail)
	case "value":
		if types.Identical(c.into, m.obj.Type()) {
			return c
		}
		if len(fields) != 1 || !types.Identical(fields[0].Type(), c.into) {
			return fail("a value sets the field to itself, or to its one field, of the field's type, %s", g.typeString(c.into))
		}
		c.valueField = fields[0]
		return c
	case "keyed":
		return g.keyedOf(c, fields, fail)
	default:
		return g.latestOf(c, m, fields, fail)
	}
}

// sumOf resolves a sum or a count, whose fields add to F's of their names, or to F itself.
func (g *pkgGen) sumOf(c *contribution, m *marked, fields []*types.Var, fail func(string, ...any) *contribution) *contribution {
	if len(fields) == 0 {
		return fail("it has no fields to add")
	}
	if c.kind == "count" {
		if len(fields) != 1 || !isInteger(fields[0].Type()) {
			return fail("a count has one field, an integer")
		}
	}
	self := types.Identical(c.into, m.obj.Type())
	into, isStruct := c.into.Underlying().(*types.Struct)
	switch {
	case !self && !isStruct && len(fields) == 1:
		c.scalar = true
	case !self && !isStruct:
		return fail("it has %d fields, so it adds to a struct with fields of their names, and %s is not one", len(fields), g.typeString(c.into))
	}
	for _, f := range fields {
		term := sumTerm{field: f}
		target := f.Type()
		switch {
		case c.scalar:
			target = c.into
		case !self:
			match, n := matchField(into, f.Name())
			switch {
			case n > 1:
				return fail("%s has %d fields that field %s matches, ignoring case", g.typeString(c.into), n, f.Name())
			case match == nil:
				return fail("%s has no field %s to add field %s to", g.typeString(c.into), upperFirst(f.Name()), f.Name())
			}
			term.into, target = match.Name(), match.Type()
		default:
			term.into = f.Name()
		}
		kind, ok := g.termKind(f.Type(), target)
		if !ok {
			return fail("field %s, a %s, doesn't add to a %s: a sum adds numbers of one underlying type, Quantities and ResourceLists",
				f.Name(), g.typeString(f.Type()), g.typeString(target))
		}
		term.kind = kind
		if kind == termNumber && !types.Identical(f.Type(), target) {
			term.conv = g.typeString(target)
		}
		c.terms = append(c.terms, term)
	}
	return c
}

// termKind returns how a field of type t adds to one of type target.
func (g *pkgGen) termKind(t, target types.Type) (termKind, bool) {
	switch {
	case isNamed(t, quantityPath, "Quantity") && isNamed(target, quantityPath, "Quantity"):
		return termQuantity, true
	case isNamed(t, corev1Path, "ResourceList") && isNamed(target, corev1Path, "ResourceList"):
		return termResources, true
	}
	tb, ok1 := t.Underlying().(*types.Basic)
	fb, ok2 := target.Underlying().(*types.Basic)
	return termNumber, ok1 && ok2 && tb.Info()&types.IsNumeric != 0 && types.Identical(tb, fb)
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

// keyedOf resolves a keyed, whose key, value and set fields set its key of a map, Go's or a persistent one.
func (g *pkgGen) keyedOf(c *contribution, fields []*types.Var, fail func(string, ...any) *contribution) *contribution {
	for _, f := range fields {
		switch strings.ToLower(f.Name()) {
		case "key":
			c.key = f
		case "value":
			c.value = f
		case "set":
			c.set = f
		default:
			return fail("a keyed has the fields key, value and set, and no %s", f.Name())
		}
	}
	switch {
	case c.key == nil || c.value == nil || c.set == nil:
		return fail("a keyed has the fields key, value and set")
	case !types.Identical(c.set.Type().Underlying(), types.Typ[types.Bool]):
		return fail("its set is a %s, not a bool", g.typeString(c.set.Type()))
	case !types.Comparable(c.key.Type()):
		return fail("its key, a %s, is not comparable", g.typeString(c.key.Type()))
	}
	if _, err := g.compare(c.value.Type()); err != nil {
		return fail("its value: %v", err)
	}
	if mt, ok := c.into.Underlying().(*types.Map); ok {
		if !types.Identical(mt.Key(), c.key.Type()) || !types.Identical(mt.Elem(), c.value.Type()) {
			return fail("it folds into a map of %s to %s, and %s is not one", g.typeString(c.key.Type()), g.typeString(c.value.Type()), g.typeString(c.into))
		}
		return c
	}
	if !g.hasMethod(c.into, "Set", []types.Type{c.key.Type(), c.value.Type()}, c.into) ||
		!g.hasMethod(c.into, "Delete", []types.Type{c.key.Type()}, c.into) {
		return fail("it folds into a map of %s to %s, a Go map or one with Set(%s, %s) and Delete(%s) returning itself, and %s is neither",
			g.typeString(c.key.Type()), g.typeString(c.value.Type()), g.typeString(c.key.Type()), g.typeString(c.value.Type()),
			g.typeString(c.key.Type()), g.typeString(c.into))
	}
	c.persistent = true
	return c
}

// hasMethod reports whether t's value method set has name(params...) result.
func (g *pkgGen) hasMethod(t types.Type, name string, params []types.Type, result types.Type) bool {
	sel := types.NewMethodSet(t).Lookup(nil, name)
	if sel == nil {
		return false
	}
	sig := sel.Type().(*types.Signature)
	if sig.Params().Len() != len(params) || sig.Results().Len() != 1 || !types.Identical(sig.Results().At(0).Type(), result) {
		return false
	}
	for i, p := range params {
		if !types.Identical(sig.Params().At(i).Type(), p) {
			return false
		}
	}
	return true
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
	case "sum", "count":
		g.writeSum(w, t, f, c)
	case "value":
		fmt.Fprintf(w, "// Update returns x, which sets the field: the zero %s, which removes a source, zeroes it.\n", t)
		if c.valueField == nil {
			fmt.Fprintf(w, "func (x %s) Update(%s, %s) %s {\n\treturn x\n}\n\n", t, f, t, f)
		} else {
			fmt.Fprintf(w, "func (x %s) Update(%s, %s) %s {\n\treturn x.%s\n}\n\n", t, f, t, f, c.valueField.Name())
		}
		fmt.Fprintf(w, "// Covers returns whether x isn't the zero %s, compared as Equal compares.\n", t)
		fmt.Fprintf(w, "func (x %s) Covers(%s) bool {\n\treturn !x.Equal(%s{})\n}\n\n", t, t, t)
	case "keyed":
		g.writeKeyed(w, t, f, c)
	case "latest":
		g.writeLatest(w, t, f, c)
	}
}

func (g *pkgGen) writeSum(w *bytes.Buffer, t, f string, c *contribution) {
	fmt.Fprintf(w, "// Update returns f with x in place of prev, field by field: the zero %s contributes nothing.\n", t)
	fmt.Fprintf(w, "func (x %s) Update(f %s, prev %s) %s {\n", t, f, t, f)
	var covers []string
	for _, term := range c.terms {
		name := term.field.Name()
		dst := "f." + term.into
		if c.scalar {
			dst = "f"
		}
		var expr string
		switch term.kind {
		case termNumber:
			xv, pv := "x."+name, "prev."+name
			if term.conv != "" {
				xv, pv = term.conv+"("+xv+")", term.conv+"("+pv+")"
			}
			expr = fmt.Sprintf("%s + (%s - %s)", dst, xv, pv)
			covers = append(covers, "x."+name+" != 0")
		case termQuantity:
			expr = fmt.Sprintf("%s(%s, x.%s, prev.%s)", g.helper(sumQuantity), dst, name, name)
			covers = append(covers, "!x."+name+".IsZero()")
		case termResources:
			expr = fmt.Sprintf("%s(%s, x.%s, prev.%s)", g.helper(sumResources), dst, name, name)
			covers = append(covers, g.helper(nonZeroResources)+"(x."+name+")")
		}
		if c.scalar {
			fmt.Fprintf(w, "\treturn %s\n}\n\n", expr)
		} else {
			fmt.Fprintf(w, "\t%s = %s\n", dst, expr)
		}
	}
	if !c.scalar {
		w.WriteString("\treturn f\n}\n\n")
	}
	fmt.Fprintf(w, "// Covers returns whether x adds anything.\n")
	fmt.Fprintf(w, "func (x %s) Covers(%s) bool {\n\treturn %s\n}\n\n", t, t, strings.Join(covers, " ||\n\t\t"))
}

func (g *pkgGen) writeKeyed(w *bytes.Buffer, t, f string, c *contribution) {
	key, value, set := c.key.Name(), c.value.Name(), c.set.Name()
	drop := fmt.Sprintf("prev.%s && (!x.%s || prev.%s != x.%s)", set, set, key, key)
	fmt.Fprintf(w, "// Update returns f with x's key set in place of prev's: the zero %s, which removes a source, deletes the\n", t)
	fmt.Fprintf(w, "// key it set. It leaves f intact.\n")
	fmt.Fprintf(w, "func (x %s) Update(f %s, prev %s) %s {\n", t, f, t, f)
	if c.persistent {
		fmt.Fprintf(w, "\tif %s {\n\t\tf = f.Delete(prev.%s)\n\t}\n", drop, key)
		fmt.Fprintf(w, "\tif x.%s {\n\t\tf = f.Set(x.%s, x.%s)\n\t}\n\treturn f\n}\n\n", set, key, value)
	} else {
		fmt.Fprintf(w, "\tdrop := %s\n\tif !drop && !x.%s {\n\t\treturn f\n\t}\n", drop, set)
		fmt.Fprintf(w, "\tout := make(%s, len(f)+1)\n\t%s.Copy(out, f)\n", f, g.imports.add("maps", "maps"))
		fmt.Fprintf(w, "\tif drop {\n\t\tdelete(out, prev.%s)\n\t}\n", key)
		fmt.Fprintf(w, "\tif x.%s {\n\t\tout[x.%s] = x.%s\n\t}\n\treturn out\n}\n\n", set, key, value)
	}
	fmt.Fprintf(w, "// Covers returns whether x sets a key.\n")
	fmt.Fprintf(w, "func (x %s) Covers(%s) bool {\n\treturn x.%s\n}\n\n", t, t, set)
}

// writeKeyedEqual writes a keyed's Equal: the keys, and the values, of contributions that set one.
func (g *pkgGen) writeKeyedEqual(w *bytes.Buffer, m *marked) {
	c := m.contrib
	if c == nil {
		return
	}
	if n, ok := m.obj.Type().(*types.Named); ok {
		for i := range n.NumMethods() {
			if fn := n.Method(i); fn.Name() == "Equal" {
				g.errorf(m.obj.Pos(), "%s has an Equal method at %s; remove it, or the +state marker that generates one",
					m.obj.Name(), g.pkg.Fset.Position(fn.Pos()))
				return
			}
		}
	}
	key, value, set := c.key.Name(), c.value.Name(), c.set.Name()
	keyEq, _ := g.compare(c.key.Type())
	valueEq, _ := g.compare(c.value.Type())
	fmt.Fprintf(w, "// Equal compares whether a and b set a key, and the keys and values they set.\n")
	fmt.Fprintf(w, "func (a %s) Equal(b %s) bool {\n\treturn a.%s == b.%s && (!a.%s || (%s && %s))\n}\n\n", m.obj.Name(), m.obj.Name(),
		set, set, set, keyEq.expr("a."+key, "b."+key), valueEq.expr("a."+value, "b."+value))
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
	fmt.Fprintf(w, "// Covers returns whether x is a contribution: its %s isn't zero.\n", id)
	fmt.Fprintf(w, "func (x %s) Covers(%s) bool {\n\tvar none %s\n\treturn x.%s != none\n}\n\n", t, t, idType, id)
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

// The helpers a sum's Update calls.
const (
	sumQuantity      = "stateGenSumQuantity"
	sumResources     = "stateGenSumResources"
	nonZeroResources = "stateGenNonZeroResources"
)

// helper returns name, the helper's, adding it to the file.
func (g *pkgGen) helper(name string) string {
	if _, ok := g.helpers[name]; ok {
		return name
	}
	q := g.imports.add(quantityPath, "resource") + ".Quantity"
	rl := g.imports.add(corev1Path, "v1") + ".ResourceList"
	var code string
	switch name {
	case sumQuantity:
		code = fmt.Sprintf(`// %s returns f with x in place of prev, leaving f intact.
func %s(f, x, prev %s) %s {
	q := f.DeepCopy()
	q.Add(x)
	q.Sub(prev)
	return q
}
`, name, name, q, q)
	case sumResources:
		code = fmt.Sprintf(`// %s returns f with x in place of prev, resource by resource, without the resources
// that reach zero, nil for none. It leaves f intact.
func %s(f, x, prev %s) %s {
	out := make(%s, len(f)+len(x))
	for k, q := range f {
		out[k] = q.DeepCopy()
	}
	for k, q := range x {
		s := out[k]
		s.Add(q)
		out[k] = s
	}
	for k, q := range prev {
		s := out[k]
		s.Sub(q)
		out[k] = s
	}
	for k, q := range out {
		if q.IsZero() {
			delete(out, k)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
`, name, name, rl, rl, rl)
	case nonZeroResources:
		code = fmt.Sprintf(`// %s returns whether r has a resource that isn't zero.
func %s(r %s) bool {
	for _, q := range r {
		if !q.IsZero() {
			return true
		}
	}
	return false
}
`, name, name, rl)
	}
	g.helpers[name] = code
	return name
}

// writeHelpers writes the helpers the file calls, by name.
func (g *pkgGen) writeHelpers(w *bytes.Buffer) {
	names := make([]string, 0, len(g.helpers))
	for name := range g.helpers {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		if g.declare(name, g.pkg.Syntax[0].Package) {
			w.WriteString(g.helpers[name] + "\n")
		}
	}
}
