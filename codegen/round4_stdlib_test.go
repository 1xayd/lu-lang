package codegen

import (
	"fmt"
	"net"
	"runtime"
	"strings"
	"testing"
)

func r4StdRun(t *testing.T, src string) (string, string, error) {
	t.Helper()
	return r5RunSrc(t, src, "", nil)
}

func r4StdExpect(t *testing.T, src, want string) {
	t.Helper()
	r5Expect(t, src, want)
}

func r4StdCompileErr(t *testing.T, src string) string {
	t.Helper()
	_, err := CompileToC(src)
	if err == nil {
		t.Fatalf("expected compile error for:\n%s", src)
	}
	return err.Error()
}

// N48: uppercase pattern classes are complements of the lowercase classes,
// both inside and outside bracket sets, in match/gsub/gmatch.
func TestR4StdPatternUppercaseClasses(t *testing.T) {
	src := `
print(string.match("abc123", "%D+"))
print(string.match("D", "%D"))
print(string.gsub("a1b2", "%D", "X"))
print(string.match("ABC", "[%U]") == nil, string.match("aBc", "[%U]"))
print(string.match("abc123!?", "%A+"))
print(string.match("ab", "%C+"))
print(string.match(" ", "%G"))
print(string.match("A", "%L"), string.match("a", "%L") == nil)
print(string.match("a", "%P"), string.match("!", "%P") == nil)
print(string.match("a b", "%S+"))
print(string.match("a", "%U"), string.match("A", "%U") == nil)
print(string.match("!?", "%W+"))
print(string.match("zz", "%X+"))
print(string.match("a", "%Z"), string.match(string.char(0), "%Z") == nil)
print(string.match("a1b2", "[%D]"))
local out = {}
local it = string.gmatch("a1b2", "%D")
while true do
  local ch = it()
  if ch == nil then break end
  table.insert(out, ch)
end
print(table.concat(out, ","))
print(string.gsub("a1B2", "[%A]", "_"))
`
	want := `abc
D
X1X2	2.000000
true	a
123!?
ab
 
A	true
a	true
a
a	true
!?
zz
a	true
a
a,b
a_B_	2.000000`
	r4StdExpect(t, src, want)
}

// N49/N50: invalid UTF-8 bytes survive case mapping unchanged; NFC composes
// across a lower combining-class mark without crossing the blocking class.
func TestR4StdUTF8CaseAndNormalize(t *testing.T) {
	src := `
local bad = string.char(0xFF)
print(string.hex(utf8.upper(bad)))
local up = utf8.upper("a" .. bad .. "z")
print(#up, string.hex(up))
local lo = utf8.lower("A" .. string.char(0xFE) .. "Z")
print(#lo, string.hex(lo))
local trunc = string.char(0xE2, 0x82)
local ut = utf8.upper("x" .. trunc .. "y")
print(#ut, string.hex(ut))
print(utf8.upper("héllo") == "HÉLLO", utf8.lower("HÉLLO") == "héllo")
local s1 = "a" .. utf8.char(0x327) .. utf8.char(0x301)
local s2 = "a" .. utf8.char(0x327) .. utf8.char(0x300)
print(string.hex(utf8.normalize(s1, "NFC")))
print(string.hex(utf8.normalize(s2, "NFC")))
print(utf8.normalize(s1, "NFC") == utf8.char(0xE1) .. utf8.char(0x327))
print(utf8.normalize(s2, "NFC") == utf8.char(0xE0) .. utf8.char(0x327))
-- blocking: a + mark230 + mark230 (second stays separate; no composition)
local s3 = "a" .. utf8.char(0x301) .. utf8.char(0x302)
print(string.hex(utf8.normalize(s3, "NFC")))
print(utf8.normalize("e" .. utf8.char(0x301), "NFC") == utf8.char(0xE9))
`
	want := `ff
3.000000	41ff5a
3.000000	61fe7a
4.000000	58e28259
true	true
c3a1cca7
c3a0cca7
true
true
c3a1cc82
true`
	r4StdExpect(t, src, want)
}

// N51: wrong-type arguments to round-5 stdlib builtins are clean compile-time
// type errors, never raw C compiler diagnostics.
func TestR4StdStdlibTypeErrors(t *testing.T) {
	cases := []struct{ src, want string }{
		{`print(utf8.len(123))`, "type error: utf8.len argument 1 must be a string, got integer"},
		{`print(utf8.sub(1, 2))`, "type error: utf8.sub argument 1 must be a string, got integer"},
		{`print(utf8.sub("a", "b"))`, "type error: utf8.sub argument 2 must be an integer, got string"},
		{`print(utf8.upper(true))`, "type error: utf8.upper argument 1 must be a string, got boolean"},
		{`print(utf8.offset("a", "b"))`, "type error: utf8.offset argument 2 must be an integer, got string"},
		{`print(utf8.normalize("a", 3))`, "type error: utf8.normalize argument 2 must be a string, got integer"},
		{`print(string.match("abc", 123))`, "type error: string.match argument 2 must be a string, got integer"},
		{`print(string.gsub("abc", 123, "x"))`, "type error: string.gsub argument 2 must be a string, got integer"},
		{`print(string.gsub("abc", "a", "x", "2"))`, "type error: string.gsub argument 4 must be an integer, got string"},
		{`print(json.encode_pretty({1}, "x"))`, "type error: json.encode_pretty argument 2 must be an integer, got string"},
		{`print(json.decode(12))`, "type error: json.decode argument 1 must be a string, got integer"},
		{`print(compress.gzip(12))`, "type error: compress.gzip argument 1 must be a string, got integer"},
		{`print(compress.crc32({}))`, "type error: compress.crc32 argument 1 must be a string, got table"},
		{`print(net.tcp_listen("127.0.0.1", 0, "x"))`, "type error: net.tcp_listen argument 3 must be an integer, got string"},
		{`print(net.recv(nil, "10"))`, "type error: net.recv argument 2 must be an integer, got string"},
		{`print(net.settimeout(nil, true))`, "type error: net.settimeout argument 2 must be an integer, got boolean"},
		{`print(random.int("1", "5"))`, "type error: random.int argument 1 must be an integer, got string"},
		{`print(random.bytes("2"))`, "type error: random.bytes argument 1 must be an integer, got string"},
		{`print(date.format(5))`, "type error: date.format argument 1 must be a string, got integer"},
		{`print(date.iso8601("0"))`, "type error: date.iso8601 argument 1 must be an integer, got string"},
		{`print(date.parts(0, "yes"))`, "type error: date.parts argument 2 must be a boolean, got string"},
		{`print(date.from_parts(5))`, "type error: date.from_parts argument 1 must be a table, got integer"},
		{`print(date.parse(12))`, "type error: date.parse argument 1 must be a string, got integer"},
		{`print(fs.basename(5))`, "type error: fs.basename argument 1 must be a string, got integer"},
		{`print(fs.size({}))`, "type error: fs.size argument 1 must be a string, got table"},
		{`print(("abc"):match(123))`, "type error: string.match argument 2 must be a string, got integer"},
	}
	for _, tc := range cases {
		msg := r4StdCompileErr(t, tc.src)
		if !strings.Contains(msg, tc.want) {
			t.Errorf("error for %s = %q, want substring %q", tc.src, msg, tc.want)
		}
		if strings.Contains(msg, "C compiler") || strings.Contains(msg, "gcc") {
			t.Errorf("diagnostic for %s leaked C compiler error: %s", tc.src, msg)
		}
	}
	// Dynamic values still compile and raise clean, catchable runtime errors.
	src := `
local n = tonumber(os.args()[1] or "123")
local ok, err = pcall(function() return utf8.len(n) end)
print(ok, type(err) == "string")
`
	out, _, err := r4StdRun(t, src)
	if err != nil {
		t.Fatalf("dynamic type error program failed: %v", err)
	}
	if out != "false\ttrue" {
		t.Fatalf("dynamic type error output = %q", out)
	}
}

// N52/N59/N60/N63/(N58 where privileges allow): filesystem fixes.
func TestR4StdFilesystemFixes(t *testing.T) {
	src := `
local d = fs.temp_dir("r4fs_")
local f = fs.join(d, "data.txt")
print(fs.atomic_write(f, "important data"))
print(fs.copy(f, f))
print(fs.size(f), io.readfile(f))
print(fs.atomic_write(f, "again"))
print(fs.copy(f, d))
print(fs.size(f), io.readfile(f))
local sub = fs.join(d, "sub")
print(fs.makedirs(fs.join(sub, "inner")))
print(fs.atomic_write(fs.join(sub, "inner", "file.txt"), "keep"))
print(fs.copy(sub, fs.join(sub, "copy")))
print(fs.exists(fs.join(sub, "copy")), io.readfile(fs.join(sub, "inner", "file.txt")))
print(fs.copy(sub, sub))
print(io.readfile(fs.join(sub, "inner", "file.txt")))
print(fs.join("a//", "b"))
print(fs.join("a//b", "c"))
print(fs.join("a", "b/", "/c"))
print(fs.join("/", "x"))
print(fs.join("a", "", "b"))
print("[" .. fs.basename("C:\\") .. "]")
print("[" .. fs.dirname("C:\\") .. "]")
print("[" .. fs.dirname("C:\\a") .. "]")
print("[" .. fs.ext("..") .. "]")
print("[" .. fs.ext(".") .. "]")
print("[" .. fs.ext("...") .. "]")
print("[" .. fs.ext(".hidden") .. "]")
print("[" .. fs.ext("file.tar.gz") .. "]")
local ok, err = pcall(function() return fs.listdir("") end)
print("listdir", ok, err)
local tdir = fs.join(d, "links")
fs.makedirs(tdir)
local target = fs.join(tdir, "target.txt")
fs.atomic_write(target, "target body")
local link = fs.join(tdir, "link.txt")
if fs.symlink(target, link) then
  print("symlink", fs.is_symlink(link), fs.size(target), io.readfile(target))
  fs.remove(link)
else
  print("symlink unsupported")
end
fs.remove(d)
`
	out, errb, err := r4StdRun(t, src)
	if err != nil {
		t.Fatalf("fs program failed: %v\nstderr:\n%s\nstdout:\n%s", err, errb, out)
	}
	must := []string{
		"false\n14.000000\timportant data",
		"false\n5.000000\tagain",
		"false\tkeep",
		"keep",
		"a/b\na/b/c",
		"a/b/c\n/x\na/b",
		"false\tfs.listdir: cannot open directory",
	}
	for _, m := range must {
		if !strings.Contains(out, m) {
			t.Fatalf("fs output missing %q:\n%s\nstderr:\n%s", m, out, errb)
		}
	}
	if runtime.GOOS == "windows" {
		if !strings.Contains(out, "\n[]\n[C:\\]\n[C:\\]\n[]\n[]\n[]\n[]\n[.gz]\n") {
			t.Fatalf("windows path helper output unexpected:\n%s", out)
		}
	} else {
		// Drive-prefix handling is Windows-only; on POSIX the drive strings are
		// ordinary names, while the dot/extension checks still apply.
		if !strings.Contains(out, "\n[C:]\n[.]\n[.]\n[]\n[]\n[]\n[]\n[.gz]\n") {
			t.Fatalf("posix path helper output unexpected:\n%s", out)
		}
	}
	if !strings.Contains(out, ".gz") {
		t.Fatalf("ext(file.tar.gz) missing:\n%s", out)
	}
	// Symlink: if creation succeeded, the link name must be the link (N58).
	if strings.Contains(out, "symlink unsupported") {
		t.Log("symlink not available without privilege; N58 covered by code inspection")
	} else if !strings.Contains(out, "symlink\ttrue\t11.000000\ttarget body") {
		t.Fatalf("symlink target/link order wrong:\n%s", out)
	}
}

// N53/N54: date.from_parts range checks and date.parse calendar/offset checks.
func TestR4StdDateFixes(t *testing.T) {
	src := `
local checks = {
  function() return date.from_parts({year = 4294969320, month = 1, day = 1}, true) end,
  function() return date.from_parts({year = 2024, month = 4294967297, day = 1}, true) end,
  function() return date.from_parts({year = 2024, month = 1, day = 1, hour = 4294967301}, true) end,
  function() return date.from_parts({year = 2024, month = 2, day = 30}, true) end,
  function() return date.from_parts({year = 2023, month = 2, day = 29}, true) end,
  function() return date.from_parts({year = 2024, month = 1, day = 1, hour = 24}, true) end,
  function() return date.from_parts({year = 2024, month = 1, day = 1, min = 60}, true) end,
  function() return date.from_parts({year = 2024, month = 1, day = 1, sec = 61}, true) end,
}
for i = 1, #checks do
  local ok, e = pcall(checks[i])
  print("fp", i, ok, type(e) == "string" and string.starts_with(e, "date.from_parts:"))
end
print(date.from_parts({year = 2024, month = 2, day = 29}, true) == date.parse("2024-02-29T00:00:00Z"))
print(date.from_parts({year = 2024, month = 1, day = 1, hour = 5}, true) == 1704085200)
local bads = {
  "2024-02-31", "2024-04-31", "2023-02-29", "2024-13-01", "2024-00-10",
  "2024-01-01T24:00:00Z", "2024-01-01T00:60:00Z",
  "2024-01-01T00:00:00+25:99", "2024-01-01T00:00:00+24:00",
  "2024-01-01T00:00:00+05:", "2024-01-01T00:00:00+05:7",
  "2024-01-01T00:00:00+0560",
}
for i = 1, #bads do
  local ok, e = pcall(function() return date.parse(bads[i]) end)
  print("dp", i, ok, type(e) == "string" and string.starts_with(e, "date.parse:"))
end
print(date.parse("2024-01-01T00:00:00+05:30") == date.parse("2023-12-31T18:30:00Z"))
print(date.parse("2024-01-01T00:00:00+0530") == date.parse("2023-12-31T18:30:00Z"))
`
	want := `fp	1.000000	false	true
fp	2.000000	false	true
fp	3.000000	false	true
fp	4.000000	false	true
fp	5.000000	false	true
fp	6.000000	false	true
fp	7.000000	false	true
fp	8.000000	false	true
true
true
dp	1.000000	false	true
dp	2.000000	false	true
dp	3.000000	false	true
dp	4.000000	false	true
dp	5.000000	false	true
dp	6.000000	false	true
dp	7.000000	false	true
dp	8.000000	false	true
dp	9.000000	false	true
dp	10.000000	false	true
dp	11.000000	false	true
dp	12.000000	false	true
true
true`
	r4StdExpect(t, src, want)
}

// N61/N62: duplicate JSON object keys error; encode_pretty honors indent.
func TestR4StdJSONFixes(t *testing.T) {
	src := `
local ok, e = pcall(function() return json.encode({[1] = "a", ["1"] = "b"}) end)
print(ok, string.contains(e, "duplicate object key"))
local j4 = json.encode_pretty({1}, 4)
local j0 = json.encode_pretty({1}, 0)
local j2 = json.encode_pretty({1})
print(j4 == "[\n    1\n]", j0 == "[\n1\n]", j2 == "[\n  1\n]")
print(json.encode_pretty({a = {1}}, 4))
`
	want := `false	true
true	true	true
{
    "a": [
        1
    ]
}`
	r4StdExpect(t, src, want)
}

// N55/N56/N57: gsub numeric formatting, replacement validation, 32 captures.
func TestR4StdGsubFixes(t *testing.T) {
	src := `
print(string.gsub("abc", "b", 5))
print(string.gsub("abc", "b", 1.5))
print(string.gsub("abc", "b", { b = 5 }))
print(string.gsub("abc", "b", function() return 5 end))
local bads = {
  function() return string.gsub("abc", "b", function() return {} end) end,
  function() return string.gsub("abc", "b", function() return function() end end) end,
  function() return string.gsub("abc", "b", function() return true end) end,
  function() return string.gsub("abc", "b", { b = true }) end,
  function() return string.gsub("abc", "b", { b = {} }) end,
  function() return string.gsub("abc", "b", true) end,
}
for i = 1, #bads do
  local ok, e = pcall(bads[i])
  print("bad", i, ok, string.contains(e, "replacement"))
end
print(string.gsub("abc", "b", function() return false end))
print(string.gsub("abc", "b", function() return nil end))
print(string.gsub("abc", "b", { b = false }))
print(string.gsub("abc", "b", { b = nil }))
local pat = string.rep("(a)", 32)
local seen = 0
local res, n = string.gsub(string.rep("a", 32), pat, function(...)
  seen = select("#", ...)
  return "Z"
end)
print(res, n, seen)
`
	want := `a5c	1.000000
a1.5c	1.000000
a5c	1.000000
a5c	1.000000
bad	1.000000	false	true
bad	2.000000	false	true
bad	3.000000	false	true
bad	4.000000	false	true
bad	5.000000	false	true
bad	6.000000	false	true
abc	1.000000
abc	1.000000
abc	1.000000
abc	1.000000
Z	1.000000	32.000000`
	r4StdExpect(t, src, want)
}

// N81/N82: test prelude hook/teardown semantics and argparse implicit help.
func TestR4StdPreludeFixes(t *testing.T) {
	src := `
local ran = false
test.describe("order", function()
  test.it("t1", function() test.expect(ran).to_be(true) end)
  test.before(function() ran = true end)
end)
local r = test.run()
print("order", r.passed, r.failed, r.total)
test.reset()
local td = false
test.setup(function() error("setupboom") end)
test.teardown(function() td = true end)
test.it("x", function() end)
local r2 = test.run()
print("setupfail", r2.failed, r2.total, td, r2.failures[1].name)
test.reset()
test.teardown(function() error("tdboom") end)
test.it("ok", function() end)
local r3 = test.run()
print("tdfail", r3.passed, r3.failed, r3.total, r3.failures[1].name, r3.failures[1].error)
print("---argparse---")
local p = argparse.new("solo")
p:positional("file", "the file")
local h = p:help()
print("opts", string.contains(h, "Options:"), string.contains(h, "-h, --help"))
print("options-line", string.contains(h, "Options:"))
local ok, err = pcall(function() return p:parse({"-h"}) end)
print("help", ok, string.starts_with(err, "Usage: solo"))
local q = argparse.new("hosttool")
q:option("-h", nil, "localhost", "host")
local rq = q:parse({"-h", "myhost"})
print("declh", rq.h)
local rq2 = q:parse({"-hother"})
print("declh2", rq2.h)
local okh2, errh2 = pcall(function() return q:parse({"-h"}) end)
print("declhmissing", okh2, string.contains(errh2, "requires a value"))
local q2 = argparse.new("longhelp")
q2:option(nil, "--help", "d", "help opt")
local rlong = q2:parse({"--help", "value"})
print("longhelp", rlong.help)
local q3 = argparse.new("custom")
q3:flag("-h", "--help", "my custom help")
print("---customhelp---")
print(q3:help())
print("---end---")
local v = argparse.new("v")
v:flag(nil, "--verbose", "verbose")
local okv, errv = pcall(function() return v:parse({"--verbose=0"}) end)
print("flagval", okv, string.contains(errv, "does not take a value"))
`
	out, errb, err := r4StdRun(t, src)
	if err != nil {
		t.Fatalf("prelude program failed: %v\nstderr:\n%s\nstdout:\n%s", err, errb, out)
	}
	must := []string{
		"PASS order > t1",
		"order\t1.000000\t0.000000\t1.000000",
		"SETUP FAILED:",
		"setupfail\t1.000000\t1.000000\ttrue\tsetup",
		"tdfail\t1.000000\t1.000000\t2.000000\tteardown\ttdboom",
		"opts\ttrue\ttrue",
		"help\tfalse\ttrue",
		"declh\tmyhost\ndeclh2\tother",
		"declhmissing\tfalse\ttrue",
		"longhelp\tvalue",
		"flagval\tfalse\ttrue",
	}
	for _, m := range must {
		if !strings.Contains(out, m) {
			t.Fatalf("prelude output missing %q:\n%s\nstderr:\n%s", m, out, errb)
		}
	}
	start := strings.Index(out, "---customhelp---")
	end := strings.Index(out, "---end---")
	if start < 0 || end < 0 || end <= start {
		t.Fatalf("missing custom help markers:\n%s", out)
	}
	seg := out[start:end]
	if strings.Count(seg, "-h, --help") != 1 || strings.Contains(seg, "show this help message") {
		t.Fatalf("custom -h/--help produced duplicate implicit help:\n%s", seg)
	}
}

// N64/N71/N72/N78/N79: HTTP request construction, validation, reset safety.
func TestR4StdHTTPFixes(t *testing.T) {
	// Part 1: query without path, injection rejection, normal response.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("loopback unavailable: %v", err)
	}
	reqCh := make(chan string, 16)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				buf := make([]byte, 8192)
				var req []byte
				for !strings.Contains(string(req), "\r\n\r\n") {
					n, e := c.Read(buf)
					if n > 0 {
						req = append(req, buf[:n]...)
					}
					if e != nil {
						break
					}
				}
				reqCh <- string(req)
				_, _ = c.Write([]byte("HTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: close\r\n\r\nok"))
			}(c)
		}
	}()
	t.Cleanup(func() { ln.Close() })
	port := ln.Addr().(*net.TCPAddr).Port
	src := fmt.Sprintf(`
local base = "http://127.0.0.1:%d"
local r = http.get(base .. "?x=1")
print("query", r.status, r.body)
local ok1, e1 = pcall(function()
  return http.get(base .. "/a\r\nX-Injected: yes\r\n\r\nGET /evil HTTP/1.1")
end)
print("url_inject", ok1, string.contains(e1, "invalid URL"))
local ok2, e2 = pcall(function()
  return http.request("GET /evil\r\nX: y", base .. "/")
end)
print("method_inject", ok2, string.contains(e2, "invalid method"))
local ok3, e3 = pcall(function()
  return http.request("GET", base .. "/", nil, {["X-Bad\r\n"] = "1"})
end)
print("header_name", ok3, string.contains(e3, "invalid header name"))
local ok4, e4 = pcall(function()
  return http.request("GET", base .. "/", nil, {["X-Ok"] = "a\r\nX-Injected: 1"})
end)
print("header_value", ok4, string.contains(e4, "invalid header value"))
local ok5, e5 = pcall(function()
  return http.get(base .. "/bad path")
end)
print("space", ok5, string.contains(e5, "invalid URL"))
`, port)
	out, errb, err := r4StdRun(t, src)
	if err != nil {
		t.Fatalf("http program failed: %v\nstderr:\n%s\nstdout:\n%s", err, errb, out)
	}
	for _, m := range []string{
		"query\t200.000000\tok",
		"url_inject\tfalse\ttrue",
		"method_inject\tfalse\ttrue",
		"header_name\tfalse\ttrue",
		"header_value\tfalse\ttrue",
		"space\tfalse\ttrue",
	} {
		if !strings.Contains(out, m) {
			t.Fatalf("http output missing %q:\n%s", m, out)
		}
	}
	select {
	case req := <-reqCh:
		if !strings.HasPrefix(req, "GET /?x=1 HTTP/1.1\r\n") {
			t.Fatalf("query-only request target wrong:\n%q", req)
		}
	default:
		t.Fatalf("server received no request")
	}
	// No injection request may have reached the server.
	select {
	case extra := <-reqCh:
		t.Fatalf("unexpected extra request reached server:\n%q", extra)
	default:
	}

	// Part 2: IPv6 Host header brackets (if IPv6 loopback is available).
	if ln6, err6 := net.Listen("tcp6", "[::1]:0"); err6 == nil {
		req6 := make(chan string, 1)
		go func() {
			c, err := ln6.Accept()
			if err != nil {
				return
			}
			defer c.Close()
			buf := make([]byte, 8192)
			var req []byte
			for !strings.Contains(string(req), "\r\n\r\n") {
				n, e := c.Read(buf)
				if n > 0 {
					req = append(req, buf[:n]...)
				}
				if e != nil {
					break
				}
			}
			req6 <- string(req)
			_, _ = c.Write([]byte("HTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: close\r\n\r\nv6"))
		}()
		p6 := ln6.Addr().(*net.TCPAddr).Port
		src6 := fmt.Sprintf(`
local r = http.get("http://[::1]:%d/echo")
print("v6", r.status, r.body)
`, p6)
		out6, errb6, err6r := r4StdRun(t, src6)
		ln6.Close()
		if err6r != nil {
			t.Fatalf("ipv6 http program failed: %v\nstderr:\n%s\nstdout:\n%s", err6r, errb6, out6)
		}
		if !strings.Contains(out6, "v6\t200.000000\tv6") {
			t.Fatalf("ipv6 http output wrong:\n%s", out6)
		}
		select {
		case req := <-req6:
			hostLine := fmt.Sprintf("Host: [::1]:%d\r\n", p6)
			if !strings.Contains(req, hostLine) {
				t.Fatalf("IPv6 Host header missing brackets (%q):\n%q", hostLine, req)
			}
		default:
			t.Fatalf("ipv6 server received no request")
		}
	} else {
		t.Logf("IPv6 loopback unavailable, skipping bracketed Host test: %v", err6)
	}

	// Part 3: truncated chunked body is an error.
	lnChunk, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := lnChunk.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				buf := make([]byte, 8192)
				for {
					if _, e := c.Read(buf); e != nil {
						break
					}
					break
				}
				_, _ = c.Write([]byte("HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\nConnection: close\r\n\r\nA\r\nabc"))
			}(c)
		}
	}()
	t.Cleanup(func() { lnChunk.Close() })
	pChunk := lnChunk.Addr().(*net.TCPAddr).Port
	srcChunk := fmt.Sprintf(`
local ok, e = pcall(function() return http.get("http://127.0.0.1:%d/x") end)
print("chunked", ok, string.contains(e, "truncated chunked response body"))
`, pChunk)
	outChunk, errbChunk, errChunk := r4StdRun(t, srcChunk)
	if errChunk != nil {
		t.Fatalf("chunked program failed: %v\nstderr:\n%s\nstdout:\n%s", errChunk, errbChunk, outChunk)
	}
	if !strings.Contains(outChunk, "chunked\tfalse\ttrue") {
		t.Fatalf("truncated chunked body accepted:\n%s", outChunk)
	}

	// Part 4: server resets connection after partial response; client must not
	// crash/corrupt the heap and must raise a catchable error every time.
	lnRst, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := lnRst.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				buf := make([]byte, 8192)
				_, _ = c.Read(buf)
				_, _ = c.Write([]byte("HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\npartial"))
				if tc, ok := c.(*net.TCPConn); ok {
					_ = tc.SetLinger(0)
				}
				_ = c.Close()
			}(c)
		}
	}()
	t.Cleanup(func() { lnRst.Close() })
	pRst := lnRst.Addr().(*net.TCPAddr).Port
	srcRst := fmt.Sprintf(`
local base = "http://127.0.0.1:%d/x"
local bad = 0
for i = 1, 5 do
  local ok, e = pcall(function() return http.get(base) end)
  if not ok and type(e) == "string" then bad = bad + 1 end
  print("rst", i, ok, type(e))
end
print("survived", bad)
`, pRst)
	outRst, errbRst, errRst := r4StdRun(t, srcRst)
	if errRst != nil {
		t.Fatalf("reset program crashed/failed: %v\nstderr:\n%s\nstdout:\n%s", errRst, errbRst, outRst)
	}
	if !strings.Contains(outRst, "survived\t5.000000") {
		t.Fatalf("reset errors not clean/catchable:\n%s\nstderr:\n%s", outRst, errbRst)
	}
}

// N68/N80: empty host binds IPv4 wildcard so IPv4 loopback works; non-string
// hosts are rejected with a clean runtime error.
func TestR4StdNetHostFixes(t *testing.T) {
	src := `
local s = net.tcp_listen("", 0)
local a = net.address(s)
print("listen", a.host, a.port > 0)
local okc, cc = pcall(function() return net.tcp_connect("127.0.0.1", a.port) end)
print("connect", okc)
if okc then
  local sc = net.tcp_accept(s)
  net.send(cc, "ping")
  print("echo", net.recv(sc, 16))
  net.close(sc)
  net.close(cc)
end
net.close(s)
local u = net.udp_bind("", 0)
local ua = net.address(u)
local oks, es = pcall(function() return net.udp_sendto(u, "127.0.0.1", ua.port, "to all") end)
print("udpsend", oks, es)
local pkt = net.udp_recvfrom(u, 1024)
print("udp", pkt.data, pkt.host)
net.close(u)
local bad1, e1 = pcall(function() return net.tcp_listen(123, 0) end)
local bad2, e2 = pcall(function() return net.tcp_connect(456, 1) end)
local bad3, e3 = pcall(function() return net.udp_bind(999, 0) end)
local bad4, e4 = pcall(function() return net.udp_connect(999, 1) end)
print("badhosts", bad1, string.contains(e1, "host string"), bad2, string.contains(e2, "host string"), bad3, string.contains(e3, "host string"), bad4, string.contains(e4, "host string"))
`
	out, errb, err := r4StdRun(t, src)
	if err != nil {
		t.Fatalf("net program failed: %v\nstderr:\n%s\nstdout:\n%s", err, errb, out)
	}
	for _, m := range []string{
		"listen\t0.0.0.0\ttrue",
		"connect\ttrue",
		"echo\tping",
		"udpsend\ttrue",
		"udp\tto all\t127.0.0.1",
		"badhosts\tfalse\ttrue\tfalse\ttrue\tfalse\ttrue\tfalse\ttrue",
	} {
		if !strings.Contains(out, m) {
			t.Fatalf("net output missing %q:\n%s\nstderr:\n%s", m, out, errb)
		}
	}
	if !strings.Contains(out, "udpsend\ttrue\t") && !strings.Contains(out, "udpsend\ttrue\tnil") {
		t.Fatalf("udp sendto failed:\n%s", out)
	}
}
