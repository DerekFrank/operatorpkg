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
	"flag"
	"fmt"
	"io"
	"os"

	"golang.org/x/tools/go/analysis"
	analysischecker "golang.org/x/tools/go/analysis/checker"
	"golang.org/x/tools/go/packages"
)

// Main runs analyzers, a consumer's as well as the package's, on the packages its arguments name, as multichecker.Main
// does, -<analyzer>=false turning one off and -test=false skipping tests, then wakefilter's per-field check across all
// of them, which no analyzer of one package can make: it prints each diagnostic, and each field UnreadFields returns,
// and exits 3 if there's any, or 1 if the packages don't load.
func Main(analyzers ...*analysis.Analyzer) {
	flags := flag.NewFlagSet(os.Args[0], flag.ExitOnError)
	enabled := map[*analysis.Analyzer]*bool{}
	for _, a := range analyzers {
		enabled[a] = flags.Bool(a.Name, true, "enable "+a.Name+": "+a.Doc)
	}
	tests := flags.Bool("test", true, "analyze tests too, whose reads of a field are no reader of it")
	_ = flags.Parse(os.Args[1:])
	var run []*analysis.Analyzer
	for _, a := range analyzers {
		if *enabled[a] {
			run = append(run, a)
		}
	}
	code, err := Run(os.Stderr, run, *tests, flags.Args()...)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	os.Exit(code)
}

// Run is Main's run, of analyzers, on the packages patterns name, printing to w: it returns 3 if there's a diagnostic
// or a field without a reader, 1 and an error if the packages don't load or an analyzer fails, and 0 otherwise.
func Run(w io.Writer, analyzers []*analysis.Analyzer, tests bool, patterns ...string) (int, error) {
	if err := analysis.Validate(analyzers); err != nil {
		return 1, err
	}
	pkgs, err := packages.Load(&packages.Config{Mode: packages.LoadAllSyntax, Tests: tests}, patterns...)
	if err != nil {
		return 1, err
	}
	if n := packages.PrintErrors(pkgs); n > 0 {
		return 1, fmt.Errorf("%d errors loading packages", n)
	}
	graph, err := analysischecker.Analyze(analyzers, pkgs, nil)
	if err != nil {
		return 1, err
	}
	if err := graph.PrintText(w, -1); err != nil {
		return 1, err
	}
	code := 0
	var reads []*FieldReads
	for act := range graph.All() {
		if act.Err != nil {
			return 1, act.Err
		}
		if !act.IsRoot {
			continue
		}
		if len(act.Diagnostics) > 0 {
			code = 3
		}
		if r, ok := act.Result.(*FieldReads); ok && r != nil {
			reads = append(reads, r)
		}
	}
	for _, f := range UnreadFields(reads...) {
		fmt.Fprintln(w, f)
		code = 3
	}
	return code, nil
}
