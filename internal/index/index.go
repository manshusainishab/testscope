// Package index builds a reverse-dependency index of a Go module so that a set
// of changed files can be resolved to the set of test packages that transitively
// cover them.
package index

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// Package is the subset of `go list -json` output we need.
type Package struct {
	ImportPath string
	Dir        string
	Standard   bool

	GoFiles      []string
	TestGoFiles  []string
	XTestGoFiles []string

	Imports      []string
	TestImports  []string
	XTestImports []string

	Module *struct {
		Path string
		Dir  string
	}
}

// HasTests reports whether the package ships any test files, in-package or external.
func (p *Package) HasTests() bool {
	return len(p.TestGoFiles) > 0 || len(p.XTestGoFiles) > 0
}

// Index holds the loaded module graph and the derived reverse-dependency map.
type Index struct {
	ModuleRoot string
	ModulePath string

	Packages map[string]*Package // import path -> package
	// dirToPkg maps a module-relative directory to the package rooted there.
	dirToPkg map[string]string
	// coveredBy maps an import path to the test packages whose test binaries
	// transitively import it.
	coveredBy map[string]map[string]bool
}

// Load shells out to `go list` in dir and builds the index.
//
// A single `go list -json ./...` gives every package's *direct* imports; the
// transitive closure is computed here rather than by asking `go list -deps` per
// package, which would re-walk the same graph hundreds of times.
func Load(dir string) (*Index, error) {
	cmd := exec.Command("go", "list", "-e", "-json", "./...")
	cmd.Dir = dir

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("go list in %s: %w: %s", dir, err, stderr.String())
	}
	return New(&stdout)
}

// New builds an index from a stream of `go list -json` objects.
func New(r io.Reader) (*Index, error) {
	ix := &Index{
		Packages: map[string]*Package{},
		dirToPkg: map[string]string{},
	}

	dec := json.NewDecoder(r)
	for {
		var p Package
		if err := dec.Decode(&p); err == io.EOF {
			break
		} else if err != nil {
			return nil, fmt.Errorf("decoding go list output: %w", err)
		}
		if p.Standard || p.ImportPath == "" {
			continue
		}
		cp := p
		ix.Packages[p.ImportPath] = &cp

		if ix.ModuleRoot == "" && p.Module != nil {
			ix.ModuleRoot, ix.ModulePath = p.Module.Dir, p.Module.Path
		}
	}
	if len(ix.Packages) == 0 {
		return nil, fmt.Errorf("no packages found")
	}

	for path, p := range ix.Packages {
		if rel, ok := ix.relDir(p.Dir); ok {
			ix.dirToPkg[rel] = path
		}
	}
	ix.build()
	return ix, nil
}

func (ix *Index) relDir(dir string) (string, bool) {
	if ix.ModuleRoot == "" || dir == "" {
		return "", false
	}
	rel, err := filepath.Rel(ix.ModuleRoot, dir)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

// inModule reports whether an import path belongs to the module under analysis.
//
// Restricting graph traversal to in-module packages is sound: a package outside
// the module cannot import one inside it, so no path from a test binary to a
// changed package can leave and re-enter the module.
func (ix *Index) inModule(importPath string) bool {
	_, ok := ix.Packages[importPath]
	return ok
}

// build computes, for every package that has tests, the set of in-module
// packages its test binary transitively imports, and inverts that into
// coveredBy.
func (ix *Index) build() {
	ix.coveredBy = make(map[string]map[string]bool, len(ix.Packages))

	for path, p := range ix.Packages {
		if !p.HasTests() {
			continue
		}
		for dep := range ix.testClosure(path, p) {
			if ix.coveredBy[dep] == nil {
				ix.coveredBy[dep] = map[string]bool{}
			}
			ix.coveredBy[dep][path] = true
		}
	}
}

// testClosure returns the in-module packages reachable from p's test binary.
//
// The roots are p itself (in-package tests see its source directly) plus every
// import declared by p, its in-package tests, and its external _test package.
func (ix *Index) testClosure(path string, p *Package) map[string]bool {
	seen := map[string]bool{}

	queue := []string{path}
	for _, imports := range [][]string{p.Imports, p.TestImports, p.XTestImports} {
		queue = append(queue, imports...)
	}

	for len(queue) > 0 {
		cur := queue[len(queue)-1]
		queue = queue[:len(queue)-1]

		if seen[cur] || !ix.inModule(cur) {
			continue
		}
		seen[cur] = true
		queue = append(queue, ix.Packages[cur].Imports...)
	}
	return seen
}

// PackageForFile resolves a module-relative file path to the package that owns
// its directory. Files outside any Go package (testdata, YAML, docs) return "".
func (ix *Index) PackageForFile(file string) string {
	dir := filepath.ToSlash(filepath.Dir(filepath.Clean(file)))
	if dir == "." {
		dir = ""
	}
	return ix.dirToPkg[dir]
}

// CoveringTests returns the test packages that transitively cover importPath.
func (ix *Index) CoveringTests(importPath string) []string {
	out := make([]string, 0, len(ix.coveredBy[importPath]))
	for t := range ix.coveredBy[importPath] {
		out = append(out, t)
	}
	sort.Strings(out)
	return out
}

// TestPackages returns every package in the module that ships tests.
func (ix *Index) TestPackages() []string {
	var out []string
	for path, p := range ix.Packages {
		if p.HasTests() {
			out = append(out, path)
		}
	}
	sort.Strings(out)
	return out
}
