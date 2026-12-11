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
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"slices"
	"sort"
	"strings"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/types/typeutil"
)

// derivedMarker is the state-gen marker of a Derived struct, whose every field wakefilter checks has a reader.
const derivedMarker = "+state:derived"

// FieldReads is what wakefilter finds of one package for its per-field check, which reads cross packages: the fields
// of the package's +state:derived structs, every read of a struct field, the function each is in, and how the
// package's functions reach one another and a Source, a wake, a mapTo or a DerivedField. It's the result of the
// wakefilter and statelint analyzers; UnreadFields joins those of every package of a program, as Main does.
//
// A node is a function, a func literal or a package's initializers, or what carries one: a func-typed parameter,
// variable or field, a function's func or Subset result, or a SubsetOf call. An edge from a to b says that b runs, or is
// read, as a does: a calls b, or a Source, a DerivedField or a Wake takes b.
type FieldReads struct {
	fields []declaredField
	reads  []fieldRead
	edges  [][2]string
	passes []passed
	// test are the nodes of test files, whose reads are a test's.
	test map[string]bool
}

type declaredField struct {
	key, name string
	pos       token.Position
}

type fieldRead struct {
	field, node string
	pos         token.Position
}

// passed is a func or Subset value passed as an argument to a function's parameter: the parameter runs it, if the
// program calls or passes the parameter on, and otherwise the call's function does.
type passed struct {
	from, param, value string
}

// The roles a node runs in, as nodes: what reaches a node from roleWake runs in a source, a wake or a mapTo; from
// roleDerive+field, as a DerivedField's input of that field; and from roleDeriveUnknown, as a DerivedField's input of a
// field its handle doesn't name, which counts as a reader. A node no role reaches is a reader.
const (
	roleWake          = "role:wake"
	roleDerive        = "role:derive:"
	roleDeriveUnknown = "role:derive?"
	roleReal          = "role:real"
)

// collectFieldReads adds what wakefilter's per-field check needs of the package to out. It skips the state package and
// packages that don't depend on it, whose reads are of no store's fields.
func collectFieldReads(c *checker, out *FieldReads) {
	pass := c.pass
	if inState(pass.Pkg.Path()) || !dependsOn(pass.Pkg, statePkg, map[*types.Package]bool{}) {
		return
	}
	if out.test == nil {
		out.test = map[string]bool{}
	}
	for _, f := range pass.Files {
		if ast.IsGenerated(f) {
			continue
		}
		test := isTest(pass, f.Pos())
		w := &walker{pass: pass, out: out, test: test, consumed: map[ast.Node]bool{}, written: map[ast.Node]bool{}}
		for _, decl := range f.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				fn, ok := pass.TypesInfo.Defs[d.Name].(*types.Func)
				if !ok || d.Body == nil {
					continue
				}
				w.fn, w.params = funcKey(fn), paramsOf(fn)
				w.node(w.fn)
				w.walk(d.Body, w.fn)
			case *ast.GenDecl:
				if d.Tok == token.TYPE && !test {
					w.declare(d)
				}
				if d.Tok != token.VAR {
					continue
				}
				w.fn, w.params = "", nil
				init := "init:" + pass.Pkg.Path()
				if test {
					init = "init:" + pass.Fset.Position(f.Pos()).Filename
				}
				w.node(init)
				w.walk(d, init)
			}
		}
	}
}

// walker walks one file's functions for collectFieldReads.
type walker struct {
	pass *analysis.Pass
	out  *FieldReads
	test bool
	// fn and params are the function declaration walked and its parameters, by index: a func literal's are its
	// declaration's.
	fn     string
	params map[*types.Var]int
	// consumed are the func values a call, an assignment or a return already linked, which otherwise run as the
	// node they're in does; written, the targets of assignments, which read nothing.
	consumed, written map[ast.Node]bool
}

func (w *walker) node(key string) {
	if w.test {
		w.out.test[key] = true
	}
}

func (w *walker) edge(from, to string) {
	if from != "" && to != "" {
		w.out.edges = append(w.out.edges, [2]string{from, to})
	}
}

// declare adds the fields of the +state:derived structs of a type declaration.
func (w *walker) declare(d *ast.GenDecl) {
	for _, spec := range d.Specs {
		ts := spec.(*ast.TypeSpec)
		if !hasMarker(d.Doc, derivedMarker) && !hasMarker(ts.Doc, derivedMarker) {
			continue
		}
		st, ok := ts.Type.(*ast.StructType)
		obj := w.pass.TypesInfo.Defs[ts.Name]
		if !ok || obj == nil {
			continue
		}
		for _, field := range st.Fields.List {
			for _, name := range field.Names {
				w.out.fields = append(w.out.fields, declaredField{
					key:  typeKey(obj.Type()) + "." + name.Name,
					name: w.pass.Pkg.Name() + "." + ts.Name.Name + "." + name.Name,
					pos:  w.pass.Fset.Position(name.Pos()),
				})
			}
		}
	}
}

// hasMarker returns whether a line of doc starts with marker.
func hasMarker(doc *ast.CommentGroup, marker string) bool {
	if doc == nil {
		return false
	}
	for _, c := range doc.List {
		if text := strings.TrimSpace(strings.TrimPrefix(c.Text, "//")); strings.HasPrefix(text, marker) {
			return true
		}
	}
	return false
}

// walk walks n, the body of cur or a part of it, recording each read of a struct field in cur and each node cur
// reaches. A func literal is a node of its own.
func (w *walker) walk(n ast.Node, cur string) {
	info := w.pass.TypesInfo
	ast.Inspect(n, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit:
			lit := w.litKey(n)
			w.node(lit)
			if !w.consumed[n] {
				w.edge(cur, lit)
			}
			w.walk(n.Body, lit)
			return false
		case *ast.CallExpr:
			w.call(n, cur)
		case *ast.AssignStmt:
			for _, l := range n.Lhs {
				w.written[ast.Unparen(l)] = true
			}
			if len(n.Lhs) == len(n.Rhs) {
				for i := range n.Lhs {
					w.link(w.target(n.Lhs[i]), n.Rhs[i])
				}
			}
		case *ast.ValueSpec:
			if len(n.Names) == len(n.Values) {
				for i, name := range n.Names {
					if v, ok := info.Defs[name].(*types.Var); ok && trackable(v.Type()) {
						w.link(varKey(w.pass, v), n.Values[i])
					}
				}
			}
		case *ast.ReturnStmt:
			if cur == w.fn {
				for _, r := range n.Results {
					if trackable(info.TypeOf(r)) {
						w.link("ret:"+w.fn, r)
					}
				}
			}
		case *ast.KeyValueExpr:
			if id, ok := n.Key.(*ast.Ident); ok {
				if v, ok := info.Uses[id].(*types.Var); ok && v.IsField() {
					w.consumed[id] = true
					if trackable(v.Type()) {
						w.link(varKey(w.pass, v), n.Value)
					}
				}
			}
		case *ast.SelectorExpr:
			w.consumed[n.Sel] = true
			if s, ok := info.Selections[n]; ok && s.Kind() == types.FieldVal && len(s.Index()) == 1 && !w.written[n] {
				if recv := namedOf(s.Recv()); recv != nil {
					w.out.reads = append(w.out.reads, fieldRead{field: typeKey(recv) + "." + n.Sel.Name, node: cur, pos: w.pass.Fset.Position(n.Sel.Pos())})
				}
			}
			if !w.consumed[n] && !w.written[n] {
				w.edge(cur, w.value(n))
			}
		case *ast.Ident:
			if !w.consumed[n] && !w.written[n] {
				w.edge(cur, w.value(n))
			}
		}
		return true
	})
}

// link links target to the node of the value v, which runs as target does.
func (w *walker) link(target string, v ast.Expr) {
	if target == "" {
		return
	}
	if node := w.value(v); node != "" {
		w.consume(v)
		w.edge(target, node)
	}
}

func (w *walker) consume(e ast.Expr) {
	e = ast.Unparen(e)
	w.consumed[e] = true
	if sel, ok := e.(*ast.SelectorExpr); ok {
		w.consumed[sel.Sel] = true
	}
}

// target returns the node of a variable or field an assignment writes, if it's of a func or Subset type.
func (w *walker) target(e ast.Expr) string {
	switch e := ast.Unparen(e).(type) {
	case *ast.Ident:
		if v, ok := w.pass.TypesInfo.ObjectOf(e).(*types.Var); ok && trackable(v.Type()) {
			return w.varOrParam(v)
		}
	case *ast.SelectorExpr:
		if v, ok := objectOf(w.pass, e).(*types.Var); ok && trackable(v.Type()) {
			return varKey(w.pass, v)
		}
	}
	return ""
}

// call records what a call in cur reaches: the function it calls; for a Subset, a Source, a Wake or a DerivedField,
// the role each func or Subset it's passed runs in; and for any other call, each func or Subset it's passed, which the
// parameter it's passed to runs.
func (w *walker) call(call *ast.CallExpr, cur string) {
	info := w.pass.TypesInfo
	fn, _ := typeutil.Callee(info, call).(*types.Func)
	if fn != nil && fn.Pkg() != nil && fn.Pkg().Path() == statePkg {
		w.consume(call.Fun)
		sig, _ := fn.Type().(*types.Signature)
		method := sig != nil && sig.Recv() != nil
		switch {
		case !method && fn.Name() == "SubsetOf" && len(call.Args) == 2:
			w.link(w.subsetKey(call), call.Args[1])
			return
		case !method && (fn.Name() == "DerivedFieldOf" || fn.Name() == "DeriveFromSelf") && len(call.Args) >= 4:
			role := w.deriveRole(call.Args[3])
			for _, a := range call.Args[:3] {
				w.link(role, a)
			}
			return
		case !method && fn.Name() == "Wake" && len(call.Args) > 0:
			w.link(roleWake, call.Args[0])
			return
		case method && fn.Name() == "Source":
			for _, a := range call.Args {
				w.link(roleWake, a)
			}
			return
		}
	} else if callee := w.value(call.Fun); callee != "" {
		w.consume(call.Fun)
		w.edge(cur, callee)
	}
	for i, a := range call.Args {
		v := w.value(a)
		if v == "" {
			continue
		}
		w.consume(a)
		if param := paramKey(fn, i); param != "" {
			w.out.passes = append(w.out.passes, passed{from: cur, param: param, value: v})
		} else {
			w.edge(cur, v)
		}
	}
}

// deriveRole returns the role of a DerivedField's inputs, of the field its handle, a selector of the generated Fields,
// names: the field of the selector's name of the handle's Derived type, its next-to-last type argument, as of a Field
// and a HoldableField.

func (w *walker) deriveRole(handle ast.Expr) string {
	sel, ok := ast.Unparen(handle).(*ast.SelectorExpr)
	t := namedOf(w.pass.TypesInfo.TypeOf(handle))
	if !ok || t == nil || t.TypeArgs().Len() < 2 {
		return roleDeriveUnknown
	}
	d := namedOf(t.TypeArgs().At(t.TypeArgs().Len() - 2))
	if d == nil {
		return roleDeriveUnknown
	}
	if st, ok := d.Underlying().(*types.Struct); ok {
		for f := range st.Fields() {
			if f.Name() == sel.Sel.Name {
				return roleDerive + typeKey(d) + "." + f.Name()
			}
		}
	}
	return roleDeriveUnknown
}

// value returns the node of e, if it's a func or a Subset the program can follow: a func literal, a function or method,
// a func-typed or Subset parameter, variable or field, or a call of a SubsetOf or a function returning a func or Subset.
func (w *walker) value(e ast.Expr) string {
	info := w.pass.TypesInfo
	switch e := ast.Unparen(e).(type) {
	case *ast.FuncLit:
		return w.litKey(e)
	case *ast.Ident:
		switch obj := info.Uses[e].(type) {
		case *types.Func:
			return funcKey(obj)
		case *types.Var:
			if trackable(obj.Type()) {
				return w.varOrParam(obj)
			}
		}
	case *ast.SelectorExpr:
		if s, ok := info.Selections[e]; ok {
			switch s.Kind() {
			case types.MethodVal, types.MethodExpr:
				return funcKey(s.Obj().(*types.Func))
			case types.FieldVal:
				if trackable(s.Obj().Type()) {
					return varKey(w.pass, s.Obj().(*types.Var))
				}
			}
			return ""
		}
		switch obj := info.Uses[e.Sel].(type) {
		case *types.Func:
			return funcKey(obj)
		case *types.Var:
			if trackable(obj.Type()) {
				return varKey(w.pass, obj)
			}
		}
	case *ast.IndexExpr:
		if _, ok := info.TypeOf(e).Underlying().(*types.Signature); ok {
			return w.value(e.X)
		}
	case *ast.IndexListExpr:
		return w.value(e.X)
	case *ast.CallExpr:
		if !trackable(info.TypeOf(e)) {
			return ""
		}
		if stateFunc(w.pass, e, "SubsetOf") {
			return w.subsetKey(e)
		}
		if fn := typeutil.StaticCallee(info, e); fn != nil && (fn.Pkg() == nil || fn.Pkg().Path() != statePkg) {
			return "ret:" + funcKey(fn)
		}
	}
	return ""
}

func (w *walker) varOrParam(v *types.Var) string {
	if i, ok := w.params[v]; ok {
		return "param:" + w.fn + ":" + fmt.Sprint(i)
	}
	return varKey(w.pass, v)
}

func (w *walker) litKey(lit *ast.FuncLit) string {
	return "lit:" + w.pass.Fset.Position(lit.Pos()).String()
}

func (w *walker) subsetKey(call *ast.CallExpr) string {
	return "subset:" + w.pass.Fset.Position(call.Pos()).String()
}

// trackable returns whether a value of t can carry a role: a func, or a Subset of the state package.
func trackable(t types.Type) bool {
	if t == nil {
		return false
	}
	if _, ok := t.Underlying().(*types.Signature); ok {
		return true
	}
	return named(t, statePkg, "Subset")
}

// namedOf returns the named type t is, or points to, at its origin, or nil.
func namedOf(t types.Type) *types.Named {
	if t == nil {
		return nil
	}
	if p, ok := types.Unalias(t).(*types.Pointer); ok {
		t = p.Elem()
	}
	n, _ := types.Unalias(t).(*types.Named)
	return n
}

func funcKey(fn *types.Func) string { return "func:" + fn.Origin().FullName() }

func varKey(pass *analysis.Pass, v *types.Var) string {
	pkg := ""
	if v.Pkg() != nil {
		pkg = v.Pkg().Path()
	}
	return "var:" + pkg + "." + v.Name() + "@" + pass.Fset.Position(v.Pos()).String()
}

// paramsOf returns fn's parameters, by index.
func paramsOf(fn *types.Func) map[*types.Var]int {
	out := map[*types.Var]int{}
	params := fn.Type().(*types.Signature).Params()
	for i := range params.Len() {
		out[params.At(i)] = i
	}
	return out
}

// paramKey returns the node of fn's parameter an argument at i is passed to, its last for a variadic one, or "" for
// no static function.
func paramKey(fn *types.Func, i int) string {
	if fn == nil {
		return ""
	}
	sig, ok := fn.Origin().Type().(*types.Signature)
	if !ok || sig.Params().Len() == 0 {
		return ""
	}
	return "param:" + funcKey(fn) + ":" + fmt.Sprint(min(i, sig.Params().Len()-1))
}

// Finding is a field of a +state:derived struct without a reader: no read of it outside tests is outside a source, a
// wake or a mapTo, nor an input of a DerivedField of a field that has one.
type Finding struct {
	// Field is the field, as package.Type.Field, at Pos, its declaration.
	Field string
	Pos   token.Position
	// Wakes are its reads in a source, a wake or a mapTo; Derives, the fields of the DerivedFields that read it, none of
	// which has a reader; Tests, its reads in tests.
	Wakes   []token.Position
	Derives []string
	Tests   []token.Position
	Message string
}

func (f Finding) String() string { return f.Pos.String() + ": " + f.Message }

// UnreadFields returns the fields of the +state:derived structs of reads, a program's packages', without a reader: a
// read outside tests that is outside a source, a wake or a mapTo, and isn't an input of a DerivedField, or one that is
// an input of a DerivedField of a field that has a reader, followed through any chain of them.
//
// A read is in the function, or func literal, it's written in, and runs as what runs it does: a function or literal
// a Source takes, as a subset, through a SubsetOf, or a mapTo, or a Wake as its count, runs in a wake; one a DerivedFieldOf
// or DeriveFromSelf takes as its source, subset, key or contribution, as its field's input; and one nothing reaches,
// such as a Reconcile, a metrics collector or an exported function, is a reader. Calls, func values and Subsets are
// followed through parameters, variables, fields and results, across packages.
func UnreadFields(reads ...*FieldReads) []Finding {
	fields := map[string]declaredField{}
	test := map[string]bool{}
	edges := map[[2]string]bool{}
	type readKey struct {
		field, node, pos string
	}
	seenRead := map[readKey]bool{}
	var allReads []fieldRead
	var passes []passed
	seenPass := map[passed]bool{}
	for _, r := range reads {
		if r == nil {
			continue
		}
		for _, f := range r.fields {
			if _, ok := fields[f.key]; !ok {
				fields[f.key] = f
			}
		}
		for k := range r.test {
			test[k] = true
		}
		for _, e := range r.edges {
			edges[e] = true
		}
		for _, p := range r.passes {
			if !seenPass[p] {
				seenPass[p] = true
				passes = append(passes, p)
			}
		}
		for _, rd := range r.reads {
			if k := (readKey{rd.field, rd.node, rd.pos.String()}); !seenRead[k] {
				seenRead[k] = true
				allReads = append(allReads, rd)
			}
		}
	}
	allReads = slices.DeleteFunc(allReads, func(rd fieldRead) bool { _, ok := fields[rd.field]; return !ok })
	// A parameter the program calls, or passes on, runs what it's passed; one it doesn't, such as a library's, runs
	// as the call that passes it does.
	incoming := map[string]bool{}
	for e := range edges {
		incoming[e[1]] = true
	}
	for resolved := true; resolved; {
		resolved = false
		passes = slices.DeleteFunc(passes, func(p passed) bool {
			if !incoming[p.param] {
				return false
			}
			edges[[2]string{p.param, p.value}] = true
			incoming[p.value], resolved = true, true
			return true
		})
	}
	for _, p := range passes {
		edges[[2]string{p.from, p.value}] = true
	}
	out := map[string][]string{}
	nodes := map[string]bool{}
	for e := range edges {
		// A test's functions run as a test, whatever they call, and nothing they call runs as one of theirs.
		if !test[e[0]] {
			out[e[0]] = append(out[e[0]], e[1])
		}
		nodes[e[0]], nodes[e[1]] = true, true
	}
	for _, rd := range allReads {
		nodes[rd.node] = true
	}
	roles := map[string]map[string]bool{}
	propagate := func(seeds map[string]string) {
		var work []string
		add := func(node, role string) {
			if test[node] {
				return
			}
			if roles[node] == nil {
				roles[node] = map[string]bool{}
			}
			if !roles[node][role] {
				roles[node][role] = true
				work = append(work, node)
			}
		}
		for node, role := range seeds {
			add(node, role)
		}
		for len(work) > 0 {
			node := work[len(work)-1]
			work = work[:len(work)-1]
			for _, to := range out[node] {
				for role := range roles[node] {
					add(to, role)
				}
			}
		}
	}
	seeds := map[string]string{roleWake: roleWake, roleDeriveUnknown: roleReal}
	for node := range nodes {
		if strings.HasPrefix(node, roleDerive) {
			seeds[node] = node
		}
	}
	propagate(seeds)
	// What no role reaches runs on its own: a reader.
	seeds = map[string]string{}
	for node := range nodes {
		if !test[node] && len(roles[node]) == 0 && !strings.HasPrefix(node, "role:") {
			seeds[node] = roleReal
		}
	}
	propagate(seeds)

	real := map[string]bool{}
	wakes := map[string][]token.Position{}
	tests := map[string][]token.Position{}
	derives := map[string]map[string]bool{}
	for _, rd := range allReads {
		if test[rd.node] {
			tests[rd.field] = append(tests[rd.field], rd.pos)
			continue
		}
		for role := range roles[rd.node] {
			switch {
			case role == roleReal:
				real[rd.field] = true
			case role == roleWake:
				wakes[rd.field] = append(wakes[rd.field], rd.pos)
			case strings.HasPrefix(role, roleDerive):
				into := strings.TrimPrefix(role, roleDerive)
				if derives[rd.field] == nil {
					derives[rd.field] = map[string]bool{}
				}
				derives[rd.field][into] = true
			}
		}
	}
	// A field read by a DerivedField has a reader if the field it derives has one.
	for changed := true; changed; {
		changed = false
		for field, into := range derives {
			if real[field] {
				continue
			}
			for f := range into {
				if f != field && real[f] {
					real[field], changed = true, true
					break
				}
			}
		}
	}
	var findings []Finding
	for key, f := range fields {
		if real[key] {
			continue
		}
		finding := Finding{Field: f.name, Pos: f.pos, Wakes: sortedPositions(wakes[key]), Tests: sortedPositions(tests[key])}
		for into := range derives[key] {
			if into == key {
				continue
			}
			name := into
			if d, ok := fields[into]; ok {
				name = d.name
			}
			finding.Derives = append(finding.Derives, name)
		}
		sort.Strings(finding.Derives)
		finding.Message = findingMessage(finding)
		findings = append(findings, finding)
	}
	sort.Slice(findings, func(i, j int) bool { return findings[i].String() < findings[j].String() })
	return findings
}

// findingMessage says why f has no reader and what to do: delete it with what computes it, since waking on what it's
// derived from is Source's job.
func findingMessage(f Finding) string {
	const fix = "delete it with the DerivedField that computes it, since waking on what it's derived from is its store's Source's job, narrowed"
	var why string
	switch {
	case len(f.Wakes) > 0 && len(f.Derives) > 0:
		why = fmt.Sprintf("is read only as a source and by the DerivedFields of %s, none of which has a reader", strings.Join(f.Derives, ", "))
	case len(f.Wakes) > 0:
		why = "is read only as a source"
	case len(f.Derives) > 0:
		why = fmt.Sprintf("is read only by the DerivedFields of %s, none of which has a reader", strings.Join(f.Derives, ", "))
	case len(f.Tests) > 0:
		why = "is read only in tests"
	default:
		why = "is never read"
	}
	return fmt.Sprintf("%s %s: %s", f.Field, why, fix)
}

func sortedPositions(ps []token.Position) []token.Position {
	sort.Slice(ps, func(i, j int) bool { return ps[i].String() < ps[j].String() })
	return slices.CompactFunc(ps, func(a, b token.Position) bool { return a == b })
}
