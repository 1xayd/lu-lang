package codegen

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func r4ToolWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func r4ToolProject(t *testing.T, dir, version, deps string) {
	t.Helper()
	src := "name = \"" + filepath.Base(dir) + "\"\nversion = \"" + version + "\"\n\n[dependencies]\n" + deps
	r4ToolWrite(t, filepath.Join(dir, ManifestFileName), src)
}

// N83: prerelease participates in comparison/equality instead of being ignored.
func TestRound4SemVerPrereleaseOrdering(t *testing.T) {
	cases := []struct {
		a, b string
		cmp  int
	}{
		{"1.0.0-alpha", "1.0.0", -1},
		{"1.0.0", "1.0.0-alpha", 1},
		{"1.0.0-alpha", "1.0.0-alpha", 0},
		{"1.0.0-alpha", "1.0.0-beta", -1},
		{"1.0.0-alpha.2", "1.0.0-alpha.10", -1},
		{"1.0.0-alpha.1", "1.0.0-alpha", 1},
		{"1.0.0-1", "1.0.0-alpha", -1},
		{"1.0.0+build.1", "1.0.0+build.2", 0},
	}
	for _, c := range cases {
		a, err := ParseSemVer(c.a)
		if err != nil {
			t.Fatalf("ParseSemVer(%q): %v", c.a, err)
		}
		b, err := ParseSemVer(c.b)
		if err != nil {
			t.Fatalf("ParseSemVer(%q): %v", c.b, err)
		}
		if got := CompareSemVer(a, b); got != c.cmp {
			t.Errorf("CompareSemVer(%q, %q) = %d, want %d", c.a, c.b, got, c.cmp)
		}
	}
	exact, err := ParseConstraint("=1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	pre, _ := ParseSemVer("1.0.0-alpha")
	rel, _ := ParseSemVer("1.0.0")
	if exact.Match(pre) {
		t.Errorf("=1.0.0 must not match prerelease 1.0.0-alpha")
	}
	if !exact.Match(rel) {
		t.Errorf("=1.0.0 must match 1.0.0")
	}
	preExact, err := ParseConstraint("=1.0.0-alpha")
	if err != nil {
		t.Fatal(err)
	}
	if !preExact.Match(pre) {
		t.Errorf("=1.0.0-alpha must match 1.0.0-alpha")
	}
}

// N66: path dependencies resolve to canonical locations for identity, so two
// different directories with the same relative spec conflict and one actual
// directory reached through different relative specs is one source.
func TestRound4PathDependencyIdentity(t *testing.T) {
	base := t.TempDir()
	shared := filepath.Join(base, "pm", "shared")
	xShared := filepath.Join(base, "pm", "x", "shared")
	xB := filepath.Join(base, "pm", "x", "b")
	for _, d := range []string{shared, xShared, xB} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	r4ToolProject(t, shared, "1.0.0", "")
	r4ToolWrite(t, filepath.Join(shared, "init.lu"), "return { who = \"ROOT\" }\n")
	r4ToolProject(t, xShared, "2.0.0", "")
	r4ToolWrite(t, filepath.Join(xShared, "init.lu"), "return { who = \"X\" }\n")
	r4ToolProject(t, xB, "1.0.0", "a = { path = \"../shared\" }\n")
	r4ToolWrite(t, filepath.Join(xB, "init.lu"), "local a = require(\"a\")\nreturn { who = a.who }\n")

	proj := filepath.Join(base, "pm", "proj")
	r4ToolProject(t, proj, "1.0.0", "a = { path = \"../shared\" }\nb = { path = \"../x/b\" }\n")
	r4ToolWrite(t, filepath.Join(proj, "main.lu"), "print(require(\"b\").who)\n")
	if _, err := InstallProject(proj, false); err == nil || !strings.Contains(err.Error(), "conflict") {
		t.Fatalf("expected a canonical path conflict for two different ../shared directories, got %v", err)
	}

	// The same actual directory reached as ../../shared from b must be treated
	// as one source, not a conflict.
	xB2 := filepath.Join(base, "pm", "x", "b2")
	if err := os.MkdirAll(xB2, 0o755); err != nil {
		t.Fatal(err)
	}
	r4ToolProject(t, xB2, "1.0.0", "a = { path = \"../../shared\" }\n")
	r4ToolWrite(t, filepath.Join(xB2, "init.lu"), "local a = require(\"a\")\nreturn { who = a.who }\n")
	proj2 := filepath.Join(base, "pm", "proj2")
	r4ToolProject(t, proj2, "1.0.0", "a = { path = \"../shared\" }\nb2 = { path = \"../x/b2\" }\n")
	lf, err := InstallProject(proj2, false)
	if err != nil {
		t.Fatalf("install through equivalent relative specs should succeed: %v", err)
	}
	if len(lf.Packages) != 2 {
		t.Fatalf("expected a and b2 in the lock, got %+v", lf.Packages)
	}
	if _, err := os.Stat(filepath.Join(PackagesDir(proj2), "a", "init.lu")); err != nil {
		t.Fatalf("a was not materialized: %v", err)
	}
}

// N67: on case-insensitive filesystems dependency names that differ only by
// case are a clear conflict, not a silent overwrite.
func TestRound4CaseInsensitiveDependencyNames(t *testing.T) {
	if !foldDepCase(runtime.GOOS) {
		t.Skip("case-insensitive filesystem semantics not applicable on this host")
	}
	base := t.TempDir()
	p1 := filepath.Join(base, "p1")
	p2 := filepath.Join(base, "p2")
	r4ToolProject(t, p1, "1.0.0", "")
	r4ToolWrite(t, filepath.Join(p1, "init.lu"), "return { who = \"P1\" }\n")
	r4ToolProject(t, p2, "2.0.0", "")
	r4ToolWrite(t, filepath.Join(p2, "init.lu"), "return { who = \"P2\" }\n")
	proj := filepath.Join(base, "proj")
	r4ToolProject(t, proj, "1.0.0", "Pkg = { path = \"../p1\" }\npkg = { path = \"../p2\" }\n")
	_, err := InstallProject(proj, false)
	if err == nil || !strings.Contains(err.Error(), "differ only by case") {
		t.Fatalf("expected a case-collision error, got %v", err)
	}
	if _, serr := os.Stat(filepath.Join(PackagesDir(proj), "pkg")); !os.IsNotExist(serr) {
		t.Fatalf("no package should have been installed after the collision (err=%v)", serr)
	}
}

// N73: a failed install must leave the previously installed package content
// and lu.lock consistent.
func TestRound4FailedInstallPreservesPackagesAndLock(t *testing.T) {
	base := t.TempDir()
	dep := filepath.Join(base, "dep")
	r4ToolProject(t, dep, "1.0.0", "")
	r4ToolWrite(t, filepath.Join(dep, "init.lu"), "return { v = \"1.0.0\" }\n")
	proj := filepath.Join(base, "proj")
	r4ToolProject(t, proj, "1.0.0", "dep = { path = \"../dep\", version = \"^1.0.0\" }\n")
	r4ToolWrite(t, filepath.Join(proj, "main.lu"), "print(require(\"dep\").v)\n")
	if _, err := InstallProject(proj, false); err != nil {
		t.Fatalf("initial install: %v", err)
	}
	lock1, err := os.ReadFile(filepath.Join(proj, LockFileName))
	if err != nil {
		t.Fatal(err)
	}
	// Publish an incompatible version in the dependency.
	r4ToolProject(t, dep, "2.0.0", "")
	r4ToolWrite(t, filepath.Join(dep, "init.lu"), "return { v = \"2.0.0\" }\n")
	if _, err := InstallProject(proj, false); err == nil || !strings.Contains(err.Error(), "does not satisfy") {
		t.Fatalf("expected version mismatch, got %v", err)
	}
	installed, err := os.ReadFile(filepath.Join(PackagesDir(proj), "dep", "init.lu"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(installed), `"1.0.0"`) {
		t.Fatalf("failed install replaced package contents: %q", installed)
	}
	lock2, err := os.ReadFile(filepath.Join(proj, LockFileName))
	if err != nil {
		t.Fatal(err)
	}
	if string(lock1) != string(lock2) {
		t.Fatalf("failed install rewrote lu.lock:\n%s\n---\n%s", lock1, lock2)
	}
}

// N74: same-directory and nested copies are rejected before deleting anything.
func TestRound4CopyDirRejectsSameAndNested(t *testing.T) {
	base := t.TempDir()
	src := filepath.Join(base, "src")
	r4ToolWrite(t, filepath.Join(src, "marker.txt"), "keep me")
	if err := copyDir(src, src); err == nil || !strings.Contains(err.Error(), "same directory") {
		t.Fatalf("copyDir(src, src) should fail cleanly, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(src, "marker.txt")); err != nil {
		t.Fatalf("same-directory copy deleted source contents: %v", err)
	}
	nested := filepath.Join(src, "inner")
	if err := copyDir(src, nested); err == nil || !strings.Contains(err.Error(), "inside") {
		t.Fatalf("copyDir into a subdirectory should fail cleanly, got %v", err)
	}
	if _, err := os.Stat(nested); !os.IsNotExist(err) {
		t.Fatalf("nested destination was created (err=%v)", err)
	}
	if _, err := os.Stat(filepath.Join(src, "marker.txt")); err != nil {
		t.Fatalf("nested rejection removed source contents: %v", err)
	}

	// Full install: a path dependency pointing at its own install directory
	// errors without deleting the existing package directory.
	proj := filepath.Join(base, "proj")
	pkg := filepath.Join(PackagesDir(proj), "a")
	r4ToolWrite(t, filepath.Join(pkg, "marker.txt"), "still here")
	r4ToolWrite(t, filepath.Join(pkg, "init.lu"), "return {}\n")
	r4ToolProject(t, proj, "1.0.0", "a = { path = \".lu/packages/a\" }\n")
	if _, err := InstallProject(proj, false); err == nil || !strings.Contains(err.Error(), "same directory") {
		t.Fatalf("self-referential package path should fail, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(pkg, "marker.txt")); err != nil {
		t.Fatalf("failed self-referential install deleted the package: %v", err)
	}
}

// N75: failed add/remove restores the manifest and leaves packages alone.
func TestRound4AddRemoveRollback(t *testing.T) {
	base := t.TempDir()
	proj := filepath.Join(base, "proj")
	r4ToolProject(t, proj, "1.0.0", "")
	manifestPath := filepath.Join(proj, ManifestFileName)
	before, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := AddDependency(proj, Dependency{Name: "bad", Path: filepath.Join(base, "does-not-exist")}, false); err == nil {
		t.Fatal("adding a missing path dependency should fail")
	}
	after, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatalf("failed add modified the manifest:\n%s\n---\n%s", before, after)
	}

	good := filepath.Join(base, "good")
	r4ToolProject(t, good, "1.0.0", "")
	r4ToolWrite(t, filepath.Join(good, "init.lu"), "return {}\n")
	r4ToolProject(t, proj, "1.0.0", "good = { path = \"../good\" }\nmissing = { path = \"../nope\" }\n")
	before, err = os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RemoveDependency(proj, "good", false); err == nil {
		t.Fatal("removing with another broken dependency should fail")
	}
	after, err = os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatalf("failed remove modified the manifest:\n%s\n---\n%s", before, after)
	}
}
