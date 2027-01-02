package codegen

import (
	"fmt"
	"strings"
)

// rtCallbackC holds the generated FFI callback trampolines and runtime.
var rtCallbackC = buildCallbackC()

// rtDeferC implements scoped deferred calls. Defer records live on the GC heap
// and are linked through the thread-local rt_defer_top chain. Scope marks are
// raw pointers to the chain top; running to a mark pops and invokes records
// LIFO. rt_defer_unwind is used on error unwinding and runs each pending
// deferred call under its own protect frame so a failing cleanup cannot leave
// the remaining deferred calls unrun.
const rtDeferC = `
/* ---------------- defer / scoped cleanup ---------------- */
struct RtCleanup {
    int kind; /* 0 = function value, 1 = method call */
    Val fn;
    Val recv;
    Str* name;
    int argc;
    Val* args;
    RtCleanup* prev;
};
static RtCleanup* rt_defer_push_common(int kind, Val fn, Val recv, Str* name, int argc, Val* argv) {
    RtCleanup* d = (RtCleanup*)gc_alloc(sizeof(RtCleanup));
    d->kind = kind;
    d->fn = fn; d->recv = recv; d->name = name;
    d->argc = argc;
    d->args = NULL;
    if (argc > 0) {
        d->args = (Val*)gc_alloc(sizeof(Val) * (size_t)argc);
        memcpy(d->args, argv, sizeof(Val) * (size_t)argc);
    }
    d->prev = rt_defer_top;
    rt_defer_top = d;
    return d;
}
static void rt_defer_push_fn(Val fn, int argc, Val* argv) {
    if (fn.tag != T_FUNC || !fn.u.fn) rt_die_msg("defer expects a function");
    rt_defer_push_common(0, fn, rt_nil(), NULL, argc, argv);
}
static void rt_defer_push_method(Val recv, const char* name, int argc, Val* argv) {
    Str* s = rt_str_lit(name, (int64_t)strlen(name));
    rt_defer_push_common(1, rt_nil(), recv, s, argc, argv);
}
static void rt_defer_invoke(RtCleanup* d) {
    if (d->kind == 0) {
        rt_call_multi(d->fn, d->argc, d->args);
        return;
    }
    Val recv = d->recv;
    if (rt_is_closed_handle(recv)) recv = rt_nil();
    int argc = d->argc + 1;
    Val stackbuf[8];
    Val* argv = argc <= 8 ? stackbuf : (Val*)malloc(sizeof(Val) * (size_t)argc);
    if (!argv) rt_die_msg("out of memory");
    argv[0] = recv;
    for (int i = 0; i < d->argc; i++) argv[i + 1] = d->args[i];
    Ret r = rt_dyn_string_method(recv, (const char*)d->name->data, argc, argv);
    if (argv != stackbuf) free(argv);
    (void)r;
}
static void rt_defer_run_to(RtCleanup* mark) {
    while (rt_defer_top != mark) {
        RtCleanup* d = rt_defer_top;
        if (!d) break;
        rt_defer_top = d->prev;
        rt_defer_invoke(d);
    }
}
static void rt_defer_unwind(RtCleanup* mark, Val* err) {
    while (rt_defer_top != mark) {
        RtCleanup* d = rt_defer_top;
        if (!d) break;
        rt_defer_top = d->prev;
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
            rt_defer_invoke(d);
            rt_protect_top = pf.prev;
            rt_dbg_top = pf.dbg_top;
            rt_mret_depth = pf.mret_depth;
            rt_call_depth = pf.call_depth;
            if (rt_defer_top != pf.defer_mark) rt_defer_run_to(pf.defer_mark);
        } else {
            rt_protect_top = pf.prev;
            rt_dbg_top = pf.dbg_top;
            rt_mret_depth = pf.mret_depth;
            rt_call_depth = pf.call_depth;
            rt_tail_state.pending = 0;
            if (err) *err = pf.err;
        }
    }
}
`

// rtNativeC implements the process-global registry behind the embeddable
// host API's native function pointers. Lu code reads pointers from the
// `native` namespace (native.add) and pass them to ffi.call / ffi.call_i.
const rtNativeC = `
/* ---------------- embedded host native function registry ---------------- */
#define RT_NATIVE_MAX 128
typedef struct RtNativeEntry { char name[64]; void* fn; } RtNativeEntry;
static RtNativeEntry rt_native_entries[RT_NATIVE_MAX];
static int rt_native_count = 0;
static int rt_native_register(const char* name, void* fn) {
    if (!name || !name[0] || !fn) return 0;
    if (strlen(name) >= sizeof(rt_native_entries[0].name)) return 0;
    for (int i = 0; i < rt_native_count; i++) {
        if (!strcmp(rt_native_entries[i].name, name)) { rt_native_entries[i].fn = fn; return 1; }
    }
    if (rt_native_count >= RT_NATIVE_MAX) return 0;
    RtNativeEntry* e = &rt_native_entries[rt_native_count++];
    memset(e->name, 0, sizeof(e->name));
    strncpy(e->name, name, sizeof(e->name) - 1);
    e->fn = fn;
    return 1;
}
static Val rt_native_lookup(const char* name) {
    if (!name) return rt_nil();
    for (int i = 0; i < rt_native_count; i++) {
        if (!strcmp(rt_native_entries[i].name, name)) return rt_box_ptr(rt_native_entries[i].fn);
    }
    return rt_nil();
}
`

// buildCallbackC generates the FFI callback trampoline pool, the signature
// table, trampoline dispatch and the runtime helpers behind
// ffi.callback / ffi.free_callback.
func buildCallbackC() string {
	type pat struct {
		args string // 'i' or 'd' per argument
	}
	var pats []pat
	seen := map[string]bool{}
	addPat := func(s string) {
		if !seen[s] {
			seen[s] = true
			pats = append(pats, pat{args: s})
		}
	}
	// All-integer signatures up to 8 arguments.
	for n := 0; n <= 8; n++ {
		addPat(strings.Repeat("i", n))
	}
	// Mixed integer/double signatures up to 4 arguments.
	for n := 0; n <= 4; n++ {
		for mask := 0; mask < (1 << n); mask++ {
			b := make([]byte, n)
			for i := 0; i < n; i++ {
				if mask&(1<<i) != 0 {
					b[i] = 'd'
				} else {
					b[i] = 'i'
				}
			}
			addPat(string(b))
		}
	}
	// All-double signatures up to 6 arguments.
	for n := 5; n <= 6; n++ {
		addPat(strings.Repeat("d", n))
	}
	const ninst = 16
	// sigid = pattern index * 2 + (return is double ? 1 : 0)
	nsig := len(pats) * 2
	var sb strings.Builder
	sb.WriteString(`
/* ---------------- FFI callbacks / native function pointers ---------------- */
`)
	fmt.Fprintf(&sb, "#define LU_CB_NINST %d\n", ninst)
	fmt.Fprintf(&sb, "#define LU_CB_NSIG %d\n", nsig)
	fmt.Fprintf(&sb, "#define LU_CB_MAX %d\n", nsig*ninst)
	sb.WriteString(`
typedef struct LuCallback {
    Val fn;
    int active;
    int sigid;
    int argc;
    char types[8];
    char ret;
    int pat;
} LuCallback;
static LuCallback lu_cb_pool[LU_CB_MAX];
static int lu_cb_pool_ready = 0;
static const char* const lu_cb_pats[] = {
`)
	for i, p := range pats {
		if i > 0 {
			sb.WriteString(", ")
		}
		fmt.Fprintf(&sb, "\"%s\"", p.args)
	}
	sb.WriteString("\n};\n")
	sb.WriteString(`
#define LU_CB_NPATS ((int)(sizeof(lu_cb_pats) / sizeof(lu_cb_pats[0])))
static uint64_t lu_cb_dispatch(int cbid, int argc, const uint64_t* bits, int want_double);
`)
	// Trampolines.
	for pi, p := range pats {
		for inst := 0; inst < ninst; inst++ {
			sigid := pi * 2
			cbid := sigid*ninst + inst
			cbidD := (sigid+1)*ninst + inst
			n := len(p.args)
			var params []string
			for i := 0; i < n; i++ {
				if p.args[i] == 'd' {
					params = append(params, fmt.Sprintf("double a%d", i))
				} else {
					params = append(params, fmt.Sprintf("int64_t a%d", i))
				}
			}
			paramStr := strings.Join(params, ", ")
			if n == 0 {
				paramStr = "void"
			}
			for _, dbl := range []int{0, 1} {
				retT := "int64_t"
				if dbl == 1 {
					retT = "double"
				}
				id := cbid
				if dbl == 1 {
					id = cbidD
				}
				fmt.Fprintf(&sb, "static %s lu_cb_f_%d_%d_%d(%s) {\n", retT, pi, inst, dbl, paramStr)
				if n > 0 {
					fmt.Fprintf(&sb, "    uint64_t b[%d];\n", n)
					for i := 0; i < n; i++ {
						if p.args[i] == 'd' {
							fmt.Fprintf(&sb, "    { double d = a%d; memcpy(&b[%d], &d, 8); }\n", i, i)
						} else {
							fmt.Fprintf(&sb, "    b[%d] = (uint64_t)a%d;\n", i, i)
						}
					}
					fmt.Fprintf(&sb, "    uint64_t r = lu_cb_dispatch(%d, %d, b, %d);\n", id, n, dbl)
				} else {
					fmt.Fprintf(&sb, "    uint64_t r = lu_cb_dispatch(%d, 0, NULL, %d);\n", id, dbl)
				}
				if dbl == 1 {
					sb.WriteString("    double rd; memcpy(&rd, &r, 8); return rd;\n}\n")
				} else {
					sb.WriteString("    return (int64_t)r;\n}\n")
				}
			}
		}
	}
	// Trampoline lookup table: [sigid][instance]. sigid encodes the return ABI
	// variant (pattern*2 + 0 for integer/pointer/void return, +1 for double).
	sb.WriteString("static const void* const lu_cb_tramps[LU_CB_NSIG][LU_CB_NINST] = {\n")
	for pi := range pats {
		for dbl := 0; dbl < 2; dbl++ {
			sb.WriteString("  {")
			for inst := 0; inst < ninst; inst++ {
				if inst > 0 {
					sb.WriteString(", ")
				}
				fmt.Fprintf(&sb, "(void*)lu_cb_f_%d_%d_%d", pi, inst, dbl)
			}
			sb.WriteString("},\n")
		}
	}
	sb.WriteString("};\n")
	sb.WriteString(`
static void rt_callbacks_init(void) {
    if (!lu_cb_pool_ready) {
        lu_cb_pool_ready = 1;
        for (int i = 0; i < LU_CB_MAX; i++) lu_cb_pool[i].fn = rt_nil();
        gc_add_root(lu_cb_pool, sizeof(lu_cb_pool));
    }
}
static uint64_t lu_cb_dispatch(int cbid, int argc, const uint64_t* bits, int want_double) {
    (void)want_double;
    if (cbid < 0 || cbid >= LU_CB_MAX) return 0;
    LuCallback* cb = &lu_cb_pool[cbid];
    if (!cb->active) return 0;
    Val args[8];
    for (int i = 0; i < argc; i++) {
        char t = cb->types[i];
        if (t == 'd') {
            double d; memcpy(&d, &bits[i], 8);
            args[i] = rt_box_float(d);
        } else if (t == 'p' || t == 's') {
            args[i] = rt_box_ptr((void*)(intptr_t)bits[i]);
        } else {
            args[i] = rt_box_int((int64_t)bits[i]);
        }
    }
    RtProtectFrame pf;
    pf.prev = rt_protect_top;
    pf.dbg_top = rt_dbg_top;
    pf.mret_depth = rt_mret_depth;
    pf.defer_mark = rt_defer_top;
    pf.call_depth = rt_call_depth;
    pf.trace = rt_nil();
    pf.err = rt_nil();
    int saved_cb = rt_cb_depth;
    rt_protect_top = &pf;
    rt_cb_depth = saved_cb + 1;
    Val retv = rt_nil();
    if (setjmp(pf.jb) == 0) {
        Ret r = rt_call_multi(cb->fn, argc, args);
        if (rt_defer_top != pf.defer_mark) rt_defer_run_to(pf.defer_mark);
        retv = rt_ret_first(&r);
        uint64_t out = 0;
        if (cb->ret == 'd') {
            double d = rt_num_d(retv);
            memcpy(&out, &d, 8);
        } else if (cb->ret != 'v') {
            out = (uint64_t)rt_ffi_arg(retv);
        }
        rt_protect_top = pf.prev;
        rt_dbg_top = pf.dbg_top;
        rt_mret_depth = pf.mret_depth;
        rt_call_depth = pf.call_depth;
        rt_cb_depth = saved_cb;
        return out;
    }
    /* Error from the callback body, its pending defers, or return-value
     * conversion. Keep the callback protect frame and rt_cb_depth active
     * while cleanup and message formatting run so yields stay blocked and
     * formatting errors are caught here too. */
    rt_dbg_top = pf.dbg_top;
    rt_mret_depth = pf.mret_depth;
    rt_call_depth = pf.call_depth;
    rt_tail_state.pending = 0;
    Val cb_err = pf.err;
    rt_defer_unwind(pf.defer_mark, &cb_err);
    rt_dbg_top = pf.dbg_top;
    rt_mret_depth = pf.mret_depth;
    rt_call_depth = pf.call_depth;
    Str* es = NULL;
    if (setjmp(pf.jb) == 0) {
        es = rt_tostr(cb_err);
    } else {
        rt_dbg_top = pf.dbg_top;
        rt_mret_depth = pf.mret_depth;
        rt_call_depth = pf.call_depth;
        rt_tail_state.pending = 0;
        rt_meta_depth = 0;
        es = rt_str_lit("error object tostring failed", 29);
    }
    if (es) {
        fprintf(stderr, "runtime error in ffi callback: ");
        fwrite(es->data, 1, (size_t)es->len, stderr);
        fputc('\n', stderr);
    }
    rt_protect_top = pf.prev;
    rt_dbg_top = pf.dbg_top;
    rt_mret_depth = pf.mret_depth;
    rt_call_depth = pf.call_depth;
    rt_cb_depth = saved_cb;
    return 0;
}
static Val rt_ffi_callback(Val a, Val b) {
    rt_callbacks_init();
    Val fn = a, sigv = b;
    if (a.tag == T_STR && b.tag == T_FUNC) { fn = b; sigv = a; }
    if (fn.tag != T_FUNC || !fn.u.fn) rt_die_msg("ffi.callback expects a function");
    if (sigv.tag != T_STR || !sigv.u.s) rt_die_msg("ffi.callback expects a signature string");
    Str* sig = sigv.u.s;
    if (sig->len < 1) rt_die_msg("ffi.callback signature must start with a return type");
    char ret = (char)sig->data[0];
    if (ret != 'i' && ret != 'p' && ret != 's' && ret != 'd' && ret != 'v' && ret != 'u')
        rt_die_msg("ffi.callback return type must be i, p, s, d, u or v");
    int n = (int)sig->len - 1;
    if (n > 8) rt_die_msg("ffi.callback supports at most 8 arguments");
    char types[8];
    char canon[9];
    for (int i = 0; i < n; i++) {
        char c = (char)sig->data[i + 1];
        if (c == 'd') { types[i] = 'd'; canon[i] = 'd'; }
        else if (c == 'i' || c == 'p' || c == 's' || c == 'u') { types[i] = c; canon[i] = 'i'; }
        else rt_die_msg("ffi.callback argument types are i, p, s, u (integer/pointer) and d (double)");
    }
    canon[n] = 0;
    int pat = -1;
    for (int i = 0; i < LU_CB_NPATS; i++) {
        if (!strcmp(lu_cb_pats[i], canon)) { pat = i; break; }
    }
    if (pat < 0) rt_die_msg("ffi.callback signature is not supported (use at most 8 integer/pointer arguments, 4 mixed arguments, or 6 double arguments)");
    int dbl = (ret == 'd') ? 1 : 0;
    int sigid = pat * 2 + dbl;
    for (int inst = 0; inst < LU_CB_NINST; inst++) {
        int cbid = sigid * LU_CB_NINST + inst;
        LuCallback* cb = &lu_cb_pool[cbid];
        if (!cb->active) {
            cb->fn = fn;
            cb->sigid = sigid;
            cb->argc = n;
            for (int i = 0; i < n; i++) cb->types[i] = types[i];
            cb->ret = ret;
            cb->pat = pat;
            cb->active = 1;
            return rt_box_ptr((void*)lu_cb_tramps[sigid][inst]);
        }
    }
    rt_die_msg("ffi.callback: too many active callbacks for this signature (limit 16)");
    return rt_nil();
}
static Val rt_ffi_free_callback(Val pv) {
    if (pv.tag != T_PTR || !pv.u.p) return rt_box_bool(false);
    if (!lu_cb_pool_ready) return rt_box_bool(false);
    for (int s = 0; s < LU_CB_NSIG; s++) {
        for (int inst = 0; inst < LU_CB_NINST; inst++) {
            if (lu_cb_tramps[s][inst] == pv.u.p) {
                int cbid = s * LU_CB_NINST + inst;
                int was = lu_cb_pool[cbid].active;
                lu_cb_pool[cbid].active = 0;
                lu_cb_pool[cbid].fn = rt_nil();
                return rt_box_bool(was != 0);
            }
        }
    }
    return rt_box_bool(false);
}
`)
	return sb.String()
}

// rtCoroutineC implements stackful coroutines: Windows fibers (CreateFiberEx /
// SwitchToFiber) on Windows and ucontext (swapcontext) on POSIX. Each
// coroutine has its own C stack which is registered as a GC root while it is
// alive; per-coroutine debug-frame, protected-call, defer, multi-return-depth
// and callback-depth state is saved/restored on every switch.
const rtCoroutineC = `
/* ---------------- coroutines (stackful fibers) ---------------- */
#ifndef _WIN32
#include <ucontext.h>
#endif
#define RT_CO_SUSPENDED 0
#define RT_CO_RUNNING 1
#define RT_CO_DEAD 2
#define RT_CO_STACK_SIZE (512u * 1024u)
typedef struct Co {
    int status;
    int started;
    int is_main;
    int is_error;
    Val fn;
    int argc;
    Val* args;
    Ret xfer;
    Ret result;
    DbgFrame* dbg_top;
    RtProtectFrame* protect_top;
    RtCleanup* defer_top;
    int mret_depth;
    int cb_depth;
    int call_depth;
    unsigned char* stack_base;
    unsigned char* stack_lo;
    unsigned char* suspend_root;
    jmp_buf regs;
    struct Co* caller;
#ifdef _WIN32
    void* fiber;
#else
    ucontext_t ctx;
    void* stack;
    size_t stack_size;
#endif
} Co;
static RT_THREAD_LOCAL Co* rt_cur_co = NULL;
static RT_THREAD_LOCAL Co* rt_main_co_tls = NULL;
static Val rt_box_coro(Co* c) { Val v = rt_nil(); v.tag = T_CORO; v.u.p = c; return v; }
static Co* rt_co_unbox(Val v) { if (v.tag != T_CORO || !v.u.p) rt_die_msg("expected coroutine"); return (Co*)v.u.p; }
static Co* rt_main_co(void) {
    if (!rt_main_co_tls) {
        Co* c = (Co*)calloc(1, sizeof(Co));
        if (!c) gc_die();
        c->is_main = 1;
        c->started = 1;
        c->status = RT_CO_RUNNING;
        c->stack_base = gc_stack_base;
        rt_main_co_tls = c;
        if (!rt_cur_co) rt_cur_co = c;
    }
    return rt_main_co_tls;
}
static void rt_co_save(Co* c) {
    c->dbg_top = rt_dbg_top;
    c->protect_top = rt_protect_top;
    c->defer_top = rt_defer_top;
    c->mret_depth = rt_mret_depth;
    c->cb_depth = rt_cb_depth;
    c->call_depth = rt_call_depth;
}
static void rt_co_load(Co* c) {
    rt_dbg_top = c->dbg_top;
    rt_protect_top = c->protect_top;
    rt_defer_top = c->defer_top;
    rt_mret_depth = c->mret_depth;
    rt_cb_depth = c->cb_depth;
    rt_call_depth = c->call_depth;
    gc_stack_base = c->stack_base;
}
#ifdef _WIN32
#define RT_CO_NOINLINE __declspec(noinline)
#else
#define RT_CO_NOINLINE __attribute__((noinline))
#endif
/* Returns a stack address below the caller's frame; used as the low end of a
 * frozen stack range so every active frame and saved register slot is scanned. */
static RT_CO_NOINLINE unsigned char* rt_co_stack_low_watermark(void) {
    volatile char marker;
    return (unsigned char*)((uintptr_t)&marker & ~(uintptr_t)7);
}
/* Register a suspended coroutine's stack range AND its spilled non-volatile
 * register image (setjmp buffer) as GC roots. Windows fibers/POSIX swapcontext
 * keep live locals in non-volatile registers in the saved context, which do
 * not appear in stack memory otherwise. */
static void rt_co_suspend_roots_add(Co* co) {
    unsigned char* lo = rt_co_stack_low_watermark();
    unsigned char* hi = co->stack_base;
    if (hi > lo) gc_add_root(lo, (size_t)(hi - lo));
    co->suspend_root = lo;
    gc_add_root(&co->regs, sizeof(co->regs));
}
static void rt_co_suspend_roots_remove(Co* co) {
    if (co->suspend_root) {
        gc_remove_root(co->suspend_root);
        co->suspend_root = NULL;
        gc_remove_root(&co->regs);
    }
}
static void rt_co_enter(Co* co) {
    Co* cur = rt_cur_co;
    co->caller = cur;
    rt_co_save(cur);
    rt_co_suspend_roots_remove(co);
    /* While the callee runs its stack is scanned via the current-stack range
     * (gc_stack_base). The caller's frozen frames above this point must stay
     * visible to the collector, so register their stack range and spilled
     * register image as temporary roots. */
    unsigned char* root_lo = rt_co_stack_low_watermark();
    unsigned char* root_hi = cur->stack_base;
    int root_added = 0;
    if (root_hi > root_lo) {
        gc_add_root(root_lo, (size_t)(root_hi - root_lo));
        root_added = 1;
    }
    gc_add_root(&cur->regs, sizeof(cur->regs));
    rt_cur_co = co;
    rt_co_load(co);
    setjmp(cur->regs);
#ifdef _WIN32
    SwitchToFiber(co->fiber);
#else
    swapcontext(&cur->ctx, &co->ctx);
#endif
    if (root_added) gc_remove_root(root_lo);
    gc_remove_root(&cur->regs);
    rt_cur_co = cur;
    rt_co_load(cur);
}
static void rt_co_switch_to_caller(Co* co) {
    Co* caller = co->caller;
    /* When a coroutine yields, preserve its live stack region and spilled
     * register image as GC roots so suspended locals keep referenced values
     * alive across collections. */
    if (co->status == RT_CO_SUSPENDED) {
        rt_co_suspend_roots_add(co);
    }
    rt_co_save(co);
    rt_cur_co = caller;
    rt_co_load(caller);
    setjmp(co->regs);
#ifdef _WIN32
    SwitchToFiber(caller->fiber);
#else
    swapcontext(&co->ctx, &caller->ctx);
#endif
    rt_cur_co = co;
    rt_co_load(co);
}
#ifdef _WIN32
static void rt_stack_bounds(void* probe, unsigned char** lo, unsigned char** hi) {
    MEMORY_BASIC_INFORMATION mbi;
    *lo = NULL; *hi = NULL;
    if (!VirtualQuery(probe, &mbi, sizeof(mbi))) return;
    unsigned char* allocBase = (unsigned char*)mbi.AllocationBase;
    unsigned char* top = allocBase;
    unsigned char* p = allocBase;
    for (int i = 0; i < 64; i++) {
        MEMORY_BASIC_INFORMATION m;
        if (!VirtualQuery(p, &m, sizeof(m))) break;
        if ((unsigned char*)m.AllocationBase != allocBase) break;
        top = (unsigned char*)m.BaseAddress + m.RegionSize;
        p = top;
    }
    *lo = allocBase; *hi = top;
}
static void rt_main_fiber_ensure(Co* mainco) {
    if (!mainco->fiber) {
        if (IsThreadAFiber()) mainco->fiber = (void*)GetCurrentFiber();
        else mainco->fiber = ConvertThreadToFiber(NULL);
        if (!mainco->fiber) rt_die_msg("failed to initialize main thread fiber");
    }
}
static VOID CALLBACK rt_co_fiber_tramp(LPVOID arg);
#else
static RT_THREAD_LOCAL Co* rt_co_launch = NULL;
static void rt_co_tramp(void);
#endif
static void rt_co_run_body(Co* co);
static void rt_co_free_stack(Co* co) {
    if (co->is_main) return;
    rt_co_suspend_roots_remove(co);
#ifdef _WIN32
    co->stack_lo = NULL;
    if (co->fiber) { DeleteFiber(co->fiber); co->fiber = NULL; }
#else
    if (co->stack) { free(co->stack); co->stack = NULL; }
#endif
    co->started = 0;
}
#ifdef _WIN32
static VOID CALLBACK rt_co_fiber_tramp(LPVOID arg) {
    Co* co = (Co*)arg;
    unsigned char *lo = NULL, *hi = NULL;
    rt_stack_bounds((void*)&co, &lo, &hi);
    if (lo && hi && hi > lo) {
        co->stack_lo = lo;
        co->stack_base = hi;
    }
    gc_stack_base = co->stack_base;
    rt_co_run_body(co);
}
#else
static void rt_co_tramp(void) {
    Co* co = rt_co_launch;
    rt_co_launch = NULL;
    rt_co_run_body(co);
}
#endif
static void rt_co_run_body(Co* co) {
    co->started = 1;
    RtProtectFrame pf;
    pf.prev = rt_protect_top;
    pf.dbg_top = rt_dbg_top;
    pf.mret_depth = rt_mret_depth;
    pf.defer_mark = NULL;
    pf.call_depth = rt_call_depth;
    pf.trace = rt_nil();
    pf.err = rt_nil();
    int saved_call_depth = rt_call_depth;
    rt_protect_top = &pf;
    if (setjmp(pf.jb) == 0) {
        Ret r = rt_call_multi(co->fn, co->argc, co->args);
        rt_protect_top = pf.prev;
        rt_dbg_top = pf.dbg_top;
        rt_mret_depth = pf.mret_depth;
        if (rt_defer_top != NULL) rt_defer_run_to(NULL);
        rt_call_depth = saved_call_depth;
        co->result = r;
        co->is_error = 0;
    } else {
        rt_protect_top = pf.prev;
        rt_dbg_top = pf.dbg_top;
        rt_mret_depth = pf.mret_depth;
        rt_tail_state.pending = 0;
        Val e = pf.err;
        rt_defer_unwind(NULL, &e);
        rt_call_depth = saved_call_depth;
        co->result = rt_ret_empty();
        rt_ret_push(&co->result, e);
        co->is_error = 1;
    }
    co->status = RT_CO_DEAD;
    rt_co_switch_to_caller(co);
    /* A dead coroutine is never switched back into. */
    for (;;) { rt_die_msg("resumed dead coroutine"); }
}
static Val rt_co_create(Val fn) {
    if (fn.tag != T_FUNC || !fn.u.fn) rt_die_msg("coroutine.create expects a function");
    rt_main_co();
    Co* co = (Co*)gc_calloc(1, sizeof(Co));
    co->fn = fn;
    co->status = RT_CO_SUSPENDED;
    co->xfer = rt_ret_empty();
    co->result = rt_ret_empty();
#ifndef _WIN32
    size_t sz = RT_CO_STACK_SIZE;
    void* st = calloc(1, sz);
    if (!st) rt_die_msg("out of memory creating coroutine stack");
    co->stack = st;
    co->stack_size = sz;
    co->stack_lo = (unsigned char*)st;
    co->stack_base = (unsigned char*)st + sz;
#endif
    return rt_box_coro(co);
}
static Ret rt_co_err_ret(const char* msg) {
    Ret out = rt_ret_empty();
    rt_ret_push(&out, rt_box_bool(false));
    rt_ret_push(&out, rt_box_str(rt_str_lit(msg, (int64_t)strlen(msg))));
    return out;
}
static Ret rt_co_resume_ret(Val cov, int argc, Val* argv) {
    Co* cur = rt_cur_co ? rt_cur_co : rt_main_co();
    if (cov.tag != T_CORO || !cov.u.p) return rt_co_err_ret("bad argument #1 to resume (coroutine expected)");
    Co* co = (Co*)cov.u.p;
    if (co->is_main) return rt_co_err_ret("cannot resume main thread");
    if (co->status == RT_CO_DEAD) return rt_co_err_ret("cannot resume dead coroutine");
    if (co->status == RT_CO_RUNNING || co == cur) return rt_co_err_ret("cannot resume non-suspended coroutine");
    if (argc > RT_MAX_RET) rt_die_msg("too many arguments (limit 64)");
    if (!co->started) {
        co->argc = argc;
        if (argc > 0) {
            co->args = (Val*)gc_alloc(sizeof(Val) * (size_t)argc);
            memcpy(co->args, argv, sizeof(Val) * (size_t)argc);
        } else {
            co->args = NULL;
        }
#ifdef _WIN32
        rt_main_fiber_ensure(cur);
        if (!co->fiber) co->fiber = CreateFiberEx(RT_CO_STACK_SIZE, RT_CO_STACK_SIZE, 0, rt_co_fiber_tramp, co);
        if (!co->fiber) {
            return rt_co_err_ret("failed to create coroutine");
        }
#else
        if (getcontext(&co->ctx) != 0) {
            return rt_co_err_ret("failed to create coroutine");
        }
        co->ctx.uc_stack.ss_sp = co->stack;
        co->ctx.uc_stack.ss_size = co->stack_size;
        co->ctx.uc_link = NULL;
        rt_co_launch = co;
        makecontext(&co->ctx, rt_co_tramp, 0);
#endif
        co->started = 1;
    } else {
        Ret in = rt_ret_empty();
        for (int i = 0; i < argc; i++) rt_ret_push(&in, argv[i]);
        co->xfer = in;
    }
    co->status = RT_CO_RUNNING;
    rt_co_enter(co);
    Ret out = rt_ret_empty();
    if (co->status == RT_CO_DEAD) {
        rt_co_free_stack(co);
        if (co->is_error) {
            rt_ret_push(&out, rt_box_bool(false));
            rt_ret_push(&out, rt_ret_get(&co->result, 0));
            return out;
        }
        rt_ret_push(&out, rt_box_bool(true));
        for (int i = 0; i < co->result.n; i++) rt_ret_push(&out, rt_ret_get(&co->result, i));
        return out;
    }
    rt_ret_push(&out, rt_box_bool(true));
    for (int i = 0; i < co->xfer.n; i++) rt_ret_push(&out, rt_ret_get(&co->xfer, i));
    return out;
}
static void rt_r5_thread_init(void) {
    gc_init(__builtin_frame_address(0));
    rt_main_co();
}
static Ret rt_co_yield_ret(int argc, Val* argv) {
    Co* co = rt_cur_co;
    if (!co || co->is_main) rt_die_msg("attempt to yield from outside a coroutine");
    if (rt_cb_depth > 0) rt_die_msg("attempt to yield across a C-call boundary");
    Ret out = rt_ret_empty();
    for (int i = 0; i < argc; i++) rt_ret_push(&out, argv[i]);
    co->xfer = out;
    co->status = RT_CO_SUSPENDED;
    rt_co_switch_to_caller(co);
    return co->xfer;
}
static Str* rt_co_status_str(Val cov) {
    if (cov.tag != T_CORO || !cov.u.p) rt_die_msg("coroutine.status expects a coroutine");
    Co* co = (Co*)cov.u.p;
    Co* cur = rt_cur_co ? rt_cur_co : rt_main_co();
    if (co == cur) return rt_str_lit("running", 7);
    if (co->status == RT_CO_DEAD) return rt_str_lit("dead", 4);
    if (co->status == RT_CO_RUNNING) return rt_str_lit("normal", 6);
    return rt_str_lit("suspended", 9);
}
static Ret rt_co_running_ret(void) {
    Co* cur = rt_cur_co ? rt_cur_co : rt_main_co();
    Ret r = rt_ret_empty();
    rt_ret_push(&r, rt_box_coro(cur));
    rt_ret_push(&r, rt_box_bool(cur->is_main));
    return r;
}
static Val rt_co_isyieldable(void) {
    Co* cur = rt_cur_co ? rt_cur_co : rt_main_co();
    return rt_box_bool(!cur->is_main && rt_cb_depth == 0);
}
static Ret rt_co_wrap_mcall(void* env, int argc, Val* argv);
static Val rt_co_wrap_call(void* env, int argc, Val* argv);
static Val rt_co_wrap(Val fn) {
    Val cov = rt_co_create(fn);
    Co* co = (Co*)cov.u.p;
    Clo* c = rt_clo_new_full(rt_co_wrap_call, rt_co_wrap_mcall, co);
    return rt_box_func(c);
}
static Ret rt_co_wrap_mcall(void* env, int argc, Val* argv) {
    Co* co = (Co*)env;
    Ret r = rt_co_resume_ret(rt_box_coro(co), argc, argv);
    if (r.n >= 1 && rt_ret_get(&r, 0).tag == T_BOOL && !rt_ret_get(&r, 0).u.b) {
        Val err = r.n >= 2 ? rt_ret_get(&r, 1) : rt_box_str(rt_str_lit("coroutine error", 15));
        rt_throw_val(err);
    }
    Ret out = rt_ret_empty();
    for (int i = 1; i < r.n; i++) rt_ret_push(&out, rt_ret_get(&r, i));
    return out;
}
static Val rt_co_wrap_call(void* env, int argc, Val* argv) {
    Ret r = rt_co_wrap_mcall(env, argc, argv);
    return rt_ret_first(&r);
}
static void rt_r5_init(void) {
    rt_callbacks_init();
    gc_add_root(&rt_defer_top, sizeof(RtCleanup*));
    Co* mc = rt_main_co();
    gc_add_root(&mc->defer_top, sizeof(RtCleanup*));
}
`
