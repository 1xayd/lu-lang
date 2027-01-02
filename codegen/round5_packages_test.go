package codegen

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestSemVerAndConstraints(t *testing.T) {
	cases := []struct {
		a, b string
		cmp  int
	}{
		{"1.2.3", "1.2.3", 0},
		{"1.2.3", "1.2.4", -1},
		{"1.10.0", "1.9.9", 1},
		{"v2.0.0", "1.99.99", 1},
		{"1.2", "1.2.0", 0},
		{"1.2.3-beta", "1.2.3", -1},
		{"1.2.3", "1.2.3-beta", 1},
		{"1.2.3-alpha", "1.2.3-alpha", 0},
		{"1.2.3-alpha", "1.2.3-beta", -1},
		{"1.2.3-alpha.2", "1.2.3-alpha.10", -1},
		{"1.2.3-alpha.1", "1.2.3-alpha", 1},
		{"1.2.3-1", "1.2.3-alpha", -1},
	}
	for _, c := range cases {
		va, err := ParseSemVer(c.a)
		if err != nil {
			t.Fatalf("ParseSemVer(%q): %v", c.a, err)
		}
		vb, err := ParseSemVer(c.b)
		if err != nil {
			t.Fatalf("ParseSemVer(%q): %v", c.b, err)
		}
		if got := CompareSemVer(va, vb); got != c.cmp {
			t.Errorf("CompareSemVer(%q, %q) = %d, want %d", c.a, c.b, got, c.cmp)
		}
	}
	for _, bad := range []string{"", "x", "1.2.3.4", "1.-2.0", "1..2"} {
		if _, err := ParseSemVer(bad); err == nil {
			t.Errorf("ParseSemVer(%q) unexpectedly succeeded", bad)
		}
	}
	matches := []struct {
		constraint string
		version    string
		want       bool
	}{
		{"^1.2.0", "1.2.0", true},
		{"^1.2.0", "1.9.9", true},
		{"^1.2.0", "1.1.9", false},
		{"^1.2.0", "2.0.0", false},
		{"^0.2.3", "0.2.9", true},
		{"^0.2.3", "0.3.0", false},
		{"^0.0.3", "0.0.3", true},
		{"^0.0.3", "0.0.4", false},
		{"~1.2.3", "1.2.9", true},
		{"~1.2.3", "1.3.0", false},
		{"~0.1.0", "0.1.5", true},
		{"~0.1.0", "0.2.0", false},
		{">=1.0.0, <2.0.0", "1.5.0", true},
		{">=1.0.0, <2.0.0", "2.0.0", false},
		{">1.2.3", "1.2.3", false},
		{">1.2.3", "1.2.4", true},
		{"<=1.2.3", "1.2.3", true},
		{"=1.2.3", "1.2.3", true},
		{"1.2.3", "1.2.3", true},
		{"1.2.3", "1.2.4", false},
		{"*", "99.0.0", true},
	}
	for _, c := range matches {
		con, err := ParseConstraint(c.constraint)
		if err != nil {
			t.Fatalf("ParseConstraint(%q): %v", c.constraint, err)
		}
		v, err := ParseSemVer(c.version)
		if err != nil {
			t.Fatalf("ParseSemVer(%q): %v", c.version, err)
		}
		if got := con.Match(v); got != c.want {
			t.Errorf("constraint %q match %q = %v, want %v", c.constraint, c.version, got, c.want)
		}
	}
	for _, bad := range []string{"^", "~x", ">=", "1.2.3,", "^1.x"} {
		if _, err := ParseConstraint(bad); err == nil {
			t.Errorf("ParseConstraint(%q) unexpectedly succeeded", bad)
		}
	}
}

func TestManifestParseAndFormat(t *testing.T) {
	src := `# comment
name = "demo"   # trailing comment
version = "1.2.3"

[dependencies]
zeta = { git = "https://example.com/z.git", branch = "main", version = "~0.2.0" }
alpha = { path = "../alpha", version = "^1.0.0" }
beta = "../beta"
gamma = { git = "../g", rev = "abc123" }
`
	m, err := ParseManifest(src)
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}
	if m.Name != "demo" || m.Version != "1.2.3" || len(m.Deps) != 4 {
		t.Fatalf("unexpected manifest: %+v", m)
	}
	if m.Deps[0].Name != "alpha" || m.Deps[1].Name != "beta" || m.Deps[2].Name != "gamma" || m.Deps[3].Name != "zeta" {
		t.Fatalf("dependencies not sorted: %+v", m.Deps)
	}
	if m.Deps[1].Path != "../beta" {
		t.Errorf("bare string dependency should be a path: %+v", m.Deps[1])
	}
	if m.Deps[3].Branch != "main" || m.Deps[3].Version != "~0.2.0" {
		t.Errorf("git fields not parsed: %+v", m.Deps[3])
	}
	out := FormatManifest(m)
	m2, err := ParseManifest(out)
	if err != nil {
		t.Fatalf("reparse formatted manifest: %v\n%s", err, out)
	}
	if !reflect.DeepEqual(m, m2) {
		t.Fatalf("format/parse round-trip mismatch:\n%+v\n%+v\n%s", m, m2, out)
	}
	if FormatManifest(m) != out {
		t.Errorf("FormatManifest is not deterministic")
	}
	bad := []string{
		"name = \"x\"\n[dependencies]\na = { path = \"../a\", git = \"u\" }\n",
		"name = \"x\"\n[dependencies]\na = { path = \"../a\", tag = \"v1\", branch = \"b\" }\n",
		"name = \"x\"\n[dependencies]\na = { path = \"../a\", version = \"^\" }\n",
		"name = \"x\"\n[dependencies]\na = { path = \"../a\" }\na = { path = \"../b\" }\n",
		"name = \"x\"\n[unknown]\na = \"b\"\n",
		"name = \"x\"\nversion = \"not-semver\"\n",
		"name = \"x\"\n[dependencies]\nbad name = { path = \"../a\" }\n",
		"name = \"x\"\n[dependencies]\na = { path = \"../a\", mystery = \"1\" }\n",
	}
	for _, b := range bad {
		if _, err := ParseManifest(b); err == nil {
			t.Errorf("ParseManifest(%q) unexpectedly succeeded", b)
		}
	}
}

func TestLockFormatDeterministic(t *testing.T) {
	lf := &LockFile{Version: 1, Packages: []LockPackage{
		{Name: "b", Source: "git:https://example.com/b.git#tag=v1", Version: "1.0.0", Commit: strings.Repeat("a", 40), Digest: "sha256:bb"},
		{Name: "a", Source: "path:../a", Version: "0.1.0", Commit: "", Digest: "sha256:aa"},
	}}
	s1 := FormatLock(lf)
	got, err := ParseLock(s1)
	if err != nil {
		t.Fatalf("ParseLock: %v", err)
	}
	// Parsed packages are sorted; formatting again must be byte-identical.
	if s2 := FormatLock(got); s2 != s1 {
		t.Fatalf("lock formatting is not deterministic:\n%s\n---\n%s", s1, s2)
	}
	if got.Packages[0].Name != "a" || got.Packages[1].Name != "b" {
		t.Fatalf("lock packages not sorted: %+v", got.Packages)
	}
	if got.Packages[1].Commit != strings.Repeat("a", 40) || got.Packages[1].Source != "git:https://example.com/b.git#tag=v1" {
		t.Errorf("lock round-trip lost fields: %+v", got.Packages[1])
	}
	// Reordering input package blocks yields the same formatted output.
	reordered := &LockFile{Version: 1, Packages: []LockPackage{lf.Packages[1], lf.Packages[0]}}
	if s3 := FormatLock(reordered); s3 != s1 {
		t.Errorf("FormatLock depends on input order")
	}
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func mustRunGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=tester", "GIT_AUTHOR_EMAIL=tester@example.com",
		"GIT_COMMITTER_NAME=tester", "GIT_COMMITTER_EMAIL=tester@example.com",
		"GIT_TERMINAL_PROMPT=0",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

func TestInstallPathAndGitDependencies(t *testing.T) {
	base := t.TempDir()
	// liba 1.2.3 (path dependency with an extra submodule).
	liba := filepath.Join(base, "liba")
	writeTestFile(t, filepath.Join(liba, "lu.project"), "name = \"liba\"\nversion = \"1.2.3\"\n")
	writeTestFile(t, filepath.Join(liba, "init.lu"), "local M = {}\nfunction M.greet(n) return \"hi \" .. n end\nreturn M\n")
	writeTestFile(t, filepath.Join(liba, "extra.lu"), "return { value = 7 }\n")
	// libb 2.0.0 depends on liba through its own manifest (relative path).
	libb := filepath.Join(base, "libb")
	writeTestFile(t, filepath.Join(libb, "lu.project"), "name = \"libb\"\nversion = \"2.0.0\"\n\n[dependencies]\nliba = { path = \"../liba\", version = \"^1.0.0\" }\n")
	writeTestFile(t, filepath.Join(libb, "init.lu"), "local a = require(\"liba\")\nreturn { shout = function(x) return a.greet(x) .. \"!\" end }\n")
	// Local git repository with a lightweight tag.
	gitlib := filepath.Join(base, "gitlib")
	writeTestFile(t, filepath.Join(gitlib, "lu.project"), "name = \"gitlib\"\nversion = \"0.1.5\"\n")
	writeTestFile(t, filepath.Join(gitlib, "init.lu"), "return { val = 42, tag = \"v0.1.0\" }\n")
	gitAvailable := false
	if _, err := exec.LookPath("git"); err == nil {
		mustRunGit(t, gitlib, "init", "-q")
		mustRunGit(t, gitlib, "add", "-A")
		mustRunGit(t, gitlib, "commit", "-q", "-m", "initial")
		mustRunGit(t, gitlib, "tag", "v0.1.0")
		gitAvailable = true
	}
	app := filepath.Join(base, "app")
	appManifest := "name = \"app\"\nversion = \"0.1.0\"\n\n[dependencies]\nliba = { path = \"../liba\", version = \"^1.0.0\" }\nlibb = { path = \"../libb\" }\n"
	if gitAvailable {
		appManifest += "gitlib = { git = \"../gitlib\", tag = \"v0.1.0\", version = \"~0.1.0\" }\n"
	}
	writeTestFile(t, filepath.Join(app, "lu.project"), appManifest)
	writeTestFile(t, filepath.Join(app, "main.lu"), `local a = require("liba")
local b = require("libb")
local extra = require("liba.extra")
print(a.greet("lu"), b.shout("world"), extra.value)
`)
	// Before install, require() of a declared dependency gives a helpful error.
	if _, err := LoadProject(filepath.Join(app, "main.lu")); err == nil || !strings.Contains(err.Error(), "lucc install") {
		t.Fatalf("expected missing dependency hint before install, got %v", err)
	}

	lf, err := InstallProject(app, false)
	if err != nil {
		t.Fatalf("InstallProject: %v", err)
	}
	wantNames := []string{"liba", "libb"}
	if gitAvailable {
		wantNames = []string{"gitlib", "liba", "libb"}
	}
	var names []string
	for _, p := range lf.Packages {
		names = append(names, p.Name)
	}
	if !reflect.DeepEqual(names, wantNames) {
		t.Fatalf("lock packages = %v, want %v", names, wantNames)
	}
	for _, p := range lf.Packages {
		if !strings.HasPrefix(p.Digest, "sha256:") || len(p.Digest) != len("sha256:")+64 {
			t.Errorf("package %s has malformed digest %q", p.Name, p.Digest)
		}
		switch p.Name {
		case "liba":
			if p.Version != "1.2.3" || p.Source != "path:../liba" || p.Commit != "" {
				t.Errorf("liba lock entry: %+v", p)
			}
		case "libb":
			if p.Version != "2.0.0" || p.Source != "path:../libb" {
				t.Errorf("libb lock entry: %+v", p)
			}
		case "gitlib":
			if p.Version != "0.1.5" || len(p.Commit) != 40 || !strings.HasPrefix(p.Source, "git:") || !strings.HasSuffix(p.Source, "#tag=v0.1.0") {
				t.Errorf("gitlib lock entry: %+v", p)
			}
		}
	}
	lock1, err := os.ReadFile(filepath.Join(app, LockFileName))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range wantNames {
		if _, err := os.Stat(filepath.Join(PackagesDir(app), name)); err != nil {
			t.Errorf("package %s was not materialized: %v", name, err)
		}
	}
	// The installed git package must not contain .git metadata.
	entries, _ := os.ReadDir(filepath.Join(PackagesDir(app), "gitlib"))
	for _, e := range entries {
		if e.Name() == ".git" {
			t.Errorf("installed git package should be exported without .git")
		}
	}
	// Re-running install honors lu.lock and produces byte-identical lock output.
	lf2, err := InstallProject(app, false)
	if err != nil {
		t.Fatalf("reinstall: %v", err)
	}
	lock2, _ := os.ReadFile(filepath.Join(app, LockFileName))
	if string(lock1) != string(lock2) {
		t.Fatalf("lu.lock changed between identical installs:\n%s\n---\n%s", lock1, lock2)
	}
	if !reflect.DeepEqual(lf.Packages, lf2.Packages) {
		t.Fatalf("resolved packages changed between identical installs")
	}

	// Requires now resolve installed manifest dependencies (including submodules).
	proj, err := LoadProject(filepath.Join(app, "main.lu"))
	if err != nil {
		t.Fatalf("LoadProject after install: %v", err)
	}
	if err := CheckProject(proj); err != nil {
		t.Fatalf("CheckProject: %v", err)
	}
	if _, err := CompileProjectToC(proj); err != nil {
		t.Fatalf("CompileProjectToC: %v", err)
	}

	// Version constraint mismatch is reported cleanly.
	badDir := filepath.Join(base, "badver")
	writeTestFile(t, filepath.Join(badDir, "lu.project"), "name = \"badver\"\nversion = \"1.0.0\"\n\n[dependencies]\nliba = { path = \"../liba\", version = \"^2.0.0\" }\n")
	if _, err := InstallProject(badDir, false); err == nil || !strings.Contains(err.Error(), "does not satisfy") {
		t.Fatalf("expected version mismatch error, got %v", err)
	}

	// Missing path dependencies are reported cleanly.
	missingDir := filepath.Join(base, "missing")
	writeTestFile(t, filepath.Join(missingDir, "lu.project"), "name = \"missing\"\nversion = \"1.0.0\"\n\n[dependencies]\nghost = { path = \"../does-not-exist\" }\n")
	if _, err := InstallProject(missingDir, false); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("expected missing path error, got %v", err)
	}

	// Cyclic dependencies are detected.
	cycA := filepath.Join(base, "cycA")
	cycB := filepath.Join(base, "cycB")
	writeTestFile(t, filepath.Join(cycA, "lu.project"), "name = \"cycA\"\nversion = \"1.0.0\"\n\n[dependencies]\ncycB = { path = \"../cycB\" }\n")
	writeTestFile(t, filepath.Join(cycA, "init.lu"), "return {}\n")
	writeTestFile(t, filepath.Join(cycB, "lu.project"), "name = \"cycB\"\nversion = \"1.0.0\"\n\n[dependencies]\ncycA = { path = \"../cycA\" }\n")
	writeTestFile(t, filepath.Join(cycB, "init.lu"), "return {}\n")
	if _, err := InstallProject(cycA, false); err == nil || !strings.Contains(err.Error(), "cyclic dependency") {
		t.Fatalf("expected cyclic dependency error, got %v", err)
	}

	// Name conflict: two different packages claiming the same dependency name.
	x := filepath.Join(base, "x")
	y := filepath.Join(base, "y")
	writeTestFile(t, filepath.Join(x, "lu.project"), "name = \"shared\"\nversion = \"1.0.0\"\n")
	writeTestFile(t, filepath.Join(x, "init.lu"), "return {}\n")
	writeTestFile(t, filepath.Join(y, "lu.project"), "name = \"shared\"\nversion = \"1.0.0\"\n")
	writeTestFile(t, filepath.Join(y, "init.lu"), "return {}\n")
	c1 := filepath.Join(base, "c1")
	c2 := filepath.Join(base, "c2")
	writeTestFile(t, filepath.Join(c1, "lu.project"), "name = \"c1\"\nversion = \"1.0.0\"\n\n[dependencies]\nw = { path = \"../x\" }\n")
	writeTestFile(t, filepath.Join(c1, "init.lu"), "return {}\n")
	writeTestFile(t, filepath.Join(c2, "lu.project"), "name = \"c2\"\nversion = \"1.0.0\"\n\n[dependencies]\nw = { path = \"../y\" }\n")
	writeTestFile(t, filepath.Join(c2, "init.lu"), "return {}\n")
	conflict := filepath.Join(base, "conflict")
	writeTestFile(t, filepath.Join(conflict, "lu.project"), "name = \"conflict\"\nversion = \"1.0.0\"\n\n[dependencies]\nc1 = { path = \"../c1\" }\nc2 = { path = \"../c2\" }\n")
	if _, err := InstallProject(conflict, false); err == nil || !strings.Contains(err.Error(), "conflict") {
		t.Fatalf("expected dependency name conflict error, got %v", err)
	}
}

func TestAddAndRemoveDependency(t *testing.T) {
	base := t.TempDir()
	lib := filepath.Join(base, "lib")
	writeTestFile(t, filepath.Join(lib, "lu.project"), "name = \"lib\"\nversion = \"1.5.0\"\n")
	writeTestFile(t, filepath.Join(lib, "init.lu"), "return { answer = 42 }\n")
	app := filepath.Join(base, "app")
	writeTestFile(t, filepath.Join(app, "lu.project"), "name = \"app\"\nversion = \"1.0.0\"\n")
	writeTestFile(t, filepath.Join(app, "main.lu"), "local l = require(\"lib\")\nprint(l.answer)\n")

	if _, err := AddDependency(app, Dependency{Name: "lib", Path: lib, Version: "^1.0.0"}, false); err != nil {
		t.Fatalf("AddDependency: %v", err)
	}
	m, err := LoadManifest(app, false)
	if err != nil {
		t.Fatalf("LoadManifest after add: %v", err)
	}
	dep, ok := m.Lookup("lib")
	if !ok {
		t.Fatalf("lib not added to manifest")
	}
	if filepath.IsAbs(filepath.FromSlash(dep.Path)) {
		t.Errorf("stored dependency path should be relative to project dir, got %q", dep.Path)
	}
	if dep.Version != "^1.0.0" {
		t.Errorf("version constraint lost: %+v", dep)
	}
	proj, err := LoadProject(filepath.Join(app, "main.lu"))
	if err != nil {
		t.Fatalf("LoadProject after add: %v", err)
	}
	if err := CheckProject(proj); err != nil {
		t.Fatalf("CheckProject after add: %v", err)
	}

	lf, err := RemoveDependency(app, "lib", false)
	if err != nil {
		t.Fatalf("RemoveDependency: %v", err)
	}
	if len(lf.Packages) != 0 {
		t.Errorf("lock still lists packages after remove: %+v", lf.Packages)
	}
	m2, err := LoadManifest(app, false)
	if err != nil {
		t.Fatalf("LoadManifest after remove: %v", err)
	}
	if m2.HasDependency("lib") {
		t.Errorf("lib still present in manifest after remove")
	}
	if _, err := os.Stat(filepath.Join(PackagesDir(app), "lib")); !os.IsNotExist(err) {
		t.Errorf("removed package directory still exists (err=%v)", err)
	}
	if _, err := RemoveDependency(app, "lib", false); err == nil {
		t.Errorf("removing a missing dependency should fail")
	}
}
