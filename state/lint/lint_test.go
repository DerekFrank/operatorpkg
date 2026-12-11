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

package lint_test

import (
	"fmt"
	"go/ast"
	"go/types"
	"regexp"
	"sort"
	"strings"
	"testing"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/analysistest"
	"golang.org/x/tools/go/types/typeutil"

	"github.com/awslabs/operatorpkg/state/lint"
)

// wrapped names what the testdata package wrapped hands out of the stores it wraps: outside it, a field of its values
// and its View's Fleet(); the results of its functions; and none of its Set* methods writes a store's object.
var wrapped = lint.Shared{
	Object: func(pass *analysis.Pass, e ast.Expr) bool {
		switch e := e.(type) {
		case *ast.SelectorExpr:
			s, ok := pass.TypesInfo.Selections[e]
			return ok && s.Kind() == types.FieldVal && pass.Pkg.Path() != "wrapped" && fromWrapped(s.Obj())
		case *ast.CallExpr:
			fn, ok := typeutil.Callee(pass.TypesInfo, e).(*types.Func)
			return ok && fromWrapped(fn) && strings.HasSuffix(fn.FullName(), "View).Fleet")
		}
		return false
	},
	Returns: func(pass *analysis.Pass, call *ast.CallExpr) bool {
		return fromWrapped(typeutil.Callee(pass.TypesInfo, call))
	},
	Exempt: func(_ *analysis.Pass, fn *types.Func) bool { return fromWrapped(fn) },
}

func fromWrapped(obj types.Object) bool {
	return obj != nil && obj.Pkg() != nil && obj.Pkg().Path() == "wrapped"
}

// TestShared checks that the rules that follow a store's objects follow what a Shared names too, and that, without
// one, they report none of it.
func TestShared(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), lint.AnalyzerWith(wrapped), "sharing", "wrapped")
	if got := diagnostics(analysistest.Run(ignore{}, analysistest.TestData(), lint.Analyzer, "sharing", "wrapped")); len(got) != 0 {
		t.Errorf("Analyzer reports, without a Shared,\n%v", got)
	}
}

// packages are the testdata packages: a controller that breaks and keeps each rule, one that reads a store through
// another package's alias of it, a package that reads no stores, one that registers controllers and builds and adds
// stores through the gate and otherwise, one whose builders it calls, and the state package and a subpackage of it,
// which the rules that exempt them don't report.
var packages = []string{"controllers", "aliased", "plain", "gated", "stores", "github.com/awslabs/operatorpkg/state", "github.com/awslabs/operatorpkg/state/statetest"}

// TestRules checks each rule with a passing and a failing case: readonly's writes of held objects and Derived;
// derived's keys and values that read a store, Subset values without a generated Equal, Contributions without a law
// test and stores built WithDerived read only as a source; holds a path drops; wakes' RequeueAfter without a deadline
// or a poll; and gate's controllers registered outside it, stores added to a manager and builders called outside a
// Register.
func TestRules(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), lint.Analyzer, packages...)
}

// TestAnalyzers checks that each rule's analyzer reports, of the testdata, what Analyzer reports of the rule, and
// something.
func TestAnalyzers(t *testing.T) {
	all := diagnostics(analysistest.Run(t, analysistest.TestData(), lint.Analyzer, packages...))
	if len(lint.Analyzers) == 0 {
		t.Fatal("no analyzers")
	}
	for _, a := range lint.Analyzers {
		t.Run(a.Name, func(t *testing.T) {
			if err := analysis.Validate([]*analysis.Analyzer{a}); err != nil {
				t.Fatal(err)
			}
			// Each rule's analyzer misses the other rules' wants, which aren't its to report.
			got := diagnostics(analysistest.Run(ignore{}, analysistest.TestData(), a, packages...))
			var want []string
			for _, d := range all {
				if d.category == a.Name {
					want = append(want, d.String())
				}
			}
			var gotStrings []string
			for _, d := range got {
				if d.category != a.Name {
					t.Errorf("%s reported under %q", d, d.category)
				}
				gotStrings = append(gotStrings, d.String())
			}
			if len(want) == 0 {
				t.Errorf("Analyzer reports nothing of %s", a.Name)
			}
			if fmt.Sprint(gotStrings) != fmt.Sprint(want) {
				t.Errorf("%s reports\n%v\nAnalyzer reports of it\n%v", a.Name, gotStrings, want)
			}
		})
	}
}

// TestNames checks the rules' names, which -<rule>=false and a diagnostic's category name.
func TestNames(t *testing.T) {
	var got []string
	for _, a := range lint.Analyzers {
		got = append(got, a.Name)
	}
	if want := []string{"readonly", "derived", "holds", "wakes", "gate"}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("rules are %v, want %v", got, want)
	}
}

// readers are the testdata packages of derived's per-field check: one that declares a store's derived fields and
// the DerivedFields of some, and one that reads them, in a reconcile, sources, wakes, a collector and a test.
var readers = []string{"readers/fields", "readers/controller"}

// TestUnreadFields checks that UnreadFields, of what derived and Analyzer find of each package, reports the fields
// whose declarations carry an // unread `<regexp>` comment, with a message the regexp matches, and no other.
func TestUnreadFields(t *testing.T) {
	for _, a := range []*analysis.Analyzer{lint.Analyzer, derivedAnalyzer(t)} {
		t.Run(a.Name, func(t *testing.T) {
			results := analysistest.Run(t, analysistest.TestData(), a, readers...)
			var reads []*lint.FieldReads
			want := map[string]*regexp.Regexp{}
			for _, r := range results {
				reads = append(reads, r.Result.(*lint.FieldReads))
				for _, f := range r.Pass.Files {
					for _, group := range f.Comments {
						for _, c := range group.List {
							if m := unreadComment.FindStringSubmatch(c.Text); m != nil {
								pos := r.Pass.Fset.Position(c.Pos())
								want[fmt.Sprintf("%s:%d", pos.Filename, pos.Line)] = regexp.MustCompile(m[1])
							}
						}
					}
				}
			}
			if len(want) == 0 {
				t.Fatal("no unread comments")
			}
			got := map[string]bool{}
			for _, f := range lint.UnreadFields(reads...) {
				line := fmt.Sprintf("%s:%d", f.Pos.Filename, f.Pos.Line)
				got[line] = true
				if re, ok := want[line]; !ok {
					t.Errorf("unexpected finding %s", f)
				} else if !re.MatchString(f.Message) {
					t.Errorf("finding %s doesn't match %s", f, re)
				}
			}
			for line, re := range want {
				if !got[line] {
					t.Errorf("%s: no finding matching %s", line, re)
				}
			}
		})
	}
}

var unreadComment = regexp.MustCompile("^// unread `(.*)`$")

func derivedAnalyzer(t *testing.T) *analysis.Analyzer {
	for _, a := range lint.Analyzers {
		if a.Name == "derived" {
			return a
		}
	}
	t.Fatal("no derived analyzer")
	return nil
}

type diagnostic struct {
	category, pos, message string
}

func (d diagnostic) String() string { return d.pos + ": " + d.message }

func diagnostics(results []*analysistest.Result) []diagnostic {
	var out []diagnostic
	for _, r := range results {
		if r.Pass == nil {
			continue
		}
		for _, d := range r.Diagnostics {
			out = append(out, diagnostic{category: d.Category, pos: r.Pass.Fset.Position(d.Pos).String(), message: d.Message})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].String() < out[j].String() })
	return out
}

// ignore is an analysistest.Testing that ignores the wants a single rule's analyzer doesn't meet.
type ignore struct{}

func (ignore) Errorf(string, ...any) {}
