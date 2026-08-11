// Command testscope resolves a set of changed files in a Go module to the
// minimal set of test packages that transitively cover them.
//
// Selection follows the import graph rather than directory names, so a change
// in a leaf package still selects the tests of everything that depends on it.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/manshusainishab/testscope/internal/index"
)

const usage = `testscope - map changed files to the Go test packages that cover them

usage:
  testscope [flags] [file ...]
  testscope [flags] -diff <ref>

Files are module-relative paths. With -diff, the changed set is taken from
'git diff --name-only <ref>' instead of the arguments.

flags:
`

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "testscope:", err)
		os.Exit(1)
	}
}

func run() error {
	var (
		repo      = flag.String("repo", ".", "path to the Go module to analyse")
		diff      = flag.String("diff", "", "take changed files from 'git diff --name-only <ref>'")
		generated = flag.String("generated", "", "comma-separated module-relative prefixes holding generated code")
		asJSON    = flag.Bool("json", false, "emit the selection as JSON")
		explain   = flag.Bool("explain", false, "report which changed package selected each test package")
		quiet     = flag.Bool("quiet", false, "print only the selected package list, one per line")
		strict    = flag.Bool("strict", false, "exit non-zero if any changed .go file could not be resolved to a package")
	)
	flag.Usage = func() {
		fmt.Fprint(flag.CommandLine.Output(), usage)
		flag.PrintDefaults()
	}
	flag.Parse()

	changed := flag.Args()
	if *diff != "" {
		var err error
		if changed, err = gitDiff(*repo, *diff); err != nil {
			return err
		}
	}
	if len(changed) == 0 {
		return fmt.Errorf("no changed files given; pass paths or use -diff")
	}

	ix, err := index.Load(*repo)
	if err != nil {
		return err
	}

	sel := ix.Select(changed, index.Options{
		Generated: splitPrefixes(*generated),
		Explain:   *explain,
	})

	switch {
	case *asJSON:
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(sel); err != nil {
			return err
		}
	case *quiet:
		for _, p := range sel.TestPackages {
			fmt.Println(p)
		}
	default:
		report(ix, sel, len(changed))
	}

	// An unresolved .go file means the selection may be missing coverage. Under
	// -strict that is an error, because a caller cannot distinguish "nothing
	// covers this diff" from "this diff was not understood".
	if *strict && len(sel.UnresolvedGo) > 0 {
		return fmt.Errorf("%d changed .go file(s) resolved to no package; selection is not trustworthy:\n  %s",
			len(sel.UnresolvedGo), strings.Join(sel.UnresolvedGo, "\n  "))
	}
	return nil
}

func report(ix *index.Index, sel *index.Selection, changedCount int) {
	fmt.Printf("module     %s\n", ix.ModulePath)
	fmt.Printf("changed    %d file(s)\n", changedCount)
	fmt.Printf("selected   %d of %d test packages (%.1f%% avoided)\n",
		len(sel.TestPackages), sel.TotalTestPackages, sel.Reduction()*100)

	if sel.Codegen {
		fmt.Printf("\ncodegen    diff touches generated code; run the module's codegen"+
			" verification target.\n           generated packages: %s\n",
			strings.Join(sel.GeneratedPackages, ", "))
	}
	if len(sel.Unresolved) > 0 {
		fmt.Printf("\nunresolved %d file(s) map to no Go package (docs, testdata, manifests):\n",
			len(sel.Unresolved))
		for _, f := range sel.Unresolved {
			fmt.Printf("           %s\n", f)
		}
	}
	if len(sel.UnresolvedGo) > 0 {
		fmt.Printf("\nWARNING    %d changed .go file(s) resolved to no package. Every Go file in\n"+
			"           the module should belong to one, so the index is stale or the path\n"+
			"           is wrong. Do not treat the selection below as complete.\n",
			len(sel.UnresolvedGo))
	}

	if len(sel.TestPackages) == 0 {
		fmt.Println("\nno Go test packages cover this diff")
		return
	}

	fmt.Println("\ntest packages:")
	for _, p := range sel.TestPackages {
		fmt.Printf("  %s\n", p)
		if sel.Why != nil {
			fmt.Printf("      <- %s\n", strings.Join(sel.Why[p], ", "))
		}
	}
	fmt.Printf("\ngo test %s\n", strings.Join(sel.TestPackages, " "))
}

func gitDiff(repo, ref string) ([]string, error) {
	cmd := exec.Command("git", "diff", "--name-only", ref)
	cmd.Dir = repo

	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("git diff %s: %w: %s", ref, err, strings.TrimSpace(stderr.String()))
	}

	var files []string
	for _, line := range strings.Split(stdout.String(), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			files = append(files, line)
		}
	}
	return files, nil
}

func splitPrefixes(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
