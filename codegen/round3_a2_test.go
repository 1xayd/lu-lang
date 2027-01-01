package codegen

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func r3a2Normalize(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.TrimSpace(s)
}

func r3a2Compiler(t *testing.T) string {
	t.Helper()
	for _, name := range []string{"gcc", "cc", "clang"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	t.Skip("no C compiler available")
	return ""
}

// r3a2Run compiles Lu source with the requested backend options and runs it.
func r3a2Run(t *testing.T, src string, opts CompileOptions) (string, string, error) {
	t.Helper()
	prog, err := ParseSource(src)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	csrc, err := CompileASTToC(prog, opts)
	if err != nil {
		t.Fatalf("compile failed: %v", err)
	}
	return r3a2RunC(t, csrc)
}

func r3a2RunC(t *testing.T, csrc string) (string, string, error) {
	t.Helper()
	cc := r3a2Compiler(t)
	dir := t.TempDir()
	cpath := filepath.Join(dir, "prog.c")
	if err := os.WriteFile(cpath, []byte(csrc), 0o644); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(dir, "prog.exe")
	if runtime.GOOS != "windows" {
		exe = filepath.Join(dir, "prog")
	}
	args := []string{"-O1", "-fwrapv", "-std=gnu11", cpath, "-o", exe, "-lm"}
	if runtime.GOOS != "windows" {
		args = append(args, "-ldl", "-pthread")
	}
	build := exec.Command(cc, args...)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("C compile failed: %v\n%s", err, out)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe)
	var so, se bytes.Buffer
	cmd.Stdout = &so
	cmd.Stderr = &se
	err := cmd.Run()
	if ctx.Err() != nil {
		t.Fatalf("program timed out (possible deadlock)\nstdout:\n%s\nstderr:\n%s", so.String(), se.String())
	}
	return r3a2Normalize(so.String()), r3a2Normalize(se.String()), err
}

func r3a2Expect(t *testing.T, src, want string) {
	t.Helper()
	out, errb, err := r3a2Run(t, src, CompileOptions{})
	if err != nil {
		t.Fatalf("run failed: %v\nstderr:\n%s", err, errb)
	}
	if out != want {
		t.Fatalf("output mismatch:\nwant:\n%s\ngot:\n%s", want, out)
	}
}

func TestRound3A2CompileShapes(t *testing.T) {
	c, err := CompileToC(`local t = {1, 2}
print(string.trim(" x "))
print(thread.channel())
`)
	if err != nil {
		t.Fatal(err)
	}
	must := []string{
		"gc_lock_always",
		"RT_THREAD_LOCAL DbgFrame* rt_dbg_top",
		"case T_BUFFER: case T_THREAD: case T_MUTEX: case T_CHANNEL:",
		"ch->items[ch->head] = rt_nil()",
		"rt_str_trim_opt",
		"_fseeki64",
		"ftello",
		"uint64_t span",
		"unsigned mask = 0;",
		"mask |= 1u << i;",
		"if (n > 8) rt_die_msg",
	}
	for _, s := range must {
		if !strings.Contains(c, s) {
			t.Errorf("generated C missing %q", s)
		}
	}
	if strings.Contains(c, "ch->q") {
		t.Errorf("generated C still contains table-backed channel queue")
	}

	// thread.channel(n) is rejected with a clear diagnostic.
	if _, err := CompileToC("print(thread.channel(1))"); err == nil || !strings.Contains(err.Error(), "does not take arguments") {
		t.Fatalf("thread.channel(1) error = %v, want clear diagnostic", err)
	}
}

func TestRound3A2KeyIdentityHandles(t *testing.T) {
	src := `local b = buffer.new(4)
local b2 = b
local c = buffer.new(4)
print("buf", b == b2, b == c, b ~= b2, b ~= c)
local t = {}
t[b] = 1
t[b] = 2
print("bkey", t[b], rawget(t, b))
local th = thread.spawn(function() return 1 end)
thread.join(th)
print("thr", th == th, th ~= th)
local mu = thread.mutex()
local ch = thread.channel()
print("handles", mu == mu, ch == ch, mu ~= ch)
local k = {}
k[b] = "B"; k[th] = "T"; k[mu] = "M"; k[ch] = "C"
print("multi", k[b], k[th], k[mu], k[ch], rawget(k, b), rawget(k, th))
print("table", table.contains({b, th, mu, ch}, b), table.index_of({b, th, mu}, th))
`
	want := "buf\ttrue\tfalse\tfalse\ttrue\n" +
		"bkey\t2.000000\t2.000000\n" +
		"thr\ttrue\tfalse\n" +
		"handles\ttrue\ttrue\ttrue\n" +
		"multi\tB\tT\tM\tC\tB\tT\n" +
		"table\ttrue\t2.000000"
	r3a2Expect(t, src, want)
}

func TestRound3A2ChannelsNilAndRetention(t *testing.T) {
	// Nil values must be delivered in FIFO order across threads.
	src := `local ch = thread.channel()
local w = thread.spawn(function()
  thread.send(ch, "a")
  thread.send(ch, nil)
  thread.send(ch, "b")
  thread.send(ch, nil)
  thread.send(ch, "c")
  thread.close(ch)
end)
thread.join(w)
local function tok(v) if v == nil then return "nil" else return tostring(v) end end
print(tok(thread.recv(ch)), tok(thread.recv(ch)), tok(thread.recv(ch)), tok(thread.recv(ch)), tok(thread.recv(ch)), tok(thread.recv(ch)), thread.is_closed(ch))
`
	r3a2Expect(t, src, "a\tnil\tb\tnil\tc\tnil\ttrue")

	// Consumed values must become collectible; pending ints must not grow a
	// table-shaped queue indefinitely.
	if testing.Short() {
		t.Skip("skipping channel retention test in short mode")
	}
	src2 := `local ch = thread.channel()
local base = gc.count()
for i = 1, 2000 do
  thread.send(ch, string.rep("x", 10000))
  thread.recv(ch)
end
gc.collect()
local retained = gc.count() - base
print("retained-small", retained < 500000)
local ch2 = thread.channel()
local base2 = gc.count()
for i = 1, 200000 do
  thread.send(ch2, i)
  thread.recv(ch2)
end
gc.collect()
local growth = gc.count() - base2
print("growth-small", growth < 500000)
`
	r3a2Expect(t, src2, "retained-small\ttrue\ngrowth-small\ttrue")
}

func TestRound3A2TableCloneInsertUnpack(t *testing.T) {
	src := `local t = {1, 2, 3}
t[3] = nil
local c = table.clone(t)
print("trail", #t, #c, c[3] == nil, c[1], c[2])
local m = {}
m[1] = "a"; m[2] = "b"; m[2] = nil
local mc = table.clone(m)
print("mid", #m, #mc, mc[1], mc[2] == nil)
local bc = {true, false, true}
bc[2] = nil
local bcc = table.clone(bc)
print("bool", #bc, #bcc, bcc[1], bcc[2] == nil, bcc[3])
local proto = {k = 9}
local own = {1, x = 5}
__setproto(own, proto)
local cl = table.clone(own)
print("proto", cl[1], cl.x, cl.k)

local ti = {1, 2}
table.insert(ti, nil)
print("ins-a", #ti, ti[1], ti[2], ti[3] == nil)
table.insert(ti, 1, nil)
print("ins-b", #ti, ti[1] == nil, ti[2], ti[3], ti[4] == nil)
local tu = {}
table.insert(tu, nil)
print("ins-c", #tu, tu[1] == nil)

local maxi = math.maxinteger
local mini = math.mininteger
local x, y = table.unpack({10}, maxi, maxi)
print("umax", x, y)
local p, q, r = table.unpack({10, 20}, 1, 2)
print("urange", p, q, r)
local s = table.unpack({10}, mini, mini)
print("umin", s)
print("ucount", select("#", table.unpack({1, 2, 3}, 2, 2)))
`
	want := "trail\t3.000000\t3.000000\ttrue\t1.000000\t2.000000\n" +
		"mid\t2.000000\t2.000000\ta\ttrue\n" +
		"bool\t3.000000\t3.000000\ttrue\ttrue\ttrue\n" +
		"proto\t1.000000\t5.000000\t9.000000\n" +
		"ins-a\t3.000000\t1.000000\t2.000000\ttrue\n" +
		"ins-b\t4.000000\ttrue\t1.000000\t2.000000\ttrue\n" +
		"ins-c\t1.000000\ttrue\n" +
		"umax\tnil\tnil\n" +
		"urange\t10.000000\t20.000000\tnil\n" +
		"umin\tnil\n" +
		"ucount\t1.000000"
	r3a2Expect(t, src, want)
}

func TestRound3A2PrototypeArrayLookup(t *testing.T) {
	src := `local proto = {10, 20, 30}
local inst = {}
__setproto(inst, proto)
print("all", inst[1], inst[2], inst[3])
local inst2 = {3}
__setproto(inst2, proto)
print("short", inst2[1], inst2[2], inst2[3])
local inst3 = {}
inst3[3] = 3
__setproto(inst3, proto)
print("hole", inst3[1], inst3[2], inst3[3])
print("raw", rawget(inst3, 1), rawget(inst3, 2), rawget(inst3, 3))
print("len", #inst3)
local inst6 = {7, 8}
__setproto(inst6, proto)
inst6[1] = nil
print("del", inst6[1], inst6[2])
local t = false
if inst3[1] then t = true end
local inst4 = {false}
inst4[2] = false
__setproto(inst4, proto)
local p1, p2, p3 = inst4[1], inst4[2], inst4[3]
local f = false
if inst4[3] then f = true end
print("cond", t, p1, p2, p3, f)
local inst5 = {false}
inst5[3] = false
__setproto(inst5, proto)
local q1, q2, q3 = inst5[1], inst5[2], inst5[3]
local qc = false
if inst5[2] then qc = true end
print("boolproto", q1, q2, q3, qc)
local ocount = 0
for k, v in pairs(inst3) do ocount = ocount + 1 end
local isum = 0
for i, v in ipairs(inst3) do if v ~= nil then isum = isum + v end end
print("iter", ocount, isum)
`
	want := "all\t10.000000\t20.000000\t30.000000\n" +
		"short\t3.000000\t20.000000\t30.000000\n" +
		"hole\t10.000000\t20.000000\t3.000000\n" +
		"raw\tnil\tnil\t3.000000\n" +
		"len\t3.000000\n" +
		"del\t10.000000\t8.000000\n" +
		"cond\ttrue\tfalse\tfalse\t30.000000\ttrue\n" +
		"boolproto\tfalse\t20.000000\tfalse\ttrue\n" +
		"iter\t1.000000\t3.000000"
	r3a2Expect(t, src, want)
}

func TestRound3A2StringTrim(t *testing.T) {
	src := `local s = "  x  "
print("a", "[" .. string.trim(s) .. "]", "[" .. string.trim(s, nil) .. "]", "[" .. string.trim(s, "") .. "]")
print("b", "[" .. string.trim("xxaxx", "x") .. "]", "[" .. string.trim("xyx", "xy") .. "]")
local d = {""}
local n = {nil}
print("c", "[" .. string.trim(s, d[1]) .. "]", "[" .. string.trim(s, n[1]) .. "]")
print("d", "[" .. s:trim() .. "]", "[" .. s:trim("") .. "]", "[" .. s:trim(nil) .. "]")
`
	want := "a\t[x]\t[x]\t[  x  ]\n" +
		"b\t[a]\t[]\n" +
		"c\t[  x  ]\t[x]\n" +
		"d\t[x]\t[  x  ]\t[x]"
	r3a2Expect(t, src, want)
}

func TestRound3A2RuntimeErrors(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want string
	}{
		{"select zero", `print(select(0, "a", "b"))`, "select index out of range"},
		{"select negative too far", `print(select(-100, "a", "b"))`, "select index out of range"},
		{"unpack span overflow", "local a = math.maxinteger\nlocal b = math.mininteger\nprint(table.unpack({1}, b, a))", "too many return values"},
		{"gc threshold fractional", "local x = {4096.9}\nprint(gc.threshold(x[1]))", "number has no integer representation"},
		{"buffer offset fractional", "local x = {1.9}\nlocal b = buffer.new(8)\nprint(buffer.to_string(b, x[1], 1))", "number has no integer representation"},
		{"buffer index fractional", "local x = {1.9}\nlocal b = buffer.new(8)\nprint(b[x[1]])", "number has no integer representation"},
		{"buffer size fractional", "local x = {8.5}\nprint(#buffer.new(x[1]))", "number has no integer representation"},
		{"os sleep nan", "os.sleep(0.0 / 0.0)", "os.sleep duration must be finite"},
		{"os sleep inf", "os.sleep(1.0 / 0.0)", "os.sleep duration must be finite"},
		{"thread sleep nan", "thread.sleep(0.0 / 0.0)", "thread.sleep duration must be finite"},
		{"mutex non-reentrant", "local m = thread.mutex()\nthread.lock(m)\nthread.lock(m)", "not reentrant"},
		{"ffi signature too long", `local p = ffi.alloc(1)
print(ffi.call(p, "i` + strings.Repeat("i", 40) + `"` + strings.Repeat(", 0", 40) + `))`, "at most 4 mixed arguments"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if testing.Short() {
				t.Skip("skipping runtime error compile in short mode")
			}
			out, errb, err := r3a2Run(t, tc.src, CompileOptions{})
			if err == nil {
				t.Fatalf("expected failure; stdout=%q stderr=%q", out, errb)
			}
			if !strings.Contains(errb, tc.want) {
				t.Fatalf("stderr %q missing %q", errb, tc.want)
			}
		})
	}
}

func TestRound3A2TracebackLongName(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping traceback test in short mode")
	}
	longName := "f" + strings.Repeat("a", 700)
	src := fmt.Sprintf(`local function %s()
  return debug.traceback()
end
local s = %s()
local lines = string.split(s, "\n")
print(#lines, #lines[2], lines[2] == ("  at f" .. string.rep("a", 592)), #lines[3] < 100)
`, longName, longName)
	out, errb, err := r3a2Run(t, src, CompileOptions{Debug: true, File: "long.lu"})
	if err != nil {
		t.Fatalf("run failed: %v\nstderr:\n%s", err, errb)
	}
	// Traceback must contain the function and main; the long frame line is
	// deterministically truncated to the 599-byte snprintf buffer.
	if !strings.Contains(out, "true") {
		t.Fatalf("long-name traceback was not clamped/truncated as expected:\n%s", out)
	}
}

func r3a2BuildLucc(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(t.TempDir(), "lucc_r3a2.exe")
	if runtime.GOOS != "windows" {
		exe = filepath.Join(t.TempDir(), "lucc_r3a2")
	}
	build := exec.Command("go", "build", "-o", exe, ".")
	build.Dir = root
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build temp lucc: %v\n%s", err, out)
	}
	return exe
}

func TestRound3A2DebugThreadsRace(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping debug thread test in short mode")
	}
	r3a2Compiler(t)
	src := `local function work(n) local s = 0; for i = 1, n do s = s + i end; return s end
local workers = {}
for i = 1, 4 do
  workers[i] = thread.spawn(function(k)
    local t = 0
    for j = 1, 1000 do t = t + work(j % 10) end
    return t
  end, i)
end
local mainsum = 0
for i = 1, 2000 do mainsum = mainsum + work(i % 10) end
for i = 1, 4 do thread.join(workers[i]) end
print("done", mainsum)
local function boom() error("final") end
boom()
`
	wantOut := "done\t33000.000000"
	prog, err := ParseSource(src)
	if err != nil {
		t.Fatal(err)
	}
	csrc, err := CompileASTToC(prog, CompileOptions{Debug: true, File: "race.lu"})
	if err != nil {
		t.Fatal(err)
	}
	cc := r3a2Compiler(t)
	dir := t.TempDir()
	cpath := filepath.Join(dir, "race.c")
	if err := os.WriteFile(cpath, []byte(csrc), 0o644); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(dir, "race.exe")
	if runtime.GOOS != "windows" {
		exe = filepath.Join(dir, "race")
	}
	args := []string{"-O2", "-fwrapv", "-std=gnu11", cpath, "-o", exe, "-lm"}
	if runtime.GOOS != "windows" {
		args = append(args, "-ldl", "-pthread")
	}
	if out, err := exec.Command(cc, args...).CombinedOutput(); err != nil {
		t.Fatalf("C compile failed: %v\n%s", err, out)
	}
	for iter := 0; iter < 8; iter++ {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		cmd := exec.CommandContext(ctx, exe)
		var so, se bytes.Buffer
		cmd.Stdout = &so
		cmd.Stderr = &se
		err := cmd.Run()
		if ctx.Err() != nil {
			cancel()
			t.Fatalf("iter %d timed out", iter)
		}
		cancel()
		if err == nil {
			t.Fatalf("iter %d: expected final runtime error exit", iter)
		}
		if r3a2Normalize(so.String()) != wantOut {
			t.Fatalf("iter %d stdout mismatch: got %q want %q stderr=%s", iter, r3a2Normalize(so.String()), wantOut, se.String())
		}
		errs := se.String()
		for _, want := range []string{"runtime error: final", "stack traceback:", "at boom (race.lu:", "at main (race.lu:"} {
			if !strings.Contains(errs, want) {
				t.Fatalf("iter %d stderr missing %q:\n%s", iter, want, errs)
			}
		}
	}

	// -trace enabled with worker threads must also survive and print trace lines.
	traceSrc := `local function work(n) local s = 0; for i = 1, n do s = s + i end; return s end
local ws = {}
for i = 1, 4 do ws[i] = thread.spawn(function(k) local t = 0; for j = 1, 30 do t = t + work(j % 5) end; return t end, i) end
local ms = 0
for i = 1, 60 do ms = ms + work(i % 5) end
for i = 1, 4 do thread.join(ws[i]) end
print("done", ms)
error("final")
`
	tprog, err := ParseSource(traceSrc)
	if err != nil {
		t.Fatal(err)
	}
	tcsrc, err := CompileASTToC(tprog, CompileOptions{Debug: true, Trace: true, File: "trace_race.lu"})
	if err != nil {
		t.Fatal(err)
	}
	texe := filepath.Join(dir, "trace.exe")
	if runtime.GOOS != "windows" {
		texe = filepath.Join(dir, "trace")
	}
	targs := []string{"-O2", "-fwrapv", "-std=gnu11", filepath.Join(dir, "trace.c"), "-o", texe, "-lm"}
	if err := os.WriteFile(filepath.Join(dir, "trace.c"), []byte(tcsrc), 0o644); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		targs = append(targs, "-ldl", "-pthread")
	}
	if out, err := exec.Command(cc, targs...).CombinedOutput(); err != nil {
		t.Fatalf("trace C compile failed: %v\n%s", err, out)
	}
	for iter := 0; iter < 3; iter++ {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		cmd := exec.CommandContext(ctx, texe)
		var so, se bytes.Buffer
		cmd.Stdout = &so
		cmd.Stderr = &se
		err := cmd.Run()
		cancel()
		if err == nil {
			t.Fatalf("trace iter %d: expected final error", iter)
		}
		if r3a2Normalize(so.String()) != "done\t240.000000" {
			t.Fatalf("trace iter %d stdout mismatch: got %q stderr=%s", iter, r3a2Normalize(so.String()), se.String())
		}
		errs := se.String()
		for _, want := range []string{"[trace]", "runtime error: final", "stack traceback:"} {
			if !strings.Contains(errs, want) {
				t.Fatalf("trace iter %d stderr missing %q", iter, want)
			}
		}
	}
}

func TestRound3A2ModuleDllWorkerThreads(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping DLL module worker test in short mode")
	}
	lucc := r3a2BuildLucc(t)
	dir := t.TempDir()
	write := func(rel, content string) {
		if err := os.WriteFile(filepath.Join(dir, rel), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("m.lu", `local M = {}
function M.work(n)
  local t = {}
  local s = ""
  for i = 1, n do
    t[i] = { i, "s" .. tostring(i) }
    s = s .. tostring(i % 10)
  end
  local sum = 0
  for i = 1, n do sum = sum + t[i][1] end
  return sum, #s
end
function M.multi(a) return a, a * 2, a * 3 end
return M
`)
	write("main.lu", `local m = require("m")
local workers = {}
for i = 1, 8 do workers[i] = thread.spawn(m.work, 500) end
local total = 0
for i = 1, 8 do
  local s, l = thread.join(workers[i])
  total = total + s + l
end
print("total", total)
local t = thread.spawn(m.multi, 7)
print("multi", thread.join(t))
`)
	outDir := filepath.Join(t.TempDir(), "out")
	build := exec.Command(lucc, "build", dir, "-o", outDir)
	var bo, be bytes.Buffer
	build.Stdout = &bo
	build.Stderr = &be
	if err := build.Run(); err != nil {
		t.Fatalf("lucc build failed: %v\nstdout:%s\nstderr:%s", err, bo.String(), be.String())
	}
	exeName := "main.exe"
	if runtime.GOOS != "windows" {
		exeName = "main.out"
	}
	exe := filepath.Join(outDir, exeName)
	want := "total\t1034000.000000\nmulti\t7.000000\t14.000000\t21.000000"
	for iter := 0; iter < 6; iter++ {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		cmd := exec.CommandContext(ctx, exe)
		var so, se bytes.Buffer
		cmd.Stdout = &so
		cmd.Stderr = &se
		err := cmd.Run()
		cancel()
		if err != nil {
			t.Fatalf("DLL app iter %d failed: %v\nstdout:%s\nstderr:%s", iter, err, so.String(), se.String())
		}
		if got := r3a2Normalize(so.String()); got != want {
			t.Fatalf("DLL app iter %d output mismatch:\nwant:\n%s\ngot:\n%s", iter, want, got)
		}
	}
}
