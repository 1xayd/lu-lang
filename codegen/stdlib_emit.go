package codegen

import (
	"fmt"
	"strings"

	"lu/ast"
)

// stdlibRuntime is appended to the embedded C runtime after ffiGenericC.
var stdlibRuntime = stdlibRTCore + stdlibRTPattern + stdlibRTJson + stdlibRTCompress + stdlibRTMisc + stdlibRTNet

// stdlibCallCtx carries the argument-evaluation helpers of emitBuiltinCall.
type stdlibCallCtx struct {
	name     string
	args     []ast.Expr
	eval     func(int) (string, Type, error)
	opt      func(int, string, Type) (string, error)
	packArgs func(int) (string, string, error)
	hasArg   func(int) (bool, string)
	expanded bool
}

// stdlibArity lists the argument counts (lo, hi; hi = -1 means variadic) of
// every round-5 standard library builtin. Method-call sugar includes the
// receiver as the first argument.
var stdlibArity = map[string][2]int{
	"utf8.len": {1, 1}, "utf8.sub": {2, 3}, "utf8.codepoint": {1, 2}, "utf8.char": {0, -1},
	"utf8.upper": {1, 1}, "utf8.lower": {1, 1}, "utf8.valid": {1, 1}, "utf8.chars": {1, 1},
	"utf8.codepoints": {1, 1}, "utf8.offset": {2, 2}, "utf8.reverse": {1, 1}, "utf8.normalize": {1, 2},

	"string.match": {2, 3}, "string.gmatch": {2, 3}, "string.matches": {2, 3}, "string.gsub": {3, 4},

	"json.encode": {1, 1}, "json.encode_pretty": {1, 2}, "json.decode": {1, 1},

	"compress.gzip": {1, 1}, "compress.gunzip": {1, 1}, "compress.zlib": {1, 1}, "compress.unzlib": {1, 1},
	"compress.deflate": {1, 1}, "compress.inflate": {1, 1}, "compress.crc32": {1, 1}, "compress.adler32": {1, 1},

	"net.tcp_listen": {2, 3}, "net.tcp_accept": {1, 1}, "net.tcp_connect": {2, 2},
	"net.send": {2, 2}, "net.recv": {1, 2}, "net.recv_exact": {2, 2}, "net.settimeout": {2, 2}, "net.close": {1, 1},
	"net.address": {1, 1}, "net.peer": {1, 1}, "net.resolve": {1, 1},
	"net.udp_bind": {2, 2}, "net.udp_sendto": {4, 4}, "net.udp_recvfrom": {1, 2}, "net.udp_connect": {2, 2},
	"net.udp_send": {2, 2}, "net.udp_recv": {1, 2},

	"http.get": {1, 2}, "http.post": {2, 4}, "http.request": {2, 5},

	"random.seed": {1, 1}, "random.int": {2, 2}, "random.range": {2, 2}, "random.float": {0, 2},
	"random.bool": {0, 0}, "random.choice": {1, 1}, "random.shuffle": {1, 1}, "random.bytes": {1, 1}, "random.next": {0, 0},

	"date.now": {0, 0}, "date.millis": {0, 0}, "date.format": {1, 2}, "date.utc": {1, 2}, "date.parts": {0, 2},
	"date.from_parts": {1, 2}, "date.iso8601": {0, 1}, "date.parse": {1, 1},
	"os.date": {1, 2}, "os.difftime": {2, 2},

	"log.set_level": {1, 1}, "log.get_level": {0, 0}, "log.set_timestamp": {1, 1}, "log.set_sink": {1, 1},
	"log.close_sink": {0, 0}, "log.log": {1, -1}, "log.debug": {0, -1}, "log.info": {0, -1}, "log.warn": {0, -1}, "log.error": {0, -1},

	"fs.join": {1, -1}, "fs.basename": {1, 1}, "fs.dirname": {1, 1}, "fs.ext": {1, 1}, "fs.abspath": {1, 1},
	"fs.exists": {1, 1}, "fs.is_file": {1, 1}, "fs.is_dir": {1, 1}, "fs.is_symlink": {1, 1}, "fs.size": {1, 1},
	"fs.mkdir": {1, 1}, "fs.makedirs": {1, 1}, "fs.remove": {1, 1}, "fs.copy": {2, 2}, "fs.rename": {2, 2},
	"fs.atomic_write": {2, 2}, "fs.listdir": {1, 1}, "fs.walk": {1, 1}, "fs.temp_file": {0, 1}, "fs.temp_dir": {0, 1},
	"fs.watch": {1, 1}, "fs.watch_poll": {1, 1}, "fs.watch_close": {1, 1}, "fs.symlink": {2, 2},
}

type stdlibArgKind uint8

const (
	stdlibArgAny stdlibArgKind = iota
	stdlibArgString
	stdlibArgInt
	stdlibArgBool
	stdlibArgTable
)

func checkStdlibArgType(name string, i int, kind stdlibArgKind, t Type) error {
	if t.K == KAny || t.K == KUnknown {
		return nil
	}
	switch kind {
	case stdlibArgString:
		if t.K != KString {
			return fmt.Errorf("type error: %s argument %d must be a string, got %s", name, i+1, t)
		}
	case stdlibArgInt:
		// Float values are accepted in integer positions when they hold an
		// exact integral value; the runtime conversion checks integrality.
		if t.K != KInt && t.K != KFloat {
			return fmt.Errorf("type error: %s argument %d must be an integer, got %s", name, i+1, t)
		}
	case stdlibArgBool:
		if t.K != KBool {
			return fmt.Errorf("type error: %s argument %d must be a boolean, got %s", name, i+1, t)
		}
	case stdlibArgTable:
		if t.K != KTable {
			return fmt.Errorf("type error: %s argument %d must be a table, got %s", name, i+1, t)
		}
	}
	return nil
}

// stdlibArgSpecs lists the static argument types coerced by emitStdlibBuiltin.
// Positions not listed (or stdlibArgAny) accept any value and are validated at
// runtime; KAny/KUnknown callers always pass static checks.
var stdlibArgSpecs = map[string][]stdlibArgKind{
	"utf8.len":        {stdlibArgString},
	"utf8.sub":        {stdlibArgString, stdlibArgInt, stdlibArgInt},
	"utf8.codepoint":  {stdlibArgString, stdlibArgInt},
	"utf8.upper":      {stdlibArgString},
	"utf8.lower":      {stdlibArgString},
	"utf8.valid":      {stdlibArgString},
	"utf8.chars":      {stdlibArgString},
	"utf8.codepoints": {stdlibArgString},
	"utf8.offset":     {stdlibArgString, stdlibArgInt},
	"utf8.reverse":    {stdlibArgString},
	"utf8.normalize":  {stdlibArgString, stdlibArgString},

	"string.match":   {stdlibArgString, stdlibArgString, stdlibArgInt},
	"string.gmatch":  {stdlibArgString, stdlibArgString, stdlibArgInt},
	"string.matches": {stdlibArgString, stdlibArgString, stdlibArgInt},
	"string.gsub":    {stdlibArgString, stdlibArgString, stdlibArgAny, stdlibArgInt},

	"json.encode":        {stdlibArgAny},
	"json.encode_pretty": {stdlibArgAny, stdlibArgInt},
	"json.decode":        {stdlibArgString},

	"compress.gzip":    {stdlibArgString},
	"compress.gunzip":  {stdlibArgString},
	"compress.zlib":    {stdlibArgString},
	"compress.unzlib":  {stdlibArgString},
	"compress.deflate": {stdlibArgString},
	"compress.inflate": {stdlibArgString},
	"compress.crc32":   {stdlibArgString},
	"compress.adler32": {stdlibArgString},

	"net.tcp_listen":   {stdlibArgAny, stdlibArgAny, stdlibArgInt},
	"net.recv":         {stdlibArgAny, stdlibArgInt},
	"net.recv_exact":   {stdlibArgAny, stdlibArgInt},
	"net.settimeout":   {stdlibArgAny, stdlibArgInt},
	"net.udp_recvfrom": {stdlibArgAny, stdlibArgInt},
	"net.udp_recv":     {stdlibArgAny, stdlibArgInt},

	"random.seed":  {stdlibArgInt},
	"random.int":   {stdlibArgInt, stdlibArgInt},
	"random.range": {stdlibArgInt, stdlibArgInt},
	"random.bytes": {stdlibArgInt},

	"date.format":     {stdlibArgString, stdlibArgInt},
	"date.utc":        {stdlibArgString, stdlibArgInt},
	"os.date":         {stdlibArgString, stdlibArgInt},
	"date.parts":      {stdlibArgInt, stdlibArgBool},
	"date.from_parts": {stdlibArgTable, stdlibArgBool},
	"date.iso8601":    {stdlibArgInt},
	"date.parse":      {stdlibArgString},

	"fs.basename":   {stdlibArgString},
	"fs.dirname":    {stdlibArgString},
	"fs.ext":        {stdlibArgString},
	"fs.abspath":    {stdlibArgString},
	"fs.exists":     {stdlibArgString},
	"fs.is_file":    {stdlibArgString},
	"fs.is_dir":     {stdlibArgString},
	"fs.is_symlink": {stdlibArgString},
	"fs.mkdir":      {stdlibArgString},
	"fs.size":       {stdlibArgString},
}

func validateStdlibArgs(name string, ts []Type, args []ast.Expr, expandable, method bool) (error, bool) {
	lim, ok := stdlibArity[name]
	if !ok {
		return nil, false
	}
	_ = args
	_ = method
	n := len(ts)
	lo, hi := lim[0], lim[1]
	checkTypes := func(limit int) error {
		spec, ok := stdlibArgSpecs[name]
		if !ok {
			return nil
		}
		if limit > len(ts) {
			limit = len(ts)
		}
		if limit > len(spec) {
			limit = len(spec)
		}
		for i := 0; i < limit; i++ {
			if spec[i] == stdlibArgAny {
				continue
			}
			if err := checkStdlibArgType(name, i, spec[i], ts[i]); err != nil {
				return err
			}
		}
		return nil
	}
	if expandable && n > 0 {
		if hi >= 0 && n-1 > hi {
			return fmt.Errorf("type error: %s expects at most %d argument(s), got %d", name, hi, n-1), true
		}
		// The final argument expands to an unknown number of values; only the
		// fixed prefix can be type-checked statically.
		if err := checkTypes(n - 1); err != nil {
			return err, true
		}
		return nil, true
	}
	if n < lo || (hi >= 0 && n > hi) {
		if lo == hi {
			return fmt.Errorf("type error: %s expects %d argument(s), got %d", name, lo, n), true
		}
		if hi < 0 {
			return fmt.Errorf("type error: %s expects at least %d argument(s), got %d", name, lo, n), true
		}
		return fmt.Errorf("type error: %s expects %d..%d arguments, got %d", name, lo, hi, n), true
	}
	if err := checkTypes(n); err != nil {
		return err, true
	}
	return nil, true
}

// stdlibBuiltinReturn returns the static result type of a round-5 builtin.
func stdlibBuiltinReturn(name string) (Type, bool) {
	switch name {
	case "utf8.len", "utf8.codepoint", "utf8.offset",
		"compress.crc32", "compress.adler32",
		"net.send", "net.udp_sendto", "net.udp_send",
		"random.int", "random.range", "random.next",
		"date.now", "date.millis", "date.from_parts", "date.parse",
		"fs.size":
		return Type{K: KInt}, true
	case "utf8.sub", "utf8.char", "utf8.upper", "utf8.lower", "utf8.reverse", "utf8.normalize",
		"string.gsub",
		"json.encode", "json.encode_pretty",
		"compress.gzip", "compress.gunzip", "compress.zlib", "compress.unzlib", "compress.deflate", "compress.inflate",
		"net.recv", "net.udp_recv",
		"random.bytes",
		"date.format", "date.utc", "date.iso8601", "os.date",
		"log.get_level",
		"fs.join", "fs.basename", "fs.dirname", "fs.ext", "fs.abspath", "fs.temp_file", "fs.temp_dir":
		return Type{K: KString}, true
	case "utf8.valid",
		"random.bool",
		"fs.exists", "fs.is_file", "fs.is_dir", "fs.is_symlink", "fs.mkdir", "fs.makedirs",
		"fs.remove", "fs.copy", "fs.rename", "fs.atomic_write", "fs.symlink":
		return Type{K: KBool}, true
	case "utf8.chars", "utf8.codepoints", "string.matches",
		"http.get", "http.post", "http.request",
		"random.shuffle", "date.parts",
		"fs.listdir", "fs.walk", "fs.watch_poll":
		return Type{K: KTable}, true
	case "random.float", "os.difftime":
		return Type{K: KFloat}, true
	case "net.settimeout", "net.close",
		"random.seed", "fs.watch_close",
		"log.set_level", "log.set_timestamp", "log.set_sink", "log.close_sink",
		"log.log", "log.debug", "log.info", "log.warn", "log.error":
		return Type{K: KNil}, true
	case "string.match", "string.gmatch", "json.decode",
		"net.tcp_listen", "net.tcp_accept", "net.tcp_connect", "net.recv_exact",
		"net.address", "net.peer", "net.resolve", "net.udp_bind", "net.udp_connect", "net.udp_recvfrom",
		"random.choice", "fs.watch":
		return Type{K: KAny}, true
	}
	return Type{}, false
}

func (g *cgen) emitStdlibBuiltin(c stdlibCallCtx) (string, Type, bool, error) {
	name := c.name
	if _, ok := stdlibArity[name]; !ok {
		return "", Type{}, false, nil
	}
	fail := func(err error) (string, Type, bool, error) { return "", Type{}, true, err }

	str := func(i int) (string, error) {
		v, t, err := c.eval(i)
		if err != nil {
			return "", err
		}
		return g.coerce(v, t, Type{K: KString}), nil
	}
	any := func(i int) (string, error) {
		v, t, err := c.eval(i)
		if err != nil {
			return "", err
		}
		return g.coerce(v, t, Type{K: KAny}), nil
	}
	integer := func(i int) (string, error) {
		v, t, err := c.eval(i)
		if err != nil {
			return "", err
		}
		return g.coerce(v, t, Type{K: KInt}), nil
	}
	oany := func(i int) (string, error) {
		return c.opt(i, "rt_nil()", Type{K: KAny})
	}
	ostr := func(i int, def string) (string, error) {
		return c.opt(i, def, Type{K: KString})
	}
	oint := func(i int, def string) (string, error) {
		return c.opt(i, def, Type{K: KInt})
	}
	obool := func(i int, def string) (string, error) {
		return c.opt(i, def, Type{K: KBool})
	}
	nilRet := func() (string, Type, bool, error) { return "rt_nil()", Type{K: KNil}, true, nil }
	retInt := func(fn string, args ...string) (string, Type, bool, error) {
		res := g.newTemp("int64_t")
		g.line("%s = %s(%s);", res, fn, strings.Join(args, ", "))
		return res, Type{K: KInt}, true, nil
	}
	retStr := func(fn string, args ...string) (string, Type, bool, error) {
		res := g.newTemp("Str*")
		g.line("%s = %s(%s);", res, fn, strings.Join(args, ", "))
		return res, Type{K: KString}, true, nil
	}
	retVal := func(fn string, args ...string) (string, Type, bool, error) {
		res := g.newTemp("Val")
		g.line("%s = %s(%s);", res, fn, strings.Join(args, ", "))
		return res, Type{K: KAny}, true, nil
	}
	retAs := func(typ Type, unbox, fn string, args ...string) (string, Type, bool, error) {
		v := g.newTemp("Val")
		g.line("%s = %s(%s);", v, fn, strings.Join(args, ", "))
		if typ.K == KAny {
			return v, typ, true, nil
		}
		out := g.newTemp(cType(typ))
		g.line("%s = %s(%s);", out, unbox, v)
		return out, typ, true, nil
	}
	retAsInt := func(fn string, args ...string) (string, Type, bool, error) {
		return retAs(Type{K: KInt}, "rt_unbox_i", fn, args...)
	}
	retAsStr := func(fn string, args ...string) (string, Type, bool, error) {
		return retAs(Type{K: KString}, "rt_unbox_s", fn, args...)
	}
	retAsBool := func(fn string, args ...string) (string, Type, bool, error) {
		return retAs(Type{K: KBool}, "rt_unbox_b", fn, args...)
	}
	retAsTbl := func(fn string, args ...string) (string, Type, bool, error) {
		return retAs(Type{K: KTable}, "rt_unbox_t", fn, args...)
	}
	retAsFloat := func(fn string, args ...string) (string, Type, bool, error) {
		return retAs(Type{K: KFloat}, "rt_unbox_f", fn, args...)
	}

	switch name {
	/* ---------------- utf8 ---------------- */
	case "utf8.len":
		s, err := str(0)
		if err != nil {
			return fail(err)
		}
		return retInt("rt_u8_len", s)
	case "utf8.sub":
		s, err := str(0)
		if err != nil {
			return fail(err)
		}
		i, err := integer(1)
		if err != nil {
			return fail(err)
		}
		j, err := oint(2, "0")
		if err != nil {
			return fail(err)
		}
		hasJ := "1"
		if has, cond := c.hasArg(2); !has {
			if cond != "" {
				hasJ = "(" + cond + " ? 1 : 0)"
			} else {
				hasJ = "0"
			}
		}
		return retAsStr("rt_u8_sub", s, i, j, hasJ)
	case "utf8.codepoint":
		s, err := str(0)
		if err != nil {
			return fail(err)
		}
		i, err := oint(1, "1")
		if err != nil {
			return fail(err)
		}
		return retAsInt("rt_u8_codepoint", s, i)
	case "utf8.char":
		arr, cnt, err := c.packArgs(0)
		if err != nil {
			return fail(err)
		}
		return retAsStr("rt_u8_char", cnt, arr)
	case "utf8.upper", "utf8.lower":
		s, err := str(0)
		if err != nil {
			return fail(err)
		}
		up := "1"
		if name == "utf8.lower" {
			up = "0"
		}
		return retStr("rt_u8_case", s, up)
	case "utf8.valid":
		s, err := str(0)
		if err != nil {
			return fail(err)
		}
		return retAsBool("rt_u8_valid", s)
	case "utf8.chars":
		s, err := str(0)
		if err != nil {
			return fail(err)
		}
		return retAsTbl("rt_u8_chars", s)
	case "utf8.codepoints":
		s, err := str(0)
		if err != nil {
			return fail(err)
		}
		return retAsTbl("rt_u8_codepoints", s)
	case "utf8.offset":
		s, err := str(0)
		if err != nil {
			return fail(err)
		}
		n, err := integer(1)
		if err != nil {
			return fail(err)
		}
		return retAsInt("rt_u8_offset", s, n)
	case "utf8.reverse":
		s, err := str(0)
		if err != nil {
			return fail(err)
		}
		return retStr("rt_u8_reverse", s)
	case "utf8.normalize":
		s, err := str(0)
		if err != nil {
			return fail(err)
		}
		form, err := ostr(1, `rt_str_lit("NFC", 3)`)
		if err != nil {
			return fail(err)
		}
		return retStr("rt_u8_normalize", s, form)

	/* ---------------- string patterns ---------------- */
	case "string.match":
		s, err := str(0)
		if err != nil {
			return fail(err)
		}
		pat, err := str(1)
		if err != nil {
			return fail(err)
		}
		init, err := oint(2, "1")
		if err != nil {
			return fail(err)
		}
		return retVal("rt_pat_match_val", s, pat, init)
	case "string.gmatch":
		s, err := str(0)
		if err != nil {
			return fail(err)
		}
		pat, err := str(1)
		if err != nil {
			return fail(err)
		}
		init, err := oint(2, "1")
		if err != nil {
			return fail(err)
		}
		return retVal("rt_pat_gmatch", s, pat, init)
	case "string.matches":
		s, err := str(0)
		if err != nil {
			return fail(err)
		}
		pat, err := str(1)
		if err != nil {
			return fail(err)
		}
		init, err := oint(2, "1")
		if err != nil {
			return fail(err)
		}
		return retAsTbl("rt_pat_matches", s, pat, init)
	case "string.gsub":
		src, err := str(0)
		if err != nil {
			return fail(err)
		}
		pat, err := str(1)
		if err != nil {
			return fail(err)
		}
		repl, err := any(2)
		if err != nil {
			return fail(err)
		}
		maxn, err := oint(3, "INT64_MAX")
		if err != nil {
			return fail(err)
		}
		ret := g.newTemp("Ret")
		g.line("%s = rt_pat_gsub_ret(%s, %s, %s, %s, 1);", ret, src, pat, repl, maxn)
		v := g.newTemp("Val")
		g.line("%s = rt_ret_first(&%s);", v, ret)
		out := g.newTemp("Str*")
		g.line("%s = rt_unbox_s(%s);", out, v)
		return out, Type{K: KString}, true, nil

	/* ---------------- json ---------------- */
	case "json.encode", "json.encode_pretty":
		v, err := any(0)
		if err != nil {
			return fail(err)
		}
		pretty := "0"
		indent := "0"
		if name == "json.encode_pretty" {
			pretty = "1"
			ind, err := oint(1, "2")
			if err != nil {
				return fail(err)
			}
			indent = ind
		}
		return retAsStr("rt_json_encode", v, pretty, indent)
	case "json.decode":
		s, err := str(0)
		if err != nil {
			return fail(err)
		}
		return retVal("rt_json_decode", s)

	/* ---------------- compression ---------------- */
	case "compress.gzip", "compress.gunzip", "compress.zlib", "compress.unzlib", "compress.deflate", "compress.inflate":
		s, err := str(0)
		if err != nil {
			return fail(err)
		}
		fn := map[string]string{
			"compress.gzip": "rt_gzip_encode", "compress.gunzip": "rt_gunzip_decode",
			"compress.zlib": "rt_zlib_encode", "compress.unzlib": "rt_unzlib_decode",
			"compress.deflate": "rt_deflate_str", "compress.inflate": "rt_inflate_str",
		}[name]
		return retStr(fn, s)
	case "compress.crc32", "compress.adler32":
		s, err := str(0)
		if err != nil {
			return fail(err)
		}
		res := g.newTemp("int64_t")
		if name == "compress.crc32" {
			g.line("%s = (int64_t)rt_crc32_update(0, %s->data, (size_t)%s->len);", res, s, s)
		} else {
			g.line("%s = (int64_t)rt_adler32_update(1, %s->data, (size_t)%s->len);", res, s, s)
		}
		return res, Type{K: KInt}, true, nil

	/* ---------------- net ---------------- */
	case "net.tcp_listen":
		host, err := any(0)
		if err != nil {
			return fail(err)
		}
		port, err := any(1)
		if err != nil {
			return fail(err)
		}
		backlog, err := oint(2, "16")
		if err != nil {
			return fail(err)
		}
		return retVal("rt_net_tcp_listen", host, port, backlog)
	case "net.tcp_accept":
		sv, err := any(0)
		if err != nil {
			return fail(err)
		}
		return retVal("rt_net_tcp_accept", sv)
	case "net.tcp_connect":
		host, err := any(0)
		if err != nil {
			return fail(err)
		}
		port, err := any(1)
		if err != nil {
			return fail(err)
		}
		return retVal("rt_net_tcp_connect", host, port)
	case "net.send", "net.udp_send":
		sv, err := any(0)
		if err != nil {
			return fail(err)
		}
		data, err := any(1)
		if err != nil {
			return fail(err)
		}
		return retAsInt("rt_net_send", sv, data)
	case "net.recv", "net.udp_recv":
		sv, err := any(0)
		if err != nil {
			return fail(err)
		}
		maxlen, err := oint(1, "4096")
		if err != nil {
			return fail(err)
		}
		return retAsStr("rt_net_recv", sv, maxlen)
	case "net.recv_exact":
		sv, err := any(0)
		if err != nil {
			return fail(err)
		}
		n, err := integer(1)
		if err != nil {
			return fail(err)
		}
		return retVal("rt_net_recv_exact", sv, n)
	case "net.settimeout":
		sv, err := any(0)
		if err != nil {
			return fail(err)
		}
		ms, err := integer(1)
		if err != nil {
			return fail(err)
		}
		g.line("rt_net_settimeout(%s, %s);", sv, ms)
		return nilRet()
	case "net.close":
		sv, err := any(0)
		if err != nil {
			return fail(err)
		}
		g.line("rt_net_close(%s);", sv)
		return nilRet()
	case "net.address", "net.peer":
		sv, err := any(0)
		if err != nil {
			return fail(err)
		}
		peer := "0"
		if name == "net.peer" {
			peer = "1"
		}
		return retVal("rt_net_address", sv, peer)
	case "net.resolve":
		host, err := any(0)
		if err != nil {
			return fail(err)
		}
		return retVal("rt_net_resolve", host)
	case "net.udp_bind":
		host, err := any(0)
		if err != nil {
			return fail(err)
		}
		port, err := any(1)
		if err != nil {
			return fail(err)
		}
		return retVal("rt_net_udp_bind", host, port)
	case "net.udp_connect":
		host, err := any(0)
		if err != nil {
			return fail(err)
		}
		port, err := any(1)
		if err != nil {
			return fail(err)
		}
		return retVal("rt_net_udp_connect", host, port)
	case "net.udp_sendto":
		sv, err := any(0)
		if err != nil {
			return fail(err)
		}
		host, err := any(1)
		if err != nil {
			return fail(err)
		}
		port, err := any(2)
		if err != nil {
			return fail(err)
		}
		data, err := any(3)
		if err != nil {
			return fail(err)
		}
		return retAsInt("rt_net_udp_sendto", sv, host, port, data)
	case "net.udp_recvfrom":
		sv, err := any(0)
		if err != nil {
			return fail(err)
		}
		maxlen, err := oint(1, "4096")
		if err != nil {
			return fail(err)
		}
		return retVal("rt_net_udp_recvfrom", sv, maxlen)

	/* ---------------- http ---------------- */
	case "http.get":
		url, err := any(0)
		if err != nil {
			return fail(err)
		}
		timeout, err := oany(1)
		if err != nil {
			return fail(err)
		}
		return retAsTbl("rt_http_get", url, timeout)
	case "http.post":
		url, err := any(0)
		if err != nil {
			return fail(err)
		}
		body, err := any(1)
		if err != nil {
			return fail(err)
		}
		ctype, err := oany(2)
		if err != nil {
			return fail(err)
		}
		timeout, err := oany(3)
		if err != nil {
			return fail(err)
		}
		return retAsTbl("rt_http_post", url, body, ctype, timeout)
	case "http.request":
		method, err := any(0)
		if err != nil {
			return fail(err)
		}
		url, err := any(1)
		if err != nil {
			return fail(err)
		}
		body, err := oany(2)
		if err != nil {
			return fail(err)
		}
		headers, err := oany(3)
		if err != nil {
			return fail(err)
		}
		timeout, err := oany(4)
		if err != nil {
			return fail(err)
		}
		return retAsTbl("rt_http_request", method, url, body, headers, timeout)

	/* ---------------- random ---------------- */
	case "random.seed":
		n, err := integer(0)
		if err != nil {
			return fail(err)
		}
		g.line("rt_rand_seed((uint64_t)%s);", n)
		return nilRet()
	case "random.int", "random.range":
		lo, err := integer(0)
		if err != nil {
			return fail(err)
		}
		hi, err := integer(1)
		if err != nil {
			return fail(err)
		}
		return retAsInt("rt_rand_int", lo, hi)
	case "random.float":
		a, err := oany(0)
		if err != nil {
			return fail(err)
		}
		b, err := oany(1)
		if err != nil {
			return fail(err)
		}
		return retAsFloat("rt_rand_float_opt", a, b)
	case "random.bool":
		res := g.newTemp("bool")
		g.line("%s = (rt_rand_next_raw() & 1ULL) != 0;", res)
		return res, Type{K: KBool}, true, nil
	case "random.next":
		res := g.newTemp("int64_t")
		g.line("%s = (int64_t)(rt_rand_next_raw() >> 1);", res)
		return res, Type{K: KInt}, true, nil
	case "random.choice":
		tv, err := any(0)
		if err != nil {
			return fail(err)
		}
		return retVal("rt_rand_choice", tv)
	case "random.shuffle":
		tv, err := any(0)
		if err != nil {
			return fail(err)
		}
		return retAsTbl("rt_rand_shuffle", tv)
	case "random.bytes":
		n, err := integer(0)
		if err != nil {
			return fail(err)
		}
		return retAsStr("rt_rand_bytes", n)

	/* ---------------- date ---------------- */
	case "date.now":
		return retInt("rt_date_now_s")
	case "date.millis":
		return retInt("rt_date_now_ms")
	case "date.format", "date.utc":
		fmtS, err := str(0)
		if err != nil {
			return fail(err)
		}
		epoch, err := oint(1, "rt_date_now_s()")
		if err != nil {
			return fail(err)
		}
		utc := "0"
		if name == "date.utc" {
			utc = "1"
		}
		return retStr("rt_date_format_impl", fmtS, epoch, utc)
	case "os.date":
		fmtS, err := str(0)
		if err != nil {
			return fail(err)
		}
		epoch, err := oint(1, "rt_date_now_s()")
		if err != nil {
			return fail(err)
		}
		return retStr("rt_os_date", fmtS, epoch)
	case "os.difftime":
		a, err := any(0)
		if err != nil {
			return fail(err)
		}
		b, err := any(1)
		if err != nil {
			return fail(err)
		}
		return retAsFloat("rt_os_difftime", a, b)
	case "date.parts":
		epoch, err := oint(0, "rt_date_now_s()")
		if err != nil {
			return fail(err)
		}
		utc, err := obool(1, "false")
		if err != nil {
			return fail(err)
		}
		return retVal("rt_date_parts", epoch, utc)
	case "date.from_parts":
		tv, err := any(0)
		if err != nil {
			return fail(err)
		}
		utc, err := obool(1, "false")
		if err != nil {
			return fail(err)
		}
		return retInt("rt_date_from_parts", tv, utc)
	case "date.iso8601":
		epoch, err := oint(0, "rt_date_now_s()")
		if err != nil {
			return fail(err)
		}
		return retStr("rt_date_iso8601", epoch)
	case "date.parse":
		s, err := str(0)
		if err != nil {
			return fail(err)
		}
		return retInt("rt_date_parse", s)

	/* ---------------- log ---------------- */
	case "log.set_level":
		v, err := any(0)
		if err != nil {
			return fail(err)
		}
		g.line("rt_log_set_level(%s);", v)
		return nilRet()
	case "log.get_level":
		return retStr("rt_log_get_level")
	case "log.set_timestamp":
		v, err := any(0)
		if err != nil {
			return fail(err)
		}
		g.line("rt_log_timestamp = rt_truthy(%s) ? 1 : 0;", v)
		return nilRet()
	case "log.set_sink":
		v, err := any(0)
		if err != nil {
			return fail(err)
		}
		g.line("rt_log_set_sink(%s);", v)
		return nilRet()
	case "log.close_sink":
		g.line("if (rt_log_file) { fclose(rt_log_file); rt_log_file = NULL; }")
		return nilRet()
	case "log.log":
		lev, err := any(0)
		if err != nil {
			return fail(err)
		}
		arr, cnt, err := c.packArgs(1)
		if err != nil {
			return fail(err)
		}
		g.line("rt_log_emit(rt_log_parse_level(%s, \"log.log: unknown level\"), %s, %s);", lev, cnt, arr)
		return nilRet()
	case "log.debug", "log.info", "log.warn", "log.error":
		lev := map[string]string{"log.debug": "0", "log.info": "1", "log.warn": "2", "log.error": "3"}[name]
		arr, cnt, err := c.packArgs(0)
		if err != nil {
			return fail(err)
		}
		g.line("rt_log_emit(%s, %s, %s);", lev, cnt, arr)
		return nilRet()

	/* ---------------- filesystem ---------------- */
	case "fs.join":
		arr, cnt, err := c.packArgs(0)
		if err != nil {
			return fail(err)
		}
		return retStr("rt_fs_join", cnt, arr)
	case "fs.basename", "fs.dirname", "fs.ext", "fs.abspath":
		s, err := str(0)
		if err != nil {
			return fail(err)
		}
		fn := map[string]string{"fs.basename": "rt_fs_basename", "fs.dirname": "rt_fs_dirname", "fs.ext": "rt_fs_ext", "fs.abspath": "rt_fs_abspath"}[name]
		return retStr(fn, s)
	case "fs.exists", "fs.is_file", "fs.is_dir", "fs.is_symlink", "fs.mkdir", "fs.size":
		s, err := str(0)
		if err != nil {
			return fail(err)
		}
		fn := map[string]string{"fs.exists": "rt_fs_exists", "fs.is_file": "rt_fs_is_file", "fs.is_dir": "rt_fs_is_dir", "fs.is_symlink": "rt_fs_is_symlink", "fs.mkdir": "rt_fs_mkdir", "fs.size": "rt_fs_size"}[name]
		if name == "fs.size" {
			return retAsInt(fn, s)
		}
		return retAsBool(fn, s)
	case "fs.makedirs":
		v, err := any(0)
		if err != nil {
			return fail(err)
		}
		return retAsBool("rt_fs_makedirs", v)
	case "fs.remove":
		v, err := any(0)
		if err != nil {
			return fail(err)
		}
		return retAsBool("rt_fs_remove", v)
	case "fs.copy":
		a, err := any(0)
		if err != nil {
			return fail(err)
		}
		b, err := any(1)
		if err != nil {
			return fail(err)
		}
		return retAsBool("rt_fs_copy", a, b)
	case "fs.rename":
		a, err := any(0)
		if err != nil {
			return fail(err)
		}
		b, err := any(1)
		if err != nil {
			return fail(err)
		}
		return retAsBool("rt_fs_rename", a, b)
	case "fs.atomic_write":
		p, err := any(0)
		if err != nil {
			return fail(err)
		}
		v, err := any(1)
		if err != nil {
			return fail(err)
		}
		return retAsBool("rt_fs_atomic_write", p, v)
	case "fs.listdir":
		v, err := any(0)
		if err != nil {
			return fail(err)
		}
		return retAsTbl("rt_fs_listdir", v)
	case "fs.walk":
		v, err := any(0)
		if err != nil {
			return fail(err)
		}
		return retAsTbl("rt_fs_walk", v)
	case "fs.temp_file":
		v, err := oany(0)
		if err != nil {
			return fail(err)
		}
		return retStr("rt_fs_temp_file", v)
	case "fs.temp_dir":
		v, err := oany(0)
		if err != nil {
			return fail(err)
		}
		return retStr("rt_fs_temp_dir", v)
	case "fs.watch":
		v, err := any(0)
		if err != nil {
			return fail(err)
		}
		return retVal("rt_fs_watch", v)
	case "fs.watch_poll":
		v, err := any(0)
		if err != nil {
			return fail(err)
		}
		return retAsTbl("rt_fs_watch_poll", v)
	case "fs.watch_close":
		v, err := any(0)
		if err != nil {
			return fail(err)
		}
		g.line("rt_fs_watch_close(%s);", v)
		return nilRet()
	case "fs.symlink":
		a, err := any(0)
		if err != nil {
			return fail(err)
		}
		b, err := any(1)
		if err != nil {
			return fail(err)
		}
		return retAsBool("rt_fs_symlink", a, b)
	}
	return "", Type{}, false, fmt.Errorf("internal: stdlib builtin %q has no emitter", name)
}

// emitStdlibGsubRet emits string.gsub in a multi-value context, returning the
// Ret temporary holding (new_string, replacement_count).
func (g *cgen) emitStdlibGsubRet(args []ast.Expr, receiver ast.Expr) (string, []Type, error) {
	var list []ast.Expr
	if receiver != nil {
		list = append(list, receiver)
	}
	list = append(list, args...)
	if len(list) < 3 {
		return "", nil, fmt.Errorf("type error: string.gsub expects 3..4 arguments, got %d", len(list))
	}
	evalArg := func(e ast.Expr) (string, Type, error) {
		v, t, err := g.emitExpr(e)
		if err != nil {
			return "", Type{}, err
		}
		return g.snap(v, t), t, nil
	}
	sv, st, err := evalArg(list[0])
	if err != nil {
		return "", nil, err
	}
	src := g.coerce(sv, st, Type{K: KString})
	pv, pt, err := evalArg(list[1])
	if err != nil {
		return "", nil, err
	}
	pat := g.coerce(pv, pt, Type{K: KString})
	rv, rt, err := evalArg(list[2])
	if err != nil {
		return "", nil, err
	}
	repl := g.coerce(rv, rt, Type{K: KAny})
	maxn := "INT64_MAX"
	if len(list) >= 4 {
		mv, mt, err := evalArg(list[3])
		if err != nil {
			return "", nil, err
		}
		maxn = g.coerce(mv, mt, Type{K: KInt})
	}
	ret := g.newTemp("Ret")
	g.line("%s = rt_pat_gsub_ret(%s, %s, %s, %s, 1);", ret, src, pat, repl, maxn)
	return ret, []Type{{K: KString}, {K: KInt}}, nil
}

// emitStdlibMatchRet emits string.match in a multi-value context: all
// captures are returned (or the whole match when the pattern has none).
func (g *cgen) emitStdlibMatchRet(args []ast.Expr, receiver ast.Expr) (string, []Type, error) {
	var list []ast.Expr
	if receiver != nil {
		list = append(list, receiver)
	}
	list = append(list, args...)
	if len(list) < 2 {
		return "", nil, fmt.Errorf("type error: string.match expects 2..3 arguments, got %d", len(list))
	}
	evalArg := func(e ast.Expr) (string, Type, error) {
		v, t, err := g.emitExpr(e)
		if err != nil {
			return "", Type{}, err
		}
		return g.snap(v, t), t, nil
	}
	sv, st, err := evalArg(list[0])
	if err != nil {
		return "", nil, err
	}
	src := g.coerce(sv, st, Type{K: KString})
	pv, pt, err := evalArg(list[1])
	if err != nil {
		return "", nil, err
	}
	pat := g.coerce(pv, pt, Type{K: KString})
	init := "1"
	if len(list) >= 3 {
		iv, it, err := evalArg(list[2])
		if err != nil {
			return "", nil, err
		}
		init = g.coerce(iv, it, Type{K: KInt})
	}
	ret := g.newTemp("Ret")
	g.line("%s = rt_pat_match_ret(%s, %s, %s);", ret, src, pat, init)
	return ret, nil, nil
}
