package index

import (
	"sort"
	"strings"
)

// Selection is the result of resolving a set of changed files against the index.
type Selection struct {
	// TestPackages are the packages whose tests must run, sorted.
	TestPackages []string `json:"testPackages"`
	// Codegen is true when a changed file lives in a generated tree, meaning
	// the diff should be verified with the module's codegen target rather than
	// by hunting for unit tests that do not exist there.
	Codegen bool `json:"codegen"`
	// GeneratedPackages are the generated packages the diff touched, sorted.
	GeneratedPackages []string `json:"generatedPackages,omitempty"`
	// Unresolved are changed files that map to no Go package, sorted. Docs,
	// manifests and testdata land here routinely and are not a problem.
	Unresolved []string `json:"unresolved,omitempty"`
	// UnresolvedGo are changed .go files that map to no package, sorted. Unlike
	// Unresolved this is a fault: every Go file in the module should belong to
	// a package, so a hit here means the index is stale or the path is wrong,
	// and the selection below it cannot be trusted to be complete.
	UnresolvedGo []string `json:"unresolvedGo,omitempty"`
	// Why maps each selected test package to the changed packages that pulled
	// it in. Populated only when explain is requested.
	Why map[string][]string `json:"why,omitempty"`

	// TotalTestPackages is the module-wide count, for reporting reduction.
	TotalTestPackages int `json:"totalTestPackages"`
}

// Reduction is the fraction of the module's test packages this selection avoids.
func (s *Selection) Reduction() float64 {
	if s.TotalTestPackages == 0 {
		return 0
	}
	return 1 - float64(len(s.TestPackages))/float64(s.TotalTestPackages)
}

// Options tunes selection.
type Options struct {
	// Generated lists module-relative path prefixes holding generated code.
	Generated []string
	// Explain populates Selection.Why.
	Explain bool
}

// Select resolves changed files to the test packages that cover them.
//
// Selection is recall-first: a changed file that cannot be resolved to a package,
// or that lands in a generated tree, never causes tests to be dropped. Generated
// packages additionally raise the Codegen flag, but their dependents' tests are
// still selected, because regenerating a clientset can break the code that
// consumes it.
//
// An unresolved .go file is recorded in UnresolvedGo. Callers that act on a
// selection must treat that as a hard failure rather than as an empty result:
// "no tests cover this diff" and "this diff was not understood" are identical
// on the wire and opposite in meaning.
func (ix *Index) Select(changedFiles []string, opts Options) *Selection {
	sel := &Selection{
		Codegen:           false,
		TotalTestPackages: len(ix.TestPackages()),
	}
	if opts.Explain {
		sel.Why = map[string][]string{}
	}

	tests := map[string]bool{}
	generated := map[string]bool{}

	for _, f := range changedFiles {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}

		pkg := ix.PackageForFile(f)
		if pkg == "" {
			sel.Unresolved = append(sel.Unresolved, f)
			if strings.HasSuffix(f, ".go") {
				sel.UnresolvedGo = append(sel.UnresolvedGo, f)
			}
			continue
		}

		if isGenerated(f, opts.Generated) {
			sel.Codegen = true
			generated[pkg] = true
		}

		// A changed package's own tests count as covering it; testClosure seeds
		// itself with the package, so coveredBy already reflects that.
		for _, t := range ix.CoveringTests(pkg) {
			tests[t] = true
			if opts.Explain {
				sel.Why[t] = appendUnique(sel.Why[t], pkg)
			}
		}
	}

	sel.TestPackages = sortedKeys(tests)
	sel.GeneratedPackages = sortedKeys(generated)
	sort.Strings(sel.Unresolved)
	sort.Strings(sel.UnresolvedGo)
	for t := range sel.Why {
		sort.Strings(sel.Why[t])
	}
	return sel
}

func isGenerated(file string, prefixes []string) bool {
	for _, p := range prefixes {
		if p != "" && strings.HasPrefix(file, p) {
			return true
		}
	}
	return false
}

func sortedKeys(m map[string]bool) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func appendUnique(s []string, v string) []string {
	for _, existing := range s {
		if existing == v {
			return s
		}
	}
	return append(s, v)
}
