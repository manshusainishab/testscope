package index

import (
	"reflect"
	"strings"
	"testing"
)

// fixture models a small module:
//
//	engine     <- imported by webhooks; has tests
//	webhooks   <- has tests
//	utils      <- imported by engine; no tests of its own
//	cli        <- no imports; tests live in an external _test package that
//	              imports query, so cli's tests cover query
//	query      <- no tests of its own, covered only via cli's external tests
//	client/gen <- generated, no tests, imported by webhooks
const fixture = `
{"ImportPath":"m/utils","Dir":"/m/utils","GoFiles":["u.go"],"Module":{"Path":"m","Dir":"/m"}}
{"ImportPath":"m/engine","Dir":"/m/engine","GoFiles":["e.go"],"TestGoFiles":["e_test.go"],
 "Imports":["m/utils"],"Module":{"Path":"m","Dir":"/m"}}
{"ImportPath":"m/client/gen","Dir":"/m/client/gen","GoFiles":["g.go"],"Module":{"Path":"m","Dir":"/m"}}
{"ImportPath":"m/webhooks","Dir":"/m/webhooks","GoFiles":["w.go"],"TestGoFiles":["w_test.go"],
 "Imports":["m/engine","m/client/gen"],"Module":{"Path":"m","Dir":"/m"}}
{"ImportPath":"m/query","Dir":"/m/query","GoFiles":["q.go"],"Module":{"Path":"m","Dir":"/m"}}
{"ImportPath":"m/cli","Dir":"/m/cli","GoFiles":["c.go"],"XTestGoFiles":["c_x_test.go"],
 "XTestImports":["m/query"],"Module":{"Path":"m","Dir":"/m"}}
{"ImportPath":"fmt","Standard":true,"Dir":"/usr/go/fmt","GoFiles":["f.go"]}
`

func load(t *testing.T) *Index {
	t.Helper()
	ix, err := New(strings.NewReader(fixture))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return ix
}

func TestStandardPackagesExcluded(t *testing.T) {
	ix := load(t)
	if _, ok := ix.Packages["fmt"]; ok {
		t.Error("stdlib package fmt should not be indexed")
	}
	if got, want := len(ix.Packages), 6; got != want {
		t.Errorf("indexed %d packages, want %d", got, want)
	}
}

func TestTestPackages(t *testing.T) {
	ix := load(t)
	want := []string{"m/cli", "m/engine", "m/webhooks"}
	if got := ix.TestPackages(); !reflect.DeepEqual(got, want) {
		t.Errorf("TestPackages() = %v, want %v", got, want)
	}
}

func TestCoveringTestsFollowsTransitiveImports(t *testing.T) {
	ix := load(t)

	// utils has no tests, but engine imports it and webhooks imports engine,
	// so a change to utils must run both.
	want := []string{"m/engine", "m/webhooks"}
	if got := ix.CoveringTests("m/utils"); !reflect.DeepEqual(got, want) {
		t.Errorf("CoveringTests(m/utils) = %v, want %v", got, want)
	}
}

func TestCoveringTestsIncludesOwnPackage(t *testing.T) {
	ix := load(t)
	got := ix.CoveringTests("m/engine")
	want := []string{"m/engine", "m/webhooks"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("CoveringTests(m/engine) = %v, want %v", got, want)
	}
}

// The CLI case omlahore raised on kyverno#16665: behaviour in one package is
// asserted from a sibling. A path-based mapper would skip cli's tests when
// query changes; following XTestImports does not.
func TestExternalTestImportsAreFollowed(t *testing.T) {
	ix := load(t)
	if got, want := ix.CoveringTests("m/query"), []string{"m/cli"}; !reflect.DeepEqual(got, want) {
		t.Errorf("CoveringTests(m/query) = %v, want %v", got, want)
	}
}

func TestPackageForFile(t *testing.T) {
	ix := load(t)
	for _, tc := range []struct{ file, want string }{
		{"engine/e.go", "m/engine"},
		{"webhooks/w.go", "m/webhooks"},
		{"engine/testdata/case.yaml", ""},
		{"README.md", ""},
	} {
		if got := ix.PackageForFile(tc.file); got != tc.want {
			t.Errorf("PackageForFile(%q) = %q, want %q", tc.file, got, tc.want)
		}
	}
}

func TestSelectResolvesChangedFile(t *testing.T) {
	ix := load(t)
	sel := ix.Select([]string{"utils/u.go"}, Options{})

	if want := []string{"m/engine", "m/webhooks"}; !reflect.DeepEqual(sel.TestPackages, want) {
		t.Errorf("TestPackages = %v, want %v", sel.TestPackages, want)
	}
	if sel.Codegen {
		t.Error("Codegen should be false for a non-generated change")
	}
	if sel.TotalTestPackages != 3 {
		t.Errorf("TotalTestPackages = %d, want 3", sel.TotalTestPackages)
	}
}

func TestSelectGeneratedRaisesCodegenAndKeepsDependents(t *testing.T) {
	ix := load(t)
	sel := ix.Select([]string{"client/gen/g.go"}, Options{Generated: []string{"client/"}})

	if !sel.Codegen {
		t.Error("Codegen should be true for a change under a generated prefix")
	}
	if want := []string{"m/client/gen"}; !reflect.DeepEqual(sel.GeneratedPackages, want) {
		t.Errorf("GeneratedPackages = %v, want %v", sel.GeneratedPackages, want)
	}
	// Recall-first: the generated package ships no tests, but webhooks imports
	// it, so webhooks' tests must still run.
	if want := []string{"m/webhooks"}; !reflect.DeepEqual(sel.TestPackages, want) {
		t.Errorf("TestPackages = %v, want %v", sel.TestPackages, want)
	}
}

func TestSelectRecordsUnresolvedFiles(t *testing.T) {
	ix := load(t)
	sel := ix.Select([]string{"docs/index.md", "engine/e.go"}, Options{})

	if want := []string{"docs/index.md"}; !reflect.DeepEqual(sel.Unresolved, want) {
		t.Errorf("Unresolved = %v, want %v", sel.Unresolved, want)
	}
	if len(sel.UnresolvedGo) != 0 {
		t.Errorf("a markdown file must not be reported as an unresolved Go file, got %v", sel.UnresolvedGo)
	}
	if len(sel.TestPackages) == 0 {
		t.Error("a resolvable file alongside an unresolvable one must still select tests")
	}
}

// A .go path that resolves to nothing means the index is stale or the path is
// wrong. Reporting it as an ordinary empty selection would read as "safe to skip
// everything", which is the exact failure this tool exists to prevent.
func TestSelectFlagsUnresolvedGoFilesSeparately(t *testing.T) {
	ix := load(t)
	sel := ix.Select([]string{"does/not/exist/x.go", "README.md"}, Options{})

	if want := []string{"does/not/exist/x.go"}; !reflect.DeepEqual(sel.UnresolvedGo, want) {
		t.Errorf("UnresolvedGo = %v, want %v", sel.UnresolvedGo, want)
	}
	if len(sel.Unresolved) != 2 {
		t.Errorf("Unresolved = %v, want both files", sel.Unresolved)
	}
	if len(sel.TestPackages) != 0 {
		t.Errorf("TestPackages = %v, want none", sel.TestPackages)
	}
	// The dangerous shape: a 100%% reduction that is really a lookup failure.
	if sel.Reduction() != 1 {
		t.Errorf("Reduction() = %v, want 1 (and UnresolvedGo is what distinguishes it)", sel.Reduction())
	}
}

func TestSelectExplain(t *testing.T) {
	ix := load(t)
	sel := ix.Select([]string{"utils/u.go"}, Options{Explain: true})

	if want := []string{"m/utils"}; !reflect.DeepEqual(sel.Why["m/webhooks"], want) {
		t.Errorf("Why[m/webhooks] = %v, want %v", sel.Why["m/webhooks"], want)
	}
}

func TestSelectDeduplicatesAcrossFiles(t *testing.T) {
	ix := load(t)
	sel := ix.Select([]string{"utils/u.go", "engine/e.go"}, Options{})

	if want := []string{"m/engine", "m/webhooks"}; !reflect.DeepEqual(sel.TestPackages, want) {
		t.Errorf("TestPackages = %v, want %v", sel.TestPackages, want)
	}
}

func TestReduction(t *testing.T) {
	ix := load(t)

	// query is covered by 1 of 3 test packages.
	sel := ix.Select([]string{"query/q.go"}, Options{})
	if got := sel.Reduction(); got < 0.66 || got > 0.67 {
		t.Errorf("Reduction() = %v, want ~0.667", got)
	}

	// An empty diff selects nothing and avoids everything.
	if got := ix.Select(nil, Options{}).Reduction(); got != 1 {
		t.Errorf("Reduction() on empty selection = %v, want 1", got)
	}
}

func TestNewRejectsEmptyInput(t *testing.T) {
	if _, err := New(strings.NewReader("")); err == nil {
		t.Error("New on empty input should error")
	}
}
