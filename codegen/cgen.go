package codegen

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"lu/ast"
	"lu/lexer"
	"lu/parser"
)

// ParseSource lexes and parses a Lu source file.
func ParseSource(src string) (*ast.Program, error) {
	lx := lexer.New(src)
	ps := parser.New(lx)
	return ps.ParseProgram()
}

// CompileToC compiles Lu source to a self-contained C translation unit.
func CompileToC(src string) (string, error) {
	prog, err := ParseSource(src)
	if err != nil {
		return "", err
	}
	r, err := ResolveProgram(prog)
	if err != nil {
		return "", err
	}
	g := &cgen{
		r:       r,
		strMap:  map[string]int{},
		litDecl: &strings.Builder{},
		protos:  &strings.Builder{},
		funcsB:  &strings.Builder{},
		wrapsB:  &strings.Builder{},
		envsB:   &strings.Builder{},
	}
	g.out = &strings.Builder{}
	return g.generate()
}

const cRuntime = `
#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#include <stdio.h>
#include <math.h>
#include <stdbool.h>
#include <errno.h>
#include <time.h>
#ifdef _WIN32
#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#else
#include <dlfcn.h>
#include <unistd.h>
#endif

/* Set by lucc when compiling with the lu_opt GCC plugin. */
#ifdef LU_PLUGIN
#define LU_OPT_ATTR __attribute__((lu_optimize))
#else
#define LU_OPT_ATTR
#endif

typedef struct Str { int64_t len; unsigned char data[]; } Str;
typedef struct Tbl Tbl;
typedef struct Clo Clo;
typedef struct Val {
    uint8_t tag;
    union { int64_t i; double f; bool b; Str* s; Tbl* t; Clo* fn; void* p; } u;
} Val;
typedef struct Entry { Val key; Val val; } Entry;
struct Tbl { Val* arr; uint8_t* barr; int64_t arrlen, arrcap; int arrkind; Entry* hash; int64_t hcap, hcount; };
typedef Val (*WrapFn)(void*, int, Val*);
struct Clo { WrapFn fn; void* env; };
enum { T_NIL=0, T_INT, T_FLOAT, T_BOOL, T_STR, T_TABLE, T_FUNC, T_PTR, T_FILE, T_LIB };

/* ---------------- fast conservative mark-sweep GC ----------------
 * - bump-pointer allocation with segregated free lists for reuse
 * - non-moving, so raw pointers never need updating
 * - 16-byte header in front of every object, O(1) pointer validation
 * - conservative stack/register/root scanning via setjmp
 */
#include <setjmp.h>
#define GC_MAGIC 0x4C554743434F424AULL
#define GC_CHUNK (4u << 20)
typedef struct GCChunk { struct GCChunk* next; unsigned char* start; unsigned char* bump; unsigned char* end; } GCChunk;
typedef struct GCHdr { uint64_t magic; uint32_t size; uint32_t state; } GCHdr;
static GCChunk* gc_chunks = NULL;
static GCHdr* gc_free[32];
static unsigned char* gc_stack_base = NULL;
static size_t gc_threshold = 4u << 20;
static size_t gc_alloc_since = 0;
static size_t gc_live_bytes = 0;
static int gc_collecting = 0;
typedef struct { void* addr; size_t size; } GCRoot;
static GCRoot* gc_roots = NULL;
static size_t gc_nroots = 0, gc_croots = 0;
typedef struct { void* ptr; size_t size; } GCMark;
static GCMark* gc_work = NULL;
static size_t gc_nwork = 0, gc_cwork = 0;
static void gc_die(void) { fprintf(stderr, "runtime error: out of memory\n"); exit(1); }
static void gc_add_root(void* addr, size_t size) {
    if (gc_nroots == gc_croots) { gc_croots = gc_croots ? gc_croots * 2 : 64; gc_roots = (GCRoot*)realloc(gc_roots, gc_croots * sizeof(GCRoot)); if (!gc_roots) gc_die(); }
    gc_roots[gc_nroots].addr = addr; gc_roots[gc_nroots].size = size; gc_nroots++;
}
static void gc_init(void* frame_addr) { gc_stack_base = (unsigned char*)frame_addr; }
static void* gc_alloc_raw(size_t data_size) {
    size_t sz = (data_size + 15) & ~(size_t)15;
    if (!sz) sz = 16;
    GCHdr* h = NULL;
    if (sz <= 512) {
        uint32_t cls = (uint32_t)(sz / 16) - 1;
        if (gc_free[cls]) { h = gc_free[cls]; gc_free[cls] = (GCHdr*)*(void**)(h + 1); }
    }
    if (!h) {
        GCChunk* c = gc_chunks;
        size_t need = sz + sizeof(GCHdr);
        while (c && (size_t)(c->end - c->bump) < need) c = c->next;
        if (!c) {
            size_t csz = GC_CHUNK;
            if (need + sizeof(GCChunk) + 64 > csz) csz = need + sizeof(GCChunk) + 64;
            c = (GCChunk*)malloc(sizeof(GCChunk) + csz);
            if (!c) gc_die();
            c->start = (unsigned char*)(((uintptr_t)(c + 1) + 15) & ~(uintptr_t)15);
            c->bump = c->start;
            c->end = c->start + csz;
            c->next = gc_chunks;
            gc_chunks = c;
        }
        h = (GCHdr*)c->bump;
        c->bump += need;
    }
    h->magic = GC_MAGIC; h->size = (uint32_t)sz; h->state = 1;
    void* p = (void*)(h + 1);
    memset(p, 0, sz);
    gc_alloc_since += sz; gc_live_bytes += sz;
    return p;
}
static void gc_collect(void);
static void* gc_alloc(size_t n) {
    if (!gc_collecting && gc_alloc_since >= gc_threshold) gc_collect();
    return gc_alloc_raw(n);
}
static void* gc_calloc(size_t n, size_t m) {
    if (m && n > ((size_t)-1) / m) gc_die();
    return gc_alloc(n * m);
}
static void* gc_realloc(void* p, size_t n) {
    if (!p) return gc_alloc(n);
    GCHdr* h = ((GCHdr*)p) - 1;
    size_t old = (h->magic == GC_MAGIC) ? h->size : 0;
    void* q = gc_alloc(n);
    if (old) memcpy(q, p, old < n ? old : n);
    return q;
}
static void gc_try_mark(uintptr_t w) {
    if (w < 0x10000 || (w & 15) != 0) return;
    for (GCChunk* c = gc_chunks; c; c = c->next) {
        if ((unsigned char*)w >= c->start + sizeof(GCHdr) && (unsigned char*)w < c->bump) {
            GCHdr* h = ((GCHdr*)w) - 1;
            if (h->magic == GC_MAGIC && h->state != 0 && (unsigned char*)h + sizeof(GCHdr) == (unsigned char*)w) {
                if (h->state == 1) {
                    h->state = 2;
                    if (gc_nwork == gc_cwork) { gc_cwork = gc_cwork ? gc_cwork * 2 : 256; gc_work = (GCMark*)realloc(gc_work, gc_cwork * sizeof(GCMark)); if (!gc_work) gc_die(); }
                    gc_work[gc_nwork].ptr = (void*)(h + 1); gc_work[gc_nwork].size = h->size; gc_nwork++;
                }
            }
            return;
        }
    }
}
static void gc_drain(void) {
    while (gc_nwork) {
        gc_nwork--;
        uintptr_t* p = (uintptr_t*)gc_work[gc_nwork].ptr;
        size_t n = gc_work[gc_nwork].size / sizeof(uintptr_t);
        for (size_t i = 0; i < n; i++) gc_try_mark(p[i]);
    }
}
static void gc_collect(void) {
    if (gc_collecting) return;
    gc_collecting = 1;
    jmp_buf jb; setjmp(jb);
    volatile char here;
    uintptr_t* lo = (uintptr_t*)((uintptr_t)&here & ~(uintptr_t)7);
    uintptr_t* hi = (uintptr_t*)gc_stack_base;
    for (uintptr_t* p = lo; p < hi; p++) gc_try_mark(*p);
    uintptr_t* jbw = (uintptr_t*)&jb;
    for (size_t i = 0; i < sizeof(jb) / sizeof(uintptr_t); i++) gc_try_mark(jbw[i]);
    for (size_t r = 0; r < gc_nroots; r++) {
        uintptr_t* p = (uintptr_t*)gc_roots[r].addr;
        size_t n = gc_roots[r].size / sizeof(uintptr_t);
        for (size_t i = 0; i < n; i++) gc_try_mark(p[i]);
    }
    gc_drain();
    for (int i = 0; i < 32; i++) gc_free[i] = NULL;
    for (GCChunk* c = gc_chunks; c; c = c->next) {
        unsigned char* p = c->start;
        while (p < c->bump) {
            GCHdr* h = (GCHdr*)p;
            if (h->magic != GC_MAGIC) break;
            unsigned char* next = p + sizeof(GCHdr) + h->size;
            if (h->state == 2) h->state = 1;
            else {
                if (h->state == 1) gc_live_bytes -= h->size;
                h->state = 0;
                if (h->size <= 512) {
                    uint32_t cls = h->size / 16 - 1;
                    *(void**)(h + 1) = gc_free[cls];
                    gc_free[cls] = h;
                }
            }
            p = next;
        }
    }
    gc_alloc_since = 0;
    gc_threshold = gc_live_bytes * 2;
    if (gc_threshold < (4u << 20)) gc_threshold = 4u << 20;
    gc_collecting = 0;
}

static void rt_die_msg(const char* m) { fprintf(stderr, "runtime error: %s\n", m); exit(1); }
static Val rt_nil(void) { Val v; memset(&v, 0, sizeof v); return v; }
static Val rt_box_int(int64_t x) { Val v = rt_nil(); v.tag = T_INT; v.u.i = x; return v; }
static Val rt_box_float(double x) { Val v = rt_nil(); v.tag = T_FLOAT; v.u.f = x; return v; }
static Val rt_box_bool(bool x) { Val v = rt_nil(); v.tag = T_BOOL; v.u.b = x; return v; }
static Val rt_box_str(Str* x) { Val v = rt_nil(); v.tag = T_STR; v.u.s = x; return v; }
static Val rt_box_table(Tbl* x) { Val v = rt_nil(); v.tag = T_TABLE; v.u.t = x; return v; }
static Val rt_box_func(Clo* x) { Val v = rt_nil(); v.tag = T_FUNC; v.u.fn = x; return v; }
static Val rt_box_ptr(void* x) { Val v = rt_nil(); v.tag = T_PTR; v.u.p = x; return v; }
static Val rt_box_file(FILE* x) { Val v = rt_nil(); v.tag = T_FILE; void** cell = (void**)gc_alloc(sizeof(void*)); *cell = (void*)x; v.u.p = cell; return v; }
static Val rt_box_lib(void* x) { Val v = rt_nil(); v.tag = T_LIB; void** cell = (void**)gc_alloc(sizeof(void*)); *cell = x; v.u.p = cell; return v; }
static Str* rt_str_lit(const char* p, int64_t n) { if (n < 0 || (uint64_t)n > SIZE_MAX - sizeof(Str) - 1) rt_die_msg("string too long"); Str* s = (Str*)gc_alloc(sizeof(Str) + (size_t)n + 1); s->len = n; if (n) memcpy(s->data, p, (size_t)n); s->data[n] = 0; return s; }
static Str* rt_str_new(int64_t n) { if (n < 0 || (uint64_t)n > SIZE_MAX - sizeof(Str) - 1) rt_die_msg("string too long"); Str* s = (Str*)gc_alloc(sizeof(Str) + (size_t)n + 1); s->len = n; s->data[n] = 0; return s; }
static Clo* rt_clo_new(WrapFn f, void* env) { Clo* c = (Clo*)gc_alloc(sizeof(Clo)); c->fn = f; c->env = env; return c; }
static void rt_link_closure(void* p, void* env) { (void)p; (void)env; }

static double rt_num_d(Val v) {
    if (v.tag == T_INT) return (double)v.u.i;
    if (v.tag == T_FLOAT) return v.u.f;
    rt_die_msg("expected number"); return 0;
}
static int64_t rt_unbox_i(Val v) { if (v.tag == T_INT) return v.u.i; rt_die_msg("expected integer"); return 0; }
static double rt_unbox_f(Val v) { if (v.tag == T_INT) return (double)v.u.i; if (v.tag == T_FLOAT) return v.u.f; rt_die_msg("expected number"); return 0; }
static bool rt_unbox_b(Val v) { if (v.tag == T_BOOL) return v.u.b; rt_die_msg("expected boolean"); return false; }
static Str* rt_unbox_s(Val v) { if (v.tag == T_STR && v.u.s) return v.u.s; rt_die_msg("expected string"); return 0; }
static Tbl* rt_unbox_t(Val v) { if (v.tag == T_TABLE && v.u.t) return v.u.t; rt_die_msg("expected table"); return 0; }
static Clo* rt_unbox_fn(Val v) { if (v.tag == T_FUNC && v.u.fn) return v.u.fn; rt_die_msg("expected function"); return 0; }
static bool rt_truthy(Val v) { return !(v.tag == T_NIL || (v.tag == T_BOOL && !v.u.b)); }

static Str* rt_tostr(Val v);
static Str* rt_int_str(int64_t x) {
    char buf[32];
    int pos = 0;
    uint64_t u;
    if (x < 0) {
        buf[pos++] = '-';
        u = (uint64_t)(-(x + 1)) + 1;
    } else {
        u = (uint64_t)x;
    }
    char tmp[24];
    int n = 0;
    do { tmp[n++] = (char)('0' + (int)(u % 10)); u /= 10; } while (u);
    while (n > 0) buf[pos++] = tmp[--n];
    memcpy(buf + pos, ".000000", 7);
    pos += 7;
    return rt_str_lit(buf, pos);
}
static Str* rt_float_str(double x) {
    int n = snprintf(NULL, 0, "%.6f", x);
    if (n < 0) return rt_str_lit("nan", 3);
    char* buf = (char*)malloc((size_t)n + 1);
    if (!buf) rt_die_msg("out of memory");
    snprintf(buf, (size_t)n + 1, "%.6f", x);
    Str* s = rt_str_lit(buf, (int64_t)n);
    free(buf);
    return s;
}
static Str* rt_tostr(Val v) {
    switch (v.tag) {
    case T_NIL: return rt_str_lit("nil", 3);
    case T_INT: return rt_int_str(v.u.i);
    case T_FLOAT: return rt_float_str(v.u.f);
    case T_BOOL: return v.u.b ? rt_str_lit("true", 4) : rt_str_lit("false", 5);
    case T_STR: return v.u.s ? v.u.s : rt_str_lit("nil", 3);
    case T_TABLE: return rt_str_lit("table", 5);
    case T_FUNC: return rt_str_lit("function", 8);
    case T_PTR: case T_LIB: return rt_str_lit("pointer", 7);
    case T_FILE: return rt_str_lit("file", 4);
    }
    return rt_str_lit("nil", 3);
}
static void rt_print_val(Val v) { Str* s = rt_tostr(v); if (s->len) fwrite(s->data, 1, (size_t)s->len, stdout); }
static void rt_print_tab(void) { fputc('\t', stdout); }
static void rt_print_nl(void) { fputc('\n', stdout); }
static void rt_error(Val msg) { Str* s = rt_tostr(msg); fprintf(stderr, "runtime error: "); fwrite(s->data, 1, (size_t)s->len, stderr); fputc('\n', stderr); exit(1); }
static Val rt_type(Val v) {
    const char* n = "nil"; int64_t l = 3;
    switch (v.tag) { case T_INT: case T_FLOAT: n="number"; l=6; break; case T_BOOL: n="boolean"; l=7; break; case T_STR: n="string"; l=6; break; case T_TABLE: n="table"; l=5; break; case T_FUNC: n="function"; l=8; break; case T_PTR: case T_LIB: n="pointer"; l=7; break; case T_FILE: n="file"; l=4; break; default: break; }
    Str* s = rt_str_new(l); memcpy(s->data, n, (size_t)l); return rt_box_str(s);
}
static bool rt_is_space(unsigned char c) { return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\v' || c == '\f'; }
static Val rt_tonumber(Val v) {
    if (v.tag == T_INT || v.tag == T_FLOAT) return v;
    if (v.tag != T_STR) return rt_nil();
    Str* s = v.u.s;
    int64_t a = 0, b = s->len;
    while (a < b && rt_is_space(s->data[a])) a++;
    while (b > a && rt_is_space(s->data[b - 1])) b--;
    if (a >= b) return rt_nil();
    int64_t len = b - a;
    char* buf = (char*)malloc((size_t)len + 1);
    if (!buf) rt_die_msg("out of memory");
    memcpy(buf, s->data + a, (size_t)len); buf[len] = 0;
    Val out = rt_nil();
    int64_t i = 0; bool neg = false;
    if (buf[i] == '+' || buf[i] == '-') { neg = (buf[i] == '-'); i++; }
    bool hex = (i + 1 < len && buf[i] == '0' && (buf[i + 1] == 'x' || buf[i + 1] == 'X'));
    bool ok = false;
    if (hex) {
        i += 2;
        if (i < len) {
            ok = true;
            uint64_t acc = 0; bool overflow = false;
            for (; i < len; i++) {
                unsigned char c = (unsigned char)buf[i];
                int d;
                if (c >= '0' && c <= '9') d = c - '0';
                else if (c >= 'a' && c <= 'f') d = c - 'a' + 10;
                else if (c >= 'A' && c <= 'F') d = c - 'A' + 10;
                else { ok = false; break; }
                if (acc > (UINT64_MAX - (uint64_t)d) / 16) overflow = true;
                else acc = acc * 16 + (uint64_t)d;
            }
            if (ok && !overflow) {
                if (neg) {
                    if (acc > (uint64_t)INT64_MAX + 1) ok = false;
                    else out = rt_box_int(acc == (uint64_t)INT64_MAX + 1 ? INT64_MIN : -(int64_t)acc);
                } else {
                    if (acc > (uint64_t)INT64_MAX) ok = false;
                    else out = rt_box_int((int64_t)acc);
                }
            } else ok = false;
        }
    } else {
        bool digits = false, dot = false, exp = false; int expd = 0; int64_t j = i;
        if (j < len && buf[j] == '.') { dot = true; j++; }
        while (j < len) {
            unsigned char c = (unsigned char)buf[j];
            if (c >= '0' && c <= '9') { digits = true; j++; continue; }
            if (c == '.' && !dot && !exp) { dot = true; j++; continue; }
            if ((c == 'e' || c == 'E') && !exp && digits) {
                exp = true; j++; if (j < len && (buf[j] == '+' || buf[j] == '-')) j++;
                int64_t e0 = j; while (j < len && buf[j] >= '0' && buf[j] <= '9') { expd = 1; j++; }
                if (j == e0) break; continue;
            }
            break;
        }
        ok = digits && j == len;
        if (ok) {
            char* end = NULL; errno = 0;
            if (!dot && !exp) {
                long long iv = strtoll(buf, &end, 10);
                if (errno == 0 && end == buf + len) { out = rt_box_int((int64_t)iv); }
                else if (errno == ERANGE) { out = rt_nil(); ok = false; }
                else ok = false;
            } else {
                double dv = strtod(buf, &end);
                if (errno == 0 && end == buf + len && isfinite(dv)) { out = rt_box_float(dv); }
                else ok = false;
            }
        }
    }
    free(buf);
    return ok ? out : rt_nil();
}

static Str* rt_str_concat(Str* a, Str* b) {
    if (a->len > INT64_MAX - b->len) rt_die_msg("string too long");
    Str* s = rt_str_new(a->len + b->len);
    memcpy(s->data, a->data, (size_t)a->len);
    memcpy(s->data + a->len, b->data, (size_t)b->len);
    return s;
}
static int rt_str_cmp(Str* a, Str* b) { int64_t n = a->len < b->len ? a->len : b->len; int c = n ? memcmp(a->data, b->data, (size_t)n) : 0; if (c) return c; if (a->len < b->len) return -1; if (a->len > b->len) return 1; return 0; }
static int rt_str_eq(Str* a, Str* b) { return (a == b) || (a->len == b->len && (a->len == 0 || memcmp(a->data, b->data, (size_t)a->len) == 0)); }
static Str* rt_str_char(Str* s, int64_t idx) { if (idx < 1 || idx > s->len) return rt_str_lit("", 0); Str* r = rt_str_new(1); r->data[0] = s->data[idx-1]; return r; }
static Str* rt_str_sub(Str* s, int64_t i, int64_t j) {
    if (i < 0) i = s->len + i + 1; if (j < 0) j = s->len + j + 1;
    if (i < 1) i = 1; if (j > s->len) j = s->len;
    if (i > j) return rt_str_lit("", 0);
    Str* r = rt_str_new(j - i + 1); memcpy(r->data, s->data + i - 1, (size_t)(j - i + 1)); return r;
}
static Str* rt_str_upper(Str* s) { Str* r = rt_str_new(s->len); for (int64_t i=0;i<s->len;i++){ unsigned char c=s->data[i]; r->data[i]=(c>='a'&&c<='z')?(unsigned char)(c-32):c; } return r; }
static Str* rt_str_lower(Str* s) { Str* r = rt_str_new(s->len); for (int64_t i=0;i<s->len;i++){ unsigned char c=s->data[i]; r->data[i]=(c>='A'&&c<='Z')?(unsigned char)(c+32):c; } return r; }
static Str* rt_str_reverse(Str* s) { Str* r = rt_str_new(s->len); for (int64_t i=0;i<s->len;i++) r->data[i]=s->data[s->len-1-i]; return r; }
static Str* rt_str_rep(Str* s, int64_t n) {
    if (n < 0) n = 0;
    if (s->len == 0 || n == 0) return rt_str_lit("", 0);
    if (s->len > (INT64_MAX - 1) / n) rt_die_msg("string too long");
    int64_t total = s->len * n;
    Str* r = rt_str_new(total);
    for (int64_t k = 0; k < n; k++) memcpy(r->data + k * s->len, s->data, (size_t)s->len);
    return r;
}
static Str* rt_str_from_byte(int64_t v) {
    if (v < 0 || v > 255) rt_die_msg("string.char expects value in range 0..255");
    Str* r = rt_str_new(1); r->data[0] = (unsigned char)v; return r;
}
static int64_t rt_str_byte(Str* s, int64_t idx) { if (idx < 1 || idx > s->len) return -1; return s->data[idx-1]; }
static int64_t rt_str_find(Str* h, Str* n) {
    if (n->len == 0) return 1; if (n->len > h->len) return -1;
    for (int64_t i=0; i + n->len <= h->len; i++) if (memcmp(h->data + i, n->data, (size_t)n->len) == 0) return i + 1;
    return -1;
}

static int rt_cmp_if(int64_t i, double f) {
    if (isnan(f)) return 2;
    if (f >= 9223372036854775808.0) return -1;
    if (f < -9223372036854775808.0) return 1;
    if (f == floor(f)) {
        int64_t fi = (int64_t)f;
        return (i > fi) - (i < fi);
    }
    if (f > 0.0) {
        int64_t fi = (int64_t)floor(f);
        return i <= fi ? -1 : 1;
    }
    int64_t fi = (int64_t)ceil(f);
    return i >= fi ? 1 : -1;
}
static int rt_cmp_num(Val a, Val b) {
    if (a.tag == T_INT && b.tag == T_INT) return (a.u.i > b.u.i) - (a.u.i < b.u.i);
    if (a.tag == T_FLOAT && b.tag == T_FLOAT) {
        if (isnan(a.u.f) || isnan(b.u.f)) return 2;
        return (a.u.f > b.u.f) - (a.u.f < b.u.f);
    }
    if (a.tag == T_INT) return rt_cmp_if(a.u.i, b.u.f);
    int r = rt_cmp_if(b.u.i, a.u.f);
    return r == 2 ? 2 : -r;
}
static Val rt_norm_key(Val k) {
    if (k.tag == T_FLOAT) {
        double f = k.u.f;
        if (isfinite(f) && f == floor(f) && f >= -9223372036854775808.0 && f < 9223372036854775808.0)
            return rt_box_int((int64_t)f);
    }
    return k;
}
static int rt_key_eq(Val a, Val b) {
    if ((a.tag == T_INT || a.tag == T_FLOAT) && (b.tag == T_INT || b.tag == T_FLOAT))
        return rt_cmp_num(a, b) == 0;
    if (a.tag != b.tag) return 0;
    switch (a.tag) {
    case T_NIL: return 1;
    case T_BOOL: return a.u.b == b.u.b;
    case T_STR: return rt_str_eq(a.u.s, b.u.s);
    case T_TABLE: return a.u.t == b.u.t;
    case T_FUNC: return a.u.fn == b.u.fn;
    case T_PTR: case T_FILE: case T_LIB: return a.u.p == b.u.p;
    }
    return 0;
}
static uint64_t rt_key_hash(Val k) {
    switch (k.tag) {
    case T_INT: return (uint64_t)k.u.i * 11400714819323198485ull;
    case T_FLOAT: { uint64_t b; memcpy(&b, &k.u.f, 8); return b * 11400714819323198485ull; }
    case T_BOOL: return k.u.b ? 3 : 2;
    case T_STR: { uint64_t h = 1469598103934665603ull; for (int64_t i=0;i<k.u.s->len;i++){ h ^= k.u.s->data[i]; h *= 1099511628211ull; } return h; }
    case T_TABLE: return ((uint64_t)(uintptr_t)k.u.t) >> 3;
    case T_FUNC: return ((uint64_t)(uintptr_t)k.u.fn) >> 3;
    case T_PTR: case T_FILE: case T_LIB: return ((uint64_t)(uintptr_t)k.u.p) >> 3;
    default: return 1;
    }
}
static Tbl* rt_tbl_new(void) { Tbl* t = (Tbl*)gc_calloc(1, sizeof(Tbl)); return t; }
static void rt_tbl_grow_hash(Tbl* t) {
    int64_t nc = t->hcap ? t->hcap * 2 : 16;
    Entry* ne = (Entry*)gc_calloc((size_t)nc, sizeof(Entry));
    for (int64_t i=0;i<t->hcap;i++) {
        if (t->hash[i].key.tag == T_NIL) continue;
        uint64_t h = rt_key_hash(t->hash[i].key); int64_t idx = (int64_t)(h & (uint64_t)(nc-1));
        while (ne[idx].key.tag != T_NIL) idx = (idx + 1) & (nc - 1);
        ne[idx] = t->hash[i];
    }
    t->hash = ne; t->hcap = nc;
}
static void rt_tbl_rebuild_hash(Tbl* t) {
    if (!t->hcap || t->hcount == 0) return;
    Entry* ne = (Entry*)gc_calloc((size_t)t->hcap, sizeof(Entry));
    for (int64_t i=0;i<t->hcap;i++) {
        Entry e = t->hash[i];
        if (e.key.tag == T_NIL) continue;
        uint64_t h = rt_key_hash(e.key);
        int64_t idx = (int64_t)(h & (uint64_t)(t->hcap - 1));
        while (ne[idx].key.tag != T_NIL) idx = (idx + 1) & (t->hcap - 1);
        ne[idx] = e;
    }
    t->hash = ne;
}
static void rt_tbl_hash_delete(Tbl* t, Val k) {
    if (!t->hcap || t->hcount <= 0) return;
    uint64_t h = rt_key_hash(k);
    int64_t mask = t->hcap - 1, idx = (int64_t)(h & (uint64_t)mask);
    for (int64_t c = 0; c < t->hcap; c++) {
        Entry* e = &t->hash[idx];
        if (e->key.tag == T_NIL) return;
        if (rt_key_eq(e->key, k)) {
            e->key.tag = T_NIL;
            e->val = rt_nil();
            t->hcount--;
            if (t->hcount > 0) rt_tbl_rebuild_hash(t);
            return;
        }
        idx = (idx + 1) & mask;
    }
}
/* Compact array storage: all-boolean array slots take one byte per element
 * (0 = nil/hole, 1 = false, 2 = true) instead of a 16-byte boxed Val.
 * If a non-boolean value is later stored, the array transparently widens to
 * boxed Val storage.  This makes dense boolean tables (e.g. sieve flags)
 * 16x smaller and much more cache-friendly while preserving exact semantics. */
#define LU_ARR_VAL 1
#define LU_ARR_BOOL 2
static inline Val rt_bool_arr_get(uint8_t b) {
    if (b == 0) return rt_nil();
    Val v = rt_nil(); v.tag = T_BOOL; v.u.b = (b == 2); return v;
}
static inline uint8_t rt_bool_arr_code(Val v) {
    if (v.tag == T_NIL) return 0;
    return v.u.b ? 2 : 1;
}
static void rt_tbl_arr_to_val(Tbl* t) {
    if (t->arrkind != LU_ARR_BOOL) return;
    int64_t nc = t->arrcap ? t->arrcap : 8;
    Val* na = (Val*)gc_calloc((size_t)nc, sizeof(Val));
    if (t->barr) for (int64_t i = 0; i < t->arrlen; i++) na[i] = rt_bool_arr_get(t->barr[i]);
    t->arr = na; t->barr = NULL; t->arrkind = LU_ARR_VAL;
}
static inline __attribute__((always_inline)) Val rt_tbl_arr_get(Tbl* t, int64_t i) {
    if (t->arrkind == LU_ARR_BOOL) return rt_bool_arr_get(t->barr[i]);
    return t->arr[i];
}
static inline __attribute__((always_inline)) void rt_tbl_arr_set(Tbl* t, int64_t i, Val v) {
    if (t->arrkind == LU_ARR_BOOL) {
        if (v.tag == T_BOOL || v.tag == T_NIL) { t->barr[i] = rt_bool_arr_code(v); return; }
        rt_tbl_arr_to_val(t);
    }
    t->arr[i] = v;
}
static void rt_tbl_grow_arr(Tbl* t, int64_t need) {
    int64_t nc = t->arrcap ? t->arrcap : 8;
    while (nc < need) nc *= 2;
    if (t->arrkind == LU_ARR_BOOL) {
        uint8_t* nb = (uint8_t*)gc_calloc((size_t)nc, 1);
        if (t->barr && t->arrlen) memcpy(nb, t->barr, (size_t)t->arrlen);
        t->barr = nb;
    } else {
        if (t->arrkind == 0) t->arrkind = LU_ARR_VAL;
        Val* na = (Val*)gc_calloc((size_t)nc, sizeof(Val));
        if (t->arr && t->arrlen) memcpy(na, t->arr, (size_t)t->arrlen * sizeof(Val));
        t->arr = na;
    }
    t->arrcap = nc;
}
static void rt_tbl_migrate_hash(Tbl* t, int64_t oldlen, int64_t newlen) {
    if (t->hcount <= 0 || !t->hcap) return;
    int moved = 0;
    for (int64_t i = 0; i < t->hcap; i++) {
        Entry* e = &t->hash[i];
        if (e->key.tag == T_INT) {
            int64_t k = e->key.u.i;
            if (k > oldlen && k <= newlen) {
                rt_tbl_arr_set(t, k - 1, e->val);
                e->key.tag = T_NIL;
                t->hcount--;
                moved = 1;
            }
        }
    }
    if (moved) rt_tbl_rebuild_hash(t);
}
/* Specialized integer-key fast paths used by generated code. */
static inline __attribute__((always_inline)) void rt_tbl_set_i(Tbl* t, int64_t k, Val v) {
    if (v.tag == T_NIL) {
        if (k >= 1 && k <= t->arrlen) { rt_tbl_arr_set(t, k - 1, v); return; }
        if (t->hcap) rt_tbl_hash_delete(t, rt_box_int(k));
        return;
    }
    if (k >= 1) {
        if (k <= t->arrlen) { rt_tbl_arr_set(t, k - 1, v); return; }
        int64_t gap = k - t->arrlen;
        if (gap <= 1024) {
            int64_t oldlen = t->arrlen;
            if (t->arrkind == 0)
                t->arrkind = (v.tag == T_BOOL || v.tag == T_NIL) ? LU_ARR_BOOL : LU_ARR_VAL;
            if (t->arrkind == LU_ARR_BOOL && v.tag != T_BOOL && v.tag != T_NIL)
                rt_tbl_arr_to_val(t);
            if (k > t->arrcap) rt_tbl_grow_arr(t, k);
            if (t->arrkind == LU_ARR_BOOL) memset(t->barr + oldlen, 0, (size_t)(k - oldlen));
            else for (int64_t i = oldlen; i < k; i++) t->arr[i] = rt_nil();
            t->arrlen = k;
            if (t->hcount > 0) rt_tbl_migrate_hash(t, oldlen, k);
            rt_tbl_arr_set(t, k - 1, v);
            return;
        }
    }
    if (!t->hcap || (t->hcount + 1) * 4 > t->hcap * 3) rt_tbl_grow_hash(t);
    uint64_t h = (uint64_t)k * 11400714819323198485ull;
    int64_t mask = t->hcap - 1, idx = (int64_t)(h & (uint64_t)mask);
    while (t->hash[idx].key.tag != T_NIL) {
        Val ek = t->hash[idx].key;
        if (ek.tag == T_INT && ek.u.i == k) { t->hash[idx].val = v; return; }
        idx = (idx + 1) & mask;
    }
    t->hash[idx].key = rt_box_int(k);
    t->hash[idx].val = v;
    t->hcount++;
}
static inline __attribute__((always_inline)) void rt_tbl_set_b_i(Tbl* t, int64_t k, bool b) {
    if (k >= 1 && k <= t->arrlen && t->arrkind == LU_ARR_BOOL) {
        t->barr[k - 1] = b ? 2 : 1;
        return;
    }
    rt_tbl_set_i(t, k, rt_box_bool(b));
}
static void rt_tbl_set(Tbl* t, Val k, Val v) {
    k = rt_norm_key(k);
    if (k.tag == T_NIL) rt_die_msg("table index is nil");
    if (k.tag == T_FLOAT && isnan(k.u.f)) rt_die_msg("table index is NaN");
    if (k.tag == T_INT) { rt_tbl_set_i(t, k.u.i, v); return; }
    if (v.tag == T_NIL) { rt_tbl_hash_delete(t, k); return; }
    if (!t->hcap || (t->hcount + 1) * 4 > t->hcap * 3) rt_tbl_grow_hash(t);
    uint64_t h = rt_key_hash(k); int64_t idx = (int64_t)(h & (uint64_t)(t->hcap - 1));
    while (t->hash[idx].key.tag != T_NIL) {
        if (rt_key_eq(t->hash[idx].key, k)) { t->hash[idx].val = v; return; }
        idx = (idx + 1) & (t->hcap - 1);
    }
    t->hash[idx].key = k; t->hash[idx].val = v;
    t->hcount++;
}
static inline __attribute__((always_inline)) Val rt_tbl_get_i(Tbl* t, int64_t k) {
    if (k >= 1 && k <= t->arrlen) return rt_tbl_arr_get(t, k - 1);
    if (!t->hcap) return rt_nil();
    uint64_t h = (uint64_t)k * 11400714819323198485ull;
    int64_t mask = t->hcap - 1, idx = (int64_t)(h & (uint64_t)mask);
    for (int64_t c = 0; c < t->hcap; c++) {
        Entry* e = &t->hash[idx];
        if (e->key.tag == T_NIL) return rt_nil();
        if (e->key.tag == T_INT && e->key.u.i == k) return e->val;
        idx = (idx + 1) & mask;
    }
    return rt_nil();
}
static inline __attribute__((always_inline)) bool rt_tbl_truthy_i(Tbl* t, int64_t k) {
    if (k >= 1 && k <= t->arrlen) {
        if (t->arrkind == LU_ARR_BOOL) return t->barr[k - 1] == 2;
        return rt_truthy(t->arr[k - 1]);
    }
    return rt_truthy(rt_tbl_get_i(t, k));
}
static Val rt_tbl_get(Tbl* t, Val k) {
    k = rt_norm_key(k);
    if (k.tag == T_INT) return rt_tbl_get_i(t, k.u.i);
    if (k.tag == T_NIL || !t->hcap) return rt_nil();
    uint64_t h = rt_key_hash(k); int64_t idx = (int64_t)(h & (uint64_t)(t->hcap - 1));
    for (int64_t c=0;c<t->hcap;c++) {
        if (t->hash[idx].key.tag == T_NIL) return rt_nil();
        if (rt_key_eq(t->hash[idx].key, k)) return t->hash[idx].val;
        idx = (idx + 1) & (t->hcap - 1);
    }
    return rt_nil();
}
static void rt_tbl_insert(Tbl* t, Val v) { rt_tbl_set(t, rt_box_int(t->arrlen + 1), v); }
static void rt_tbl_insert_at(Tbl* t, Val v, int64_t pos) {
    int64_t n = t->arrlen;
    if (pos < 1 || pos > n + 1) rt_die_msg("position out of bounds");
    rt_tbl_set_i(t, n + 1, rt_box_bool(false));
    for (int64_t i = n; i >= pos; i--) rt_tbl_arr_set(t, i, rt_tbl_arr_get(t, i - 1));
    rt_tbl_arr_set(t, pos - 1, v);
}
static Val rt_tbl_remove(Tbl* t) {
    if (t->arrlen <= 0) return rt_nil();
    int64_t idx = t->arrlen - 1;
    Val old = rt_tbl_arr_get(t, idx);
    rt_tbl_arr_set(t, idx, rt_nil());
    t->arrlen = idx;
    return old;
}
static Val rt_tbl_remove_at(Tbl* t, int64_t pos) {
    int64_t n = t->arrlen;
    if (pos < 1 || pos > n + 1) rt_die_msg("position out of bounds");
    if (pos == n + 1) return rt_nil();
    Val old = rt_tbl_arr_get(t, pos - 1);
    for (int64_t i = pos; i < n; i++) rt_tbl_arr_set(t, i - 1, rt_tbl_arr_get(t, i));
    rt_tbl_arr_set(t, n - 1, rt_nil());
    t->arrlen = n - 1;
    return old;
}
static Str* rt_tbl_concat(Tbl* t, Str* sep) {
    Str* out = rt_str_lit("", 0);
    for (int64_t i=0;i<t->arrlen;i++) {
        Str* s = rt_tostr(rt_tbl_arr_get(t, i));
        if (i > 0 && sep->len > 0) out = rt_str_concat(out, sep);
        out = rt_str_concat(out, s);
    }
    return out;
}
static void rt_tbl_clear(Tbl* t) {
    t->arrlen = 0; t->arrcap = 0; t->arrkind = 0;
    t->arr = NULL; t->barr = NULL;
    t->hcount = 0;
    if (t->hash) memset(t->hash, 0, (size_t)t->hcap * sizeof(Entry));
}

static Val rt_index_get(Val x, Val k) {
    if (x.tag == T_TABLE) return rt_tbl_get(x.u.t, k);
    if (x.tag == T_STR) { return rt_box_str(rt_str_char(x.u.s, rt_unbox_i(k))); }
    rt_die_msg("attempt to index non-table"); return rt_nil();
}
static void rt_index_set(Val x, Val k, Val v) { if (x.tag != T_TABLE) rt_die_msg("attempt to index non-table"); rt_tbl_set(x.u.t, k, v); }

static Str* rt_num_to_str_raw(double d) { return rt_float_str(d); }
static Val rt_add(Val a, Val b) { if (a.tag==T_INT && b.tag==T_INT) return rt_box_int(a.u.i + b.u.i); return rt_box_float(rt_num_d(a) + rt_num_d(b)); }
static Val rt_sub(Val a, Val b) { if (a.tag==T_INT && b.tag==T_INT) return rt_box_int(a.u.i - b.u.i); return rt_box_float(rt_num_d(a) - rt_num_d(b)); }
static Val rt_mul(Val a, Val b) { if (a.tag==T_INT && b.tag==T_INT) return rt_box_int(a.u.i * b.u.i); return rt_box_float(rt_num_d(a) * rt_num_d(b)); }
static Val rt_div(Val a, Val b) { return rt_box_float(rt_num_d(a) / rt_num_d(b)); }
static int64_t rt_idiv_i(int64_t x, int64_t y) {
    if (!y) rt_die_msg("division by zero");
    if (x == INT64_MIN && y == -1) return INT64_MIN;
    int64_t q = x / y;
    if ((x % y) != 0 && ((x < 0) != (y < 0))) q--;
    return q;
}
static int64_t rt_mod_i(int64_t x, int64_t y) {
    if (!y) rt_die_msg("division by zero");
    if (x == INT64_MIN && y == -1) return 0;
    int64_t r = x % y;
    if (r != 0 && ((r < 0) != (y < 0))) r += y;
    return r;
}
static Val rt_idiv(Val a, Val b) { if (a.tag==T_INT && b.tag==T_INT) return rt_box_int(rt_idiv_i(a.u.i, b.u.i)); return rt_box_float(floor(rt_num_d(a)/rt_num_d(b))); }
static double rt_fmod(double x, double y) {
    double r = fmod(x, y);
    if (r != 0.0 && ((r < 0.0) != (y < 0.0))) r += y;
    if (r == 0.0) r = 0.0;
    return r;
}
static Val rt_mod(Val a, Val b) { if (a.tag==T_INT && b.tag==T_INT) return rt_box_int(rt_mod_i(a.u.i, b.u.i)); return rt_box_float(rt_fmod(rt_num_d(a), rt_num_d(b))); }
static Val rt_pow(Val a, Val b) { return rt_box_float(pow(rt_num_d(a), rt_num_d(b))); }
static Val rt_neg(Val a) { if (a.tag==T_INT) return rt_box_int((int64_t)(0 - (uint64_t)a.u.i)); return rt_box_float(-rt_num_d(a)); }
static int64_t rt_shl(int64_t a, int64_t b) {
    if (b < 0) { uint64_t s = (uint64_t)(-(b + 1)) + 1; if (s >= 64) return 0; return (int64_t)((uint64_t)a >> s); }
    if ((uint64_t)b >= 64) return 0;
    return (int64_t)((uint64_t)a << (uint64_t)b);
}
static int64_t rt_shr(int64_t a, int64_t b) {
    if (b < 0) { uint64_t s = (uint64_t)(-(b + 1)) + 1; if (s >= 64) return 0; return (int64_t)((uint64_t)a << s); }
    if ((uint64_t)b >= 64) return 0;
    return (int64_t)((uint64_t)a >> (uint64_t)b);
}
static int64_t rt_double_to_int_checked(double x, const char* what) {
    if (!isfinite(x) || x < -9223372036854775808.0 || x >= 9223372036854775808.0)
        rt_die_msg(what);
    return (int64_t)x;
}
static int64_t rt_floor_i(double x) { return rt_double_to_int_checked(floor(x), "number has no integer representation"); }
static int64_t rt_ceil_i(double x) { return rt_double_to_int_checked(ceil(x), "number has no integer representation"); }
static int64_t rt_round_i(double x) { return rt_double_to_int_checked(round(x), "number has no integer representation"); }
static int64_t rt_floor_val(Val v) { if (v.tag == T_INT) return v.u.i; if (v.tag == T_FLOAT) return rt_floor_i(v.u.f); rt_die_msg("math.floor expects number"); return 0; }
static int64_t rt_ceil_val(Val v) { if (v.tag == T_INT) return v.u.i; if (v.tag == T_FLOAT) return rt_ceil_i(v.u.f); rt_die_msg("math.ceil expects number"); return 0; }
static int64_t rt_round_val(Val v) { if (v.tag == T_INT) return v.u.i; if (v.tag == T_FLOAT) return rt_round_i(v.u.f); rt_die_msg("math.round expects number"); return 0; }
static int64_t rt_sign_val(Val v) { if (v.tag == T_INT) return (v.u.i > 0) - (v.u.i < 0); if (v.tag == T_FLOAT) return (v.u.f > 0) - (v.u.f < 0); rt_die_msg("math.sign expects number"); return 0; }
static bool rt_is_closed_handle(Val v) {
    return (v.tag == T_FILE || v.tag == T_LIB) && (!v.u.p || !*(void**)v.u.p);
}
static int rt_eq(Val a, Val b) {
    if (rt_is_closed_handle(a)) a = rt_nil();
    if (rt_is_closed_handle(b)) b = rt_nil();
    if ((a.tag==T_INT||a.tag==T_FLOAT) && (b.tag==T_INT||b.tag==T_FLOAT)) return rt_cmp_num(a, b) == 0;
    if (a.tag==T_STR && b.tag==T_STR) return rt_str_eq(a.u.s, b.u.s);
    return rt_key_eq(a, b);
}
static int rt_lt(Val a, Val b) {
    if ((a.tag==T_INT||a.tag==T_FLOAT) && (b.tag==T_INT||b.tag==T_FLOAT)) return rt_cmp_num(a, b) == -1;
    if (a.tag==T_STR && b.tag==T_STR) return rt_str_cmp(a.u.s, b.u.s) < 0;
    rt_die_msg("comparison error"); return 0;
}
static int rt_le(Val a, Val b) {
    if ((a.tag==T_INT||a.tag==T_FLOAT) && (b.tag==T_INT||b.tag==T_FLOAT)) { int c = rt_cmp_num(a, b); return c == -1 || c == 0; }
    if (a.tag==T_STR && b.tag==T_STR) return rt_str_cmp(a.u.s, b.u.s) <= 0;
    rt_die_msg("comparison error"); return 0;
}
static int64_t rt_len(Val v) { if (v.tag==T_STR && v.u.s) return v.u.s->len; if (v.tag==T_TABLE && v.u.t) return v.u.t->arrlen; rt_die_msg("bad length"); return 0; }
static int64_t rt_len_str(Str* s) { if (!s) rt_die_msg("bad length"); return s->len; }
static int64_t rt_len_tbl(Tbl* t) { if (!t) rt_die_msg("bad length"); return t->arrlen; }
static Val rt_call(Val f, int argc, Val* argv) { if (f.tag != T_FUNC || !f.u.fn) rt_die_msg("attempt to call non-function"); return f.u.fn->fn(f.u.fn->env, argc, argv); }
typedef struct { bool custom; Val fn; } RTSortCtx;
static bool rt_sort_less(Val a, Val b, RTSortCtx* ctx) {
    if (ctx->custom) {
        Val args[2]; args[0] = a; args[1] = b;
        return rt_truthy(rt_call(ctx->fn, 2, args));
    }
    if ((a.tag == T_INT || a.tag == T_FLOAT) && (b.tag == T_INT || b.tag == T_FLOAT))
        return rt_cmp_num(a, b) == -1;
    if (a.tag == T_STR && b.tag == T_STR && a.u.s && b.u.s)
        return rt_str_cmp(a.u.s, b.u.s) < 0;
    rt_die_msg("table.sort comparison error");
    return false;
}
static void rt_sort_sift(Val* arr, int64_t root, int64_t n, RTSortCtx* ctx) {
    for (;;) {
        int64_t child = root * 2 + 1;
        if (child >= n) break;
        if (child + 1 < n && rt_sort_less(arr[child], arr[child + 1], ctx)) child++;
        if (!rt_sort_less(arr[root], arr[child], ctx)) break;
        Val tmp = arr[root]; arr[root] = arr[child]; arr[child] = tmp;
        root = child;
    }
}
static void rt_tbl_sort(Tbl* t, Val comp) {
    if (comp.tag != T_NIL && comp.tag != T_FUNC) rt_die_msg("table.sort expects a function comparator");
    int64_t n = t->arrlen;
    if (n < 2) return;
    if (t->arrkind != LU_ARR_VAL) rt_tbl_arr_to_val(t);
    RTSortCtx ctx; ctx.custom = (comp.tag == T_FUNC); ctx.fn = comp;
    for (int64_t start = n / 2 - 1; start >= 0; start--) rt_sort_sift(t->arr, start, n, &ctx);
    for (int64_t end = n - 1; end > 0; end--) {
        Val tmp = t->arr[0]; t->arr[0] = t->arr[end]; t->arr[end] = tmp;
        rt_sort_sift(t->arr, 0, end, &ctx);
    }
}
static Val rt_abs(Val v) { if (v.tag==T_INT) return rt_box_int(v.u.i < 0 ? (int64_t)(0 - (uint64_t)v.u.i) : v.u.i); if (v.tag==T_FLOAT) return rt_box_float(fabs(v.u.f)); rt_die_msg("math.abs expects number"); return rt_nil(); }
static Val rt_floor(Val v) { if (v.tag==T_INT) return v; if (v.tag==T_FLOAT) return rt_box_int(rt_floor_i(v.u.f)); rt_die_msg("math.floor expects number"); return rt_nil(); }
static Val rt_ceil(Val v) { if (v.tag==T_INT) return v; if (v.tag==T_FLOAT) return rt_box_int(rt_ceil_i(v.u.f)); rt_die_msg("math.ceil expects number"); return rt_nil(); }
static Val rt_tointeger(Val v) {
    if (v.tag == T_INT) return v;
    if (v.tag == T_FLOAT) {
        double d = v.u.f;
        if (isfinite(d) && d == floor(d) && d >= -9223372036854775808.0 && d < 9223372036854775808.0)
            return rt_box_int((int64_t)d);
        return rt_nil();
    }
    return rt_nil();
}
static Val rt_mathtype(Val v) {
    if (v.tag == T_INT) return rt_box_str(rt_str_lit("integer", 7));
    if (v.tag == T_FLOAT) return rt_box_str(rt_str_lit("float", 5));
    return rt_nil();
}
static Val rt_ult(Val a, Val b) {
    int64_t x = (a.tag == T_INT) ? a.u.i : (a.tag == T_FLOAT ? rt_double_to_int_checked(a.u.f, "number has no integer representation") : (rt_die_msg("math.ult expects integers"), (int64_t)0));
    int64_t y = (b.tag == T_INT) ? b.u.i : (b.tag == T_FLOAT ? rt_double_to_int_checked(b.u.f, "number has no integer representation") : (rt_die_msg("math.ult expects integers"), (int64_t)0));
    return rt_box_bool((uint64_t)x < (uint64_t)y);
}
static void rt_not_impl(const char* n) { fprintf(stderr, "runtime error: %s is not implemented\n", n); exit(1); }

/* ---------------- OS / IO / DLL / FFI runtime ---------------- */
static int rt_argc = 0;
static char** rt_argv = NULL;
static void rt_set_args(int argc, char** argv) { rt_argc = argc; rt_argv = argv; }

static Val rt_os_time(void) { return rt_box_int((int64_t)time(NULL)); }
static Val rt_os_clock(void) { return rt_box_float((double)clock() / (double)CLOCKS_PER_SEC); }
static Val rt_os_exit(Val code) { int c = 0; if (code.tag == T_INT) c = (int)code.u.i; else if (code.tag == T_FLOAT) c = (int)code.u.f; else if (code.tag == T_BOOL) c = code.u.b ? 1 : 0; exit(c); return rt_nil(); }
static Val rt_os_getenv(Val name) {
    Str* s = rt_unbox_s(name);
    const char* v = getenv((const char*)s->data);
    if (!v) return rt_nil();
    return rt_box_str(rt_str_lit(v, (int64_t)strlen(v)));
}
static Val rt_os_execute(Val cmd) {
    Str* s = rt_unbox_s(cmd);
    int r = system((const char*)s->data);
    return rt_box_int((int64_t)r);
}
static Val rt_os_remove(Val path) { Str* s = rt_unbox_s(path); return rt_box_bool(remove((const char*)s->data) == 0); }
static Val rt_os_rename(Val a, Val b) { Str* x = rt_unbox_s(a); Str* y = rt_unbox_s(b); return rt_box_bool(rename((const char*)x->data, (const char*)y->data) == 0); }
static Val rt_os_sleep(Val sec) { double d = rt_num_d(sec); if (d < 0) d = 0; 
#ifdef _WIN32
    Sleep((DWORD)(d * 1000.0));
#else
    usleep((useconds_t)(d * 1000000.0));
#endif
    return rt_nil(); }
static Val rt_os_getcwd(void) {
#ifdef _WIN32
    char buf[4096]; DWORD n = GetCurrentDirectoryA(sizeof(buf), buf);
    if (n == 0 || n >= sizeof(buf)) rt_die_msg("os.getcwd failed");
    return rt_box_str(rt_str_lit(buf, (int64_t)n));
#else
    char buf[4096];
    if (!getcwd(buf, sizeof(buf))) rt_die_msg("os.getcwd failed");
    return rt_box_str(rt_str_lit(buf, (int64_t)strlen(buf)));
#endif
}
static Val rt_os_platform(void) {
#if defined(_WIN32)
    return rt_box_str(rt_str_lit("windows", 7));
#elif defined(__APPLE__)
    return rt_box_str(rt_str_lit("macos", 5));
#elif defined(__linux__)
    return rt_box_str(rt_str_lit("linux", 5));
#elif defined(__FreeBSD__)
    return rt_box_str(rt_str_lit("freebsd", 7));
#else
    return rt_box_str(rt_str_lit("unix", 4));
#endif
}
static Val rt_os_args(void) {
    Tbl* t = rt_tbl_new();
    for (int i = 0; i < rt_argc; i++) {
        const char* a = rt_argv[i] ? rt_argv[i] : "";
        rt_tbl_set_i(t, i + 1, rt_box_str(rt_str_lit(a, (int64_t)strlen(a))));
    }
    return rt_box_table(t);
}

static Str* rt_slurp(FILE* f, int64_t limit) {
    size_t cap = 4096, len = 0;
    unsigned char* buf = (unsigned char*)malloc(cap);
    if (!buf) rt_die_msg("out of memory");
    for (;;) {
        if (len == cap) { cap *= 2; buf = (unsigned char*)realloc(buf, cap); if (!buf) rt_die_msg("out of memory"); }
        size_t want = cap - len;
        if (limit >= 0 && (int64_t)want > limit - (int64_t)len) want = (size_t)(limit - (int64_t)len);
        if (want == 0) break;
        size_t n = fread(buf + len, 1, want, f);
        if (n == 0) break;
        len += n;
        if (limit >= 0 && (int64_t)len >= limit) break;
    }
    Str* s = rt_str_lit((const char*)buf, (int64_t)len);
    free(buf);
    return s;
}
static Val rt_read_line(FILE* f) {
    size_t cap = 256, len = 0;
    unsigned char* buf = (unsigned char*)malloc(cap);
    if (!buf) rt_die_msg("out of memory");
    int c;
    while ((c = fgetc(f)) != EOF && c != '\n') {
        if (len + 1 >= cap) { cap *= 2; buf = (unsigned char*)realloc(buf, cap); if (!buf) rt_die_msg("out of memory"); }
        buf[len++] = (unsigned char)c;
    }
    if (c == EOF && len == 0) { free(buf); return rt_nil(); }
    if (len > 0 && buf[len-1] == '\r') len--;
    Str* s = rt_str_lit((const char*)buf, (int64_t)len);
    free(buf);
    return rt_box_str(s);
}
static Val rt_io_open(Val path, Val mode) {
    Str* p = rt_tostr(path); Str* m = rt_tostr(mode);
    FILE* f = fopen((const char*)p->data, (const char*)m->data);
    if (!f) return rt_nil();
    return rt_box_file(f);
}
static FILE* rt_file_get(Val fv, const char* what) {
    if (fv.tag != T_FILE || !fv.u.p || !*(void**)fv.u.p) rt_die_msg(what);
    return (FILE*)*(void**)fv.u.p;
}
static Val rt_io_close(Val fv) {
    if (fv.tag != T_FILE || !fv.u.p) return rt_box_bool(false);
    void** cell = (void**)fv.u.p;
    if (!*cell) return rt_box_bool(false);
    int r = fclose((FILE*)*cell);
    *cell = NULL;
    return rt_box_bool(r == 0);
}
static Val rt_io_flush(Val fv) {
    FILE* f = rt_file_get(fv, "io.flush expects an open file");
    return rt_box_bool(fflush(f) == 0);
}
static Val rt_io_read(Val fv, Val fmt) {
    FILE* f = rt_file_get(fv, "io.read expects an open file");
    if (fmt.tag == T_NIL) return rt_read_line(f);
    if (fmt.tag == T_INT) {
        int64_t n = fmt.u.i; if (n < 0) n = 0;
        if (n == 0) return rt_box_str(rt_str_lit("", 0));
        Str* s = rt_slurp(f, n);
        if (s->len == 0) return rt_nil();
        return rt_box_str(s);
    }
    Str* m = rt_tostr(fmt);
    const char* q = (const char*)m->data;
    if (m->len > 0 && q[0] == '*') q++;
    if (q[0] == 'a') return rt_box_str(rt_slurp(f, -1));
    return rt_read_line(f);
}
static Val rt_io_writestr(Val fv, Val s) {
    FILE* f = rt_file_get(fv, "io.write expects an open file");
    Str* str = rt_tostr(s);
    size_t n = fwrite(str->data, 1, (size_t)str->len, f);
    return rt_box_bool(n == (size_t)str->len);
}
static Val rt_io_readfile(Val path) {
    Str* p = rt_tostr(path);
    FILE* f = fopen((const char*)p->data, "rb");
    if (!f) return rt_nil();
    Str* s = rt_slurp(f, -1);
    fclose(f);
    return rt_box_str(s);
}
static Val rt_io_writefile(Val path, Val content) {
    Str* p = rt_tostr(path); Str* s = rt_tostr(content);
    FILE* f = fopen((const char*)p->data, "wb");
    if (!f) return rt_box_bool(false);
    size_t n = fwrite(s->data, 1, (size_t)s->len, f);
    int c = fclose(f);
    return rt_box_bool(n == (size_t)s->len && c == 0);
}

/* Dynamic library / FFI helpers */
static void* rt_dl_open(const char* name) {
#ifdef _WIN32
    return (void*)LoadLibraryA(name);
#else
    return dlopen(name, RTLD_NOW);
#endif
}
static void* rt_dl_sym(void* h, const char* name) {
#ifdef _WIN32
    return (void*)GetProcAddress((HMODULE)h, name);
#else
    return dlsym(h, name);
#endif
}
static void rt_dl_close(void* h) {
    if (!h) return;
#ifdef _WIN32
    FreeLibrary((HMODULE)h);
#else
    dlclose(h);
#endif
}
static Val rt_ffi_load(Val name) {
    Str* s = rt_unbox_s(name);
    void* h = rt_dl_open((const char*)s->data);
    if (!h) return rt_nil();
    return rt_box_lib(h);
}
static Val rt_ffi_sym(Val lib, Val name) {
    if (lib.tag != T_LIB || !lib.u.p || !*(void**)lib.u.p) rt_die_msg("ffi.sym expects a loaded library");
    Str* s = rt_unbox_s(name);
    void* p = rt_dl_sym(*(void**)lib.u.p, (const char*)s->data);
    if (!p) return rt_nil();
    return rt_box_ptr(p);
}
static void rt_ffi_close(Val lib) {
    if (lib.tag != T_LIB || !lib.u.p) return;
    void** cell = (void**)lib.u.p;
    if (*cell) { rt_dl_close(*cell); *cell = NULL; }
}
static int64_t rt_ffi_arg(Val v) {
    switch (v.tag) {
    case T_INT: return v.u.i;
    case T_FLOAT: return (int64_t)v.u.f;
    case T_BOOL: return v.u.b ? 1 : 0;
    case T_STR: return (int64_t)(intptr_t)v.u.s->data;
    case T_PTR: return (int64_t)(intptr_t)v.u.p;
    case T_FILE: case T_LIB: return (int64_t)(intptr_t)(v.u.p ? *(void**)v.u.p : NULL);
    default: return 0;
    }
}
typedef int64_t (*rt_ffi_fn6)(int64_t, int64_t, int64_t, int64_t, int64_t, int64_t);
static Val rt_ffi_call_i(Val fn, int argc, Val* argv) {
    if (fn.tag != T_PTR || !fn.u.p) rt_die_msg("ffi.call_i expects a function pointer");
    int64_t a[6] = {0,0,0,0,0,0};
    for (int i = 0; i < argc && i < 6; i++) a[i] = rt_ffi_arg(argv[i]);
    rt_ffi_fn6 f = (rt_ffi_fn6)fn.u.p;
    return rt_box_int(f(a[0], a[1], a[2], a[3], a[4], a[5]));
}
typedef double (*rt_ffi_d4)(double, double, double, double);
static Val rt_ffi_call_d(Val fn, int argc, Val* argv) {
    if (fn.tag != T_PTR || !fn.u.p) rt_die_msg("ffi.call_d expects a function pointer");
    double a[4] = {0,0,0,0};
    for (int i = 0; i < argc && i < 4; i++) a[i] = rt_num_d(argv[i]);
    rt_ffi_d4 f = (rt_ffi_d4)fn.u.p;
    return rt_box_float(f(a[0], a[1], a[2], a[3]));
}

/* ---------------- string.format ---------------- */
static void rt_sb_append(char** buf, size_t* len, size_t* cap, const char* p, size_t n) {
    if (n > (64u << 20) || *len > (64u << 20) - n) rt_die_msg("formatted string too long");
    if (*len + n + 1 > *cap) {
        size_t nc = *cap ? *cap : 64;
        while (nc < *len + n + 1) {
            if (nc > (64u << 20)) { nc = 64u << 20; break; }
            nc *= 2;
        }
        char* nb = (char*)realloc(*buf, nc);
        if (!nb) rt_die_msg("out of memory");
        *buf = nb; *cap = nc;
    }
    if (n) memcpy(*buf + *len, p, n);
    *len += n;
    (*buf)[*len] = 0;
}
static Val rt_fmt_int(Val v, const char* what) {
    if (v.tag == T_INT) return v;
    if (v.tag == T_FLOAT) return rt_box_int(rt_double_to_int_checked(v.u.f, "number has no integer representation"));
    rt_die_msg(what);
    return rt_nil();
}
static Str* rt_str_format(Str* fmt, int argc, Val* argv) {
    char* out = NULL; size_t len = 0, cap = 0;
    int ai = 0;
    for (int64_t i = 0; i < fmt->len; i++) {
        unsigned char c = fmt->data[i];
        if (c != '%') { rt_sb_append(&out, &len, &cap, (const char*)&c, 1); continue; }
        i++;
        if (i >= fmt->len) rt_die_msg("invalid format string (trailing %)");
        if (fmt->data[i] == '%') { char pc = '%'; rt_sb_append(&out, &len, &cap, &pc, 1); continue; }
        bool fminus = false, fplus = false, fspace = false, fhash = false, fzero = false;
        int64_t j = i;
        for (; j < fmt->len; j++) {
            char f = (char)fmt->data[j];
            if (f == '-') fminus = true;
            else if (f == '+') fplus = true;
            else if (f == ' ') fspace = true;
            else if (f == '#') fhash = true;
            else if (f == '0') fzero = true;
            else break;
        }
        int width = 0; bool hasWidth = false;
        for (; j < fmt->len && fmt->data[j] >= '0' && fmt->data[j] <= '9'; j++) {
            hasWidth = true; width = width * 10 + (fmt->data[j] - '0');
            if (width > 10000) rt_die_msg("format width too large");
        }
        bool hasPrec = false; int prec = 0;
        if (j < fmt->len && fmt->data[j] == '.') {
            j++; hasPrec = true;
            for (; j < fmt->len && fmt->data[j] >= '0' && fmt->data[j] <= '9'; j++) {
                prec = prec * 10 + (fmt->data[j] - '0');
                if (prec > 10000) rt_die_msg("format precision too large");
            }
        }
        if (j >= fmt->len) rt_die_msg("invalid format string");
        char conv = (char)fmt->data[j];
        if (conv == 'h' || conv == 'l' || conv == 'L' || conv == 'z' || conv == 't' || conv == 'j') rt_die_msg("length modifiers are not supported in string.format");
        i = j;
        if (ai >= argc) rt_die_msg("not enough arguments for format");
        Val v = argv[ai++];
        if (conv == 's') {
            Str* s = rt_tostr(v);
            int64_t n = s->len;
            if (hasPrec && (int64_t)prec < n) n = prec;
            int64_t pad = (hasWidth && (int64_t)width > n) ? (int64_t)width - n : 0;
            char sp = ' ';
            if (!fminus) for (int64_t k = 0; k < pad; k++) rt_sb_append(&out, &len, &cap, &sp, 1);
            rt_sb_append(&out, &len, &cap, (const char*)s->data, (size_t)n);
            if (fminus) for (int64_t k = 0; k < pad; k++) rt_sb_append(&out, &len, &cap, &sp, 1);
            continue;
        }
        if (conv == 'q') {
            Str* s = (v.tag == T_STR && v.u.s) ? v.u.s : rt_tostr(v);
            char q = '"'; rt_sb_append(&out, &len, &cap, &q, 1);
            for (int64_t k = 0; k < s->len; k++) {
                unsigned char b = s->data[k];
                if (b == '"') { rt_sb_append(&out, &len, &cap, "\\\"", 2); }
                else if (b == '\\') { rt_sb_append(&out, &len, &cap, "\\\\", 2); }
                else if (b == '\n') { rt_sb_append(&out, &len, &cap, "\\n", 2); }
                else if (b == '\r') { rt_sb_append(&out, &len, &cap, "\\r", 2); }
                else if (b == '\t') { rt_sb_append(&out, &len, &cap, "\\t", 2); }
                else if (b < 32 || b == 127) {
                    char esc[5]; esc[0] = '\\'; esc[1] = (char)('0' + (b / 100)); esc[2] = (char)('0' + ((b / 10) % 10)); esc[3] = (char)('0' + (b % 10)); esc[4] = 0;
                    rt_sb_append(&out, &len, &cap, esc, 4);
                } else {
                    char ch = (char)b; rt_sb_append(&out, &len, &cap, &ch, 1);
                }
            }
            rt_sb_append(&out, &len, &cap, &q, 1);
            continue;
        }
        char spec[64]; int sp = 0;
        spec[sp++] = '%';
        if (fminus) spec[sp++] = '-';
        if (fplus) spec[sp++] = '+';
        if (fspace) spec[sp++] = ' ';
        if (fhash) spec[sp++] = '#';
        if (fzero) spec[sp++] = '0';
        if (hasWidth) sp += snprintf(spec + sp, sizeof(spec) - (size_t)sp, "%d", width);
        if (hasPrec) sp += snprintf(spec + sp, sizeof(spec) - (size_t)sp, ".%d", prec);
        int n = 0;
        if (conv == 'd' || conv == 'i') {
            int64_t iv = rt_fmt_int(v, "string.format %d expects a number").u.i;
            spec[sp++] = 'l'; spec[sp++] = 'l'; spec[sp++] = 'd'; spec[sp] = 0;
            n = snprintf(NULL, 0, spec, (long long)iv);
            if (n < 0) rt_die_msg("format error");
            char* b = (char*)malloc((size_t)n + 1); if (!b) rt_die_msg("out of memory");
            snprintf(b, (size_t)n + 1, spec, (long long)iv);
            rt_sb_append(&out, &len, &cap, b, (size_t)n); free(b);
        } else if (conv == 'u' || conv == 'o' || conv == 'x' || conv == 'X') {
            int64_t iv = rt_fmt_int(v, "string.format expects a number").u.i;
            spec[sp++] = 'l'; spec[sp++] = 'l'; spec[sp++] = conv; spec[sp] = 0;
            n = snprintf(NULL, 0, spec, (unsigned long long)iv);
            if (n < 0) rt_die_msg("format error");
            char* b = (char*)malloc((size_t)n + 1); if (!b) rt_die_msg("out of memory");
            snprintf(b, (size_t)n + 1, spec, (unsigned long long)iv);
            rt_sb_append(&out, &len, &cap, b, (size_t)n); free(b);
        } else if (conv == 'f' || conv == 'F' || conv == 'e' || conv == 'E' || conv == 'g' || conv == 'G') {
            double dv = rt_num_d(v);
            spec[sp++] = conv; spec[sp] = 0;
            n = snprintf(NULL, 0, spec, dv);
            if (n < 0) rt_die_msg("format error");
            char* b = (char*)malloc((size_t)n + 1); if (!b) rt_die_msg("out of memory");
            snprintf(b, (size_t)n + 1, spec, dv);
            rt_sb_append(&out, &len, &cap, b, (size_t)n); free(b);
        } else if (conv == 'c') {
            int64_t iv = rt_fmt_int(v, "string.format %c expects a number").u.i;
            spec[sp++] = 'c'; spec[sp] = 0;
            int ch = (int)(unsigned char)iv;
            n = snprintf(NULL, 0, spec, ch);
            if (n < 0) rt_die_msg("format error");
            char* b = (char*)malloc((size_t)n + 1); if (!b) rt_die_msg("out of memory");
            snprintf(b, (size_t)n + 1, spec, ch);
            rt_sb_append(&out, &len, &cap, b, (size_t)n); free(b);
        } else {
            rt_die_msg("invalid format conversion");
        }
    }
    if (!out) { out = (char*)malloc(1); if (!out) rt_die_msg("out of memory"); out[0] = 0; }
    Str* res = rt_str_lit(out, (int64_t)len);
    free(out);
    return res;
}
`

type cgen struct {
	r *resolver

	strMap  map[string]int
	strList []string
	litDecl *strings.Builder

	protos *strings.Builder
	funcsB *strings.Builder
	wrapsB *strings.Builder
	envsB  *strings.Builder

	out         *strings.Builder
	curFn       *FuncInfo
	mainBody    strings.Builder
	body        *strings.Builder
	indent      int
	tempN       int
	labelN      int
	loopStack   []cLoop
	envInitDone bool
}

func (g *cgen) line(format string, args ...any) {
	g.body.WriteString(strings.Repeat("    ", g.indent))
	fmt.Fprintf(g.body, format, args...)
	g.body.WriteByte('\n')
}

func (g *cgen) internStr(s string) int {
	if i, ok := g.strMap[s]; ok {
		return i
	}
	i := len(g.strList)
	g.strList = append(g.strList, s)
	g.strMap[s] = i
	fmt.Fprintf(g.litDecl, "static Str* SL_%d;\n", i)
	return i
}

func (g *cgen) strLit(s string) string {
	i := g.internStr(s)
	return fmt.Sprintf("SL_%d", i)
}

func cEscapeBytes(s string) string {
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\\':
			sb.WriteString("\\\\")
		case c == '"':
			sb.WriteString("\\\"")
		case c == '\n':
			sb.WriteString("\\n")
		case c == '\r':
			sb.WriteString("\\r")
		case c == '\t':
			sb.WriteString("\\t")
		case c >= 32 && c < 127:
			sb.WriteByte(c)
		default:
			fmt.Fprintf(&sb, "\\%03o", c)
		}
	}
	return sb.String()
}

// C type names
func cType(t Type) string {
	switch t.K {
	case KInt:
		return "int64_t"
	case KFloat:
		return "double"
	case KBool:
		return "bool"
	case KString:
		return "Str*"
	case KTable:
		return "Tbl*"
	case KFunc:
		return "Clo*"
	case KNil, KAny, KUnknown:
		return "Val"
	}
	return "Val"
}

func (g *cgen) newTemp(ct string) string {
	g.tempN++
	name := fmt.Sprintf("t%d", g.tempN)
	g.line("%s %s;", ct, name)
	return name
}

func (g *cgen) newArray(ct string, n int) string {
	g.tempN++
	name := fmt.Sprintf("t%d", g.tempN)
	g.line("%s %s[%d];", ct, name, n)
	return name
}

func (g *cgen) envType(fn *FuncInfo) string { return fmt.Sprintf("Env_%d", fn.ID) }

// symLValue returns the C lvalue expression for a symbol.
func (g *cgen) symLValue(sym *Symbol) string {
	if sym.IsGlobal {
		return fmt.Sprintf("g_%d", sym.GSlot)
	}
	if sym.Captured {
		return g.capturedAccess(sym)
	}
	return fmt.Sprintf("v_%d", sym.ID)
}

// capturedSlot returns the lvalue of the pointer-sized cell slot for a
// captured variable in its owning environment.
func (g *cgen) capturedSlot(sym *Symbol) string {
	// walk from the current function's environment up to sym.Owner
	cur := g.curFn
	if cur == sym.Owner {
		return fmt.Sprintf("myenv->s%d", sym.EnvSlot)
	}
	var expr string
	var f *FuncInfo
	if !cur.EnvAlloc {
		// Leaf function: parent_env IS the parent's environment object.
		parent := cur.Parent
		expr = fmt.Sprintf("((%s*)parent_env)", g.envType(parent))
		f = parent
	} else {
		expr = "myenv"
		f = cur
	}
	for f != sym.Owner {
		parent := f.Parent
		expr = fmt.Sprintf("((%s*)%s->parent)", g.envType(parent), expr)
		f = parent
	}
	return fmt.Sprintf("%s->s%d", expr, sym.EnvSlot)
}

func (g *cgen) capturedAccess(sym *Symbol) string {
	return fmt.Sprintf("(*%s)", g.capturedSlot(sym))
}

func boxExpr(expr string, t Type) string {
	switch t.K {
	case KAny:
		return expr
	case KInt:
		return fmt.Sprintf("rt_box_int(%s)", expr)
	case KFloat:
		return fmt.Sprintf("rt_box_float(%s)", expr)
	case KBool:
		return fmt.Sprintf("rt_box_bool(%s)", expr)
	case KString:
		return fmt.Sprintf("rt_box_str(%s)", expr)
	case KTable:
		return fmt.Sprintf("rt_box_table(%s)", expr)
	case KFunc:
		return fmt.Sprintf("rt_box_func(%s)", expr)
	case KNil, KUnknown:
		return "rt_nil()"
	}
	return expr
}

func unboxExpr(expr string, t Type) string {
	switch t.K {
	case KInt:
		return fmt.Sprintf("rt_unbox_i(%s)", expr)
	case KFloat:
		return fmt.Sprintf("rt_unbox_f(%s)", expr)
	case KBool:
		return fmt.Sprintf("rt_unbox_b(%s)", expr)
	case KString:
		return fmt.Sprintf("rt_unbox_s(%s)", expr)
	case KTable:
		return fmt.Sprintf("rt_unbox_t(%s)", expr)
	case KFunc:
		return fmt.Sprintf("rt_unbox_fn(%s)", expr)
	default:
		return expr
	}
}

// coerce converts a C expression from type from to type to.
func (g *cgen) coerce(expr string, from, to Type) string {
	if to.K == KAny || to.K == KUnknown {
		return boxExpr(expr, from)
	}
	if from.K == KAny || from.K == KUnknown {
		return unboxExpr(expr, to)
	}
	if from.K == to.K {
		return expr
	}
	if from.K == KInt && to.K == KFloat {
		return fmt.Sprintf("((double)(%s))", expr)
	}
	if from.K == KFloat && to.K == KInt {
		return fmt.Sprintf("((int64_t)(%s))", expr)
	}
	if from.K == KNil {
		switch to.K {
		case KInt:
			return "((rt_die_msg(\"type error: nil is not an integer\"), (int64_t)0))"
		case KFloat:
			return "((rt_die_msg(\"type error: nil is not a number\"), 0.0))"
		case KBool:
			return "((rt_die_msg(\"type error: nil is not a boolean\"), false))"
		case KString:
			return "((rt_die_msg(\"type error: nil is not a string\"), (Str*)NULL))"
		case KTable:
			return "((rt_die_msg(\"type error: nil is not a table\"), (Tbl*)NULL))"
		case KFunc:
			return "((rt_die_msg(\"type error: nil is not a function\"), (Clo*)NULL))"
		default:
			return "NULL"
		}
	}
	if to.K == KAny {
		return boxExpr(expr, from)
	}
	return expr
}

// isConstC returns true for operands that are safe to use as rvalues directly.
func (g *cgen) tempValue(expr string, t Type) string {
	name := g.newTemp(cType(t))
	g.line("%s = %s;", name, expr)
	return name
}

// stableExpr reports whether a generated C expression is an immutable literal
// or a single-assignment temporary, so snapshotting it would only add noise.
func stableExpr(expr string) bool {
	if expr == "" {
		return false
	}
	switch expr {
	case "true", "false", "NAN", "INFINITY", "INT64_MIN", "INT64_MAX", "rt_nil()":
		return true
	}
	if strings.HasPrefix(expr, "INT64_C(") && strings.HasSuffix(expr, ")") {
		return true
	}
	if strings.HasPrefix(expr, "SL_") {
		ok := len(expr) > 3
		for i := 3; i < len(expr); i++ {
			if expr[i] < '0' || expr[i] > '9' {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	if len(expr) > 1 && expr[0] == 't' {
		ok := true
		for i := 1; i < len(expr); i++ {
			if expr[i] < '0' || expr[i] > '9' {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

// snap materializes a C expression into a fresh temporary immediately so that
// later side effects cannot change the value observed by earlier operands.
func (g *cgen) snap(expr string, t Type) string {
	if stableExpr(expr) {
		return expr
	}
	name := g.newTemp(cType(t))
	g.line("%s = %s;", name, expr)
	return name
}

// newCapturedCell allocates a fresh heap cell for a captured variable
// declaration and stores the cell pointer into the owning env slot.
func (g *cgen) newCapturedCell(sym *Symbol) string {
	ct := cType(sym.Type)
	cell := g.newTemp(ct + "*")
	g.line("%s = (%s*)gc_calloc(1, sizeof(%s));", cell, ct, ct)
	g.line("%s = %s;", g.capturedSlot(sym), cell)
	return cell
}

func (g *cgen) loopCtx() (int, int) {
	g.labelN++
	return g.labelN * 2, g.labelN*2 + 1
}

// generate builds the complete C file.
func (g *cgen) generate() (string, error) {
	// Env structs for functions that allocate an environment. Captured slots
	// are pointers to heap cells so closures can snapshot env slots by value
	// while still sharing mutation of outer variables.
	for _, fn := range g.r.funcs {
		if !fn.EnvAlloc {
			continue
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "typedef struct %s { void* parent;", g.envType(fn))
		for _, sym := range fn.OwnCaptured {
			fmt.Fprintf(&sb, " %s* s%d;", cType(sym.Type), sym.EnvSlot)
		}
		fmt.Fprintf(&sb, " } %s;\n", g.envType(fn))
		g.envsB.WriteString(sb.String())
	}
	// Forward declarations of functions & wrappers.
	for _, fn := range g.r.funcs {
		if fn.IsMain {
			continue
		}
		g.cFuncProto(fn)
		g.cWrapProto(fn)
	}
	// Globals.
	var globals strings.Builder
	for _, gl := range g.r.globalList {
		fmt.Fprintf(&globals, "static %s g_%d;\n", cType(gl.Type), gl.GSlot)
	}
	// Generate bodies.
	for _, fn := range g.r.funcs {
		if fn.IsMain {
			continue
		}
		if err := g.genFunc(fn); err != nil {
			return "", err
		}
	}
	// Static closures are intentionally not emitted: each closure evaluation
	// allocates a fresh Clo so closure identity matches Lua semantics.
	var closures strings.Builder
	// Main.
	mainFn := g.r.mainFn
	g.curFn = mainFn
	var mbuild strings.Builder
	g.body = &mbuild
	g.indent = 0
	// declare locals of main
	g.declareLocals(mainFn)
	if mainFn.EnvAlloc {
		g.line("%s* myenv = (%s*)gc_calloc(1, sizeof(%s));", g.envType(mainFn), g.envType(mainFn), g.envType(mainFn))
		g.line("myenv->parent = NULL;")
		g.captureParams(mainFn)
	}
	for _, st := range mainFn.Body {
		if err := g.genStmt(st); err != nil {
			return "", err
		}
	}
	// assemble
	var out strings.Builder
	out.WriteString(cRuntime)
	out.WriteString("\n")
	out.WriteString(g.envsB.String())
	out.WriteString("\n")
	out.WriteString(g.litDecl.String())
	out.WriteString("\n")
	out.WriteString(g.protos.String())
	out.WriteString(g.wrapsB.String()) // wrapper definitions (declared after protos?) appended below properly
	out.WriteString(globals.String())
	// Note: wrapsB currently only has definitions generated later; we generate wrappers now.
	out.Reset()
	// Rebuild in the right order.
	var wrapsDefs strings.Builder
	for _, fn := range g.r.funcs {
		if fn.IsMain {
			continue
		}
		g.genWrapper(fn, &wrapsDefs)
	}
	out.WriteString(cRuntime)
	out.WriteString("\n")
	out.WriteString(g.envsB.String())
	out.WriteString("\n")
	out.WriteString(g.litDecl.String())
	out.WriteString("\n")
	out.WriteString(g.protos.String())
	out.WriteString("\n")
	out.WriteString(globals.String())
	out.WriteString("\n")
	out.WriteString(closures.String())
	out.WriteString("\n")
	out.WriteString(g.funcsB.String())
	out.WriteString("\n")
	out.WriteString(wrapsDefs.String())
	out.WriteString("\nLU_OPT_ATTR int main(int argc, char** argv) {\n")
	out.WriteString("    gc_init(__builtin_frame_address(0));\n")
	out.WriteString("    rt_set_args(argc, argv);\n")
	// Register all generated static roots (literal pointers + typed globals).
	for i := range g.strList {
		fmt.Fprintf(&out, "    gc_add_root(&SL_%d, sizeof(SL_%d));\n", i, i)
	}
	for _, gl := range g.r.globalList {
		fmt.Fprintf(&out, "    gc_add_root(&g_%d, sizeof(g_%d));\n", gl.GSlot, gl.GSlot)
	}
	for i, s := range g.strList {
		fmt.Fprintf(&out, "    SL_%d = rt_str_lit(\"%s\", %d);\n", i, cEscapeBytes(s), len(s))
	}
	out.WriteString(mbuild.String())
	out.WriteString("    return 0;\n}\n")
	return out.String(), nil
}

func (g *cgen) cFuncProto(fn *FuncInfo) {
	g.protos.WriteString(g.cFuncSignature(fn) + ";\n")
}

func (g *cgen) cFuncSignature(fn *FuncInfo) string {
	params := []string{"void* parent_env"}
	for i, p := range fn.Params {
		_ = i
		params = append(params, fmt.Sprintf("%s p_%d", cType(p.Type), p.ID))
	}
	if fn.VarargSym != nil {
		params = append(params, fmt.Sprintf("%s p_%d", cType(fn.VarargSym.Type), fn.VarargSym.ID))
	}
	ret := cType(fn.ReturnType)
	if fn.ReturnType.K == KNil || fn.ReturnType.K == KUnknown {
		ret = "Val"
	}
	return fmt.Sprintf("static %s LU_OPT_ATTR fn_%d(%s)", ret, fn.ID, strings.Join(params, ", "))
}

func (g *cgen) cWrapProto(fn *FuncInfo) {
	g.protos.WriteString(fmt.Sprintf("static Val wrap_%d(void*, int, Val*);\n", fn.ID))
}

func (g *cgen) declareLocals(fn *FuncInfo) {
	for _, s := range fn.Locals {
		if s.Captured || s.IsGlobal {
			continue
		}
		if s.Param || s.Vararg {
			continue
		}
		g.line("%s v_%d;", cType(s.Type), s.ID)
	}
}

func (g *cgen) captureParams(fn *FuncInfo) {
	for _, s := range fn.Locals {
		if s.Captured && (s.Param || s.Vararg) {
			ct := cType(s.Type)
			cell := g.newTemp(ct + "*")
			g.line("%s = (%s*)gc_calloc(1, sizeof(%s));", cell, ct, ct)
			// s.Owner == fn here, so the slot lives directly in myenv.
			g.line("myenv->s%d = %s;", s.EnvSlot, cell)
			g.line("*%s = p_%d;", cell, s.ID)
		}
	}
}

func (g *cgen) genFunc(fn *FuncInfo) error {
	g.curFn = fn
	g.funcsB.WriteString(g.cFuncSignature(fn) + " {\n")
	var body strings.Builder
	g.body = &body
	g.indent = 1
	g.tempN = 0
	g.labelN = 0
	g.loopStack = nil
	// Non-captured params get local variable aliases.
	for _, s := range fn.Locals {
		if (s.Param || s.Vararg) && !s.Captured && !s.IsGlobal {
			g.line("%s v_%d = p_%d;", cType(s.Type), s.ID, s.ID)
		}
	}
	g.declareLocals(fn)
	if fn.EnvAlloc {
		g.line("%s* myenv = (%s*)gc_calloc(1, sizeof(%s));", g.envType(fn), g.envType(fn), g.envType(fn))
		g.line("myenv->parent = parent_env;")
		g.captureParams(fn)
	}
	g.line("(void)parent_env;")
	bodySrc := fn.Body
	if fn.Lit != nil {
		bodySrc = fn.Lit.Body
	}
	for _, st := range bodySrc {
		if err := g.genStmt(st); err != nil {
			return err
		}
	}
	// Implicit fallthrough return. Functions that may fall through were joined
	// with nil during inference and use boxed Val returns; concrete return
	// functions cannot reach here, so fail loudly rather than returning NULL.
	if fn.ReturnType.K == KNil || fn.ReturnType.K == KAny || fn.ReturnType.K == KUnknown {
		g.line("return rt_nil();")
	} else {
		g.line("rt_die_msg(\"function ended without returning a value\");")
		switch fn.ReturnType.K {
		case KFloat:
			g.line("return 0.0;")
		case KBool:
			g.line("return false;")
		case KString, KTable, KFunc:
			g.line("return NULL;")
		default:
			g.line("return 0;")
		}
	}
	g.funcsB.WriteString(body.String())
	g.funcsB.WriteString("}\n\n")
	return nil
}

func (g *cgen) genWrapper(fn *FuncInfo, out *strings.Builder) {
	// Wrapper is generated into a temporary body builder, then appended.
	var body strings.Builder
	savedBody := g.body
	savedIndent := g.indent
	savedTemp := g.tempN
	savedLabel := g.labelN
	savedLoops := g.loopStack
	savedFn := g.curFn
	g.curFn = fn
	g.body = &body
	g.indent = 1
	g.tempN = 0
	g.labelN = 0
	g.loopStack = nil
	fmt.Fprintf(out, "static Val wrap_%d(void* penv, int argc, Val* argv) {\n", fn.ID)
	nslots := len(fn.Params)
	if fn.VarargSym != nil {
		nslots++
	}
	var args []string
	for i := 0; i < nslots; i++ {
		var sym *Symbol
		if i < len(fn.Params) {
			sym = fn.Params[i]
		} else {
			sym = fn.VarargSym
		}
		ct := cType(sym.Type)
		valName := g.newTemp(ct)
		concrete := sym.Type.K == KInt || sym.Type.K == KFloat || sym.Type.K == KBool ||
			sym.Type.K == KString || sym.Type.K == KTable || sym.Type.K == KFunc
		if concrete {
			g.line("if (argc <= %d) rt_die_msg(\"missing required argument\");", i)
			g.line("%s = %s;", valName, unboxExpr(fmt.Sprintf("argv[%d]", i), sym.Type))
		} else {
			g.line("%s = %s;", valName, cDefaultC(sym.Type))
			g.line("if (argc > %d) %s = %s;", i, valName, unboxExpr(fmt.Sprintf("argv[%d]", i), sym.Type))
		}
		args = append(args, valName)
	}
	callArgs := append([]string{"penv"}, args...)
	retT := fn.ReturnType
	if retT.K == KNil || retT.K == KUnknown {
		retT = Type{K: KNil}
	}
	if retT.K == KAny {
		g.line("Val r = fn_%d(%s);", fn.ID, strings.Join(callArgs, ", "))
		g.line("return r;")
	} else if retT.K == KNil {
		g.line("fn_%d(%s);", fn.ID, strings.Join(callArgs, ", "))
		g.line("return rt_nil();")
	} else {
		g.line("%s r = fn_%d(%s);", cType(retT), fn.ID, strings.Join(callArgs, ", "))
		g.line("return %s;", boxExpr("r", retT))
	}
	body.WriteString("}\n\n")
	out.WriteString(body.String())
	g.body = savedBody
	g.indent = savedIndent
	g.tempN = savedTemp
	g.labelN = savedLabel
	g.loopStack = savedLoops
	g.curFn = savedFn
}

func cDefaultC(t Type) string {
	switch t.K {
	case KInt:
		return "0"
	case KFloat:
		return "0.0"
	case KBool:
		return "false"
	case KString, KTable, KFunc:
		return "NULL"
	case KNil, KAny, KUnknown:
		return "rt_nil()"
	}
	return "rt_nil()"
}

// ---------------- expressions ----------------

// constVal is a compile-time constant produced by evalConst.
type constKind uint8

const (
	ckInt constKind = iota + 1
	ckFloat
	ckBool
	ckString
	ckNil
)

type constVal struct {
	k constKind
	i int64
	f float64
	b bool
	s string
}

func constTruthy(c constVal) bool {
	return !(c.k == ckNil || (c.k == ckBool && !c.b))
}

func constNum(c constVal) (float64, bool) {
	switch c.k {
	case ckInt:
		return float64(c.i), true
	case ckFloat:
		return c.f, true
	}
	return 0, false
}

func constFmod(x, y float64) float64 {
	r := math.Mod(x, y)
	if r != 0 && ((r < 0) != (y < 0)) {
		r += y
	}
	if r == 0 {
		r = 0
	}
	return r
}

// evalConst evaluates side-effect-free literal expressions at compile time.
func evalConst(e ast.Expr) (constVal, bool) {
	switch x := e.(type) {
	case *ast.IntLit:
		return constVal{k: ckInt, i: x.Value}, true
	case *ast.FloatLit:
		return constVal{k: ckFloat, f: x.Value}, true
	case *ast.StringLit:
		return constVal{k: ckString, s: x.Value}, true
	case *ast.BoolLit:
		return constVal{k: ckBool, b: x.Value}, true
	case *ast.NilLit:
		return constVal{k: ckNil}, true
	case *ast.ParenExpr:
		return evalConst(x.X)
	case *ast.UnaryExpr:
		c, ok := evalConst(x.X)
		if !ok {
			return constVal{}, false
		}
		switch x.Op {
		case "-":
			if c.k == ckInt {
				return constVal{k: ckInt, i: int64(0 - uint64(c.i))}, true
			}
			if c.k == ckFloat {
				return constVal{k: ckFloat, f: -c.f}, true
			}
		case "~":
			if c.k == ckInt {
				return constVal{k: ckInt, i: ^c.i}, true
			}
		case "not":
			return constVal{k: ckBool, b: !constTruthy(c)}, true
		case "#":
			if c.k == ckString {
				return constVal{k: ckInt, i: int64(len(c.s))}, true
			}
		}
	case *ast.BinaryExpr:
		l, ok := evalConst(x.Left)
		if !ok {
			return constVal{}, false
		}
		r, ok := evalConst(x.Right)
		if !ok {
			return constVal{}, false
		}
		if x.Op == "and" || x.Op == "or" {
			if x.Op == "and" {
				if !constTruthy(l) {
					return l, true
				}
				return r, true
			}
			if constTruthy(l) {
				return l, true
			}
			return r, true
		}
		switch x.Op {
		case "+", "-", "*":
			if l.k == ckInt && r.k == ckInt {
				switch x.Op {
				case "+":
					return constVal{k: ckInt, i: int64(uint64(l.i) + uint64(r.i))}, true
				case "-":
					return constVal{k: ckInt, i: int64(uint64(l.i) - uint64(r.i))}, true
				case "*":
					return constVal{k: ckInt, i: int64(uint64(l.i) * uint64(r.i))}, true
				}
			}
			lf, lfok := constNum(l)
			rf, rfok := constNum(r)
			if lfok && rfok {
				switch x.Op {
				case "+":
					return constVal{k: ckFloat, f: lf + rf}, true
				case "-":
					return constVal{k: ckFloat, f: lf - rf}, true
				case "*":
					return constVal{k: ckFloat, f: lf * rf}, true
				}
			}
		case "/":
			lf, lfok := constNum(l)
			rf, rfok := constNum(r)
			if lfok && rfok {
				return constVal{k: ckFloat, f: lf / rf}, true
			}
		case "//":
			if l.k == ckInt && r.k == ckInt {
				if r.i == 0 {
					return constVal{}, false
				}
				a, b := l.i, r.i
				if a == math.MinInt64 && b == -1 {
					return constVal{k: ckInt, i: math.MinInt64}, true
				}
				q := a / b
				if a%b != 0 && (a < 0) != (b < 0) {
					q--
				}
				return constVal{k: ckInt, i: q}, true
			}
			lf, lfok := constNum(l)
			rf, rfok := constNum(r)
			if lfok && rfok {
				return constVal{k: ckFloat, f: math.Floor(lf / rf)}, true
			}
		case "%":
			if l.k == ckInt && r.k == ckInt {
				if r.i == 0 {
					return constVal{}, false
				}
				a, b := l.i, r.i
				if a == math.MinInt64 && b == -1 {
					return constVal{k: ckInt, i: 0}, true
				}
				rem := a % b
				if rem != 0 && (rem < 0) != (b < 0) {
					rem += b
				}
				return constVal{k: ckInt, i: rem}, true
			}
			lf, lfok := constNum(l)
			rf, rfok := constNum(r)
			if lfok && rfok {
				return constVal{k: ckFloat, f: constFmod(lf, rf)}, true
			}
		case "^":
			lf, lfok := constNum(l)
			rf, rfok := constNum(r)
			if lfok && rfok {
				return constVal{k: ckFloat, f: math.Pow(lf, rf)}, true
			}
		case "&", "|", "~", "<<", ">>":
			if l.k == ckInt && r.k == ckInt {
				switch x.Op {
				case "&":
					return constVal{k: ckInt, i: l.i & r.i}, true
				case "|":
					return constVal{k: ckInt, i: l.i | r.i}, true
				case "~":
					return constVal{k: ckInt, i: l.i ^ r.i}, true
				case "<<":
					return constVal{k: ckInt, i: luShl(l.i, r.i)}, true
				case ">>":
					return constVal{k: ckInt, i: luShr(l.i, r.i)}, true
				}
			}
		case "..":
			if l.k == ckString && r.k == ckString {
				return constVal{k: ckString, s: l.s + r.s}, true
			}
		case "==", "~=", "<", "<=", ">", ">=":
			if x.Op == "==" || x.Op == "~=" {
				eq, ok := constEq(l, r)
				if !ok {
					return constVal{}, false
				}
				if x.Op == "~=" {
					eq = !eq
				}
				return constVal{k: ckBool, b: eq}, true
			}
			cmp, ok := constCompare(l, r)
			if !ok {
				return constVal{}, false
			}
			var b bool
			switch x.Op {
			case "<":
				b = cmp < 0
			case "<=":
				b = cmp <= 0
			case ">":
				b = cmp > 0
			case ">=":
				b = cmp >= 0
			}
			return constVal{k: ckBool, b: b}, true
		}
	}
	return constVal{}, false
}

func luShl(a, b int64) int64 {
	if b < 0 {
		s := uint64(-(b + 1)) + 1
		if s >= 64 {
			return 0
		}
		return int64(uint64(a) >> s)
	}
	if uint64(b) >= 64 {
		return 0
	}
	return int64(uint64(a) << uint64(b))
}

func luShr(a, b int64) int64 {
	if b < 0 {
		s := uint64(-(b + 1)) + 1
		if s >= 64 {
			return 0
		}
		return int64(uint64(a) << s)
	}
	if uint64(b) >= 64 {
		return 0
	}
	return int64(uint64(a) >> uint64(b))
}

func constEq(l, r constVal) (bool, bool) {
	if l.k == ckInt && r.k == ckInt {
		return l.i == r.i, true
	}
	if l.k == ckFloat && r.k == ckFloat {
		return l.f == r.f, true
	}
	if (l.k == ckInt || l.k == ckFloat) && (r.k == ckInt || r.k == ckFloat) {
		return false, false // mixed int/float uses runtime exact comparison
	}
	if l.k == ckString && r.k == ckString {
		return l.s == r.s, true
	}
	if l.k == ckBool && r.k == ckBool {
		return l.b == r.b, true
	}
	if l.k == ckNil && r.k == ckNil {
		return true, true
	}
	// Equality across unrelated types is false in Lu (e.g. bool vs number).
	return false, true
}

func constCompare(l, r constVal) (int, bool) {
	if l.k == ckInt && r.k == ckInt {
		if l.i < r.i {
			return -1, true
		}
		if l.i > r.i {
			return 1, true
		}
		return 0, true
	}
	if l.k == ckFloat && r.k == ckFloat {
		if math.IsNaN(l.f) || math.IsNaN(r.f) {
			return 2, true
		}
		if l.f < r.f {
			return -1, true
		}
		if l.f > r.f {
			return 1, true
		}
		return 0, true
	}
	if l.k == ckString && r.k == ckString {
		return strings.Compare(l.s, r.s), true
	}
	return 0, false
}

func cIntLiteral(v int64) string {
	if v == math.MinInt64 {
		return "INT64_MIN"
	}
	if v < 0 {
		return fmt.Sprintf("(-INT64_C(%d))", uint64(-v))
	}
	return fmt.Sprintf("INT64_C(%d)", v)
}

func cFloatLiteral(f float64) string {
	if math.IsNaN(f) {
		return "NAN"
	}
	if math.IsInf(f, 1) {
		return "INFINITY"
	}
	if math.IsInf(f, -1) {
		return "(-INFINITY)"
	}
	if f == 0 {
		if math.Signbit(f) {
			return "(-0.0)"
		}
		return "0.0"
	}
	return fmt.Sprintf("((double)(%s))", strconv.FormatFloat(f, 'g', 17, 64))
}

func pow2Shift(v int64) (int, bool) {
	if v <= 0 || v&(v-1) != 0 {
		return 0, false
	}
	k := 0
	for v > 1 {
		v >>= 1
		k++
	}
	return k, true
}

func (g *cgen) emitConstVal(c constVal) (string, Type) {
	switch c.k {
	case ckInt:
		return cIntLiteral(c.i), Type{K: KInt}
	case ckFloat:
		return cFloatLiteral(c.f), Type{K: KFloat}
	case ckBool:
		if c.b {
			return "true", Type{K: KBool}
		}
		return "false", Type{K: KBool}
	case ckString:
		return g.strLit(c.s), Type{K: KString}
	default:
		return "rt_nil()", Type{K: KNil}
	}
}

// emitExpr generates statements for e and returns a C operand expression + its type.
func (g *cgen) emitExpr(e ast.Expr) (string, Type, error) {
	fn := g.curFn
	if c, ok := evalConst(e); ok {
		v, t := g.emitConstVal(c)
		return v, t, nil
	}
	switch x := e.(type) {
	case *ast.IntLit:
		return fmt.Sprintf("INT64_C(%d)", x.Value), Type{K: KInt}, nil
	case *ast.FloatLit:
		return fmt.Sprintf("((double)(%s))", strconv.FormatFloat(x.Value, 'g', 17, 64)), Type{K: KFloat}, nil
	case *ast.StringLit:
		return g.strLit(x.Value), Type{K: KString}, nil
	case *ast.BoolLit:
		if x.Value {
			return "true", Type{K: KBool}, nil
		}
		return "false", Type{K: KBool}, nil
	case *ast.NilLit:
		return "rt_nil()", Type{K: KNil}, nil
	case *ast.Var:
		if _, ok := g.r.builtinRef[x]; ok {
			return "", Type{}, fmt.Errorf("semantic error: builtin %q used as a value", x.Name)
		}
		sym := g.r.varSym[x]
		if sym == nil {
			return "", Type{}, fmt.Errorf("semantic error: unknown identifier %q", x.Name)
		}
		return g.symLValue(sym), sym.Type, nil
	case *ast.Vararg:
		return g.symLValue(fn.VarargSym), fn.VarargSym.Type, nil
	case *ast.ParenExpr:
		return g.emitExpr(x.X)
	case *ast.FuncLit:
		fi := g.r.funcsByLit[x]
		t := Type{K: KFunc, Fn: fi}
		return g.closureExpr(fi), t, nil
	case *ast.TableLit:
		return g.emitTableLit(x)
	case *ast.IndexExpr:
		return g.emitIndexGet(x)
	case *ast.UnaryExpr:
		return g.emitUnary(x)
	case *ast.BinaryExpr:
		return g.emitBinary(x)
	case *ast.CallExpr:
		return g.emitCall(x)
	case *ast.MethodCallExpr:
		return g.emitMethodCall(x)
	}
	return "", Type{}, fmt.Errorf("internal: unsupported expression %T", e)
}

func (g *cgen) emitTableLit(x *ast.TableLit) (string, Type, error) {
	tbl := g.newTemp("Tbl*")
	g.line("%s = rt_tbl_new();", tbl)
	var arrIdx int64 = 1
	for _, f := range x.Fields {
		if f.Key == nil {
			vv, vt, err := g.emitExpr(f.Value)
			if err != nil {
				return "", Type{}, err
			}
			if vt.K == KBool {
				bv := g.coerce(vv, vt, Type{K: KBool})
				g.line("rt_tbl_set_b_i(%s, %d, %s);", tbl, arrIdx, bv)
			} else {
				vv = g.coerce(vv, vt, Type{K: KAny})
				g.line("rt_tbl_set_i(%s, %d, %s);", tbl, arrIdx, vv)
			}
			arrIdx++
		} else {
			kv, kt, err := g.emitExpr(f.Key)
			if err != nil {
				return "", Type{}, err
			}
			kv = g.snap(g.coerce(kv, kt, Type{K: KAny}), Type{K: KAny})
			vv, vt, err := g.emitExpr(f.Value)
			if err != nil {
				return "", Type{}, err
			}
			vv = g.coerce(vv, vt, Type{K: KAny})
			g.line("rt_tbl_set(%s, %s, %s);", tbl, kv, vv)
		}
	}
	return tbl, Type{K: KTable}, nil
}

func (g *cgen) emitIndexGet(x *ast.IndexExpr) (string, Type, error) {
	fn := g.curFn
	if v, ok := x.X.(*ast.Var); ok && g.r.builtinRef[v] == "math" {
		if sl, ok := x.Index.(*ast.StringLit); ok {
			switch sl.Value {
			case "pi":
				return "3.14159265358979323846", Type{K: KFloat}, nil
			case "huge":
				return "INFINITY", Type{K: KFloat}, nil
			case "maxinteger":
				return "INT64_MAX", Type{K: KInt}, nil
			case "mininteger":
				return "INT64_MIN", Type{K: KInt}, nil
			}
		}
	}
	xt := g.r.exprType(fn, x.X)
	xv, xt2, err := g.emitExpr(x.X)
	if err != nil {
		return "", Type{}, err
	}
	xv = g.snap(xv, xt2)
	kv, kt, err := g.emitExpr(x.Index)
	if err != nil {
		return "", Type{}, err
	}
	kv = g.snap(kv, kt)
	if xt.K == KString {
		kv = g.coerce(kv, kt, Type{K: KInt})
		res := g.newTemp("Str*")
		g.line("%s = rt_str_char(%s, %s);", res, xv, kv)
		return res, Type{K: KString}, nil
	}
	if xt.K == KTable {
		res := g.newTemp("Val")
		if kt.K == KInt {
			ki := g.coerce(kv, kt, Type{K: KInt})
			g.line("%s = rt_tbl_get_i(%s, %s);", res, xv, ki)
			return res, Type{K: KAny}, nil
		}
		ka := g.coerce(kv, kt, Type{K: KAny})
		g.line("%s = rt_tbl_get(%s, %s);", res, xv, ka)
		return res, Type{K: KAny}, nil
	}
	// dynamic
	xa := g.coerce(xv, xt, Type{K: KAny})
	ka := g.coerce(kv, kt, Type{K: KAny})
	res := g.newTemp("Val")
	g.line("%s = rt_index_get(%s, %s);", res, xa, ka)
	return res, Type{K: KAny}, nil
}

func (g *cgen) emitUnary(x *ast.UnaryExpr) (string, Type, error) {
	fn := g.curFn
	rt := g.r.exprType(fn, x)
	// Double boolean negation on a known bool is identity; double int
	// negation / bitwise NOT cancel out.
	if x.Op == "not" {
		if inner, ok := x.X.(*ast.UnaryExpr); ok && inner.Op == "not" {
			if g.r.exprType(fn, inner.X).K == KBool {
				return g.emitExpr(inner.X)
			}
		}
	}
	if x.Op == "-" {
		if inner, ok := x.X.(*ast.UnaryExpr); ok && inner.Op == "-" {
			if g.r.exprType(fn, inner.X).K == KInt {
				return g.emitExpr(inner.X)
			}
		}
	}
	if x.Op == "~" {
		if inner, ok := x.X.(*ast.UnaryExpr); ok && inner.Op == "~" {
			if g.r.exprType(fn, inner.X).K == KInt {
				return g.emitExpr(inner.X)
			}
		}
	}
	if x.Op == "not" {
		c, err := g.emitCondExpr(x.X)
		if err != nil {
			return "", Type{}, err
		}
		return fmt.Sprintf("(!(%s))", c), Type{K: KBool}, nil
	}
	v, vt, err := g.emitExpr(x.X)
	if err != nil {
		return "", Type{}, err
	}
	v = g.snap(v, vt)
	switch x.Op {
	case "-":
		if vt.K == KInt && rt.K == KInt {
			return fmt.Sprintf("((int64_t)(0 - (uint64_t)(%s)))", v), Type{K: KInt}, nil
		}
		if vt.K == KFloat || rt.K == KFloat {
			v = g.coerce(v, vt, Type{K: KFloat})
			return fmt.Sprintf("(-(%s))", v), Type{K: KFloat}, nil
		}
		va := g.coerce(v, vt, Type{K: KAny})
		res := g.newTemp("Val")
		g.line("%s = rt_neg(%s);", res, va)
		return res, Type{K: KAny}, nil
	case "not":
		c, err := g.condC(v, vt)
		if err != nil {
			return "", Type{}, err
		}
		return fmt.Sprintf("(!(%s))", c), Type{K: KBool}, nil
	case "#":
		if vt.K == KString {
			res := g.newTemp("int64_t")
			g.line("%s = rt_len_str(%s);", res, v)
			return res, Type{K: KInt}, nil
		}
		if vt.K == KTable {
			res := g.newTemp("int64_t")
			g.line("%s = rt_len_tbl(%s);", res, v)
			return res, Type{K: KInt}, nil
		}
		va := g.coerce(v, vt, Type{K: KAny})
		res := g.newTemp("int64_t")
		g.line("%s = rt_len(%s);", res, va)
		return res, Type{K: KInt}, nil
	case "~":
		iv := g.coerce(v, vt, Type{K: KInt})
		res := g.newTemp("int64_t")
		g.line("%s = ~(%s);", res, iv)
		return res, Type{K: KInt}, nil
	}
	return v, rt, nil
}

// condC converts a value to a C boolean condition.
func (g *cgen) condC(v string, t Type) (string, error) {
	switch t.K {
	case KBool:
		return v, nil
	case KAny, KUnknown:
		return fmt.Sprintf("rt_truthy(%s)", v), nil
	case KNil:
		return "false", nil
	default:
		return "true", nil
	}
}

// emitCondExpr emits a boolean condition directly, avoiding boxed Val
// round-trips for common Lu idioms such as `if t[i]` / `if not t[i]`.
func (g *cgen) emitCondExpr(e ast.Expr) (string, error) {
	if u, ok := e.(*ast.UnaryExpr); ok && u.Op == "not" {
		c, err := g.emitCondExpr(u.X)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("(!(%s))", c), nil
	}
	if idx, ok := e.(*ast.IndexExpr); ok {
		xt := g.r.exprType(g.curFn, idx.X)
		if xt.K == KTable {
			xv, xt2, err := g.emitExpr(idx.X)
			if err != nil {
				return "", err
			}
			xv = g.snap(xv, xt2)
			kv, kt, err := g.emitExpr(idx.Index)
			if err != nil {
				return "", err
			}
			kv = g.snap(kv, kt)
			if kt.K == KInt {
				ki := g.coerce(kv, kt, Type{K: KInt})
				res := g.newTemp("bool")
				g.line("%s = rt_tbl_truthy_i(%s, %s);", res, xv, ki)
				return res, nil
			}
			ka := g.coerce(kv, kt, Type{K: KAny})
			resVal := g.newTemp("Val")
			g.line("%s = rt_tbl_get(%s, %s);", resVal, xv, ka)
			return fmt.Sprintf("rt_truthy(%s)", resVal), nil
		}
	}
	v, t, err := g.emitExpr(e)
	if err != nil {
		return "", err
	}
	return g.condC(v, t)
}

func (g *cgen) emitBinary(x *ast.BinaryExpr) (string, Type, error) {
	fn := g.curFn
	rt := g.r.exprType(fn, x)
	switch x.Op {
	case "and", "or":
		return g.emitLogical(x, rt)
	}
	lv, lt, err := g.emitExpr(x.Left)
	if err != nil {
		return "", Type{}, err
	}
	lv = g.snap(lv, lt)
	rv, rt2, err := g.emitExpr(x.Right)
	if err != nil {
		return "", Type{}, err
	}
	rv = g.snap(rv, rt2)
	switch x.Op {
	case "..":
		lc, lok := evalConst(x.Left)
		rc, rok := evalConst(x.Right)
		if rok && rc.k == ckString && rc.s == "" {
			return g.toStrVal(lv, lt), Type{K: KString}, nil
		}
		if lok && lc.k == ckString && lc.s == "" {
			return g.toStrVal(rv, rt2), Type{K: KString}, nil
		}
		ls := g.toStrVal(lv, lt)
		rs := g.toStrVal(rv, rt2)
		res := g.newTemp("Str*")
		g.line("%s = rt_str_concat(%s, %s);", res, ls, rs)
		return res, Type{K: KString}, nil
	case "==", "~=", "<", "<=", ">", ">=":
		return g.emitCompareValue(x.Op, lv, lt, rv, rt2)
	}
	// Integer peepholes. Operands are already materialized, so this only
	// removes redundant arithmetic and never reorders side effects.
	if lt.K == KInt && rt2.K == KInt && rt.K == KInt {
		lc, lok := evalConst(x.Left)
		rc, rok := evalConst(x.Right)
		if rok && rc.k == ckInt {
			v := rc.i
			switch x.Op {
			case "+", "-", "|", "~":
				if v == 0 {
					return lv, Type{K: KInt}, nil
				}
			case "*":
				if v == 1 {
					return lv, Type{K: KInt}, nil
				}
				if v == 0 {
					return "INT64_C(0)", Type{K: KInt}, nil
				}
				if k, ok := pow2Shift(v); ok && k > 0 && k < 63 {
					res := g.newTemp("int64_t")
					g.line("%s = (int64_t)((uint64_t)(%s) << %d);", res, lv, k)
					return res, Type{K: KInt}, nil
				}
			case "//":
				if v == 1 {
					return lv, Type{K: KInt}, nil
				}
			case "%":
				if v == 1 || v == -1 {
					return "INT64_C(0)", Type{K: KInt}, nil
				}
			case "&":
				if v == -1 {
					return lv, Type{K: KInt}, nil
				}
				if v == 0 {
					return "INT64_C(0)", Type{K: KInt}, nil
				}
			case "<<", ">>":
				if v == 0 {
					return lv, Type{K: KInt}, nil
				}
				if v >= 64 || v <= -64 {
					return "INT64_C(0)", Type{K: KInt}, nil
				}
			}
		}
		if lok && lc.k == ckInt {
			v := lc.i
			switch x.Op {
			case "+", "|", "~":
				if v == 0 {
					return rv, Type{K: KInt}, nil
				}
			case "-":
				if v == 0 {
					res := g.newTemp("int64_t")
					g.line("%s = (int64_t)(0 - (uint64_t)(%s));", res, rv)
					return res, Type{K: KInt}, nil
				}
			case "*":
				if v == 1 {
					return rv, Type{K: KInt}, nil
				}
				if v == 0 {
					return "INT64_C(0)", Type{K: KInt}, nil
				}
				if k, ok := pow2Shift(v); ok && k > 0 && k < 63 {
					res := g.newTemp("int64_t")
					g.line("%s = (int64_t)((uint64_t)(%s) << %d);", res, rv, k)
					return res, Type{K: KInt}, nil
				}
			case "&":
				if v == -1 {
					return rv, Type{K: KInt}, nil
				}
				if v == 0 {
					return "INT64_C(0)", Type{K: KInt}, nil
				}
			case "<<", ">>":
				if v == 0 {
					return "INT64_C(0)", Type{K: KInt}, nil
				}
				if v >= 64 || v <= -64 {
					return "INT64_C(0)", Type{K: KInt}, nil
				}
			}
		}
	}
	return g.emitArith(x.Op, lv, lt, rv, rt2, rt)
}

func (g *cgen) toStrVal(v string, t Type) string {
	switch t.K {
	case KString:
		return v
	case KAny, KUnknown:
		res := g.newTemp("Str*")
		g.line("%s = rt_tostr(%s);", res, v)
		return res
	case KNil:
		return "rt_str_lit(\"nil\", 3)"
	default:
		res := g.newTemp("Str*")
		g.line("%s = rt_tostr(%s);", res, boxExpr(v, t))
		return res
	}
}

func (g *cgen) emitLogical(x *ast.BinaryExpr, rt Type) (string, Type, error) {
	// Constant left operand: either skip the right side (short-circuit result)
	// or collapse to the right operand directly.
	if lc, ok := evalConst(x.Left); ok {
		truth := constTruthy(lc)
		if (x.Op == "and" && !truth) || (x.Op == "or" && truth) {
			v, t := g.emitConstVal(lc)
			return v, t, nil
		}
		return g.emitExpr(x.Right)
	}
	// Result Bool: short-circuit into a bool temp.
	if rt.K == KBool {
		res := g.newTemp("bool")
		lv, lt, err := g.emitExpr(x.Left)
		if err != nil {
			return "", Type{}, err
		}
		lc, err := g.condC(lv, lt)
		if err != nil {
			return "", Type{}, err
		}
		if x.Op == "and" {
			g.line("if (!(%s)) { %s = false; } else {", lc, res)
		} else {
			g.line("if (%s) { %s = true; } else {", lc, res)
		}
		g.indent++
		rv, rt2, err := g.emitExpr(x.Right)
		if err != nil {
			return "", Type{}, err
		}
		rc, err := g.condC(rv, rt2)
		if err != nil {
			return "", Type{}, err
		}
		g.line("%s = %s;", res, rc)
		g.indent--
		g.line("}")
		return res, Type{K: KBool}, nil
	}
	// value-returning and/or
	lv, lt, err := g.emitExpr(x.Left)
	if err != nil {
		return "", Type{}, err
	}
	lc, err := g.condC(lv, lt)
	if err != nil {
		return "", Type{}, err
	}
	res := g.newTemp(cType(rt))
	lcv := g.coerce(lv, lt, rt)
	g.line("%s = %s;", res, lcv)
	endL := g.newLabel()
	if x.Op == "and" {
		g.line("if (!(%s)) goto L%d;", lc, endL)
	} else {
		g.line("if (%s) goto L%d;", lc, endL)
	}
	rv, rt2, err := g.emitExpr(x.Right)
	if err != nil {
		return "", Type{}, err
	}
	rcv := g.coerce(rv, rt2, rt)
	g.line("%s = %s;", res, rcv)
	g.line("L%d: ;", endL)
	return res, rt, nil
}

func (g *cgen) newLabel() int { g.labelN++; return g.labelN }

func (g *cgen) emitArith(op string, lv string, lt Type, rv string, rt2 Type, resT Type) (string, Type, error) {
	isBit := op == "&" || op == "|" || op == "~" || op == "<<" || op == ">>"
	if isBit {
		li := g.toInt64(lv, lt)
		ri := g.toInt64(rv, rt2)
		res := g.newTemp("int64_t")
		switch op {
		case "&":
			g.line("%s = %s & %s;", res, li, ri)
		case "|":
			g.line("%s = %s | %s;", res, li, ri)
		case "~":
			g.line("%s = %s ^ %s;", res, li, ri)
		case "<<":
			g.line("%s = rt_shl(%s, %s);", res, li, ri)
		case ">>":
			g.line("%s = rt_shr(%s, %s);", res, li, ri)
		}
		if resT.K == KAny || resT.K == KUnknown {
			return g.boxExprVal(res, Type{K: KInt}), Type{K: KAny}, nil
		}
		return res, Type{K: KInt}, nil
	}
	if resT.K == KAny || resT.K == KUnknown {
		la := g.coerce(lv, lt, Type{K: KAny})
		ra := g.coerce(rv, rt2, Type{K: KAny})
		var fn string
		switch op {
		case "+":
			fn = "rt_add"
		case "-":
			fn = "rt_sub"
		case "*":
			fn = "rt_mul"
		case "/":
			fn = "rt_div"
		case "//":
			fn = "rt_idiv"
		case "%":
			fn = "rt_mod"
		case "^":
			fn = "rt_pow"
		default:
			return "", Type{}, fmt.Errorf("internal: arith op %q", op)
		}
		res := g.newTemp("Val")
		g.line("%s = %s(%s, %s);", res, fn, la, ra)
		return res, Type{K: KAny}, nil
	}
	if resT.K == KFloat {
		l := g.toDouble(lv, lt)
		r := g.toDouble(rv, rt2)
		res := g.newTemp("double")
		switch op {
		case "+", "-", "*", "/":
			g.line("%s = %s %s %s;", res, l, op, r)
		case "//":
			g.line("%s = floor(%s / %s);", res, l, r)
		case "%":
			g.line("%s = rt_fmod(%s, %s);", res, l, r)
		case "^":
			g.line("%s = pow(%s, %s);", res, l, r)
		default:
			return "", Type{}, fmt.Errorf("internal: arith op %q", op)
		}
		return res, Type{K: KFloat}, nil
	}
	if resT.K == KInt {
		l := g.toInt64(lv, lt)
		r := g.toInt64(rv, rt2)
		res := g.newTemp("int64_t")
		switch op {
		case "+", "-", "*":
			g.line("%s = %s %s %s;", res, l, op, r)
		case "&", "|":
			g.line("%s = %s %s %s;", res, l, op, r)
		case "~":
			g.line("%s = %s ^ %s;", res, l, r)
		case "<<":
			g.line("%s = rt_shl(%s, %s);", res, l, r)
		case ">>":
			g.line("%s = rt_shr(%s, %s);", res, l, r)
		case "//":
			g.line("%s = rt_idiv_i(%s, %s);", res, l, r)
		case "%":
			g.line("%s = rt_mod_i(%s, %s);", res, l, r)
		default:
			return "", Type{}, fmt.Errorf("internal: arith op %q", op)
		}
		return res, Type{K: KInt}, nil
	}
	return "", Type{}, fmt.Errorf("internal: arithmetic on %s", resT)
}

func (g *cgen) boxExprVal(expr string, t Type) string {
	res := g.newTemp("Val")
	g.line("%s = %s;", res, boxExpr(expr, t))
	return res
}

func (g *cgen) emitCompareValue(op string, lv string, lt Type, rv string, rt2 Type) (string, Type, error) {
	res := g.newTemp("bool")
	if lt.K == KInt && rt2.K == KInt {
		cop := op
		if cop == "~=" {
			cop = "!="
		}
		g.line("%s = (%s %s %s);", res, lv, cop, rv)
		return res, Type{K: KBool}, nil
	}
	if lt.K == KFloat && rt2.K == KFloat {
		cop := op
		if cop == "~=" {
			cop = "!="
		}
		g.line("%s = (%s %s %s);", res, lv, cop, rv)
		return res, Type{K: KBool}, nil
	}
	if lt.K == KString && rt2.K == KString {
		switch op {
		case "==":
			g.line("%s = rt_str_eq(%s, %s);", res, lv, rv)
		case "~=":
			g.line("%s = !rt_str_eq(%s, %s);", res, lv, rv)
		case "<":
			g.line("%s = rt_str_cmp(%s, %s) < 0;", res, lv, rv)
		case "<=":
			g.line("%s = rt_str_cmp(%s, %s) <= 0;", res, lv, rv)
		case ">":
			g.line("%s = rt_str_cmp(%s, %s) > 0;", res, lv, rv)
		case ">=":
			g.line("%s = rt_str_cmp(%s, %s) >= 0;", res, lv, rv)
		}
		return res, Type{K: KBool}, nil
	}
	if lt.K == KBool && rt2.K == KBool && (op == "==" || op == "~=") {
		cop := "=="
		if op == "~=" {
			cop = "!="
		}
		g.line("%s = (%s %s %s);", res, lv, cop, rv)
		return res, Type{K: KBool}, nil
	}
	// Dynamic path: handles Any/Unknown values, exact mixed int/float
	// comparisons, and cross-type comparisons (e.g. bool vs number).
	la := g.coerce(lv, lt, Type{K: KAny})
	ra := g.coerce(rv, rt2, Type{K: KAny})
	var fn string
	var neg bool
	switch op {
	case "==":
		fn = "rt_eq"
	case "~=":
		fn = "rt_eq"
		neg = true
	case "<":
		fn = "rt_lt"
	case ">":
		fn = "rt_lt"
		la, ra = ra, la
	case "<=":
		fn = "rt_le"
	case ">=":
		fn = "rt_le"
		la, ra = ra, la
	}
	if neg {
		g.line("%s = !%s(%s, %s);", res, fn, la, ra)
	} else {
		g.line("%s = %s(%s, %s);", res, fn, la, ra)
	}
	return res, Type{K: KBool}, nil
}

// ---------------- calls ----------------

func (g *cgen) emitCall(x *ast.CallExpr) (string, Type, error) {
	fn := g.curFn
	if name := g.r.builtinCallName(fn, x); name != "" {
		return g.emitBuiltinCall(name, x.Args, nil)
	}
	ct := g.r.exprType(fn, x.Callee)
	if ct.K == KFunc && ct.Fn != nil {
		return g.emitDirectCall(ct.Fn, x.Callee, x.Args)
	}
	// dynamic call
	cv, ct2, err := g.emitExpr(x.Callee)
	if err != nil {
		return "", Type{}, err
	}
	calleeAny := g.snap(g.coerce(cv, ct2, Type{K: KAny}), Type{K: KAny})
	args := make([]string, 0, len(x.Args))
	for _, a := range x.Args {
		av, at, err := g.emitExpr(a)
		if err != nil {
			return "", Type{}, err
		}
		args = append(args, g.snap(g.coerce(av, at, Type{K: KAny}), Type{K: KAny}))
	}
	res := g.newTemp("Val")
	if len(args) == 0 {
		g.line("%s = rt_call(%s, 0, NULL);", res, calleeAny)
	} else {
		arr := g.newArray("Val", len(args))
		for i, a := range args {
			g.line("%s[%d] = %s;", arr, i, a)
		}
		g.line("%s = rt_call(%s, %d, %s);", res, calleeAny, len(args), arr)
	}
	return res, Type{K: KAny}, nil
}

func (g *cgen) emitMethodCall(x *ast.MethodCallExpr) (string, Type, error) {
	fn := g.curFn
	if name := g.r.builtinCallName(fn, x); name != "" {
		return g.emitBuiltinCall(name, x.Args, x.X)
	}
	// obj:method(args) => field = obj.method; call field(obj, args)
	rv, rt, err := g.emitExpr(x.X)
	if err != nil {
		return "", Type{}, err
	}
	rv = g.snap(rv, rt)
	var fieldVal string
	if rt.K == KTable {
		key := boxExpr(g.strLit(x.Name), Type{K: KString})
		fieldVal = g.newTemp("Val")
		g.line("%s = rt_tbl_get(%s, %s);", fieldVal, rv, key)
	} else {
		ra := g.coerce(rv, rt, Type{K: KAny})
		key := boxExpr(g.strLit(x.Name), Type{K: KString})
		fieldVal = g.newTemp("Val")
		g.line("%s = rt_index_get(%s, %s);", fieldVal, ra, key)
	}
	args := make([]string, 0, len(x.Args)+1)
	args = append(args, g.snap(g.coerce(rv, rt, Type{K: KAny}), Type{K: KAny}))
	for _, a := range x.Args {
		av, at, err := g.emitExpr(a)
		if err != nil {
			return "", Type{}, err
		}
		args = append(args, g.snap(g.coerce(av, at, Type{K: KAny}), Type{K: KAny}))
	}
	res := g.newTemp("Val")
	arr := g.newArray("Val", len(args))
	for i, a := range args {
		g.line("%s[%d] = %s;", arr, i, a)
	}
	g.line("%s = rt_call(%s, %d, %s);", res, fieldVal, len(args), arr)
	return res, Type{K: KAny}, nil
}

func (g *cgen) emitDirectCall(target *FuncInfo, calleeExpr ast.Expr, argExprs []ast.Expr) (string, Type, error) {
	// A callee that is a plain variable reference has no side effects. If it is
	// the current function (self-recursion) the recursive call must receive the
	// current closure environment (`parent_env`); if the target needs no
	// environment at all, the closure value is never read.
	ce := calleeExpr
	for {
		if pe, ok := ce.(*ast.ParenExpr); ok {
			ce = pe.X
			continue
		}
		break
	}
	_, plainVar := ce.(*ast.Var)
	envArg := ""
	if plainVar && target == g.curFn {
		// Self-recursion: the closure environment captured by this invocation
		// is exactly parent_env at every nesting level.
		envArg = "parent_env"
	} else {
		// Evaluate and snapshot the callee closure first, and reject a nil
		// closure cleanly instead of dereferencing NULL.
		calleeVal, calleeT, err := g.emitExpr(calleeExpr)
		if err != nil {
			return "", Type{}, err
		}
		calleeVal = g.snap(calleeVal, calleeT)
		g.line("if (!%s) rt_die_msg(\"attempt to call nil\");", calleeVal)
		if target.NeedsEnv {
			envArg = fmt.Sprintf("(%s)->env", calleeVal)
		} else {
			envArg = "NULL"
		}
	}
	nslots := len(target.Params)
	if target.VarargSym != nil {
		nslots++
	}
	argVals := make([]string, nslots)
	for i := 0; i < len(argExprs); i++ {
		v, t, err := g.emitExpr(argExprs[i])
		if err != nil {
			return "", Type{}, err
		}
		if i < nslots {
			var pt Type
			if i < len(target.Params) {
				pt = target.Params[i].Type
			} else {
				pt = target.VarargSym.Type
			}
			cv := g.coerce(v, t, pt)
			argVals[i] = g.snap(cv, pt)
		}
	}
	for i := len(argExprs); i < nslots; i++ {
		var pt Type
		if i < len(target.Params) {
			pt = target.Params[i].Type
		} else {
			pt = target.VarargSym.Type
		}
		argVals[i] = cDefaultC(pt)
	}
	args := append([]string{envArg}, argVals...)
	retT := target.ReturnType
	if retT.K == KNil || retT.K == KUnknown {
		res := g.newTemp("Val")
		g.line("%s = fn_%d(%s);", res, target.ID, strings.Join(args, ", "))
		return res, retT, nil
	}
	if retT.K == KAny {
		res := g.newTemp("Val")
		g.line("%s = fn_%d(%s);", res, target.ID, strings.Join(args, ", "))
		return res, retT, nil
	}
	res := g.newTemp(cType(retT))
	g.line("%s = fn_%d(%s);", res, target.ID, strings.Join(args, ", "))
	return res, retT, nil
}

func (g *cgen) emitBuiltinCall(name string, args []ast.Expr, receiver ast.Expr) (string, Type, error) {
	allArgs := make([]ast.Expr, 0, len(args)+1)
	if receiver != nil {
		allArgs = append(allArgs, receiver)
	}
	allArgs = append(allArgs, args...)
	// evaluate arguments in order lazily per builtin; every result is
	// snapshotted immediately so later argument side effects cannot change it.
	eval := func(i int) (string, Type, error) {
		if i >= len(allArgs) {
			return "", Type{}, fmt.Errorf("type error: %s() missing argument", name)
		}
		v, t, err := g.emitExpr(allArgs[i])
		if err != nil {
			return "", Type{}, err
		}
		return g.snap(v, t), t, nil
	}
	nilVal := func() (string, Type, error) { return "rt_nil()", Type{K: KNil}, nil }
	switch name {
	case "print":
		vals := make([]string, len(allArgs))
		for i := range allArgs {
			v, t, err := eval(i)
			if err != nil {
				return "", Type{}, err
			}
			vals[i] = g.coerce(v, t, Type{K: KAny})
		}
		for i, v := range vals {
			if i > 0 {
				g.line("rt_print_tab();")
			}
			g.line("rt_print_val(%s);", v)
		}
		g.line("rt_print_nl();")
		return "rt_nil()", Type{K: KNil}, nil
	case "type":
		v, t, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		if t.K != KAny && t.K != KUnknown {
			var tn string
			switch t.K {
			case KInt, KFloat:
				tn = "number"
			case KBool:
				tn = "boolean"
			case KString:
				tn = "string"
			case KTable:
				tn = "table"
			case KFunc:
				tn = "function"
			case KNil:
				tn = "nil"
			}
			return g.strLit(tn), Type{K: KString}, nil
		}
		res := g.newTemp("Str*")
		g.line("%s = rt_unbox_s(rt_type(%s));", res, v)
		return res, Type{K: KString}, nil
	case "tostring":
		v, t, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		return g.toStrVal(v, t), Type{K: KString}, nil
	case "tonumber":
		v, t, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		va := g.coerce(v, t, Type{K: KAny})
		res := g.newTemp("Val")
		g.line("%s = rt_tonumber(%s);", res, va)
		return res, Type{K: KAny}, nil
	case "assert":
		v, t, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		c, err := g.condC(v, t)
		if err != nil {
			return "", Type{}, err
		}
		okL := g.newLabel()
		g.line("if (%s) goto L%d;", c, okL)
		if len(allArgs) > 1 {
			mv, mt, err := eval(1)
			if err != nil {
				return "", Type{}, err
			}
			ma := g.coerce(mv, mt, Type{K: KAny})
			g.line("rt_error(%s);", ma)
		} else {
			g.line("rt_error(rt_box_str(rt_str_lit(\"assertion failed\", 16)));")
		}
		g.line("L%d: ;", okL)
		return v, t, nil
	case "error":
		v, t, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		va := g.coerce(v, t, Type{K: KAny})
		g.line("rt_error(%s);", va)
		return nilVal()
	case "rawlen", "string.len":
		v, t, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		if t.K == KString {
			res := g.newTemp("int64_t")
			g.line("%s = rt_len_str(%s);", res, v)
			return res, Type{K: KInt}, nil
		}
		if t.K == KTable {
			res := g.newTemp("int64_t")
			g.line("%s = rt_len_tbl(%s);", res, v)
			return res, Type{K: KInt}, nil
		}
		va := g.coerce(v, t, Type{K: KAny})
		res := g.newTemp("int64_t")
		g.line("%s = rt_len(%s);", res, va)
		return res, Type{K: KInt}, nil
	case "string.sub":
		sv, st, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		s := g.coerce(sv, st, Type{K: KString})
		iv, it, err := eval(1)
		if err != nil {
			return "", Type{}, err
		}
		i := g.coerce(iv, it, Type{K: KInt})
		var j string
		if len(allArgs) > 2 {
			jv, jt, err := eval(2)
			if err != nil {
				return "", Type{}, err
			}
			j = g.coerce(jv, jt, Type{K: KInt})
		} else {
			j = fmt.Sprintf("rt_len_str(%s)", s)
		}
		res := g.newTemp("Str*")
		g.line("%s = rt_str_sub(%s, %s, %s);", res, s, i, j)
		return res, Type{K: KString}, nil
	case "string.upper", "string.lower", "string.reverse":
		sv, st, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		s := g.coerce(sv, st, Type{K: KString})
		cname := map[string]string{"string.upper": "rt_str_upper", "string.lower": "rt_str_lower", "string.reverse": "rt_str_reverse"}[name]
		res := g.newTemp("Str*")
		g.line("%s = %s(%s);", res, cname, s)
		return res, Type{K: KString}, nil
	case "string.rep":
		sv, st, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		s := g.coerce(sv, st, Type{K: KString})
		nv, nt, err := eval(1)
		if err != nil {
			return "", Type{}, err
		}
		n := g.coerce(nv, nt, Type{K: KInt})
		res := g.newTemp("Str*")
		g.line("%s = rt_str_rep(%s, %s);", res, s, n)
		return res, Type{K: KString}, nil
	case "string.byte":
		sv, st, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		s := g.coerce(sv, st, Type{K: KString})
		res := g.newTemp("int64_t")
		if len(allArgs) > 1 {
			iv, it, err := eval(1)
			if err != nil {
				return "", Type{}, err
			}
			i := g.coerce(iv, it, Type{K: KInt})
			g.line("%s = rt_str_byte(%s, %s);", res, s, i)
		} else {
			g.line("%s = rt_str_byte(%s, 1);", res, s)
		}
		return res, Type{K: KInt}, nil
	case "string.char":
		if len(allArgs) == 1 {
			v, t, err := eval(0)
			if err != nil {
				return "", Type{}, err
			}
			iv := g.coerce(v, t, Type{K: KInt})
			res := g.newTemp("Str*")
			g.line("%s = rt_str_from_byte(%s);", res, iv)
			return res, Type{K: KString}, nil
		}
		res := g.newTemp("Str*")
		g.line("%s = rt_str_lit(\"\", 0);", res)
		for i := range allArgs {
			v, t, err := eval(i)
			if err != nil {
				return "", Type{}, err
			}
			iv := g.coerce(v, t, Type{K: KInt})
			b := g.newTemp("Str*")
			g.line("%s = rt_str_from_byte(%s);", b, iv)
			g.line("%s = rt_str_concat(%s, %s);", res, res, b)
		}
		return res, Type{K: KString}, nil
	case "string.find":
		hv, ht, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		h := g.coerce(hv, ht, Type{K: KString})
		nv, nt, err := eval(1)
		if err != nil {
			return "", Type{}, err
		}
		n := g.coerce(nv, nt, Type{K: KString})
		res := g.newTemp("int64_t")
		g.line("%s = rt_str_find(%s, %s);", res, h, n)
		return res, Type{K: KInt}, nil
	case "math.abs", "math.floor", "math.ceil":
		v, t, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		if t.K == KAny || t.K == KUnknown {
			if name == "math.abs" {
				va := g.coerce(v, t, Type{K: KAny})
				res := g.newTemp("Val")
				g.line("%s = rt_abs(%s);", res, va)
				return res, Type{K: KAny}, nil
			}
			cname := map[string]string{"math.floor": "rt_floor_val", "math.ceil": "rt_ceil_val"}[name]
			res := g.newTemp("int64_t")
			g.line("%s = %s(%s);", res, cname, v)
			return res, Type{K: KInt}, nil
		}
		switch name {
		case "math.abs":
			if t.K == KFloat {
				res := g.newTemp("double")
				g.line("%s = fabs(%s);", res, v)
				return res, Type{K: KFloat}, nil
			}
			iv := g.coerce(v, t, Type{K: KInt})
			res := g.newTemp("int64_t")
			g.line("%s = (%s) < 0 ? (int64_t)(0 - (uint64_t)(%s)) : (%s);", res, iv, iv, iv)
			return res, Type{K: KInt}, nil
		case "math.floor":
			if t.K == KFloat {
				res := g.newTemp("int64_t")
				g.line("%s = rt_floor_i(%s);", res, v)
				return res, Type{K: KInt}, nil
			}
			return g.coerce(v, t, Type{K: KInt}), Type{K: KInt}, nil
		case "math.ceil":
			if t.K == KFloat {
				res := g.newTemp("int64_t")
				g.line("%s = rt_ceil_i(%s);", res, v)
				return res, Type{K: KInt}, nil
			}
			return g.coerce(v, t, Type{K: KInt}), Type{K: KInt}, nil
		}
	case "math.sqrt", "math.sin", "math.cos", "math.tan", "math.asin", "math.acos", "math.atan", "math.exp", "math.log":
		v, t, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		var d string
		if t.K == KAny {
			d = fmt.Sprintf("rt_unbox_f(%s)", v)
		} else {
			d = g.coerce(v, t, Type{K: KFloat})
		}
		cname := map[string]string{"math.sqrt": "sqrt", "math.sin": "sin", "math.cos": "cos", "math.tan": "tan", "math.asin": "asin", "math.acos": "acos", "math.atan": "atan", "math.exp": "exp", "math.log": "log"}[name]
		res := g.newTemp("double")
		g.line("%s = %s(%s);", res, cname, d)
		return res, Type{K: KFloat}, nil
	case "math.pow", "math.fmod":
		v1, t1, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		v2, t2, err := eval(1)
		if err != nil {
			return "", Type{}, err
		}
		d1 := g.toDouble(v1, t1)
		d2 := g.toDouble(v2, t2)
		cname := "pow"
		if name == "math.fmod" {
			cname = "fmod"
		}
		res := g.newTemp("double")
		g.line("%s = %s(%s, %s);", res, cname, d1, d2)
		return res, Type{K: KFloat}, nil
	case "math.min", "math.max":
		if len(allArgs) == 0 {
			return "", Type{}, fmt.Errorf("type error: %s expects arguments", name)
		}
		v0, t0, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		resT := t0
		vals := []string{v0}
		types := []Type{t0}
		for i := 1; i < len(allArgs); i++ {
			vi, ti, err := eval(i)
			if err != nil {
				return "", Type{}, err
			}
			vals = append(vals, vi)
			types = append(types, ti)
			if ti.K == KAny || ti.K == KUnknown || resT.K == KAny || resT.K == KUnknown {
				resT = Type{K: KAny}
			} else if ti.K == KFloat || resT.K == KFloat {
				resT = Type{K: KFloat}
			} else if resT.K == KInt && ti.K == KInt {
				resT = Type{K: KInt}
			} else {
				resT = Type{K: KAny}
			}
		}
		if resT.K == KAny || resT.K == KUnknown {
			acc := g.snap(g.coerce(vals[0], types[0], Type{K: KAny}), Type{K: KAny})
			for i := 1; i < len(vals); i++ {
				vi := g.snap(g.coerce(vals[i], types[i], Type{K: KAny}), Type{K: KAny})
				if name == "math.max" {
					acc = g.tempValue(fmt.Sprintf("((rt_lt(%s, %s)) ? %s : %s)", acc, vi, vi, acc), Type{K: KAny})
				} else {
					acc = g.tempValue(fmt.Sprintf("((rt_lt(%s, %s)) ? %s : %s)", vi, acc, vi, acc), Type{K: KAny})
				}
			}
			return acc, Type{K: KAny}, nil
		}
		ct := Type{K: KFloat}
		if resT.K == KInt {
			ct = Type{K: KInt}
		}
		acc := g.tempValue(g.coerce(vals[0], types[0], ct), ct)
		for i := 1; i < len(vals); i++ {
			vi := g.snap(g.coerce(vals[i], types[i], ct), ct)
			acc = g.tempValue(fmt.Sprintf("((%s %s %s) ? %s : %s)", vi, map[bool]string{true: "<", false: ">"}[name == "math.min"], acc, vi, acc), ct)
		}
		return acc, ct, nil
	case "math.sign", "math.round", "math.deg", "math.rad":
		v, t, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		switch name {
		case "math.sign":
			res := g.newTemp("int64_t")
			if t.K == KAny || t.K == KUnknown {
				g.line("%s = rt_sign_val(%s);", res, v)
			} else {
				d := g.toDouble(v, t)
				g.line("%s = (%s > 0) - (%s < 0);", res, d, d)
			}
			return res, Type{K: KInt}, nil
		case "math.round":
			if t.K == KInt {
				return v, Type{K: KInt}, nil
			}
			res := g.newTemp("int64_t")
			if t.K == KAny || t.K == KUnknown {
				g.line("%s = rt_round_val(%s);", res, v)
			} else {
				g.line("%s = rt_round_i(%s);", res, v)
			}
			return res, Type{K: KInt}, nil
		default:
			d := g.toDouble(v, t)
			res := g.newTemp("double")
			if name == "math.deg" {
				g.line("%s = (%s) * (180.0 / 3.14159265358979323846);", res, d)
			} else {
				g.line("%s = (%s) * (3.14159265358979323846 / 180.0);", res, d)
			}
			return res, Type{K: KFloat}, nil
		}
	case "math.tointeger":
		v, t, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		va := g.coerce(v, t, Type{K: KAny})
		res := g.newTemp("Val")
		g.line("%s = rt_tointeger(%s);", res, va)
		return res, Type{K: KAny}, nil
	case "math.type":
		v, t, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		va := g.coerce(v, t, Type{K: KAny})
		res := g.newTemp("Val")
		g.line("%s = rt_mathtype(%s);", res, va)
		return res, Type{K: KAny}, nil
	case "math.ult":
		v1, t1, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		v2, t2, err := eval(1)
		if err != nil {
			return "", Type{}, err
		}
		a1 := g.coerce(v1, t1, Type{K: KAny})
		a2 := g.coerce(v2, t2, Type{K: KAny})
		res := g.newTemp("bool")
		g.line("%s = rt_unbox_b(rt_ult(%s, %s));", res, a1, a2)
		return res, Type{K: KBool}, nil
	case "table.sort":
		tv, tt, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		tbl := g.coerce(tv, tt, Type{K: KTable})
		comp := "rt_nil()"
		if len(allArgs) > 1 {
			cv, ct, err := eval(1)
			if err != nil {
				return "", Type{}, err
			}
			comp = g.coerce(cv, ct, Type{K: KAny})
		}
		g.line("rt_tbl_sort(%s, %s);", tbl, comp)
		return nilVal()
	case "string.format":
		fv, ft, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		fmtStr := g.coerce(fv, ft, Type{K: KString})
		n := len(allArgs) - 1
		arr := "NULL"
		if n > 0 {
			arr = g.newArray("Val", n)
			for i := 0; i < n; i++ {
				av, at, err := eval(i + 1)
				if err != nil {
					return "", Type{}, err
				}
				g.line("%s[%d] = %s;", arr, i, g.coerce(av, at, Type{K: KAny}))
			}
		}
		res := g.newTemp("Str*")
		g.line("%s = rt_str_format(%s, %d, %s);", res, fmtStr, n, arr)
		return res, Type{K: KString}, nil
	case "table.insert":
		tv, tt, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		tbl := g.coerce(tv, tt, Type{K: KTable})
		if len(allArgs) > 2 {
			pv, pt, err := eval(1)
			if err != nil {
				return "", Type{}, err
			}
			pos := g.coerce(pv, pt, Type{K: KInt})
			vv, vt, err := eval(2)
			if err != nil {
				return "", Type{}, err
			}
			va := g.coerce(vv, vt, Type{K: KAny})
			g.line("rt_tbl_insert_at(%s, %s, %s);", tbl, va, pos)
		} else {
			vv, vt, err := eval(1)
			if err != nil {
				return "", Type{}, err
			}
			va := g.coerce(vv, vt, Type{K: KAny})
			g.line("rt_tbl_insert(%s, %s);", tbl, va)
		}
		return nilVal()
	case "table.remove":
		tv, tt, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		tbl := g.coerce(tv, tt, Type{K: KTable})
		res := g.newTemp("Val")
		if len(allArgs) > 1 {
			pv, pt, err := eval(1)
			if err != nil {
				return "", Type{}, err
			}
			pos := g.coerce(pv, pt, Type{K: KInt})
			g.line("%s = rt_tbl_remove_at(%s, %s);", res, tbl, pos)
		} else {
			g.line("%s = rt_tbl_remove(%s);", res, tbl)
		}
		return res, Type{K: KAny}, nil
	case "table.clear":
		tv, tt, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		tbl := g.coerce(tv, tt, Type{K: KTable})
		g.line("rt_tbl_clear(%s);", tbl)
		return nilVal()
	case "table.concat":
		tv, tt, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		tbl := g.coerce(tv, tt, Type{K: KTable})
		sep := g.strLit("")
		if len(allArgs) > 1 {
			sv, st, err := eval(1)
			if err != nil {
				return "", Type{}, err
			}
			if st.K == KNil {
				sep = g.strLit("")
			} else {
				sep = g.coerce(sv, st, Type{K: KString})
			}
		}
		res := g.newTemp("Str*")
		g.line("%s = rt_tbl_concat(%s, %s);", res, tbl, sep)
		return res, Type{K: KString}, nil
	case "io.open", "io.writefile", "os.rename", "ffi.sym":
		a0, t0, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		a1, t1, err := eval(1)
		if err != nil {
			return "", Type{}, err
		}
		x0 := g.coerce(a0, t0, Type{K: KAny})
		x1 := g.coerce(a1, t1, Type{K: KAny})
		res := g.newTemp("Val")
		cname := map[string]string{"io.open": "rt_io_open", "io.writefile": "rt_io_writefile", "os.rename": "rt_os_rename", "ffi.sym": "rt_ffi_sym"}[name]
		g.line("%s = %s(%s, %s);", res, cname, x0, x1)
		if name == "io.writefile" || name == "os.rename" {
			bres := g.newTemp("bool")
			g.line("%s = rt_unbox_b(%s);", bres, res)
			return bres, Type{K: KBool}, nil
		}
		return res, Type{K: KAny}, nil
	case "io.close", "io.flush", "io.readfile", "os.getenv", "os.execute", "os.remove", "os.sleep", "ffi.load", "ffi.close":
		a0, t0, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		x0 := g.coerce(a0, t0, Type{K: KAny})
		cname := map[string]string{
			"io.close": "rt_io_close", "io.flush": "rt_io_flush", "io.readfile": "rt_io_readfile",
			"os.getenv": "rt_os_getenv", "os.execute": "rt_os_execute", "os.remove": "rt_os_remove",
			"os.sleep": "rt_os_sleep", "ffi.load": "rt_ffi_load",
		}[name]
		if name == "ffi.close" {
			g.line("rt_ffi_close(%s);", x0)
			return "rt_nil()", Type{K: KNil}, nil
		}
		res := g.newTemp("Val")
		g.line("%s = %s(%s);", res, cname, x0)
		switch name {
		case "io.close", "io.flush", "os.remove":
			bres := g.newTemp("bool")
			g.line("%s = rt_unbox_b(%s);", bres, res)
			return bres, Type{K: KBool}, nil
		case "os.execute":
			ires := g.newTemp("int64_t")
			g.line("%s = rt_unbox_i(%s);", ires, res)
			return ires, Type{K: KInt}, nil
		}
		return res, Type{K: KAny}, nil
	case "io.read":
		a0, t0, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		x0 := g.coerce(a0, t0, Type{K: KAny})
		x1 := "rt_nil()"
		if len(allArgs) > 1 {
			a1, t1, err := eval(1)
			if err != nil {
				return "", Type{}, err
			}
			x1 = g.coerce(a1, t1, Type{K: KAny})
		}
		res := g.newTemp("Val")
		g.line("%s = rt_io_read(%s, %s);", res, x0, x1)
		return res, Type{K: KAny}, nil
	case "io.write":
		a0, t0, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		fh := g.coerce(a0, t0, Type{K: KAny})
		last := ""
		for i := 1; i < len(allArgs); i++ {
			av, at, err := eval(i)
			if err != nil {
				return "", Type{}, err
			}
			xa := g.coerce(av, at, Type{K: KAny})
			v := g.newTemp("Val")
			g.line("%s = rt_io_writestr(%s, %s);", v, fh, xa)
			last = v
		}
		if last == "" {
			last = g.newTemp("Val")
			g.line("%s = rt_box_bool(true);", last)
		}
		bres := g.newTemp("bool")
		g.line("%s = rt_unbox_b(%s);", bres, last)
		return bres, Type{K: KBool}, nil
	case "os.time", "os.clock", "os.getcwd", "os.platform", "os.args":
		cname := map[string]string{"os.time": "rt_os_time", "os.clock": "rt_os_clock", "os.getcwd": "rt_os_getcwd", "os.platform": "rt_os_platform", "os.args": "rt_os_args"}[name]
		vres := g.newTemp("Val")
		g.line("%s = %s();", vres, cname)
		switch name {
		case "os.time":
			res := g.newTemp("int64_t")
			g.line("%s = rt_unbox_i(%s);", res, vres)
			return res, Type{K: KInt}, nil
		case "os.clock":
			res := g.newTemp("double")
			g.line("%s = rt_unbox_f(%s);", res, vres)
			return res, Type{K: KFloat}, nil
		case "os.getcwd", "os.platform":
			res := g.newTemp("Str*")
			g.line("%s = rt_unbox_s(%s);", res, vres)
			return res, Type{K: KString}, nil
		case "os.args":
			res := g.newTemp("Tbl*")
			g.line("%s = rt_unbox_t(%s);", res, vres)
			return res, Type{K: KTable}, nil
		}
		return vres, Type{K: KAny}, nil
	case "os.exit":
		x0 := "rt_nil()"
		if len(allArgs) > 0 {
			a0, t0, err := eval(0)
			if err != nil {
				return "", Type{}, err
			}
			x0 = g.coerce(a0, t0, Type{K: KAny})
		}
		g.line("rt_os_exit(%s);", x0)
		return "rt_nil()", Type{K: KNil}, nil
	case "ffi.call_i", "ffi.call_d":
		fnVal, fnT, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		fnAny := g.coerce(fnVal, fnT, Type{K: KAny})
		n := len(allArgs) - 1
		var arr string
		if n > 0 {
			arr = g.newArray("Val", n)
			for i := 0; i < n; i++ {
				av, at, err := eval(i + 1)
				if err != nil {
					return "", Type{}, err
				}
				xa := g.coerce(av, at, Type{K: KAny})
				g.line("%s[%d] = %s;", arr, i, xa)
			}
		} else {
			arr = "NULL"
		}
		res := g.newTemp("Val")
		cname := "rt_ffi_call_i"
		if name == "ffi.call_d" {
			cname = "rt_ffi_call_d"
		}
		g.line("%s = %s(%s, %d, %s);", res, cname, fnAny, n, arr)
		return res, Type{K: KAny}, nil
	}
	return "", Type{}, fmt.Errorf("type error: builtin %q is not implemented in the C backend", name)
}

func (g *cgen) toDouble(v string, t Type) string {
	if t.K == KAny || t.K == KUnknown {
		return fmt.Sprintf("rt_unbox_f(%s)", v)
	}
	return g.coerce(v, t, Type{K: KFloat})
}

func (g *cgen) toInt64(v string, t Type) string {
	if t.K == KInt {
		return v
	}
	if t.K == KAny || t.K == KUnknown {
		return fmt.Sprintf("rt_unbox_i(%s)", v)
	}
	return g.coerce(v, t, Type{K: KInt})
}

// ---------------- statements ----------------

type cLoop struct {
	breakL, contL int
}

func (g *cgen) genStmt(st ast.Stmt) error {
	switch s := st.(type) {
	case *ast.LocalStmt:
		syms := g.r.localSyms[s]
		// Evaluate every initializer left-to-right into snapshots before any
		// of the new locals become visible; extra values are still evaluated.
		rawVals := make([]string, len(s.Values))
		rawTypes := make([]Type, len(s.Values))
		for i, ve := range s.Values {
			v, t, err := g.emitExpr(ve)
			if err != nil {
				return err
			}
			rawVals[i] = g.snap(v, t)
			rawTypes[i] = t
		}
		for i, sym := range syms {
			var cv string
			if i < len(s.Values) {
				cv = g.coerce(rawVals[i], rawTypes[i], sym.Type)
			} else {
				cv = cDefaultC(sym.Type)
			}
			if sym.Captured {
				cell := g.newCapturedCell(sym)
				g.line("*%s = %s;", cell, cv)
			} else {
				g.line("%s = %s;", g.symLValue(sym), cv)
			}
		}
		return nil
	case *ast.LocalFuncStmt:
		sym := g.r.localFuncSym[s]
		fi := g.r.funcsByLit[s.Func]
		if sym.Captured {
			// Allocate the cell before creating the closure so recursive
			// self-references capture a valid shared cell.
			cell := g.newCapturedCell(sym)
			val := g.closureExpr(fi)
			cv := g.coerce(val, Type{K: KFunc, Fn: fi}, sym.Type)
			g.line("*%s = %s;", cell, cv)
		} else {
			val := g.closureExpr(fi)
			cv := g.coerce(val, Type{K: KFunc, Fn: fi}, sym.Type)
			g.line("%s = %s;", g.symLValue(sym), cv)
		}
		return nil
	case *ast.FuncDeclStmt:
		fi := g.r.funcsByLit[s.Func]
		val := g.closureExpr(fi)
		if sym := g.r.funcDeclSym[s]; sym != nil {
			cv := g.coerce(val, Type{K: KFunc, Fn: fi}, sym.Type)
			g.line("%s = %s;", g.symLValue(sym), cv)
			return nil
		}
		return g.genAssignTarget(s.Target, g.snap(val, Type{K: KFunc, Fn: fi}), Type{K: KFunc, Fn: fi})
	case *ast.AssignStmt:
		return g.genAssign(s)
	case *ast.ExprStmt:
		_, _, err := g.emitExpr(s.X)
		return err
	case *ast.ReturnStmt:
		if len(s.Values) == 0 {
			rt := g.curFn.ReturnType
			if rt.K == KFloat {
				g.line("rt_die_msg(\"function must return a number\"); return 0.0;")
			} else if rt.K == KNil || rt.K == KAny || rt.K == KUnknown {
				g.line("return rt_nil();")
			} else {
				g.line("rt_die_msg(\"function must return a value\"); return %s;", cDefaultC(rt))
			}
			return nil
		}
		v, t, err := g.emitExpr(s.Values[0])
		if err != nil {
			return err
		}
		v = g.snap(v, t)
		rt := g.curFn.ReturnType
		if rt.K == KNil || rt.K == KUnknown {
			rt = Type{K: KAny}
		}
		g.line("return %s;", g.coerce(v, t, rt))
		return nil
	case *ast.BreakStmt:
		lp, _ := g.loopCtxForBreak()
		g.line("goto L%d;", lp)
		return nil
	case *ast.ContinueStmt:
		_, lp := g.loopCtxForBreak()
		g.line("goto L%d;", lp)
		return nil
	case *ast.DoStmt:
		for _, b := range s.Body {
			if err := g.genStmt(b); err != nil {
				return err
			}
		}
		return nil
	case *ast.IfStmt:
		if len(s.Clauses) == 0 {
			return nil
		}
		// Constant-condition branch elimination.
		clauses := s.Clauses
		start := 0
		for start < len(clauses) {
			c, ok := evalConst(clauses[start].Cond)
			if !ok {
				break
			}
			if constTruthy(c) {
				for _, b := range clauses[start].Body {
					if err := g.genStmt(b); err != nil {
						return err
					}
				}
				return nil
			}
			start++
		}
		if start >= len(clauses) {
			for _, b := range s.Else {
				if err := g.genStmt(b); err != nil {
					return err
				}
			}
			return nil
		}
		clauses = clauses[start:]
		// Each elseif condition is evaluated inside the else block of the
		// previous clause. That keeps any temporaries declared while emitting
		// the condition in the right C scope and preserves lazy evaluation.
		var genClause func(i int) error
		genClause = func(i int) error {
			cl := clauses[i]
			cc, err := g.emitCondExpr(cl.Cond)
			if err != nil {
				return err
			}
			g.line("if (%s) {", cc)
			g.indent++
			for _, b := range cl.Body {
				if err := g.genStmt(b); err != nil {
					return err
				}
			}
			g.indent--
			if i+1 < len(clauses) {
				g.line("} else {")
				g.indent++
				if err := genClause(i + 1); err != nil {
					return err
				}
				g.indent--
				g.line("}")
			} else if len(s.Else) > 0 {
				g.line("} else {")
				g.indent++
				for _, b := range s.Else {
					if err := g.genStmt(b); err != nil {
						return err
					}
				}
				g.indent--
				g.line("}")
			} else {
				g.line("}")
			}
			return nil
		}
		return genClause(0)
	case *ast.WhileStmt:
		always := false
		if c, ok := evalConst(s.Cond); ok {
			if !constTruthy(c) {
				return nil // while false / while nil
			}
			always = true
		}
		contL := g.newLabel()
		breakL := g.newLabel()
		g.line("L%d: ;", contL)
		if !always {
			cc, err := g.emitCondExpr(s.Cond)
			if err != nil {
				return err
			}
			g.line("if (!(%s)) goto L%d;", cc, breakL)
		}
		g.loopStack = append(g.loopStack, cLoop{breakL: breakL, contL: contL})
		for _, b := range s.Body {
			if err := g.genStmt(b); err != nil {
				return err
			}
		}
		g.loopStack = g.loopStack[:len(g.loopStack)-1]
		g.line("goto L%d;", contL)
		g.line("L%d: ;", breakL)
		return nil
	case *ast.RepeatStmt:
		bodyL := g.newLabel()
		condL := g.newLabel()
		breakL := g.newLabel()
		g.line("L%d: ;", bodyL)
		g.loopStack = append(g.loopStack, cLoop{breakL: breakL, contL: condL})
		for _, b := range s.Body {
			if err := g.genStmt(b); err != nil {
				return err
			}
		}
		g.loopStack = g.loopStack[:len(g.loopStack)-1]
		g.line("L%d: ;", condL)
		cc, err := g.emitCondExpr(s.Cond)
		if err != nil {
			return err
		}
		g.line("if (!(%s)) goto L%d;", cc, bodyL)
		g.line("L%d: ;", breakL)
		return nil
	case *ast.ForNumStmt:
		return g.genForNum(s)
	case *ast.ForInStmt:
		return g.genForIn(s)
	}
	return fmt.Errorf("internal: unsupported statement %T", st)
}

func (g *cgen) loopCtxForBreak() (int, int) {
	if len(g.loopStack) == 0 {
		return 0, 0
	}
	lp := g.loopStack[len(g.loopStack)-1]
	return lp.breakL, lp.contL
}

func (g *cgen) closureExpr(fi *FuncInfo) string {
	name := g.newTemp("Clo*")
	env := "NULL"
	if fi.NeedsEnv {
		// Snapshot the current environment by value: cell pointers shared for
		// outer variables, while locals redeclared in later loop iterations get
		// new cells in the live env without affecting this closure's snapshot.
		cur := g.curFn
		if cur != nil && cur.EnvAlloc {
			snap := g.newTemp(g.envType(cur) + "*")
			g.line("%s = (%s*)gc_alloc(sizeof(%s));", snap, g.envType(cur), g.envType(cur))
			g.line("*%s = *myenv;", snap)
			env = fmt.Sprintf("(void*)%s", snap)
		}
	}
	g.line("%s = rt_clo_new(wrap_%d, %s);", name, fi.ID, env)
	return name
}

type preparedTarget struct {
	isVar    bool
	sym      *Symbol
	xt       Type
	xv       string // snapshot of X (typed if xt concrete, else any)
	kt       Type
	kv       string // snapshot of Index
	isTable  bool
	keyIsInt bool
	tableP   string // Tbl* when isTable
	ki       string // int64 key when keyIsInt
	keyAny   string // Val key (lazily built)
	xAny     string // Val object (lazily built)
}

func (g *cgen) buildKeyAny(t *preparedTarget) string {
	if t.keyAny == "" {
		if t.keyIsInt {
			t.keyAny = g.snap(boxExpr(t.ki, Type{K: KInt}), Type{K: KAny})
		} else {
			t.keyAny = g.snap(g.coerce(t.kv, t.kt, Type{K: KAny}), Type{K: KAny})
		}
	}
	return t.keyAny
}

func (g *cgen) buildXAny(t *preparedTarget) string {
	if t.xAny == "" {
		t.xAny = g.snap(g.coerce(t.xv, t.xt, Type{K: KAny}), Type{K: KAny})
	}
	return t.xAny
}

// prepareTarget evaluates and snapshots the table/index expressions of an
// assignment target in source order.
func (g *cgen) prepareTarget(tgt ast.Expr) (preparedTarget, error) {
	var pt preparedTarget
	switch t := tgt.(type) {
	case *ast.Var:
		pt.isVar = true
		pt.sym = g.r.varSym[t]
		return pt, nil
	case *ast.IndexExpr:
		xt := g.r.exprType(g.curFn, t.X)
		xv, xt2, err := g.emitExpr(t.X)
		if err != nil {
			return pt, err
		}
		xv = g.snap(xv, xt2)
		kt := g.r.exprType(g.curFn, t.Index)
		kv, kt2, err := g.emitExpr(t.Index)
		if err != nil {
			return pt, err
		}
		kv = g.snap(kv, kt2)
		pt.xt, pt.xv = xt, xv
		pt.kt, pt.kv = kt, kv
		pt.isTable = xt.K == KTable
		if pt.isTable {
			pt.tableP = xv
			if kt.K == KInt {
				pt.keyIsInt = true
				pt.ki = kv
			}
		} else if kt.K == KInt {
			pt.keyIsInt = true
			pt.ki = kv
		}
		return pt, nil
	}
	return pt, fmt.Errorf("internal: bad assignment target %T", tgt)
}

func (g *cgen) writeTarget(pt *preparedTarget, val string, valT Type) error {
	if pt.isVar {
		cv := g.coerce(val, valT, pt.sym.Type)
		g.line("%s = %s;", g.symLValue(pt.sym), cv)
		return nil
	}
	if pt.isTable && pt.keyIsInt && valT.K == KBool {
		bv := g.coerce(val, valT, Type{K: KBool})
		g.line("rt_tbl_set_b_i(%s, %s, %s);", pt.tableP, pt.ki, bv)
		return nil
	}
	va := g.snap(g.coerce(val, valT, Type{K: KAny}), Type{K: KAny})
	if pt.isTable {
		if pt.keyIsInt {
			g.line("rt_tbl_set_i(%s, %s, %s);", pt.tableP, pt.ki, va)
			return nil
		}
		ka := g.buildKeyAny(pt)
		g.line("rt_tbl_set(%s, %s, %s);", pt.tableP, ka, va)
		return nil
	}
	xa := g.buildXAny(pt)
	ka := g.buildKeyAny(pt)
	g.line("rt_index_set(%s, %s, %s);", xa, ka, va)
	return nil
}

func (g *cgen) genAssignTarget(tgt ast.Expr, val string, valT Type) error {
	pt, err := g.prepareTarget(tgt)
	if err != nil {
		return err
	}
	return g.writeTarget(&pt, val, valT)
}

func (g *cgen) genAssign(s *ast.AssignStmt) error {
	// compound assignment (single target)
	if len(s.Targets) == 1 && len(s.Ops) == 1 && s.Ops[0] != "" && len(s.Values) > 0 {
		tgt := s.Targets[0]
		op := s.Ops[0]
		if v, ok := tgt.(*ast.Var); ok {
			sym := g.r.varSym[v]
			old, ot, err := g.emitExpr(v)
			if err != nil {
				return err
			}
			old = g.snap(old, ot)
			rv, rt, err := g.emitExpr(s.Values[0])
			if err != nil {
				return err
			}
			rv = g.snap(rv, rt)
			if op == ".." {
				ls := g.toStrVal(old, ot)
				rs := g.toStrVal(rv, rt)
				res := g.newTemp("Str*")
				g.line("%s = rt_str_concat(%s, %s);", res, ls, rs)
				g.line("%s = %s;", g.symLValue(sym), g.coerce(res, Type{K: KString}, sym.Type))
				return nil
			}
			resT := g.r.compoundResultType(sym.Type, rt, op)
			res, actualT, err := g.emitArith(op, old, sym.Type, rv, rt, resT)
			if err != nil {
				return err
			}
			if actualT.K == KAny && resT.K == KInt {
				resT = Type{K: KInt}
			}
			g.line("%s = %s;", g.symLValue(sym), g.coerce(res, actualT, sym.Type))
			return nil
		}
		if _, ok := tgt.(*ast.IndexExpr); ok {
			pt, err := g.prepareTarget(tgt)
			if err != nil {
				return err
			}
			oldVal := g.newTemp("Val")
			if pt.isTable {
				if pt.keyIsInt {
					g.line("%s = rt_tbl_get_i(%s, %s);", oldVal, pt.tableP, pt.ki)
				} else {
					ka := g.buildKeyAny(&pt)
					g.line("%s = rt_tbl_get(%s, %s);", oldVal, pt.tableP, ka)
				}
			} else {
				xa := g.buildXAny(&pt)
				ka := g.buildKeyAny(&pt)
				g.line("%s = rt_index_get(%s, %s);", oldVal, xa, ka)
			}
			rv, rt, err := g.emitExpr(s.Values[0])
			if err != nil {
				return err
			}
			rv = g.snap(rv, rt)
			rvAny := g.snap(g.coerce(rv, rt, Type{K: KAny}), Type{K: KAny})
			res := g.newTemp("Val")
			switch op {
			case "+":
				g.line("%s = rt_add(%s, %s);", res, oldVal, rvAny)
			case "-":
				g.line("%s = rt_sub(%s, %s);", res, oldVal, rvAny)
			case "*":
				g.line("%s = rt_mul(%s, %s);", res, oldVal, rvAny)
			case "/":
				g.line("%s = rt_div(%s, %s);", res, oldVal, rvAny)
			case "%":
				g.line("%s = rt_mod(%s, %s);", res, oldVal, rvAny)
			case "//":
				g.line("%s = rt_idiv(%s, %s);", res, oldVal, rvAny)
			case "^":
				g.line("%s = rt_pow(%s, %s);", res, oldVal, rvAny)
			case "..":
				ls := g.newTemp("Str*")
				rs := g.newTemp("Str*")
				cs := g.newTemp("Str*")
				g.line("%s = rt_tostr(%s);", ls, oldVal)
				g.line("%s = rt_tostr(%s);", rs, rvAny)
				g.line("%s = rt_str_concat(%s, %s);", cs, ls, rs)
				g.line("%s = rt_box_str(%s);", res, cs)
			default:
				return fmt.Errorf("internal: unsupported compound op %q", op)
			}
			if pt.isTable {
				if pt.keyIsInt {
					g.line("rt_tbl_set_i(%s, %s, %s);", pt.tableP, pt.ki, res)
				} else {
					ka := g.buildKeyAny(&pt)
					g.line("rt_tbl_set(%s, %s, %s);", pt.tableP, ka, res)
				}
			} else {
				xa := g.buildXAny(&pt)
				ka := g.buildKeyAny(&pt)
				g.line("rt_index_set(%s, %s, %s);", xa, ka, res)
			}
			return nil
		}
	}
	// Plain assignment: evaluate target table/key expressions first (Lua
	// evaluates all expressions before performing assignments), then evaluate
	// and snapshot every RHS expression left-to-right.
	targets := make([]preparedTarget, len(s.Targets))
	for i, tgt := range s.Targets {
		pt, err := g.prepareTarget(tgt)
		if err != nil {
			return err
		}
		targets[i] = pt
	}
	vals := make([]string, len(s.Targets))
	valTypes := make([]Type, len(s.Targets))
	for i, ve := range s.Values {
		v, t, err := g.emitExpr(ve)
		if err != nil {
			return err
		}
		if i < len(s.Targets) {
			vals[i] = g.snap(v, t)
			valTypes[i] = t
		}
	}
	for i := range s.Targets {
		if i >= len(s.Values) {
			vals[i] = "rt_nil()"
			valTypes[i] = Type{K: KNil}
		}
		if err := g.writeTarget(&targets[i], vals[i], valTypes[i]); err != nil {
			return err
		}
	}
	return nil
}

// analyzeLinear decomposes an integer expression into A*acc + B*loop + C
// (coefficients wrap modulo 2^64). Only side-effect-free arithmetic is
// accepted.
func (g *cgen) analyzeLinear(e ast.Expr, loopSym, accSym *Symbol) (uint64, uint64, uint64, bool) {
	switch x := e.(type) {
	case *ast.IntLit:
		return 0, 0, uint64(x.Value), true
	case *ast.ParenExpr:
		return g.analyzeLinear(x.X, loopSym, accSym)
	case *ast.Var:
		sym := g.r.varSym[x]
		if sym == nil {
			return 0, 0, 0, false
		}
		if sym == accSym {
			return 1, 0, 0, true
		}
		if sym == loopSym {
			return 0, 1, 0, true
		}
		return 0, 0, 0, false
	case *ast.UnaryExpr:
		if x.Op == "-" {
			a, b, c, ok := g.analyzeLinear(x.X, loopSym, accSym)
			return -a, -b, -c, ok
		}
		return 0, 0, 0, false
	case *ast.BinaryExpr:
		switch x.Op {
		case "+", "-":
			a1, b1, c1, ok1 := g.analyzeLinear(x.Left, loopSym, accSym)
			if !ok1 {
				return 0, 0, 0, false
			}
			a2, b2, c2, ok2 := g.analyzeLinear(x.Right, loopSym, accSym)
			if !ok2 {
				return 0, 0, 0, false
			}
			if x.Op == "+" {
				return a1 + a2, b1 + b2, c1 + c2, true
			}
			return a1 - a2, b1 - b2, c1 - c2, true
		case "*":
			var lit *ast.IntLit
			var other ast.Expr
			if l, ok := x.Left.(*ast.IntLit); ok {
				lit, other = l, x.Right
			} else if l, ok := x.Right.(*ast.IntLit); ok {
				lit, other = l, x.Left
			} else {
				return 0, 0, 0, false
			}
			a, b, c, ok := g.analyzeLinear(other, loopSym, accSym)
			if !ok {
				return 0, 0, 0, false
			}
			k := uint64(lit.Value)
			return a * k, b * k, c * k, true
		case "<<":
			lit, ok := x.Right.(*ast.IntLit)
			if !ok || lit.Value < 0 || lit.Value >= 64 {
				return 0, 0, 0, false
			}
			a, b, c, ok2 := g.analyzeLinear(x.Left, loopSym, accSym)
			if !ok2 {
				return 0, 0, 0, false
			}
			k := uint64(1) << uint(lit.Value)
			return a * k, b * k, c * k, true
		}
	}
	return 0, 0, 0, false
}

// matchAffineFor recognises:
//
//	for i = a, b, d do acc = (A*acc + B*i + C) & M end
//
// where M = 2^k-1 (k <= 32) and d is a positive constant.
func (g *cgen) matchAffineFor(s *ast.ForNumStmt, info *forInfo) (*Symbol, uint64, uint64, uint64, uint64, int64, bool) {
	if info.Sym.Type.K != KInt || info.Sym.Captured || info.Sym.IsGlobal {
		return nil, 0, 0, 0, 0, 0, false
	}
	if len(s.Body) != 1 {
		return nil, 0, 0, 0, 0, 0, false
	}
	as, ok := s.Body[0].(*ast.AssignStmt)
	if !ok || len(as.Targets) != 1 || len(as.Values) != 1 || len(as.Ops) != 1 || as.Ops[0] != "" {
		return nil, 0, 0, 0, 0, 0, false
	}
	tv, ok := as.Targets[0].(*ast.Var)
	if !ok {
		return nil, 0, 0, 0, 0, 0, false
	}
	acc := g.r.varSym[tv]
	if acc == nil || acc.IsGlobal || acc.Captured || acc.Type.K != KInt || acc == info.Sym {
		return nil, 0, 0, 0, 0, 0, false
	}
	// top-level mask: expr & M
	bin, ok := as.Values[0].(*ast.BinaryExpr)
	if !ok || bin.Op != "&" {
		return nil, 0, 0, 0, 0, 0, false
	}
	lit, ok := bin.Right.(*ast.IntLit)
	if !ok || lit.Value <= 0 {
		return nil, 0, 0, 0, 0, 0, false
	}
	m := uint64(lit.Value)
	if m > 0xFFFFFFFF || (m&(m+1)) != 0 {
		return nil, 0, 0, 0, 0, 0, false
	}
	a, b, c, ok := g.analyzeLinear(bin.Left, info.Sym, acc)
	if !ok {
		return nil, 0, 0, 0, 0, 0, false
	}
	d := int64(1)
	if s.Step != nil {
		sl, ok := s.Step.(*ast.IntLit)
		if !ok || sl.Value <= 0 || sl.Value > (1<<30) {
			return nil, 0, 0, 0, 0, 0, false
		}
		d = sl.Value
	}
	return acc, a & m, b & m, c & m, m, d, true
}

// assignLoopVar writes a fresh loop-variable binding. Captured loop variables
// get a new heap cell on every iteration so closures made in different
// iterations do not share the same cell.
func (g *cgen) assignLoopVar(sym *Symbol, val string, from Type) {
	cv := g.coerce(val, from, sym.Type)
	if sym.Captured {
		cell := g.newCapturedCell(sym)
		g.line("*%s = %s;", cell, cv)
	} else {
		g.line("%s = %s;", g.symLValue(sym), cv)
	}
}

func (g *cgen) genForNum(s *ast.ForNumStmt) error {
	info := g.r.forInfos[s]
	loopT := info.Sym.Type
	if loopT.K != KInt && loopT.K != KFloat {
		return fmt.Errorf("type error: numeric for loop requires numeric bounds")
	}
	// Evaluate start, limit and step once, left-to-right, into snapshots.
	sv, st, err := g.emitExpr(s.Start)
	if err != nil {
		return err
	}
	sv = g.snap(g.coerce(sv, st, loopT), loopT)
	lv, lt, err := g.emitExpr(s.Limit)
	if err != nil {
		return err
	}
	lv = g.snap(g.coerce(lv, lt, loopT), loopT)
	var stepv string
	if s.Step != nil {
		v, t, err := g.emitExpr(s.Step)
		if err != nil {
			return err
		}
		stepv = g.snap(g.coerce(v, t, loopT), loopT)
	} else if loopT.K == KFloat {
		stepv = "1.0"
	} else {
		stepv = "1"
	}
	if loopT.K == KInt {
		if acc, A, B, C, M, d, ok := g.matchAffineFor(s, info); ok {
			g.emitAffineFor(s, info, acc, A, B, C, M, d, sv, lv)
			return nil
		}
		// Constant step (used for tighter overflow guards).
		constStep := false
		var cstep int64 = 1
		if s.Step == nil {
			constStep = true
		} else if sc, ok := evalConst(s.Step); ok && sc.k == ckInt {
			constStep = true
			cstep = sc.i
		}
		sVar := g.newTemp("int64_t")
		lVar := g.newTemp("int64_t")
		dVar := g.newTemp("int64_t")
		iv := g.newTemp("int64_t")
		g.line("%s = %s;", sVar, sv)
		g.line("%s = %s;", lVar, lv)
		g.line("%s = %s;", dVar, stepv)
		g.line("if (%s == 0) rt_die_msg(\"for step is zero\");", dVar)
		g.line("%s = %s;", iv, sVar)
		condL := g.newLabel()
		stepL := g.newLabel()
		breakL := g.newLabel()
		g.line("L%d: ;", condL)
		if constStep {
			if cstep > 0 {
				g.line("if (!(%s <= %s)) goto L%d;", iv, lVar, breakL)
			} else {
				g.line("if (!(%s >= %s)) goto L%d;", iv, lVar, breakL)
			}
		} else {
			g.line("if (!((%s > 0) ? (%s <= %s) : (%s >= %s))) goto L%d;", dVar, iv, lVar, iv, lVar, breakL)
		}
		g.loopStack = append(g.loopStack, cLoop{breakL: breakL, contL: stepL})
		g.assignLoopVar(info.Sym, iv, Type{K: KInt})
		for _, b := range s.Body {
			if err := g.genStmt(b); err != nil {
				return err
			}
		}
		g.loopStack = g.loopStack[:len(g.loopStack)-1]
		g.line("L%d: ;", stepL)
		if constStep && cstep > 0 {
			threshold := int64(uint64(math.MaxInt64) - uint64(cstep))
			g.line("if (%s > %s) goto L%d;", iv, cIntLiteral(threshold), breakL)
			g.line("%s = %s + %s;", iv, iv, cIntLiteral(cstep))
		} else if constStep && cstep < 0 {
			minI := int64(math.MinInt64)
			threshold := int64(uint64(minI) - uint64(cstep))
			g.line("if (%s < %s) goto L%d;", iv, cIntLiteral(threshold), breakL)
			g.line("%s = %s + %s;", iv, iv, cIntLiteral(cstep))
		} else if constStep {
			// step 0 already rejected above
			g.line("goto L%d;", breakL)
		} else {
			g.line("if (%s > 0) { if (%s > (int64_t)((uint64_t)INT64_MAX - (uint64_t)%s)) goto L%d; }", dVar, iv, dVar, breakL)
			g.line("else { if (%s < (int64_t)((uint64_t)INT64_MIN - (uint64_t)%s)) goto L%d; }", iv, dVar, breakL)
			g.line("%s = %s + %s;", iv, iv, dVar)
		}
		g.line("goto L%d;", condL)
		g.line("L%d: ;", breakL)
		return nil
	}
	// Float numeric for.
	dVar := g.newTemp("double")
	lVar := g.newTemp("double")
	iv := g.newTemp("double")
	g.line("%s = %s;", dVar, stepv)
	g.line("%s = %s;", lVar, lv)
	g.line("if (%s == 0.0) rt_die_msg(\"for step is zero\");", dVar)
	g.line("%s = %s;", iv, sv)
	condL := g.newLabel()
	stepL := g.newLabel()
	breakL := g.newLabel()
	g.line("L%d: ;", condL)
	g.line("if (!((%s > 0) ? (%s <= %s) : (%s >= %s))) goto L%d;", dVar, iv, lVar, iv, lVar, breakL)
	g.loopStack = append(g.loopStack, cLoop{breakL: breakL, contL: stepL})
	g.assignLoopVar(info.Sym, iv, Type{K: KFloat})
	for _, b := range s.Body {
		if err := g.genStmt(b); err != nil {
			return err
		}
	}
	g.loopStack = g.loopStack[:len(g.loopStack)-1]
	g.line("L%d: ;", stepL)
	g.line("%s = %s + %s;", iv, iv, dVar)
	g.line("goto L%d;", condL)
	g.line("L%d: ;", breakL)
	return nil
}

func (g *cgen) emitAffineFor(s *ast.ForNumStmt, info *forInfo, acc *Symbol, A, B, C, M uint64, d int64, sv, lv string) {
	const U uint64 = 64
	var S0, S1 uint64
	pow := uint64(1)
	for j := uint64(0); j < U; j++ {
		S0 += pow
		S1 += (U - 1 - j) * pow
		pow *= A
	}
	Au := pow & M
	P := (B * S0) & M
	Q := (C*S0 + B*uint64(d)*S1) & M

	lim := g.newTemp("int64_t")
	stv := g.newTemp("int64_t")
	cnt := g.newTemp("__int128")
	iv := g.newTemp("__int128")
	g.line("%s = %s;", lim, lv)
	g.line("%s = %s;", stv, sv)
	g.line("%s = 0;", cnt)
	g.line("if ((__int128)%s <= (__int128)%s) %s = ((__int128)%s - (__int128)%s) / %s + 1;", stv, lim, cnt, lim, stv, cIntLiteral(d))
	g.line("if (%s > 0) {", cnt)
	g.indent++
	svv := g.newTemp("uint64_t")
	g.line("%s = ((uint64_t)(%s)) & 0x%XULL;", svv, g.symLValue(acc), M)
	g.line("%s = %s;", iv, stv)
	g.line("while (%s >= %d) {", cnt, U)
	g.indent++
	g.line("%s = (0x%XULL * %s + 0x%XULL * (uint64_t)%s + 0x%XULL) & 0x%XULL;", svv, Au, svv, P, iv, Q, M)
	g.line("%s += %s;", iv, cIntLiteral(int64(U)*d))
	g.line("%s -= %d;", cnt, U)
	g.indent--
	g.line("}")
	g.line("%s = (int64_t)%s;", g.symLValue(acc), svv)
	g.line("while (%s > 0) {", cnt)
	g.indent++
	g.line("%s = (int64_t)%s;", g.symLValue(info.Sym), iv)
	if err := g.genStmt(s.Body[0]); err != nil {
		panic(err)
	}
	g.line("%s += %s;", iv, cIntLiteral(d))
	g.line("%s--;", cnt)
	g.indent--
	g.line("}")
	g.indent--
	g.line("}")
}

func (g *cgen) genForIn(s *ast.ForInStmt) error {
	syms := g.r.forInSyms[s]
	tv, tt, err := g.emitExpr(s.Table)
	if err != nil {
		return err
	}
	// Snapshot the iterator table expression once; mutating the original
	// variable inside the loop must not change what is iterated.
	tbl := g.newTemp("Tbl*")
	g.line("%s = %s;", tbl, g.coerce(tv, tt, Type{K: KTable}))
	if s.Kind == "ipairs" {
		idx := g.newTemp("int64_t")
		condL := g.newLabel()
		stepL := g.newLabel()
		breakL := g.newLabel()
		g.line("%s = 1;", idx)
		g.line("L%d: ;", condL)
		g.line("if (!(%s <= rt_len_tbl(%s))) goto L%d;", idx, tbl, breakL)
		if len(syms) > 0 {
			g.assignLoopVar(syms[0], idx, Type{K: KInt})
		}
		val := g.newTemp("Val")
		g.line("%s = rt_tbl_get_i(%s, %s);", val, tbl, idx)
		if len(syms) > 1 {
			g.assignLoopVar(syms[1], val, Type{K: KAny})
		}
		g.loopStack = append(g.loopStack, cLoop{breakL: breakL, contL: stepL})
		for _, b := range s.Body {
			if err := g.genStmt(b); err != nil {
				return err
			}
		}
		g.loopStack = g.loopStack[:len(g.loopStack)-1]
		g.line("L%d: ;", stepL)
		g.line("%s++;", idx)
		g.line("goto L%d;", condL)
		g.line("L%d: ;", breakL)
		return nil
	}
	// pairs over array part then hash entries
	idx := g.newTemp("int64_t")
	condL := g.newLabel()
	stepL := g.newLabel()
	breakL := g.newLabel()
	arrDone := g.newLabel()
	g.line("%s = 0;", idx)
	g.line("L%d: ;", condL)
	g.line("if (!(%s < rt_len_tbl(%s))) goto L%d;", idx, tbl, arrDone)
	key := g.newTemp("Val")
	g.line("%s = rt_box_int(%s + 1);", key, idx)
	val := g.newTemp("Val")
	g.line("%s = rt_tbl_get_i(%s, %s + 1);", val, tbl, idx)
	// pairs() skips nil holes created by sparse integer-key arrays
	g.line("if (%s.tag == T_NIL) goto L%d;", val, stepL)
	if len(syms) > 0 {
		g.assignLoopVar(syms[0], key, Type{K: KAny})
	}
	if len(syms) > 1 {
		g.assignLoopVar(syms[1], val, Type{K: KAny})
	}
	g.loopStack = append(g.loopStack, cLoop{breakL: breakL, contL: stepL})
	for _, b := range s.Body {
		if err := g.genStmt(b); err != nil {
			return err
		}
	}
	g.loopStack = g.loopStack[:len(g.loopStack)-1]
	g.line("L%d: ;", stepL)
	g.line("%s++;", idx)
	g.line("goto L%d;", condL)
	g.line("L%d: ;", arrDone)
	// hash part
	hi := g.newTemp("int64_t")
	cond2 := g.newLabel()
	step2 := g.newLabel()
	skipL := g.newLabel()
	g.line("%s = 0;", hi)
	g.line("L%d: ;", cond2)
	g.line("if (!(%s < (%s)->hcap)) goto L%d;", hi, tbl, breakL)
	g.line("if ((%s)->hash[%s].key.tag == T_NIL) goto L%d;", tbl, hi, skipL)
	keyVal := g.newTemp("Val")
	valVal := g.newTemp("Val")
	g.line("%s = %s->hash[%s].key;", keyVal, tbl, hi)
	g.line("%s = %s->hash[%s].val;", valVal, tbl, hi)
	if len(syms) > 0 {
		g.assignLoopVar(syms[0], keyVal, Type{K: KAny})
	}
	if len(syms) > 1 {
		g.assignLoopVar(syms[1], valVal, Type{K: KAny})
	}
	g.loopStack = append(g.loopStack, cLoop{breakL: breakL, contL: step2})
	for _, b := range s.Body {
		if err := g.genStmt(b); err != nil {
			return err
		}
	}
	g.loopStack = g.loopStack[:len(g.loopStack)-1]
	g.line("L%d: ;", step2)
	g.line("L%d: ;", skipL)
	g.line("%s++;", hi)
	g.line("goto L%d;", cond2)
	g.line("L%d: ;", breakL)
	return nil
}
