# Deferred cleanup and coroutines

This document covers two deterministic-control features of Lu:

1. `defer` - scoped cleanup with LIFO execution (deterministic resource
   management; Lu intentionally does **not** run Lu code from GC finalizers).
2. `coroutine` - stackful cooperative tasks / generators.

## `defer`

Syntax:

```lua
defer someCall(args...)
defer obj:method(args...)
defer someFunctionValue        -- called with no arguments
```

Semantics:

- **Capture at defer time.** The deferred callable and all arguments are
  evaluated immediately when the `defer` statement runs, not when cleanup
  executes. `defer f(x)` captures the value of `x` at that point; later changes
  to `x` do not affect the call. (If the deferred expression is a closure that
  itself reads an upvalue, normal closure semantics apply when the closure
  runs.)
- **LIFO order.** Multiple defers in a scope run in reverse registration order.
- **Block and function scoped.** Defers registered inside `do ... end`, an
  `if`/`elseif`/`else` branch, a loop body, or a function run when that block
  exits normally. Defers registered in a function body (or at top level) run
  when the function/chunk returns. Returning from inside nested blocks runs all
  pending defers up to the function's mark (innermost first).
- **Loops.** Each iteration of numeric `for`, generic `for` (`ipairs`/`pairs`),
  `while`, and `repeat` is a scope: defers registered in the body run at the
  end of that iteration, before `break`, before `continue` jumps to the
  next-iteration/condition code, and on normal loop exit.
- **Return values are computed first.** `local r = f()` where `f` returns a
  value and has defers: the return expression is evaluated, then defers run,
  then the value is returned. A defer cannot change the already-computed
  return value. Tail-call optimization is disabled for a function that
  registers its own `defer`s so `return g(...)` still runs the defers (and
  returns `g`'s final value) before the function returns.
- **Method and builtin forms.** `defer obj:close()` captures the receiver and
  arguments at defer time; the method is looked up when the defer runs (so
  reassigning `obj.close` before exit is observed). Builtin calls
  (`defer print("bye")`, `defer pcall(...)`) work because a synthetic thunk is
  created for them. A plain expression (`defer fn`) captures the function value
  and calls it with no arguments.
- **Errors through `pcall`/`xpcall`.** A protected call records the cleanup
  mark at entry. When an error unwinds to `pcall`, every pending defer above
  that mark runs (LIFO) before `pcall` returns `false, err`. Defers registered
  before the `pcall` (in outer scopes) are not run by the inner unwind. A
  `xpcall` message handler runs after the protected frame's defers.
- **Uncaught errors.** If no protected frame exists, all pending defers run
  before the runtime error message/stack trace is printed and the process exits
  with status 1.
- **Errors inside defers.** On a normal exit, an error raised by a defer is a
  normal runtime error: it unwinds outward, and the remaining pending defers
  are still run during that unwind. During error unwinding, each defer runs
  under its own protected frame: if a defer raises a new error, that error
  replaces the pending error (the most recent failing cleanup wins) and the
  remaining defers continue to run.

Implementation notes:

- Deferred arguments are captured through the synthetic thunk's parameters; if
  the final argument expression of a deferred call returns multiple values,
  only its first value is bound to the thunk parameter (Lua-style last-argument
  expansion into extra parameters does not apply to `defer`).
- Each defer is desugared by the resolver into a call of a small synthetic
  thunk whose arguments are the captured values; codegen evaluates the thunk
  and arguments eagerly and pushes them onto a per-thread cleanup stack
  (`RtCleanup`, allocated on the GC heap and linked through the thread-local
  `rt_defer_top`). Scope marks are pointers into that stack.
- Because records live on the GC heap and the active chain is a GC root,
  deferred closures and arguments stay alive until they run.
- Coroutines save/restore the cleanup stack on every switch, so a suspended
  coroutine's pending defers stay scoped to that coroutine and run when the
  coroutine returns or fails.
- GC-invoked finalizers / destructors are deliberately not implemented; `defer`
  is the deterministic cleanup mechanism.

Examples:

```lua
local function readAll(path)
    local f = assert(io.open(path, "r"))
    defer io.close(f)
    return io.read(f, "a")
end

for line in lines do
    local resource = acquire(line)
    defer release(resource)
    if not resource.ok then continue end
    process(resource)
end -- release() runs every iteration, including on continue/break
```

See `tests/26_defer.lu` and `TestDeferUncaughtErrorRunsCleanup` in
`round5_integration_test.go`.

## Coroutines

The `coroutine` namespace implements stackful cooperative tasks (generators,
producers, async-style tasks):

| Function | Behaviour |
|---|---|
| `coroutine.create(f)` | creates a suspended coroutine that will run `f`; returns a coroutine value (`type(co) == "thread"`) |
| `coroutine.resume(co, ...)` | starts/resumes `co`, passing values as initial arguments or as the results of the suspended `coroutine.yield`; returns `true, yielded-or-returned values...`, or `false, err` if the coroutine raised an uncaught error or cannot be resumed (dead/running). Never throws for coroutine errors. |
| `coroutine.yield(...)` | suspends the running coroutine and yields values to its resumer; when resumed, returns the values passed to `resume` (multiple values supported) |
| `coroutine.status(co)` | `"suspended"` (new or yielded), `"running"` (the current coroutine), `"normal"` (a coroutine that resumed another and is waiting), `"dead"` (finished or failed) |
| `coroutine.wrap(f)` | returns a function that resumes the coroutine with its arguments and returns the yielded/returned values directly; coroutine errors are re-raised in the caller (`pcall` can catch them) |
| `coroutine.running()` | returns `currentCoroutine, isMain` (two values; on the main thread the first value is the main coroutine and `isMain == true`) |
| `coroutine.isyieldable()` | `true` when called inside a non-main coroutine and not across a C callback boundary |

Semantics details:

- Multiple values flow in both directions: extra arguments to `resume` become
  the results of `yield`; extra values to `yield` become the results of
  `resume` after the leading `true`.
- Resuming a dead coroutine returns `false, "cannot resume dead coroutine"`.
  Resuming a coroutine that is currently running (including itself) returns
  `false, "cannot resume non-suspended coroutine"`. The main thread cannot be
  resumed.
- An uncaught error inside a coroutine marks it dead and returns
  `false, err` from `resume` (or re-raises through `wrap`). Pending `defer`s of
  the coroutine run during that unwind.
- `pcall`/`xpcall` inside a coroutine works normally, and a coroutine may yield
  from inside a protected call: the protected frame lives on the coroutine's
  stack and is restored on resume. While a coroutine is suspended inside
  `pcall`, errors are still caught by that `pcall` when it resumes.
- Nested coroutines: a coroutine may resume another; the resumer's status is
  `"normal"` while the child runs. Every coroutine has its own C stack,
  debug-frame chain, protected-call chain, cleanup (defer) stack, multi-return
  depth, call depth, and callback-depth counter, all saved/restored on switches.
- `coroutine.yield` from the main coroutine (outside any coroutine) raises
  `attempt to yield from outside a coroutine`. Yielding across a C callback
  boundary (`ffi.call` into C into an `ffi.callback`) raises
  `attempt to yield across a C-call boundary`.
- GC safety: on every coroutine switch both the suspended stack range (from a
  low-water stack marker to the top of the stack) and the spilling `jmp_buf`
  of non-volatile registers (saved with `setjmp` immediately before the switch)
  are registered as GC roots - for the yielding coroutine and for the resumer's
  frozen frames - so values referenced only by suspended locals or live in
  saved registers stay alive across collections. The coroutine object itself
  is a normal GC value (usable as an `==` key and collectable from weak
  tables); dropping all references lets it be collected. On error unwind the
  coroutine restores the entry call depth so repeated failing coroutines do
  not leak recursion counters.
- Worker threads: each OS thread has its own main coroutine; coroutines
  created and resumed inside `thread.spawn` workers are independent of the
  main thread's coroutines.
- Stack size: 512 KiB per coroutine stack. Coroutines are cooperative: they
  only switch at `resume`/`yield` (and at completion/error).

Platform implementation:

- **Windows**: fibers - `ConvertThreadToFiber`/`GetCurrentFiber` for the main
  thread, `CreateFiberEx` with a fully committed 512 KiB stack,
  `SwitchToFiber` to switch, `DeleteFiber` when the coroutine finishes.
- **POSIX (Linux/macOS)**: `ucontext` (`getcontext`/`makecontext`/
  `swapcontext`) on a `calloc`ed 512 KiB stack, freed when the coroutine
  finishes.

Limitations:

- No symmetric coroutines or `coroutine.close`; a coroutine suspended inside
  C code cannot be force-closed (freeing its stack would skip native frames).
- A coroutine that never finishes keeps its stack and root until the process
  exits (there are no coroutine finalizers); finish coroutines normally to
  reclaim their stacks.
- Stack overflow inside a coroutine is not converted into a Lu error.
- Stack switching is not signal-safe and coroutines cannot migrate between OS
  threads.

See `tests/27_coroutines.lu` for generators, multiple values, wrap, status,
errors, nested coroutines, pcall interplay, GC while suspended, defers in
coroutines, and worker-thread independence.
