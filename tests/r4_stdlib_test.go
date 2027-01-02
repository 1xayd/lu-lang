package tests

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func r4StdWriteFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestRound4StdlibCLI exercises the round-4 standard library fixes through
// the full lucc CLI (lexer/parser/resolver/codegen/C compiler/runtime).
func TestRound4StdlibCLI(t *testing.T) {
	lucc := buildTestCompiler(t)
	dir := t.TempDir()
	r4StdWriteFile(t, filepath.Join(dir, "main.lu"), `
print(string.match("abc123", "%D+"))
print(string.gsub("abc", "b", 5))
print(string.hex(utf8.upper(string.char(0xff))))
local s = "a" .. utf8.char(0x327) .. utf8.char(0x301)
print(string.hex(utf8.normalize(s, "NFC")))
local okj, ej = pcall(function() return json.encode({[1] = "a", ["1"] = "b"}) end)
print(okj, string.contains(ej, "duplicate object key"))
local j4 = json.encode_pretty({1}, 4)
print(j4 == "[\n    1\n]")
local ran = false
test.describe("order", function()
  test.it("t1", function() test.expect(ran).to_be(true) end)
  test.before(function() ran = true end)
end)
local r = test.run()
print("order", r.passed, r.failed)
local p = argparse.new("solo")
p:positional("file", "the file")
local h = p:help()
print(string.contains(h, "Options:"), string.contains(h, "-h, --help"))
local okh, eh = pcall(function() return p:parse({"-h"}) end)
print(okh, string.starts_with(eh, "Usage: solo"))
`)
	out, errb, err := runCaptured(t, "", lucc, "", "run", dir)
	if err != nil {
		t.Fatalf("lucc run failed: %v\nstdout:\n%s\nstderr:\n%s", err, out, errb)
	}
	for _, want := range []string{
		"abc",
		"a5c\t1.000000",
		"ff",
		"c3a1cca7",
		"false\ttrue",
		"true",
		"PASS order > t1",
		"order\t1.000000\t0.000000",
		"true\ttrue",
		"false\ttrue",
	} {
		if !strings.Contains(normalizeOutput(out), want) {
			t.Fatalf("CLI output missing %q:\n%s\nstderr:\n%s", want, out, errb)
		}
	}

	// Wrong-type round-5 stdlib argument must be a clean compile-time
	// diagnostic at CLI level, not a C compiler error.
	badDir := t.TempDir()
	r4StdWriteFile(t, filepath.Join(badDir, "main.lu"), "print(utf8.len(123))\n")
	outBad, errBad, err := runCaptured(t, "", lucc, "", "run", badDir)
	if err == nil {
		t.Fatalf("expected compile failure, stdout:\n%s", outBad)
	}
	normErr := normalizeOutput(errBad)
	if !strings.Contains(normErr, "type error: utf8.len argument 1 must be a string, got integer") {
		t.Fatalf("missing clean type diagnostic:\n%s", errBad)
	}
	if !strings.Contains(normErr, "main.lu:1") {
		t.Fatalf("diagnostic missing file:line:\n%s", errBad)
	}
	if strings.Contains(normErr, "all C compilers failed") || strings.Contains(normErr, "gcc") {
		t.Fatalf("raw C compiler error leaked:\n%s", errBad)
	}
}

