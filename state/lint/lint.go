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

// Package lint checks the rules of the state package's AGENTS.md that hold for any user of it, outside the state
// package. Each rule is an analyzer of its own, in Analyzers, and Analyzer runs them all:
//
//   - readonly: what a store holds is written only by its owner. An object a store holds is its informer's: nothing
//     assigns, increments, stores an element of, deletes from, clears or calls a Set* method of a part of one, passes
//     it to a client write, which overwrites it with the server's response, or calls its StatusConditions() without
//     options, which writes it. An entry's Derived is its Derivers', and its Notes its Notetakers': nothing assigns
//     either or a part of one, even of a copy. Tests included.
//   - derived: a derived value is exactly a function of its source, and something reads it. A Deriver's key and
//     value read no store, since nothing recomputes them on another store's change; a Subset's value compares by an
//     Equal state-gen writes, from +state:equal, since a hand-written one that misses a field misses wakes; a
//     Contribution has a statetest.ExpectContribution test of its laws in the package that declares it, but for one
//     state-gen writes and a note's, which no Deriver folds; a note's contribution's Update and an InvalidatedBy sub,
//     which run under the store's lock, read no store and no clock; and a store built WithDeriver has a reader besides a source, as does every field of a
//     +state:derived struct, outside tests: a read outside a source's subset, a mapTo and a WakeSource's count, that is no
//     Deriver's input, or is one of a field that has a reader, followed through any chain of them. A field's
//     readers are in every package, so the analyzer's result, a FieldReads, is what UnreadFields joins of all of
//     them, as Main does; UnreadFields says what it follows. Tests excluded but for the Contribution's own test.
//   - writers: a Derived field is written by Derivers, or by Derivers plus one Issuer, and a Notes field by one
//     Notetaker, which the store's builder checks as it attaches each Issuer and Notetaker; and the receipts an Issuer
//     issues aren't lost: every path from an Issue* that returns permits, such as an Issuer's Issue or IssueEach,
//     surrenders them, returns them, stores them on a field or passes them on, such as to a write that surrenders them
//     if it definitely fails, before it returns or loops back to the Issue*. The check is approximate; checkIssue says how.
//     A note field has one NotetakerOf in its package, and a Jot passes Since exactly when its Notetaker was built
//     InvalidatedBy, through a variable or field the NotetakerOf is assigned to, in any package. Tests excluded.
//   - wakes: a controller that reads stores wakes on their sources: in a package that depends on the state package, a
//     RequeueAfter is a wall-clock deadline, on a line that says so with //statelint:deadline <reason>, or a poll of
//     what no store holds, with //statelint:poll <what it polls>. Tests excluded.
//   - gate: the state is wired through a Gate, so that nothing reads it before it's hydrated. A controller that
//     reads stores is registered only by a Gate's Register, or a hydrator by its RegisterHydrators: nothing calls the
//     Register(context.Context, manager.Manager) error of operatorpkg's controller.Controller, or of a type of a
//     package that depends on the state package, but another such Register, which passes on the manager it was given.
//     Nothing adds a store to a manager: the Gate's RegisterHydrators does. And the state is built while it's wired: a
//     function marked //statelint:builder, which builds a store, a Deriver or an index, is called from another
//     package only by a Register, a builder or a function marked //statelint:wiring, which builds the state once where
//     the operator is wired; an exported function that calls a state builder or a marked one is marked one or the
//     other. Tests excluded.
//
// An object a store holds is the Object of an entry a Get or List of a store, Reader or Index returned, of an entry a
// function was passed or a struct field holds, or a local holding one; held.object says how it's followed. A consumer
// whose own package hands out a store's objects, such as a wrapper of its stores, names what else holds one with a
// Shared, which AnalyzersWith and AnalyzerWith follow too.
package lint

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"reflect"
	"slices"
	"strings"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/passes/buildssa"
	"golang.org/x/tools/go/analysis/passes/inspect"
	"golang.org/x/tools/go/ast/inspector"
	"golang.org/x/tools/go/types/typeutil"
)

const (
	statePkg          = "github.com/awslabs/operatorpkg/state"
	clientPkg         = "sigs.k8s.io/controller-runtime/pkg/client"
	controllerutilPkg = "sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

// ---------------------------------------------------------------------------------------------------------------------
// The state API the rules read. The state package's builders, the functions that build a store or a Deriver, and
// the arguments of each the rules check, by index, none being -1. When the state API is reshaped, this table is what
// changes.
// ---------------------------------------------------------------------------------------------------------------------

// builderArgs are the arguments of a builder the rules read.
type builderArgs struct {
	// store is whether the builder builds a store from options, a WithDeriver among which makes the store one that
	// derived checks is read as more than a source.
	store bool
	// key and value are the Deriver's key and contribution funcs, which derived checks read no store.
	key, value int
}

// none is a builder that takes no argument the rules read.
var none = builderArgs{key: -1, value: -1}

// storeBuilder is a builder of a store from options.
var storeBuilder = builderArgs{store: true, key: -1, value: -1}

// builders are the state package's builders, by name.
var builders = map[string]builderArgs{
	// NewObjectStore(from, opts...)
	"NewObjectStore": storeBuilder,
	// NewStore(opts...)
	"NewStore": storeBuilder,
	// NewSourceStore(src, gate, opts...)
	"NewSourceStore": storeBuilder,
	// DeriverOf(source, key, contribution, field, opts...)
	"DeriverOf": {key: 1, value: 2},
	// SelfDeriverOf(subset, key, contribution, field, opts...)
	"SelfDeriverOf": {key: 1, value: 2},
	// IndexOn(values) and LabelIndexOn()
	"IndexOn":      none,
	"LabelIndexOn": none,
}

// derivedOption is the store option that builds a Deriver into the store it's passed to.
const derivedOption = "WithDeriver"

// writerOptions are the store options that attach a writer, an Issuer or a Notetaker, to the store they're passed to.
var writerOptions = []string{"WithIssuer", "WithNotetaker"}

// subsetBuilders are the functions that make a Subset of the store they're passed, which a Source of it takes.
var subsetBuilders = []string{"SubsetOf", "ObjectSubset"}

// readerField is a Store's embedded Reader, through which a use of the store reads it.
const readerField = "Reader"

// storeReads are the methods of a store, Reader or Index that read its entries.
var storeReads = map[string]bool{"Get": true, "List": true, "Keys": true}

// readOnlyUses are the methods a store built WithDeriver can be called with that read nothing: a source, the sync gate
// and a close.
var readOnlyUses = map[string]bool{"Source": true, "Synced": true, "Close": true}

// permitType is the type, a pointer to which an Issue* returns, that a permit's receipt is.
const permitType = "Permit"

// ---------------------------------------------------------------------------------------------------------------------

// writes are the client methods that write the object they're passed with the server's response.
var writes = map[string]bool{"Create": true, "Update": true, "Patch": true, "Delete": true}

// checker is what a rule checks a package with.
type checker struct {
	pass *analysis.Pass
	in   *inspector.Inspector
	h    *held
	rule string
	// reads is what derived adds the package's derived fields and their reads to, for UnreadFields.
	reads *FieldReads
}

// reportf reports a diagnostic of the checker's rule at pos.
func (c *checker) reportf(pos token.Pos, format string, args ...any) {
	c.pass.Report(analysis.Diagnostic{Pos: pos, Category: c.rule, Message: fmt.Sprintf(format, args...)})
}

// rule is one of the package's rules: its analyzer's name, what it checks, the facts it exports, and its checks.
type rule struct {
	name, doc string
	ssa       bool
	facts     []analysis.Fact
	checks    []func(*checker)
}

// derivedRule is the rule whose analyzer's result is a package's FieldReads.
const derivedRule = "derived"

var rules = []rule{
	{name: "readonly", doc: "reports a write of what a store holds: an object, which is its informer's, an entry's Derived, which is its Derivers', or its Notes, which are its Notetakers'", checks: []func(*checker){checkClientWrites, checkStatusConditions, checkHeldWrites, checkDerivedWrites}},
	{name: derivedRule, doc: "reports a derived value that isn't exactly a function of its source, or that nothing reads: a key or value that reads a store, a Subset value without a generated Equal, a Contribution without a law test, a note's contribution Update or InvalidatedBy sub that reads a store or the clock, a store built WithDeriver read only as a source, and, through UnreadFields, a +state:derived field without a reader besides a source, a Deriver of one, or a test", facts: []analysis.Fact{new(equalMarked)}, checks: []func(*checker){checkPureValues, checkPureNotes, checkSubsetValues, checkContributions, checkWakeFilters}},
	{name: "writers", doc: "reports an Issue* whose permits a path drops, a second NotetakerOf of a note field, and a Jot whose Since doesn't match its Notetaker's InvalidatedBy; a field's writers, Derivers or Derivers plus one Issuer for a Derived field and one Notetaker for a Notes field, are checked as its store is built", ssa: true, facts: []analysis.Fact{new(invalidates)}, checks: []func(*checker){checkPermits, checkNotetakers}},
	{name: "wakes", doc: "reports a RequeueAfter in a package that depends on the state package without a //statelint:deadline or //statelint:poll directive", checks: []func(*checker){checkRequeueAfter}},
	{name: "gate", doc: "reports state wired around a Gate: a controller registered other than through it, a store added to a manager, a builder called outside a Register", facts: []analysis.Fact{new(builds)}, checks: []func(*checker){checkGateRegister, checkStoreAdds, checkBuilderCalls}},
}

// Analyzers are the package's rules, an analyzer each.
var Analyzers = AnalyzersWith(Shared{})

// Analyzer runs every rule of the package.
var Analyzer = AnalyzerWith(Shared{})

// AnalyzersWith are the package's rules, an analyzer each, as Analyzers, following what shared names too.
func AnalyzersWith(shared Shared) []*analysis.Analyzer {
	out := make([]*analysis.Analyzer, len(rules))
	for i, r := range rules {
		requires := []*analysis.Analyzer{inspect.Analyzer}
		if r.ssa {
			requires = append(requires, buildssa.Analyzer)
		}
		out[i] = &analysis.Analyzer{
			Name:       r.name,
			Doc:        r.doc,
			URL:        "https://pkg.go.dev/github.com/awslabs/operatorpkg/state/lint",
			Requires:   requires,
			FactTypes:  r.facts,
			ResultType: fieldReadsType,
			Run:        func(pass *analysis.Pass) (any, error) { return runRules(pass, shared, r) },
		}
	}
	return out
}

// AnalyzerWith runs every rule of the package, as Analyzer, following what shared names too.
func AnalyzerWith(shared Shared) *analysis.Analyzer {
	return &analysis.Analyzer{
		Name:       "statelint",
		Doc:        "checks the rules of the state package's AGENTS.md: that the objects stores hold aren't written, that Derivers read and write what they should, and that permits are handled",
		URL:        "https://pkg.go.dev/github.com/awslabs/operatorpkg/state/lint",
		Requires:   []*analysis.Analyzer{inspect.Analyzer, buildssa.Analyzer},
		FactTypes:  factTypes(),
		ResultType: fieldReadsType,
		Run:        func(pass *analysis.Pass) (any, error) { return runRules(pass, shared, rules...) },
	}
}

// fieldReadsType is the type of every analyzer's result: the package's FieldReads, of derived, or nil.
var fieldReadsType = reflect.TypeFor[*FieldReads]()

// runRules runs rs on pass, and returns what derived, if it's among them, finds of the package's derived fields for
// UnreadFields, or nil.
func runRules(pass *analysis.Pass, shared Shared, rs ...rule) (*FieldReads, error) {
	in := pass.ResultOf[inspect.Analyzer].(*inspector.Inspector)
	h := newHeld(pass, shared)
	var reads *FieldReads
	for _, r := range rs {
		c := &checker{pass: pass, in: in, h: h, rule: r.name}
		if r.name == derivedRule {
			reads = &FieldReads{}
			c.reads = reads
		}
		for _, check := range r.checks {
			check(c)
		}
	}
	return reads, nil
}

// factTypes are the facts every rule exports.
func factTypes() []analysis.Fact {
	var out []analysis.Fact
	for _, r := range rules {
		out = append(out, r.facts...)
	}
	return out
}

// inState returns whether path is the state package or one of its subpackages.
func inState(path string) bool {
	return path == statePkg || strings.HasPrefix(path, statePkg+"/")
}

// builder returns the name and arguments of the state builder call calls, if it calls one.
func builder(pass *analysis.Pass, call *ast.CallExpr) (string, builderArgs, bool) {
	fn, ok := typeutil.Callee(pass.TypesInfo, call).(*types.Func)
	if !ok || fn.Pkg() == nil || fn.Pkg().Path() != statePkg {
		return "", none, false
	}
	args, ok := builders[fn.Name()]
	if !ok {
		return "", none, false
	}
	if sig, ok := fn.Type().(*types.Signature); !ok || sig.Recv() != nil {
		return "", none, false
	}
	return fn.Name(), args, true
}

// checkClientWrites reports a client write of an object a store holds.
func checkClientWrites(c *checker) {
	c.calls(func(call *ast.CallExpr) {
		if obj, ok := writtenHeldObject(c.pass, c.h, call); ok {
			c.reportf(call.Pos(), "%s is the informer cache's object, which a client write overwrites: write a DeepCopy", types.ExprString(obj))
		}
	})
}

// checkStatusConditions reports StatusConditions() without options on an object a store holds.
func checkStatusConditions(c *checker) {
	c.calls(func(call *ast.CallExpr) {
		if obj, ok := conditionsOfHeldObject(c.h, call); ok {
			c.reportf(call.Pos(), "%s is the informer cache's object, which StatusConditions() writes: pass status.WithObservedOnly()", types.ExprString(obj))
		}
	})
}

// calls calls fn with each call of the package's files, outside the state package.
func (c *checker) calls(fn func(*ast.CallExpr)) {
	if inState(c.pass.Pkg.Path()) {
		return
	}
	c.in.Preorder([]ast.Node{(*ast.CallExpr)(nil)}, func(n ast.Node) { fn(n.(*ast.CallExpr)) })
}

// checkRequeueAfter reports, outside tests and the state package, a RequeueAfter, as a composite literal's key or an
// assignment's target, in a package that depends on the state package, directly or through a package it imports,
// such as a consumer's typed aliases of its stores, unless its line carries a directive.
func checkRequeueAfter(c *checker) {
	if inState(c.pass.Pkg.Path()) || !dependsOn(c.pass.Pkg, statePkg, map[*types.Package]bool{}) {
		return
	}
	c.in.Preorder([]ast.Node{(*ast.KeyValueExpr)(nil), (*ast.AssignStmt)(nil)}, func(n ast.Node) {
		if isTest(c.pass, n.Pos()) {
			return
		}
		switch n := n.(type) {
		case *ast.KeyValueExpr:
			if key, ok := n.Key.(*ast.Ident); ok && key.Name == "RequeueAfter" {
				checkDeadline(c, n.Pos())
			}
		case *ast.AssignStmt:
			for _, lhs := range n.Lhs {
				if sel, ok := ast.Unparen(lhs).(*ast.SelectorExpr); ok && sel.Sel.Name == "RequeueAfter" {
					checkDeadline(c, n.Pos())
				}
			}
		}
	})
}

// writtenHeldObject returns the object a client write is passed, if it's an object a store holds.
func writtenHeldObject(pass *analysis.Pass, h *held, call *ast.CallExpr) (ast.Expr, bool) {
	fn, ok := typeutil.Callee(pass.TypesInfo, call).(*types.Func)
	if !ok || !writes[fn.Name()] || fn.Pkg() == nil || fn.Pkg().Path() != clientPkg || len(call.Args) < 2 {
		return nil, false
	}
	return ast.Unparen(call.Args[1]), h.object(call.Args[1])
}

// conditionsOfHeldObject returns the object StatusConditions() is called on without options, if it's an object a store
// holds.
func conditionsOfHeldObject(h *held, call *ast.CallExpr) (ast.Expr, bool) {
	sel, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "StatusConditions" || len(call.Args) != 0 {
		return nil, false
	}
	return ast.Unparen(sel.X), h.object(sel.X)
}

// checkDeadline reports a RequeueAfter at pos unless its line carries //statelint:deadline with a reason, or
// //statelint:poll with what it polls.
func checkDeadline(c *checker, pos token.Pos) {
	if !lineHas(c.pass, pos, "//statelint:deadline ") && !lineHas(c.pass, pos, "//statelint:poll ") {
		c.reportf(pos, "RequeueAfter in a controller that reads stores: wake on a source, mark a wall-clock deadline with //statelint:deadline <reason>, or a poll of what no store holds with //statelint:poll <what it polls>")
	}
}

// lineHas returns whether a comment on the line at pos, or the line before it, starts with directive.
func lineHas(pass *analysis.Pass, pos token.Pos, directive string) bool {
	line := pass.Fset.Position(pos).Line
	for _, f := range pass.Files {
		if pass.Fset.File(f.Pos()) != pass.Fset.File(pos) {
			continue
		}
		for _, group := range f.Comments {
			for _, c := range group.List {
				if l := pass.Fset.Position(c.Pos()).Line; (l == line || l == line-1) && strings.HasPrefix(c.Text, directive) {
					return true
				}
			}
		}
	}
	return false
}

// checkWakeFilters reports, outside tests, a store a NewStore or NewObjectStore call builds with a WithDeriver among
// its options, assigned to a variable or field the package declares, that is read only as a source: every use of it is
// a Source, Synced or Close call, the store of a Subset a Source call is passed, or an assignment. Any other use reads
// it: a Get or List, an Index's List of it, or passing it anywhere else.
//
// It also collects, into c.reads, what UnreadFields needs to report a field of a +state:derived struct read only as a
// source, by Derivers of fields read only so, or in tests, which only the reads of every package show: a field of
// a store other stores also read, which the store check can't see.
func checkWakeFilters(c *checker) {
	if c.reads != nil {
		collectFieldReads(c, c.reads)
	}
	pass := c.pass
	targets := map[types.Object]*ast.CallExpr{}
	c.in.WithStack([]ast.Node{(*ast.CallExpr)(nil)}, func(n ast.Node, push bool, stack []ast.Node) bool {
		call := n.(*ast.CallExpr)
		_, args, ok := builder(pass, call)
		if !push || !ok || !args.store || isTest(pass, call.Pos()) || !buildsDerived(pass, call) {
			return true
		}
		if obj := assignedTo(pass, call, stack); obj != nil && obj.Pkg() == pass.Pkg {
			targets[obj] = call
		}
		return true
	})
	read := map[types.Object]bool{}
	c.in.WithStack([]ast.Node{(*ast.Ident)(nil)}, func(n ast.Node, push bool, stack []ast.Node) bool {
		ident := n.(*ast.Ident)
		obj := pass.TypesInfo.Uses[ident]
		if !push || obj == nil {
			return true
		}
		if _, ok := targets[obj]; ok && !readOnlyUse(pass, ident, stack) {
			read[obj] = true
		}
		return true
	})
	for obj, call := range targets {
		if !read[obj] {
			c.reportf(call.Pos(), "%s is read only as a source: wake on the source store's Source, narrowed, instead of deriving a store to filter wakes", obj.Name())
		}
	}
}

// buildsDerived returns whether one of a store builder's arguments is a WithDeriver, and none a WithIssuer or a
// WithNotetaker: a store with a writer attached is read by it, whose admits read the entries it writes.
func buildsDerived(pass *analysis.Pass, call *ast.CallExpr) bool {
	derived := false
	for _, arg := range call.Args {
		opt, ok := ast.Unparen(arg).(*ast.CallExpr)
		switch {
		case !ok:
		case stateFunc(pass, opt, writerOptions...):
			return false
		case stateFunc(pass, opt, derivedOption):
			derived = true
		}
	}
	return derived
}

// stateFunc returns whether call calls a function, not a method, of the state package named one of names.
func stateFunc(pass *analysis.Pass, call *ast.CallExpr, names ...string) bool {
	fn, ok := typeutil.Callee(pass.TypesInfo, call).(*types.Func)
	if !ok || fn.Pkg() == nil || fn.Pkg().Path() != statePkg {
		return false
	}
	if sig, ok := fn.Type().(*types.Signature); !ok || sig.Recv() != nil {
		return false
	}
	return slices.Contains(names, fn.Name())
}

// assignedTo returns the variable or field the result of call, the innermost node of stack, is assigned to: x := call,
// var x = call, s.x = call or T{x: call}; or nil.
func assignedTo(pass *analysis.Pass, call *ast.CallExpr, stack []ast.Node) types.Object {
	var e ast.Node = call
	i := len(stack) - 2
	for ; i >= 0; i-- {
		p, ok := stack[i].(*ast.ParenExpr)
		if !ok {
			break
		}
		e = p
	}
	if i < 0 {
		return nil
	}
	switch parent := stack[i].(type) {
	case *ast.AssignStmt:
		if len(parent.Lhs) != len(parent.Rhs) {
			return nil
		}
		for j, rhs := range parent.Rhs {
			if rhs != e {
				continue
			}
			if id, ok := ast.Unparen(parent.Lhs[j]).(*ast.Ident); ok && pass.TypesInfo.Defs[id] != nil {
				return pass.TypesInfo.Defs[id]
			}
			return objectOf(pass, parent.Lhs[j])
		}
	case *ast.ValueSpec:
		if len(parent.Names) != len(parent.Values) {
			return nil
		}
		for j, v := range parent.Values {
			if v == e {
				return pass.TypesInfo.Defs[parent.Names[j]]
			}
		}
	case *ast.KeyValueExpr:
		if id, ok := parent.Key.(*ast.Ident); ok && parent.Value == e {
			if v, ok := pass.TypesInfo.Uses[id].(*types.Var); ok && v.IsField() {
				return v
			}
		}
	}
	return nil
}

// readOnlyUse returns whether the use of a store built WithDeriver at ident, the innermost node of stack, reads nothing
// of its entries.
func readOnlyUse(pass *analysis.Pass, ident *ast.Ident, stack []ast.Node) bool {
	// The use is ident itself, or the selector of a field whose Sel is ident, or the Reader of either.
	i := len(stack) - 1
	var use ast.Node = ident
	if i > 0 {
		if sel, ok := stack[i-1].(*ast.SelectorExpr); ok && sel.Sel == ident {
			use, i = sel, i-1
		}
	}
	if i > 0 {
		if sel, ok := stack[i-1].(*ast.SelectorExpr); ok && sel.X == use && sel.Sel.Name == readerField {
			if s, ok := pass.TypesInfo.Selections[sel]; ok && s.Kind() == types.FieldVal {
				use, i = sel, i-1
			}
		}
	}
	if i == 0 {
		return false
	}
	switch parent := stack[i-1].(type) {
	case *ast.CallExpr:
		if parent.Fun == use {
			return false
		}
		// A Subset of the store a Source of it is passed.
		return stateFunc(pass, parent, subsetBuilders...) && i > 1 && sourceArg(pass, parent, stack[i-2])
	case *ast.AssignStmt:
		for _, lhs := range parent.Lhs {
			if lhs == use {
				return true
			}
		}
	case *ast.SelectorExpr:
		if parent.X == use && readOnlyUses[parent.Sel.Name] && i > 1 {
			_, called := stack[i-2].(*ast.CallExpr)
			return called
		}
	case *ast.KeyValueExpr:
		// A composite literal's field the store is built into, as a constructor does.
		return parent.Key == use
	}
	return false
}

// sourceArg returns whether arg is an argument of outer, a call of a state Source method.
func sourceArg(pass *analysis.Pass, arg, outer ast.Node) bool {
	call, ok := outer.(*ast.CallExpr)
	if !ok || call.Fun == arg {
		return false
	}
	fn, ok := typeutil.Callee(pass.TypesInfo, call).(*types.Func)
	return ok && fn.Name() == "Source" && fn.Pkg() != nil && fn.Pkg().Path() == statePkg
}

// objectOf returns the variable or field e names, or nil.
func objectOf(pass *analysis.Pass, e ast.Expr) types.Object {
	switch e := ast.Unparen(e).(type) {
	case *ast.Ident:
		return pass.TypesInfo.Uses[e]
	case *ast.SelectorExpr:
		if s, ok := pass.TypesInfo.Selections[e]; ok && s.Kind() == types.FieldVal {
			return s.Obj()
		}
	}
	return nil
}

// dependsOn returns whether pkg imports path, directly or through the packages it imports, each visited once.
func dependsOn(pkg *types.Package, path string, seen map[*types.Package]bool) bool {
	for _, imp := range pkg.Imports() {
		if imp.Path() == path {
			return true
		}
		if !seen[imp] {
			seen[imp] = true
			if dependsOn(imp, path, seen) {
				return true
			}
		}
	}
	return false
}

func isTest(pass *analysis.Pass, pos token.Pos) bool {
	f := pass.Fset.File(pos)
	return f != nil && strings.HasSuffix(f.Name(), "_test.go")
}

// named returns whether t, or what it points to, is a named type of pkg called name, or of any name if name is empty.
func named(t types.Type, pkg, name string) bool {
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	n, ok := types.Unalias(t).(*types.Named)
	if !ok || n.Obj().Pkg() == nil {
		return false
	}
	return n.Obj().Pkg().Path() == pkg && (name == "" || n.Obj().Name() == name)
}

// enclosingFunc returns the function declaration the innermost node of stack is in, or nil at package level.
func enclosingFunc(stack []ast.Node) *ast.FuncDecl {
	for i := len(stack) - 1; i >= 0; i-- {
		if fn, ok := stack[i].(*ast.FuncDecl); ok {
			return fn
		}
	}
	return nil
}
