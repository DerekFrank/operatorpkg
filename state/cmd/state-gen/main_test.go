package main

import (
	"bytes"
	"os"
	"testing"

	"github.com/awslabs/operatorpkg/state/gen"
)

// TestRun regenerates a golden package's file, which leaves it byte for byte as checked in, and reports a package's
// errors without writing.
func TestRun(t *testing.T) {
	cfg := gen.Config{StatePackage: "github.com/awslabs/operatorpkg/state/gen/testdata/stub/state", OutputFile: gen.DefaultOutputFile}
	path := "../../gen/testdata/golden/single/" + gen.DefaultOutputFile
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := run(cfg, []string{"../../gen/testdata/golden/single"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, want) {
		t.Errorf("%s changed on a rerun", path)
	}
	if err := run(cfg, []string{"../../gen/testdata/errors/nokind"}); err == nil {
		t.Error("got no error for a package with errors")
	}
	if _, err := os.Stat("../../gen/testdata/errors/nokind/" + gen.DefaultOutputFile); !os.IsNotExist(err) {
		t.Errorf("wrote a file for a package with errors: %v", err)
	}
}
