package gen_test

import (
	"bytes"
	"errors"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/tools/go/packages"

	"github.com/awslabs/operatorpkg/state/gen"
)

var update = flag.Bool("update", false, "rewrite the golden files")

// statePkg is the state package the testdata's generated code refers to, the real one, which TestCompile builds it
// against.
const statePkg = "github.com/awslabs/operatorpkg/state"

var cfg = gen.Config{StatePackage: statePkg}

// dirs returns the directories of root, each a package.
func dirs(t *testing.T, root string) []string {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			out = append(out, filepath.Join(root, e.Name()))
		}
	}
	return out
}

// generate generates the package in dir, which has markers, and returns its file.
func generate(t *testing.T, dir string) []byte {
	t.Helper()
	files, err := gen.Generate(cfg, "./"+dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].Content == nil {
		t.Fatalf("got %d files, want one with content", len(files))
	}
	if want, _ := filepath.Abs(filepath.Join(dir, gen.DefaultOutputFile)); files[0].Path != want {
		t.Fatalf("got path %s, want %s", files[0].Path, want)
	}
	return files[0].Content
}

// compareGolden compares got with the golden file at path, rewriting it with -update.
func compareGolden(t *testing.T, path string, got []byte) {
	t.Helper()
	if *update {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v; run go test -update to write it", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s differs; run go test -update to rewrite it\n--- got\n%s\n--- want\n%s", path, got, want)
	}
}

// TestGolden generates each package of testdata/golden and compares its file with the one checked in, which
// TestCompile builds.
func TestGolden(t *testing.T) {
	for _, dir := range dirs(t, "testdata/golden") {
		t.Run(filepath.Base(dir), func(t *testing.T) {
			compareGolden(t, filepath.Join(dir, gen.DefaultOutputFile), generate(t, dir))
		})
	}
}

// TestErrors generates each package of testdata/errors, each of which has wrong markers, and compares the errors, with
// their positions relative to the package, with its errors.golden.
func TestErrors(t *testing.T) {
	for _, dir := range dirs(t, "testdata/errors") {
		t.Run(filepath.Base(dir), func(t *testing.T) {
			files, err := gen.Generate(cfg, "./"+dir)
			var errs gen.Errors
			if !errors.As(err, &errs) {
				t.Fatalf("got files %v, error %v; want gen.Errors", files, err)
			}
			abs, _ := filepath.Abs(dir)
			got := strings.ReplaceAll(errs.Error(), abs+string(filepath.Separator), "") + "\n"
			compareGolden(t, filepath.Join(dir, "errors.golden"), []byte(got))
		})
	}
}

// TestDeterministic generates every golden package at once, twice, and the second time with each generated file
// replaced by one that doesn't compile, which the generator ignores: the output depends only on the source, and is
// each package's golden file, which a run of the package alone generates, though crossb reads crossa's generated
// Equals, which in a run of both crossa's file doesn't declare.
func TestDeterministic(t *testing.T) {
	var patterns []string
	for _, dir := range dirs(t, "testdata/golden") {
		patterns = append(patterns, "./"+dir)
	}
	first, err := gen.Generate(cfg, patterns...)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range first {
		original, err := os.ReadFile(f.Path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(f.Content, original) {
			t.Errorf("%s differs between a run of every golden package and its golden file\n--- got\n%s", f.Path, f.Content)
		}
		t.Cleanup(func() { _ = os.WriteFile(f.Path, original, 0o644) })
		stale := []byte("package " + filepath.Base(filepath.Dir(f.Path)) + "\n\nvar Fields = undefined\n\nfunc (a All) Equal() {}\n")
		if err := os.WriteFile(f.Path, stale, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	second, err := gen.Generate(cfg, patterns...)
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != len(second) {
		t.Fatalf("got %d files, then %d", len(first), len(second))
	}
	for i := range first {
		if first[i].Path != second[i].Path || !bytes.Equal(first[i].Content, second[i].Content) {
			t.Errorf("%s differs between runs", first[i].Path)
		}
	}
}

// TestDependencyWithoutFile generates crossb alone, a dependency of which, crossa, has its Equals and contribution
// generated: with crossa's generated file missing, then stale, then declaring an Equal of a type crossa doesn't mark,
// crossb's file is still its golden file, as it reads crossa's markers, not its generated file.
func TestDependencyWithoutFile(t *testing.T) {
	path := filepath.Join("testdata/golden/crossa", gen.DefaultOutputFile)
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.WriteFile(path, original, 0o644) })
	want, err := os.ReadFile(filepath.Join("testdata/golden/crossb", gen.DefaultOutputFile))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name  string
		write func() error
	}{
		{"missing", func() error { return os.Remove(path) }},
		{"stale", func() error {
			return os.WriteFile(path, []byte("package crossa\n\nfunc (a Limits) Equal() {}\n"), 0o644)
		}},
		{"declaring an Equal no marker asks for", func() error {
			return os.WriteFile(path, append(slices.Clip(original), []byte("\nfunc (a Window) Equal(b Window) bool { return a == b }\n")...), 0o644)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if err := c.write(); err != nil {
				t.Fatal(err)
			}
			if got := generate(t, "testdata/golden/crossb"); !bytes.Equal(got, want) {
				t.Errorf("crossb differs from its golden file with crossa's generated file %s\n--- got\n%s", c.name, got)
			}
		})
	}
}

// TestNoMarkers returns a file without content for a package without markers, whose stale file is removed.
func TestNoMarkers(t *testing.T) {
	files, err := gen.Generate(cfg, "github.com/awslabs/operatorpkg/state/statetest")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].Content != nil || filepath.Base(files[0].Path) != gen.DefaultOutputFile {
		t.Fatalf("got %+v, want one file without content", files)
	}
}

// TestCompile type-checks each golden package, its generated file included, against the state package, and runs
// go vet and the tests of the packages, which exercise the generated code.
func TestCompile(t *testing.T) {
	var patterns []string
	for _, dir := range dirs(t, "testdata/golden") {
		patterns = append(patterns, "./"+dir)
	}
	pkgs, err := packages.Load(&packages.Config{Mode: packages.NeedName | packages.NeedTypes | packages.NeedSyntax | packages.NeedTypesInfo}, patterns...)
	if err != nil {
		t.Fatal(err)
	}
	for _, pkg := range pkgs {
		for _, e := range pkg.Errors {
			t.Errorf("%s: %v", pkg.PkgPath, e)
		}
	}
	for _, args := range [][]string{{"vet"}, {"test", "-count=1"}} {
		cmd := exec.Command("go", append(args, patterns...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("go %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
}
