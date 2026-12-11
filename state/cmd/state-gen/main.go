// Command state-gen generates zz_generated.state.go in each package it's given, from the +state markers of the
// package's types:
//
//	// +state:equal
//
// on a struct type generates its Equal, field by field;
//
//	// +state:derived:store=Node,key=string,object=*corev1.Node
//
// on a Derived struct generates the aliases of its store's types, Entry, Reader, Change and Store, and its
// Fields, by slot, store= being needed, and prefixing them, only in a package of more than one; and
//
//	// +state:subset=Object.Status.ProviderID,Derived.Deleting
//
// on a struct type generates its SubsetSpec, <Type>Subset, filling its fields from the paths in order, and its Equal,
// store=Name naming the +state:derived store it reads in a package of more than one;
//
//	// +state:holds[,source=<KeyType>]
//
// on a field of a +state:derived struct, one whose type is its own state.Contribution, makes its handle in Fields a
// state.HoldableField, which has Holds, of sources keyed by the store's key, or by the KeyType source= names; and
//
//	// +state:contribution=sum|value|latest[,into=F]
//
// on a struct type generates its Update(f F, prev T) F, Equal and Covers, of the kind's semantics, F being T unless
// into= names it, and a value's always T; a latest also takes by=, tiebreak= and count=. A type with its own Covers
// keeps it.
//
// A field of a type marked in another package, the run's or a dependency, reads what that type's markers generate,
// not that package's generated file, so one run of many packages writes what a run of each writes, and a run writes
// the same whether or not the other packages' generated files exist yet.
//
// Usage:
//
//	state-gen [-state-package path] [-output-file name] packages...
package main

import (
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"

	"github.com/awslabs/operatorpkg/state/gen"
)

func main() {
	var cfg gen.Config
	flag.StringVar(&cfg.StatePackage, "state-package", gen.DefaultStatePackage, "import path of the state package the generated code refers to")
	flag.StringVar(&cfg.OutputFile, "output-file", gen.DefaultOutputFile, "name of the file generated in each package")
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(), "usage: state-gen [flags] packages...\n")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() == 0 {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(cfg, flag.Args()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(cfg gen.Config, patterns []string) error {
	files, err := gen.Generate(cfg, patterns...)
	if err != nil {
		return err
	}
	for _, f := range files {
		if f.Content == nil {
			if err := os.Remove(f.Path); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			continue
		}
		if err := os.WriteFile(f.Path, f.Content, 0o644); err != nil {
			return err
		}
	}
	return nil
}
