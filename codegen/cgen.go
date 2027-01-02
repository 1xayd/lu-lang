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

// CompileOptions controls code generation.
type CompileOptions struct {
	Debug           bool   // emit line tracking and stack-trace info
	File            string // source file name used in debug traces
	ModuleMode      bool   // emit a shared-library module entry instead of main()
	ModuleID        string // canonical module ID for DLL modules
	DLLMode         bool   // main program routes require() through external module DLLs
	Modules         []ModuleDLLRef
	EmbeddedModules []EmbeddedModuleRef
	Trace           bool
	Interactive     bool
	Breakpoints     []DebugBreakpoint
	EmbedMode       bool // emit exported embeddable C API instead of main()
}

// DebugBreakpoint is a source location that pauses the debugger.
type DebugBreakpoint struct {
	File string
	Line int
}

// ModuleDLLRef maps a canonical module ID to its shared-library file name.
type ModuleDLLRef struct {
	ID   string
	File string
}

// EmbeddedModuleRef links a canonical module ID to the synthetic loader
// function emitted by Project.combined().
type EmbeddedModuleRef struct {
	ID       string
	FuncName string
}

// CompileToC compiles Lu source to a self-contained C translation unit.
func CompileToC(src string) (string, error) {
	prog, err := ParseSource(src)
	if err != nil {
		return "", err
	}
	return CompileASTToC(prog, CompileOptions{})
}

// CompileASTToC compiles an already parsed program to C.
func CompileASTToC(prog *ast.Program, opts CompileOptions) (string, error) {
	prog, err := withPrelude(prog)
	if err != nil {
		return "", err
	}
	diagFile := opts.File
	if diagFile == "" {
		diagFile = "main.lu"
	}
	r, err := ResolveProgramWithFile(prog, diagFile)
	if err != nil {
		return "", err
	}
	g := &cgen{
		r:       r,
		opts:    opts,
		strMap:  map[string]int{},
		litDecl: &strings.Builder{},
		protos:  &strings.Builder{},
		funcsB:  &strings.Builder{},
		wrapsB:  &strings.Builder{},
		envsB:   &strings.Builder{},
	}
	if g.opts.File == "" {
		g.opts.File = "main.lu"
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
#include <ctype.h>
#include <limits.h>
#ifdef _WIN32
#define WIN32_LEAN_AND_MEAN
#include <winsock2.h>
#include <ws2tcpip.h>
#include <windows.h>
#include <process.h>
#include <direct.h>
#include <io.h>
#else
#include <dlfcn.h>
#include <unistd.h>
#include <pthread.h>
#include <dirent.h>
#include <sys/stat.h>
#include <sys/types.h>
#include <sys/time.h>
#include <sys/socket.h>
#include <netinet/in.h>
#include <arpa/inet.h>
#include <netdb.h>
#include <fcntl.h>
#include <sched.h>
#endif
#ifndef _WIN32
extern int pthread_getattr_np(pthread_t, pthread_attr_t*);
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
struct Tbl { Val* arr; uint8_t* barr; int64_t arrlen, arrcap; int arrkind; Entry* hash; int64_t hcap, hcount, hdel; struct Tbl* proto; struct Tbl* meta; struct Tbl* weak_next; int weakmode; int weak_registered; };
#define RT_MAX_RET 64
#define RT_RET_INLINE 4
typedef Val (*WrapFn)(void*, int, Val*);
/* Small inline multi-return buffer with a heap spill above RT_RET_INLINE
 * values. Keeping the by-value struct small avoids exhausting the C stack
 * for recursive multi-return functions. */
typedef struct Ret { int32_t n; int32_t pad; Val* big; Val v[RT_RET_INLINE]; } Ret;
typedef Ret (*WrapFnRet)(void*, int, Val*);
/* Guards deep recursion through multi-return functions so excessive depth
 * raises a clean runtime error instead of exhausting the C stack. */
#define RT_MAX_MRET_DEPTH 4096
#if defined(_MSC_VER)
#define RT_THREAD_LOCAL __declspec(thread)
#else
#define RT_THREAD_LOCAL _Thread_local
#endif
static RT_THREAD_LOCAL int rt_mret_depth = 0;
typedef Val (*LuHostRequireFn)(const char*, int64_t);
struct Clo { WrapFn fn; WrapFnRet mfn; void* env; };
/* Thread-local tail-call request slot. A function performing a tail call
 * stores the resolved callee closure and boxed arguments here and returns a
 * dummy value; the surrounding trampoline (rt_call/rt_call_multi or the
 * generated tcall_N wrapper) repeatedly invokes raw wrappers until no pending
 * tail call remains, keeping C stack usage constant. */
typedef struct RtTailState {
    int pending;
    Val fn;
    int argc;
    Val argv[RT_MAX_RET];
} RtTailState;
static RT_THREAD_LOCAL RtTailState rt_tail_state;
/* Trampoline handshake token: a trampoline stores the exact wrapper function
 * address it is about to invoke; that wrapper consumes the token and calls
 * fn_ID raw so pending tail calls bubble to the outer loop. Any other wrapper
 * call (including re-entrant calls across module DLL boundaries, where each
 * runtime has its own token) runs its typed trampoline locally. uintptr_t is
 * used because C does not portably convert function pointers to void*. */
static RT_THREAD_LOCAL uintptr_t rt_trampoline_token = 0;
static int rt_trampoline_consume(uintptr_t self) {
    if (rt_trampoline_token == self && self != 0) {
        rt_trampoline_token = 0;
        return 1;
    }
    return 0;
}
/* Depth guard for ordinary single-return recursion. In addition to a hard
 * depth cap, every guarded function probes the real C stack limit (with a
 * safety margin) so boxed/dynamic functions with larger frames still raise a
 * clean runtime error before hitting the OS guard page. */
#define RT_MAX_CALL_DEPTH 1000000
#define RT_STACK_MARGIN (64u * 1024u)
static RT_THREAD_LOCAL int rt_call_depth = 0;
static RT_THREAD_LOCAL uintptr_t rt_stack_low = 0;
static int rt_stack_ok_slow(void);
static void rt_stack_overflow(void);
static Val rt_call(Val f, int argc, Val* argv);
static Ret rt_call_multi(Val f, int argc, Val* argv);
static Val rt_index_get(Val x, Val k);
static void rt_index_set(Val x, Val k, Val v);
static Val rt_tbl_get_raw(Tbl* t, Val k);
static Val rt_tbl_own_cstr(Tbl* t, const char* ev);
static Val rt_meta_get(Tbl* t, const char* ev);
static Val rt_meta_index(Tbl* t, Val k);
static void rt_tail_set(Val f, int argc, Val* argv);
static Val rt_tail_step_single(void);
static Ret rt_tail_step_multi(void);
enum { T_NIL=0, T_INT, T_FLOAT, T_BOOL, T_STR, T_TABLE, T_FUNC, T_PTR, T_FILE, T_LIB, T_THREAD, T_MUTEX, T_BUFFER, T_CHANNEL, T_CORO, T_SOCKET, T_WATCHER };
#define T_DEAD 255 /* tombstone key tag in hash tables */
typedef struct Buf { int64_t len; unsigned char data[]; } Buf;
typedef struct RtMutex {
#ifdef _WIN32
    CRITICAL_SECTION cs;
#else
    pthread_mutex_t mu;
#endif
    int64_t owner;
} RtMutex;
typedef struct ThreadObj {
    int started, joined, detached, done;
    Val fn;
    int argc;
    Val* args;
    Val result;
    Ret ret;
#ifdef _WIN32
    HANDLE handle;
#else
    pthread_t handle;
#endif
} ThreadObj;
typedef struct ChannelObj {
    RtMutex mu;
#ifdef _WIN32
    CONDITION_VARIABLE cv;
#else
    pthread_cond_t cv;
#endif
    Val* items;
    int64_t cap, head, count;
    bool closed;
} ChannelObj;

/* ---------------- fast conservative mark-sweep GC ----------------
 * - bump-pointer allocation with segregated free lists for reuse
 * - non-moving, so raw pointers never need updating
 * - 16-byte header in front of every object, O(1) pointer validation
 * - conservative stack/register/root scanning via setjmp
 */
#include <setjmp.h>
#define GC_MAGIC 0x4C554743434F424AULL
#define GC_KIND_SHIFT 8
#define GC_KIND_MASK 0xFFu
#define GC_KIND_TABLE 1
#define GC_CHUNK (4u << 20)
typedef struct GCChunk { struct GCChunk* next; unsigned char* start; unsigned char* bump; unsigned char* end; } GCChunk;
typedef struct GCHdr { uint64_t magic; uint32_t size; uint32_t state; } GCHdr;
static GCChunk* gc_chunks = NULL;
static GCHdr* gc_free[32];
static RT_THREAD_LOCAL unsigned char* gc_stack_base = NULL;
static size_t gc_threshold = 4u << 20;
static size_t gc_alloc_since = 0;
static size_t gc_live_bytes = 0;
static size_t gc_freed_bytes = 0;
static int gc_collecting = 0;
static int gc_enabled = 1;
static int gc_paused = 0;
static size_t gc_ncollections = 0;
static int gc_threads_started = 0;
static int gc_lock_always = 0;
static volatile int gc_active_threads = 0;
#ifdef _WIN32
static CRITICAL_SECTION gc_mu;
static int gc_mu_ready = 0;
static void gc_lock_init(void) { if (!gc_mu_ready) { InitializeCriticalSection(&gc_mu); gc_mu_ready = 1; } }
static void gc_lock(void) { if (!gc_mu_ready) gc_lock_init(); EnterCriticalSection(&gc_mu); }
static void gc_unlock(void) { LeaveCriticalSection(&gc_mu); }
#else
static pthread_mutex_t gc_mu = PTHREAD_MUTEX_INITIALIZER;
static void gc_lock_init(void) { }
static void gc_lock(void) { pthread_mutex_lock(&gc_mu); }
static void gc_unlock(void) { pthread_mutex_unlock(&gc_mu); }
#endif
typedef struct { void* addr; size_t size; } GCRoot;
static GCRoot* gc_roots = NULL;
static size_t gc_nroots = 0, gc_croots = 0;
typedef struct { void* ptr; size_t size; } GCMark;
static GCMark* gc_work = NULL;
static size_t gc_nwork = 0, gc_cwork = 0;
static void gc_die(void) { fprintf(stderr, "runtime error: out of memory\n"); exit(1); }
static void gc_add_root(void* addr, size_t size) {
    if (gc_threads_started) gc_lock();
    if (gc_nroots == gc_croots) { gc_croots = gc_croots ? gc_croots * 2 : 64; gc_roots = (GCRoot*)realloc(gc_roots, gc_croots * sizeof(GCRoot)); if (!gc_roots) gc_die(); }
    gc_roots[gc_nroots].addr = addr; gc_roots[gc_nroots].size = size; gc_nroots++;
    if (gc_threads_started) gc_unlock();
}
static void gc_remove_root(void* addr) {
    if (gc_threads_started) gc_lock();
    for (size_t i = 0; i < gc_nroots; i++) {
        if (gc_roots[i].addr == addr) {
            if (i + 1 < gc_nroots) gc_roots[i] = gc_roots[gc_nroots - 1];
            gc_nroots--;
            break;
        }
    }
    if (gc_threads_started) gc_unlock();
}
static void gc_init(void* frame_addr) { gc_lock_init(); gc_stack_base = (unsigned char*)frame_addr; }
static void* gc_alloc_raw(size_t data_size) {
    if (data_size > (size_t)UINT32_MAX - 31) {
        fprintf(stderr, "runtime error: allocation too large\n");
        exit(1);
    }
    if (gc_threads_started || gc_lock_always) gc_lock();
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
            if (csz > SIZE_MAX - sizeof(GCChunk) - 32) gc_die();
            size_t raw = sizeof(GCChunk) + csz + 16;
            c = (GCChunk*)malloc(raw);
            if (!c) gc_die();
            unsigned char* base = (unsigned char*)c;
            c->start = (unsigned char*)(((uintptr_t)(c + 1) + 15) & ~(uintptr_t)15);
            c->bump = c->start;
            c->end = base + raw;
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
    if (gc_threads_started || gc_lock_always) gc_unlock();
    return p;
}
static void gc_collect(void);
static void* gc_alloc(size_t n) {
    if (gc_enabled && !gc_paused && !gc_collecting && gc_alloc_since >= gc_threshold && (!gc_threads_started || gc_active_threads == 0)) gc_collect();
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
                if ((h->state & GC_KIND_MASK) == 1) {
                    h->state = (h->state & ~GC_KIND_MASK) | 2;
                    if (gc_nwork == gc_cwork) { gc_cwork = gc_cwork ? gc_cwork * 2 : 256; gc_work = (GCMark*)realloc(gc_work, gc_cwork * sizeof(GCMark)); if (!gc_work) gc_die(); }
                    gc_work[gc_nwork].ptr = (void*)(h + 1); gc_work[gc_nwork].size = h->size; gc_nwork++;
                }
            }
            return;
        }
    }
}
static Tbl* gc_weak_list = NULL;
static void gc_try_mark(uintptr_t w);
static int gc_ptr_marked(void* p) {
    if (!p) return 0;
    for (GCChunk* c = gc_chunks; c; c = c->next) {
        if ((unsigned char*)p >= c->start + sizeof(GCHdr) && (unsigned char*)p < c->bump) {
            GCHdr* h = ((GCHdr*)p) - 1;
            if (h->magic == GC_MAGIC && (unsigned char*)h + sizeof(GCHdr) == (unsigned char*)p) {
                return (h->state & GC_KIND_MASK) == 2;
            }
            return 0;
        }
    }
    return 0;
}
static int gc_val_collectable(Val v) {
    switch (v.tag) {
    case T_STR: case T_TABLE: case T_FUNC: case T_FILE: case T_LIB:
    case T_THREAD: case T_MUTEX: case T_BUFFER: case T_CHANNEL: case T_CORO:
        return v.u.p != NULL;
    default:
        return 0;
    }
}
static int gc_val_alive(Val v) {
    if (!gc_val_collectable(v)) return 1;
    return gc_ptr_marked(v.u.p);
}
static void gc_mark_val(Val v) {
    if (!gc_val_collectable(v)) return;
    gc_try_mark((uintptr_t)v.u.p);
}
/* Keep an allocation alive without scanning its contents. Used for the hash
 * entry buffer of weak tables, whose entries are scanned selectively. */
static void gc_keep_object(void* p) {
    if (!p) return;
    for (GCChunk* c = gc_chunks; c; c = c->next) {
        if ((unsigned char*)p >= c->start + sizeof(GCHdr) && (unsigned char*)p < c->bump) {
            GCHdr* h = ((GCHdr*)p) - 1;
            if (h->magic == GC_MAGIC && (unsigned char*)h + sizeof(GCHdr) == (unsigned char*)p) {
                if ((h->state & GC_KIND_MASK) == 1) h->state = (h->state & ~GC_KIND_MASK) | 2;
            }
            return;
        }
    }
}
static void gc_scan_table(Tbl* t) {
    if (t->proto) gc_try_mark((uintptr_t)t->proto);
    if (t->meta) gc_try_mark((uintptr_t)t->meta);
    if (t->arrkind != 2 /* LU_ARR_BOOL */ && t->arr) gc_try_mark((uintptr_t)t->arr);
    if (t->arrkind == 2 /* LU_ARR_BOOL */ && t->barr) gc_try_mark((uintptr_t)t->barr);
    if (t->hash) {
        if (t->weakmode == 0) {
            /* Strong table: scanning the entry buffer marks every key/value. */
            gc_try_mark((uintptr_t)t->hash);
        } else {
            /* Weak table: keep the buffer alive but scan entries selectively. */
            gc_keep_object((void*)t->hash);
        }
    }
    if (t->hash && t->hcap > 0 && t->weakmode != 0) {
        int wm = t->weakmode;
        for (int64_t i = 0; i < t->hcap; i++) {
            Entry e = t->hash[i];
            if (e.key.tag == T_NIL || e.key.tag == T_DEAD) continue;
            if (wm == 1) { gc_mark_val(e.val); }        /* weak keys, strong values */
            else if (wm == 2) { gc_mark_val(e.key); }   /* strong keys, weak values */
            else if (wm == 3) { }                       /* weak keys and values */
            else if (wm == 4) { }                       /* ephemeron: deferred */
        }
    }
}
static void gc_drain(void) {
    while (gc_nwork) {
        gc_nwork--;
        void* ptr = gc_work[gc_nwork].ptr;
        size_t sz = gc_work[gc_nwork].size;
        GCHdr* h = ((GCHdr*)ptr) - 1;
        if (((h->state >> GC_KIND_SHIFT) & GC_KIND_MASK) == GC_KIND_TABLE) {
            gc_scan_table((Tbl*)ptr);
            continue;
        }
        uintptr_t* p = (uintptr_t*)ptr;
        size_t n = sz / sizeof(uintptr_t);
        for (size_t i = 0; i < n; i++) gc_try_mark(p[i]);
    }
}
static void gc_collect(void) {
    if (!gc_enabled || gc_collecting || gc_active_threads > 0) return;
    gc_collecting = 1;
    gc_ncollections++;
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
    /* Ephemeron fixed point: a value is kept alive only if its key is alive
     * through some path other than its own entry in an ephemeron table. */
    {
        int changed = 1;
        while (changed) {
            changed = 0;
            for (Tbl* w = gc_weak_list; w; w = w->weak_next) {
                GCHdr* h = ((GCHdr*)w) - 1;
                if (h->magic != GC_MAGIC || ((h->state >> GC_KIND_SHIFT) & GC_KIND_MASK) != GC_KIND_TABLE) continue;
                if (w->weakmode != 4 || !w->hash || w->hcap <= 0) continue;
                for (int64_t i = 0; i < w->hcap; i++) {
                    Entry e = w->hash[i];
                    if (e.key.tag == T_NIL || e.key.tag == T_DEAD) continue;
                    if (!gc_val_collectable(e.val) || gc_val_alive(e.val)) continue;
                    if (gc_val_alive(e.key)) {
                        gc_mark_val(e.val);
                        gc_drain();
                        changed = 1;
                    }
                }
            }
        }
    }
    /* Clear weak entries whose weak side did not survive this cycle. */
    for (Tbl* w = gc_weak_list; w; w = w->weak_next) {
        GCHdr* h = ((GCHdr*)w) - 1;
        if (h->magic != GC_MAGIC || ((h->state >> GC_KIND_SHIFT) & GC_KIND_MASK) != GC_KIND_TABLE) continue;
        int wm = w->weakmode;
        if (wm == 0 || !w->hash || w->hcap <= 0) continue;
        for (int64_t i = 0; i < w->hcap; i++) {
            Entry* e = &w->hash[i];
            if (e->key.tag == T_NIL || e->key.tag == T_DEAD) continue;
            int drop = 0;
            if (wm == 1) drop = !gc_val_alive(e->key);
            else if (wm == 2) drop = !gc_val_alive(e->val);
            else if (wm == 3) drop = !gc_val_alive(e->key) || !gc_val_alive(e->val);
            else if (wm == 4) drop = !gc_val_alive(e->key);
            if (drop) {
                e->key.tag = T_DEAD;
                memset(&e->val, 0, sizeof(Val));
                w->hcount--;
                w->hdel++;
            }
        }
        if (w->hcount <= 0) { w->hash = NULL; w->hcap = 0; w->hdel = 0; w->hcount = 0; }
    }
    /* Keep only live weak tables in the registry before sweeping. Tables
     * whose mark bit is not set died this cycle and must be unlinked before
     * their slot can be freed and reused. */
    {
        Tbl** pp = &gc_weak_list;
        while (*pp) {
            Tbl* w = *pp;
            int in_chunk = 0;
            for (GCChunk* c = gc_chunks; c; c = c->next) {
                if ((unsigned char*)w >= c->start + sizeof(GCHdr) && (unsigned char*)w < c->bump) { in_chunk = 1; break; }
            }
            if (!in_chunk) { *pp = NULL; break; }
            GCHdr* h = ((GCHdr*)w) - 1;
            Tbl* next = w->weak_next;
            if (h->magic == GC_MAGIC &&
                ((h->state >> GC_KIND_SHIFT) & GC_KIND_MASK) == GC_KIND_TABLE &&
                (h->state & GC_KIND_MASK) == 2) {
                w->weak_registered = 1;
                pp = &w->weak_next;
            } else {
                *pp = next;
            }
        }
        *pp = NULL;
    }
    for (int i = 0; i < 32; i++) gc_free[i] = NULL;
    for (GCChunk* c = gc_chunks; c; c = c->next) {
        unsigned char* p = c->start;
        while (p < c->bump) {
            GCHdr* h = (GCHdr*)p;
            if (h->magic != GC_MAGIC) break;
            unsigned char* next = p + sizeof(GCHdr) + h->size;
            uint32_t st = h->state & GC_KIND_MASK;
            if (st == 2) h->state = (h->state & ~GC_KIND_MASK) | 1;
            else {
                if (st == 1) { gc_live_bytes -= h->size; gc_freed_bytes += h->size; }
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
static void rt_gc_disable(void) { gc_enabled = 0; gc_lock_always = 1; }
static void rt_gc_enable(void) { gc_enabled = 1; }
static int rt_gc_is_enabled(void) { return gc_enabled; }
/* Inline stack-space probe. On Windows x64 the current TEB StackLimit field
 * gives the true thread stack base without a function call (so GCC can still
 * unroll small recursive functions). On other platforms the limit is cached
 * per thread on first use. */
static __attribute__((noinline)) void rt_stack_init_limit(void) {
#ifdef _WIN32
    MEMORY_BASIC_INFORMATION mbi;
    volatile char probe = 0;
    (void)probe;
    if (VirtualQuery((void*)&probe, &mbi, sizeof(mbi)) == sizeof(mbi) && mbi.AllocationBase) {
        rt_stack_low = (uintptr_t)mbi.AllocationBase;
    }
#else
    pthread_attr_t attr;
    if (pthread_getattr_np(pthread_self(), &attr) == 0) {
        void* addr = NULL;
        size_t sz = 0;
        if (pthread_attr_getstack(&attr, &addr, &sz) == 0 && addr) rt_stack_low = (uintptr_t)addr;
        pthread_attr_destroy(&attr);
    }
#endif
    if (!rt_stack_low && gc_stack_base) {
#ifdef _WIN32
        rt_stack_low = (uintptr_t)gc_stack_base - (2u << 20);
#else
        rt_stack_low = (uintptr_t)gc_stack_base - (8u << 20);
#endif
    }
}
static __attribute__((noinline)) int rt_stack_ok_slow(void) {
    if (!rt_stack_low) rt_stack_init_limit();
    if (!rt_stack_low) return 1;
    uintptr_t sp = (uintptr_t)__builtin_frame_address(0);
    return sp >= rt_stack_low + RT_STACK_MARGIN;
}

/* ---------------- debugger / line reporting ---------------- */
typedef struct DbgFrame { const char* fn; const char* file; int line; struct DbgFrame* prev; } DbgFrame;
static RT_THREAD_LOCAL DbgFrame* rt_dbg_top = NULL;
static volatile int rt_dbg_active = 0;
static int rt_dbg_trace_on = 0;
static int rt_dbg_interactive = 0;
static RT_THREAD_LOCAL int rt_dbg_step = 0;
typedef struct { const char* file; int line; } DbgBreak;
static DbgBreak rt_dbg_breaks[128];
static int rt_dbg_nbreaks = 0;
static void rt_dbg_push(DbgFrame* f, const char* fn, const char* file, int line) {
    f->fn = fn; f->file = file; f->line = line; f->prev = rt_dbg_top; rt_dbg_top = f;
}
static void rt_dbg_pop(DbgFrame* f) { if (rt_dbg_top == f) rt_dbg_top = f->prev; }
static void rt_dbg_refresh_active(void) { rt_dbg_active = rt_dbg_trace_on || rt_dbg_interactive || rt_dbg_nbreaks > 0 || rt_dbg_step; }
static void rt_dbg_set_trace(int on) { rt_dbg_trace_on = on; rt_dbg_refresh_active(); }
static void rt_dbg_set_interactive(int on) { rt_dbg_interactive = on; rt_dbg_refresh_active(); }
static void rt_dbg_add_breakpoint(const char* file, int line) {
    gc_lock();
    if (rt_dbg_nbreaks < 128) { rt_dbg_breaks[rt_dbg_nbreaks].file = file; rt_dbg_breaks[rt_dbg_nbreaks].line = line; rt_dbg_nbreaks++; }
    gc_unlock();
    rt_dbg_refresh_active();
}
static void rt_dbg_print_stack(void) {
    if (!rt_dbg_top) return;
    fprintf(stderr, "stack traceback:\n");
    for (DbgFrame* f = rt_dbg_top; f; f = f->prev) {
        fprintf(stderr, "  at %s (%s:%d)\n", f->fn ? f->fn : "?", f->file ? f->file : "?", f->line);
    }
}
static const char* rt_dbg_current_file(void) { return (rt_dbg_top && rt_dbg_top->file) ? rt_dbg_top->file : "main.lu"; }
static int rt_dbg_is_break(const char* file, int line) {
    if (rt_dbg_nbreaks <= 0) return 0;
    gc_lock();
    int hit = 0;
    for (int i = 0; i < rt_dbg_nbreaks; i++) {
        if (rt_dbg_breaks[i].line == line && rt_dbg_breaks[i].file && strcmp(rt_dbg_breaks[i].file, file) == 0) { hit = 1; break; }
    }
    gc_unlock();
    return hit;
}
static void rt_dbg_pause(const char* file, int line) {
    if (!rt_dbg_interactive) {
        fprintf(stderr, "[breakpoint] %s:%d\n", file, line);
        fflush(stderr);
        return;
    }
    fprintf(stderr, "[breakpoint] %s:%d\n(dbg) ", file, line);
    fflush(stderr);
    char buf[256];
    for (;;) {
        if (!fgets(buf, sizeof(buf), stdin)) { rt_dbg_interactive = 0; rt_dbg_refresh_active(); return; }
        char c = buf[0];
        if (c == 'q') { exit(0); }
        if (c == 'c') { rt_dbg_step = 0; rt_dbg_refresh_active(); return; }
        if (c == 'n' || c == 's') { rt_dbg_step = 1; rt_dbg_refresh_active(); return; }
        if (c == 'b') { rt_dbg_print_stack(); }
        else if (c == 'h' || c == '?') { fprintf(stderr, "commands: c(continue) n(next) s(step) b(backtrace) q(quit)\n"); }
        else if (c == '\n' || c == '\r') { continue; }
        else { fprintf(stderr, "unknown command %c\n", c); }
        fprintf(stderr, "(dbg) "); fflush(stderr);
    }
}
static inline void rt_dbg_tick(int line) {
    if (rt_dbg_top) rt_dbg_top->line = line;
    if (!rt_dbg_active) return;
    const char* file = rt_dbg_current_file();
    if (rt_dbg_trace_on) fprintf(stderr, "[trace] %s:%d\n", file, line);
    if (rt_dbg_step) { rt_dbg_step = 0; rt_dbg_refresh_active(); rt_dbg_pause(file, line); return; }
    if (rt_dbg_is_break(file, line)) rt_dbg_pause(file, line);
}
static void rt_dbg_print_stack(void);
/* Thread-local stack of protected-call frames used by pcall/xpcall and by
 * runtime helpers that must clean up native resources before propagating an
 * error (e.g. mutexes held across calls). */
typedef struct RtCleanup RtCleanup;
typedef struct RtProtectFrame {
    jmp_buf jb;
    struct RtProtectFrame* prev;
    DbgFrame* dbg_top;
    int mret_depth;
    RtCleanup* defer_mark;
    int call_depth;
    Val trace;
    Val err;
} RtProtectFrame;
static RT_THREAD_LOCAL RtProtectFrame* rt_protect_top = NULL;
static RT_THREAD_LOCAL RtCleanup* rt_defer_top = NULL;
static RT_THREAD_LOCAL int rt_cb_depth = 0;
/* Depth of nested table-backed __index/__newindex metamethod traversal.
 * Guards against cyclic metatable chains; reset whenever an error unwinds. */
#define RT_META_MAX 64
static RT_THREAD_LOCAL int rt_meta_depth = 0;
/* Error traceback capture. rt_last_err/rt_last_trace hold the most recently
 * caught error and its originating traceback snapshot. While an xpcall handler
 * runs, rt_handler_trace holds the traceback of the error being handled. */
static RT_THREAD_LOCAL Val rt_last_err;
static RT_THREAD_LOCAL Val rt_last_trace;
static RT_THREAD_LOCAL int rt_handler_active = 0;
static RT_THREAD_LOCAL Val rt_handler_trace;
static void rt_tbl_set_raw(Tbl* t, Val k, Val v);
static void rt_throw_msg(const char* m);
static void rt_throw_val(Val err);
static void rt_defer_unwind(RtCleanup* mark, Val* err);
static void rt_defer_run_to(RtCleanup* mark);
static void rt_r5_init(void);
static void rt_r5_thread_init(void);
static Str* rt_tostr(Val v);
static void rt_die_msg(const char* m) { rt_throw_msg(m); }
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
static Val rt_box_buf(Buf* x) { Val v = rt_nil(); v.tag = T_BUFFER; v.u.p = x; return v; }
static Val rt_box_thread(ThreadObj* x) { Val v = rt_nil(); v.tag = T_THREAD; v.u.p = x; return v; }
static Val rt_box_mutex(RtMutex* x) { Val v = rt_nil(); v.tag = T_MUTEX; v.u.p = x; return v; }
static Val rt_box_channel(ChannelObj* x) { Val v = rt_nil(); v.tag = T_CHANNEL; v.u.p = x; return v; }
static bool rt_is_closed_handle(Val v) {
    return (v.tag == T_FILE || v.tag == T_LIB) && (!v.u.p || !*(void**)v.u.p);
}
static Buf* rt_unbox_buf(Val v) { if (v.tag != T_BUFFER || !v.u.p) rt_die_msg("expected buffer"); return (Buf*)v.u.p; }
static ThreadObj* rt_unbox_thread(Val v) { if (v.tag != T_THREAD || !v.u.p) rt_die_msg("expected thread"); return (ThreadObj*)v.u.p; }
static RtMutex* rt_unbox_mutex(Val v) { if (v.tag != T_MUTEX || !v.u.p) rt_die_msg("expected mutex"); return (RtMutex*)v.u.p; }
static ChannelObj* rt_unbox_channel(Val v) { if (v.tag != T_CHANNEL || !v.u.p) rt_die_msg("expected channel"); return (ChannelObj*)v.u.p; }
static Str* rt_str_lit(const char* p, int64_t n) { if (n < 0 || (uint64_t)n > (uint64_t)UINT32_MAX - sizeof(Str) - 16) rt_die_msg("string too long"); Str* s = (Str*)gc_alloc(sizeof(Str) + (size_t)n + 1); s->len = n; if (n) memcpy(s->data, p, (size_t)n); s->data[n] = 0; return s; }
static Str* rt_snapshot_trace(void) {
    size_t cap = 256, len = 0;
    char* buf = (char*)malloc(cap);
    if (!buf) rt_die_msg("out of memory");
    const char* hdr = "stack traceback:";
    len = strlen(hdr);
    memcpy(buf, hdr, len);
    char tmp[600];
    int has_frames = 0;
    for (DbgFrame* f = rt_dbg_top; f; f = f->prev) {
        int n = snprintf(tmp, sizeof(tmp), "\n  at %s (%s:%d)", f->fn ? f->fn : "?", f->file ? f->file : "?", f->line);
        if (n > 0) {
            if (len + (size_t)n + 1 > cap) {
                while (len + (size_t)n + 1 > cap) cap *= 2;
                char* nb = (char*)realloc(buf, cap);
                if (!nb) { free(buf); rt_die_msg("out of memory"); }
                buf = nb;
            }
            memcpy(buf + len, tmp, (size_t)n);
            len += (size_t)n;
            has_frames = 1;
        }
    }
    (void)has_frames;
    Str* r = rt_str_lit(buf, (int64_t)len);
    free(buf);
    return r;
}
static void rt_record_error(Val err) {
    Str* tr = rt_snapshot_trace();
    Val tv = rt_box_str(tr);
    rt_last_err = err;
    rt_last_trace = tv;
    if (err.tag == T_TABLE && err.u.t) {
        rt_tbl_set_raw(err.u.t, rt_box_str(rt_str_lit("traceback", 9)), tv);
    }
    if (rt_protect_top) rt_protect_top->trace = tv;
}
/* Dedicated stack-overflow error path: avoids deep libc formatting stacks
 * while the C stack is almost exhausted. Protected calls receive a normal
 * "stack overflow" string error and unwind via longjmp. */
static void rt_stack_overflow(void) {
    rt_meta_depth = 0;
    if (rt_protect_top) {
        int saved_paused = gc_paused;
        gc_paused = 1;
        Val ev = rt_box_str(rt_str_lit("stack overflow", 14));
        rt_last_err = ev;
        rt_last_trace = rt_nil();
        gc_paused = saved_paused;
        rt_protect_top->err = ev;
        longjmp(rt_protect_top->jb, 1);
    }
    fputs("runtime error: stack overflow\n", stderr);
    fflush(stderr);
    _exit(1);
}
static void rt_throw_msg(const char* m) {
    rt_meta_depth = 0;
    Val e = rt_box_str(rt_str_lit(m, (int64_t)strlen(m)));
    if (rt_protect_top) {
        rt_record_error(e);
        rt_protect_top->err = e;
        longjmp(rt_protect_top->jb, 1);
    }
    rt_defer_unwind(NULL, &e);
    Str* s = rt_tostr(e);
    fprintf(stderr, "runtime error: ");
    fwrite(s->data, 1, (size_t)s->len, stderr);
    fputc('\n', stderr);
    rt_dbg_print_stack();
    exit(1);
}
static Str* rt_str_new(int64_t n) { if (n < 0 || (uint64_t)n > (uint64_t)UINT32_MAX - sizeof(Str) - 16) rt_die_msg("string too long"); Str* s = (Str*)gc_alloc(sizeof(Str) + (size_t)n + 1); s->len = n; s->data[n] = 0; return s; }
static Clo* rt_clo_new_full(WrapFn f, WrapFnRet mfn, void* env) { Clo* c = (Clo*)gc_alloc(sizeof(Clo)); c->fn = f; c->mfn = mfn; c->env = env; return c; }
static Clo* rt_clo_new(WrapFn f, void* env) { return rt_clo_new_full(f, NULL, env); }
static void rt_link_closure(void* p, void* env) { (void)p; (void)env; }

static int64_t rt_double_to_int_checked(double x, const char* what);
static double rt_num_d(Val v) {
    if (v.tag == T_INT) return (double)v.u.i;
    if (v.tag == T_FLOAT) return v.u.f;
    if (v.tag == T_STR) rt_die_msg("expected integer, expected number");
    rt_die_msg("expected number"); return 0;
}
static int64_t rt_unbox_i(Val v) {
    if (v.tag == T_INT) return v.u.i;
    if (v.tag == T_FLOAT) return rt_double_to_int_checked(v.u.f, "number has no integer representation");
    rt_die_msg("expected integer"); return 0;
}
static double rt_unbox_f(Val v) { if (v.tag == T_INT) return (double)v.u.i; if (v.tag == T_FLOAT) return v.u.f; rt_die_msg("expected number"); return 0; }
static bool rt_unbox_b(Val v) { if (v.tag == T_BOOL) return v.u.b; rt_die_msg("expected boolean"); return false; }
static Str* rt_unbox_s(Val v) { if (v.tag == T_STR && v.u.s) return v.u.s; rt_die_msg("expected string"); return 0; }
static Tbl* rt_unbox_t(Val v) { if (v.tag == T_TABLE && v.u.t) return v.u.t; rt_die_msg("expected table"); return 0; }
static Clo* rt_unbox_fn(Val v) { if (v.tag == T_FUNC && v.u.fn) return v.u.fn; rt_die_msg("expected function"); return 0; }
static bool rt_truthy(Val v) { if (rt_is_closed_handle(v)) return false; return !(v.tag == T_NIL || (v.tag == T_BOOL && !v.u.b)); }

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
    if (rt_is_closed_handle(v)) return rt_str_lit("nil", 3);
    switch (v.tag) {
    case T_NIL: return rt_str_lit("nil", 3);
    case T_INT: return rt_int_str(v.u.i);
    case T_FLOAT: return rt_float_str(v.u.f);
    case T_BOOL: return v.u.b ? rt_str_lit("true", 4) : rt_str_lit("false", 5);
    case T_STR: return v.u.s ? v.u.s : rt_str_lit("nil", 3);
    case T_TABLE: {
        Tbl* t = v.u.t;
        if (t && t->meta) {
            Val mm = rt_meta_get(t, "__tostring");
            if (mm.tag != T_NIL) {
                Val r = rt_call(mm, 1, &v);
                if (r.tag == T_STR && r.u.s) return r.u.s;
                rt_die_msg("'__tostring' must return a string");
            }
        }
        return rt_str_lit("table", 5);
    }
    case T_FUNC: return rt_str_lit("function", 8);
    case T_PTR: case T_LIB: return rt_str_lit("pointer", 7);
    case T_FILE: return rt_str_lit("file", 4);
    case T_THREAD: return rt_str_lit("thread", 6);
    case T_MUTEX: return rt_str_lit("mutex", 5);
    case T_BUFFER: return rt_str_lit("buffer", 6);
    case T_CHANNEL: return rt_str_lit("channel", 7);
    case T_CORO: return rt_str_lit("thread", 6);
    case T_SOCKET: return rt_str_lit("socket", 6);
    case T_WATCHER: return rt_str_lit("watcher", 7);
    }
    return rt_str_lit("nil", 3);
}
static void rt_print_val(Val v) { Str* s = rt_tostr(v); if (s->len) fwrite(s->data, 1, (size_t)s->len, stdout); }
static void rt_print_tab(void) { fputc('\t', stdout); }
static void rt_print_nl(void) { fputc('\n', stdout); }
static void rt_throw_val(Val err) {
    rt_meta_depth = 0;
    if (rt_protect_top) {
        rt_record_error(err);
        rt_protect_top->err = err;
        longjmp(rt_protect_top->jb, 1);
    }
    Val e = err;
    rt_defer_unwind(NULL, &e);
    Str* s = rt_tostr(e);
    fprintf(stderr, "runtime error: ");
    fwrite(s->data, 1, (size_t)s->len, stderr);
    fputc('\n', stderr);
    rt_dbg_print_stack();
    exit(1);
}
static void rt_error(Val msg) { rt_throw_val(msg); }
static Val rt_type(Val v) {
    const char* n = "nil"; int64_t l = 3;
    if (rt_is_closed_handle(v)) v = rt_nil();
    switch (v.tag) { case T_INT: case T_FLOAT: n="number"; l=6; break; case T_BOOL: n="boolean"; l=7; break; case T_STR: n="string"; l=6; break; case T_TABLE: n="table"; l=5; break; case T_FUNC: n="function"; l=8; break; case T_PTR: case T_LIB: n="pointer"; l=7; break; case T_FILE: n="file"; l=4; break; case T_THREAD: n="thread"; l=6; break; case T_MUTEX: n="mutex"; l=5; break; case T_BUFFER: n="buffer"; l=6; break; case T_CHANNEL: n="channel"; l=7; break; case T_CORO: n="thread"; l=6; break; case T_SOCKET: n="socket"; l=6; break; case T_WATCHER: n="watcher"; l=7; break; default: break; }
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
    case T_BUFFER: case T_THREAD: case T_MUTEX: case T_CHANNEL: case T_CORO: case T_SOCKET: case T_WATCHER: return a.u.p == b.u.p;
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
    case T_BUFFER: case T_THREAD: case T_MUTEX: case T_CHANNEL: case T_CORO: case T_SOCKET: case T_WATCHER: return ((uint64_t)(uintptr_t)k.u.p) >> 3;
    default: return 1;
    }
}
static Tbl* rt_tbl_new(void) { Tbl* t = (Tbl*)gc_calloc(1, sizeof(Tbl)); ((GCHdr*)t)[-1].state |= (uint32_t)GC_KIND_TABLE << GC_KIND_SHIFT; return t; }
static Val rt_tbl_own_cstr(Tbl* t, const char* ev) {
    if (!t || !t->hcap || !ev) return rt_nil();
    int64_t n = (int64_t)strlen(ev);
    uint64_t h = 1469598103934665603ull;
    for (int64_t i = 0; i < n; i++) { h ^= (unsigned char)ev[i]; h *= 1099511628211ull; }
    int64_t idx = (int64_t)(h & (uint64_t)(t->hcap - 1));
    for (int64_t c = 0; c < t->hcap; c++) {
        Entry* e = &t->hash[idx];
        if (e->key.tag == T_NIL) break;
        if (e->key.tag == T_STR && e->key.u.s && e->key.u.s->len == n && (n == 0 || memcmp(e->key.u.s->data, ev, (size_t)n) == 0)) return e->val;
        idx = (idx + 1) & (t->hcap - 1);
    }
    return rt_nil();
}
static Val rt_meta_get(Tbl* t, const char* ev) {
    if (!t || !t->meta) return rt_nil();
    return rt_tbl_own_cstr(t->meta, ev);
}
/* Looks up k through the struct prototype chain (own + proto only). */
static Val rt_tbl_get_proto(Tbl* t, Val k) {
    for (Tbl* cur = t; cur; cur = cur->proto) {
        Val v = rt_tbl_get_raw(cur, k);
        if (v.tag != T_NIL) return v;
    }
    return rt_nil();
}
/* __index fallback when a plain/prototype lookup returned nil. */
static Val rt_meta_index(Tbl* t, Val k) {
    Tbl* m = t ? t->meta : NULL;
    if (!m) return rt_nil();
    Val idx = rt_tbl_own_cstr(m, "__index");
    if (idx.tag == T_NIL) return rt_nil();
    if (idx.tag == T_TABLE) {
        if (++rt_meta_depth > RT_META_MAX) { rt_meta_depth = 0; rt_die_msg("'__index' chain too long; possible loop"); }
        Val r = rt_index_get(idx, k);
        rt_meta_depth--;
        return r;
    }
    if (idx.tag == T_FUNC) {
        Val args[2];
        args[0] = rt_box_table(t);
        args[1] = k;
        return rt_call(idx, 2, args);
    }
    rt_die_msg("'__index' must be a function or table");
    return rt_nil();
}
/* Snapshot live hash slots at pairs-loop start so deletions/reinserts during
   traversal cannot skip or reorder entries in the active traversal. */
static Tbl* rt_tbl_hash_snapshot(Tbl* t) {
    Tbl* s = rt_tbl_new();
    if (!t || !t->hcap || t->hcount <= 0) return s;
    s->hash = (Entry*)gc_calloc((size_t)t->hcap, sizeof(Entry));
    s->hcap = t->hcap;
    for (int64_t i = 0; i < t->hcap; i++) {
        Entry e = t->hash[i];
        if (e.key.tag == T_NIL || e.key.tag == T_DEAD || e.val.tag == T_NIL) continue;
        s->hash[i] = e;
        s->hcount++;
    }
    return s;
}
static void rt_tbl_grow_hash(Tbl* t) {
    int64_t nc = t->hcap ? t->hcap * 2 : 16;
    while (nc < 16 || (t->hcount + 1) * 4 > nc * 3) nc *= 2;
    Entry* ne = (Entry*)gc_calloc((size_t)nc, sizeof(Entry));
    for (int64_t i=0;i<t->hcap;i++) {
        if (t->hash[i].key.tag == T_NIL || t->hash[i].key.tag == T_DEAD) continue;
        uint64_t h = rt_key_hash(t->hash[i].key); int64_t idx = (int64_t)(h & (uint64_t)(nc-1));
        while (ne[idx].key.tag != T_NIL) idx = (idx + 1) & (nc - 1);
        ne[idx] = t->hash[i];
    }
    t->hash = ne; t->hcap = nc; t->hdel = 0;
}
static void rt_tbl_rebuild_hash(Tbl* t) {
    if (!t->hcap || t->hcount <= 0) {
        if (t->hcap && t->hcount <= 0) { t->hash = NULL; t->hcap = 0; t->hdel = 0; }
        return;
    }
    Entry* ne = (Entry*)gc_calloc((size_t)t->hcap, sizeof(Entry));
    for (int64_t i=0;i<t->hcap;i++) {
        Entry e = t->hash[i];
        if (e.key.tag == T_NIL || e.key.tag == T_DEAD) continue;
        uint64_t h = rt_key_hash(e.key);
        int64_t idx = (int64_t)(h & (uint64_t)(t->hcap - 1));
        while (ne[idx].key.tag != T_NIL) idx = (idx + 1) & (t->hcap - 1);
        ne[idx] = e;
    }
    t->hash = ne; t->hdel = 0;
}
static void rt_tbl_maybe_grow_hash(Tbl* t) {
    if (!t->hcap) { rt_tbl_grow_hash(t); return; }
    if ((t->hcount + t->hdel + 1) * 4 <= t->hcap * 3) return;
    if (t->hdel > 0 && (t->hcount + 1) * 4 <= t->hcap * 3) { rt_tbl_rebuild_hash(t); return; }
    rt_tbl_grow_hash(t);
}
static void rt_tbl_hash_delete(Tbl* t, Val k) {
    if (!t->hcap || t->hcount <= 0) return;
    uint64_t h = rt_key_hash(k);
    int64_t mask = t->hcap - 1, idx = (int64_t)(h & (uint64_t)mask);
    for (int64_t c = 0; c < t->hcap; c++) {
        Entry* e = &t->hash[idx];
        if (e->key.tag == T_NIL) return;
        if (e->key.tag != T_DEAD && rt_key_eq(e->key, k)) {
            e->key.tag = T_DEAD;
            e->val = rt_nil();
            t->hcount--;
            t->hdel++;
            if (t->hcount <= 0) { t->hash = NULL; t->hcap = 0; t->hdel = 0; }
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
    if (!t || i < 0 || i >= t->arrlen) return rt_nil();
    if (t->arrkind == LU_ARR_BOOL) return rt_bool_arr_get(t->barr[i]);
    return t->arr[i];
}
static inline __attribute__((always_inline)) void rt_tbl_arr_set(Tbl* t, int64_t i, Val v) {
    if (!t || i < 0 || i >= t->arrcap) rt_die_msg("internal: table array write out of bounds");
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
static void rt_tbl_set_i_raw(Tbl* t, int64_t k, Val v) {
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
    rt_tbl_maybe_grow_hash(t);
    uint64_t h = (uint64_t)k * 11400714819323198485ull;
    int64_t mask = t->hcap - 1, idx = (int64_t)(h & (uint64_t)mask);
    int64_t tomb = -1;
    while (t->hash[idx].key.tag != T_NIL) {
        Val ek = t->hash[idx].key;
        if (ek.tag == T_DEAD) { if (tomb < 0) tomb = idx; }
        else if (ek.tag == T_INT && ek.u.i == k) { t->hash[idx].val = v; return; }
        idx = (idx + 1) & mask;
    }
    if (tomb >= 0) { idx = tomb; t->hdel--; }
    t->hash[idx].key = rt_box_int(k);
    t->hash[idx].val = v;
    t->hcount++;
}
/* Raw own write, bypassing metatables (rawset). */
static void rt_tbl_set_raw(Tbl* t, Val k, Val v) {
    if (rt_is_closed_handle(k)) k = rt_nil();
    k = rt_norm_key(k);
    if (k.tag == T_NIL) rt_die_msg("table index is nil");
    if (k.tag == T_FLOAT && isnan(k.u.f)) rt_die_msg("table index is NaN");
    if (k.tag == T_INT) { rt_tbl_set_i_raw(t, k.u.i, v); return; }
    if (v.tag == T_NIL) { rt_tbl_hash_delete(t, k); return; }
    rt_tbl_maybe_grow_hash(t);
    uint64_t h = rt_key_hash(k); int64_t idx = (int64_t)(h & (uint64_t)(t->hcap - 1));
    int64_t tomb = -1;
    while (t->hash[idx].key.tag != T_NIL) {
        if (t->hash[idx].key.tag == T_DEAD) { if (tomb < 0) tomb = idx; }
        else if (rt_key_eq(t->hash[idx].key, k)) { t->hash[idx].val = v; return; }
        idx = (idx + 1) & (t->hcap - 1);
    }
    if (tomb >= 0) { idx = tomb; t->hdel--; }
    t->hash[idx].key = k; t->hash[idx].val = v;
    t->hcount++;
}
/* Set with __newindex hook for tables that have a metatable. */
static void rt_tbl_set_meta(Tbl* t, Val k, Val v) {
    if (rt_is_closed_handle(k)) k = rt_nil();
    k = rt_norm_key(k);
    if (k.tag == T_NIL) rt_die_msg("table index is nil");
    if (k.tag == T_FLOAT && isnan(k.u.f)) rt_die_msg("table index is NaN");
    if (t->meta) {
        Val old = rt_tbl_get_raw(t, k);
        if (old.tag == T_NIL) {
            Val ni = rt_tbl_own_cstr(t->meta, "__newindex");
            if (ni.tag == T_TABLE) {
                if (++rt_meta_depth > RT_META_MAX) { rt_meta_depth = 0; rt_die_msg("'__newindex' chain too long; possible loop"); }
                rt_index_set(ni, k, v);
                rt_meta_depth--;
                return;
            }
            if (ni.tag == T_FUNC) {
                Val args[3];
                args[0] = rt_box_table(t);
                args[1] = k;
                args[2] = v;
                rt_call(ni, 3, args);
                return;
            }
            if (ni.tag != T_NIL) rt_die_msg("'__newindex' must be a function or table");
        }
    }
    rt_tbl_set_raw(t, k, v);
}
static void rt_tbl_set(Tbl* t, Val k, Val v) {
    if (t->meta) { rt_tbl_set_meta(t, k, v); return; }
    rt_tbl_set_raw(t, k, v);
}
static inline __attribute__((always_inline)) void rt_tbl_set_i(Tbl* t, int64_t k, Val v) {
    if (t->meta) { rt_tbl_set_meta(t, rt_box_int(k), v); return; }
    rt_tbl_set_i_raw(t, k, v);
}
static inline __attribute__((always_inline)) void rt_tbl_set_b_i(Tbl* t, int64_t k, bool b) {
    if (t->meta) { rt_tbl_set_meta(t, rt_box_int(k), rt_box_bool(b)); return; }
    if (k >= 1 && k <= t->arrlen && t->arrkind == LU_ARR_BOOL) {
        t->barr[k - 1] = b ? 2 : 1;
        return;
    }
    rt_tbl_set_i_raw(t, k, rt_box_bool(b));
}
static Val rt_tbl_get_i_slow(Tbl* t, int64_t k) {
    for (Tbl* cur = t; cur; cur = cur->proto) {
        if (k >= 1 && k <= cur->arrlen) {
            Val v = rt_tbl_arr_get(cur, k - 1);
            if (v.tag != T_NIL) return v;
        }
        if (cur->hcap) {
            uint64_t h = (uint64_t)k * 11400714819323198485ull;
            int64_t mask = cur->hcap - 1, idx = (int64_t)(h & (uint64_t)mask);
            for (int64_t c = 0; c < cur->hcap; c++) {
                Entry* e = &cur->hash[idx];
                if (e->key.tag == T_NIL) break;
                if (e->key.tag == T_INT && e->key.u.i == k) return e->val;
                idx = (idx + 1) & mask;
            }
        }
    }
    return rt_nil();
}
static inline __attribute__((always_inline)) Val rt_tbl_get_i(Tbl* t, int64_t k) {
    if (k >= 1 && k <= t->arrlen) {
        Val v = rt_tbl_arr_get(t, k - 1);
        if (v.tag != T_NIL) return v;
        if (!t->proto && !t->meta) return v;
        if (t->proto) {
            Val pv = rt_tbl_get_i_slow(t->proto, k);
            if (pv.tag != T_NIL) return pv;
        }
        if (t->meta) return rt_meta_index(t, rt_box_int(k));
        return rt_nil();
    }
    if (t->hcap) {
        uint64_t h = (uint64_t)k * 11400714819323198485ull;
        int64_t mask = t->hcap - 1, idx = (int64_t)(h & (uint64_t)mask);
        for (int64_t c = 0; c < t->hcap; c++) {
            Entry* e = &t->hash[idx];
            if (e->key.tag == T_NIL) break;
            if (e->key.tag == T_INT && e->key.u.i == k) return e->val;
            idx = (idx + 1) & mask;
        }
    }
    if (t->proto) {
        Val pv = rt_tbl_get_i_slow(t->proto, k);
        if (pv.tag != T_NIL) return pv;
    }
    if (t->meta) return rt_meta_index(t, rt_box_int(k));
    return rt_nil();
}
static inline __attribute__((always_inline)) bool rt_tbl_truthy_i(Tbl* t, int64_t k) {
    if (k >= 1 && k <= t->arrlen) {
        if (t->arrkind == LU_ARR_BOOL) {
            uint8_t b = t->barr[k - 1];
            if (b == 2) return true;
            if (b == 1) return false;
            if (!t->proto && !t->meta) return false;
            return rt_truthy(rt_tbl_get_i(t, k));
        }
        Val v = t->arr[k - 1];
        if (v.tag != T_NIL) return rt_truthy(v);
        if (!t->proto && !t->meta) return false;
        return rt_truthy(rt_tbl_get_i(t, k));
    }
    return rt_truthy(rt_tbl_get_i(t, k));
}
static Val rt_tbl_get(Tbl* t, Val k) {
    if (rt_is_closed_handle(k)) k = rt_nil();
    k = rt_norm_key(k);
    Val v = rt_tbl_get_proto(t, k);
    if (v.tag != T_NIL) return v;
    if (t->meta) return rt_meta_index(t, k);
    return rt_nil();
}
static void rt_tbl_setproto(Tbl* t, Tbl* p) {
    if (!t) rt_die_msg("setproto expects a table");
    if (p == t) rt_die_msg("prototype cycle");
    for (Tbl* q = p; q; q = q->proto) {
        if (q == t) rt_die_msg("prototype cycle");
    }
    t->proto = p;
}
/* Raw array growth used by table.insert: appends slots up to need filling
 * them with init, migrating any hash entries in the new range. Bypasses
 * metatable __newindex hooks so table.insert never writes through a redirect
 * target or past the allocated array capacity. */
static void rt_tbl_arr_extend_raw(Tbl* t, int64_t need, Val init) {
    int64_t oldlen = t->arrlen;
    if (need <= oldlen) return;
    if (t->arrkind == 0)
        t->arrkind = (init.tag == T_BOOL || init.tag == T_NIL) ? LU_ARR_BOOL : LU_ARR_VAL;
    if (t->arrkind == LU_ARR_BOOL && init.tag != T_BOOL && init.tag != T_NIL)
        rt_tbl_arr_to_val(t);
    if (need > t->arrcap) rt_tbl_grow_arr(t, need);
    if (t->arrkind == LU_ARR_BOOL) memset(t->barr + oldlen, 0, (size_t)(need - oldlen));
    else for (int64_t i = oldlen; i < need; i++) t->arr[i] = rt_nil();
    t->arrlen = need;
    if (t->hcount > 0) rt_tbl_migrate_hash(t, oldlen, need);
}
static void rt_tbl_insert(Tbl* t, Val v) {
    int64_t n = t->arrlen;
    rt_tbl_arr_extend_raw(t, n + 1, rt_nil());
    rt_tbl_arr_set(t, n, v);
}
static void rt_tbl_insert_at(Tbl* t, Val v, int64_t pos) {
    int64_t n = t->arrlen;
    if (pos < 1 || pos > n + 1) rt_die_msg("position out of bounds");
    rt_tbl_arr_extend_raw(t, n + 1, rt_nil());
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
static Str* rt_tbl_concat_opt(Tbl* t, Val sep) {
    if (sep.tag == T_NIL) return rt_tbl_concat(t, rt_str_lit("", 0));
    return rt_tbl_concat(t, rt_unbox_s(sep));
}
static void rt_tbl_clear(Tbl* t) {
    t->arrlen = 0; t->arrcap = 0; t->arrkind = 0;
    t->arr = NULL; t->barr = NULL;
    t->hcount = 0; t->hdel = 0;
    if (t->hash) memset(t->hash, 0, (size_t)t->hcap * sizeof(Entry));
}

static Val rt_index_get(Val x, Val k) {
    if (rt_is_closed_handle(x)) x = rt_nil();
    if (x.tag == T_NIL) return rt_nil();
    if (x.tag == T_TABLE) return rt_tbl_get(x.u.t, k);
    if (x.tag == T_STR) { return rt_box_str(rt_str_char(x.u.s, rt_unbox_i(k))); }
    if (x.tag == T_BUFFER) {
        Buf* b = (Buf*)x.u.p;
        int64_t i = (k.tag == T_INT) ? k.u.i : (k.tag == T_FLOAT ? rt_double_to_int_checked(k.u.f, "number has no integer representation") : (rt_die_msg("buffer index must be a number"), (int64_t)0));
        if (i < 0 || i >= b->len) rt_die_msg("buffer access out of bounds");
        return rt_box_int((int64_t)b->data[i]);
    }
    rt_die_msg("attempt to index non-table"); return rt_nil();
}
static void rt_index_set(Val x, Val k, Val v) {
    if (x.tag == T_TABLE) { rt_tbl_set(x.u.t, k, v); return; }
    if (x.tag == T_BUFFER) {
        Buf* b = (Buf*)x.u.p;
        int64_t i = (k.tag == T_INT) ? k.u.i : (k.tag == T_FLOAT ? rt_double_to_int_checked(k.u.f, "number has no integer representation") : (rt_die_msg("buffer index must be a number"), (int64_t)0));
        int64_t n = (v.tag == T_INT) ? v.u.i : (v.tag == T_FLOAT ? rt_double_to_int_checked(v.u.f, "number has no integer representation") : (rt_die_msg("buffer value must be a number"), (int64_t)0));
        if (i < 0 || i >= b->len) rt_die_msg("buffer access out of bounds");
        b->data[i] = (unsigned char)(n & 0xff);
        return;
    }
    rt_die_msg("attempt to index non-table");
}
/* ---------------- byte buffers ---------------- */
static int64_t rt_buf_i64(Val v, const char* what) {
    if (v.tag == T_INT) return v.u.i;
    if (v.tag == T_FLOAT) return rt_double_to_int_checked(v.u.f, "number has no integer representation");
    rt_die_msg(what);
    return 0;
}
static Buf* rt_buf_alloc(int64_t len) {
    if (len < 0) rt_die_msg("buffer size must be non-negative");
    if ((uint64_t)len > (uint64_t)UINT32_MAX - sizeof(Buf) - 16) rt_die_msg("buffer too large");
    Buf* b = (Buf*)gc_alloc(sizeof(Buf) + (size_t)len + 1);
    b->len = len;
    b->data[len] = 0;
    return b;
}
static Val rt_buffer_new(Val sizev, Val fillv) {
    int64_t n = rt_buf_i64(sizev, "buffer.new expects an integer size");
    Buf* b = rt_buf_alloc(n);
    if (fillv.tag != T_NIL) {
        int64_t f = rt_buf_i64(fillv, "buffer.new fill must be an integer");
        memset(b->data, (int)(f & 0xff), (size_t)n);
    }
    return rt_box_buf(b);
}
static Val rt_buffer_from_string(Val sv) {
    Str* s = rt_unbox_s(sv);
    Buf* b = rt_buf_alloc(s->len);
    if (s->len > 0) memcpy(b->data, s->data, (size_t)s->len);
    return rt_box_buf(b);
}
static Val rt_buffer_to_string(Val bv, Val offv, Val lenv) {
    Buf* b = rt_unbox_buf(bv);
    int64_t off = (offv.tag == T_NIL) ? 0 : rt_buf_i64(offv, "buffer offset must be an integer");
    int64_t len = (lenv.tag == T_NIL) ? b->len - off : rt_buf_i64(lenv, "buffer length must be an integer");
    if (off < 0 || len < 0 || off > b->len || len > b->len - off) rt_die_msg("buffer range out of bounds");
    return rt_box_str(rt_str_lit((const char*)b->data + off, len));
}
static int rt_buf_width(int kind) {
    static const int w[10] = {1, 1, 2, 2, 4, 4, 8, 8, 4, 8};
    if (kind < 0 || kind > 9) rt_die_msg("invalid buffer element kind");
    return w[kind];
}
static unsigned char* rt_buf_at(Val bv, Val offv, int width) {
    Buf* b = rt_unbox_buf(bv);
    int64_t off = rt_buf_i64(offv, "buffer offset must be an integer");
    if (off < 0 || off > b->len - width) rt_die_msg("buffer access out of bounds");
    return b->data + off;
}
static uint64_t rt_buf_read_le(const unsigned char* p, int w) {
    uint64_t v = 0;
    for (int i = 0; i < w; i++) v |= ((uint64_t)p[i]) << (8 * i);
    return v;
}
static void rt_buf_write_le(unsigned char* p, int w, uint64_t v) {
    for (int i = 0; i < w; i++) p[i] = (unsigned char)(v >> (8 * i));
}
static Val rt_buf_get_int(Val bv, Val offv, int kind) {
    int w = rt_buf_width(kind);
    if (kind == 8 || kind == 9) rt_die_msg("buffer float accessor used for non-float");
    unsigned char* p = rt_buf_at(bv, offv, w);
    uint64_t u = rt_buf_read_le(p, w);
    if (kind == 1 || kind == 3 || kind == 5 || kind == 6) {
        if (w < 8 && (u & ((uint64_t)1 << (w * 8 - 1)))) u |= ~(uint64_t)0 << (w * 8);
        return rt_box_int((int64_t)u);
    }
    return rt_box_int((int64_t)u);
}
static Val rt_buf_get_float(Val bv, Val offv, int kind) {
    if (kind == 8) {
        unsigned char* p = rt_buf_at(bv, offv, 4);
        uint32_t u = (uint32_t)rt_buf_read_le(p, 4);
        float f; memcpy(&f, &u, 4);
        return rt_box_float((double)f);
    }
    if (kind == 9) {
        unsigned char* p = rt_buf_at(bv, offv, 8);
        uint64_t u = rt_buf_read_le(p, 8);
        double d; memcpy(&d, &u, 8);
        return rt_box_float(d);
    }
    rt_die_msg("buffer integer accessor used for float");
    return rt_nil();
}
static Val rt_buf_set_int(Val bv, Val offv, Val val, int kind) {
    int w = rt_buf_width(kind);
    if (kind == 8 || kind == 9) rt_die_msg("buffer float accessor used for non-float");
    unsigned char* p = rt_buf_at(bv, offv, w);
    int64_t x = rt_buf_i64(val, "buffer value must be an integer");
    rt_buf_write_le(p, w, (uint64_t)x);
    return rt_nil();
}
static Val rt_buf_set_float(Val bv, Val offv, Val val, int kind) {
    double d = (val.tag == T_INT) ? (double)val.u.i : (val.tag == T_FLOAT ? val.u.f : (rt_die_msg("buffer value must be a number"), 0.0));
    if (kind == 8) {
        unsigned char* p = rt_buf_at(bv, offv, 4);
        float f = (float)d; uint32_t u; memcpy(&u, &f, 4);
        rt_buf_write_le(p, 4, u);
        return rt_nil();
    }
    if (kind == 9) {
        unsigned char* p = rt_buf_at(bv, offv, 8);
        uint64_t u; memcpy(&u, &d, 8);
        rt_buf_write_le(p, 8, u);
        return rt_nil();
    }
    rt_die_msg("buffer float accessor used for non-float");
    return rt_nil();
}
static Val rt_buffer_fill(Val bv, Val val, Val offv, Val lenv) {
    Buf* b = rt_unbox_buf(bv);
    int64_t off = (offv.tag == T_NIL) ? 0 : rt_buf_i64(offv, "buffer offset must be an integer");
    int64_t len = (lenv.tag == T_NIL) ? b->len - off : rt_buf_i64(lenv, "buffer length must be an integer");
    if (off < 0 || len < 0 || off > b->len || len > b->len - off) rt_die_msg("buffer range out of bounds");
    int64_t f = rt_buf_i64(val, "buffer fill value must be an integer");
    memset(b->data + off, (int)(f & 0xff), (size_t)len);
    return rt_nil();
}
static Val rt_buffer_copy(Val dv, Val doffv, Val sv, Val soffv, Val lenv) {
    Buf* d = rt_unbox_buf(dv);
    Buf* s = rt_unbox_buf(sv);
    int64_t doff = rt_buf_i64(doffv, "buffer destination offset must be an integer");
    int64_t soff = rt_buf_i64(soffv, "buffer source offset must be an integer");
    int64_t len = rt_buf_i64(lenv, "buffer copy length must be an integer");
    if (doff < 0 || soff < 0 || len < 0 || doff > d->len || len > d->len - doff || soff > s->len || len > s->len - soff) rt_die_msg("buffer range out of bounds");
    if (len > 0) memmove(d->data + doff, s->data + soff, (size_t)len);
    return rt_nil();
}
static Val rt_buffer_slice(Val bv, Val offv, Val lenv) {
    Buf* b = rt_unbox_buf(bv);
    int64_t off = (offv.tag == T_NIL) ? 0 : rt_buf_i64(offv, "buffer offset must be an integer");
    int64_t len = (lenv.tag == T_NIL) ? b->len - off : rt_buf_i64(lenv, "buffer length must be an integer");
    if (off < 0 || len < 0 || off > b->len || len > b->len - off) rt_die_msg("buffer range out of bounds");
    Buf* out = rt_buf_alloc(len);
    if (len > 0) memcpy(out->data, b->data + off, (size_t)len);
    return rt_box_buf(out);
}

static Str* rt_num_to_str_raw(double d) { return rt_float_str(d); }
/* Binary metamethod lookup: first operand's metatable, then second's. */
static int rt_binmeta(Val a, Val b, const char* ev, Val* out) {
    Val args[2];
    if (a.tag == T_TABLE && a.u.t) {
        Val mm = rt_meta_get(a.u.t, ev);
        if (mm.tag != T_NIL) { args[0] = a; args[1] = b; *out = rt_call(mm, 2, args); return 1; }
    }
    if (b.tag == T_TABLE && b.u.t) {
        Val mm = rt_meta_get(b.u.t, ev);
        if (mm.tag != T_NIL) { args[0] = a; args[1] = b; *out = rt_call(mm, 2, args); return 1; }
    }
    return 0;
}
static Str* rt_concat_str(Val a, Val b) {
    if ((a.tag == T_TABLE && a.u.t) || (b.tag == T_TABLE && b.u.t)) {
        Val r;
        if (rt_binmeta(a, b, "__concat", &r)) {
            if (r.tag == T_STR && r.u.s) return r.u.s;
            if (r.tag == T_INT || r.tag == T_FLOAT || r.tag == T_BOOL || r.tag == T_NIL) return rt_tostr(r);
            rt_die_msg("'__concat' must return a string or number");
        }
        rt_die_msg("attempt to concatenate a table value (no __concat metamethod)");
    }
    return rt_str_concat(rt_tostr(a), rt_tostr(b));
}
static Val rt_add(Val a, Val b) {
    if ((a.tag==T_INT||a.tag==T_FLOAT) && (b.tag==T_INT||b.tag==T_FLOAT)) { if (a.tag==T_INT && b.tag==T_INT) return rt_box_int(a.u.i + b.u.i); return rt_box_float(rt_num_d(a) + rt_num_d(b)); }
    Val r; if (rt_binmeta(a, b, "__add", &r)) return r;
    if (a.tag==T_TABLE || b.tag==T_TABLE) rt_die_msg("attempt to perform arithmetic on a table value (no __add metamethod)");
    return rt_box_float(rt_num_d(a) + rt_num_d(b));
}
static Val rt_sub(Val a, Val b) {
    if ((a.tag==T_INT||a.tag==T_FLOAT) && (b.tag==T_INT||b.tag==T_FLOAT)) { if (a.tag==T_INT && b.tag==T_INT) return rt_box_int(a.u.i - b.u.i); return rt_box_float(rt_num_d(a) - rt_num_d(b)); }
    Val r; if (rt_binmeta(a, b, "__sub", &r)) return r;
    if (a.tag==T_TABLE || b.tag==T_TABLE) rt_die_msg("attempt to perform arithmetic on a table value (no __sub metamethod)");
    return rt_box_float(rt_num_d(a) - rt_num_d(b));
}
static Val rt_mul(Val a, Val b) {
    if ((a.tag==T_INT||a.tag==T_FLOAT) && (b.tag==T_INT||b.tag==T_FLOAT)) { if (a.tag==T_INT && b.tag==T_INT) return rt_box_int(a.u.i * b.u.i); return rt_box_float(rt_num_d(a) * rt_num_d(b)); }
    Val r; if (rt_binmeta(a, b, "__mul", &r)) return r;
    if (a.tag==T_TABLE || b.tag==T_TABLE) rt_die_msg("attempt to perform arithmetic on a table value (no __mul metamethod)");
    return rt_box_float(rt_num_d(a) * rt_num_d(b));
}
static Val rt_div(Val a, Val b) {
    if ((a.tag==T_INT||a.tag==T_FLOAT) && (b.tag==T_INT||b.tag==T_FLOAT)) return rt_box_float(rt_num_d(a) / rt_num_d(b));
    Val r; if (rt_binmeta(a, b, "__div", &r)) return r;
    if (a.tag==T_TABLE || b.tag==T_TABLE) rt_die_msg("attempt to perform arithmetic on a table value (no __div metamethod)");
    return rt_box_float(rt_num_d(a) / rt_num_d(b));
}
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
static Val rt_idiv(Val a, Val b) {
    if ((a.tag==T_INT||a.tag==T_FLOAT) && (b.tag==T_INT||b.tag==T_FLOAT)) { if (a.tag==T_INT && b.tag==T_INT) return rt_box_int(rt_idiv_i(a.u.i, b.u.i)); return rt_box_float(floor(rt_num_d(a)/rt_num_d(b))); }
    Val r; if (rt_binmeta(a, b, "__idiv", &r)) return r;
    if (a.tag==T_TABLE || b.tag==T_TABLE) rt_die_msg("attempt to perform arithmetic on a table value (no __idiv metamethod)");
    return rt_box_float(floor(rt_num_d(a)/rt_num_d(b)));
}
static double rt_fmod(double x, double y) {
    double r = fmod(x, y);
    if (r != 0.0 && ((r < 0.0) != (y < 0.0))) r += y;
    if (r == 0.0) r = 0.0;
    return r;
}
static Val rt_mod(Val a, Val b) {
    if ((a.tag==T_INT||a.tag==T_FLOAT) && (b.tag==T_INT||b.tag==T_FLOAT)) { if (a.tag==T_INT && b.tag==T_INT) return rt_box_int(rt_mod_i(a.u.i, b.u.i)); return rt_box_float(rt_fmod(rt_num_d(a), rt_num_d(b))); }
    Val r; if (rt_binmeta(a, b, "__mod", &r)) return r;
    if (a.tag==T_TABLE || b.tag==T_TABLE) rt_die_msg("attempt to perform arithmetic on a table value (no __mod metamethod)");
    return rt_box_float(rt_fmod(rt_num_d(a), rt_num_d(b)));
}
static Val rt_pow(Val a, Val b) {
    if ((a.tag==T_INT||a.tag==T_FLOAT) && (b.tag==T_INT||b.tag==T_FLOAT)) return rt_box_float(pow(rt_num_d(a), rt_num_d(b)));
    Val r; if (rt_binmeta(a, b, "__pow", &r)) return r;
    if (a.tag==T_TABLE || b.tag==T_TABLE) rt_die_msg("attempt to perform arithmetic on a table value (no __pow metamethod)");
    return rt_box_float(pow(rt_num_d(a), rt_num_d(b)));
}
static Val rt_neg(Val a) {
    if (a.tag==T_INT) return rt_box_int((int64_t)(0 - (uint64_t)a.u.i));
    if (a.tag==T_FLOAT) return rt_box_float(-a.u.f);
    if (a.tag==T_TABLE && a.u.t) {
        Val mm = rt_meta_get(a.u.t, "__unm");
        if (mm.tag != T_NIL) return rt_call(mm, 1, &a);
        rt_die_msg("attempt to perform arithmetic on a table value (no __unm metamethod)");
    }
    return rt_box_float(-rt_num_d(a));
}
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
    if (!isfinite(x) || x != floor(x) || x < -9223372036854775808.0 || x >= 9223372036854775808.0)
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
static int rt_eq(Val a, Val b) {
    if (rt_is_closed_handle(a)) a = rt_nil();
    if (rt_is_closed_handle(b)) b = rt_nil();
    if ((a.tag==T_INT||a.tag==T_FLOAT) && (b.tag==T_INT||b.tag==T_FLOAT)) return rt_cmp_num(a, b) == 0;
    if (a.tag==T_STR && b.tag==T_STR) return rt_str_eq(a.u.s, b.u.s);
    if (a.tag==T_TABLE && b.tag==T_TABLE) {
        if (a.u.t == b.u.t) return 1;
        Val r;
        if (rt_binmeta(a, b, "__eq", &r)) return rt_truthy(r);
        return 0;
    }
    return rt_key_eq(a, b);
}
static int rt_lt(Val a, Val b) {
    if ((a.tag==T_INT||a.tag==T_FLOAT) && (b.tag==T_INT||b.tag==T_FLOAT)) return rt_cmp_num(a, b) == -1;
    if (a.tag==T_STR && b.tag==T_STR) return rt_str_cmp(a.u.s, b.u.s) < 0;
    if (a.tag==T_BOOL && b.tag==T_BOOL) return (int)a.u.b < (int)b.u.b;
    Val r;
    if (rt_binmeta(a, b, "__lt", &r)) return rt_truthy(r);
    if (a.tag==T_TABLE || b.tag==T_TABLE) rt_die_msg("attempt to compare table values (no __lt metamethod)");
    rt_die_msg("comparison error"); return 0;
}
static int rt_le(Val a, Val b) {
    if ((a.tag==T_INT||a.tag==T_FLOAT) && (b.tag==T_INT||b.tag==T_FLOAT)) { int c = rt_cmp_num(a, b); return c == -1 || c == 0; }
    if (a.tag==T_STR && b.tag==T_STR) return rt_str_cmp(a.u.s, b.u.s) <= 0;
    if (a.tag==T_BOOL && b.tag==T_BOOL) return (int)a.u.b <= (int)b.u.b;
    Val r;
    if (rt_binmeta(a, b, "__le", &r)) return rt_truthy(r);
    /* Lua fallback: a <= b is not (b < a) when __le is absent. */
    if (rt_binmeta(b, a, "__lt", &r)) return !rt_truthy(r);
    if (a.tag==T_TABLE || b.tag==T_TABLE) rt_die_msg("attempt to compare table values (no __le/__lt metamethod)");
    rt_die_msg("comparison error"); return 0;
}
static int64_t rt_len_tbl(Tbl* t) {
    if (!t) rt_die_msg("bad length");
    if (t->meta) {
        Val mm = rt_meta_get(t, "__len");
        if (mm.tag != T_NIL) {
            Val a = rt_box_table(t);
            Val r = rt_call(mm, 1, &a);
            if (r.tag == T_INT) return r.u.i;
            if (r.tag == T_FLOAT) return rt_double_to_int_checked(r.u.f, "number has no integer representation");
            rt_die_msg("'__len' must return an integer");
        }
    }
    return t->arrlen;
}
static int64_t rt_rawlen(Val v) {
    if (v.tag==T_STR && v.u.s) return v.u.s->len;
    if (v.tag==T_TABLE && v.u.t) return v.u.t->arrlen;
    if (v.tag==T_BUFFER && v.u.p) return ((Buf*)v.u.p)->len;
    rt_die_msg("bad argument #1 to 'rawlen' (table or string expected)"); return 0;
}
static int64_t rt_len(Val v) {
    if (v.tag==T_STR && v.u.s) return v.u.s->len;
    if (v.tag==T_TABLE && v.u.t) return rt_len_tbl(v.u.t);
    if (v.tag==T_BUFFER && v.u.p) return ((Buf*)v.u.p)->len;
    rt_die_msg("bad length"); return 0;
}
static int64_t rt_len_str(Str* s) { if (!s) rt_die_msg("bad length"); return s->len; }
static inline Ret rt_ret_empty(void) { Ret r; r.n = 0; r.pad = 0; r.big = NULL; return r; }
static inline void rt_ret_push(Ret* r, Val v) {
    if (r->n >= RT_MAX_RET) rt_die_msg("too many return values (limit 64)");
    int i = r->n++;
    if (i < RT_RET_INLINE) {
        r->v[i] = v;
    } else {
        if (!r->big) r->big = (Val*)gc_alloc(sizeof(Val) * RT_MAX_RET);
        r->big[i] = v;
    }
}
static inline Val rt_ret_get(Ret* r, int i) {
    if (!r || i < 0 || i >= r->n) return rt_nil();
    if (i < RT_RET_INLINE) return r->v[i];
    return r->big ? r->big[i] : rt_nil();
}
static inline Val rt_ret_at(Ret* r, int i) { return rt_ret_get(r, i); }
static inline Val rt_ret_first(Ret* r) { return r && r->n > 0 ? rt_ret_get(r, 0) : rt_nil(); }
static Ret rt_ret1(Val v) { Ret r = rt_ret_empty(); rt_ret_push(&r, v); return r; }
/* Resolve __call chains for ordinary calls. Copies arguments into buf (which
 * must hold at least RT_MAX_RET+16 Vals) from the end so a receiver table can
 * be prepended without extra allocation. */
static Val rt_resolve_normal_call(Val f, int argc, Val* argv, Val* buf, int* out_argc, Val** out_argv) {
    if (argc < 0 || argc > RT_MAX_RET) rt_die_msg("too many arguments (limit 64)");
    Val* a = buf + (RT_MAX_RET + 16);
    for (int i = argc - 1; i >= 0; i--) *--a = argv[i];
    int n = argc;
    Val cur = f;
    int depth = 0;
    while (cur.tag == T_TABLE && cur.u.t) {
        Val mm = cur.u.t->meta ? rt_meta_get(cur.u.t, "__call") : rt_nil();
        if (mm.tag == T_NIL) break;
        if (++depth > 16) rt_die_msg("'__call' chain too deep");
        if (n >= RT_MAX_RET || a == buf) rt_die_msg("too many arguments (limit 64)");
        *--a = cur;
        n++;
        cur = mm;
    }
    if (cur.tag != T_FUNC || !cur.u.fn) {
        if (cur.tag == T_TABLE) rt_die_msg("attempt to call a table value (no __call metamethod)");
        rt_die_msg("attempt to call non-function");
    }
    *out_argc = n;
    *out_argv = a;
    return cur;
}
static Val rt_invoke_single_raw(Val f, int argc, Val* argv) {
    Clo* c = f.u.fn;
    rt_trampoline_token = c->mfn ? (uintptr_t)c->mfn : (uintptr_t)c->fn;
    Val r;
    if (c->mfn) { Ret rr = c->mfn(c->env, argc, argv); r = rt_ret_first(&rr); }
    else r = c->fn(c->env, argc, argv);
    rt_trampoline_token = 0;
    return r;
}
static Ret rt_invoke_multi_raw(Val f, int argc, Val* argv) {
    Clo* c = f.u.fn;
    rt_trampoline_token = c->mfn ? (uintptr_t)c->mfn : (uintptr_t)c->fn;
    Ret r;
    if (c->mfn) r = c->mfn(c->env, argc, argv);
    else { r = rt_ret_empty(); rt_ret_push(&r, c->fn(c->env, argc, argv)); }
    rt_trampoline_token = 0;
    return r;
}
/* Store a pending tail call. The callee is resolved (including __call chains)
 * and arguments are copied into the thread-local tail slot. */
static void rt_tail_set(Val f, int argc, Val* argv) {
    if (argc < 0 || argc > RT_MAX_RET) rt_die_msg("too many arguments (limit 64)");
    Val* a = rt_tail_state.argv + RT_MAX_RET;
    for (int i = argc - 1; i >= 0; i--) *--a = argv[i];
    int n = argc;
    Val cur = f;
    int depth = 0;
    while (cur.tag == T_TABLE && cur.u.t) {
        Val mm = cur.u.t->meta ? rt_meta_get(cur.u.t, "__call") : rt_nil();
        if (mm.tag == T_NIL) break;
        if (++depth > 16) rt_die_msg("'__call' chain too deep");
        if (n >= RT_MAX_RET || a == rt_tail_state.argv) rt_die_msg("too many arguments (limit 64)");
        *--a = cur;
        n++;
        cur = mm;
    }
    if (cur.tag != T_FUNC || !cur.u.fn) {
        if (cur.tag == T_TABLE) rt_die_msg("attempt to call a table value (no __call metamethod)");
        rt_die_msg("attempt to call non-function");
    }
    rt_tail_state.fn = cur;
    rt_tail_state.argc = n;
    if (a != rt_tail_state.argv) memmove(rt_tail_state.argv, a, (size_t)n * sizeof(Val));
    rt_tail_state.pending = 1;
}
static Val rt_tail_step_single(void) {
    Val f = rt_tail_state.fn;
    int n = rt_tail_state.argc;
    Val args[RT_MAX_RET];
    for (int i = 0; i < n; i++) args[i] = rt_tail_state.argv[i];
    rt_tail_state.pending = 0;
    return rt_invoke_single_raw(f, n, args);
}
static Ret rt_tail_step_multi(void) {
    Val f = rt_tail_state.fn;
    int n = rt_tail_state.argc;
    Val args[RT_MAX_RET];
    for (int i = 0; i < n; i++) args[i] = rt_tail_state.argv[i];
    rt_tail_state.pending = 0;
    return rt_invoke_multi_raw(f, n, args);
}
static Ret rt_call_multi(Val f, int argc, Val* argv) {
    Val buf[RT_MAX_RET + 16];
    int n = 0;
    Val* a = NULL;
    Val fn = rt_resolve_normal_call(f, argc, argv, buf, &n, &a);
    Ret r = rt_invoke_multi_raw(fn, n, a);
    while (rt_tail_state.pending) r = rt_tail_step_multi();
    return r;
}
static Val rt_call(Val f, int argc, Val* argv) {
    Val buf[RT_MAX_RET + 16];
    int n = 0;
    Val* a = NULL;
    Val fn = rt_resolve_normal_call(f, argc, argv, buf, &n, &a);
    Val r = rt_invoke_single_raw(fn, n, a);
    while (rt_tail_state.pending) r = rt_tail_step_single();
    return r;
}
/* Protected calls. Each frame records the debug frame top and the multi-return
 * depth at entry so that a longjmp unwind leaves everything consistent. */
static Ret rt_pcall_ret(Val fn, int argc, Val* argv) {
    RtProtectFrame pf;
    pf.prev = rt_protect_top;
    pf.dbg_top = rt_dbg_top;
    pf.mret_depth = rt_mret_depth;
    pf.defer_mark = rt_defer_top;
    pf.call_depth = rt_call_depth;
    pf.trace = rt_nil();
    pf.err = rt_nil();
    rt_protect_top = &pf;
    if (setjmp(pf.jb) == 0) {
        Ret callee = rt_call_multi(fn, argc, argv);
        rt_protect_top = pf.prev;
        rt_dbg_top = pf.dbg_top;
        rt_mret_depth = pf.mret_depth;
        rt_call_depth = pf.call_depth;
        Ret r = rt_ret_empty();
        rt_ret_push(&r, rt_box_bool(true));
        for (int i = 0; i < callee.n; i++) rt_ret_push(&r, rt_ret_get(&callee, i));
        return r;
    }
    rt_protect_top = pf.prev;
    rt_dbg_top = pf.dbg_top;
    rt_mret_depth = pf.mret_depth;
    rt_call_depth = pf.call_depth;
    rt_tail_state.pending = 0;
    Val perr = pf.err;
    rt_defer_unwind(pf.defer_mark, &perr);
    Ret r = rt_ret_empty();
    rt_ret_push(&r, rt_box_bool(false));
    rt_ret_push(&r, perr);
    return r;
}
static Ret rt_xpcall_ret(Val fn, Val handler, int argc, Val* argv) {
    RtProtectFrame pf;
    pf.prev = rt_protect_top;
    pf.dbg_top = rt_dbg_top;
    pf.mret_depth = rt_mret_depth;
    pf.defer_mark = rt_defer_top;
    pf.call_depth = rt_call_depth;
    pf.trace = rt_nil();
    pf.err = rt_nil();
    rt_protect_top = &pf;
    if (setjmp(pf.jb) == 0) {
        Ret callee = rt_call_multi(fn, argc, argv);
        rt_protect_top = pf.prev;
        rt_dbg_top = pf.dbg_top;
        rt_mret_depth = pf.mret_depth;
        rt_call_depth = pf.call_depth;
        Ret r = rt_ret_empty();
        rt_ret_push(&r, rt_box_bool(true));
        for (int i = 0; i < callee.n; i++) rt_ret_push(&r, rt_ret_get(&callee, i));
        return r;
    }
    rt_protect_top = pf.prev;
    rt_dbg_top = pf.dbg_top;
    rt_mret_depth = pf.mret_depth;
    rt_call_depth = pf.call_depth;
    rt_tail_state.pending = 0;
    Val err = pf.err;
    rt_defer_unwind(pf.defer_mark, &err);
    Val saved_handler_trace = rt_handler_trace;
    int saved_handler_active = rt_handler_active;
    rt_handler_trace = pf.trace;
    rt_handler_active = 1;
    RtProtectFrame hf;
    hf.prev = rt_protect_top;
    hf.dbg_top = rt_dbg_top;
    hf.mret_depth = rt_mret_depth;
    hf.defer_mark = rt_defer_top;
    hf.call_depth = rt_call_depth;
    hf.trace = rt_nil();
    hf.err = rt_nil();
    rt_protect_top = &hf;
    if (setjmp(hf.jb) == 0) {
        Ret h = rt_call_multi(handler, 1, &err);
        rt_protect_top = hf.prev;
        rt_dbg_top = hf.dbg_top;
        rt_mret_depth = hf.mret_depth;
        rt_call_depth = hf.call_depth;
        rt_handler_trace = saved_handler_trace;
        rt_handler_active = saved_handler_active;
        Ret r = rt_ret_empty();
        rt_ret_push(&r, rt_box_bool(false));
        rt_ret_push(&r, rt_ret_get(&h, 0));
        return r;
    }
    rt_protect_top = hf.prev;
    rt_dbg_top = hf.dbg_top;
    rt_mret_depth = hf.mret_depth;
    rt_call_depth = hf.call_depth;
    rt_tail_state.pending = 0;
    rt_handler_trace = saved_handler_trace;
    rt_handler_active = saved_handler_active;
    Val herr = hf.err;
    rt_defer_unwind(hf.defer_mark, &herr);
    Ret r = rt_ret_empty();
    rt_ret_push(&r, rt_box_bool(false));
    rt_ret_push(&r, herr);
    return r;
}
/* Tables used as vararg lists and multi-return expansion. */
static Tbl* rt_tbl_from_args(int n, Val* args) {
    Tbl* t = rt_tbl_new();
    for (int i = 0; i < n; i++) rt_tbl_set_i(t, i + 1, args[i]);
    return t;
}
static Ret rt_ret_from_tbl(Tbl* t) {
    Ret r = rt_ret_empty();
    if (!t) return r;
    if (t->arrlen > RT_MAX_RET) rt_die_msg("too many return values (limit 64)");
    for (int64_t i = 1; i <= t->arrlen; i++) rt_ret_push(&r, rt_tbl_arr_get(t, i - 1));
    return r;
}
static Ret rt_tbl_unpack_ret(Tbl* t, int64_t i, int64_t j) {
    if (!t) rt_die_msg("table.unpack expects a table");
    Ret r = rt_ret_empty();
    if (j < i) return r;
    uint64_t span = (uint64_t)j - (uint64_t)i;
    if (span >= (uint64_t)RT_MAX_RET) rt_die_msg("too many return values (limit 64)");
    int64_t n = (int64_t)span + 1;
    for (int64_t d = 0; d < n; d++) {
        int64_t k = (int64_t)((uint64_t)i + (uint64_t)d);
        rt_ret_push(&r, rt_tbl_get_i(t, k));
    }
    return r;
}
static Ret rt_tbl_unpack(Val tv, Val iv, Val jv) {
    if (tv.tag != T_TABLE || !tv.u.t) rt_die_msg("table.unpack expects a table");
    Tbl* t = tv.u.t;
    int64_t i = 1, j = t->arrlen;
    if (iv.tag != T_NIL) {
        if (iv.tag == T_INT) i = iv.u.i;
        else if (iv.tag == T_FLOAT) i = rt_double_to_int_checked(iv.u.f, "table.unpack index must be an integer");
        else rt_die_msg("table.unpack index must be a number");
    }
    if (jv.tag != T_NIL) {
        if (jv.tag == T_INT) j = jv.u.i;
        else if (jv.tag == T_FLOAT) j = rt_double_to_int_checked(jv.u.f, "table.unpack index must be an integer");
        else rt_die_msg("table.unpack index must be a number");
    }
    return rt_tbl_unpack_ret(t, i, j);
}
static Tbl* rt_tbl_pack(int argc, Val* argv) {
    Tbl* t = rt_tbl_new();
    for (int i = 0; i < argc; i++) rt_tbl_set_i(t, i + 1, argv[i]);
    rt_tbl_set(t, rt_box_str(rt_str_lit("n", 1)), rt_box_int(argc));
    return t;
}
static Tbl* rt_tbl_from_ret(Ret* r, int start) {
    Tbl* t = rt_tbl_new();
    int64_t k = 1;
    for (int i = start; i < r->n; i++) rt_tbl_set_i(t, k++, rt_ret_get(r, i));
    return t;
}
static Ret rt_select_ret(Val idx, int argc, Val* argv) {
    int64_t n = 1;
    if (idx.tag == T_INT) n = idx.u.i;
    else if (idx.tag == T_FLOAT) n = rt_double_to_int_checked(idx.u.f, "select index must be an integer");
    else rt_die_msg("select index must be a number");
    Ret r = rt_ret_empty();
    if (n < 0) n = (int64_t)argc + n + 1;
    if (n < 1) rt_die_msg("select index out of range");
    for (int64_t i = n - 1; i < argc; i++) {
        if (r.n >= RT_MAX_RET) rt_die_msg("too many return values (limit 64)");
        rt_ret_push(&r, argv[i]);
    }
    return r;
}
/* ---------------- extended stdlib helpers ---------------- */
static Tbl* rt_str_split(Str* s, Str* sep) {
    Tbl* out = rt_tbl_new();
    if (sep->len == 0) {
        for (int64_t i = 0; i < s->len; i++) rt_tbl_set_i(out, i + 1, rt_box_str(rt_str_char(s, i + 1)));
        return out;
    }
    int64_t start = 0, idx = 1;
    for (int64_t i = 0; i + sep->len <= s->len;) {
        if (memcmp(s->data + i, sep->data, (size_t)sep->len) == 0) {
            rt_tbl_set_i(out, idx++, rt_box_str(rt_str_lit((const char*)s->data + start, i - start)));
            i += sep->len;
            start = i;
        } else {
            i++;
        }
    }
    rt_tbl_set_i(out, idx, rt_box_str(rt_str_lit((const char*)s->data + start, s->len - start)));
    return out;
}
static bool rt_str_has_char(const Str* chars, unsigned char c) {
    for (int64_t i = 0; i < chars->len; i++) if (chars->data[i] == c) return true;
    return false;
}
static Str* rt_str_trim(Str* s, Str* chars) {
    int64_t a = 0, b = s->len;
    if (!chars) {
        while (a < b && rt_is_space(s->data[a])) a++;
        while (b > a && rt_is_space(s->data[b - 1])) b--;
    } else if (chars->len > 0) {
        while (a < b && rt_str_has_char(chars, s->data[a])) a++;
        while (b > a && rt_str_has_char(chars, s->data[b - 1])) b--;
    }
    return rt_str_lit((const char*)s->data + a, b - a);
}
static Str* rt_str_trim_opt(Str* s, Val chars) {
    if (chars.tag == T_NIL) return rt_str_trim(s, NULL);
    if (chars.tag == T_STR) return rt_str_trim(s, chars.u.s ? chars.u.s : rt_str_lit("", 0));
    rt_die_msg("string.trim chars must be a string");
    return NULL;
}
static bool rt_str_starts(Str* s, Str* p) {
    return p->len <= s->len && (p->len == 0 || memcmp(s->data, p->data, (size_t)p->len) == 0);
}
static bool rt_str_ends(Str* s, Str* p) {
    return p->len <= s->len && (p->len == 0 || memcmp(s->data + s->len - p->len, p->data, (size_t)p->len) == 0);
}
static bool rt_str_contains(Str* s, Str* n) {
    if (n->len == 0) return true;
    for (int64_t i = 0; i + n->len <= s->len; i++) {
        if (memcmp(s->data + i, n->data, (size_t)n->len) == 0) return true;
    }
    return false;
}
static Str* rt_str_replace(Str* s, Str* old, Str* neu) {
    if (old->len == 0) return s;
    size_t cap = (size_t)s->len + (size_t)neu->len + 32, len = 0;
    char* out = (char*)malloc(cap);
    if (!out) rt_die_msg("out of memory");
    for (int64_t i = 0; i < s->len;) {
        if (i + old->len <= s->len && memcmp(s->data + i, old->data, (size_t)old->len) == 0) {
            if (len + (size_t)neu->len + 1 > cap) { while (len + (size_t)neu->len + 1 > cap) cap *= 2; out = (char*)realloc(out, cap); if (!out) rt_die_msg("out of memory"); }
            if (neu->len) memcpy(out + len, neu->data, (size_t)neu->len);
            len += (size_t)neu->len;
            i += old->len;
        } else {
            if (len + 2 > cap) { cap *= 2; out = (char*)realloc(out, cap); if (!out) rt_die_msg("out of memory"); }
            out[len++] = (char)s->data[i++];
        }
    }
    Str* r = rt_str_lit(out, (int64_t)len);
    free(out);
    return r;
}
static Str* rt_str_pad(Str* s, int64_t width, Str* pad, bool left) {
    if (width <= s->len) return s;
    char pc = ' ';
    if (pad && pad->len > 0) pc = (char)pad->data[0];
    int64_t need = width - s->len;
    Str* r = rt_str_new(width);
    if (left) {
        memset(r->data, pc, (size_t)need);
        memcpy(r->data + need, s->data, (size_t)s->len);
    } else {
        memcpy(r->data, s->data, (size_t)s->len);
        memset(r->data + s->len, pc, (size_t)need);
    }
    return r;
}
static Str* rt_str_hex(Str* s) {
    static const char* d = "0123456789abcdef";
    Str* r = rt_str_new(s->len * 2);
    for (int64_t i = 0; i < s->len; i++) {
        r->data[i * 2] = (unsigned char)d[s->data[i] >> 4];
        r->data[i * 2 + 1] = (unsigned char)d[s->data[i] & 15];
    }
    return r;
}
static int rt_hex_val(unsigned char c) {
    if (c >= '0' && c <= '9') return c - '0';
    if (c >= 'a' && c <= 'f') return c - 'a' + 10;
    if (c >= 'A' && c <= 'F') return c - 'A' + 10;
    return -1;
}
static Val rt_str_unhex(Str* s) {
    if (s->len % 2 != 0) return rt_nil();
    Str* r = rt_str_new(s->len / 2);
    for (int64_t i = 0; i < r->len; i++) {
        int a = rt_hex_val(s->data[i * 2]), b = rt_hex_val(s->data[i * 2 + 1]);
        if (a < 0 || b < 0) return rt_nil();
        r->data[i] = (unsigned char)((a << 4) | b);
    }
    return rt_box_str(r);
}
static Tbl* rt_tbl_clone(Tbl* t) {
    if (!t) rt_die_msg("table.clone expects a table");
    Tbl* n = rt_tbl_new();
    n->proto = t->proto;
    if (t->arrkind != 0 && t->arrlen > 0) {
        n->arrkind = t->arrkind;
        n->arrlen = t->arrlen;
        n->arrcap = t->arrlen;
        if (t->arrkind == LU_ARR_BOOL) {
            n->barr = (uint8_t*)gc_calloc((size_t)n->arrcap, 1);
            memcpy(n->barr, t->barr, (size_t)t->arrlen);
        } else {
            n->arr = (Val*)gc_calloc((size_t)n->arrcap, sizeof(Val));
            memcpy(n->arr, t->arr, (size_t)t->arrlen * sizeof(Val));
        }
    }
    if (t->hcap) {
        n->hash = (Entry*)gc_calloc((size_t)t->hcap, sizeof(Entry));
        n->hcap = t->hcap;
        for (int64_t i = 0; i < t->hcap; i++) {
            Entry e = t->hash[i];
            if (e.key.tag == T_NIL) continue;
            n->hash[i] = e;
            if (e.key.tag == T_DEAD) n->hdel++;
            else n->hcount++;
        }
    }
    return n;
}
static bool rt_tbl_contains(Tbl* t, Val v) {
    if (!t) rt_die_msg("table.contains expects a table");
    for (int64_t i = 0; i < t->arrlen; i++) if (rt_eq(rt_tbl_arr_get(t, i), v)) return true;
    if (t->hcap) {
        for (int64_t i = 0; i < t->hcap; i++) {
            Entry* e = &t->hash[i];
            if (e->key.tag != T_NIL && e->key.tag != T_DEAD && e->val.tag != T_NIL && rt_eq(e->val, v)) return true;
        }
    }
    return false;
}
static Val rt_tbl_index_of(Tbl* t, Val v) {
    if (!t) rt_die_msg("table.index_of expects a table");
    for (int64_t i = 0; i < t->arrlen; i++) if (rt_eq(rt_tbl_arr_get(t, i), v)) return rt_box_int(i + 1);
    return rt_nil();
}
static void rt_tbl_reverse(Tbl* t) {
    if (!t) rt_die_msg("table.reverse expects a table");
    for (int64_t i = 0; i < t->arrlen / 2; i++) {
        Val a = rt_tbl_arr_get(t, i), b = rt_tbl_arr_get(t, t->arrlen - 1 - i);
        rt_tbl_arr_set(t, i, b);
        rt_tbl_arr_set(t, t->arrlen - 1 - i, a);
    }
}
static Tbl* rt_tbl_slice(Tbl* t, Val iv, Val jv) {
    if (!t) rt_die_msg("table.slice expects a table");
    int64_t n = t->arrlen;
    int64_t i = (iv.tag == T_NIL) ? 1 : rt_buf_i64(iv, "table.slice index must be an integer");
    int64_t j = (jv.tag == T_NIL) ? n : rt_buf_i64(jv, "table.slice index must be an integer");
    if (i < 0) i = n + i + 1;
    if (j < 0) j = n + j + 1;
    if (i < 1) i = 1;
    if (j > n) j = n;
    Tbl* out = rt_tbl_new();
    int64_t k = 1;
    for (int64_t x = i; x <= j; x++) rt_tbl_set_i(out, k++, rt_tbl_get_i(t, x));
    return out;
}
static Tbl* rt_tbl_keys(Tbl* t) {
    if (!t) rt_die_msg("table.keys expects a table");
    Tbl* out = rt_tbl_new();
    int64_t k = 1;
    for (int64_t i = 0; i < t->arrlen; i++) if (rt_tbl_arr_get(t, i).tag != T_NIL) rt_tbl_set_i(out, k++, rt_box_int(i + 1));
    if (t->hcap) {
        for (int64_t i = 0; i < t->hcap; i++) {
            Entry* e = &t->hash[i];
            if (e->key.tag != T_NIL && e->key.tag != T_DEAD && e->val.tag != T_NIL) rt_tbl_set_i(out, k++, e->key);
        }
    }
    return out;
}
static Tbl* rt_tbl_values(Tbl* t) {
    if (!t) rt_die_msg("table.values expects a table");
    Tbl* out = rt_tbl_new();
    int64_t k = 1;
    for (int64_t i = 0; i < t->arrlen; i++) { Val v = rt_tbl_arr_get(t, i); if (v.tag != T_NIL) rt_tbl_set_i(out, k++, v); }
    if (t->hcap) {
        for (int64_t i = 0; i < t->hcap; i++) {
            Entry* e = &t->hash[i];
            if (e->key.tag != T_NIL && e->key.tag != T_DEAD && e->val.tag != T_NIL) rt_tbl_set_i(out, k++, e->val);
        }
    }
    return out;
}
static Tbl* rt_tbl_map(Tbl* t, Val fn) {
    if (!t) rt_die_msg("table.map expects a table");
    if (fn.tag != T_FUNC) rt_die_msg("table.map expects a function");
    Tbl* out = rt_tbl_new();
    for (int64_t i = 0; i < t->arrlen; i++) {
        Val args[2]; args[0] = rt_tbl_arr_get(t, i); args[1] = rt_box_int(i + 1);
        rt_tbl_set_i(out, i + 1, rt_call(fn, 2, args));
    }
    return out;
}
static Tbl* rt_tbl_filter(Tbl* t, Val fn) {
    if (!t) rt_die_msg("table.filter expects a table");
    if (fn.tag != T_FUNC) rt_die_msg("table.filter expects a function");
    Tbl* out = rt_tbl_new();
    int64_t k = 1;
    for (int64_t i = 0; i < t->arrlen; i++) {
        Val v = rt_tbl_arr_get(t, i);
        Val args[2]; args[0] = v; args[1] = rt_box_int(i + 1);
        if (rt_truthy(rt_call(fn, 2, args))) rt_tbl_set_i(out, k++, v);
    }
    return out;
}
static Val rt_tbl_reduce(Tbl* t, Val fn, Val init) {
    if (!t) rt_die_msg("table.reduce expects a table");
    if (fn.tag != T_FUNC) rt_die_msg("table.reduce expects a function");
    Val acc = init;
    for (int64_t i = 0; i < t->arrlen; i++) {
        Val args[2]; args[0] = acc; args[1] = rt_tbl_arr_get(t, i);
        acc = rt_call(fn, 2, args);
    }
    return acc;
}
static Val rt_os_mkdir(Val path) {
    Str* p = rt_unbox_s(path);
#ifdef _WIN32
    int r = _mkdir((const char*)p->data);
#else
    int r = mkdir((const char*)p->data, 0755);
#endif
    return rt_box_bool(r == 0);
}
static Val rt_os_listdir(Val path) {
    Str* p = rt_unbox_s(path);
    Tbl* out = rt_tbl_new();
    int64_t idx = 1;
#ifdef _WIN32
    char pat[4096];
    snprintf(pat, sizeof(pat), "%s\\*", (const char*)p->data);
    WIN32_FIND_DATAA fd;
    HANDLE h = FindFirstFileA(pat, &fd);
    if (h == INVALID_HANDLE_VALUE) return rt_nil();
    do {
        if (strcmp(fd.cFileName, ".") == 0 || strcmp(fd.cFileName, "..") == 0) continue;
        rt_tbl_set_i(out, idx++, rt_box_str(rt_str_lit(fd.cFileName, (int64_t)strlen(fd.cFileName))));
    } while (FindNextFileA(h, &fd));
    FindClose(h);
#else
    DIR* d = opendir((const char*)p->data);
    if (!d) return rt_nil();
    struct dirent* e;
    while ((e = readdir(d))) {
        if (strcmp(e->d_name, ".") == 0 || strcmp(e->d_name, "..") == 0) continue;
        rt_tbl_set_i(out, idx++, rt_box_str(rt_str_lit(e->d_name, (int64_t)strlen(e->d_name))));
    }
    closedir(d);
#endif
    return rt_box_table(out);
}
static Val rt_os_timestamp(void) {
#ifdef _WIN32
    FILETIME ft;
    GetSystemTimeAsFileTime(&ft);
    ULARGE_INTEGER u;
    u.LowPart = ft.dwLowDateTime; u.HighPart = ft.dwHighDateTime;
    return rt_box_int((int64_t)((u.QuadPart - 116444736000000000ULL) / 10000ULL));
#else
    struct timespec ts;
    clock_gettime(CLOCK_REALTIME, &ts);
    return rt_box_int((int64_t)ts.tv_sec * 1000 + ts.tv_nsec / 1000000);
#endif
}
static Val rt_io_exists(Val path) {
    Str* p = rt_tostr(path);
    FILE* f = fopen((const char*)p->data, "rb");
    if (f) { fclose(f); return rt_box_bool(true); }
    return rt_box_bool(false);
}
static Val rt_io_size(Val path) {
    Str* p = rt_tostr(path);
    FILE* f = fopen((const char*)p->data, "rb");
    if (!f) return rt_nil();
#ifdef _WIN32
    if (_fseeki64(f, 0, SEEK_END) != 0) { fclose(f); return rt_nil(); }
    long long n = _ftelli64(f);
#else
    if (fseeko(f, 0, SEEK_END) != 0) { fclose(f); return rt_nil(); }
    off_t n = ftello(f);
#endif
    fclose(f);
    if (n < 0) return rt_nil();
    return rt_box_int((int64_t)n);
}
static Val rt_io_appendfile(Val path, Val content) {
    Str* p = rt_tostr(path); Str* s = rt_tostr(content);
    FILE* f = fopen((const char*)p->data, "ab");
    if (!f) return rt_box_bool(false);
    size_t n = fwrite(s->data, 1, (size_t)s->len, f);
    int c = fclose(f);
    return rt_box_bool(n == (size_t)s->len && c == 0);
}
static Val rt_gc_api(Val op, Val a) {
    if (op.tag != T_STR || !op.u.s) rt_die_msg("gc op must be a string");
    const char* s = (const char*)op.u.s->data;
    if (strcmp(s, "collect") == 0 || strcmp(s, "step") == 0) {
        if (gc_enabled && gc_active_threads == 0) { gc_collect(); return rt_box_bool(true); }
        return rt_box_bool(false);
    }
    if (strcmp(s, "count") == 0) return rt_box_int((int64_t)gc_live_bytes);
    if (strcmp(s, "stats") == 0) {
        Tbl* t = rt_tbl_new();
        rt_tbl_set(t, rt_box_str(rt_str_lit("allocated", 9)), rt_box_int((int64_t)gc_live_bytes));
        rt_tbl_set(t, rt_box_str(rt_str_lit("freed", 5)), rt_box_int((int64_t)gc_freed_bytes));
        rt_tbl_set(t, rt_box_str(rt_str_lit("collections", 11)), rt_box_int((int64_t)gc_ncollections));
        rt_tbl_set(t, rt_box_str(rt_str_lit("threshold", 9)), rt_box_int((int64_t)gc_threshold));
        rt_tbl_set(t, rt_box_str(rt_str_lit("paused", 6)), rt_box_bool(gc_paused || !gc_enabled || gc_active_threads > 0));
        rt_tbl_set(t, rt_box_str(rt_str_lit("threads", 7)), rt_box_int((int64_t)gc_active_threads));
        return rt_box_table(t);
    }
    if (strcmp(s, "pause") == 0) { gc_paused = 1; return rt_nil(); }
    if (strcmp(s, "resume") == 0) { gc_paused = 0; return rt_nil(); }
    if (strcmp(s, "is_paused") == 0) return rt_box_bool(gc_paused != 0);
    if (strcmp(s, "threshold") == 0) {
        size_t old = gc_threshold;
        if (a.tag != T_NIL) {
            int64_t n = rt_buf_i64(a, "gc.threshold expects an integer");
            if (n < 4096) rt_die_msg("gc.threshold must be at least 4096");
            gc_threshold = (size_t)n;
        }
        return rt_box_int((int64_t)old);
    }
    rt_die_msg("unknown gc operation");
    return rt_nil();
}
/* ---------------- modules / require ---------------- */
static Tbl* rt_module_loaders = NULL;
static Tbl* rt_module_cache = NULL;
static Tbl* rt_dll_registry = NULL;
static int rt_module_sentinel = 0;
static Val (*rt_host_require)(const char*, int64_t) = NULL;
static Val rt_dll_require_host(const char* name, int64_t n);
static void rt_modules_init(void) {
    gc_add_root(&rt_module_loaders, sizeof(rt_module_loaders));
    gc_add_root(&rt_module_cache, sizeof(rt_module_cache));
    gc_add_root(&rt_dll_registry, sizeof(rt_dll_registry));
    rt_module_loaders = rt_tbl_new();
    rt_module_cache = rt_tbl_new();
    rt_dll_registry = rt_tbl_new();
}
static void rt_register_module(const char* name, int64_t n, Val loader) {
    if (!rt_module_loaders) rt_die_msg("module system not initialized");
    rt_tbl_set(rt_module_loaders, rt_box_str(rt_str_lit(name, n)), loader);
}
static void rt_dll_register(const char* id, int64_t n, const char* file) {
    if (!rt_dll_registry) rt_die_msg("module system not initialized");
    rt_tbl_set(rt_dll_registry, rt_box_str(rt_str_lit(id, n)), rt_box_str(rt_str_lit(file, (int64_t)strlen(file))));
}
static void rt_dll_enable(void) {
    rt_host_require = rt_dll_require_host;
    rt_gc_disable();
}
static Val rt_require(const char* name, int64_t n) {
    if (!rt_module_cache) rt_die_msg("module system not initialized");
    Val key = rt_box_str(rt_str_lit(name, n));
    Val cached = rt_tbl_get(rt_module_cache, key);
    if (cached.tag != T_NIL) {
        if (cached.tag == T_PTR && cached.u.p == (void*)&rt_module_sentinel) rt_die_msg("circular require");
        return cached;
    }
    Val loader = rt_tbl_get(rt_module_loaders, key);
    if (loader.tag == T_FUNC) {
        rt_tbl_set(rt_module_cache, key, rt_box_ptr((void*)&rt_module_sentinel));
        Val res = rt_call(loader, 0, NULL);
        if (res.tag == T_NIL) res = rt_box_bool(true);
        rt_tbl_set(rt_module_cache, key, res);
        return res;
    }
    if (rt_host_require) {
        rt_tbl_set(rt_module_cache, key, rt_box_ptr((void*)&rt_module_sentinel));
        Val res = rt_host_require(name, n);
        if (res.tag == T_NIL) res = rt_box_bool(true);
        rt_tbl_set(rt_module_cache, key, res);
        return res;
    }
    rt_die_msg("module not found");
    return rt_nil();
}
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
static Val rt_os_sleep(Val sec) { double d = rt_num_d(sec);
    if (!isfinite(d)) rt_die_msg("os.sleep duration must be finite");
    if (d < 0) d = 0;
    if (d > 2147483.0) d = 2147483.0;
#ifdef _WIN32
    Sleep((DWORD)(d * 1000.0));
#else
    usleep((useconds_t)(d * 1000000.0));
#endif
    return rt_nil(); }
static Val rt_os_getcwd(void) {
#ifdef _WIN32
    char buf[4096]; DWORD n = GetCurrentDirectoryA(sizeof(buf), buf);
    if (n == 0 || n >= sizeof(buf)) return rt_nil();
    return rt_box_str(rt_str_lit(buf, (int64_t)n));
#else
    char buf[4096];
    if (!getcwd(buf, sizeof(buf))) return rt_nil();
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
static int rt_file_exists(const char* p) { FILE* f = fopen(p, "rb"); if (f) { fclose(f); return 1; } return 0; }
static void rt_exe_dir(char* out, size_t cap) {
    out[0] = 0;
#ifdef _WIN32
    DWORD n = GetModuleFileNameA(NULL, out, (DWORD)cap);
    if (n == 0 || n >= cap) { out[0] = 0; return; }
    char* s = strrchr(out, '\\'); char* t = strrchr(out, '/');
    if (!s || (t && t > s)) s = t;
    if (s) *s = 0; else out[0] = 0;
#else
    ssize_t n = readlink("/proc/self/exe", out, cap - 1);
    if (n > 0) {
        out[n] = 0;
        char* s = strrchr(out, '/');
        if (s) *s = 0; else out[0] = 0;
    }
#endif
}
static Val rt_dll_require_host(const char* name, int64_t n) {
    if (!rt_dll_registry) rt_die_msg("module system not initialized");
    Val key = rt_box_str(rt_str_lit(name, n));
    Val fv = rt_tbl_get(rt_dll_registry, key);
    if (fv.tag != T_STR || !fv.u.s) { fprintf(stderr, "runtime error: module not found: %.*s\n", (int)n, name); exit(1); }
    const char* file = (const char*)fv.u.s->data;
    char dir[4096]; char path[8192];
    rt_exe_dir(dir, sizeof(dir));
    void* h = NULL;
    if (dir[0]) {
        snprintf(path, sizeof(path), "%s/%s", dir, file);
        if (rt_file_exists(path)) h = rt_dl_open(path);
    }
    if (!h) {
        snprintf(path, sizeof(path), "%s", file);
        h = rt_dl_open(path);
    }
    if (!h) { fprintf(stderr, "runtime error: cannot load module library: %s\n", file); exit(1); }
    void* initp = rt_dl_sym(h, "lu_module_init");
    if (!initp) { fprintf(stderr, "runtime error: module library %s has no lu_module_init\n", file); exit(1); }
    void* sethostp = rt_dl_sym(h, "lu_module_sethost");
    if (sethostp) {
        void (*sethost)(LuHostRequireFn) = (void (*)(LuHostRequireFn))sethostp;
        sethost(rt_require);
    }
    Val (*initfn)(void) = (Val (*)(void))initp;
    return initfn();
}
/* ---------------- threads / synchronization ---------------- */
static int64_t rt_current_tid(void) {
#ifdef _WIN32
    return (int64_t)GetCurrentThreadId();
#else
    return (int64_t)(uintptr_t)pthread_self();
#endif
}
static void rt_mu_init(RtMutex* m) {
#ifdef _WIN32
    InitializeCriticalSection(&m->cs);
#else
    pthread_mutex_init(&m->mu, NULL);
#endif
    m->owner = 0;
}
static void rt_mu_lock(RtMutex* m) {
    int64_t tid = rt_current_tid();
    if (__atomic_load_n(&m->owner, __ATOMIC_ACQUIRE) == tid)
        rt_die_msg("thread.lock: mutex is not reentrant (already locked by this thread)");
#ifdef _WIN32
    EnterCriticalSection(&m->cs);
#else
    pthread_mutex_lock(&m->mu);
#endif
    __atomic_store_n(&m->owner, tid, __ATOMIC_RELEASE);
}
static void rt_mu_unlock(RtMutex* m) {
    __atomic_store_n(&m->owner, 0, __ATOMIC_RELEASE);
#ifdef _WIN32
    LeaveCriticalSection(&m->cs);
#else
    pthread_mutex_unlock(&m->mu);
#endif
}
#ifdef _WIN32
static void rt_cv_wait(ChannelObj* ch) { SleepConditionVariableCS(&ch->cv, &ch->mu.cs, INFINITE); }
static void rt_cv_wake_all(ChannelObj* ch) { WakeAllConditionVariable(&ch->cv); }
static unsigned __stdcall rt_thread_tramp(void* arg) {
    ThreadObj* th = (ThreadObj*)arg;
    rt_r5_thread_init();
    Ret r = rt_call_multi(th->fn, th->argc, th->args);
    gc_lock();
    th->ret = r;
    th->result = rt_ret_first(&r);
    th->done = 1;
    gc_active_threads--;
    gc_unlock();
    return 0;
}
#else
static void rt_cv_wait(ChannelObj* ch) { pthread_cond_wait(&ch->cv, &ch->mu.mu); }
static void rt_cv_wake_all(ChannelObj* ch) { pthread_cond_broadcast(&ch->cv); }
static void* rt_thread_tramp(void* arg) {
    ThreadObj* th = (ThreadObj*)arg;
    rt_r5_thread_init();
    Ret r = rt_call_multi(th->fn, th->argc, th->args);
    gc_lock();
    th->ret = r;
    th->result = rt_ret_first(&r);
    th->done = 1;
    gc_active_threads--;
    gc_unlock();
    return NULL;
}
#endif
static Val rt_thread_spawn_impl(Val fn, int argc, Val* argv) {
    if (fn.tag != T_FUNC || !fn.u.fn) rt_die_msg("thread.spawn expects a function");
    ThreadObj* th = (ThreadObj*)gc_calloc(1, sizeof(ThreadObj));
    th->fn = fn;
    th->argc = argc;
    if (argc > 0) {
        th->args = (Val*)gc_alloc(sizeof(Val) * (size_t)argc);
        memcpy(th->args, argv, sizeof(Val) * (size_t)argc);
    }
    gc_lock();
    gc_threads_started = 1;
    gc_active_threads++;
    gc_unlock();
    th->started = 1;
#ifdef _WIN32
    th->handle = (HANDLE)_beginthreadex(NULL, 0, rt_thread_tramp, th, 0, NULL);
    if (!th->handle) {
        gc_lock(); gc_active_threads--; gc_unlock();
        rt_die_msg("failed to create thread");
    }
#else
    if (pthread_create(&th->handle, NULL, rt_thread_tramp, th) != 0) {
        gc_lock(); gc_active_threads--; gc_unlock();
        rt_die_msg("failed to create thread");
    }
#endif
    return rt_box_thread(th);
}
static Ret rt_thread_join_ret(Val tv) {
    ThreadObj* th = rt_unbox_thread(tv);
    gc_lock();
    if (th->detached) { gc_unlock(); rt_die_msg("cannot join a detached thread"); }
    int need_wait = !th->joined;
    gc_unlock();
    if (need_wait) {
#ifdef _WIN32
        WaitForSingleObject(th->handle, INFINITE);
#else
        pthread_join(th->handle, NULL);
#endif
        gc_lock();
        th->joined = 1;
        gc_unlock();
    }
    gc_lock();
    Ret r = th->ret;
    gc_unlock();
    return r;
}
static Val rt_thread_join_first(Val tv) { Ret r = rt_thread_join_ret(tv); return rt_ret_first(&r); }
static Val rt_thread_detach(Val tv) {
    ThreadObj* th = rt_unbox_thread(tv);
    gc_lock();
    if (th->detached || th->joined) { gc_unlock(); return rt_nil(); }
    th->detached = 1;
#ifdef _WIN32
    if (th->handle) { CloseHandle(th->handle); th->handle = NULL; }
#else
    pthread_detach(th->handle);
#endif
    gc_unlock();
    return rt_nil();
}
static Val rt_thread_is_done(Val tv) {
    ThreadObj* th = rt_unbox_thread(tv);
    gc_lock();
    int d = th->done;
    gc_unlock();
    return rt_box_bool(d != 0);
}
static Val rt_thread_yield(void) {
#ifdef _WIN32
    SwitchToThread();
#else
    sched_yield();
#endif
    return rt_nil();
}
static Val rt_thread_sleep_ms(Val ms) {
    double d = rt_num_d(ms);
    if (!isfinite(d)) rt_die_msg("thread.sleep duration must be finite");
    if (d < 0) d = 0;
    if (d > 2147483647.0) d = 2147483647.0;
#ifdef _WIN32
    Sleep((DWORD)d);
#else
    usleep((useconds_t)(d * 1000.0));
#endif
    return rt_nil();
}
static Val rt_thread_id(void) {
    return rt_box_int(rt_current_tid());
}
static Val rt_thread_count(void) {
    gc_lock();
    int64_t n = gc_active_threads;
    gc_unlock();
    return rt_box_int(n);
}
static Val rt_thread_mutex_new(void) {
    RtMutex* m = (RtMutex*)gc_calloc(1, sizeof(RtMutex));
    rt_mu_init(m);
    return rt_box_mutex(m);
}
static Val rt_thread_lock(Val mv) { rt_mu_lock(rt_unbox_mutex(mv)); return rt_nil(); }
static Val rt_thread_unlock(Val mv) { rt_mu_unlock(rt_unbox_mutex(mv)); return rt_nil(); }
static Val rt_channel_new(Val capv) {
    if (capv.tag != T_NIL) rt_die_msg("thread.channel does not take arguments (channels are unbounded)");
    ChannelObj* ch = (ChannelObj*)gc_calloc(1, sizeof(ChannelObj));
    rt_mu_init(&ch->mu);
#ifdef _WIN32
    InitializeConditionVariable(&ch->cv);
#else
    pthread_cond_init(&ch->cv, NULL);
#endif
    ch->items = NULL;
    ch->cap = 0;
    ch->head = 0;
    ch->count = 0;
    ch->closed = false;
    return rt_box_channel(ch);
}
static void rt_channel_grow(ChannelObj* ch) {
    int64_t nc = ch->cap ? ch->cap * 2 : 8;
    Val* ni = (Val*)gc_calloc((size_t)nc, sizeof(Val));
    for (int64_t i = 0; i < ch->count; i++) ni[i] = ch->items[(ch->head + i) % ch->cap];
    ch->items = ni;
    ch->cap = nc;
    ch->head = 0;
}
static Val rt_channel_send(Val cv, Val v) {
    ChannelObj* ch = rt_unbox_channel(cv);
    rt_mu_lock(&ch->mu);
    if (ch->closed) { rt_mu_unlock(&ch->mu); rt_die_msg("channel is closed"); }
    if (ch->count == ch->cap) rt_channel_grow(ch);
    int64_t tail = (ch->head + ch->count) % ch->cap;
    ch->items[tail] = v;
    ch->count++;
    rt_cv_wake_all(ch);
    rt_mu_unlock(&ch->mu);
    return rt_nil();
}
static Val rt_channel_recv(Val cv) {
    ChannelObj* ch = rt_unbox_channel(cv);
    rt_mu_lock(&ch->mu);
    while (ch->count == 0 && !ch->closed) rt_cv_wait(ch);
    if (ch->count == 0) { rt_mu_unlock(&ch->mu); return rt_nil(); }
    Val v = ch->items[ch->head];
    ch->items[ch->head] = rt_nil();
    ch->head = (ch->head + 1) % ch->cap;
    ch->count--;
    if (ch->count == 0) ch->head = 0;
    rt_mu_unlock(&ch->mu);
    return v;
}
static Val rt_channel_try_recv(Val cv) {
    ChannelObj* ch = rt_unbox_channel(cv);
    rt_mu_lock(&ch->mu);
    if (ch->count == 0) { rt_mu_unlock(&ch->mu); return rt_nil(); }
    Val v = ch->items[ch->head];
    ch->items[ch->head] = rt_nil();
    ch->head = (ch->head + 1) % ch->cap;
    ch->count--;
    if (ch->count == 0) ch->head = 0;
    rt_mu_unlock(&ch->mu);
    return v;
}
static Val rt_channel_close(Val cv) {
    ChannelObj* ch = rt_unbox_channel(cv);
    rt_mu_lock(&ch->mu);
    ch->closed = true;
    rt_cv_wake_all(ch);
    rt_mu_unlock(&ch->mu);
    return rt_nil();
}
static Val rt_channel_is_closed(Val cv) {
    ChannelObj* ch = rt_unbox_channel(cv);
    rt_mu_lock(&ch->mu);
    bool c = ch->closed;
    rt_mu_unlock(&ch->mu);
    return rt_box_bool(c);
}
static Ret rt_thread_with_ret(Val mv, Val fn, int argc, Val* argv) {
    if (fn.tag != T_FUNC || !fn.u.fn) rt_die_msg("thread.with expects a function");
    RtMutex* m = rt_unbox_mutex(mv);
    rt_mu_lock(m);
    RtProtectFrame pf;
    pf.prev = rt_protect_top;
    pf.dbg_top = rt_dbg_top;
    pf.mret_depth = rt_mret_depth;
    pf.defer_mark = rt_defer_top;
    pf.call_depth = rt_call_depth;
    pf.trace = rt_nil();
    pf.err = rt_nil();
    rt_protect_top = &pf;
    if (setjmp(pf.jb) == 0) {
        Ret r = rt_call_multi(fn, argc, argv);
        rt_protect_top = pf.prev;
        rt_dbg_top = pf.dbg_top;
        rt_mret_depth = pf.mret_depth;
        rt_call_depth = pf.call_depth;
        rt_mu_unlock(m);
        return r;
    }
    rt_protect_top = pf.prev;
    rt_dbg_top = pf.dbg_top;
    rt_mret_depth = pf.mret_depth;
    rt_call_depth = pf.call_depth;
    rt_tail_state.pending = 0;
    rt_mu_unlock(m);
    rt_throw_val(pf.err);
    Ret r = rt_ret_empty();
    return r;
}
static Val rt_thread_with(Val mv, Val fn, int argc, Val* argv) {
    Ret r = rt_thread_with_ret(mv, fn, argc, argv);
    return rt_ret_first(&r);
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
    case T_BUFFER: return (int64_t)(intptr_t)(v.u.p ? ((Buf*)v.u.p)->data : NULL);
    default: return 0;
    }
}
typedef int64_t (*rt_ffi_fn8)(int64_t, int64_t, int64_t, int64_t, int64_t, int64_t, int64_t, int64_t);
static Val rt_ffi_call_i(Val fn, int argc, Val* argv) {
    if (fn.tag != T_PTR || !fn.u.p) rt_die_msg("ffi.call_i expects a function pointer");
    int64_t a[8] = {0,0,0,0,0,0,0,0};
    for (int i = 0; i < argc && i < 8; i++) a[i] = rt_ffi_arg(argv[i]);
    if (argc > 8) rt_die_msg("ffi.call_i supports at most 8 arguments");
    rt_ffi_fn8 f = (rt_ffi_fn8)fn.u.p;
    return rt_box_int(f(a[0], a[1], a[2], a[3], a[4], a[5], a[6], a[7]));
}
typedef double (*rt_ffi_d6)(double, double, double, double, double, double);
static Val rt_ffi_call_d(Val fn, int argc, Val* argv) {
    if (fn.tag != T_PTR || !fn.u.p) rt_die_msg("ffi.call_d expects a function pointer");
    double a[6] = {0,0,0,0,0,0};
    for (int i = 0; i < argc && i < 6; i++) a[i] = rt_num_d(argv[i]);
    if (argc > 6) rt_die_msg("ffi.call_d supports at most 6 arguments");
    rt_ffi_d6 f = (rt_ffi_d6)fn.u.p;
    return rt_box_float(f(a[0], a[1], a[2], a[3], a[4], a[5]));
}
static int64_t rt_ffi_ptr_i64(Val v) {
    switch (v.tag) {
    case T_PTR: return (int64_t)(intptr_t)v.u.p;
    case T_INT: return v.u.i;
    case T_STR: return (int64_t)(intptr_t)(v.u.s ? v.u.s->data : NULL);
    case T_BUFFER: return (int64_t)(intptr_t)(v.u.p ? ((Buf*)v.u.p)->data : NULL);
    case T_FILE: case T_LIB: return (int64_t)(intptr_t)(v.u.p ? *(void**)v.u.p : NULL);
    default: return rt_ffi_arg(v);
    }
}
static Val rt_ffi_ptr_add(Val p, Val offv) {
    int64_t off = rt_buf_i64(offv, "ffi.ptr_add offset must be an integer");
    return rt_box_ptr((void*)(intptr_t)(rt_ffi_ptr_i64(p) + off));
}
static Val rt_ffi_ptr_diff(Val a, Val b) { return rt_box_int(rt_ffi_ptr_i64(a) - rt_ffi_ptr_i64(b)); }
static Val rt_ffi_alloc(Val sizev) {
    int64_t n = rt_buf_i64(sizev, "ffi.alloc size must be an integer");
    if (n < 0) rt_die_msg("ffi.alloc size must be non-negative");
    return rt_box_ptr(gc_alloc((size_t)n));
}
static Val rt_ffi_free(Val p) { (void)p; return rt_nil(); }
static Val rt_ffi_errno_get(void) { return rt_box_int((int64_t)errno); }
static Val rt_ffi_read(Val pv, Val offv, int kind) {
    int64_t base = rt_ffi_ptr_i64(pv);
    int64_t off = (offv.tag == T_NIL) ? 0 : rt_buf_i64(offv, "ffi offset must be an integer");
    int w = rt_buf_width(kind);
    unsigned char* p = (unsigned char*)(intptr_t)(base + off);
    if (!p) rt_die_msg("ffi.read from NULL pointer");
    uint64_t u = rt_buf_read_le(p, w);
    if (kind == 8) { uint32_t x = (uint32_t)u; float f; memcpy(&f, &x, 4); return rt_box_float((double)f); }
    if (kind == 9) { double d; memcpy(&d, &u, 8); return rt_box_float(d); }
    if (kind == 1 || kind == 3 || kind == 5 || kind == 6) {
        if (w < 8 && (u & ((uint64_t)1 << (w * 8 - 1)))) u |= ~(uint64_t)0 << (w * 8);
        return rt_box_int((int64_t)u);
    }
    return rt_box_int((int64_t)u);
}
static Val rt_ffi_write(Val pv, Val val, Val offv, int kind) {
    int64_t base = rt_ffi_ptr_i64(pv);
    int64_t off = (offv.tag == T_NIL) ? 0 : rt_buf_i64(offv, "ffi offset must be an integer");
    int w = rt_buf_width(kind);
    unsigned char* p = (unsigned char*)(intptr_t)(base + off);
    if (!p) rt_die_msg("ffi.write to NULL pointer");
    if (kind == 8) {
        double d = (val.tag == T_INT) ? (double)val.u.i : (val.tag == T_FLOAT ? val.u.f : (rt_die_msg("ffi.write value must be a number"), 0.0));
        float f = (float)d; uint32_t x; memcpy(&x, &f, 4); rt_buf_write_le(p, 4, x); return rt_nil();
    }
    if (kind == 9) {
        double d = (val.tag == T_INT) ? (double)val.u.i : (val.tag == T_FLOAT ? val.u.f : (rt_die_msg("ffi.write value must be a number"), 0.0));
        uint64_t x; memcpy(&x, &d, 8); rt_buf_write_le(p, 8, x); return rt_nil();
    }
    int64_t x = rt_buf_i64(val, "ffi.write value must be an integer");
    rt_buf_write_le(p, w, (uint64_t)x);
    return rt_nil();
}
static Val rt_ffi_cstr_val(const char* p) {
    if (!p) return rt_nil();
    return rt_box_str(rt_str_lit(p, (int64_t)strlen(p)));
}
static Val rt_ffi_string(Val pv, Val lenv) {
    int64_t base = rt_ffi_ptr_i64(pv);
    const char* p = (const char*)(intptr_t)base;
    if (!p) return rt_nil();
    int64_t n;
    if (lenv.tag == T_NIL) n = (int64_t)strlen(p);
    else {
        n = rt_buf_i64(lenv, "ffi.string length must be an integer");
        if (n < 0) rt_die_msg("ffi.string length must be non-negative");
        int64_t l = 0; while (l < n && p[l]) l++; n = l;
    }
    return rt_box_str(rt_str_lit(p, n));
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
static void rt_q_append_quoted(char** out, size_t* len, size_t* cap, Str* s) {
    char q = '"'; rt_sb_append(out, len, cap, &q, 1);
    for (int64_t k = 0; k < s->len; k++) {
        unsigned char b = s->data[k];
        const char* esc = NULL; size_t elen = 0;
        switch (b) {
        case '"': esc = "\\\""; elen = 2; break;
        case '\\': esc = "\\\\"; elen = 2; break;
        case '\n': esc = "\\n"; elen = 2; break;
        case '\r': esc = "\\r"; elen = 2; break;
        case '\t': esc = "\\t"; elen = 2; break;
        case 7: esc = "\\a"; elen = 2; break;
        case 8: esc = "\\b"; elen = 2; break;
        case 11: esc = "\\v"; elen = 2; break;
        case 12: esc = "\\f"; elen = 2; break;
        default: break;
        }
        if (esc) { rt_sb_append(out, len, cap, esc, elen); continue; }
        if (b < 32 || b >= 127) {
            char e[5]; snprintf(e, sizeof e, "\\x%02x", (unsigned)b);
            rt_sb_append(out, len, cap, e, 4);
        } else {
            char ch = (char)b; rt_sb_append(out, len, cap, &ch, 1);
        }
    }
    rt_sb_append(out, len, cap, &q, 1);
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
            if (v.tag == T_NIL) {
                rt_sb_append(&out, &len, &cap, "nil", 3);
            } else if (v.tag == T_BOOL) {
                if (v.u.b) rt_sb_append(&out, &len, &cap, "true", 4);
                else rt_sb_append(&out, &len, &cap, "false", 5);
            } else if (v.tag == T_INT) {
                char nb[32]; int nl = snprintf(nb, sizeof nb, "%lld", (long long)v.u.i);
                if (nl < 0) rt_die_msg("format error");
                rt_sb_append(&out, &len, &cap, nb, (size_t)nl);
            } else if (v.tag == T_FLOAT) {
                double d = v.u.f;
                if (isnan(d)) rt_sb_append(&out, &len, &cap, "(0/0)", 5);
                else if (isinf(d)) {
                    if (d < 0) rt_sb_append(&out, &len, &cap, "(-1e999)", 8);
                    else rt_sb_append(&out, &len, &cap, "1e999", 5);
                } else {
                    char nb[64]; int nl = snprintf(nb, sizeof nb, "%.17g", d);
                    if (nl < 0) rt_die_msg("format error");
                    rt_sb_append(&out, &len, &cap, nb, (size_t)nl);
                    if (!strpbrk(nb, ".eE")) rt_sb_append(&out, &len, &cap, ".0", 2);
                }
            } else if (v.tag == T_STR && v.u.s) {
                rt_q_append_quoted(&out, &len, &cap, v.u.s);
            } else if (v.tag == T_FILE || v.tag == T_LIB) {
                if (rt_is_closed_handle(v)) rt_sb_append(&out, &len, &cap, "nil", 3);
                else rt_die_msg("string.format %q: value has no literal form");
            } else {
                rt_die_msg("string.format %q: value has no literal form");
            }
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
            if (iv < 0 || iv > 255) rt_die_msg("value out of range");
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
/* ---------------- math / raw / debug helpers ---------------- */
static Val rt_math_clamp(Val x, Val lo, Val hi) {
    if (x.tag == T_INT && lo.tag == T_INT && hi.tag == T_INT) {
        int64_t v = x.u.i;
        if (v < lo.u.i) v = lo.u.i;
        if (v > hi.u.i) v = hi.u.i;
        return rt_box_int(v);
    }
    double v = rt_num_d(x), a = rt_num_d(lo), b = rt_num_d(hi);
    if (v < a) v = a;
    if (v > b) v = b;
    return rt_box_float(v);
}
static Val rt_math_lerp(Val a, Val b, Val t) {
    double x = rt_num_d(a), y = rt_num_d(b), u = rt_num_d(t);
    return rt_box_float(x + (y - x) * u);
}
static Val rt_minmax_checked(Val a, Val b, bool want_min, const char* what) {
    if ((a.tag != T_INT && a.tag != T_FLOAT) || (b.tag != T_INT && b.tag != T_FLOAT)) rt_die_msg(what);
    int c = rt_cmp_num(a, b);
    if (c == 2) return a;
    if (want_min) return c <= 0 ? a : b;
    return c >= 0 ? a : b;
}
static Val rt_table_method_builtin(const char* name, int argc, Val* argv) {
    if (argc < 1 || argv[0].tag != T_TABLE || !argv[0].u.t) rt_die_msg("expected table");
    Tbl* t = argv[0].u.t;
    if (!strcmp(name, "insert")) {
        if (argc == 2) { rt_tbl_insert(t, argv[1]); return rt_nil(); }
        if (argc == 3) {
            int64_t pos = rt_buf_i64(argv[1], "table.insert position must be an integer");
            rt_tbl_insert_at(t, argv[2], pos);
            return rt_nil();
        }
        rt_die_msg("table.insert expects 2..3 arguments"); return rt_nil();
    }
    if (!strcmp(name, "remove")) {
        if (argc == 1) return rt_tbl_remove(t);
        if (argc == 2) {
            int64_t pos = rt_buf_i64(argv[1], "table.remove position must be an integer");
            return rt_tbl_remove_at(t, pos);
        }
        rt_die_msg("table.remove expects 1..2 arguments"); return rt_nil();
    }
    if (!strcmp(name, "concat")) {
        if (argc > 2) { rt_die_msg("table.concat expects 1..2 arguments"); return rt_nil(); }
        Str* sep = NULL;
        if (argc == 1 || argv[1].tag == T_NIL) sep = rt_str_lit("", 0);
        else sep = rt_unbox_s(argv[1]);
        return rt_box_str(rt_tbl_concat(t, sep));
    }
    if (!strcmp(name, "clear")) {
        if (argc != 1) { rt_die_msg("table.clear expects 1 argument"); return rt_nil(); }
        rt_tbl_clear(t); return rt_nil();
    }
    if (!strcmp(name, "sort")) {
        if (argc > 2) { rt_die_msg("table.sort expects 1..2 arguments"); return rt_nil(); }
        Val comp = argc == 2 ? argv[1] : rt_nil();
        rt_tbl_sort(t, comp); return rt_nil();
    }
    if (!strcmp(name, "pack")) return rt_box_table(rt_tbl_pack(argc, argv));
    if (!strcmp(name, "clone")) {
        if (argc != 1) { rt_die_msg("table.clone expects 1 argument"); return rt_nil(); }
        return rt_box_table(rt_tbl_clone(t));
    }
    if (!strcmp(name, "contains")) {
        if (argc != 2) { rt_die_msg("table.contains expects 2 arguments"); return rt_nil(); }
        return rt_box_bool(rt_tbl_contains(t, argv[1]));
    }
    if (!strcmp(name, "index_of")) {
        if (argc != 2) { rt_die_msg("table.index_of expects 2 arguments"); return rt_nil(); }
        return rt_tbl_index_of(t, argv[1]);
    }
    if (!strcmp(name, "reverse")) {
        if (argc != 1) { rt_die_msg("table.reverse expects 1 argument"); return rt_nil(); }
        rt_tbl_reverse(t); return rt_nil();
    }
    if (!strcmp(name, "slice")) {
        if (argc > 3) { rt_die_msg("table.slice expects 1..3 arguments"); return rt_nil(); }
        Val iv = argc > 1 ? argv[1] : rt_nil();
        Val jv = argc > 2 ? argv[2] : rt_nil();
        return rt_box_table(rt_tbl_slice(t, iv, jv));
    }
    if (!strcmp(name, "keys")) {
        if (argc != 1) { rt_die_msg("table.keys expects 1 argument"); return rt_nil(); }
        return rt_box_table(rt_tbl_keys(t));
    }
    if (!strcmp(name, "values")) {
        if (argc != 1) { rt_die_msg("table.values expects 1 argument"); return rt_nil(); }
        return rt_box_table(rt_tbl_values(t));
    }
    if (!strcmp(name, "map") || !strcmp(name, "filter")) {
        if (argc != 2) { rt_die_msg("table.map/filter expects 2 arguments"); return rt_nil(); }
        Tbl* out = (!strcmp(name, "map")) ? rt_tbl_map(t, argv[1]) : rt_tbl_filter(t, argv[1]);
        return rt_box_table(out);
    }
    if (!strcmp(name, "reduce")) {
        if (argc < 2 || argc > 3) { rt_die_msg("table.reduce expects 2..3 arguments"); return rt_nil(); }
        Val init = argc == 3 ? argv[2] : rt_nil();
        return rt_tbl_reduce(t, argv[1], init);
    }
    rt_die_msg("unknown table method"); return rt_nil();
}
static Val rt_method_lookup(Val recv, const char* name) {
    if (rt_is_closed_handle(recv)) recv = rt_nil();
    if (recv.tag == T_TABLE && recv.u.t) {
        Val fld = rt_tbl_get(recv.u.t, rt_box_str(rt_str_lit(name, (int64_t)strlen(name))));
        if (rt_is_closed_handle(fld)) return rt_nil();
        return fld;
    }
    return rt_nil();
}
static Ret rt_table_method_dispatch(Val fld, const char* name, int argc, Val* argv) {
    if (argc < 1) rt_die_msg("missing method receiver");
    Val recv = argv[0];
    if (rt_is_closed_handle(recv)) recv = rt_nil();
    if (recv.tag == T_TABLE && recv.u.t) {
        if (rt_is_closed_handle(fld)) fld = rt_nil();
        if (fld.tag == T_FUNC && fld.u.fn) return rt_call_multi(fld, argc, argv);
        if (fld.tag != T_NIL) rt_die_msg("attempt to call non-function");
        return rt_ret1(rt_table_method_builtin(name, argc, argv));
    }
    if (recv.tag == T_STR && recv.u.s) {
        if (!strcmp(name, "reverse")) {
            if (argc != 1) rt_die_msg("string.reverse expects 1 argument");
            return rt_ret1(rt_box_str(rt_str_reverse(recv.u.s)));
        }
        if (!strcmp(name, "contains")) {
            if (argc != 2) rt_die_msg("string.contains expects 2 arguments");
            return rt_ret1(rt_box_bool(rt_str_contains(recv.u.s, rt_unbox_s(argv[1]))));
        }
    }
    rt_die_msg("expected table"); return rt_ret1(rt_nil());
}
static Val rt_tbl_get_raw(Tbl* t, Val k);
static Ret rt_pat_match_ret(Str* s, Str* pat, int64_t init1);
static Val rt_pat_gmatch(Str* s, Str* pat, int64_t init1);
static Val rt_pat_matches(Str* s, Str* pat, int64_t init1);
static Ret rt_pat_gsub_ret(Str* src, Str* pat, Val repl, int64_t maxn, int hasMax);
static Ret rt_dyn_string_method(Val recv, const char* name, int argc, Val* argv) {
    if (rt_is_closed_handle(recv)) recv = rt_nil();
    if (recv.tag == T_TABLE && recv.u.t) {
        Val fld = rt_tbl_get(recv.u.t, rt_box_str(rt_str_lit(name, (int64_t)strlen(name))));
        if (rt_is_closed_handle(fld)) fld = rt_nil();
        if (fld.tag == T_FUNC && fld.u.fn) return rt_call_multi(fld, argc, argv);
        if (fld.tag != T_NIL) rt_die_msg("attempt to call non-function");
        if (!strcmp(name, "len")) return rt_ret1(rt_box_int(rt_len_tbl(recv.u.t)));
        rt_die_msg("expected string"); return rt_ret1(rt_nil());
    }
    if (recv.tag != T_STR || !recv.u.s) rt_die_msg("expected string");
    Str* s = recv.u.s;
    int n = argc - 1;
    if (!strcmp(name, "len")) {
        if (n != 0) rt_die_msg("string.len expects 1 argument");
        return rt_ret1(rt_box_int(s->len));
    }
    if (!strcmp(name, "sub")) {
        if (n < 1 || n > 2) rt_die_msg("string.sub expects 2..3 arguments");
        int64_t i = rt_unbox_i(argv[1]);
        int64_t j = n == 2 ? rt_unbox_i(argv[2]) : s->len;
        return rt_ret1(rt_box_str(rt_str_sub(s, i, j)));
    }
    if (!strcmp(name, "upper")) {
        if (n != 0) rt_die_msg("string.upper expects 1 argument");
        return rt_ret1(rt_box_str(rt_str_upper(s)));
    }
    if (!strcmp(name, "lower")) {
        if (n != 0) rt_die_msg("string.lower expects 1 argument");
        return rt_ret1(rt_box_str(rt_str_lower(s)));
    }
    if (!strcmp(name, "reverse")) {
        if (n != 0) rt_die_msg("string.reverse expects 1 argument");
        return rt_ret1(rt_box_str(rt_str_reverse(s)));
    }
    if (!strcmp(name, "rep")) {
        if (n != 1) rt_die_msg("string.rep expects 2 arguments");
        return rt_ret1(rt_box_str(rt_str_rep(s, rt_unbox_i(argv[1]))));
    }
    if (!strcmp(name, "byte")) {
        if (n > 1) rt_die_msg("string.byte expects 1..2 arguments");
        int64_t i = n == 1 ? rt_unbox_i(argv[1]) : 1;
        return rt_ret1(rt_box_int(rt_str_byte(s, i)));
    }
    if (!strcmp(name, "find")) {
        if (n != 1) rt_die_msg("string.find expects 2 arguments");
        return rt_ret1(rt_box_int(rt_str_find(s, rt_unbox_s(argv[1]))));
    }
    if (!strcmp(name, "format")) {
        return rt_ret1(rt_box_str(rt_str_format(s, n, argv + 1)));
    }
    if (!strcmp(name, "split")) {
        if (n != 1) rt_die_msg("string.split expects 2 arguments");
        return rt_ret1((Val){.tag = T_TABLE, .u.t = rt_str_split(s, rt_unbox_s(argv[1]))});
    }
    if (!strcmp(name, "trim")) {
        if (n > 1) rt_die_msg("string.trim expects 1..2 arguments");
        if (n == 0) return rt_ret1(rt_box_str(rt_str_trim(s, NULL)));
        return rt_ret1(rt_box_str(rt_str_trim_opt(s, argv[1])));
    }
    if (!strcmp(name, "starts_with")) {
        if (n != 1) rt_die_msg("string.starts_with expects 2 arguments");
        return rt_ret1(rt_box_bool(rt_str_starts(s, rt_unbox_s(argv[1]))));
    }
    if (!strcmp(name, "ends_with")) {
        if (n != 1) rt_die_msg("string.ends_with expects 2 arguments");
        return rt_ret1(rt_box_bool(rt_str_ends(s, rt_unbox_s(argv[1]))));
    }
    if (!strcmp(name, "contains")) {
        if (n != 1) rt_die_msg("string.contains expects 2 arguments");
        return rt_ret1(rt_box_bool(rt_str_contains(s, rt_unbox_s(argv[1]))));
    }
    if (!strcmp(name, "replace")) {
        if (n != 2) rt_die_msg("string.replace expects 3 arguments");
        return rt_ret1(rt_box_str(rt_str_replace(s, rt_unbox_s(argv[1]), rt_unbox_s(argv[2]))));
    }
    if (!strcmp(name, "pad_left") || !strcmp(name, "pad_right")) {
        if (n < 1 || n > 2) rt_die_msg("string.pad_left expects 2..3 arguments");
        int64_t width = rt_unbox_i(argv[1]);
        Str* pad = n == 2 ? rt_unbox_s(argv[2]) : rt_str_lit("", 0);
        int left = !strcmp(name, "pad_left");
        return rt_ret1(rt_box_str(rt_str_pad(s, width, pad, left != 0)));
    }
    if (!strcmp(name, "hex")) {
        if (n != 0) rt_die_msg("string.hex expects 1 argument");
        return rt_ret1(rt_box_str(rt_str_hex(s)));
    }
    if (!strcmp(name, "unhex")) {
        if (n != 0) rt_die_msg("string.unhex expects 1 argument");
        return rt_ret1(rt_str_unhex(s));
    }
    if (!strcmp(name, "match")) {
        if (n < 1 || n > 2) rt_die_msg("string.match expects 2..3 arguments");
        Str* pat = rt_unbox_s(argv[1]);
        int64_t init = n == 2 ? rt_unbox_i(argv[2]) : 1;
        return rt_pat_match_ret(s, pat, init);
    }
    if (!strcmp(name, "gmatch")) {
        if (n < 1 || n > 2) rt_die_msg("string.gmatch expects 2..3 arguments");
        Str* pat = rt_unbox_s(argv[1]);
        int64_t init = n == 2 ? rt_unbox_i(argv[2]) : 1;
        return rt_ret1(rt_pat_gmatch(s, pat, init));
    }
    if (!strcmp(name, "matches")) {
        if (n < 1 || n > 2) rt_die_msg("string.matches expects 2..3 arguments");
        Str* pat = rt_unbox_s(argv[1]);
        int64_t init = n == 2 ? rt_unbox_i(argv[2]) : 1;
        return rt_ret1(rt_pat_matches(s, pat, init));
    }
    if (!strcmp(name, "gsub")) {
        if (n < 2 || n > 3) rt_die_msg("string.gsub expects 3..4 arguments");
        Str* pat = rt_unbox_s(argv[1]);
        int64_t maxn = n == 3 ? rt_unbox_i(argv[3]) : INT64_MAX;
        return rt_pat_gsub_ret(s, pat, argv[2], maxn, 1);
    }
    rt_die_msg("unknown string method"); return rt_ret1(rt_nil());
}
static Val rt_tbl_get_raw(Tbl* t, Val k) {
    if (rt_is_closed_handle(k)) k = rt_nil();
    k = rt_norm_key(k);
    if (k.tag == T_INT) {
        int64_t iv = k.u.i;
        if (iv >= 1 && iv <= t->arrlen) return rt_tbl_arr_get(t, iv - 1);
        if (!t->hcap) return rt_nil();
        uint64_t h = (uint64_t)iv * 11400714819323198485ull;
        int64_t mask = t->hcap - 1, idx = (int64_t)(h & (uint64_t)mask);
        for (int64_t c = 0; c < t->hcap; c++) {
            Entry* e = &t->hash[idx];
            if (e->key.tag == T_NIL) break;
            if (e->key.tag == T_INT && e->key.u.i == iv) return e->val;
            idx = (idx + 1) & mask;
        }
        return rt_nil();
    }
    if (k.tag == T_NIL || !t->hcap) return rt_nil();
    uint64_t h = rt_key_hash(k);
    int64_t idx = (int64_t)(h & (uint64_t)(t->hcap - 1));
    for (int64_t c = 0; c < t->hcap; c++) {
        if (t->hash[idx].key.tag == T_NIL) return rt_nil();
        if (rt_key_eq(t->hash[idx].key, k)) return t->hash[idx].val;
        idx = (idx + 1) & (t->hcap - 1);
    }
    return rt_nil();
}
/* ---------------- metatables, weak tables, interfaces ---------------- */
static Val rt_setmetatable(Val tv, Val mtv) {
    if (tv.tag != T_TABLE || !tv.u.t) rt_die_msg("setmetatable expects a table");
    if (mtv.tag != T_NIL && (mtv.tag != T_TABLE || !mtv.u.t)) rt_die_msg("setmetatable metatable must be a table or nil");
    if (tv.u.t->meta) {
        Val prot = rt_tbl_own_cstr(tv.u.t->meta, "__metatable");
        if (prot.tag != T_NIL) rt_die_msg("cannot change a protected metatable");
    }
    tv.u.t->meta = mtv.tag == T_TABLE ? mtv.u.t : NULL;
    return tv;
}
static Val rt_getmetatable(Val tv) {
    if (tv.tag != T_TABLE || !tv.u.t || !tv.u.t->meta) return rt_nil();
    Val prot = rt_tbl_own_cstr(tv.u.t->meta, "__metatable");
    if (prot.tag != T_NIL) return prot;
    return rt_box_table(tv.u.t->meta);
}
static int rt_weak_mode_id(Str* s) {
    if (!s) rt_die_msg("table.weak: invalid mode");
    if ((s->len == 1 && s->data[0] == 'k') || (s->len == 4 && memcmp(s->data, "keys", 4) == 0)) return 1;
    if ((s->len == 1 && s->data[0] == 'v') || (s->len == 6 && memcmp(s->data, "values", 6) == 0)) return 2;
    if ((s->len == 2 && memcmp(s->data, "kv", 2) == 0) || (s->len == 4 && memcmp(s->data, "both", 4) == 0)) return 3;
    if ((s->len == 1 && s->data[0] == 'e') || (s->len == 9 && memcmp(s->data, "ephemeron", 9) == 0)) return 4;
    rt_die_msg("table.weak: unknown mode (expected 'k', 'v', 'kv' or 'ephemeron')");
    return 0;
}
static Val rt_tbl_weak(Val tv, Val mv) {
    if (tv.tag != T_TABLE || !tv.u.t) rt_die_msg("table.weak expects a table");
    int mode = rt_weak_mode_id(rt_unbox_s(mv));
    Tbl* t = tv.u.t;
    t->weakmode = mode;
    if (!t->weak_registered) {
        /* Guard against a stale registry entry for a reused slot: never link
         * a table that is already reachable from gc_weak_list. */
        int present = 0;
        for (Tbl* w = gc_weak_list; w; w = w->weak_next) {
            if (w == t) { present = 1; break; }
        }
        if (!present) {
            t->weak_next = gc_weak_list;
            gc_weak_list = t;
        } else {
            t->weak_next = NULL;
        }
        t->weak_registered = 1;
    }
    return tv;
}
static Val rt_tbl_weakmode(Val tv) {
    if (tv.tag != T_TABLE || !tv.u.t) return rt_nil();
    switch (tv.u.t->weakmode) {
    case 1: return rt_box_str(rt_str_lit("k", 1));
    case 2: return rt_box_str(rt_str_lit("v", 1));
    case 3: return rt_box_str(rt_str_lit("kv", 2));
    case 4: return rt_box_str(rt_str_lit("ephemeron", 9));
    }
    return rt_nil();
}
static int rt_tbl_is_iface(Tbl* t) {
    if (!t) return 0;
    Val f = rt_tbl_own_cstr(t, "__interface");
    return f.tag == T_BOOL && f.u.b;
}
static Val rt_iface_check(Val a, Val b) {
    Tbl* iface = NULL;
    Val obj = rt_nil();
    if (a.tag == T_TABLE && a.u.t && rt_tbl_is_iface(a.u.t)) { iface = a.u.t; obj = b; }
    else if (b.tag == T_TABLE && b.u.t && rt_tbl_is_iface(b.u.t)) { iface = b.u.t; obj = a; }
    else rt_die_msg("implements expects an interface table and a value");
    if (obj.tag != T_TABLE || !obj.u.t) return rt_box_bool(false);
    Val methods = rt_tbl_get(iface, rt_box_str(rt_str_lit("methods", 7)));
    if (methods.tag != T_TABLE || !methods.u.t) return rt_box_bool(false);
    Tbl* mt = methods.u.t;
    for (int64_t i = 0; i < mt->arrlen; i++) {
        Val key = rt_tbl_arr_get(mt, i);
        if (key.tag != T_STR) continue;
        if (rt_tbl_get(obj.u.t, key).tag == T_NIL) return rt_box_bool(false);
    }
    return rt_box_bool(true);
}
static Str* rt_tb_join(Val msg, int has_msg, Str* tr) {
    if (!has_msg) return tr;
    Str* ms = rt_tostr(msg);
    Str* out = rt_str_new(ms->len + 1 + tr->len);
    if (ms->len) memcpy(out->data, ms->data, (size_t)ms->len);
    out->data[ms->len] = '\n';
    if (tr->len) memcpy(out->data + ms->len + 1, tr->data, (size_t)tr->len);
    out->data[out->len] = 0;
    return out;
}
static Str* rt_debug_traceback_str(Val msg, int has_msg) {
    if (rt_handler_active && rt_handler_trace.tag == T_STR && rt_handler_trace.u.s) {
        return rt_tb_join(msg, has_msg, rt_handler_trace.u.s);
    }
    if (has_msg && msg.tag == T_STR && rt_last_trace.tag == T_STR && rt_last_trace.u.s &&
        rt_last_err.tag == T_STR && rt_last_err.u.s && rt_str_eq(msg.u.s, rt_last_err.u.s)) {
        return rt_tb_join(msg, has_msg, rt_last_trace.u.s);
    }
    Str* cur = rt_snapshot_trace();
    return rt_tb_join(msg, has_msg, cur);
}
static Val rt_debug_getinfo(Val levelv) {
    int64_t level = 1;
    if (levelv.tag == T_INT) level = levelv.u.i;
    else if (levelv.tag == T_FLOAT) level = rt_double_to_int_checked(levelv.u.f, "debug.getinfo level must be an integer");
    if (level < 1) level = 1;
    DbgFrame* f = rt_dbg_top;
    for (int64_t i = 1; f && i < level; i++) f = f->prev;
    if (!f) return rt_nil();
    Tbl* t = rt_tbl_new();
    const char* nm = f->fn ? f->fn : "?";
    const char* fl = f->file ? f->file : "?";
    rt_tbl_set(t, rt_box_str(rt_str_lit("name", 4)), rt_box_str(rt_str_lit(nm, (int64_t)strlen(nm))));
    rt_tbl_set(t, rt_box_str(rt_str_lit("file", 4)), rt_box_str(rt_str_lit(fl, (int64_t)strlen(fl))));
    rt_tbl_set(t, rt_box_str(rt_str_lit("line", 4)), rt_box_int(f->line));
    rt_tbl_set(t, rt_box_str(rt_str_lit("level", 5)), rt_box_int(level));
    return rt_box_table(t);
}
`

// ffiGenericC is generated once and appended to the runtime: it implements
// ffi.call(fn, signature, ...) with mixed integer/pointer/double arguments.
var ffiGenericC = buildFFIGenericC()

func buildFFIGenericC() string {
	var sb strings.Builder
	sb.WriteString(`
static Val rt_ffi_call_generic(Val fn, Val sigv, int argc, Val* argv) {
    if (fn.tag != T_PTR || !fn.u.p) rt_die_msg("ffi.call expects a function pointer");
    Str* sig = rt_unbox_s(sigv);
    if (sig->len < 1) rt_die_msg("ffi.call signature must start with a return type");
    char ret = (char)sig->data[0];
    int n = (int)sig->len - 1;
    if (argc != n) rt_die_msg("ffi.call argument count does not match signature");
    if (n > 8) rt_die_msg("ffi.call supports at most 4 mixed arguments (8 integer or 6 double)");
    unsigned mask = 0;
    for (int i = 0; i < n; i++) {
        char c = (char)sig->data[i + 1];
        if (c == 'd') mask |= 1u << i;
        else if (c != 'i' && c != 'p' && c != 's' && c != 'u') rt_die_msg("ffi.call signature types are i, p, s, u (integer) and d (double)");
    }
    if (ret != 'i' && ret != 'p' && ret != 's' && ret != 'd' && ret != 'v' && ret != 'u') rt_die_msg("ffi.call return type must be i, p, s, d, u or v");
    if (n > 4) {
        if (mask == 0 && n <= 8) {
            int64_t a[8] = {0};
            for (int i = 0; i < n; i++) a[i] = rt_ffi_arg(argv[i]);
            if (ret == 'd') {
                typedef double (*F)(int64_t,int64_t,int64_t,int64_t,int64_t,int64_t,int64_t,int64_t);
                double r = ((F)fn.u.p)(a[0],a[1],a[2],a[3],a[4],a[5],a[6],a[7]);
                return rt_box_float(r);
            }
            typedef int64_t (*F)(int64_t,int64_t,int64_t,int64_t,int64_t,int64_t,int64_t,int64_t);
            int64_t r = ((F)fn.u.p)(a[0],a[1],a[2],a[3],a[4],a[5],a[6],a[7]);
            if (ret == 'v') return rt_nil();
            if (ret == 'p') return rt_box_ptr((void*)(intptr_t)r);
            if (ret == 's') return rt_ffi_cstr_val((const char*)(intptr_t)r);
            return rt_box_int(r);
        }
        if (n <= 6 && mask == ((1u << n) - 1u)) {
            double a[6] = {0};
            for (int i = 0; i < n; i++) a[i] = rt_num_d(argv[i]);
            if (ret == 'd' || ret == 'v') {
                typedef double (*F)(double,double,double,double,double,double);
                double r = ((F)fn.u.p)(a[0],a[1],a[2],a[3],a[4],a[5]);
                if (ret == 'v') return rt_nil();
                return rt_box_float(r);
            }
            typedef int64_t (*F)(double,double,double,double,double,double);
            int64_t r = ((F)fn.u.p)(a[0],a[1],a[2],a[3],a[4],a[5]);
            if (ret == 'p') return rt_box_ptr((void*)(intptr_t)r);
            if (ret == 's') return rt_ffi_cstr_val((const char*)(intptr_t)r);
            return rt_box_int(r);
        }
        rt_die_msg("ffi.call supports at most 4 mixed arguments (8 integer or 6 double)");
        return rt_nil();
    }
    if (ret == 'd') {
        switch ((n << 4) | mask) {
`)
	for n := 0; n <= 4; n++ {
		for mask := 0; mask < (1 << n); mask++ {
			var types, args []string
			for i := 0; i < n; i++ {
				if mask&(1<<i) != 0 {
					types = append(types, "double")
					args = append(args, fmt.Sprintf("rt_num_d(argv[%d])", i))
				} else {
					types = append(types, "int64_t")
					args = append(args, fmt.Sprintf("rt_ffi_arg(argv[%d])", i))
				}
			}
			fmt.Fprintf(&sb, "        case %d: { typedef double (*F)(%s); double r = ((F)fn.u.p)(%s); return rt_box_float(r); }\n",
				(n<<4)|mask, strings.Join(types, ","), strings.Join(args, ","))
		}
	}
	sb.WriteString("        }\n    } else {\n        switch ((n << 4) | mask) {\n")
	for n := 0; n <= 4; n++ {
		for mask := 0; mask < (1 << n); mask++ {
			var types, args []string
			for i := 0; i < n; i++ {
				if mask&(1<<i) != 0 {
					types = append(types, "double")
					args = append(args, fmt.Sprintf("rt_num_d(argv[%d])", i))
				} else {
					types = append(types, "int64_t")
					args = append(args, fmt.Sprintf("rt_ffi_arg(argv[%d])", i))
				}
			}
			fmt.Fprintf(&sb, "        case %d: { typedef int64_t (*F)(%s); int64_t r = ((F)fn.u.p)(%s); if (ret == 'v') return rt_nil(); if (ret == 'p') return rt_box_ptr((void*)(intptr_t)r); if (ret == 's') return rt_ffi_cstr_val((const char*)(intptr_t)r); return rt_box_int(r); }\n",
				(n<<4)|mask, strings.Join(types, ","), strings.Join(args, ","))
		}
	}
	sb.WriteString("        }\n    }\n    return rt_nil();\n}\n")
	return sb.String()
}

type cgen struct {
	r    *resolver
	opts CompileOptions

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
	deferMark   string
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
		// KNil/KUnknown values are represented as boxed Val expressions at
		// runtime (cType maps them to Val); preserve the actual runtime value
		// instead of discarding it as a literal nil.
		return expr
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
		return fmt.Sprintf("rt_double_to_int_checked(%s, \"number has no integer representation\")", expr)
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
	// Known-to-known mismatches should have been rejected by the resolver;
	// never emit a mistyped C expression (which would surface as a raw C
	// compiler error). Emit a catchable runtime type error instead.
	zero := "((void)0)"
	switch to.K {
	case KInt:
		zero = "((int64_t)0)"
	case KFloat:
		zero = "0.0"
	case KBool:
		zero = "false"
	case KString:
		zero = "((Str*)NULL)"
	case KTable:
		zero = "((Tbl*)NULL)"
	case KFunc:
		zero = "((Clo*)NULL)"
	case KNil:
		zero = "rt_nil()"
	}
	return fmt.Sprintf("((rt_die_msg(\"type error: expected %s, got %s\"), %s))", to, from, zero)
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

// emitRet emits a return statement, popping the debug frame first when debug
// info is enabled and restoring recursion-guard depth counters.
func (g *cgen) emitRet(expr string) {
	if g.deferMark != "" {
		g.line("rt_defer_run_to(%s);", g.deferMark)
	}
	if g.opts.Debug {
		g.line("rt_dbg_pop(&__df);")
	}
	if g.curFn != nil && g.curFn.Multi {
		g.line("rt_mret_depth--;")
	} else if g.curFn != nil && !g.curFn.IsMain {
		g.line("rt_call_depth--;")
	}
	g.line("return %s;", expr)
}

func stmtLine(st ast.Stmt) int {
	switch s := st.(type) {
	case *ast.LocalStmt:
		return s.Line
	case *ast.LocalFuncStmt:
		return s.Line
	case *ast.FuncDeclStmt:
		return s.Line
	case *ast.AssignStmt:
		return s.Line
	case *ast.ExprStmt:
		return s.Line
	case *ast.ReturnStmt:
		return s.Line
	case *ast.BreakStmt:
		return s.Line
	case *ast.ContinueStmt:
		return s.Line
	case *ast.DoStmt:
		return s.Line
	case *ast.DeferStmt:
		return s.Line
	case *ast.WhileStmt:
		return s.Line
	case *ast.RepeatStmt:
		return s.Line
	case *ast.ForNumStmt:
		return s.Line
	case *ast.ForInStmt:
		return s.Line
	case *ast.IfStmt:
		return s.Line
	case *ast.GotoStmt:
		return s.Line
	case *ast.LabelStmt:
		return s.Line
	case *ast.InterfaceStmt:
		return s.Line
	case *ast.ImplementsStmt:
		return s.Line
	}
	return 0
}

// ---------------- tail-call analysis / trampoline wrappers ----------------

// fnCallName returns the C function to call for a direct call to target.
// Functions that contain compiled tail calls are invoked through their typed
// trampoline wrapper tcall_<ID>; all others keep the direct fast path.
func (g *cgen) fnCallName(target *FuncInfo) string {
	if target.TailCalls {
		return fmt.Sprintf("tcall_%d", target.ID)
	}
	return fmt.Sprintf("fn_%d", target.ID)
}

func (g *cgen) tailCallEligible(fn *FuncInfo, e ast.Expr) bool {
	switch x := e.(type) {
	case *ast.CallExpr:
		if g.r.builtinCallName(fn, x) != "" {
			return false
		}
		if fn.Multi {
			ct := g.r.exprType(fn, x.Callee)
			if ct.K == KFunc && ct.Fn != nil && ct.Fn.Multi && ct.Fn.CanReturnZero {
				// Preserve zero-value expansion semantics for multi-return
				// functions; this rare edge falls back to a normal call.
				return false
			}
		}
		return true
	case *ast.MethodCallExpr:
		if g.r.builtinCallName(fn, x) != "" {
			return false
		}
		if g.isDynTableMethod(x) || g.isDynStrMethod(x) {
			return false
		}
		return true
	}
	return false
}

// analyzeTailCalls marks every function whose body has at least one eligible
// `return f(...)` / `return obj:m(...)` tail call. This runs before code
// generation so call sites can target the trampoline wrapper.
func (g *cgen) analyzeTailCalls() {
	if g.opts.ModuleMode {
		// Separately compiled module shared libraries own an independent
		// runtime (thread-local trampoline and GC state). Tail-call
		// trampolining is disabled there so cross-DLL calls always return
		// final values; embedded modules, run/compile projects and normal
		// programs still get full TCO.
		return
	}
	savedFn := g.curFn
	defer func() { g.curFn = savedFn }()
	for _, fn := range g.r.funcs {
		if fn.IsMain {
			continue
		}
		g.curFn = fn
		body := fn.Body
		if fn.Lit != nil {
			body = fn.Lit.Body
		}
		found := false
		hasDefer := false
		var walkList func([]ast.Stmt)
		var walkStmt func(ast.Stmt)
		walkList = func(stmts []ast.Stmt) {
			for _, st := range stmts {
				walkStmt(st)
			}
		}
		walkStmt = func(st ast.Stmt) {
			switch s := st.(type) {
			case *ast.DeferStmt:
				// A function with its own pending defers must not pop its
				// frame via a tail call: returning normally runs the defers
				// after the return expression has been evaluated.
				hasDefer = true
			case *ast.ReturnStmt:
				if !found && len(s.Values) == 1 && g.tailCallEligible(fn, s.Values[0]) {
					found = true
				}
			case *ast.GroupStmt:
				walkList(s.Stmts)
			case *ast.DoStmt:
				walkList(s.Body)
			case *ast.WhileStmt:
				walkList(s.Body)
			case *ast.RepeatStmt:
				walkList(s.Body)
			case *ast.ForNumStmt:
				walkList(s.Body)
			case *ast.ForInStmt:
				walkList(s.Body)
			case *ast.IfStmt:
				for _, c := range s.Clauses {
					walkList(c.Body)
				}
				walkList(s.Else)
			}
		}
		walkList(body)
		fn.TailCalls = found && !hasDefer
	}
}

func (g *cgen) tcallSignature(fn *FuncInfo) string {
	sig := g.cFuncSignature(fn)
	return strings.Replace(sig, fmt.Sprintf("fn_%d(", fn.ID), fmt.Sprintf("tcall_%d(", fn.ID), 1)
}

func (g *cgen) tcallProto(fn *FuncInfo) {
	g.protos.WriteString(g.tcallSignature(fn) + ";\n")
}

func tailConvertC(t Type, v string) string {
	switch t.K {
	case KInt:
		return fmt.Sprintf("rt_unbox_i(%s)", v)
	case KFloat:
		return fmt.Sprintf("rt_num_d(%s)", v)
	case KBool:
		return fmt.Sprintf("rt_unbox_b(%s)", v)
	case KString:
		return fmt.Sprintf("rt_unbox_s(%s)", v)
	case KTable:
		return fmt.Sprintf("rt_unbox_t(%s)", v)
	case KFunc:
		return fmt.Sprintf("rt_unbox_fn(%s)", v)
	}
	return v
}

func (g *cgen) genTcall(fn *FuncInfo) {
	var sb strings.Builder
	sb.WriteString(g.tcallSignature(fn) + " {\n")
	rawArgs := []string{"parent_env"}
	for _, p := range fn.Params {
		rawArgs = append(rawArgs, fmt.Sprintf("p_%d", p.ID))
	}
	if fn.VarargSym != nil {
		rawArgs = append(rawArgs, fmt.Sprintf("p_%d", fn.VarargSym.ID))
	}
	retC := cType(fn.ReturnType)
	if fn.Multi {
		retC = "Ret"
	} else if fn.ReturnType.K == KNil || fn.ReturnType.K == KUnknown {
		retC = "Val"
	}
	fmt.Fprintf(&sb, "    %s r = fn_%d(%s);\n", retC, fn.ID, strings.Join(rawArgs, ", "))
	if fn.Multi {
		sb.WriteString("    while (rt_tail_state.pending) r = rt_tail_step_multi();\n")
	} else if fn.ReturnType.K == KAny || fn.ReturnType.K == KNil || fn.ReturnType.K == KUnknown {
		sb.WriteString("    while (rt_tail_state.pending) r = rt_tail_step_single();\n")
	} else {
		conv := tailConvertC(fn.ReturnType, "tv")
		// Intermediate tail hops return dummy zero values of the typed ABI;
		// convert only the final value once the chain has drained.
		fmt.Fprintf(&sb, "    if (rt_tail_state.pending) {\n")
		fmt.Fprintf(&sb, "        Val tv = rt_tail_step_single();\n")
		fmt.Fprintf(&sb, "        while (rt_tail_state.pending) tv = rt_tail_step_single();\n")
		fmt.Fprintf(&sb, "        r = %s;\n", conv)
		fmt.Fprintf(&sb, "    }\n")
	}
	sb.WriteString("    return r;\n}\n\n")
	g.funcsB.WriteString(sb.String())
}

// emitTailReturn emits the dummy return used when a tail call has been staged
// in rt_tail_state. The trampoline replaces the dummy with the real result.
func (g *cgen) emitTailReturn() {
	if g.opts.Debug {
		g.line("rt_dbg_pop(&__df);")
	}
	if g.curFn.Multi {
		g.line("rt_mret_depth--;")
		g.line("return rt_ret_empty();")
		return
	}
	if !g.curFn.IsMain {
		g.line("rt_call_depth--;")
	}
	switch g.curFn.ReturnType.K {
	case KInt:
		g.line("return 0;")
	case KFloat:
		g.line("return 0.0;")
	case KBool:
		g.line("return false;")
	case KString, KTable, KFunc:
		g.line("return NULL;")
	default:
		g.line("return rt_nil();")
	}
}

// emitTailCall stages a tail call for e. It returns (true, nil) when e was a
// tail-callable expression and code was emitted.
func (g *cgen) emitTailCall(e ast.Expr) (bool, error) {
	if !g.tailCallEligible(g.curFn, e) {
		return false, nil
	}
	var calleeVal string
	var arr, cnt string
	var err error
	switch x := e.(type) {
	case *ast.CallExpr:
		cv, ct, e2 := g.emitExpr(x.Callee)
		if e2 != nil {
			return false, e2
		}
		calleeVal = g.snap(g.coerce(cv, ct, Type{K: KAny}), Type{K: KAny})
		arr, cnt, err = g.packCallArgs(nil, x.Args, true)
		if err != nil {
			return false, err
		}
	case *ast.MethodCallExpr:
		fieldVal, recvAny, e2 := g.methodReceiver(x)
		if e2 != nil {
			return false, e2
		}
		calleeVal = g.snap(fieldVal, Type{K: KAny})
		arr, cnt, err = g.packCallArgs([]string{recvAny}, x.Args, true)
		if err != nil {
			return false, err
		}
	default:
		return false, nil
	}
	g.line("rt_tail_set(%s, (int)(%s), %s);", calleeVal, cnt, arr)
	g.emitTailReturn()
	return true, nil
}

// generate builds the complete C file.
func (g *cgen) generate() (string, error) {
	g.analyzeTailCalls()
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
		if fn.TailCalls {
			g.tcallProto(fn)
		}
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
		if fn.TailCalls {
			g.genTcall(fn)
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
	if g.opts.Debug {
		frameName := "main"
		if g.opts.ModuleMode && g.opts.ModuleID != "" {
			frameName = g.opts.ModuleID
		}
		g.line("DbgFrame __df; rt_dbg_push(&__df, \"%s\", \"%s\", 1);", cEscapeBytes(frameName), cEscapeBytes(g.opts.File))
	}
	dmMain := g.newTemp("RtCleanup*")
	g.line("%s = rt_defer_top;", dmMain)
	g.deferMark = dmMain
	// Embedded module loader closures are registered before the main body runs.
	for _, em := range g.opts.EmbeddedModules {
		for _, st := range mainFn.Body {
			lf, ok := st.(*ast.LocalFuncStmt)
			if !ok || lf.Name != em.FuncName {
				continue
			}
			fi := g.r.funcsByLit[lf.Func]
			if fi == nil {
				continue
			}
			val := g.closureExpr(fi)
			g.line("rt_register_module(\"%s\", %d, %s);", cEscapeBytes(em.ID), len(em.ID), boxExpr(val, Type{K: KFunc, Fn: fi}))
			break
		}
	}
	for _, st := range mainFn.Body {
		if err := g.genStmt(st); err != nil {
			return "", err
		}
	}
	var moduleResultSym *Symbol
	if g.opts.ModuleMode {
		for _, st := range mainFn.Body {
			if ls, ok := st.(*ast.LocalStmt); ok && len(ls.Names) == 1 && ls.Names[0] == "__lu_module_result" {
				if syms := g.r.localSyms[ls]; len(syms) == 1 {
					moduleResultSym = syms[0]
				}
			}
		}
		if moduleResultSym == nil {
			return "", fmt.Errorf("internal: module result local not found")
		}
		val := g.coerce(g.symLValue(moduleResultSym), moduleResultSym.Type, Type{K: KAny})
		if g.opts.Debug {
			tmp := g.newTemp("Val")
			g.line("%s = %s;", tmp, val)
			g.emitRet(tmp)
		} else {
			g.line("rt_defer_run_to(%s);", dmMain)
			g.line("return %s;", val)
		}
	} else {
		g.line("rt_defer_run_to(%s);", dmMain)
		if g.opts.Debug {
			g.line("rt_dbg_pop(&__df);")
		}
	}
	// Note: wrapsB currently only has definitions generated later; we generate wrappers now.
	var wrapsDefs strings.Builder
	for _, fn := range g.r.funcs {
		if fn.IsMain {
			continue
		}
		g.genWrapper(fn, &wrapsDefs)
	}
	// Register all generated static roots (literal pointers + typed globals) and
	// initialize string literals.
	var initLines strings.Builder
	initLines.WriteString("    gc_init(__builtin_frame_address(0));\n")
	initLines.WriteString("    rt_modules_init();\n")
	initLines.WriteString("    rt_r5_init();\n")
	if g.opts.Debug && g.opts.Trace {
		initLines.WriteString("    rt_dbg_set_trace(1);\n")
	}
	for i := range g.strList {
		fmt.Fprintf(&initLines, "    gc_add_root(&SL_%d, sizeof(SL_%d));\n", i, i)
	}
	for _, gl := range g.r.globalList {
		fmt.Fprintf(&initLines, "    gc_add_root(&g_%d, sizeof(g_%d));\n", gl.GSlot, gl.GSlot)
	}
	for i, s := range g.strList {
		fmt.Fprintf(&initLines, "    SL_%d = rt_str_lit(\"%s\", %d);\n", i, cEscapeBytes(s), len(s))
	}
	var out strings.Builder
	out.WriteString(cRuntime)
	out.WriteString(ffiGenericC)
	out.WriteString(rtDeferC)
	if g.r.usesCallback {
		out.WriteString(rtCallbackC)
	} else {
		// Programs that never call ffi.callback skip the trampoline pool to
		// keep generated C small and compilation fast.
		out.WriteString("\nstatic void rt_callbacks_init(void) { }\n")
	}
	out.WriteString(rtCoroutineC)
	out.WriteString(rtNativeC)
	out.WriteString(stdlibRuntime)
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
	if g.opts.EmbedMode {
		out.WriteString("\nstatic void lu_embed_body(void) {\n")
		out.WriteString(mbuild.String())
		out.WriteString("\n}\n")
		out.WriteString("static void lu_embed_init(void) {\n")
		out.WriteString(initLines.String())
		out.WriteString("}\n")
		var egs []embedGlobal
		for _, gl := range g.r.globalList {
			egs = append(egs, embedGlobal{Name: gl.Name, Slot: gl.GSlot})
		}
		out.WriteString(buildEmbedAPI(egs))
	} else if g.opts.ModuleMode {
		out.WriteString("\n#ifdef _WIN32\n#define LU_EXPORT __declspec(dllexport)\n#else\n#define LU_EXPORT __attribute__((visibility(\"default\")))\n#endif\n")
		out.WriteString("LU_EXPORT void lu_module_sethost(LuHostRequireFn fn) { rt_host_require = fn; }\n")
		out.WriteString("LU_EXPORT Val lu_module_init(void) {\n")
		out.WriteString(initLines.String())
		out.WriteString("    rt_gc_disable();\n")
		out.WriteString(mbuild.String())
		out.WriteString("}\n")
	} else {
		out.WriteString("\nLU_OPT_ATTR int main(int argc, char** argv) {\n")
		out.WriteString(initLines.String())
		if g.opts.DLLMode {
			out.WriteString("    rt_gc_disable();\n")
			out.WriteString("    rt_dll_enable();\n")
			for _, m := range g.opts.Modules {
				fmt.Fprintf(&out, "    rt_dll_register(\"%s\", %d, \"%s\");\n", cEscapeBytes(m.ID), len(m.ID), cEscapeBytes(m.File))
			}
		}
		out.WriteString("    rt_set_args(argc, argv);\n")
		if g.opts.Debug {
			if g.opts.Interactive {
				out.WriteString("    rt_dbg_set_interactive(1);\n")
			}
			for _, bp := range g.opts.Breakpoints {
				fmt.Fprintf(&out, "    rt_dbg_add_breakpoint(\"%s\", %d);\n", cEscapeBytes(bp.File), bp.Line)
			}
		}
		out.WriteString(mbuild.String())
		out.WriteString("    return 0;\n}\n")
	}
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
	if fn.Multi {
		ret = "Ret"
	} else if fn.ReturnType.K == KNil || fn.ReturnType.K == KUnknown {
		ret = "Val"
	}
	return fmt.Sprintf("static %s LU_OPT_ATTR fn_%d(%s)", ret, fn.ID, strings.Join(params, ", "))
}

func (g *cgen) cWrapProto(fn *FuncInfo) {
	g.protos.WriteString(fmt.Sprintf("static Val wrap_%d(void*, int, Val*);\n", fn.ID))
	if fn.Multi {
		g.protos.WriteString(fmt.Sprintf("static Ret mwrap_%d(void*, int, Val*);\n", fn.ID))
	}
}

func (g *cgen) declareLocals(fn *FuncInfo) {
	for _, s := range fn.Locals {
		if s.Captured || s.IsGlobal {
			continue
		}
		if s.Param || s.Vararg {
			continue
		}
		if cType(s.Type) == "Val" {
			g.line("%s v_%d = rt_nil();", cType(s.Type), s.ID)
		} else {
			g.line("%s v_%d;", cType(s.Type), s.ID)
		}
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
	savedDeferMark := g.deferMark
	defer func() { g.deferMark = savedDeferMark }()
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
	dm := g.newTemp("RtCleanup*")
	g.line("%s = rt_defer_top;", dm)
	g.deferMark = dm
	if fn.Multi {
		g.line("if (++rt_mret_depth > RT_MAX_MRET_DEPTH) { rt_mret_depth--; rt_die_msg(\"stack overflow\"); }")
	} else if !fn.IsMain {
		g.line("if (++rt_call_depth > RT_MAX_CALL_DEPTH) rt_stack_overflow();")
		g.line("if ((rt_call_depth & 63) == 0 && !rt_stack_ok_slow()) rt_stack_overflow();")
	}
	if g.opts.Debug {
		fnName := fn.Name
		if fnName == "" {
			fnName = "anonymous"
		}
		if strings.HasPrefix(fnName, "__lu_module_") && fn.Lit != nil && fn.Lit.ModuleID != "" {
			fnName = "module " + fn.Lit.ModuleID
		}
		file := g.opts.File
		startLine := 1
		if fn.Lit != nil {
			if fn.Lit.ModuleID == "prelude" {
				file = "<builtin>"
			} else if fn.Lit.ModuleID != "" {
				file = fn.Lit.ModuleID + ".lu"
			}
			if fn.Lit.Line > 0 {
				startLine = fn.Lit.Line
			}
		}
		g.line("DbgFrame __df; rt_dbg_push(&__df, \"%s\", \"%s\", %d);", cEscapeBytes(fnName), cEscapeBytes(file), startLine)
	}
	bodySrc := fn.Body
	if fn.Lit != nil {
		bodySrc = fn.Lit.Body
	}
	for _, st := range bodySrc {
		if err := g.genStmt(st); err != nil {
			return err
		}
	}
	g.line("rt_defer_run_to(%s);", dm)
	if g.opts.Debug {
		g.line("rt_dbg_pop(&__df);")
	}
	// Implicit fallthrough return. Functions that may fall through were joined
	// with nil during inference and use boxed Val returns; concrete return
	// functions cannot reach here, so fail loudly rather than returning NULL.
	if g.opts.Debug {
		// Frame already popped above before the implicit fallthrough return.
	}
	if fn.Multi {
		g.line("rt_mret_depth--;")
		g.line("Ret __r = rt_ret_empty(); return __r;")
	} else if fn.ReturnType.K == KNil || fn.ReturnType.K == KAny || fn.ReturnType.K == KUnknown {
		if !fn.IsMain {
			g.line("rt_call_depth--;")
		}
		g.line("return rt_nil();")
	} else {
		if !fn.IsMain {
			g.line("rt_call_depth--;")
		}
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
	// Wrappers are generated into a temporary body builder, then appended.
	savedBody := g.body
	savedIndent := g.indent
	savedTemp := g.tempN
	savedLabel := g.labelN
	savedLoops := g.loopStack
	savedFn := g.curFn
	g.curFn = fn
	g.loopStack = nil
	emitOne := func(multi bool) {
		var body strings.Builder
		g.body = &body
		g.indent = 1
		g.tempN = 0
		g.labelN = 0
		if multi {
			fmt.Fprintf(out, "static Ret mwrap_%d(void* penv, int argc, Val* argv) {\n", fn.ID)
		} else {
			fmt.Fprintf(out, "static Val wrap_%d(void* penv, int argc, Val* argv) {\n", fn.ID)
		}
		g.line("if (argc > RT_MAX_RET) rt_die_msg(\"too many arguments (limit 64)\");")
		nfixed := len(fn.Params)
		var args []string
		for i := 0; i < nfixed; i++ {
			sym := fn.Params[i]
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
		if fn.VarargSym != nil {
			vname := g.newTemp("Tbl*")
			g.line("%s = rt_tbl_from_args(argc > %d ? argc - %d : 0, argc > %d ? argv + %d : NULL);", vname, nfixed, nfixed, nfixed, nfixed)
			args = append(args, vname)
		}
		callArgs := append([]string{"penv"}, args...)
		emitInvoke := func(callName string) {
			if fn.Multi {
				g.line("Ret r = %s(%s);", callName, strings.Join(callArgs, ", "))
				if multi {
					g.line("return r;")
				} else {
					g.line("return rt_ret_at(&r, 0);")
				}
			} else {
				retT := fn.ReturnType
				if retT.K == KNil || retT.K == KUnknown {
					retT = Type{K: KNil}
				}
				if retT.K == KAny {
					g.line("Val r = %s(%s);", callName, strings.Join(callArgs, ", "))
					g.line("return r;")
				} else if retT.K == KNil {
					g.line("%s(%s);", callName, strings.Join(callArgs, ", "))
					g.line("return rt_nil();")
				} else {
					g.line("%s r = %s(%s);", cType(retT), callName, strings.Join(callArgs, ", "))
					g.line("return %s;", boxExpr("r", retT))
				}
			}
		}
		if fn.TailCalls {
			// Same-runtime trampoline invocations consume the handshake token
			// and call the raw entry so pending tail calls bubble to the outer
			// loop; external calls (including across module DLLs) run the
			// typed trampoline wrapper here.
			wrapperName := fmt.Sprintf("wrap_%d", fn.ID)
			if multi {
				wrapperName = fmt.Sprintf("mwrap_%d", fn.ID)
			}
			g.line("if (rt_trampoline_consume((uintptr_t)%s)) {", wrapperName)
			g.indent++
			emitInvoke(fmt.Sprintf("fn_%d", fn.ID))
			g.indent--
			g.line("} else {")
			g.indent++
			emitInvoke(fmt.Sprintf("tcall_%d", fn.ID))
			g.indent--
			g.line("}")
		} else {
			emitInvoke(fmt.Sprintf("fn_%d", fn.ID))
		}
		body.WriteString("}\n\n")
		out.WriteString(body.String())
	}
	emitOne(false)
	if fn.Multi {
		emitOne(true)
	}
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
			// Only fold when both operands have the same constant kind so the
			// folded result's static type matches the logical result type.
			if l.k != r.k {
				return constVal{}, false
			}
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
	// Logical expressions use their own short-circuiting/type-coercion emitter
	// so constant folding cannot disagree with the static result type.
	isLogical := false
	if be, ok := e.(*ast.BinaryExpr); ok && (be.Op == "and" || be.Op == "or") {
		isLogical = true
	}
	if !isLogical {
		if c, ok := evalConst(e); ok {
			v, t := g.emitConstVal(c)
			return v, t, nil
		}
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
		if sym.Const && sym.ConstInit != nil {
			return g.emitExpr(sym.ConstInit)
		}
		return g.symLValue(sym), sym.Type, nil
	case *ast.Vararg:
		if fn.VarargSym == nil {
			return "", Type{}, fmt.Errorf("semantic error: '...' used outside a vararg function")
		}
		tbl := g.symLValue(fn.VarargSym)
		res := g.newTemp("Val")
		g.line("%s = rt_tbl_get_i(%s, 1);", res, tbl)
		return res, Type{K: KAny}, nil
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
	for fi, f := range x.Fields {
		if f.Key == nil && fi == len(x.Fields)-1 && g.multiCapable(f.Value) {
			ret, _, err := g.emitMultiValues(f.Value)
			if err != nil {
				return "", Type{}, err
			}
			g.line("for (int __ti = 0; __ti < %s.n; __ti++) rt_tbl_set_i(%s, %d + __ti, rt_ret_get(&%s, __ti));", ret, tbl, arrIdx, ret)
			arrIdx++
			continue
		}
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
	if v, ok := unwrapParen(x.X).(*ast.Var); ok && g.r.builtinRef[v] == "native" {
		sl, ok := unwrapParen(x.Index).(*ast.StringLit)
		if !ok {
			return "", Type{}, fmt.Errorf("type error: native fields must be string literals (native.<name>)")
		}
		res := g.newTemp("Val")
		g.line("%s = rt_native_lookup(\"%s\");", res, cEscapeBytes(sl.Value))
		return res, Type{K: KAny}, nil
	}
	if v, ok := unwrapParen(x.X).(*ast.Var); ok && g.r.builtinRef[v] == "math" {
		if sl, ok := unwrapParen(x.Index).(*ast.StringLit); ok {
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
	_ = fn
	xv, xt2, err := g.emitExpr(x.X)
	if err != nil {
		return "", Type{}, err
	}
	xv = g.snap(xv, xt2)
	kv, kt2, err := g.emitExpr(x.Index)
	if err != nil {
		return "", Type{}, err
	}
	kv = g.snap(kv, kt2)
	xt := xt2
	kt := kt2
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
		xv, xt, err := g.emitExpr(idx.X)
		if err != nil {
			return "", err
		}
		xv = g.snap(xv, xt)
		kv, kt, err := g.emitExpr(idx.Index)
		if err != nil {
			return "", err
		}
		kv = g.snap(kv, kt)
		if xt.K == KTable {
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
		// non-table receiver: fall back to generic truthiness of the lookup
		xa := g.coerce(xv, xt, Type{K: KAny})
		ka := g.coerce(kv, kt, Type{K: KAny})
		resVal := g.newTemp("Val")
		g.line("%s = rt_index_get(%s, %s);", resVal, xa, ka)
		return fmt.Sprintf("rt_truthy(%s)", resVal), nil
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
		// Operands that may be tables need runtime __concat dispatch.
		needsMeta := func(t Type) bool {
			return t.K == KTable || t.K == KAny || t.K == KUnknown || t.K == KFunc
		}
		if needsMeta(lt) || needsMeta(rt2) {
			la := g.coerce(lv, lt, Type{K: KAny})
			ra := g.coerce(rv, rt2, Type{K: KAny})
			res := g.newTemp("Str*")
			g.line("%s = rt_concat_str(%s, %s);", res, la, ra)
			return res, Type{K: KString}, nil
		}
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
	// or collapse to the right operand directly, coerced to the static logical
	// result type so emitted and static types always agree.
	if lc, ok := evalConst(x.Left); ok {
		truth := constTruthy(lc)
		if (x.Op == "and" && !truth) || (x.Op == "or" && truth) {
			v, t := g.emitConstVal(lc)
			if rt.K == KUnknown {
				rt = Type{K: KAny}
			}
			return g.coerce(v, t, rt), rt, nil
		}
		v, t, err := g.emitExpr(x.Right)
		if err != nil {
			return "", Type{}, err
		}
		if rt.K == KUnknown {
			rt = Type{K: KAny}
		}
		return g.coerce(v, t, rt), rt, nil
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

// retShape returns the static per-position types a (possibly) multi-value
// expression can produce when used in a multi-value context.
func (g *cgen) retShape(e ast.Expr) (types []Type, maxN int, unbounded bool) {
	fn := g.curFn
	switch x := e.(type) {
	case *ast.ParenExpr:
		return []Type{g.r.exprType(fn, x.X)}, 1, false
	case *ast.Vararg:
		if fn.VarargSym != nil {
			return nil, maxReturnValues, true
		}
		return []Type{{K: KAny}}, 1, false
	case *ast.CallExpr:
		if name := g.r.builtinCallName(fn, x); name != "" {
			switch name {
			case "table.unpack", "thread.join", "thread.with", "pcall", "xpcall",
				"coroutine.resume", "coroutine.yield", "coroutine.running":
				return nil, maxReturnValues, true
			case "string.gsub":
				return []Type{{K: KString}, {K: KInt}}, 2, false
			case "string.match":
				return nil, maxReturnValues, true
			case "select":
				if len(x.Args) > 0 {
					if sl, ok := x.Args[0].(*ast.StringLit); ok && sl.Value == "#" {
						return []Type{{K: KInt}}, 1, false
					}
				}
				return nil, maxReturnValues, true
			}
			return []Type{g.r.callReturnType(fn, x)}, 1, false
		}
		ct := g.r.exprType(fn, x.Callee)
		if ct.K == KFunc && ct.Fn != nil {
			f2 := ct.Fn
			if f2.Multi {
				out := make([]Type, f2.ReturnCount)
				for i := range out {
					if i < len(f2.ReturnTypes) {
						out[i] = f2.ReturnTypes[i]
					} else {
						out[i] = Type{K: KAny}
					}
					if out[i].K == KUnknown {
						out[i] = Type{K: KAny}
					}
				}
				if len(out) == 0 {
					out = []Type{{K: KAny}}
				}
				return out, len(out), false
			}
			return []Type{ct.Fn.ReturnType}, 1, false
		}
		return []Type{{K: KAny}}, maxReturnValues, true
	case *ast.MethodCallExpr:
		if name := g.r.builtinCallName(fn, x); name != "" {
			if name == "string.gsub" {
				return []Type{{K: KString}, {K: KInt}}, 2, false
			}
			if name == "string.match" {
				return nil, maxReturnValues, true
			}
			return []Type{g.r.methodReturnType(fn, x)}, 1, false
		}
		return []Type{{K: KAny}}, maxReturnValues, true
	}
	return []Type{g.r.exprType(fn, e)}, 1, false
}

func (g *cgen) multiCapable(e ast.Expr) bool {
	if e == nil {
		return false
	}
	switch e.(type) {
	case *ast.CallExpr, *ast.MethodCallExpr, *ast.Vararg:
	default:
		return false
	}
	_, maxN, unbounded := g.retShape(e)
	if unbounded || maxN > 1 {
		return true
	}
	// Functions that may return zero values expand the argument list to zero
	// entries rather than a single nil.
	if cx, ok := e.(*ast.CallExpr); ok {
		if g.r.builtinCallName(g.curFn, cx) == "" {
			ct := g.r.exprType(g.curFn, cx.Callee)
			if ct.K == KFunc && ct.Fn != nil && ct.Fn.CanReturnZero {
				return true
			}
		}
	}
	return false
}

// retTypeAt returns the static type at position k of a multi-value result.
func (g *cgen) retTypeAt(types []Type, k int) Type {
	if k >= 0 && k < len(types) {
		t := types[k]
		if t.K == KUnknown || t.K == KNil {
			return Type{K: KAny}
		}
		return t
	}
	return Type{K: KAny}
}

// emitFromRet extracts position idx from a Ret temporary as a typed value.
func (g *cgen) emitFromRet(retVar string, idx int) (string, Type) {
	v := g.newTemp("Val")
	g.line("%s = rt_ret_at(&%s, %d);", v, retVar, idx)
	return v, Type{K: KAny}
}

// packCallArgs evaluates `lead` (already boxed Vals) followed by args. When
// expandLast is true and the final argument can produce multiple values, those
// values are appended to the argument array (Lua call semantics). It returns
// the Val array variable and a C expression for the argument count.
func (g *cgen) packCallArgs(lead []string, args []ast.Expr, expandLast bool) (string, string, error) {
	expand := expandLast && len(args) > 0 && g.multiCapable(args[len(args)-1])
	arr := g.newArray("Val", maxReturnValues)
	pos := 0
	store := func(expr string) {
		if pos >= maxReturnValues {
			// Every argument expression has already been evaluated eagerly
			// into its temporary above; raise the documented clean error
			// instead of writing past the fixed-size argument array.
			g.line("rt_die_msg(\"too many arguments (limit 64)\");")
		} else {
			g.line("%s[%d] = %s;", arr, pos, expr)
		}
		pos++
	}
	for _, l := range lead {
		store(l)
	}
	if !expand {
		for _, a := range args {
			av, at, err := g.emitExpr(a)
			if err != nil {
				return "", "", err
			}
			store(g.coerce(av, at, Type{K: KAny}))
		}
		return arr, strconv.Itoa(pos), nil
	}
	last := len(args) - 1
	for i := 0; i < last; i++ {
		av, at, err := g.emitExpr(args[i])
		if err != nil {
			return "", "", err
		}
		store(g.coerce(av, at, Type{K: KAny}))
	}
	ret, _, err := g.emitMultiValues(args[last])
	if err != nil {
		return "", "", err
	}
	cnt := g.newTemp("int")
	g.line("%s = %d;", cnt, pos)
	g.line("for (int __ri = 0; __ri < %s.n; __ri++) { if (%s >= RT_MAX_RET) rt_die_msg(\"too many arguments (limit 64)\"); %s[%s++] = rt_ret_get(&%s, __ri); }", ret, cnt, arr, cnt, ret)
	return arr, cnt, nil
}

// emitProtectedRet evaluates the function, optional message handler, and
// forwarded arguments of pcall/xpcall eagerly left-to-right, then emits the
// protected runtime call. It returns the C variable holding the result Ret.
func (g *cgen) emitProtectedRet(name string, args []ast.Expr) (string, error) {
	if name == "pcall" && len(args) < 1 {
		return "", fmt.Errorf("type error: pcall expects at least 1 argument")
	}
	if name == "xpcall" && len(args) < 2 {
		return "", fmt.Errorf("type error: xpcall expects at least 2 arguments")
	}
	fnV, fnT, err := g.emitExpr(args[0])
	if err != nil {
		return "", err
	}
	fnA := g.snap(g.coerce(fnV, fnT, Type{K: KAny}), Type{K: KAny})
	handlerA := ""
	rest := args[1:]
	if name == "xpcall" {
		hV, hT, err := g.emitExpr(args[1])
		if err != nil {
			return "", err
		}
		handlerA = g.snap(g.coerce(hV, hT, Type{K: KAny}), Type{K: KAny})
		rest = args[2:]
	}
	arr, cnt, err := g.packCallArgs(nil, rest, true)
	if err != nil {
		return "", err
	}
	ret := g.newTemp("Ret")
	if name == "xpcall" {
		g.line("%s = rt_xpcall_ret(%s, %s, (int)(%s), %s);", ret, fnA, handlerA, cnt, arr)
	} else {
		g.line("%s = rt_pcall_ret(%s, (int)(%s), %s);", ret, fnA, cnt, arr)
	}
	return ret, nil
}

// emitMultiValues evaluates e, expanding multiple values, into a Ret temp.
// It returns the C variable name of the Ret and the static position types.
func (g *cgen) emitMultiValues(e ast.Expr) (string, []Type, error) {
	fn := g.curFn
	wrapSingle := func() (string, []Type, error) {
		v, t, err := g.emitExpr(e)
		if err != nil {
			return "", nil, err
		}
		ret := g.newTemp("Ret")
		g.line("%s = rt_ret_empty();", ret)
		g.line("rt_ret_push(&%s, %s);", ret, g.coerce(v, t, Type{K: KAny}))
		return ret, []Type{t}, nil
	}
	switch x := e.(type) {
	case *ast.ParenExpr:
		return wrapSingle()
	case *ast.Vararg:
		if fn.VarargSym == nil {
			return "", nil, fmt.Errorf("semantic error: '...' used outside a vararg function")
		}
		ret := g.newTemp("Ret")
		g.line("%s = rt_ret_from_tbl(%s);", ret, g.symLValue(fn.VarargSym))
		return ret, nil, nil
	case *ast.CallExpr:
		if name := g.r.builtinCallName(fn, x); name != "" {
			if name == "string.gsub" {
				return g.emitStdlibGsubRet(x.Args, nil)
			}
			if name == "string.match" {
				return g.emitStdlibMatchRet(x.Args, nil)
			}
			switch name {
			case "pcall", "xpcall":
				ret, err := g.emitProtectedRet(name, x.Args)
				if err != nil {
					return "", nil, err
				}
				return ret, nil, nil
			case "table.unpack":
				eval := func(i int, def string) (string, error) {
					if i >= len(x.Args) {
						return def, nil
					}
					v, t, err := g.emitExpr(x.Args[i])
					if err != nil {
						return "", err
					}
					return g.coerce(v, t, Type{K: KAny}), nil
				}
				a0, err := eval(0, "rt_nil()")
				if err != nil {
					return "", nil, err
				}
				a1, err := eval(1, "rt_nil()")
				if err != nil {
					return "", nil, err
				}
				a2, err := eval(2, "rt_nil()")
				if err != nil {
					return "", nil, err
				}
				ret := g.newTemp("Ret")
				g.line("%s = rt_tbl_unpack(%s, %s, %s);", ret, a0, a1, a2)
				return ret, nil, nil
			case "thread.join":
				tv, tt, err := g.emitExpr(x.Args[0])
				if err != nil {
					return "", nil, err
				}
				ta := g.coerce(tv, tt, Type{K: KAny})
				ret := g.newTemp("Ret")
				g.line("%s = rt_thread_join_ret(%s);", ret, ta)
				return ret, nil, nil
			case "coroutine.resume", "coroutine.yield", "coroutine.running":
				ret, err := g.emitCoroutineRet(name, x.Args)
				if err != nil {
					return "", nil, err
				}
				return ret, nil, nil
			case "thread.with":
				if len(x.Args) < 2 {
					return "", nil, fmt.Errorf("type error: thread.with expects at least 2 arguments")
				}
				mv, mt, err := g.emitExpr(x.Args[0])
				if err != nil {
					return "", nil, err
				}
				ma := g.snap(g.coerce(mv, mt, Type{K: KAny}), Type{K: KAny})
				fv, ft, err := g.emitExpr(x.Args[1])
				if err != nil {
					return "", nil, err
				}
				fa := g.snap(g.coerce(fv, ft, Type{K: KAny}), Type{K: KAny})
				var rest []ast.Expr
				if len(x.Args) > 2 {
					rest = x.Args[2:]
				}
				arr, cnt, err := g.packCallArgs(nil, rest, true)
				if err != nil {
					return "", nil, err
				}
				ret := g.newTemp("Ret")
				g.line("%s = rt_thread_with_ret(%s, %s, (int)(%s), %s);", ret, ma, fa, cnt, arr)
				return ret, nil, nil
			case "select":
				if len(x.Args) == 0 {
					return "", nil, fmt.Errorf("type error: select() missing argument")
				}
				if sl, ok := x.Args[0].(*ast.StringLit); ok && sl.Value == "#" {
					return wrapSingle()
				}
				iv, it, err := g.emitExpr(x.Args[0])
				if err != nil {
					return "", nil, err
				}
				idx := g.coerce(iv, it, Type{K: KAny})
				arr, cnt, err := g.packCallArgs(nil, x.Args[1:], true)
				if err != nil {
					return "", nil, err
				}
				ret := g.newTemp("Ret")
				g.line("%s = rt_select_ret(%s, %s, %s);", ret, idx, cnt, arr)
				return ret, nil, nil
			}
			return wrapSingle()
		}
		ct := g.r.exprType(fn, x.Callee)
		if ct.K == KFunc && ct.Fn != nil {
			if ct.Fn.Multi {
				ret, types, err := g.emitDirectCallRet(ct.Fn, x.Callee, x.Args)
				return ret, types, err
			}
			return wrapSingle()
		}
		cv, ct2, err := g.emitExpr(x.Callee)
		if err != nil {
			return "", nil, err
		}
		calleeAny := g.snap(g.coerce(cv, ct2, Type{K: KAny}), Type{K: KAny})
		arr, cnt, err := g.packCallArgs(nil, x.Args, true)
		if err != nil {
			return "", nil, err
		}
		ret := g.newTemp("Ret")
		g.line("%s = rt_call_multi(%s, %s, %s);", ret, calleeAny, cnt, arr)
		return ret, nil, nil
	case *ast.MethodCallExpr:
		if g.isDynTableMethod(x) {
			ret, err := g.emitDynTableMethodRet(x)
			if err != nil {
				return "", nil, err
			}
			return ret, nil, nil
		}
		if g.isDynStrMethod(x) {
			ret, err := g.emitDynStrMethodRet(x)
			if err != nil {
				return "", nil, err
			}
			return ret, nil, nil
		}
		if name := g.r.builtinCallName(fn, x); name != "" {
			if name == "string.gsub" {
				return g.emitStdlibGsubRet(x.Args, x.X)
			}
			if name == "string.match" {
				return g.emitStdlibMatchRet(x.Args, x.X)
			}
			return wrapSingle()
		}
		fieldVal, recvAny, err := g.methodReceiver(x)
		if err != nil {
			return "", nil, err
		}
		arr, cnt, err := g.packCallArgs([]string{recvAny}, x.Args, true)
		if err != nil {
			return "", nil, err
		}
		ret := g.newTemp("Ret")
		g.line("%s = rt_call_multi(%s, %s, %s);", ret, fieldVal, cnt, arr)
		return ret, nil, nil
	}
	return wrapSingle()
}

// methodReceiver evaluates obj:method receiver and resolves the method field.
func (g *cgen) methodReceiver(x *ast.MethodCallExpr) (fieldVal, recvAny string, err error) {
	rv, rt, err := g.emitExpr(x.X)
	if err != nil {
		return "", "", err
	}
	rv = g.snap(rv, rt)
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
	recvAny = g.snap(g.coerce(rv, rt, Type{K: KAny}), Type{K: KAny})
	return fieldVal, recvAny, nil
}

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
	arr, cnt, err := g.packCallArgs(nil, x.Args, true)
	if err != nil {
		return "", Type{}, err
	}
	res := g.newTemp("Val")
	g.line("%s = rt_call(%s, %s, %s);", res, calleeAny, cnt, arr)
	return res, Type{K: KAny}, nil
}

func (g *cgen) isDynTableMethod(m *ast.MethodCallExpr) bool {
	if !isTableMethod(m.Name) {
		return false
	}
	k := g.r.exprType(g.curFn, m.X).K
	return k == KTable || k == KAny || k == KUnknown
}

// emitDynTableMethodRet evaluates a method call whose name collides with a
// table builtin method. For table receivers the table's own field (including
// prototype methods) wins; otherwise builtin table method sugar is used.
func (g *cgen) emitDynTableMethodRet(x *ast.MethodCallExpr) (string, error) {
	rv, rt, err := g.emitExpr(x.X)
	if err != nil {
		return "", err
	}
	rv = g.snap(rv, rt)
	recvAny := g.snap(g.coerce(rv, rt, Type{K: KAny}), Type{K: KAny})
	fld := g.newTemp("Val")
	g.line("%s = rt_method_lookup(%s, \"%s\");", fld, recvAny, cEscapeBytes(x.Name))
	arr, cnt, err := g.packCallArgs([]string{recvAny}, x.Args, true)
	if err != nil {
		return "", err
	}
	ret := g.newTemp("Ret")
	g.line("%s = rt_table_method_dispatch(%s, \"%s\", %s, %s);", ret, fld, cEscapeBytes(x.Name), cnt, arr)
	return ret, nil
}

func (g *cgen) isDynStrMethod(m *ast.MethodCallExpr) bool {
	if !isStringMethod(m.Name) || isTableMethod(m.Name) {
		return false
	}
	k := g.r.exprType(g.curFn, m.X).K
	return k == KTable || k == KAny || k == KUnknown
}

// emitDynStrMethodRet evaluates a string-method-named call on a dynamic
// receiver: table fields win when the receiver is a table, otherwise the
// string builtin runs (validated at runtime).
func (g *cgen) emitDynStrMethodRet(x *ast.MethodCallExpr) (string, error) {
	rv, rt, err := g.emitExpr(x.X)
	if err != nil {
		return "", err
	}
	rv = g.snap(rv, rt)
	recvAny := g.snap(g.coerce(rv, rt, Type{K: KAny}), Type{K: KAny})
	arr, cnt, err := g.packCallArgs([]string{recvAny}, x.Args, true)
	if err != nil {
		return "", err
	}
	ret := g.newTemp("Ret")
	g.line("%s = rt_dyn_string_method(%s, \"%s\", %s, %s);", ret, recvAny, cEscapeBytes(x.Name), cnt, arr)
	return ret, nil
}

func (g *cgen) emitMethodCall(x *ast.MethodCallExpr) (string, Type, error) {
	fn := g.curFn
	if g.isDynTableMethod(x) {
		ret, err := g.emitDynTableMethodRet(x)
		if err != nil {
			return "", Type{}, err
		}
		res := g.newTemp("Val")
		g.line("%s = rt_ret_at(&%s, 0);", res, ret)
		return res, Type{K: KAny}, nil
	}
	if g.isDynStrMethod(x) {
		ret, err := g.emitDynStrMethodRet(x)
		if err != nil {
			return "", Type{}, err
		}
		res := g.newTemp("Val")
		g.line("%s = rt_ret_at(&%s, 0);", res, ret)
		return res, Type{K: KAny}, nil
	}
	if name := g.r.builtinCallName(fn, x); name != "" {
		return g.emitBuiltinCall(name, x.Args, x.X)
	}
	fieldVal, recvAny, err := g.methodReceiver(x)
	if err != nil {
		return "", Type{}, err
	}
	arr, cnt, err := g.packCallArgs([]string{recvAny}, x.Args, true)
	if err != nil {
		return "", Type{}, err
	}
	res := g.newTemp("Val")
	g.line("%s = rt_call(%s, %s, %s);", res, fieldVal, cnt, arr)
	return res, Type{K: KAny}, nil
}

func (g *cgen) directCallEnv(target *FuncInfo, calleeExpr ast.Expr) (string, error) {
	// A callee that is a plain variable reference has no side effects. If it is
	// the current function (self-recursion) the recursive call must receive the
	// current closure environment (`parent_env`); if the target needs no
	// environment at all, the closure value is never read.
	ce := unwrapParen(calleeExpr)
	if v, plainVar := ce.(*ast.Var); plainVar && target == g.curFn {
		// Only elide loading the callee closure when the callee is the
		// function's own declaration binding and that binding has never been
		// reassigned: then the runtime closure is guaranteed to be the one
		// currently executing (same captured environment).
		sym := g.r.varSym[v]
		if sym != nil && !sym.IsGlobal && !sym.Param && target.DeclSym == sym && sym.AssignCount == target.DeclAssign {
			return "parent_env", nil
		}
	}
	calleeVal, calleeT, err := g.emitExpr(calleeExpr)
	if err != nil {
		return "", err
	}
	calleeVal = g.snap(calleeVal, calleeT)
	g.line("if (!%s) rt_die_msg(\"attempt to call nil\");", calleeVal)
	if target.NeedsEnv {
		return fmt.Sprintf("(%s)->env", calleeVal), nil
	}
	return "NULL", nil
}

// evalDirectArgs evaluates arguments for a statically known direct call,
// including vararg table construction and expansion of a multi-valued last
// argument.
func (g *cgen) evalDirectArgs(target *FuncInfo, argExprs []ast.Expr) ([]string, error) {
	nfixed := len(target.Params)
	hasVar := target.VarargSym != nil
	nslots := nfixed
	if hasVar {
		nslots++
	}
	argVals := make([]string, nslots)
	paramT := func(i int) Type {
		t := target.Params[i].Type
		if t.K == KNil || t.K == KUnknown {
			return Type{K: KAny}
		}
		return t
	}
	var extras []string
	expand := len(argExprs) > 0 && g.multiCapable(argExprs[len(argExprs)-1])
	lastIdx := len(argExprs) - 1
	limit := len(argExprs)
	if expand {
		limit = lastIdx
	}
	for i := 0; i < limit; i++ {
		v, t, err := g.emitExpr(argExprs[i])
		if err != nil {
			return nil, err
		}
		if i < nfixed {
			pt := paramT(i)
			argVals[i] = g.snap(g.coerce(v, t, pt), pt)
		} else if hasVar {
			extras = append(extras, g.snap(g.coerce(v, t, Type{K: KAny}), Type{K: KAny}))
		}
	}
	if expand {
		ret, _, err := g.emitMultiValues(argExprs[lastIdx])
		if err != nil {
			return nil, err
		}
		for p := lastIdx; p < nfixed; p++ {
			j := p - lastIdx
			tv := g.newTemp("Val")
			g.line("%s = rt_ret_at(&%s, %d);", tv, ret, j)
			pt := paramT(p)
			argVals[p] = g.snap(g.coerce(tv, Type{K: KAny}, pt), pt)
		}
		if hasVar {
			vt := g.newTemp("Tbl*")
			g.line("%s = rt_tbl_new();", vt)
			k := g.newTemp("int64_t")
			g.line("%s = 1;", k)
			for _, e := range extras {
				g.line("rt_tbl_set_i(%s, %s++, %s);", vt, k, e)
			}
			start := 0
			if lastIdx < nfixed {
				start = nfixed - lastIdx
			}
			g.line("for (int __vi = %d; __vi < %s.n; __vi++) rt_tbl_set_i(%s, %s++, rt_ret_get(&%s, __vi));", start, ret, vt, k, ret)
			argVals[nfixed] = vt
		}
	} else {
		for i := limit; i < len(argExprs); i++ {
			v, t, err := g.emitExpr(argExprs[i])
			if err != nil {
				return nil, err
			}
			if i < nfixed {
				pt := paramT(i)
				argVals[i] = g.snap(g.coerce(v, t, pt), pt)
			} else if hasVar {
				extras = append(extras, g.snap(g.coerce(v, t, Type{K: KAny}), Type{K: KAny}))
			}
		}
		for i := len(argExprs); i < nfixed; i++ {
			argVals[i] = cDefaultC(paramT(i))
		}
		if hasVar {
			vt := g.newTemp("Tbl*")
			g.line("%s = rt_tbl_new();", vt)
			for i, e := range extras {
				g.line("rt_tbl_set_i(%s, %d, %s);", vt, i+1, e)
			}
			argVals[nfixed] = vt
		}
	}
	return argVals, nil
}

// emitDirectCallRet emits a direct call to a multi-return function, returning
// the Ret temporary and its static position types.
func (g *cgen) emitDirectCallRet(target *FuncInfo, calleeExpr ast.Expr, argExprs []ast.Expr) (string, []Type, error) {
	envArg, err := g.directCallEnv(target, calleeExpr)
	if err != nil {
		return "", nil, err
	}
	argVals, err := g.evalDirectArgs(target, argExprs)
	if err != nil {
		return "", nil, err
	}
	args := append([]string{envArg}, argVals...)
	ret := g.newTemp("Ret")
	g.line("%s = %s(%s);", ret, g.fnCallName(target), strings.Join(args, ", "))
	types := make([]Type, target.ReturnCount)
	for i := range types {
		if i < len(target.ReturnTypes) {
			types[i] = target.ReturnTypes[i]
		} else {
			types[i] = Type{K: KAny}
		}
		if types[i].K == KUnknown || types[i].K == KNil {
			types[i] = Type{K: KAny}
		}
	}
	return ret, types, nil
}

func (g *cgen) emitDirectCall(target *FuncInfo, calleeExpr ast.Expr, argExprs []ast.Expr) (string, Type, error) {
	envArg, err := g.directCallEnv(target, calleeExpr)
	if err != nil {
		return "", Type{}, err
	}
	argVals, err := g.evalDirectArgs(target, argExprs)
	if err != nil {
		return "", Type{}, err
	}
	args := append([]string{envArg}, argVals...)
	retT := target.ReturnType
	if target.Multi {
		ret := g.newTemp("Ret")
		g.line("%s = %s(%s);", ret, g.fnCallName(target), strings.Join(args, ", "))
		firstT := retT
		if firstT.K == KUnknown || firstT.K == KNil {
			firstT = Type{K: KAny}
		}
		v := g.newTemp("Val")
		g.line("%s = rt_ret_at(&%s, 0);", v, ret)
		if firstT.K == KAny {
			return v, Type{K: KAny}, nil
		}
		ct := g.newTemp(cType(firstT))
		g.line("%s = %s;", ct, unboxExpr(v, firstT))
		return ct, firstT, nil
	}
	if retT.K == KNil || retT.K == KUnknown || retT.K == KAny {
		res := g.newTemp("Val")
		g.line("%s = %s(%s);", res, g.fnCallName(target), strings.Join(args, ", "))
		return res, retT, nil
	}
	res := g.newTemp(cType(retT))
	g.line("%s = %s(%s);", res, g.fnCallName(target), strings.Join(args, ", "))
	return res, retT, nil
}

var elemKindCodes = map[string]int{
	"u8": 0, "i8": 1, "u16": 2, "i16": 3, "u32": 4, "i32": 5, "i64": 6, "u64": 7, "f32": 8, "f64": 9,
}

func (g *cgen) emitBuiltinCall(name string, args []ast.Expr, receiver ast.Expr) (string, Type, error) {
	allArgs := make([]ast.Expr, 0, len(args)+1)
	if receiver != nil {
		allArgs = append(allArgs, receiver)
	}
	allArgs = append(allArgs, args...)
	// Builtins that already pack their own argument list through packCallArgs.
	selfPacking := false
	switch name {
	case "print", "select", "table.pack", "string.format", "thread.spawn", "thread.with", "ffi.call", "pcall", "xpcall", "coroutine.resume", "coroutine.yield":
		selfPacking = true
	}
	// When the last argument can expand to multiple values, evaluate every
	// argument eagerly left-to-right once and expose the expanded values
	// through rt_ret_get. Fixed builtins read required positions from the
	// expansion, optional positions use opt(), and variadic builtins pack the
	// whole runtime argument list via packArgs().
	expanded := !selfPacking && len(allArgs) > 0 && g.multiCapable(allArgs[len(allArgs)-1])
	preLast := 0
	var preVals []string
	var preTypes []Type
	preRet := ""
	if expanded {
		preLast = len(allArgs) - 1
		preVals = make([]string, preLast)
		preTypes = make([]Type, preLast)
		for i := 0; i < preLast; i++ {
			v, t, err := g.emitExpr(allArgs[i])
			if err != nil {
				return "", Type{}, err
			}
			preVals[i] = g.snap(v, t)
			preTypes[i] = t
		}
		var err error
		preRet, _, err = g.emitMultiValues(allArgs[preLast])
		if err != nil {
			return "", Type{}, err
		}
	}
	retTemps := map[int]string{}
	retArg := func(idx int) string {
		if v, ok := retTemps[idx]; ok {
			return v
		}
		v := g.newTemp("Val")
		g.line("%s = rt_ret_at(&%s, %d);", v, preRet, idx)
		retTemps[idx] = v
		return v
	}
	// evaluate arguments in order eagerly; every result is snapshotted
	// immediately so later argument side effects cannot change it.
	eval := func(i int) (string, Type, error) {
		if expanded {
			if i < preLast {
				return preVals[i], preTypes[i], nil
			}
			return retArg(i - preLast), Type{K: KAny}, nil
		}
		if i >= len(allArgs) {
			return "", Type{}, fmt.Errorf("type error: %s() missing argument", name)
		}
		v, t, err := g.emitExpr(allArgs[i])
		if err != nil {
			return "", Type{}, err
		}
		return g.snap(v, t), t, nil
	}
	// opt evaluates optional argument i, falling back to def when it is
	// absent. Expanded calls check the runtime return count at position i.
	opt := func(i int, def string, target Type) (string, error) {
		if !expanded {
			if i < len(allArgs) {
				v, t, err := eval(i)
				if err != nil {
					return "", err
				}
				return g.coerce(v, t, target), nil
			}
			return def, nil
		}
		if i < preLast {
			return g.coerce(preVals[i], preTypes[i], target), nil
		}
		idx := i - preLast
		raw := retArg(idx)
		cv := g.coerce(raw, Type{K: KAny}, target)
		res := g.newTemp(cType(target))
		g.line("%s = (%s.n > %d) ? %s : %s;", res, preRet, idx, cv, def)
		return res, nil
	}
	hasArg := func(i int) (bool, string) {
		if !expanded {
			return i < len(allArgs), ""
		}
		if i < preLast {
			return true, ""
		}
		return false, fmt.Sprintf("%s.n > %d", preRet, i-preLast)
	}
	// packArgs builds a bounded Val array of argument values from position
	// from onward (expanding the last argument when applicable).
	packArgs := func(from int) (string, string, error) {
		if !expanded {
			return g.packCallArgs(nil, allArgs[from:], true)
		}
		arr := g.newArray("Val", maxReturnValues)
		cnt := g.newTemp("int")
		g.line("%s = 0;", cnt)
		for i := from; i < preLast; i++ {
			g.line("if (%s >= RT_MAX_RET) rt_die_msg(\"too many arguments (limit 64)\");", cnt)
			g.line("%s[%s++] = %s;", arr, cnt, g.coerce(preVals[i], preTypes[i], Type{K: KAny}))
		}
		retStart := 0
		if from > preLast {
			retStart = from - preLast
		}
		g.line("for (int __ri = %d; __ri < %s.n; __ri++) { if (%s >= RT_MAX_RET) rt_die_msg(\"too many arguments (limit 64)\"); %s[%s++] = rt_ret_get(&%s, __ri); }", retStart, preRet, cnt, arr, cnt, preRet)
		return arr, cnt, nil
	}
	nilVal := func() (string, Type, error) { return "rt_nil()", Type{K: KNil}, nil }
	if res, typ, handled, err := g.emitStdlibBuiltin(stdlibCallCtx{name: name, args: allArgs, eval: eval, opt: opt, packArgs: packArgs, hasArg: hasArg, expanded: expanded}); handled {
		return res, typ, err
	}
	switch name {
	case "require":
		if len(allArgs) != 1 {
			return "", Type{}, fmt.Errorf("type error: require expects 1 argument")
		}
		sl, ok := unwrapParen(allArgs[0]).(*ast.StringLit)
		if !ok {
			return "", Type{}, fmt.Errorf("type error: require expects a string literal module name")
		}
		res := g.newTemp("Val")
		g.line("%s = rt_require(\"%s\", %d);", res, cEscapeBytes(sl.Value), len(sl.Value))
		return res, Type{K: KAny}, nil
	case "__setproto":
		a0, t0, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		a1, t1, err := eval(1)
		if err != nil {
			return "", Type{}, err
		}
		p0 := g.coerce(a0, t0, Type{K: KTable})
		p1 := g.coerce(a1, t1, Type{K: KTable})
		g.line("rt_tbl_setproto(%s, %s);", p0, p1)
		return nilVal()
	case "print":
		arr, cnt, err := g.packCallArgs(nil, allArgs, true)
		if err != nil {
			return "", Type{}, err
		}
		n := g.newTemp("int")
		g.line("%s = %s;", n, cnt)
		g.line("for (int __pi = 0; __pi < %s; __pi++) { if (__pi) rt_print_tab(); rt_print_val(%s[__pi]); }", n, arr)
		g.line("rt_print_nl();")
		return "rt_nil()", Type{K: KNil}, nil
	case "select":
		if len(allArgs) == 0 {
			return "", Type{}, fmt.Errorf("type error: select() missing argument")
		}
		if sl, ok := allArgs[0].(*ast.StringLit); ok && sl.Value == "#" {
			_, cnt, err := g.packCallArgs(nil, allArgs[1:], true)
			if err != nil {
				return "", Type{}, err
			}
			res := g.newTemp("int64_t")
			g.line("%s = (int64_t)(%s);", res, cnt)
			return res, Type{K: KInt}, nil
		}
		iv, it, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		idx := g.coerce(iv, it, Type{K: KAny})
		arr, cnt, err := g.packCallArgs(nil, allArgs[1:], true)
		if err != nil {
			return "", Type{}, err
		}
		ret := g.newTemp("Ret")
		g.line("%s = rt_select_ret(%s, %s, %s);", ret, idx, cnt, arr)
		v := g.newTemp("Val")
		g.line("%s = rt_ret_at(&%s, 0);", v, ret)
		return v, Type{K: KAny}, nil
	case "pcall", "xpcall":
		ret, err := g.emitProtectedRet(name, allArgs)
		if err != nil {
			return "", Type{}, err
		}
		v := g.newTemp("Val")
		g.line("%s = rt_ret_at(&%s, 0);", v, ret)
		return v, Type{K: KAny}, nil
	case "table.unpack":
		evalDef := func(i int) (string, error) {
			return opt(i, "rt_nil()", Type{K: KAny})
		}
		a0, err := evalDef(0)
		if err != nil {
			return "", Type{}, err
		}
		a1, err := evalDef(1)
		if err != nil {
			return "", Type{}, err
		}
		a2, err := evalDef(2)
		if err != nil {
			return "", Type{}, err
		}
		ret := g.newTemp("Ret")
		g.line("%s = rt_tbl_unpack(%s, %s, %s);", ret, a0, a1, a2)
		v := g.newTemp("Val")
		g.line("%s = rt_ret_at(&%s, 0);", v, ret)
		return v, Type{K: KAny}, nil
	case "table.pack":
		arr, cnt, err := g.packCallArgs(nil, allArgs, true)
		if err != nil {
			return "", Type{}, err
		}
		res := g.newTemp("Tbl*")
		g.line("%s = rt_tbl_pack(%s, %s);", res, cnt, arr)
		return res, Type{K: KTable}, nil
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
		// Evaluate the message eagerly (left-to-right) before branching on the
		// condition, matching call argument evaluation semantics.
		msg := ""
		hasMsg := false
		if expanded {
			always, cond := hasArg(1)
			if always {
				mv, mt, err := eval(1)
				if err != nil {
					return "", Type{}, err
				}
				msg = g.snap(g.coerce(mv, mt, Type{K: KAny}), Type{K: KAny})
			} else {
				mv := g.newTemp("Val")
				g.line("%s = (%s) ? rt_ret_at(&%s, %d) : rt_box_str(rt_str_lit(\"assertion failed\", 16));", mv, cond, preRet, 1-preLast)
				msg = mv
			}
			hasMsg = true
		} else if len(allArgs) > 1 {
			mv, mt, err := eval(1)
			if err != nil {
				return "", Type{}, err
			}
			msg = g.snap(g.coerce(mv, mt, Type{K: KAny}), Type{K: KAny})
			hasMsg = true
		}
		c, err := g.condC(v, t)
		if err != nil {
			return "", Type{}, err
		}
		okL := g.newLabel()
		g.line("if (%s) goto L%d;", c, okL)
		if hasMsg {
			g.line("rt_error(%s);", msg)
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
			if name == "rawlen" {
				g.line("%s = (%s)->arrlen;", res, v)
			} else {
				g.line("%s = rt_len_tbl(%s);", res, v)
			}
			return res, Type{K: KInt}, nil
		}
		va := g.coerce(v, t, Type{K: KAny})
		res := g.newTemp("int64_t")
		if name == "rawlen" {
			g.line("%s = rt_rawlen(%s);", res, va)
		} else {
			g.line("%s = rt_len(%s);", res, va)
		}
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
		j, err := opt(2, fmt.Sprintf("rt_len_str(%s)", s), Type{K: KInt})
		if err != nil {
			return "", Type{}, err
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
		i, err := opt(1, "1", Type{K: KInt})
		if err != nil {
			return "", Type{}, err
		}
		res := g.newTemp("int64_t")
		g.line("%s = rt_str_byte(%s, %s);", res, s, i)
		return res, Type{K: KInt}, nil
	case "string.char":
		if expanded {
			arr, cnt, err := packArgs(0)
			if err != nil {
				return "", Type{}, err
			}
			res := g.newTemp("Str*")
			g.line("%s = rt_str_lit(\"\", 0);", res)
			g.line("for (int __ci = 0; __ci < %s; __ci++) { Str* __cb = rt_str_from_byte(rt_unbox_i(%s[__ci])); %s = rt_str_concat(%s, __cb); }", cnt, arr, res, res)
			return res, Type{K: KString}, nil
		}
		// Evaluate every argument left-to-right and snapshot before any range
		// validation or string building can raise an error.
		vals := make([]string, len(allArgs))
		types := make([]Type, len(allArgs))
		for i := range allArgs {
			v, t, err := eval(i)
			if err != nil {
				return "", Type{}, err
			}
			vals[i], types[i] = v, t
		}
		if len(allArgs) == 1 {
			iv := g.coerce(vals[0], types[0], Type{K: KInt})
			res := g.newTemp("Str*")
			g.line("%s = rt_str_from_byte(%s);", res, iv)
			return res, Type{K: KString}, nil
		}
		res := g.newTemp("Str*")
		g.line("%s = rt_str_lit(\"\", 0);", res)
		for i := range allArgs {
			iv := g.coerce(vals[i], types[i], Type{K: KInt})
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
		if expanded {
			arr, cnt, err := packArgs(0)
			if err != nil {
				return "", Type{}, err
			}
			g.line("if (%s < 1) rt_die_msg(\"%s expects arguments\");", cnt, name)
			acc := g.newTemp("Val")
			g.line("%s = %s[0];", acc, arr)
			wantMin := "false"
			if name == "math.min" {
				wantMin = "true"
			}
			g.line("for (int __mi = 1; __mi < %s; __mi++) %s = rt_minmax_checked(%s, %s[__mi], %s, \"%s expects number\");", cnt, acc, acc, arr, wantMin, name)
			ts := make([]Type, len(allArgs))
			for i, a := range allArgs {
				ts[i] = g.r.exprType(g.curFn, a)
			}
			rt := builtinReturn(name, ts)
			if rt.K == KAny || rt.K == KUnknown || rt.K == KNil {
				return acc, Type{K: KAny}, nil
			}
			ct := g.newTemp(cType(rt))
			g.line("%s = %s;", ct, g.coerce(acc, Type{K: KAny}, rt))
			return ct, rt, nil
		}
		if len(allArgs) == 0 {
			return "", Type{}, fmt.Errorf("type error: %s expects arguments", name)
		}
		// Evaluate and snapshot every argument before comparing (eager
		// left-to-right evaluation, errors only after all arguments ran).
		vals := make([]string, len(allArgs))
		types := make([]Type, len(allArgs))
		for i := range allArgs {
			vi, ti, err := eval(i)
			if err != nil {
				return "", Type{}, err
			}
			vals[i], types[i] = vi, ti
		}
		resT := types[0]
		for i := 1; i < len(types); i++ {
			ti := types[i]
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
			wantMin := "false"
			if name == "math.min" {
				wantMin = "true"
			}
			for i := 1; i < len(vals); i++ {
				vi := g.snap(g.coerce(vals[i], types[i], Type{K: KAny}), Type{K: KAny})
				acc = g.tempValue(fmt.Sprintf("rt_minmax_checked(%s, %s, %s, \"%s expects number\")", acc, vi, wantMin, name), Type{K: KAny})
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
		comp, err := opt(1, "rt_nil()", Type{K: KAny})
		if err != nil {
			return "", Type{}, err
		}
		g.line("rt_tbl_sort(%s, %s);", tbl, comp)
		return nilVal()
	case "string.format":
		fv, ft, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		fmtStr := g.coerce(fv, ft, Type{K: KString})
		var rest []ast.Expr
		if len(allArgs) > 1 {
			rest = allArgs[1:]
		}
		arr, cnt, err := g.packCallArgs(nil, rest, true)
		if err != nil {
			return "", Type{}, err
		}
		res := g.newTemp("Str*")
		g.line("%s = rt_str_format(%s, (int)(%s), %s);", res, fmtStr, cnt, arr)
		return res, Type{K: KString}, nil
	case "table.insert":
		tv, tt, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		tbl := g.coerce(tv, tt, Type{K: KTable})
		if expanded {
			arr, cnt, err := packArgs(1)
			if err != nil {
				return "", Type{}, err
			}
			g.line("if (%s == 1) rt_tbl_insert(%s, %s[0]);", cnt, tbl, arr)
			g.line("else if (%s == 2) rt_tbl_insert_at(%s, %s[1], rt_unbox_i(%s[0]));", cnt, tbl, arr, arr)
			g.line("else rt_die_msg(\"table.insert expects 2..3 arguments\");")
			return nilVal()
		}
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
		if expanded {
			always, cond := hasArg(1)
			if always {
				pos, err := opt(1, "1", Type{K: KInt})
				if err != nil {
					return "", Type{}, err
				}
				g.line("%s = rt_tbl_remove_at(%s, %s);", res, tbl, pos)
			} else {
				g.line("if (%s) %s = rt_tbl_remove_at(%s, rt_unbox_i(%s)); else %s = rt_tbl_remove(%s);", cond, res, tbl, retArg(1-preLast), res, tbl)
			}
			return res, Type{K: KAny}, nil
		}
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
		if expanded {
			sep, err := opt(1, "rt_nil()", Type{K: KAny})
			if err != nil {
				return "", Type{}, err
			}
			res := g.newTemp("Str*")
			g.line("%s = rt_tbl_concat_opt(%s, %s);", res, tbl, sep)
			return res, Type{K: KString}, nil
		}
		if len(allArgs) > 1 {
			sv, st, err := eval(1)
			if err != nil {
				return "", Type{}, err
			}
			if st.K == KNil {
				sep := g.strLit("")
				res := g.newTemp("Str*")
				g.line("%s = rt_tbl_concat(%s, %s);", res, tbl, sep)
				return res, Type{K: KString}, nil
			}
			if st.K == KString {
				sep := g.coerce(sv, st, Type{K: KString})
				res := g.newTemp("Str*")
				g.line("%s = rt_tbl_concat(%s, %s);", res, tbl, sep)
				return res, Type{K: KString}, nil
			}
			sepAny := g.snap(g.coerce(sv, st, Type{K: KAny}), Type{K: KAny})
			res := g.newTemp("Str*")
			g.line("%s = rt_tbl_concat_opt(%s, %s);", res, tbl, sepAny)
			return res, Type{K: KString}, nil
		}
		sep := g.strLit("")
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
		x1, err := opt(1, "rt_nil()", Type{K: KAny})
		if err != nil {
			return "", Type{}, err
		}
		res := g.newTemp("Val")
		g.line("%s = rt_io_read(%s, %s);", res, x0, x1)
		return res, Type{K: KAny}, nil
	case "io.write":
		if expanded {
			a0, t0, err := eval(0)
			if err != nil {
				return "", Type{}, err
			}
			fh := g.snap(g.coerce(a0, t0, Type{K: KAny}), Type{K: KAny})
			arr, cnt, err := packArgs(1)
			if err != nil {
				return "", Type{}, err
			}
			last := g.newTemp("Val")
			g.line("%s = rt_box_bool(true);", last)
			g.line("for (int __wi = 0; __wi < %s; __wi++) { %s = rt_io_writestr(%s, %s[__wi]); }", cnt, last, fh, arr)
			bres := g.newTemp("bool")
			g.line("%s = rt_unbox_b(%s);", bres, last)
			return bres, Type{K: KBool}, nil
		}
		// Evaluate and snapshot the handle and every value before writing.
		a0, t0, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		fh := g.snap(g.coerce(a0, t0, Type{K: KAny}), Type{K: KAny})
		vals := make([]string, 0, len(allArgs)-1)
		for i := 1; i < len(allArgs); i++ {
			av, at, err := eval(i)
			if err != nil {
				return "", Type{}, err
			}
			vals = append(vals, g.snap(g.coerce(av, at, Type{K: KAny}), Type{K: KAny}))
		}
		last := ""
		for _, xa := range vals {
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
		case "os.getcwd":
			return vres, Type{K: KAny}, nil
		case "os.platform":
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
		x0, err := opt(0, "rt_nil()", Type{K: KAny})
		if err != nil {
			return "", Type{}, err
		}
		g.line("rt_os_exit(%s);", x0)
		return "rt_nil()", Type{K: KNil}, nil
	case "ffi.call_i", "ffi.call_d":
		fnVal, fnT, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		fnAny := g.coerce(fnVal, fnT, Type{K: KAny})
		if expanded {
			arr, cnt, err := packArgs(1)
			if err != nil {
				return "", Type{}, err
			}
			res := g.newTemp("Val")
			cname := "rt_ffi_call_i"
			if name == "ffi.call_d" {
				cname = "rt_ffi_call_d"
			}
			g.line("%s = %s(%s, (int)(%s), %s);", res, cname, fnAny, cnt, arr)
			return res, Type{K: KAny}, nil
		}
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
	case "rawget":
		tv, tt, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		tbl := g.coerce(tv, tt, Type{K: KTable})
		kv, kt, err := eval(1)
		if err != nil {
			return "", Type{}, err
		}
		ka := g.coerce(kv, kt, Type{K: KAny})
		res := g.newTemp("Val")
		g.line("%s = rt_tbl_get_raw(%s, %s);", res, tbl, ka)
		return res, Type{K: KAny}, nil
	case "rawset":
		tv, tt, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		tbl := g.coerce(tv, tt, Type{K: KTable})
		kv, kt, err := eval(1)
		if err != nil {
			return "", Type{}, err
		}
		vv, vt, err := eval(2)
		if err != nil {
			return "", Type{}, err
		}
		ka := g.coerce(kv, kt, Type{K: KAny})
		va := g.coerce(vv, vt, Type{K: KAny})
		g.line("rt_tbl_set_raw(%s, %s, %s);", tbl, ka, va)
		return nilVal()
	case "setmetatable":
		tv, tt, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		mv, mt, err := eval(1)
		if err != nil {
			return "", Type{}, err
		}
		res := g.newTemp("Val")
		g.line("%s = rt_setmetatable(%s, %s);", res, g.coerce(tv, tt, Type{K: KAny}), g.coerce(mv, mt, Type{K: KAny}))
		if tt.K == KTable {
			out := g.newTemp("Tbl*")
			g.line("%s = rt_unbox_t(%s);", out, res)
			return out, Type{K: KTable}, nil
		}
		return res, Type{K: KAny}, nil
	case "getmetatable":
		v, t, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		res := g.newTemp("Val")
		g.line("%s = rt_getmetatable(%s);", res, g.coerce(v, t, Type{K: KAny}))
		return res, Type{K: KAny}, nil
	case "implements":
		av, at, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		bv, bt, err := eval(1)
		if err != nil {
			return "", Type{}, err
		}
		res := g.newTemp("Val")
		g.line("%s = rt_iface_check(%s, %s);", res, g.coerce(av, at, Type{K: KAny}), g.coerce(bv, bt, Type{K: KAny}))
		b := g.newTemp("bool")
		g.line("%s = rt_unbox_b(%s);", b, res)
		return b, Type{K: KBool}, nil
	case "table.weak":
		tv, tt, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		mv, mt, err := eval(1)
		if err != nil {
			return "", Type{}, err
		}
		res := g.newTemp("Val")
		g.line("%s = rt_tbl_weak(%s, %s);", res, g.coerce(tv, tt, Type{K: KAny}), g.coerce(mv, mt, Type{K: KAny}))
		out := g.newTemp("Tbl*")
		g.line("%s = rt_unbox_t(%s);", out, res)
		return out, Type{K: KTable}, nil
	case "table.weakmode":
		v, t, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		res := g.newTemp("Val")
		g.line("%s = rt_tbl_weakmode(%s);", res, g.coerce(v, t, Type{K: KAny}))
		return res, Type{K: KAny}, nil
	case "string.split":
		sv, st, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		sepv, sept, err := eval(1)
		if err != nil {
			return "", Type{}, err
		}
		s0 := g.coerce(sv, st, Type{K: KString})
		s1 := g.coerce(sepv, sept, Type{K: KString})
		res := g.newTemp("Tbl*")
		g.line("%s = rt_str_split(%s, %s);", res, s0, s1)
		return res, Type{K: KTable}, nil
	case "string.trim":
		sv, st, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		s0 := g.coerce(sv, st, Type{K: KString})
		res := g.newTemp("Str*")
		has, cond := hasArg(1)
		if !has {
			g.line("%s = rt_str_trim(%s, NULL);", res, s0)
		} else if cond != "" {
			cv, _, err := eval(1)
			if err != nil {
				return "", Type{}, err
			}
			chars := g.coerce(cv, Type{K: KAny}, Type{K: KAny})
			g.line("%s = rt_str_trim_opt(%s, %s);", res, s0, chars)
		} else {
			cv, ct, err := eval(1)
			if err != nil {
				return "", Type{}, err
			}
			if ct.K == KNil {
				g.line("%s = rt_str_trim(%s, NULL);", res, s0)
			} else if ct.K == KString {
				chars := g.coerce(cv, ct, Type{K: KString})
				g.line("%s = rt_str_trim(%s, %s);", res, s0, chars)
			} else {
				chars := g.coerce(cv, ct, Type{K: KAny})
				g.line("%s = rt_str_trim_opt(%s, %s);", res, s0, chars)
			}
		}
		return res, Type{K: KString}, nil
	case "string.starts_with", "string.ends_with", "string.contains":
		av, at, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		bv, bt, err := eval(1)
		if err != nil {
			return "", Type{}, err
		}
		a0 := g.coerce(av, at, Type{K: KString})
		a1 := g.coerce(bv, bt, Type{K: KString})
		res := g.newTemp("bool")
		fn := map[string]string{"string.starts_with": "rt_str_starts", "string.ends_with": "rt_str_ends", "string.contains": "rt_str_contains"}[name]
		g.line("%s = %s(%s, %s);", res, fn, a0, a1)
		return res, Type{K: KBool}, nil
	case "string.replace":
		var ss [3]string
		for i := 0; i < 3; i++ {
			v, t, err := eval(i)
			if err != nil {
				return "", Type{}, err
			}
			ss[i] = g.coerce(v, t, Type{K: KString})
		}
		res := g.newTemp("Str*")
		g.line("%s = rt_str_replace(%s, %s, %s);", res, ss[0], ss[1], ss[2])
		return res, Type{K: KString}, nil
	case "string.pad_left", "string.pad_right":
		sv, st, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		s0 := g.coerce(sv, st, Type{K: KString})
		wv, wt, err := eval(1)
		if err != nil {
			return "", Type{}, err
		}
		width := g.toInt64(wv, wt)
		pad, err := opt(2, g.strLit(""), Type{K: KString})
		if err != nil {
			return "", Type{}, err
		}
		res := g.newTemp("Str*")
		left := "true"
		if name == "string.pad_right" {
			left = "false"
		}
		g.line("%s = rt_str_pad(%s, %s, %s, %s);", res, s0, width, pad, left)
		return res, Type{K: KString}, nil
	case "string.hex":
		sv, st, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		s0 := g.coerce(sv, st, Type{K: KString})
		res := g.newTemp("Str*")
		g.line("%s = rt_str_hex(%s);", res, s0)
		return res, Type{K: KString}, nil
	case "string.unhex":
		sv, st, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		s0 := g.coerce(sv, st, Type{K: KString})
		res := g.newTemp("Val")
		g.line("%s = rt_str_unhex(%s);", res, s0)
		return res, Type{K: KAny}, nil
	case "math.atan2", "math.hypot":
		av, at, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		bv, bt, err := eval(1)
		if err != nil {
			return "", Type{}, err
		}
		a0 := g.toDouble(av, at)
		a1 := g.toDouble(bv, bt)
		res := g.newTemp("double")
		fn := "atan2"
		if name == "math.hypot" {
			fn = "hypot"
		}
		g.line("%s = %s(%s, %s);", res, fn, a0, a1)
		return res, Type{K: KFloat}, nil
	case "math.log2", "math.log10", "math.cbrt":
		av, at, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		a0 := g.toDouble(av, at)
		res := g.newTemp("double")
		fn := strings.TrimPrefix(name, "math.")
		g.line("%s = %s(%s);", res, fn, a0)
		return res, Type{K: KFloat}, nil
	case "math.clamp", "math.lerp":
		var vs [3]string
		for i := 0; i < 3; i++ {
			v, t, err := eval(i)
			if err != nil {
				return "", Type{}, err
			}
			vs[i] = g.coerce(v, t, Type{K: KAny})
		}
		res := g.newTemp("Val")
		fn := "rt_math_clamp"
		if name == "math.lerp" {
			fn = "rt_math_lerp"
		}
		g.line("%s = %s(%s, %s, %s);", res, fn, vs[0], vs[1], vs[2])
		if name == "math.lerp" {
			d := g.newTemp("double")
			g.line("%s = rt_unbox_f(%s);", d, res)
			return d, Type{K: KFloat}, nil
		}
		return res, Type{K: KAny}, nil
	case "math.isnan", "math.isinf":
		av, at, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		a0 := g.toDouble(av, at)
		res := g.newTemp("bool")
		fn := "isnan"
		if name == "math.isinf" {
			fn = "isinf"
		}
		g.line("%s = %s(%s) != 0;", res, fn, a0)
		return res, Type{K: KBool}, nil
	case "table.clone", "table.keys", "table.values":
		tv, tt, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		tbl := g.coerce(tv, tt, Type{K: KTable})
		res := g.newTemp("Tbl*")
		fn := map[string]string{"table.clone": "rt_tbl_clone", "table.keys": "rt_tbl_keys", "table.values": "rt_tbl_values"}[name]
		g.line("%s = %s(%s);", res, fn, tbl)
		return res, Type{K: KTable}, nil
	case "table.contains":
		tv, tt, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		tbl := g.coerce(tv, tt, Type{K: KTable})
		vv, vt, err := eval(1)
		if err != nil {
			return "", Type{}, err
		}
		va := g.coerce(vv, vt, Type{K: KAny})
		res := g.newTemp("bool")
		g.line("%s = rt_tbl_contains(%s, %s);", res, tbl, va)
		return res, Type{K: KBool}, nil
	case "table.index_of":
		tv, tt, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		tbl := g.coerce(tv, tt, Type{K: KTable})
		vv, vt, err := eval(1)
		if err != nil {
			return "", Type{}, err
		}
		va := g.coerce(vv, vt, Type{K: KAny})
		res := g.newTemp("Val")
		g.line("%s = rt_tbl_index_of(%s, %s);", res, tbl, va)
		return res, Type{K: KAny}, nil
	case "table.reverse":
		tv, tt, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		tbl := g.coerce(tv, tt, Type{K: KTable})
		g.line("rt_tbl_reverse(%s);", tbl)
		return nilVal()
	case "table.slice":
		tv, tt, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		tbl := g.coerce(tv, tt, Type{K: KTable})
		iv, err := opt(1, "rt_nil()", Type{K: KAny})
		if err != nil {
			return "", Type{}, err
		}
		jv, err := opt(2, "rt_nil()", Type{K: KAny})
		if err != nil {
			return "", Type{}, err
		}
		res := g.newTemp("Tbl*")
		g.line("%s = rt_tbl_slice(%s, %s, %s);", res, tbl, iv, jv)
		return res, Type{K: KTable}, nil
	case "table.map", "table.filter":
		tv, tt, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		tbl := g.coerce(tv, tt, Type{K: KTable})
		fv, ft, err := eval(1)
		if err != nil {
			return "", Type{}, err
		}
		fnVal := g.coerce(fv, ft, Type{K: KAny})
		res := g.newTemp("Tbl*")
		fn := "rt_tbl_map"
		if name == "table.filter" {
			fn = "rt_tbl_filter"
		}
		g.line("%s = %s(%s, %s);", res, fn, tbl, fnVal)
		return res, Type{K: KTable}, nil
	case "table.reduce":
		tv, tt, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		tbl := g.coerce(tv, tt, Type{K: KTable})
		fv, ft, err := eval(1)
		if err != nil {
			return "", Type{}, err
		}
		fnVal := g.coerce(fv, ft, Type{K: KAny})
		initVal, err := opt(2, "rt_nil()", Type{K: KAny})
		if err != nil {
			return "", Type{}, err
		}
		res := g.newTemp("Val")
		g.line("%s = rt_tbl_reduce(%s, %s, %s);", res, tbl, fnVal, initVal)
		return res, Type{K: KAny}, nil
	case "os.mkdir", "os.listdir", "os.timestamp":
		if name == "os.timestamp" {
			res := g.newTemp("Val")
			g.line("%s = rt_os_timestamp();", res)
			i := g.newTemp("int64_t")
			g.line("%s = rt_unbox_i(%s);", i, res)
			return i, Type{K: KInt}, nil
		}
		pv, pt, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		pa := g.coerce(pv, pt, Type{K: KAny})
		res := g.newTemp("Val")
		if name == "os.mkdir" {
			g.line("%s = rt_os_mkdir(%s);", res, pa)
			b := g.newTemp("bool")
			g.line("%s = rt_unbox_b(%s);", b, res)
			return b, Type{K: KBool}, nil
		}
		g.line("%s = rt_os_listdir(%s);", res, pa)
		return res, Type{K: KAny}, nil
	case "io.exists", "io.size", "io.appendfile":
		av, at, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		pa := g.coerce(av, at, Type{K: KAny})
		if name == "io.appendfile" {
			bv, bt, err := eval(1)
			if err != nil {
				return "", Type{}, err
			}
			ba := g.coerce(bv, bt, Type{K: KAny})
			res := g.newTemp("Val")
			g.line("%s = rt_io_appendfile(%s, %s);", res, pa, ba)
			b := g.newTemp("bool")
			g.line("%s = rt_unbox_b(%s);", b, res)
			return b, Type{K: KBool}, nil
		}
		res := g.newTemp("Val")
		if name == "io.exists" {
			g.line("%s = rt_io_exists(%s);", res, pa)
			b := g.newTemp("bool")
			g.line("%s = rt_unbox_b(%s);", b, res)
			return b, Type{K: KBool}, nil
		}
		g.line("%s = rt_io_size(%s);", res, pa)
		return res, Type{K: KAny}, nil
	case "gc.collect", "gc.step", "gc.count", "gc.stats", "gc.pause", "gc.resume", "gc.is_paused", "gc.threshold":
		op := strings.TrimPrefix(name, "gc.")
		arg := "rt_nil()"
		if name == "gc.threshold" {
			v, err := opt(0, "rt_nil()", Type{K: KAny})
			if err != nil {
				return "", Type{}, err
			}
			arg = v
		}
		res := g.newTemp("Val")
		g.line("%s = rt_gc_api(rt_box_str(%s), %s);", res, g.strLit(op), arg)
		switch name {
		case "gc.collect", "gc.step", "gc.is_paused":
			b := g.newTemp("bool")
			g.line("%s = rt_unbox_b(%s);", b, res)
			return b, Type{K: KBool}, nil
		case "gc.count", "gc.threshold":
			i := g.newTemp("int64_t")
			g.line("%s = rt_unbox_i(%s);", i, res)
			return i, Type{K: KInt}, nil
		case "gc.stats":
			tb := g.newTemp("Tbl*")
			g.line("%s = rt_unbox_t(%s);", tb, res)
			return tb, Type{K: KTable}, nil
		}
		return nilVal()
	case "buffer.new", "buffer.from_string", "buffer.slice":
		render := func(args []string) (string, Type, error) {
			res := g.newTemp("Val")
			fn := map[string]string{"buffer.new": "rt_buffer_new", "buffer.from_string": "rt_buffer_from_string", "buffer.slice": "rt_buffer_slice"}[name]
			if name == "buffer.new" {
				v0, t0, err := eval(0)
				if err != nil {
					return "", Type{}, err
				}
				a0 := g.coerce(v0, t0, Type{K: KAny})
				fill, err := opt(1, "rt_nil()", Type{K: KAny})
				if err != nil {
					return "", Type{}, err
				}
				g.line("%s = %s(%s, %s);", res, fn, a0, fill)
			} else if name == "buffer.from_string" {
				v0, t0, err := eval(0)
				if err != nil {
					return "", Type{}, err
				}
				g.line("%s = %s(%s);", res, fn, g.coerce(v0, t0, Type{K: KAny}))
			} else {
				v0, t0, err := eval(0)
				if err != nil {
					return "", Type{}, err
				}
				off, err := opt(1, "rt_nil()", Type{K: KAny})
				if err != nil {
					return "", Type{}, err
				}
				ln, err := opt(2, "rt_nil()", Type{K: KAny})
				if err != nil {
					return "", Type{}, err
				}
				g.line("%s = %s(%s, %s, %s);", res, fn, g.coerce(v0, t0, Type{K: KAny}), off, ln)
			}
			return res, Type{K: KAny}, nil
		}
		return render(nil)
	case "buffer.to_string":
		bv, bt, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		off, err := opt(1, "rt_nil()", Type{K: KAny})
		if err != nil {
			return "", Type{}, err
		}
		ln, err := opt(2, "rt_nil()", Type{K: KAny})
		if err != nil {
			return "", Type{}, err
		}
		res := g.newTemp("Val")
		g.line("%s = rt_buffer_to_string(%s, %s, %s);", res, g.coerce(bv, bt, Type{K: KAny}), off, ln)
		s := g.newTemp("Str*")
		g.line("%s = rt_unbox_s(%s);", s, res)
		return s, Type{K: KString}, nil
	case "buffer.len":
		bv, bt, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		ba := g.coerce(bv, bt, Type{K: KAny})
		res := g.newTemp("int64_t")
		g.line("%s = rt_unbox_buf(%s)->len;", res, ba)
		return res, Type{K: KInt}, nil
	case "buffer.fill":
		bv, bt, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		vv, vt, err := eval(1)
		if err != nil {
			return "", Type{}, err
		}
		off, err := opt(2, "rt_nil()", Type{K: KAny})
		if err != nil {
			return "", Type{}, err
		}
		ln, err := opt(3, "rt_nil()", Type{K: KAny})
		if err != nil {
			return "", Type{}, err
		}
		g.line("rt_buffer_fill(%s, %s, %s, %s);", g.coerce(bv, bt, Type{K: KAny}), g.coerce(vv, vt, Type{K: KAny}), off, ln)
		return nilVal()
	case "buffer.copy":
		var a [5]string
		for i := 0; i < 5; i++ {
			v, t, err := eval(i)
			if err != nil {
				return "", Type{}, err
			}
			a[i] = g.coerce(v, t, Type{K: KAny})
		}
		g.line("rt_buffer_copy(%s, %s, %s, %s, %s);", a[0], a[1], a[2], a[3], a[4])
		return nilVal()
	case "thread.spawn":
		fv, ft, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		fnVal := g.coerce(fv, ft, Type{K: KAny})
		var rest []ast.Expr
		if len(allArgs) > 1 {
			rest = allArgs[1:]
		}
		arr, cnt, err := g.packCallArgs(nil, rest, true)
		if err != nil {
			return "", Type{}, err
		}
		res := g.newTemp("Val")
		g.line("%s = rt_thread_spawn_impl(%s, (int)(%s), %s);", res, fnVal, cnt, arr)
		return res, Type{K: KAny}, nil
	case "thread.join":
		tv, tt, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		ta := g.coerce(tv, tt, Type{K: KAny})
		res := g.newTemp("Val")
		g.line("%s = rt_thread_join_first(%s);", res, ta)
		return res, Type{K: KAny}, nil
	case "thread.detach", "thread.is_done", "thread.lock", "thread.unlock", "thread.close", "thread.is_closed", "thread.recv", "thread.try_recv", "thread.send":
		if name == "thread.send" {
			cv, ct, err := eval(0)
			if err != nil {
				return "", Type{}, err
			}
			vv, vt, err := eval(1)
			if err != nil {
				return "", Type{}, err
			}
			g.line("rt_channel_send(%s, %s);", g.coerce(cv, ct, Type{K: KAny}), g.coerce(vv, vt, Type{K: KAny}))
			return nilVal()
		}
		av, at, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		aa := g.coerce(av, at, Type{K: KAny})
		res := g.newTemp("Val")
		switch name {
		case "thread.detach":
			g.line("%s = rt_thread_detach(%s);", res, aa)
		case "thread.is_done":
			g.line("%s = rt_thread_is_done(%s);", res, aa)
		case "thread.lock":
			g.line("%s = rt_thread_lock(%s);", res, aa)
		case "thread.unlock":
			g.line("%s = rt_thread_unlock(%s);", res, aa)
		case "thread.close":
			g.line("%s = rt_channel_close(%s);", res, aa)
		case "thread.is_closed":
			g.line("%s = rt_channel_is_closed(%s);", res, aa)
		case "thread.recv":
			g.line("%s = rt_channel_recv(%s);", res, aa)
		case "thread.try_recv":
			g.line("%s = rt_channel_try_recv(%s);", res, aa)
		}
		if name == "thread.is_done" || name == "thread.is_closed" {
			b := g.newTemp("bool")
			g.line("%s = rt_unbox_b(%s);", b, res)
			return b, Type{K: KBool}, nil
		}
		if name == "thread.detach" || name == "thread.lock" || name == "thread.unlock" || name == "thread.close" {
			return nilVal()
		}
		return res, Type{K: KAny}, nil
	case "thread.yield", "thread.sleep", "thread.id", "thread.count", "thread.mutex", "thread.channel":
		switch name {
		case "thread.yield":
			g.line("rt_thread_yield();")
			return nilVal()
		case "thread.sleep":
			v, t, err := eval(0)
			if err != nil {
				return "", Type{}, err
			}
			g.line("rt_thread_sleep_ms(%s);", g.coerce(v, t, Type{K: KAny}))
			return nilVal()
		case "thread.id":
			d := g.newTemp("Val")
			g.line("%s = rt_thread_id();", d)
			i := g.newTemp("int64_t")
			g.line("%s = rt_unbox_i(%s);", i, d)
			return i, Type{K: KInt}, nil
		case "thread.count":
			d := g.newTemp("Val")
			g.line("%s = rt_thread_count();", d)
			i := g.newTemp("int64_t")
			g.line("%s = rt_unbox_i(%s);", i, d)
			return i, Type{K: KInt}, nil
		case "thread.mutex":
			d := g.newTemp("Val")
			g.line("%s = rt_thread_mutex_new();", d)
			return d, Type{K: KAny}, nil
		case "thread.channel":
			capv, err := opt(0, "rt_nil()", Type{K: KAny})
			if err != nil {
				return "", Type{}, err
			}
			d := g.newTemp("Val")
			g.line("%s = rt_channel_new(%s);", d, capv)
			return d, Type{K: KAny}, nil
		}
	case "thread.with":
		mv, mt, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		fv, ft, err := eval(1)
		if err != nil {
			return "", Type{}, err
		}
		var rest []ast.Expr
		if len(allArgs) > 2 {
			rest = allArgs[2:]
		}
		arr, cnt, err := g.packCallArgs(nil, rest, true)
		if err != nil {
			return "", Type{}, err
		}
		res := g.newTemp("Val")
		g.line("%s = rt_thread_with(%s, %s, (int)(%s), %s);", res, g.coerce(mv, mt, Type{K: KAny}), g.coerce(fv, ft, Type{K: KAny}), cnt, arr)
		return res, Type{K: KAny}, nil
	case "debug.traceback":
		res := g.newTemp("Str*")
		always, cond := hasArg(0)
		if always {
			mv, mt, err := eval(0)
			if err != nil {
				return "", Type{}, err
			}
			g.line("%s = rt_debug_traceback_str(%s, 1);", res, g.coerce(mv, mt, Type{K: KAny}))
		} else if cond != "" {
			msg := g.newTemp("Val")
			g.line("%s = (%s) ? rt_ret_at(&%s, 0) : rt_nil();", msg, cond, preRet)
			g.line("%s = rt_debug_traceback_str(%s, (int)(%s));", res, msg, cond)
		} else {
			g.line("%s = rt_debug_traceback_str(rt_nil(), 0);", res)
		}
		return res, Type{K: KString}, nil
	case "debug.getinfo":
		lv, err := opt(0, "rt_box_int(1)", Type{K: KAny})
		if err != nil {
			return "", Type{}, err
		}
		res := g.newTemp("Val")
		g.line("%s = rt_debug_getinfo(%s);", res, lv)
		return res, Type{K: KAny}, nil
	case "ffi.call":
		fv, ft, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		sv, st, err := eval(1)
		if err != nil {
			return "", Type{}, err
		}
		fnAny := g.coerce(fv, ft, Type{K: KAny})
		sigAny := g.coerce(sv, st, Type{K: KAny})
		var rest []ast.Expr
		if len(allArgs) > 2 {
			rest = allArgs[2:]
		}
		arr, cnt, err := g.packCallArgs(nil, rest, true)
		if err != nil {
			return "", Type{}, err
		}
		res := g.newTemp("Val")
		g.line("%s = rt_ffi_call_generic(%s, %s, (int)(%s), %s);", res, fnAny, sigAny, cnt, arr)
		return res, Type{K: KAny}, nil
	case "ffi.callback":
		av, at, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		bv, bt, err := eval(1)
		if err != nil {
			return "", Type{}, err
		}
		res := g.newTemp("Val")
		g.line("%s = rt_ffi_callback(%s, %s);", res, g.coerce(av, at, Type{K: KAny}), g.coerce(bv, bt, Type{K: KAny}))
		return res, Type{K: KAny}, nil
	case "ffi.free_callback":
		pv, pt, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		b := g.newTemp("bool")
		g.line("%s = rt_unbox_b(rt_ffi_free_callback(%s));", b, g.coerce(pv, pt, Type{K: KAny}))
		return b, Type{K: KBool}, nil
	case "coroutine.create":
		fv, ft, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		res := g.newTemp("Val")
		g.line("%s = rt_co_create(%s);", res, g.coerce(fv, ft, Type{K: KAny}))
		return res, Type{K: KAny}, nil
	case "coroutine.wrap":
		fv, ft, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		res := g.newTemp("Val")
		g.line("%s = rt_co_wrap(%s);", res, g.coerce(fv, ft, Type{K: KAny}))
		return res, Type{K: KAny}, nil
	case "coroutine.status":
		cv, ct, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		s := g.newTemp("Str*")
		g.line("%s = rt_co_status_str(%s);", s, g.coerce(cv, ct, Type{K: KAny}))
		return s, Type{K: KString}, nil
	case "coroutine.isyieldable":
		res := g.newTemp("Val")
		g.line("%s = rt_co_isyieldable();", res)
		b := g.newTemp("bool")
		g.line("%s = rt_unbox_b(%s);", b, res)
		return b, Type{K: KBool}, nil
	case "coroutine.resume", "coroutine.yield", "coroutine.running":
		ret, err := g.emitCoroutineRet(name, allArgs)
		if err != nil {
			return "", Type{}, err
		}
		v := g.newTemp("Val")
		g.line("%s = rt_ret_at(&%s, 0);", v, ret)
		return v, Type{K: KAny}, nil
	case "ffi.ptr_add", "ffi.ptr_diff":
		av, at, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		bv, bt, err := eval(1)
		if err != nil {
			return "", Type{}, err
		}
		a0 := g.coerce(av, at, Type{K: KAny})
		a1 := g.coerce(bv, bt, Type{K: KAny})
		res := g.newTemp("Val")
		if name == "ffi.ptr_add" {
			g.line("%s = rt_ffi_ptr_add(%s, %s);", res, a0, a1)
			return res, Type{K: KAny}, nil
		}
		g.line("%s = rt_ffi_ptr_diff(%s, %s);", res, a0, a1)
		i := g.newTemp("int64_t")
		g.line("%s = rt_unbox_i(%s);", i, res)
		return i, Type{K: KInt}, nil
	case "ffi.alloc", "ffi.free", "ffi.errno", "ffi.string":
		switch name {
		case "ffi.errno":
			d := g.newTemp("Val")
			g.line("%s = rt_ffi_errno_get();", d)
			i := g.newTemp("int64_t")
			g.line("%s = rt_unbox_i(%s);", i, d)
			return i, Type{K: KInt}, nil
		case "ffi.alloc", "ffi.free":
			v, t, err := eval(0)
			if err != nil {
				return "", Type{}, err
			}
			va := g.coerce(v, t, Type{K: KAny})
			res := g.newTemp("Val")
			fn := "rt_ffi_alloc"
			if name == "ffi.free" {
				fn = "rt_ffi_free"
			}
			g.line("%s = %s(%s);", res, fn, va)
			if name == "ffi.free" {
				return nilVal()
			}
			return res, Type{K: KAny}, nil
		case "ffi.string":
			v, t, err := eval(0)
			if err != nil {
				return "", Type{}, err
			}
			ln, err := opt(1, "rt_nil()", Type{K: KAny})
			if err != nil {
				return "", Type{}, err
			}
			res := g.newTemp("Val")
			g.line("%s = rt_ffi_string(%s, %s);", res, g.coerce(v, t, Type{K: KAny}), ln)
			return res, Type{K: KAny}, nil
		}
	case "ffi.read_u8", "ffi.read_i8", "ffi.read_u16", "ffi.read_i16", "ffi.read_u32", "ffi.read_i32", "ffi.read_i64", "ffi.read_f32", "ffi.read_f64":
		suffix := strings.TrimPrefix(name, "ffi.read_")
		kind := elemKindCodes[suffix]
		pv, pt, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		off, err := opt(1, "rt_nil()", Type{K: KAny})
		if err != nil {
			return "", Type{}, err
		}
		res := g.newTemp("Val")
		g.line("%s = rt_ffi_read(%s, %s, %d);", res, g.coerce(pv, pt, Type{K: KAny}), off, kind)
		return res, Type{K: KAny}, nil
	case "ffi.write_u8", "ffi.write_i8", "ffi.write_u16", "ffi.write_i16", "ffi.write_u32", "ffi.write_i32", "ffi.write_i64", "ffi.write_f32", "ffi.write_f64":
		suffix := strings.TrimPrefix(name, "ffi.write_")
		kind := elemKindCodes[suffix]
		pv, pt, err := eval(0)
		if err != nil {
			return "", Type{}, err
		}
		vv, vt, err := eval(1)
		if err != nil {
			return "", Type{}, err
		}
		off, err := opt(2, "rt_nil()", Type{K: KAny})
		if err != nil {
			return "", Type{}, err
		}
		g.line("rt_ffi_write(%s, %s, %s, %d);", g.coerce(pv, pt, Type{K: KAny}), g.coerce(vv, vt, Type{K: KAny}), off, kind)
		return nilVal()
	default:
		if strings.HasPrefix(name, "buffer.get_") || strings.HasPrefix(name, "buffer.set_") {
			isSet := strings.HasPrefix(name, "buffer.set_")
			suffix := strings.TrimPrefix(strings.TrimPrefix(name, "buffer.get_"), "buffer.set_")
			kind := elemKindCodes[suffix]
			bv, bt, err := eval(0)
			if err != nil {
				return "", Type{}, err
			}
			ov, ot, err := eval(1)
			if err != nil {
				return "", Type{}, err
			}
			ba := g.coerce(bv, bt, Type{K: KAny})
			oa := g.coerce(ov, ot, Type{K: KAny})
			if isSet {
				vv, vt, err := eval(2)
				if err != nil {
					return "", Type{}, err
				}
				va := g.coerce(vv, vt, Type{K: KAny})
				if kind == 8 || kind == 9 {
					g.line("rt_buf_set_float(%s, %s, %s, %d);", ba, oa, va, kind)
				} else {
					g.line("rt_buf_set_int(%s, %s, %s, %d);", ba, oa, va, kind)
				}
				return nilVal()
			}
			if kind == 8 || kind == 9 {
				res := g.newTemp("Val")
				g.line("%s = rt_buf_get_float(%s, %s, %d);", res, ba, oa, kind)
				d := g.newTemp("double")
				g.line("%s = rt_unbox_f(%s);", d, res)
				return d, Type{K: KFloat}, nil
			}
			res := g.newTemp("Val")
			g.line("%s = rt_buf_get_int(%s, %s, %d);", res, ba, oa, kind)
			i := g.newTemp("int64_t")
			g.line("%s = rt_unbox_i(%s);", i, res)
			return i, Type{K: KInt}, nil
		}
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
	if t.K == KFloat {
		return fmt.Sprintf("rt_double_to_int_checked(%s, \"number has no integer representation\")", v)
	}
	return g.coerce(v, t, Type{K: KInt})
}

// ---------------- statements ----------------

type cLoop struct {
	breakL, contL int
	deferMark     string
}

func (g *cgen) genStmt(st ast.Stmt) error {
	if g.opts.Debug {
		if ln := stmtLine(st); ln > 0 {
			g.line("rt_dbg_tick(%d);", ln)
		}
	}
	switch s := st.(type) {
	case *ast.LocalStmt:
		syms := g.r.localSyms[s]
		// Evaluate every initializer left-to-right into snapshots before any
		// of the new locals become visible; extra values are still evaluated.
		n := len(syms)
		m := len(s.Values)
		rawVals := make([]string, m)
		rawTypes := make([]Type, m)
		expandIdx := -1
		retVar := ""
		for i, ve := range s.Values {
			if i == m-1 && n > m && g.multiCapable(ve) {
				var err error
				retVar, _, err = g.emitMultiValues(ve)
				if err != nil {
					return err
				}
				expandIdx = i
				break
			}
			v, t, err := g.emitExpr(ve)
			if err != nil {
				return err
			}
			rawVals[i] = g.snap(v, t)
			rawTypes[i] = t
		}
		for i, sym := range syms {
			var cv string
			if expandIdx >= 0 && i >= expandIdx {
				tv, _ := g.emitFromRet(retVar, i-expandIdx)
				cv = g.coerce(tv, Type{K: KAny}, sym.Type)
			} else if i < m {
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
	case *ast.GroupStmt:
		for _, b := range s.Stmts {
			if err := g.genStmt(b); err != nil {
				return err
			}
		}
		return nil
	case *ast.ExprStmt:
		_, _, err := g.emitExpr(s.X)
		return err
	case *ast.DeferStmt:
		c, ok := unwrapParen(s.X).(*ast.CallExpr)
		if !ok {
			return fmt.Errorf("internal: defer statement was not desugared")
		}
		fnv, fnt, err := g.emitExpr(c.Callee)
		if err != nil {
			return err
		}
		fnAny := g.snap(g.coerce(fnv, fnt, Type{K: KAny}), Type{K: KAny})
		arr, cnt, err := g.packCallArgs(nil, c.Args, true)
		if err != nil {
			return err
		}
		g.line("rt_defer_push_fn(%s, (int)(%s), %s);", fnAny, cnt, arr)
		return nil
	case *ast.ReturnStmt:
		if !g.curFn.IsMain && g.curFn.TailCalls && len(s.Values) == 1 {
			handled, err := g.emitTailCall(s.Values[0])
			if err != nil {
				return err
			}
			if handled {
				return nil
			}
		}
		if g.curFn.Multi {
			ret := g.newTemp("Ret")
			g.line("%s = rt_ret_empty();", ret)
			for i, ve := range s.Values {
				if i == len(s.Values)-1 && g.multiCapable(ve) {
					r2, _, err := g.emitMultiValues(ve)
					if err != nil {
						return err
					}
					g.line("for (int __ri = 0; __ri < %s.n; __ri++) rt_ret_push(&%s, rt_ret_get(&%s, __ri));", r2, ret, r2)
				} else {
					v, t, err := g.emitExpr(ve)
					if err != nil {
						return err
					}
					g.line("rt_ret_push(&%s, %s);", ret, g.coerce(v, t, Type{K: KAny}))
				}
			}
			g.emitRet(ret)
			return nil
		}
		if len(s.Values) == 0 {
			rt := g.curFn.ReturnType
			if rt.K == KFloat {
				g.line("rt_die_msg(\"function must return a number\"); return 0.0;")
			} else if rt.K == KNil || rt.K == KAny || rt.K == KUnknown {
				g.emitRet("rt_nil()")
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
		g.emitRet(g.coerce(v, t, rt))
		return nil
	case *ast.BreakStmt:
		lp, _, dm := g.loopCtxForBreak()
		if dm != "" {
			g.line("rt_defer_run_to(%s);", dm)
		}
		g.line("goto L%d;", lp)
		return nil
	case *ast.ContinueStmt:
		_, lp, dm := g.loopCtxForBreak()
		if dm != "" {
			g.line("rt_defer_run_to(%s);", dm)
		}
		g.line("goto L%d;", lp)
		return nil
	case *ast.DoStmt:
		return g.genDeferBlock(s.Body)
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
				return g.genDeferBlock(clauses[start].Body)
			}
			start++
		}
		if start >= len(clauses) {
			return g.genDeferBlock(s.Else)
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
			if err := g.genDeferBlock(cl.Body); err != nil {
				return err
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
				if err := g.genDeferBlock(s.Else); err != nil {
					return err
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
		dm := g.beginDeferScope()
		g.line("L%d: ;", contL)
		if !always {
			cc, err := g.emitCondExpr(s.Cond)
			if err != nil {
				return err
			}
			g.line("if (!(%s)) goto L%d;", cc, breakL)
		}
		g.loopStack = append(g.loopStack, cLoop{breakL: breakL, contL: contL, deferMark: dm})
		for _, b := range s.Body {
			if err := g.genStmt(b); err != nil {
				return err
			}
		}
		g.loopStack = g.loopStack[:len(g.loopStack)-1]
		g.endDeferScope(dm)
		g.line("goto L%d;", contL)
		g.line("L%d: ;", breakL)
		return nil
	case *ast.RepeatStmt:
		bodyL := g.newLabel()
		condL := g.newLabel()
		breakL := g.newLabel()
		dm := g.beginDeferScope()
		g.line("L%d: ;", bodyL)
		g.loopStack = append(g.loopStack, cLoop{breakL: breakL, contL: condL, deferMark: dm})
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
		g.endDeferScope(dm)
		g.line("if (!(%s)) goto L%d;", cc, bodyL)
		g.line("L%d: ;", breakL)
		return nil
	case *ast.ForNumStmt:
		return g.genForNum(s)
	case *ast.ForInStmt:
		return g.genForIn(s)
	case *ast.GotoStmt:
		if d := g.r.gotoTarget[s]; d != nil {
			g.line("goto Lg_%d;", d.id)
		}
		return nil
	case *ast.LabelStmt:
		if d := g.r.labelBlocks[s]; d != nil {
			g.line("Lg_%d: ;", d.id)
		}
		return nil
	case *ast.InterfaceStmt:
		sym := g.r.ifaceSyms[s]
		if sym == nil {
			return nil
		}
		tbl := g.newTemp("Tbl*")
		g.line("%s = rt_tbl_new();", tbl)
		g.line("rt_tbl_set(%s, %s, rt_box_bool(true));", tbl, boxExpr(g.strLit("__interface"), Type{K: KString}))
		mt := g.newTemp("Tbl*")
		g.line("%s = rt_tbl_new();", mt)
		for i, m := range s.Methods {
			g.line("rt_tbl_set_i(%s, %d, %s);", mt, i+1, boxExpr(g.strLit(m), Type{K: KString}))
		}
		g.line("rt_tbl_set(%s, %s, %s);", tbl, boxExpr(g.strLit("methods"), Type{K: KString}), boxExpr(mt, Type{K: KTable}))
		if sym.Captured {
			cell := g.newCapturedCell(sym)
			g.line("*%s = %s;", cell, tbl)
		} else {
			g.line("%s = %s;", g.symLValue(sym), tbl)
		}
		return nil
	case *ast.ImplementsStmt:
		return nil
	}
	return fmt.Errorf("internal: unsupported statement %T", st)
}

func (g *cgen) loopCtxForBreak() (int, int, string) {
	if len(g.loopStack) == 0 {
		return 0, 0, ""
	}
	lp := g.loopStack[len(g.loopStack)-1]
	return lp.breakL, lp.contL, lp.deferMark
}

// emitCoroutineRet emits the multi-return runtime call behind
// coroutine.resume / coroutine.yield / coroutine.running and returns the C Ret
// temporary that holds all results.
func (g *cgen) emitCoroutineRet(name string, args []ast.Expr) (string, error) {
	ret := g.newTemp("Ret")
	switch name {
	case "coroutine.running":
		if len(args) != 0 {
			return "", fmt.Errorf("type error: coroutine.running expects 0 arguments")
		}
		g.line("%s = rt_co_running_ret();", ret)
		return ret, nil
	case "coroutine.resume":
		if len(args) < 1 {
			return "", fmt.Errorf("type error: coroutine.resume expects at least 1 argument")
		}
		cv, ct, err := g.emitExpr(args[0])
		if err != nil {
			return "", err
		}
		coAny := g.snap(g.coerce(cv, ct, Type{K: KAny}), Type{K: KAny})
		arr, cnt, err := g.packCallArgs(nil, args[1:], true)
		if err != nil {
			return "", err
		}
		g.line("%s = rt_co_resume_ret(%s, (int)(%s), %s);", ret, coAny, cnt, arr)
		return ret, nil
	case "coroutine.yield":
		arr, cnt, err := g.packCallArgs(nil, args, true)
		if err != nil {
			return "", err
		}
		g.line("%s = rt_co_yield_ret((int)(%s), %s);", ret, cnt, arr)
		return ret, nil
	}
	return "", fmt.Errorf("internal: unknown coroutine builtin %q", name)
}

// beginDeferScope emits a cleanup-stack mark and returns its C variable name.
func (g *cgen) beginDeferScope() string {
	m := g.newTemp("RtCleanup*")
	g.line("%s = rt_defer_top;", m)
	return m
}

func (g *cgen) endDeferScope(m string) {
	g.line("rt_defer_run_to(%s);", m)
}

// genDeferBlock generates a lexically scoped block of statements: deferred
// calls registered inside the block run when the block ends normally. Early
// exits (return/break/continue) and error unwinding run them via the function
// or loop cleanup marks.
func (g *cgen) genDeferBlock(body []ast.Stmt) error {
	if len(body) == 0 {
		return nil
	}
	m := g.beginDeferScope()
	for _, b := range body {
		if err := g.genStmt(b); err != nil {
			return err
		}
	}
	g.endDeferScope(m)
	return nil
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
	if fi.Multi {
		g.line("%s = rt_clo_new_full(wrap_%d, mwrap_%d, %s);", name, fi.ID, fi.ID, env)
	} else {
		g.line("%s = rt_clo_new(wrap_%d, %s);", name, fi.ID, env)
	}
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
		xv, xt, err := g.emitExpr(t.X)
		if err != nil {
			return pt, err
		}
		xv = g.snap(xv, xt)
		kv, kt, err := g.emitExpr(t.Index)
		if err != nil {
			return pt, err
		}
		kv = g.snap(kv, kt)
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
				needsMeta := func(t Type) bool {
					return t.K == KTable || t.K == KAny || t.K == KUnknown || t.K == KFunc
				}
				if needsMeta(ot) || needsMeta(rt) {
					cs := g.newTemp("Str*")
					g.line("%s = rt_concat_str(%s, %s);", cs, g.coerce(old, ot, Type{K: KAny}), g.coerce(rv, rt, Type{K: KAny}))
					g.line("%s = %s;", g.symLValue(sym), g.coerce(cs, Type{K: KString}, sym.Type))
					return nil
				}
				ls := g.toStrVal(old, ot)
				rs := g.toStrVal(rv, rt)
				cres := g.newTemp("Str*")
				g.line("%s = rt_str_concat(%s, %s);", cres, ls, rs)
				g.line("%s = %s;", g.symLValue(sym), g.coerce(cres, Type{K: KString}, sym.Type))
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
				cs := g.newTemp("Str*")
				g.line("%s = rt_concat_str(%s, %s);", cs, oldVal, rvAny)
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
	nT := len(s.Targets)
	m := len(s.Values)
	vals := make([]string, nT)
	valTypes := make([]Type, nT)
	expandIdx := -1
	retVar := ""
	for i, ve := range s.Values {
		if i == m-1 && nT > m && g.multiCapable(ve) {
			var err error
			retVar, _, err = g.emitMultiValues(ve)
			if err != nil {
				return err
			}
			expandIdx = i
			break
		}
		v, t, err := g.emitExpr(ve)
		if err != nil {
			return err
		}
		if i < nT {
			vals[i] = g.snap(v, t)
			valTypes[i] = t
		}
	}
	for i := range s.Targets {
		if expandIdx >= 0 && i >= expandIdx {
			tv, _ := g.emitFromRet(retVar, i-expandIdx)
			vals[i] = tv
			valTypes[i] = Type{K: KAny}
		} else if i >= m {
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
		return g.genForNumDynamic(s, info)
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
		dm := g.beginDeferScope()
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
		g.loopStack = append(g.loopStack, cLoop{breakL: breakL, contL: stepL, deferMark: dm})
		g.assignLoopVar(info.Sym, iv, Type{K: KInt})
		for _, b := range s.Body {
			if err := g.genStmt(b); err != nil {
				return err
			}
		}
		g.loopStack = g.loopStack[:len(g.loopStack)-1]
		g.endDeferScope(dm)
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
	dm := g.beginDeferScope()
	g.line("L%d: ;", condL)
	g.line("if (!((%s > 0) ? (%s <= %s) : (%s >= %s))) goto L%d;", dVar, iv, lVar, iv, lVar, breakL)
	g.loopStack = append(g.loopStack, cLoop{breakL: breakL, contL: stepL, deferMark: dm})
	g.assignLoopVar(info.Sym, iv, Type{K: KFloat})
	for _, b := range s.Body {
		if err := g.genStmt(b); err != nil {
			return err
		}
	}
	g.loopStack = g.loopStack[:len(g.loopStack)-1]
	g.endDeferScope(dm)
	g.line("L%d: ;", stepL)
	g.line("%s = %s + %s;", iv, iv, dVar)
	g.line("goto L%d;", condL)
	g.line("L%d: ;", breakL)
	return nil
}

// genForNumDynamic handles numeric for loops whose bounds are dynamically typed
// (Any): the loop chooses integer semantics when all three values are integers
// and float semantics otherwise, matching Lua.
func (g *cgen) genForNumDynamic(s *ast.ForNumStmt, info *forInfo) error {
	sv, st, err := g.emitExpr(s.Start)
	if err != nil {
		return err
	}
	sAny := g.snap(g.coerce(sv, st, Type{K: KAny}), Type{K: KAny})
	lv, lt, err := g.emitExpr(s.Limit)
	if err != nil {
		return err
	}
	lAny := g.snap(g.coerce(lv, lt, Type{K: KAny}), Type{K: KAny})
	dAny := "rt_box_int(1)"
	if s.Step != nil {
		dv, dt, err := g.emitExpr(s.Step)
		if err != nil {
			return err
		}
		dAny = g.snap(g.coerce(dv, dt, Type{K: KAny}), Type{K: KAny})
	}
	g.line("if (!((%s.tag == T_INT || %s.tag == T_FLOAT) && (%s.tag == T_INT || %s.tag == T_FLOAT) && (%s.tag == T_INT || %s.tag == T_FLOAT))) rt_die_msg(\"for loop bounds must be numbers\");", sAny, sAny, lAny, lAny, dAny, dAny)
	allInt := g.newTemp("bool")
	g.line("%s = (%s.tag == T_INT && %s.tag == T_INT && %s.tag == T_INT);", allInt, sAny, lAny, dAny)
	g.line("if (%s) {", allInt)
	g.indent++
	iv := g.newTemp("int64_t")
	lVar := g.newTemp("int64_t")
	dVar := g.newTemp("int64_t")
	g.line("%s = %s.u.i;", iv, sAny)
	g.line("%s = %s.u.i;", lVar, lAny)
	g.line("%s = %s.u.i;", dVar, dAny)
	g.line("if (%s == 0) rt_die_msg(\"for step is zero\");", dVar)
	condL := g.newLabel()
	stepL := g.newLabel()
	breakL := g.newLabel()
	dm := g.beginDeferScope()
	g.line("L%d: ;", condL)
	g.line("if (!((%s > 0) ? (%s <= %s) : (%s >= %s))) goto L%d;", dVar, iv, lVar, iv, lVar, breakL)
	g.loopStack = append(g.loopStack, cLoop{breakL: breakL, contL: stepL, deferMark: dm})
	g.assignLoopVar(info.Sym, iv, Type{K: KInt})
	for _, b := range s.Body {
		if err := g.genStmt(b); err != nil {
			return err
		}
	}
	g.loopStack = g.loopStack[:len(g.loopStack)-1]
	g.endDeferScope(dm)
	g.line("L%d: ;", stepL)
	g.line("if (%s > 0) { if (%s > (int64_t)((uint64_t)INT64_MAX - (uint64_t)%s)) goto L%d; }", dVar, iv, dVar, breakL)
	g.line("else { if (%s < (int64_t)((uint64_t)INT64_MIN - (uint64_t)%s)) goto L%d; }", iv, dVar, breakL)
	g.line("%s = %s + %s;", iv, iv, dVar)
	g.line("goto L%d;", condL)
	g.line("L%d: ;", breakL)
	g.indent--
	g.line("} else {")
	g.indent++
	fv := g.newTemp("double")
	fl := g.newTemp("double")
	fd := g.newTemp("double")
	g.line("%s = rt_num_d(%s);", fv, sAny)
	g.line("%s = rt_num_d(%s);", fl, lAny)
	g.line("%s = rt_num_d(%s);", fd, dAny)
	g.line("if (%s == 0.0) rt_die_msg(\"for step is zero\");", fd)
	fcondL := g.newLabel()
	fstepL := g.newLabel()
	fbreakL := g.newLabel()
	fdm := g.beginDeferScope()
	g.line("L%d: ;", fcondL)
	g.line("if (!((%s > 0) ? (%s <= %s) : (%s >= %s))) goto L%d;", fd, fv, fl, fv, fl, fbreakL)
	g.loopStack = append(g.loopStack, cLoop{breakL: fbreakL, contL: fstepL, deferMark: fdm})
	g.assignLoopVar(info.Sym, fv, Type{K: KFloat})
	for _, b := range s.Body {
		if err := g.genStmt(b); err != nil {
			return err
		}
	}
	g.loopStack = g.loopStack[:len(g.loopStack)-1]
	g.endDeferScope(fdm)
	g.line("L%d: ;", fstepL)
	g.line("%s = %s + %s;", fv, fv, fd)
	g.line("goto L%d;", fcondL)
	g.line("L%d: ;", fbreakL)
	g.indent--
	g.line("}")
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
		dm := g.beginDeferScope()
		g.line("%s = 1;", idx)
		g.line("L%d: ;", condL)
		g.line("if (!(%s <= (%s)->arrlen)) goto L%d;", idx, tbl, breakL)
		if len(syms) > 0 {
			g.assignLoopVar(syms[0], idx, Type{K: KInt})
		}
		val := g.newTemp("Val")
		g.line("%s = rt_tbl_arr_get(%s, %s - 1);", val, tbl, idx)
		if len(syms) > 1 {
			g.assignLoopVar(syms[1], val, Type{K: KAny})
		}
		for i := 2; i < len(syms); i++ {
			g.assignLoopVar(syms[i], "rt_nil()", Type{K: KNil})
		}
		g.loopStack = append(g.loopStack, cLoop{breakL: breakL, contL: stepL, deferMark: dm})
		for _, b := range s.Body {
			if err := g.genStmt(b); err != nil {
				return err
			}
		}
		g.loopStack = g.loopStack[:len(g.loopStack)-1]
		g.endDeferScope(dm)
		g.line("L%d: ;", stepL)
		g.line("%s++;", idx)
		g.line("goto L%d;", condL)
		g.line("L%d: ;", breakL)
		return nil
	}
	// pairs over array part then hash entries; the hash part is snapshotted
	// at loop start so deletion/insertion during traversal is stable.
	hsnap := g.newTemp("Tbl*")
	g.line("%s = rt_tbl_hash_snapshot(%s);", hsnap, tbl)
	dm := g.beginDeferScope()
	idx := g.newTemp("int64_t")
	condL := g.newLabel()
	stepL := g.newLabel()
	breakL := g.newLabel()
	arrDone := g.newLabel()
	g.line("%s = 0;", idx)
	g.line("L%d: ;", condL)
	g.line("if (!(%s < (%s)->arrlen)) goto L%d;", idx, tbl, arrDone)
	key := g.newTemp("Val")
	g.line("%s = rt_box_int(%s + 1);", key, idx)
	val := g.newTemp("Val")
	g.line("%s = rt_tbl_arr_get(%s, %s);", val, tbl, idx)
	// pairs() skips nil holes created by sparse integer-key arrays
	g.line("if (%s.tag == T_NIL) goto L%d;", val, stepL)
	if len(syms) > 0 {
		g.assignLoopVar(syms[0], key, Type{K: KAny})
	}
	if len(syms) > 1 {
		g.assignLoopVar(syms[1], val, Type{K: KAny})
	}
	for i := 2; i < len(syms); i++ {
		g.assignLoopVar(syms[i], "rt_nil()", Type{K: KNil})
	}
	g.loopStack = append(g.loopStack, cLoop{breakL: breakL, contL: stepL, deferMark: dm})
	for _, b := range s.Body {
		if err := g.genStmt(b); err != nil {
			return err
		}
	}
	g.loopStack = g.loopStack[:len(g.loopStack)-1]
	g.endDeferScope(dm)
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
	g.line("if (!(%s < (%s)->hcap)) goto L%d;", hi, hsnap, breakL)
	g.line("if ((%s)->hash[%s].key.tag == T_NIL || (%s)->hash[%s].key.tag == T_DEAD) goto L%d;", hsnap, hi, hsnap, hi, skipL)
	keyVal := g.newTemp("Val")
	valVal := g.newTemp("Val")
	g.line("%s = %s->hash[%s].key;", keyVal, hsnap, hi)
	g.line("%s = %s->hash[%s].val;", valVal, hsnap, hi)
	if len(syms) > 0 {
		g.assignLoopVar(syms[0], keyVal, Type{K: KAny})
	}
	if len(syms) > 1 {
		g.assignLoopVar(syms[1], valVal, Type{K: KAny})
	}
	for i := 2; i < len(syms); i++ {
		g.assignLoopVar(syms[i], "rt_nil()", Type{K: KNil})
	}
	g.loopStack = append(g.loopStack, cLoop{breakL: breakL, contL: step2, deferMark: dm})
	for _, b := range s.Body {
		if err := g.genStmt(b); err != nil {
			return err
		}
	}
	g.loopStack = g.loopStack[:len(g.loopStack)-1]
	g.endDeferScope(dm)
	g.line("L%d: ;", step2)
	g.line("L%d: ;", skipL)
	g.line("%s++;", hi)
	g.line("goto L%d;", cond2)
	g.line("L%d: ;", breakL)
	return nil
}
