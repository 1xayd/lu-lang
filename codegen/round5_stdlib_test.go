package codegen

import (
	"bytes"
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func r5Normalize(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.TrimSpace(s)
}

func r5CC(t *testing.T) string {
	t.Helper()
	for _, name := range []string{"gcc", "cc", "clang"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	t.Skip("no C compiler available")
	return ""
}

func r5Compile(t *testing.T, src string) string {
	t.Helper()
	prog, err := ParseSource(src)
	if err != nil {
		t.Fatalf("parse failed: %v\nsrc:\n%s", err, src)
	}
	csrc, err := CompileASTToC(prog, CompileOptions{})
	if err != nil {
		t.Fatalf("compile failed: %v\nsrc:\n%s", err, src)
	}
	return csrc
}

func r5RunSrc(t *testing.T, src, dir string, env []string, args ...string) (string, string, error) {
	t.Helper()
	csrc := r5Compile(t, src)
	cc := r5CC(t)
	tmp := t.TempDir()
	cpath := filepath.Join(tmp, "prog.c")
	if err := os.WriteFile(cpath, []byte(csrc), 0o644); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(tmp, "prog.exe")
	if runtime.GOOS != "windows" {
		exe = filepath.Join(tmp, "prog")
	}
	cargs := []string{"-O1", "-fwrapv", "-std=gnu11", cpath, "-o", exe, "-lm"}
	if runtime.GOOS != "windows" {
		cargs = append(cargs, "-ldl", "-pthread")
	}
	if out, err := exec.Command(cc, cargs...).CombinedOutput(); err != nil {
		t.Fatalf("C compile failed: %v\n%s", err, out)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	var so, se bytes.Buffer
	cmd.Stdout = &so
	cmd.Stderr = &se
	err := cmd.Run()
	if ctx.Err() != nil {
		t.Fatalf("program timed out\nstdout:\n%s\nstderr:\n%s", so.String(), se.String())
	}
	return r5Normalize(so.String()), r5Normalize(se.String()), err
}

func r5Expect(t *testing.T, src, want string) {
	t.Helper()
	out, errb, err := r5RunSrc(t, src, "", nil)
	if err != nil {
		t.Fatalf("run failed: %v\nstderr:\n%s\nstdout:\n%s", err, errb, out)
	}
	want = r5Normalize(want)
	if out != want {
		t.Fatalf("output mismatch:\n--- want ---\n%s\n--- got ---\n%s", want, out)
	}
}

func r5ExpectLoose(t *testing.T, src string, must ...string) string {
	t.Helper()
	out, errb, err := r5RunSrc(t, src, "", nil)
	if err != nil {
		t.Fatalf("run failed: %v\nstderr:\n%s\nstdout:\n%s", err, errb, out)
	}
	for _, m := range must {
		if !strings.Contains(out, m) {
			t.Fatalf("output missing %q:\n%s", m, out)
		}
	}
	return out
}

func TestRound5UTF8(t *testing.T) {
	src := `
local s = "aé中😀z"
print(utf8.len(s), #s, utf8.valid(s), utf8.valid(string.char(0xff)))
print(utf8.sub(s, 2, 4), utf8.reverse(s), utf8.codepoint("😀"))
print(utf8.char(104, 233, 20013, 128512))
print(utf8.offset(s, 2), utf8.offset(s, 5), utf8.offset(s, 9), utf8.offset(s, -1))
local cs = utf8.chars(s)
print(#cs, cs[1], cs[5])
local cps = utf8.codepoints("Aé")
print(#cps, cps[1], cps[2])
print(utf8.upper("héllo wörld αβγ привет"), utf8.lower("HÉLLO Ω"))
print(utf8.normalize("e" .. utf8.char(0x301), "NFC") == utf8.char(0xe9))
print(utf8.normalize(utf8.char(0xe9), "NFD") == "e" .. utf8.char(0x301))
print(utf8.normalize("ＡＢＣ", "NFKC"), utf8.normalize("ﬁ", "NFKD") == "fi")
print(string.len("héllo"), #"héllo", ("héllo"):sub(2, 3) == "é", ("héllo"):len())
print(utf8.valid(""), utf8.valid(string.char(0xC3)), utf8.valid(string.char(0xC3, 0x28)))
print(utf8.len(string.char(0xff, 0xfe)), utf8.sub(s, -2), utf8.sub(s, 10, 12) == "")
print(utf8.char() == "", string.format("%q", utf8.upper("straße")))
print(utf8.lower(utf8.char(0x130)) == "i" .. utf8.char(0x307), utf8.upper("ÿ") == "Ÿ")
local ok, err = pcall(function() return utf8.codepoint(string.char(0xff)) end)
print(ok, err)
local ok2, err2 = pcall(function() return utf8.normalize("abc", "BAD") end)
print(ok2, err2)
local ok3, err3 = pcall(function() return utf8.char(0xD800) end)
print(ok3, err3)
`
	want := `5.000000	11.000000	true	false
é中😀	z😀中éa	128512.000000
hé中😀
2.000000	11.000000	0.000000	11.000000
5.000000	a	z
2.000000	65.000000	233.000000
HÉLLO WÖRLD ΑΒΓ ПРИВЕТ	héllo ω
true
true
ABC	true
6.000000	6.000000	true	6.000000
true	false	false
2.000000	😀z	true
true	"STRA\xc3\x9fE"
true	true
false	utf8.codepoint: invalid UTF-8 at index
false	utf8.normalize: form must be NFC, NFD, NFKC or NFKD
false	utf8.char: invalid code point`
	r5Expect(t, src, want)
}

func TestRound5Patterns(t *testing.T) {
	src := `
print(string.match("hello world", "(%w+) (%w+)"))
local a, b = string.match("key=value", "(%w+)=(%w+)")
print(a, b)
print(string.match("abc123def", "%d+"), string.match("abc", "%d+") == nil)
print(string.match("  padded  ", "^%s*(.-)%s*$") == "padded")
print(string.match("a.b", "a%.b"), string.match("axb", "a%.b") == nil)
print(string.match("(nested (x))", "%b()"))
print(string.match("one two three", "%f[%a]%a+"))
print(string.format("%q", string.match("hellooo", "o-")), string.match("hellooo", "o+"), string.match("ab", "a?b"))
print(string.match("abab", "(ab)%1"))
print(string.match("[[tag]]", "%[%[(.-)%]%]"))
local p1, p2 = string.match("hello", "()ll()")
print(p1, p2)
local it = string.gmatch("a1 b22 c333", "%d+")
local got = {}
while true do
  local v = it()
  if v == nil then break end
  table.insert(got, v)
end
print(table.concat(got, ","))
print(table.concat(string.matches("x=1 y=22 z=333", "%d+"), "|"))
print(string.gsub("hello world", "o", "0"))
print(string.gsub("hello world", "o", "0", 1))
print(string.gsub("hello", "l+", "L"))
print(string.gsub("a b c", "%s+", "-"))
print(string.gsub("x=1 y=2", "(%w+)=(%w+)", "%2=%1"))
print(string.gsub("abc", "%w", function(ch) if ch == "b" then return "B" end end))
print(string.gsub("abc", "%w", {a = "A", c = "C"}))
print(string.gsub("abc", "", "."))
print(string.gsub("aaa", "^a", "X"))
local ns, n = string.gsub("one two", "%w+", "<%0>")
print(ns, n)
print(("a-b-c"):gsub("-", "+"))
print(string.find("hello world", "world"), string.find("abc", "zzz"))
print(string.match("year 2024", "^%a+"), string.match("year 2024", "%d+$"))
print(string.gsub("abc", "b", "%%"))
print(("k=v"):match("(%w+)=(%w+)"))
print(string.match("abc", "[^a]+"), string.match("abc", "[a-c]+"), string.match("a+b", "a+b") == nil)
local function dyn(s)
  local da, db = s:match("(%a+)(%d+)")
  local dr = s:gsub("%d+", "#")
  return da, db, dr
end
print(dyn("abc123"))
local ok, err = pcall(function() return string.match("abc", "%") end)
print(ok, err)
local ok2, err2 = pcall(function() return string.match("abc", "[abc") end)
print(ok2, err2)
local ok3, err3 = pcall(function() return string.match("abc", "(") end)
print(ok3, err3)
local ok4, err4 = pcall(function() return string.match("abc", "%1") end)
print(ok4, err4)
local ok5, err5 = pcall(function() return string.gsub("abc", "a", "%x") end)
print(ok5, err5)
local ok6, err6 = pcall(function() return string.gsub("abc", "%b(", "x") end)
print(ok6, err6)
`
	want := `hello	world
key	value
123	true
true
a.b	true
(nested (x))
one
""	ooo	ab
ab
tag
3.000000	5.000000
1,22,333
1|22|333
hell0 w0rld	2.000000
hell0 world	1.000000
heLo	1.000000
a-b-c	2.000000
1=x 2=y	2.000000
aBc	3.000000
AbC	3.000000
.a.b.c.	4.000000
Xaa	1.000000
<one> <two>	2.000000
a+b+c	2.000000
7.000000	-1.000000
year	2024
a%c	1.000000
k	v
bc	abc	true
abc	123	abc#
false	malformed pattern (ends with '%')
false	malformed pattern (missing ']')
false	unfinished capture
false	invalid capture index
false	invalid use of '%' in replacement string
false	malformed pattern (missing arguments to '%b')`
	r5Expect(t, src, want)
}

func TestRound5Json(t *testing.T) {
	src := `
print(json.encode({1, 2, 3}))
print(json.encode({b = 2, a = 1, c = 3}))
print(json.encode("a\tb\"c\\d" .. string.char(1)))
print(json.encode({}), json.encode({1, {2, {3}}}))
print(json.encode(1.5), json.encode(2.0), json.encode(-0.25), json.encode(true), json.encode(nil))
print(json.encode({nil, 1}))
print(json.encode({[1] = "a", x = 1}))
local d = json.decode('{"a":[1,2.5,"hi\\u00e9"],"b":{"ok":true},"n":null}')
print(d.a[1], d.a[2], d.a[3], d.b.ok, d.n == nil, d.a[3] == "hié")
print(json.decode('"\\ud83d\\ude00"') == "😀", json.decode('"\\u00e9"') == "é", json.decode('"a\\/b\\n"') == "a/b" .. string.char(10))
print(json.decode("  [1, -2, 3.5e2, true, false, null]  ")[3])
print(json.decode("1234567890123"), json.decode("-7"))
local enc = json.encode({users = {{name = "ann", tags = {"a", "b"}}, {name = "bob", tags = {}}}, count = 2})
local rt = json.decode(enc)
print(rt.count, rt.users[1].name, rt.users[1].tags[2], rt.users[2].name, rt.users[2].tags[1] == nil)
print(json.encode(rt) == enc)
print(json.encode_pretty({a = {1, 2}, b = "x"}))
print(json.encode_pretty({}))
for i, bad in ipairs({"[1,]", "{a:1}", "01", "1.", string.char(34) .. "abc", "tru", "1 2", "", "[1", string.char(34) .. "\\ud800" .. string.char(34), "{\"a\":}"}) do
  local ok, err = pcall(function() return json.decode(bad) end)
  print(i, ok, type(err))
end
local ok1, e1 = pcall(function() return json.decode("[1,]") end)
print(ok1, string.starts_with(e1, "json.decode: "))
local cyc = {}
cyc.self = cyc
local ok2, e2 = pcall(function() return json.encode(cyc) end)
print(ok2, e2)
local ok3, e3 = pcall(function() return json.encode(1 / 0) end)
print(ok3, e3)
local ok4, e4 = pcall(function() return json.encode(0 / 0) end)
print(ok4, e4)
local ok5, e5 = pcall(function() return json.encode(function() end) end)
print(ok5, e5)
`
	want := `[1,2,3]
{"a":1,"b":2,"c":3}
"a\tb\"c\\d\u0001"
{}	[1,[2,[3]]]
1.5	2.0	-0.25	true	null
[null,1]
{"1":"a","x":1}
1.000000	2.500000	hié	true	true	true
true	true	true
350.000000
1234567890123.000000	-7.000000
2.000000	ann	b	bob	true
true
{
  "a": [
    1,
    2
  ],
  "b": "x"
}
{}
1.000000	false	string
2.000000	false	string
3.000000	false	string
4.000000	false	string
5.000000	false	string
6.000000	false	string
7.000000	false	string
8.000000	false	string
9.000000	false	string
10.000000	false	string
11.000000	false	string
false	true
false	json.encode: cannot encode cyclic table
false	json.encode: cannot encode NaN or Infinity
false	json.encode: cannot encode NaN or Infinity
false	json.encode: unsupported value type`
	r5Expect(t, src, want)
}

func TestRound5Compression(t *testing.T) {
	src := `
-- Reference vectors produced by Python's gzip/zlib modules (dynamic Huffman).
local gz = string.unhex("1f8b0800b0af386b02ffcb48cdc9c957c840228bf24bf3524c158a4b527232931492f3730b8a528b8b33f3f3144a528b4b008d0873cb30000000")
local zl = string.unhex("78dacb48cdc9c957c840228bf24bf3524c158a4b527232931492f3730b8a528b8b33f3f3144a528b4b00ba17124e")
local raw = string.unhex("cb48cdc9c957c840228bf24bf3524c158a4b527232931492f3730b8a528b8b33f3f3144a528b4b00")
local plain = "hello hello hello round5 stdlib compression test"
print(compress.gunzip(gz) == plain, compress.unzlib(zl) == plain, compress.inflate(raw) == plain)
print(compress.crc32(plain), compress.adler32(plain))
print(#gz, #zl, #raw)
-- Round trips: empty, small, repetitive, large, incompressible.
print(compress.gunzip(compress.gzip("")) == "", compress.unzlib(compress.zlib("")) == "", compress.inflate(compress.deflate("")) == "")
print(compress.gunzip(compress.gzip("a")) == "a", compress.unzlib(compress.zlib("hi")) == "hi", compress.inflate(compress.deflate("hi")) == "hi")
local big = string.rep("abcdefghij", 50000)
local biggz = compress.gzip(big)
local bigzl = compress.zlib(big)
print(#big == 500000, #biggz < 10000, #bigzl < 10000, compress.gunzip(biggz) == big, compress.unzlib(bigzl) == big)
random.seed(1234)
local rnd = random.bytes(70000)
local rgz = compress.gzip(rnd)
print(compress.gunzip(rgz) == rnd, compress.unzlib(compress.zlib(rnd)) == rnd)
print(compress.crc32("123456789"), compress.adler32("Wikipedia"))
-- Deterministic gzip output.
print(compress.gzip("same input") == compress.gzip("same input"))
-- Corrupt input errors.
local cases = {
  function() return compress.gunzip("not gzip") end,
  function() return compress.gunzip("") end,
  function() return compress.gunzip(string.sub(gz, 1, 20)) end,
  function() return compress.unzlib("bad") end,
  function() return compress.inflate("garbage") end,
}
for i = 1, 5 do
  local ok, err = pcall(cases[i])
  print(i, ok, string.starts_with(err, "compress."))
end
-- Corrupt the first CRC32 byte of a valid gzip stream.
local corrupted = string.sub(gz, 1, #gz - 8) .. string.char(0) .. string.sub(gz, #gz - 6)
local okc, errc = pcall(function() return compress.gunzip(corrupted) end)
print(okc, string.contains(errc, "CRC32"))
local okz, errz = pcall(function() return compress.unzlib(zl .. "x") end)
print(okz)
`
	// Note: corrupting the last bytes of gz changes CRC (the trailer starts at #gz-7).
	want := `true	true	true
3413313677.000000	3122074190.000000
58.000000	46.000000	40.000000
true	true	true
true	true	true
true	true	true	true	true
true	true
3421780262.000000	300286872.000000
true
1.000000	false	true
2.000000	false	true
3.000000	false	true
4.000000	false	true
5.000000	false	true
false	true
true`
	r5Expect(t, src, want)
}

func TestRound5Networking(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("loopback networking unavailable: %v", err)
	}
	ln.Close()
	src := `
local srv = net.tcp_listen("127.0.0.1", 0)
print(type(srv))
local addr = net.address(srv)
print(addr.host, addr.port > 0)
local accepted = false
local th = thread.spawn(function()
  local c = net.tcp_accept(srv)
  accepted = true
  local msg = net.recv(c, 1024)
  net.send(c, "echo:" .. msg)
  net.close(c)
end)
local c = net.tcp_connect("127.0.0.1", addr.port)
net.send(c, "ping")
print(net.recv(c, 1024))
local peer = net.peer(c)
print(peer.port == addr.port, net.recv_exact(c, 4) == nil)
net.close(c)
thread.join(th)
print(accepted)
net.close(srv)
net.close(srv)

-- timeouts
local srv2 = net.tcp_listen("127.0.0.1", 0)
local addr2 = net.address(srv2)
local th2 = thread.spawn(function()
  local cc = net.tcp_accept(srv2)
  local got = net.recv(cc, 16)
  net.send(cc, "ok")
  net.close(cc)
end)
local c2 = net.tcp_connect("127.0.0.1", addr2.port)
net.settimeout(c2, 100)
local ok, err = pcall(function() return net.recv(c2, 16) end)
print(ok, err)
net.settimeout(c2, 0)
net.send(c2, "x")
print(net.recv(c2, 16))
net.close(c2)
thread.join(th2)
net.close(srv2)

-- UDP datagrams
local u1 = net.udp_bind("127.0.0.1", 0)
local p1 = net.address(u1).port
local u2 = net.udp_bind("127.0.0.1", 0)
local p2 = net.address(u2).port
print(net.udp_sendto(u2, "127.0.0.1", p1, "hello udp"))
local pkt = net.udp_recvfrom(u1, 1024)
print(pkt.data, pkt.port == p2, pkt.host)
net.close(u1)
net.close(u2)

-- connected UDP
local ub = net.udp_bind("127.0.0.1", 0)
local pb = net.address(ub).port
local uc = net.udp_connect("127.0.0.1", pb)
net.udp_send(uc, "connected")
print(net.udp_recv(ub, 1024))
net.close(ub)
net.close(uc)

-- minimal HTTP/1.1 client: chunked GET and POST
local hsrv = net.tcp_listen("127.0.0.1", 0)
local hport = net.address(hsrv).port
local hth = thread.spawn(function()
  local hc = net.tcp_accept(hsrv)
  local req = net.recv(hc, 4096)
  net.send(hc, "HTTP/1.1 200 OK\r\nContent-Type: text/plain\r\nTransfer-Encoding: chunked\r\nConnection: close\r\n\r\n5\r\nhello\r\n6\r\n world\r\n0\r\n\r\n")
  net.close(hc)
  local hc2 = net.tcp_accept(hsrv)
  local req2 = net.recv(hc2, 4096)
  net.send(hc2, "HTTP/1.1 201 Created\r\nContent-Type: text/plain\r\nContent-Length: 6\r\nConnection: close\r\n\r\nposted")
  net.close(hc2)
end)
local base = "http://127.0.0.1:" .. string.format("%d", hport)
local res = http.get(base .. "/hello")
print(res.status, res.body, res.headers["content-type"], res.headers["transfer-encoding"])
local res2 = http.post(base .. "/submit", "payload", "application/json")
print(res2.status, res2.body)
thread.join(hth)
net.close(hsrv)
print(net.resolve("127.0.0.1"))
print(net.resolve("localhost") ~= nil)
local okh, errh = pcall(function() return http.get("https://example.com") end)
print(okh, errh)
local okc, errc = pcall(function() return net.tcp_connect("127.0.0.1", 1) end)
print(okc, string.starts_with(errc, "net: tcp_connect failed"))
local okbad, errbad = pcall(function() return http.get("ftp://example.com") end)
print(okbad, errbad)
local closed = net.tcp_listen("127.0.0.1", 0)
net.close(closed)
local okcl, errcl = pcall(function() return net.tcp_accept(closed) end)
print(okcl, errcl)
`
	out, errb, err := r5RunSrc(t, src, "", nil)
	if err != nil {
		t.Fatalf("network program failed: %v\nstderr:\n%s\nstdout:\n%s", err, errb, out)
	}
	want := `socket
127.0.0.1	true
echo:ping
true	true
true
false	net.recv: timeout
ok
9.000000
hello udp	true	127.0.0.1
connected
200.000000	hello world	text/plain	chunked
201.000000	posted
127.0.0.1
true
false	http: https is not supported (no TLS support)
false	true
false	http: URL must start with http://
false	net.tcp_accept: socket is closed`
	if out != want {
		t.Fatalf("network output mismatch:\n--- want ---\n%s\n--- got ---\n%s", want, out)
	}
}

func TestRound5RandomDateLog(t *testing.T) {
	src := `
random.seed(42)
local a = random.int(1, 100)
local b = random.int(1, 100)
local f = random.float()
local f2 = random.float(10, 20)
random.seed(42)
print(a == random.int(1, 100), b == random.int(1, 100), f == random.float(), f2 == random.float(10, 20))
print(a, b)
print(f >= 0.0, f < 1.0, f2 >= 10.0, f2 < 20.0)
print(a ~= b, random.int(5, 5), random.range(1, 3) >= 1)
random.seed(7)
local arr = {1, 2, 3, 4, 5, 6}
random.shuffle(arr)
local sum = 0
for i = 1, #arr do sum = sum + arr[i] end
print(#arr, sum, random.choice({"only"}))
random.seed(9)
print(random.bytes(0) == "", #random.bytes(8) == 8, string.len(random.bytes(16)) == 16)
print(random.next() >= 0)
local okr, errr = pcall(function() return random.int(5, 1) end)
print(okr, errr)
local okc, errc = pcall(function() return random.choice({}) end)
print(okc, errc)

-- date / time
print(date.iso8601(0), date.iso8601(1709210096))
print(date.parse("1970-01-01T00:00:00Z"), date.parse("2024-02-29T12:34:56Z"))
print(date.parse("2024-02-29T14:34:56+02:00"))
print(date.parse("2024-02-29 12:34:56.123Z"))
print(date.utc("%Y-%m-%d %H:%M:%S", 86400), date.utc("%A", 0), date.utc("%j %w", 0))
print(date.parts(1709210096, true).year, date.parts(1709210096, true).month, date.parts(1709210096, true).day)
print(date.parts(1709210096, true).hour, date.parts(1709210096, true).min, date.parts(1709210096, true).sec)
print(date.parts(0, true).wday, date.parts(0, true).yday)
print(date.from_parts({year = 2024, month = 2, day = 29, hour = 12, min = 34, sec = 56}, true))
print(date.from_parts({year = 1970, month = 1, day = 1}, true))
local lp = date.parts(0, false)
print(date.from_parts(lp, false) == 0)
print(os.date("!%Y-%m-%d", 0), os.date("!%H:%M", 3661))
print(os.difftime(10, 4))
print(date.now() > 1600000000, date.millis() > 1600000000000)
local okd, errd = pcall(function() return date.parse("not a date") end)
print(okd, errd)
local okd2, errd2 = pcall(function() return date.from_parts({year = 2024}) end)
print(okd2, errd2)
local okd3, errd3 = pcall(function() return date.from_parts({year = 2024, month = 13, day = 1}, true) end)
print(okd3, errd3)

-- log
log.set_level("debug")
log.set_timestamp(false)
log.debug("dbg", 1, 2.5, true, nil)
log.info("info", "msg")
log.warn("warn", 3)
log.error("err", "x")
log.set_level("warn")
log.info("hidden")
log.set_level("off")
log.error("also hidden")
log.set_level("info")
print("level", log.get_level())
log.log("info", "via-log", 7)
local ldir = fs.temp_dir("lulog_")
local lpath = fs.join(ldir, "app.log")
log.set_sink(lpath)
log.info("to file", "one")
log.warn("warn file", 2)
log.close_sink()
local content = io.readfile(lpath)
print(string.format("%q", content))
log.set_sink(nil)
log.info("back to stderr")
fs.remove(ldir)
local okl, errl = pcall(function() return log.set_level("loud") end)
print(okl, errl)
`
	out, errb, err := r5RunSrc(t, src, "", nil)
	if err != nil {
		t.Fatalf("program failed: %v\nstderr:\n%s\nstdout:\n%s", err, errb, out)
	}
	// stdout must end with "back to stderr" (stderr content is checked separately below)
	if !strings.Contains(out, `"[INFO] to file one\n[WARN] warn file 2\n"`) {
		t.Fatalf("log file content mismatch:\nstdout:\n%s\nstderr:\n%s", out, errb)
	}
	for _, want := range []string{
		"true	true	true	true",
		"true	5.000000	true",
		"6.000000	21.000000	only",
		"true	true	true",
		"true",
		"false	random.int: empty range (lo > hi)",
		"false	random.choice: empty table",
		"1970-01-01T00:00:00Z	2024-02-29T12:34:56Z",
		"0.000000	1709210096.000000",
		"1709210096.000000",
		"1709210096.000000",
		"1970-01-02 00:00:00	Thursday	001 4",
		"2024.000000	2.000000	29.000000",
		"12.000000	34.000000	56.000000",
		"5.000000	1.000000",
		"1709210096.000000\n0.000000\ntrue\n1970-01-01	01:01",
		"6.000000",
		"true	true",
		"false	date.parse: invalid ISO 8601 date (expected YYYY-MM-DD)",
		"false	date.from_parts: missing field 'month'",
		"false	date.from_parts: invalid month or day",
		"level	info",
		"false	log.set_level: expected debug/info/warn/error/off or 0..4",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("stdout missing %q:\n%s\nstderr:\n%s", want, out, errb)
		}
	}
	// Default level is info, so debug/info lines before set_level("debug") are
	// filtered; after set_level("debug") all four levels go to stderr.
	for _, want := range []string{
		"[DEBUG] dbg 1 2.5 true nil",
		"[INFO] info msg",
		"[WARN] warn 3",
		"[ERROR] err x",
		"[INFO] via-log 7",
		"[INFO] back to stderr",
	} {
		if !strings.Contains(errb, want) {
			t.Fatalf("stderr missing %q:\n%s", want, errb)
		}
	}
	if strings.Contains(errb, "hidden") {
		t.Fatalf("filtered log lines were emitted:\n%s", errb)
	}
}

func TestRound5TestFramework(t *testing.T) {
	src := `
local hooks = {}
test.setup(function() table.insert(hooks, "setup") end)
test.teardown(function() table.insert(hooks, "teardown") end)
local shared = 0
test.describe("suite", function()
  test.before(function() shared = shared + 1; table.insert(hooks, "before1") end)
  test.after(function() table.insert(hooks, "after1") end)
  test.it("passes", function()
    test.expect(1 + 1).to_be(2)
    test.expect("hello").to_equal("hello")
    test.expect("hello world").to_contain("world")
    test.expect({1, 2, 3}).to_contain(2)
    test.expect(0.1 + 0.2).to_be_close(0.3)
    test.expect(true).to_be_truthy()
    test.expect(0).to_be_truthy()
    test.expect(false).to_be_falsy()
    test.expect(nil).to_be_nil()
    test.ok(shared >= 1)
    test.eq(2 * 3, 6)
    test.neq(1, 2)
    test.raises(function() error("boom") end, "boom")
  end)
  test.it("fails an assertion", function()
    test.expect(1).to_be(2)
  end)
  test.describe("nested", function()
    test.before(function() table.insert(hooks, "before2") end)
    test.it("runs nested hooks", function()
      test.expect(shared).to_be(3)
    end)
  end)
end)
test.describe("hooks", function()
  test.after(function() error("after hook exploded") end)
  test.it("reports after-hook failure", function()
    test.expect(true).to_be_truthy()
  end)
end)
test.test("flat", function()
  test.expect("abc").not_to_be("abd")
end)
local res = test.run()
print("summary", res.passed, res.failed, res.total, #res.failures)
print("hooks", table.concat(hooks, ","))
print("failure1", res.failures[1].name)
print("failure2", res.failures[2].name)
local b = test.benchmark("noop", function(i) local x = i + 1 end, 2000)
print("bench", b.name, b.iterations, type(b.seconds), b.seconds >= 0.0, b.ms >= 0.0)
-- passing run after reset
test.reset()
test.it("only", function() test.expect("x").to_be("x") end)
local res2 = test.run()
print("reset", res2.passed, res2.failed, res2.total)
`
	out, errb, err := r5RunSrc(t, src, "", nil)
	if err != nil {
		t.Fatalf("test framework program failed: %v\nstderr:\n%s\nstdout:\n%s", err, errb, out)
	}
	must := []string{
		"PASS suite > passes",
		"FAIL suite > fails an assertion",
		`"expected 1 to be 2"`,
		"PASS suite > nested > runs nested hooks",
		"FAIL hooks > reports after-hook failure",
		`"after hook exploded"`,
		"PASS flat",
		"test: 3 passed, 2 failed, 5 total",
		"summary	3.000000	2.000000	5.000000	2.000000",
		"hooks	setup,before1,after1,before1,after1,before1,before2,after1,teardown",
		"failure1	suite > fails an assertion",
		"failure2	hooks > reports after-hook failure",
		"bench	noop	2000.000000	number	true	true",
		"PASS only",
		"test: 1 passed, 0 failed, 1 total",
		"reset	1.000000	0.000000	1.000000",
	}
	for _, m := range must {
		if !strings.Contains(out, m) {
			t.Fatalf("output missing %q:\n%s", m, out)
		}
	}
	if !strings.Contains(out, "benchmark noop: 2000 iterations in ") {
		t.Fatalf("benchmark line missing:\n%s", out)
	}
}

func TestRound5Filesystem(t *testing.T) {
	src := `
local base = fs.temp_dir("lutest_")
print(type(base), fs.is_dir(base), fs.exists(base))
local root = fs.join(base, "tree")
print(fs.makedirs(fs.join(root, "a", "b")))
print(fs.is_dir(fs.join(root, "a", "b")))
print(fs.mkdir(fs.join(root, "c")), fs.mkdir(fs.join(root, "c")))
print(fs.atomic_write(fs.join(root, "f.txt"), "hello"))
print(fs.atomic_write(fs.join(root, "a", "b", "deep.txt"), "deep"))
print(fs.exists(fs.join(root, "f.txt")), fs.is_file(fs.join(root, "f.txt")), fs.size(fs.join(root, "f.txt")))
local list = fs.listdir(root)
print(#list, list[1], list[2], list[3])
local walk = fs.walk(root)
print(#walk, walk[1], walk[3], walk[5])
local dst = fs.join(base, "copy")
print(fs.copy(root, dst))
print(fs.exists(fs.join(dst, "a", "b", "deep.txt")), io.readfile(fs.join(dst, "a", "b", "deep.txt")))
print(fs.copy(fs.join(root, "f.txt"), dst), fs.exists(fs.join(dst, "f.txt")))
print(fs.rename(fs.join(dst, "f.txt"), fs.join(dst, "g.txt")), fs.exists(fs.join(dst, "g.txt")), fs.exists(fs.join(dst, "f.txt")))
-- watcher: create, modify, delete
local w = fs.watch(root)
print(#fs.watch_poll(w))
fs.atomic_write(fs.join(root, "new.txt"), "abc")
local ch = fs.watch_poll(w)
print(#ch, ch[1].kind, ch[1].path)
fs.atomic_write(fs.join(root, "new.txt"), "abcdef")
local ch2 = fs.watch_poll(w)
print(#ch2, ch2[1].kind, ch2[1].path)
print(fs.remove(fs.join(root, "new.txt")), fs.exists(fs.join(root, "new.txt")))
local ch3 = fs.watch_poll(w)
print(#ch3, ch3[1].kind, ch3[1].path)
fs.watch_close(w)
local okw, errw = pcall(function() return fs.watch_poll(w) end)
print(okw, errw)
-- temp file
local tf = fs.temp_file("lutf_")
print(fs.is_file(tf), fs.size(tf))
print(fs.atomic_write(tf, "data"), fs.size(tf), io.readfile(tf))
fs.remove(tf)
print(fs.exists(tf))
-- path helpers
print(fs.join("a", "b/", "/c"), fs.join("a", "", "b"), fs.join("/", "x"))
print(fs.basename("/x/y/z.txt"), fs.dirname("/x/y/z.txt"), fs.ext("/x/y/z.tar.gz"))
print(fs.basename("a/"), fs.dirname("a"), fs.ext("noext"), fs.ext(".hidden"), fs.basename("/"), fs.dirname("/a"))
print(string.contains(fs.abspath("."), "/") or string.contains(fs.abspath("."), string.char(92)))
-- remove tree
print(fs.remove(root), fs.exists(root))
print(fs.remove(dst), fs.exists(dst))
print(fs.remove(base), fs.exists(base))
print(fs.remove("/definitely/not/here/xyz"))
print(fs.copy("/definitely/not/here/xyz", base .. "_nope"))
-- symlink (may be unavailable without privileges on Windows)
local tdir = base .. "_t"
fs.makedirs(tdir)
local starget = fs.join(tdir, "target.txt")
fs.atomic_write(starget, "target")
local sl = fs.join(tdir, "link.txt")
if fs.symlink(starget, sl) then
  print("symlink", fs.is_symlink(sl), fs.is_file(sl))
  fs.remove(sl)
  print(fs.exists(sl), fs.exists(starget))
else
  print("symlink unsupported")
end
fs.remove(tdir)
local oke, erre = pcall(function() return fs.walk(base .. "_missing") end)
print(oke, erre)
local oks, errs = pcall(function() return fs.size(base .. "_missing") end)
print(oks, errs)
`
	out, errb, err := r5RunSrc(t, src, "", nil)
	if err != nil {
		t.Fatalf("fs program failed: %v\nstderr:\n%s\nstdout:\n%s", err, errb, out)
	}
	must := []string{
		"string	true	true",
		"true\ntrue",
		"true	false",
		"true\ntrue",
		"true	true	5.000000",
		"3.000000	a	c	f.txt",
		"5.000000	a	a/b/deep.txt	f.txt",
		"true\ntrue	deep",
		"true	true",
		"true	true	false",
		"0.000000",
		"1.000000	created	new.txt",
		"1.000000	modified	new.txt",
		"true	false",
		"1.000000	deleted	new.txt",
		"false	fs.watch_poll: watcher is closed",
		"true	0.000000",
		"true	4.000000	data",
		"false",
		"a/b/c	a/b	/x",
		"z.txt	/x/y	.gz",
		"a	.		",
		"true	false\ntrue	false\ntrue	false",
		"false",
		"false",
		"false	fs.walk: not a directory",
		"false	fs.size: path does not exist",
	}
	for _, m := range must {
		if !strings.Contains(out, m) {
			t.Fatalf("fs output missing %q:\n%s\nstderr:\n%s", m, out, errb)
		}
	}
	if strings.Contains(out, "fs.watch: not a directory") {
		t.Fatalf("unexpected watcher error:\n%s", out)
	}
}

func TestRound5Argparse(t *testing.T) {
	src := `
local p = argparse.new("mytool", "does stuff")
p:flag("-v", "--verbose", "verbose output")
p:option("-o", "--output", "out.txt", "output file")
p:option(nil, "--max-size", nil, "max size")
p:option("-n", nil, "3", "count")
p:positional("input", "input file")
p:positional("extra", "extra arg", false)
print(p:usage())
local r = p:parse({"-v", "--output=res.bin", "--max-size", "10", "-n5", "in.txt", "more"})
print(r.verbose, r.output, r.max_size, r.n, r.input, r.extra)
local r2 = p:parse({"in.txt"})
print(r2.verbose, r2.output, r2.max_size == nil, r2.n, r2.input, r2.extra == nil)
print(p:parse({"--", "-not-an-option"}).input)
print(p:parse({"--output", "spaced.txt", "file"}).output)
local ok, err = pcall(function() return p:parse({"--bogus", "x"}) end)
print(ok, string.contains(err, "unknown option --bogus"), string.contains(err, "Usage: mytool"))
local ok2, err2 = pcall(function() return p:parse({}) end)
print(ok2, string.contains(err2, "missing required argument input"))
local ok3, err3 = pcall(function() return p:parse({"a", "b", "c"}) end)
print(ok3, string.contains(err3, "unexpected argument"))
local ok4, err4 = pcall(function() return p:parse({"--output"}) end)
print(ok4, string.contains(err4, "requires a value"))
local ok5, err5 = pcall(function() return p:parse({"-h"}) end)
print(ok5, string.starts_with(err5, "Usage: mytool"))
local h = p:help()
print(string.contains(h, "-v, --verbose"), string.contains(h, "-o, --output <value>"), string.contains(h, "(default: \"out.txt\")"))
print(string.contains(h, "Arguments:"), string.contains(h, "extra  extra arg (optional)"))
-- default args from os.args(): the harness passes extra CLI args to the program
local q = argparse.new("clidemo")
q:flag("-d", "--debug", "debug mode")
q:option("-o", "--out", "default.out", "output")
q:positional("target", "target")
local cli = q:parse()
print("cli", cli.debug, cli.out, cli.target)
`
	out, errb, err := r5RunSrc(t, src, "", nil, "-d", "--out", "cli.txt", "thing")
	if err != nil {
		t.Fatalf("argparse program failed: %v\nstderr:\n%s\nstdout:\n%s", err, errb, out)
	}
	must := []string{
		"Usage: mytool [options] <input> [extra]",
		"true	res.bin	10	5	in.txt	more",
		"false	out.txt	true	3	in.txt	true",
		"-not-an-option",
		"spaced.txt",
		"false	true	true",
		"false	true",
		"false	true",
		"false	true",
		"false	true",
		"true	true	true",
		"true	true",
		"cli	true	cli.txt	thing",
	}
	for _, m := range must {
		if !strings.Contains(out, m) {
			t.Fatalf("argparse output missing %q:\n%s\nstderr:\n%s", m, out, errb)
		}
	}
}

func TestRound5StdlibCompileErrors(t *testing.T) {
	cases := []struct{ src, want string }{
		{`print(utf8.len())`, "utf8.len expects 1 argument(s), got 0"},
		{`print(utf8.sub("abc"))`, "utf8.sub expects 2..3 arguments, got 1"},
		{`print(utf8.nosuch("a"))`, `unsupported utf8 field "nosuch"`},
		{`print(json.decode())`, "json.decode expects 1 argument(s), got 0"},
		{`print(json.nosuch(1))`, `unsupported json field "nosuch"`},
		{`print(string.match("a"))`, "string.match expects 2..3 arguments, got 1"},
		{`print(string.gsub("a", "b"))`, "string.gsub expects 3..4 arguments, got 2"},
		{`print(compress.gzip())`, "compress.gzip expects 1 argument(s), got 0"},
		{`print(net.close())`, "net.close expects 1 argument(s), got 0"},
		{`print(http.get())`, "http.get expects 1..2 arguments, got 0"},
		{`print(random.int(1))`, "random.int expects 2 argument(s), got 1"},
		{`print(random.bool(1))`, "random.bool expects 0 argument(s), got 1"},
		{`print(date.now(1))`, "date.now expects 0 argument(s), got 1"},
		{`print(log.get_level(1))`, "log.get_level expects 0 argument(s), got 1"},
		{`print(fs.join())`, "fs.join expects at least 1 argument(s), got 0"},
		{`print(fs.nosuch("x"))`, `unsupported fs field "nosuch"`},
		{`print(utf8)`, `builtin "utf8" used as a value`},
	}
	for _, tc := range cases {
		_, err := CompileToC(tc.src)
		if err == nil {
			t.Fatalf("expected compile error for %s", tc.src)
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("error for %s = %q, want %q", tc.src, err.Error(), tc.want)
		}
	}
	// Method syntax on strings works for pattern functions.
	if _, err := CompileToC(`print(("abc"):match("%a+"), ("a-b"):gsub("-", "+"))`); err != nil {
		t.Fatalf("string method pattern syntax failed: %v", err)
	}
}

func TestRound5StdlibRuntimeErrors(t *testing.T) {
	src := `
local function check(fn)
  local ok, err = pcall(fn)
  return ok, type(err) == "string"
end
print(check(function() return utf8.codepoint("é", 5) end))
print(check(function() return utf8.char(0x110000) end))
print(check(function() return json.decode("{") end))
print(check(function() return compress.gunzip("gzip") end))
print(check(function() return string.match("a", "%") end))
print(check(function() return string.gsub("a", "a", "%q") end))
print(check(function() return random.int(2, 1) end))
print(check(function() return random.bytes(-1) end))
print(check(function() return date.parse("bad") end))
print(check(function() return fs.listdir(fs.temp_file("luerr_")) end))
print(check(function() return log.set_level("nope") end))
print(check(function() return http.get("http://") end))
-- pcall still catches errors raised by the new builtins and the program continues
local s = "ok"
print(s, utf8.len("é"))
`
	want := `false	true
false	true
false	true
false	true
false	true
false	true
false	true
false	true
false	true
false	true
false	true
false	true
ok	1.000000`
	r5Expect(t, src, want)
}

// TestRound5StdlibAllEmitTypes checks that every round-5 builtin emits C whose
// type matches the static result type inferred by the resolver. The program is
// compiled to C and syntax-checked with the host C compiler but never run.
func TestRound5StdlibAllEmitTypes(t *testing.T) {
	src := `
local flag = os.time() < 0
if flag then
  local u1 = utf8.len("é"); print(u1 + 1)
  local u2 = utf8.sub("é", 1); print(u2 .. "x")
  local u3 = utf8.codepoint("é"); print(u3 + 1)
  local u4 = utf8.char(65); print(#u4)
  local u5 = utf8.upper("a"); local u6 = utf8.lower("A"); print(u5, u6)
  local u7 = utf8.valid("a"); print(not u7)
  local u8 = utf8.chars("a"); print(#u8)
  local u9 = utf8.codepoints("a"); print(#u9)
  local u10 = utf8.offset("a", 1); print(u10 + 1)
  local u11 = utf8.reverse("a"); local u12 = utf8.normalize("a"); print(u11, u12)
  local s1 = string.match("a", "a"); print(s1 == nil)
  local s2, s3 = string.match("a b", "(%a) (%a)"); print(s2, s3)
  local f1 = string.gmatch("a", "a"); print(f1() == nil)
  local t1 = string.matches("a", "a"); print(#t1)
  local g1, c1 = string.gsub("a", "a", "b"); print(g1, c1)
  local g2 = string.gsub("a", "a", "b"); print(g2)
  local g3 = ("abc"):gsub("a", "x"); print(g3)
  local j1 = json.encode(1); local j2 = json.encode_pretty(1); local j3 = json.decode("{}"); print(j1, j2, j3 == nil)
  local z1 = compress.gzip("a"); local z2 = compress.gunzip(z1); local z3 = compress.zlib("a"); local z4 = compress.unzlib(z3)
  local z5 = compress.deflate("a"); local z6 = compress.inflate(z5); local z7 = compress.crc32("a") + 1; local z8 = compress.adler32("a") + 1
  print(z2, z4, z6, z7, z8)
  local sock = net.tcp_listen("127.0.0.1", 0)
  local addr = net.address(sock); print(addr.port + 1)
  local peer = net.peer(sock); print(peer.port + 1)
  local acc = net.tcp_accept(sock); print(type(acc))
  local con = net.tcp_connect("127.0.0.1", 1); print(type(con))
  local sent = net.send(sock, "x"); print(sent + 1)
  local data = net.recv(sock); print(#data + 1)
  local data2 = net.recv_exact(sock, 2); print(data2 == nil)
  net.settimeout(sock, 10)
  net.close(sock)
  local res = net.resolve("localhost"); print(res == nil)
  local ub = net.udp_bind("127.0.0.1", 0)
  local us = net.udp_sendto(ub, "127.0.0.1", 9, "x"); print(us + 1)
  local pk = net.udp_recvfrom(ub); print(pk.data == nil)
  local uc = net.udp_connect("127.0.0.1", 9); local us2 = net.udp_send(uc, "x"); local ur = net.udp_recv(uc); print(us2 + 1, #ur)
  local h1 = http.get("http://127.0.0.1:9/"); print(h1.status + 1)
  local h2 = http.post("http://127.0.0.1:9/", "b"); print(h2.status + 1)
  local h3 = http.request("GET", "http://127.0.0.1:9/", "b", {["X-A"] = "1"}, 100); print(h3.status + 1)
  random.seed(1)
  local r1 = random.int(1, 2); print(r1 + 1)
  local r2 = random.range(1, 2); print(r2 + 1)
  local r3 = random.float(); local r4 = random.float(2); local r5 = random.float(1, 2); print(r3 + r4 + r5)
  local r6 = random.bool(); print(not r6)
  local r7 = random.choice({1}); print(r7 + 1)
  local r8 = random.shuffle({1}); print(#r8)
  local r9 = random.bytes(2); print(#r9)
  local r10 = random.next(); print(r10 + 1)
  local d1 = date.now(); local d2 = date.millis(); print(d1 + d2)
  local d3 = date.format("%Y"); local d4 = date.utc("%Y"); local d5 = date.iso8601(); print(d3, d4, d5)
  local d6 = date.parts(); print(d6.year + 1)
  local d7 = date.from_parts(d6, false); print(d7 + 1)
  local d8 = date.parse("2020-01-01"); print(d8 + 1)
  local od = os.date("!%Y"); local df = os.difftime(2, 1); print(od, df + 1.0)
  log.set_level("info"); local lv = log.get_level(); print(lv .. "!")
  log.set_timestamp(false); log.set_sink(nil); log.close_sink()
  log.log("info", "x"); log.debug(); log.info("x"); log.warn("x"); log.error("x")
  local fs1 = fs.join("a", "b"); local fs2 = fs.basename(fs1); local fs3 = fs.dirname(fs1); local fs4 = fs.ext(fs1); local fs5 = fs.abspath(".")
  print(fs2, fs3, fs4, #fs5)
  local fe = fs.exists("."); local ff = fs.is_file("."); local fd = fs.is_dir("."); local fl = fs.is_symlink(".")
  print(fe, ff, fd, fl)
  local fsz = fs.size("."); print(fsz + 1)
  local fm = fs.mkdir("x"); local fm2 = fs.makedirs("x"); print(fm, fm2)
  local fr = fs.remove("x"); print(fr)
  local fc = fs.copy("a", "b"); local frn = fs.rename("a", "b"); print(fc, frn)
  local fw = fs.atomic_write("x", "y"); print(fw)
  local fls = fs.listdir("."); print(#fls)
  local fwk = fs.walk("."); print(#fwk)
  local ftf = fs.temp_file(); local ftd = fs.temp_dir(); print(#ftf, #ftd)
  local w = fs.watch("."); local ch = fs.watch_poll(w); fs.watch_close(w); print(#ch)
  local sl = fs.symlink("a", "b"); print(sl)
end
`
	csrc := r5Compile(t, src)
	cc := r5CC(t)
	dir := t.TempDir()
	cpath := filepath.Join(dir, "prog.c")
	if err := os.WriteFile(cpath, []byte(csrc), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(cc, "-fsyntax-only", "-std=gnu11", cpath).CombinedOutput(); err != nil {
		t.Fatalf("generated C for all stdlib builtins failed syntax check: %v\n%s", err, out)
	}
}

// TestRound5GeneratedCShapes checks that the new runtime is embedded and that
// existing namespace behavior is untouched.
func TestRound5GeneratedCShapes(t *testing.T) {
	c, err := CompileToC(`
print(utf8.len("é"))
print(json.encode({1}))
print(compress.gunzip(compress.gzip("x")))
print(random.int(1, 2))
print(fs.join("a", "b"))
print(string.gsub("a", "a", "b"))
`)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"rt_u8_len", "rt_json_encode", "rt_gzip_encode", "rt_gunzip_decode",
		"rt_rand_int", "rt_fs_join", "rt_pat_gsub_ret", "rt_http_request",
		"rt_net_tcp_listen", "rt_date_parse", "rt_log_emit", "rt_fs_watch_poll",
		"LoadLibraryA(\"ws2_32.dll\")", "T_SOCKET", "T_WATCHER",
	} {
		if !strings.Contains(c, want) {
			t.Errorf("generated C missing %q", want)
		}
	}
	// Existing math/string behavior stays intact.
	r5Expect(t, `
print(string.upper("abc"), string.find("hello", "ll"), math.floor(2.9))
print(#"abc", string.sub("hello", 2, 4))
`, "ABC	3.000000	2.000000\n3.000000	ell")
}
