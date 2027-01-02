package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestBuildCacheUnit(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LU_CACHE_DIR", filepath.Join(dir, "cache"))
	c := newBuildCache(false)
	if !c.enabled {
		t.Fatal("cache should be enabled")
	}
	k1 := c.Key("native", []byte("abc"), "target=windows")
	k2 := c.Key("native", []byte("abc"), "target=windows")
	if k1 != k2 {
		t.Fatal("cache key must be deterministic")
	}
	if k1 == c.Key("native", []byte("abd"), "target=windows") {
		t.Fatal("payload change must change key")
	}
	if k1 == c.Key("bytecode", []byte("abc"), "target=windows") {
		t.Fatal("kind must change key")
	}
	if k1 == c.Key("native", []byte("abc"), "target=linux") {
		t.Fatal("option must change key")
	}
	if k1 == c.Key("native", []byte("abc"), "target=windows", "shared=true") {
		t.Fatal("extra flag must change key")
	}
	src := filepath.Join(dir, "artifact.bin")
	if err := os.WriteFile(src, []byte("artifact-data"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := c.Put(k1, "native", src); err != nil {
		t.Fatalf("Put: %v", err)
	}
	out := filepath.Join(dir, "out", "copy.bin")
	if !c.Get(k1, "native", out) {
		t.Fatal("Get should hit after Put")
	}
	got, err := os.ReadFile(out)
	if err != nil || string(got) != "artifact-data" {
		t.Fatalf("cached copy mismatch: %q %v", string(got), err)
	}
	if c.Get(c.Key("native", []byte("miss"), "target=windows"), "native", filepath.Join(dir, "miss.bin")) {
		t.Fatal("Get should miss for unknown key")
	}
	t.Setenv("LU_NO_CACHE", "1")
	if newBuildCache(false).enabled {
		t.Fatal("LU_NO_CACHE=1 must disable cache")
	}
	t.Setenv("LU_NO_CACHE", "")
	if newBuildCache(true).enabled {
		t.Fatal("-no-cache must disable cache")
	}
}

func countCacheEntries(t *testing.T, cacheDir string) int {
	t.Helper()
	entries, err := os.ReadDir(cacheDir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0
		}
		t.Fatal(err)
	}
	n := 0
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".bin") {
			n++
		}
	}
	return n
}

func TestBuildCacheCLICompile(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping CLI cache test in short mode")
	}
	lucc := buildTestCompiler(t)
	dir := t.TempDir()
	write := func(rel, content string) {
		if err := os.WriteFile(filepath.Join(dir, rel), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("main.lu", `print("v1", 1 + 2)`)
	exe := "prog.exe"
	if runtime.GOOS != "windows" {
		exe = "prog"
	}
	cacheDir := filepath.Join(dir, ".lu-cache")
	if _, _, err := runCaptured(t, dir, lucc, "", "compile", "main.lu", "-o", exe); err != nil {
		t.Fatalf("first compile failed: %v", err)
	}
	if n := countCacheEntries(t, cacheDir); n != 1 {
		t.Fatalf("expected 1 cache entry after compile, got %d", n)
	}
	entry, err := os.ReadDir(cacheDir)
	if err != nil || len(entry) == 0 {
		t.Fatalf("cache dir missing: %v", err)
	}
	cacheFile := filepath.Join(cacheDir, entry[0].Name())
	mt1, _ := os.Stat(cacheFile)
	exe1, _ := os.ReadFile(filepath.Join(dir, exe))
	out1, _, err := runCaptured(t, dir, filepath.Join(dir, exe), "")
	if err != nil || out1 != "v1\t3.000000" {
		t.Fatalf("first executable output %q err %v", out1, err)
	}
	time.Sleep(1100 * time.Millisecond)
	if _, _, err := runCaptured(t, dir, lucc, "", "compile", "main.lu", "-o", exe); err != nil {
		t.Fatalf("second compile failed: %v", err)
	}
	mt2, _ := os.Stat(cacheFile)
	if !mt1.ModTime().Equal(mt2.ModTime()) {
		t.Fatal("cache entry was rewritten on unchanged recompile (expected cache hit)")
	}
	if n := countCacheEntries(t, cacheDir); n != 1 {
		t.Fatalf("expected 1 cache entry after repeat compile, got %d", n)
	}
	exe2, _ := os.ReadFile(filepath.Join(dir, exe))
	if !bytes.Equal(exe1, exe2) {
		t.Fatal("cached executable differs from first build")
	}
	out2, _, err := runCaptured(t, dir, filepath.Join(dir, exe), "")
	if err != nil || out2 != "v1\t3.000000" {
		t.Fatalf("second executable output %q err %v", out2, err)
	}
	// Source change invalidates.
	write("main.lu", `print("v2", 4 * 5)`)
	if _, _, err := runCaptured(t, dir, lucc, "", "compile", "main.lu", "-o", exe); err != nil {
		t.Fatalf("recompile after edit failed: %v", err)
	}
	if n := countCacheEntries(t, cacheDir); n != 2 {
		t.Fatalf("expected 2 cache entries after edit, got %d", n)
	}
	out3, _, err := runCaptured(t, dir, filepath.Join(dir, exe), "")
	if err != nil || out3 != "v2\t20.000000" {
		t.Fatalf("edited executable output %q err %v", out3, err)
	}
	// Debug option changes the key.
	if _, _, err := runCaptured(t, dir, lucc, "", "compile", "main.lu", "-o", exe, "-debug"); err != nil {
		t.Fatalf("debug compile failed: %v", err)
	}
	if n := countCacheEntries(t, cacheDir); n != 3 {
		t.Fatalf("expected 3 cache entries after debug compile, got %d", n)
	}
	// -no-cache and LU_NO_CACHE=1 do not touch the cache.
	if err := os.RemoveAll(cacheDir); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runCaptured(t, dir, lucc, "", "compile", "main.lu", "-o", exe, "-no-cache"); err != nil {
		t.Fatalf("-no-cache compile failed: %v", err)
	}
	if _, err := os.Stat(cacheDir); !os.IsNotExist(err) {
		t.Fatalf("-no-cache must not create cache dir (err=%v)", err)
	}
	cmd := exec.Command(lucc, "compile", "main.lu", "-o", exe)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "LU_NO_CACHE=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("LU_NO_CACHE compile failed: %v\n%s", err, out)
	}
	if _, err := os.Stat(cacheDir); !os.IsNotExist(err) {
		t.Fatalf("LU_NO_CACHE=1 must not create cache dir (err=%v)", err)
	}
}

func TestBuildBytecodeCache(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping bytecode cache test in short mode")
	}
	lucc := buildTestCompiler(t)
	dir := t.TempDir()
	write := func(rel, content string) {
		if err := os.WriteFile(filepath.Join(dir, rel), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("main.lu", `print("bc", 7)`)
	cacheDir := filepath.Join(dir, ".lu-cache")
	if _, _, err := runCaptured(t, dir, lucc, "", "build", "main.lu", "-o", "app.lubc"); err != nil {
		t.Fatalf("first bytecode build failed: %v", err)
	}
	if n := countCacheEntries(t, cacheDir); n != 1 {
		t.Fatalf("expected 1 bytecode cache entry, got %d", n)
	}
	bc1, _ := os.ReadFile(filepath.Join(dir, "app.lubc"))
	if _, _, err := runCaptured(t, dir, lucc, "", "build", "main.lu", "-o", "app.lubc"); err != nil {
		t.Fatalf("repeat bytecode build failed: %v", err)
	}
	if n := countCacheEntries(t, cacheDir); n != 1 {
		t.Fatalf("expected bytecode cache hit, got %d entries", n)
	}
	bc2, _ := os.ReadFile(filepath.Join(dir, "app.lubc"))
	if !bytes.Equal(bc1, bc2) {
		t.Fatal("bytecode rebuild changed bytes on cache hit")
	}
	write("main.lu", `print("bc2", 8)`)
	if _, _, err := runCaptured(t, dir, lucc, "", "build", "main.lu", "-o", "app.lubc"); err != nil {
		t.Fatalf("edited bytecode build failed: %v", err)
	}
	if n := countCacheEntries(t, cacheDir); n != 2 {
		t.Fatalf("expected 2 bytecode cache entries after edit, got %d", n)
	}
	// No-cache build still produces working bytecode.
	if err := os.RemoveAll(cacheDir); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runCaptured(t, dir, lucc, "", "build", "main.lu", "-o", "nocache.lubc", "-no-cache"); err != nil {
		t.Fatalf("-no-cache bytecode build failed: %v", err)
	}
	if _, err := os.Stat(cacheDir); !os.IsNotExist(err) {
		t.Fatal("-no-cache bytecode build must not create cache")
	}
	out, errb, err := runCaptured(t, dir, lucc, "", "runbytecode", "nocache.lubc")
	if err != nil || out != "bc2\t8.000000" {
		t.Fatalf("nocache bytecode output %q err %v stderr=%s", out, err, errb)
	}
}

func TestEnumsConstsInterfacesAcrossModules(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping module feature test in short mode")
	}
	lucc := buildTestCompiler(t)
	dir := t.TempDir()
	write := func(rel, content string) {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("lib/consts.lu", `
enum Color { RED = 1, GREEN, BLUE = 10 }
const SCALE = 10
local M = {}
function M.val(c) return c * SCALE end
return { Color = Color, SCALE = SCALE, val = M.val }
`)
	write("lib/shape.lu", `
interface Shape { area, name() }
struct Box implements Shape { s = 2 }
function Box:area() return self.s * self.s end
function Box:name() return "box" end
return { Shape = Shape, Box = Box }
`)
	write("main.lu", `
local c = require("lib/consts")
local sh = require("lib/shape")
local b = sh.Box.new(3)
print(c.Color.GREEN, c.Color.BLUE, c.SCALE, c.val(c.Color.RED))
print(implements(b, sh.Shape), b:name(), b:area())
`)
	out, errb, err := runCaptured(t, dir, lucc, "", "run", ".")
	if err != nil {
		t.Fatalf("module feature run failed: %v\nstderr: %s", err, errb)
	}
	if out != "2.000000\t10.000000\t10.000000\t10.000000\ntrue\tbox\t9.000000" {
		t.Fatalf("unexpected output: %q (stderr=%s)", out, errb)
	}
}

func TestBuildProjectParallelAndCache(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping project build cache test in short mode")
	}
	lucc := buildTestCompiler(t)
	dir := t.TempDir()
	write := func(rel, content string) {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("lib/a.lu", "local M = {}\nfunction M.v() return 10 end\nreturn M\n")
	write("lib/b.lu", "local M = {}\nfunction M.v() return 20 end\nreturn M\n")
	write("lib/c.lu", "local M = {}\nfunction M.v() return 30 end\nreturn M\n")
	write("main.lu", `
local a = require("lib/a")
local b = require("lib/b")
local c = require("lib/c")
print("sum", a.v() + b.v() + c.v())
`)
	outDir := filepath.Join(dir, "out")
	cacheDir := filepath.Join(dir, ".lu-cache")
	if _, _, err := runCaptured(t, dir, lucc, "", "build", "main.lu", "-o", outDir); err != nil {
		t.Fatalf("first project build failed: %v", err)
	}
	entries, _ := os.ReadDir(outDir)
	if len(entries) != 4 {
		names := []string{}
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("expected 3 module libs + exe, got %v", names)
	}
	if n := countCacheEntries(t, cacheDir); n != 4 {
		t.Fatalf("expected 4 cache entries (3 modules + exe), got %d", n)
	}
	exeName := "main.exe"
	if runtime.GOOS != "windows" {
		exeName = "main.out"
	}
	out1, errb1, err := runCaptured(t, dir, filepath.Join(outDir, exeName), "")
	if err != nil || out1 != "sum\t60.000000" {
		t.Fatalf("project exe output %q err %v stderr=%s", out1, err, errb1)
	}
	// Repeat build: all artifacts come from cache; bytes and cache count stable.
	before := map[string][]byte{}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		b, _ := os.ReadFile(filepath.Join(outDir, e.Name()))
		before[e.Name()] = b
	}
	if _, _, err := runCaptured(t, dir, lucc, "", "build", "main.lu", "-o", outDir); err != nil {
		t.Fatalf("repeat project build failed: %v", err)
	}
	if n := countCacheEntries(t, cacheDir); n != 4 {
		t.Fatalf("expected cache hits on repeat build, got %d entries", n)
	}
	for name, b := range before {
		got, err := os.ReadFile(filepath.Join(outDir, name))
		if err != nil || !bytes.Equal(got, b) {
			t.Fatalf("artifact %s changed on cached rebuild", name)
		}
	}
	// Change one module: only that module misses; outputs update.
	write("lib/b.lu", "local M = {}\nfunction M.v() return 25 end\nreturn M\n")
	if _, _, err := runCaptured(t, dir, lucc, "", "build", "main.lu", "-o", outDir); err != nil {
		t.Fatalf("rebuild after module edit failed: %v", err)
	}
	if n := countCacheEntries(t, cacheDir); n != 5 {
		t.Fatalf("expected exactly one new cache entry after module edit, got %d", n)
	}
	out2, errb2, err := runCaptured(t, dir, filepath.Join(outDir, exeName), "")
	if err != nil || out2 != "sum\t65.000000" {
		t.Fatalf("updated project exe output %q err %v stderr=%s", out2, err, errb2)
	}
	// Build cache invalidation on debug option for project modules/exe.
	if _, _, err := runCaptured(t, dir, lucc, "", "build", "main.lu", "-o", outDir, "-debug"); err != nil {
		t.Fatalf("debug project build failed: %v", err)
	}
	if n := countCacheEntries(t, cacheDir); n != 9 {
		t.Fatalf("expected 4 new cache entries for debug build, got total %d", n)
	}
}
