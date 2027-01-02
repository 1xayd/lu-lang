package codegen

import (
	"fmt"
	"sort"
	"strings"

	"lu/ast"
)

// ---------------- types ----------------

type TypeKind int

const (
	KUnknown TypeKind = iota
	KInt
	KFloat
	KBool
	KString
	KNil
	KTable
	KFunc
	KAny
)

func (k TypeKind) String() string {
	switch k {
	case KUnknown:
		return "unknown"
	case KInt:
		return "integer"
	case KFloat:
		return "float"
	case KBool:
		return "boolean"
	case KString:
		return "string"
	case KNil:
		return "nil"
	case KTable:
		return "table"
	case KFunc:
		return "function"
	case KAny:
		return "any"
	}
	return "?"
}

type Type struct {
	K  TypeKind
	Fn *FuncInfo
}

func (t Type) isNum() bool { return t.K == KInt || t.K == KFloat }
func (t Type) String() string {
	if t.K == KFunc {
		return "function"
	}
	return t.K.String()
}

// ---------------- symbols / functions ----------------

type Symbol struct {
	ID       int
	Name     string
	Owner    *FuncInfo
	Type     Type
	IsGlobal bool
	GSlot    int

	Captured bool
	EnvSlot  int // slot in owner's environment (without header)

	Param   bool
	Vararg  bool
	HasInit bool

	Weight      int
	UseCount    int
	AssignCount int
	AddrTaken   bool // address taken as a value (for potential optimizations)
	Escapes     bool // used as a value / may be called dynamically

	// Const is true for `const` and `enum` bindings. ConstInit holds the
	// folded literal expression for scalar constants so codegen can inline
	// them at use sites.
	Const     bool
	ConstInit ast.Expr

	// storage assigned by backend
	Loc storage
}

type storageKind int

const (
	locNone storageKind = iota
	locReg
	locXMM
	locStack
	locEnv
)

type storage struct {
	kind storageKind
	reg  int // Reg for GPR/XMM, slot index for stack, env slot for env
}

type FuncInfo struct {
	ID       int
	Name     string
	Lit      *ast.FuncLit
	Parent   *FuncInfo
	Children []*FuncInfo
	Body     []ast.Stmt // for main
	IsMain   bool

	Params        []*Symbol
	VarargSym     *Symbol
	Locals        []*Symbol
	DeclSym       *Symbol // binding of the function's own declaration (for safe self-recursion)
	DeclAssign    int     // AssignCount at declaration time
	ReturnType    Type    // first return value
	ReturnTypes   []Type  // inferred type per return position
	ReturnCount   int     // static max number of returned values (>=1 for normal functions)
	Multi         bool    // true when the function uses the Ret multi-value ABI
	CanReturnZero bool    // true when the function may return zero values (bare return / fallthrough)

	// Escaped is true when the function value is used outside direct calls
	// (stored in a table/global, passed as a value, or a literal expression),
	// so its parameters must remain dynamic (Any).
	Escaped bool

	// TailCalls is set by codegen analysis when the function body contains at
	// least one return tail call that is compiled to the trampoline protocol.
	// All direct call sites then call tcall_<ID> instead of fn_<ID>.
	TailCalls bool

	// filled by the resolver during return-shape analysis
	shapeInit bool

	OwnCaptured []*Symbol // symbols owned by this function that live in its env
	EnvSlots    int
	NeedsEnv    bool
	// EnvAlloc is true when this function really needs its own environment
	// object. Leaf functions that only read ancestor captures can reuse
	// parent_env directly (avoids per-call allocation in recursive functions).
	EnvAlloc bool

	// filled by codegen
	CodeLabel     int
	WrapperLabel  int
	StaticClosure int
	UsesEnv       bool
	MaxTemps      int
	FrameSize     int
	SavedGPR      []int
	SavedXMM      []int
	EnvOff        int
	NumStackLocs  int
	NumGPRLocs    int
	NumXMMLocs    int
}

type forInfo struct {
	Sym      *Symbol
	LimitSym *Symbol
	StepSym  *Symbol
}

type resolver struct {
	program *ast.Program

	funcs      []*FuncInfo
	funcsByLit map[*ast.FuncLit]*FuncInfo
	mainFn     *FuncInfo

	scopes    []map[string]*Symbol
	curFunc   *FuncInfo
	nextSymID int
	loopDepth int

	varSym       map[*ast.Var]*Symbol
	builtinRef   map[*ast.Var]string
	localSyms    map[*ast.LocalStmt][]*Symbol
	localFuncSym map[*ast.LocalFuncStmt]*Symbol
	funcDeclSym  map[*ast.FuncDeclStmt]*Symbol
	forInfos     map[*ast.ForNumStmt]*forInfo
	forInSyms    map[*ast.ForInStmt][]*Symbol
	breakDepth   []int // loop nesting per function for validation

	globals    map[string]*Symbol
	globalList []*Symbol

	strs   []string
	strMap map[string]int

	changed      bool
	err          error
	validated    bool
	usesCallback bool // program calls ffi.callback (emit trampoline pool)

	file string // fallback source file name for diagnostics

	// interfaces / implements validation
	ifaceSyms    map[*ast.InterfaceStmt]*Symbol
	ifaceMethods map[*Symbol][]string
	implSites    []implSite
	structMethod map[*Symbol]map[string]bool

	// goto / label validation
	labelBlocks map[*ast.LabelStmt]*labelDecl
	gotoTarget  map[*ast.GotoStmt]*labelDecl
	gotoCtxs    []*gotoFuncCtx
	localDepth  int
	depthStack  []int
	nextLabelID int
}

type implSite struct {
	line      int
	fn        *FuncInfo
	structSym *Symbol
	ifaceSym  *Symbol
	structNm  string
	ifaceNm   string
}

type labelBlock struct {
	labels map[string]*labelDecl
	gotos  []*gotoRef
	parent int // index of enclosing block in the same function, -1 for function root
}

type labelDecl struct {
	name       string
	line       int
	localDepth int
	stmt       *ast.LabelStmt
	id         int
}

type gotoRef struct {
	stmt       *ast.GotoStmt
	localDepth int
	block      *labelBlock
	fn         *FuncInfo
}

type gotoFuncCtx struct {
	fn       *FuncInfo
	blocks   []*labelBlock
	curBlock int // index of innermost active block, -1 outside any
}

var builtinNames = map[string]bool{
	"print": true, "type": true, "tostring": true, "tonumber": true,
	"assert": true, "error": true, "pairs": true, "ipairs": true,
	"math": true, "string": true, "table": true, "select": true, "rawlen": true,
	"rawget": true, "rawset": true,
	"io": true, "os": true, "ffi": true, "require": true, "__setproto": true,
	"thread": true, "gc": true, "buffer": true, "debug": true,
	"pcall": true, "xpcall": true,
	"coroutine": true, "native": true,
	"utf8": true, "json": true, "compress": true, "net": true, "http": true,
	"random": true, "date": true, "log": true, "fs": true,
	"setmetatable": true, "getmetatable": true, "implements": true,
}

func isBuiltinMethod(ns, name string) bool {
	switch ns {
	case "math":
		switch name {
		case "abs", "floor", "ceil", "sqrt", "sin", "cos", "tan", "asin", "acos", "atan",
			"exp", "log", "min", "max", "pow", "fmod", "deg", "rad", "sign", "round",
			"tointeger", "type", "ult", "atan2", "hypot", "clamp", "lerp", "isnan", "isinf",
			"log2", "log10", "cbrt":
			return true
		}
		return false
	case "string":
		switch name {
		case "len", "sub", "upper", "lower", "rep", "reverse", "byte", "char", "find", "format",
			"split", "trim", "starts_with", "ends_with", "contains", "replace",
			"pad_left", "pad_right", "hex", "unhex",
			"match", "gmatch", "matches", "gsub":
			return true
		}
		return false
	case "table":
		switch name {
		case "insert", "remove", "concat", "unpack", "pack", "clear", "sort",
			"clone", "contains", "index_of", "reverse", "slice", "keys", "values",
			"map", "filter", "reduce", "weak", "weakmode":
			return true
		}
		return false
	case "os":
		switch name {
		case "time", "clock", "exit", "getenv", "execute", "remove", "rename",
			"sleep", "getcwd", "platform", "args", "mkdir", "listdir", "timestamp",
			"date", "difftime":
			return true
		}
		return false
	case "io":
		switch name {
		case "open", "close", "read", "write", "flush", "readfile", "writefile",
			"exists", "size", "appendfile":
			return true
		}
		return false
	case "ffi":
		switch name {
		case "load", "sym", "close", "call_i", "call_d", "call", "ptr_add", "ptr_diff",
			"alloc", "free", "errno", "string",
			"read_u8", "read_i8", "read_u16", "read_i16", "read_u32", "read_i32",
			"read_i64", "read_f32", "read_f64",
			"write_u8", "write_i8", "write_u16", "write_i16", "write_u32", "write_i32",
			"write_i64", "write_f32", "write_f64", "callback", "free_callback":
			return true
		}
		return false
	case "coroutine":
		switch name {
		case "create", "resume", "yield", "status", "wrap", "running", "isyieldable":
			return true
		}
		return false
	case "native":
		// native.<name> is handled as a runtime registry lookup by codegen.
		return true
	case "thread":
		switch name {
		case "spawn", "join", "detach", "is_done", "yield", "sleep", "id", "count",
			"mutex", "lock", "unlock", "with", "channel", "send", "recv", "try_recv",
			"close", "is_closed":
			return true
		}
		return false
	case "gc":
		switch name {
		case "collect", "step", "count", "stats", "pause", "resume", "is_paused", "threshold":
			return true
		}
		return false
	case "buffer":
		switch name {
		case "new", "from_string", "to_string", "len",
			"get_u8", "get_i8", "get_u16", "get_i16", "get_u32", "get_i32", "get_i64", "get_u64",
			"get_f32", "get_f64",
			"set_u8", "set_i8", "set_u16", "set_i16", "set_u32", "set_i32", "set_i64", "set_u64",
			"set_f32", "set_f64", "fill", "copy", "slice":
			return true
		}
		return false
	case "debug":
		switch name {
		case "traceback", "getinfo":
			return true
		}
		return false
	case "utf8":
		switch name {
		case "len", "sub", "codepoint", "char", "upper", "lower", "valid", "chars",
			"codepoints", "offset", "reverse", "normalize":
			return true
		}
		return false
	case "json":
		switch name {
		case "encode", "encode_pretty", "decode":
			return true
		}
		return false
	case "compress":
		switch name {
		case "gzip", "gunzip", "zlib", "unzlib", "deflate", "inflate", "crc32", "adler32":
			return true
		}
		return false
	case "net":
		switch name {
		case "tcp_listen", "tcp_accept", "tcp_connect", "send", "recv", "recv_exact",
			"settimeout", "close", "address", "peer", "resolve", "udp_bind", "udp_sendto",
			"udp_recvfrom", "udp_connect", "udp_send", "udp_recv":
			return true
		}
		return false
	case "http":
		switch name {
		case "get", "post", "request":
			return true
		}
		return false
	case "random":
		switch name {
		case "seed", "int", "range", "float", "bool", "choice", "shuffle", "bytes", "next":
			return true
		}
		return false
	case "date":
		switch name {
		case "now", "millis", "format", "utc", "parts", "from_parts", "iso8601", "parse":
			return true
		}
		return false
	case "log":
		switch name {
		case "set_level", "get_level", "set_timestamp", "set_sink", "close_sink",
			"log", "debug", "info", "warn", "error":
			return true
		}
		return false
	case "fs":
		switch name {
		case "join", "basename", "dirname", "ext", "abspath", "exists", "is_file",
			"is_dir", "is_symlink", "size", "mkdir", "makedirs", "remove", "copy",
			"rename", "atomic_write", "listdir", "walk", "temp_file", "temp_dir",
			"watch", "watch_poll", "watch_close", "symlink":
			return true
		}
		return false
	}
	return false
}

func isBuiltinNamespace(ns string) bool {
	switch ns {
	case "math", "string", "table", "os", "io", "ffi", "thread", "gc", "buffer", "debug", "coroutine",
		"utf8", "json", "compress", "net", "http", "random", "date", "log", "fs":
		return true
	}
	return false
}

func isStringMethod(name string) bool {
	switch name {
	case "len", "sub", "upper", "lower", "rep", "reverse", "byte", "find", "format",
		"split", "trim", "starts_with", "ends_with", "contains", "replace",
		"pad_left", "pad_right", "hex", "unhex",
		"match", "gmatch", "matches", "gsub":
		return true
	}
	return false
}

func isTableMethod(name string) bool {
	switch name {
	case "insert", "remove", "concat", "clear", "sort", "pack", "clone", "contains",
		"index_of", "reverse", "slice", "keys", "values", "map", "filter", "reduce":
		return true
	}
	return false
}

func internalString(s string) int {
	_ = s
	return 0
}

func (r *resolver) internString(s string) int {
	if i, ok := r.strMap[s]; ok {
		return i
	}
	i := len(r.strs)
	r.strs = append(r.strs, s)
	r.strMap[s] = i
	return i
}

// ResolveProgram analyzes the parsed program: name resolution and type inference.
func ResolveProgram(p *ast.Program) (*resolver, error) {
	return ResolveProgramWithFile(p, "main.lu")
}

// ResolveProgramWithFile is like ResolveProgram but uses file as the source
// file name shown in compile-time diagnostic positions for non-module code.
func ResolveProgramWithFile(p *ast.Program, file string) (*resolver, error) {
	if file == "" {
		file = "main.lu"
	}
	r := &resolver{
		program:      p,
		file:         file,
		funcsByLit:   map[*ast.FuncLit]*FuncInfo{},
		varSym:       map[*ast.Var]*Symbol{},
		builtinRef:   map[*ast.Var]string{},
		localSyms:    map[*ast.LocalStmt][]*Symbol{},
		localFuncSym: map[*ast.LocalFuncStmt]*Symbol{},
		funcDeclSym:  map[*ast.FuncDeclStmt]*Symbol{},
		forInfos:     map[*ast.ForNumStmt]*forInfo{},
		forInSyms:    map[*ast.ForInStmt][]*Symbol{},
		globals:      map[string]*Symbol{},
		strMap:       map[string]int{},
		ifaceSyms:    map[*ast.InterfaceStmt]*Symbol{},
		ifaceMethods: map[*Symbol][]string{},
		structMethod: map[*Symbol]map[string]bool{},
		labelBlocks:  map[*ast.LabelStmt]*labelDecl{},
		gotoTarget:   map[*ast.GotoStmt]*labelDecl{},
	}
	main := &FuncInfo{ID: 0, Name: "main", IsMain: true, Body: p.Stmts, EnvSlots: 0}
	r.funcs = append(r.funcs, main)
	r.mainFn = main
	r.curFunc = main
	r.gotoCtxs = append(r.gotoCtxs, &gotoFuncCtx{fn: main, curBlock: -1})
	r.pushScope(main)
	for _, st := range p.Stmts {
		r.resolveStmt(main, st)
	}
	r.popScope()
	r.resolveGotoCtx(main)
	r.gotoCtxs = r.gotoCtxs[:len(r.gotoCtxs)-1]
	if r.err != nil {
		return nil, r.err
	}
	r.validateImpls()
	if r.err != nil {
		return nil, r.err
	}
	r.markEscapes()

	// global symbols index
	for _, g := range r.globalList {
		g.GSlot = len(r.globalList)
		_ = g
	}
	// assign global slots (map iteration built order via slice)
	for i, g := range r.globalList {
		g.GSlot = i
	}

	// Functions that can fall through return nil implicitly; seed their return
	// type with nil so it joins correctly with explicit returns.
	for _, fn := range r.funcs {
		body := fn.Body
		if fn.Lit != nil {
			body = fn.Lit.Body
		}
		if blockFallsThrough(body) {
			r.joinFuncReturn(fn, Type{K: KNil})
		}
	}

	// type inference fixpoint
	for iter := 0; iter < 80; iter++ {
		r.changed = false
		r.inferAll()
		if !r.changed {
			break
		}
	}
	// Return-shape fixpoint: discovers how many values each function returns
	// (including propagation through `return f()` and `...`).
	for iter := 0; iter < 60; iter++ {
		r.changed = false
		r.computeReturnShapes()
		r.inferAll()
		if !r.changed {
			break
		}
	}

	// Globals may be read before their first assignment, where they must
	// observe nil.  Keep every global boxed (Val, zero-initialized to T_NIL)
	// so read-before-write and dynamic reassignments are always safe.
	for _, g := range r.globalList {
		g.Type = Type{K: KAny}
	}
	// Escaped functions may be called dynamically with any argument types;
	// keep their parameters boxed Any and never specialize them from body ops.
	for _, fn := range r.funcs {
		if fn.Escaped {
			for _, p := range fn.Params {
				p.Type = Type{K: KAny}
			}
		}
	}
	for _, fn := range r.funcs {
		for _, s := range fn.Locals {
			// Parameters/captured variables can receive runtime values that
			// were not statically inferred (dynamic callers, pcall, closures).
			// Never finalize them as scalar nil values.
			if s.Type.K == KNil && (s.Param || s.Captured) {
				s.Type = Type{K: KAny}
				continue
			}
			if s.Type.K == KUnknown {
				s.Type = Type{K: KAny}
			}
		}
		if fn.ReturnType.K == KUnknown {
			fn.ReturnType = Type{K: KAny}
		}
	}
	// one more inference pass with finalized types so callInfos are stable
	r.computeReturnShapes()
	r.inferAll()
	r.computeReturnShapes()
	r.finalize()
	if r.err != nil {
		return nil, r.err
	}
	for _, fn := range r.funcs {
		if err := r.validateFunc(fn); err != nil {
			return nil, err
		}
	}
	for _, fn := range r.funcs {
		alloc := len(fn.OwnCaptured) > 0
		for _, ch := range fn.Children {
			if ch.NeedsEnv {
				alloc = true
			}
		}
		fn.EnvAlloc = alloc
	}
	return r, nil
}

func (r *resolver) errf(format string, args ...any) {
	if r.err == nil {
		r.err = fmt.Errorf(format, args...)
	}
}

// posError is a compile-time diagnostic with a source file and line.
type posError struct {
	file string
	line int
	msg  string
}

func (e *posError) Error() string {
	switch {
	case e.file != "" && e.line > 0:
		return fmt.Sprintf("%s:%d: %s", e.file, e.line, e.msg)
	case e.file != "":
		return fmt.Sprintf("%s: %s", e.file, e.msg)
	case e.line > 0:
		return fmt.Sprintf("%d: %s", e.line, e.msg)
	}
	return e.msg
}

// withPos attaches a source position to err unless it already carries one.
func withPos(err error, file string, line int) error {
	if err == nil {
		return nil
	}
	if pe, ok := err.(*posError); ok {
		if pe.line > 0 {
			return err
		}
		if line <= 0 {
			if pe.file == "" && file != "" {
				return &posError{file: file, line: pe.line, msg: pe.msg}
			}
			return err
		}
		f := pe.file
		if f == "" {
			f = file
		}
		return &posError{file: f, line: line, msg: pe.msg}
	}
	if line <= 0 && file == "" {
		return err
	}
	return &posError{file: file, line: line, msg: err.Error()}
}

func (r *resolver) fileForFunc(fn *FuncInfo) string {
	for f := fn; f != nil; f = f.Parent {
		if f.Lit != nil && f.Lit.ModuleID != "" && f.Lit.ModuleID != "prelude" {
			id := f.Lit.ModuleID
			if strings.HasSuffix(id, ".lu") {
				return id
			}
			return id + ".lu"
		}
	}
	return r.file
}

func (r *resolver) errAt(fn *FuncInfo, line int, format string, args ...any) {
	if r.err != nil {
		return
	}
	err := fmt.Errorf(format, args...)
	if fn != nil {
		r.err = withPos(err, r.fileForFunc(fn), line)
	} else {
		r.err = err
	}
}

func stmtLineOf(st ast.Stmt) int {
	switch s := st.(type) {
	case *ast.LocalStmt:
		return s.Line
	case *ast.LocalFuncStmt:
		return s.Line
	case *ast.AssignStmt:
		return s.Line
	case *ast.FuncDeclStmt:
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

func exprLineOf(e ast.Expr) int {
	switch x := e.(type) {
	case *ast.IntLit:
		return x.Line
	case *ast.FloatLit:
		return x.Line
	case *ast.StringLit:
		return x.Line
	case *ast.BoolLit:
		return x.Line
	case *ast.NilLit:
		return x.Line
	case *ast.ParenExpr:
		return x.Line
	case *ast.Var:
		return x.Line
	case *ast.Vararg:
		return x.Line
	case *ast.FuncLit:
		return x.Line
	case *ast.CallExpr:
		if x.Line > 0 {
			return x.Line
		}
		return exprLineOf(x.Callee)
	case *ast.MethodCallExpr:
		if x.Line > 0 {
			return x.Line
		}
		return exprLineOf(x.X)
	case *ast.UnaryExpr:
		return x.Line
	case *ast.BinaryExpr:
		return x.Line
	case *ast.TableLit:
		if x.Line > 0 {
			return x.Line
		}
		for _, f := range x.Fields {
			if l := exprLineOf(f.Value); l > 0 {
				return l
			}
			if l := exprLineOf(f.Key); l > 0 {
				return l
			}
		}
	case *ast.IndexExpr:
		if l := exprLineOf(x.X); l > 0 {
			return l
		}
		return exprLineOf(x.Index)
	}
	return 0
}

func (r *resolver) pushScope(fn *FuncInfo) {
	r.scopes = append(r.scopes, map[string]*Symbol{})
	r.depthStack = append(r.depthStack, r.localDepth)
	if n := len(r.gotoCtxs); n > 0 {
		ctx := r.gotoCtxs[n-1]
		idx := len(ctx.blocks)
		ctx.blocks = append(ctx.blocks, &labelBlock{labels: map[string]*labelDecl{}, parent: ctx.curBlock})
		ctx.curBlock = idx
	}
}

func (r *resolver) popScope() {
	r.scopes = r.scopes[:len(r.scopes)-1]
	if n := len(r.depthStack); n > 0 {
		r.localDepth = r.depthStack[n-1]
		r.depthStack = r.depthStack[:n-1]
	}
	if n := len(r.gotoCtxs); n > 0 {
		ctx := r.gotoCtxs[n-1]
		if ctx.curBlock >= 0 {
			ctx.curBlock = ctx.blocks[ctx.curBlock].parent
		}
	}
}

func (r *resolver) curLabelBlock() *labelBlock {
	n := len(r.gotoCtxs)
	if n == 0 {
		return nil
	}
	ctx := r.gotoCtxs[n-1]
	if ctx.curBlock < 0 {
		return nil
	}
	return ctx.blocks[ctx.curBlock]
}

func (r *resolver) resolveGotoCtx(fn *FuncInfo) {
	n := len(r.gotoCtxs)
	if n == 0 {
		return
	}
	ctx := r.gotoCtxs[n-1]
	for idx, blk := range ctx.blocks {
		for _, ref := range blk.gotos {
			var found *labelDecl
			for j := idx; j >= 0; j = ctx.blocks[j].parent {
				if d, ok := ctx.blocks[j].labels[ref.stmt.Name]; ok {
					found = d
					break
				}
			}
			if found == nil {
				r.errAt(fn, ref.stmt.Line, "semantic error: no visible label '%s' for goto", ref.stmt.Name)
				continue
			}
			if ref.localDepth < found.localDepth {
				r.errAt(fn, ref.stmt.Line, "semantic error: goto '%s' jumps into the scope of a local", ref.stmt.Name)
				continue
			}
			r.gotoTarget[ref.stmt] = found
		}
	}
}

func (r *resolver) recordStructMethod(tgt ast.Expr) {
	idx, ok := tgt.(*ast.IndexExpr)
	if !ok {
		return
	}
	sl, ok := unwrapParen(idx.Index).(*ast.StringLit)
	if !ok {
		return
	}
	v, ok := unwrapParen(idx.X).(*ast.Var)
	if !ok {
		return
	}
	sym := r.varSym[v]
	if sym == nil {
		return
	}
	m := r.structMethod[sym]
	if m == nil {
		m = map[string]bool{}
		r.structMethod[sym] = m
	}
	m[sl.Value] = true
}

func (r *resolver) validateImpls() {
	for _, site := range r.implSites {
		req := r.ifaceMethods[site.ifaceSym]
		have := r.structMethod[site.structSym]
		for _, m := range req {
			if !have[m] {
				r.errAt(site.fn, site.line, "type/semantic error: struct %q does not implement interface %q: missing method %q", site.structNm, site.ifaceNm, m)
				return
			}
		}
	}
}

func (r *resolver) declare(name string, owner *FuncInfo, typ Type) *Symbol {
	return r.declareAt(0, name, owner, typ)
}

func (r *resolver) declareAt(line int, name string, owner *FuncInfo, typ Type) *Symbol {
	// duplicate in current block?
	top := r.scopes[len(r.scopes)-1]
	if _, exists := top[name]; exists {
		r.errAt(owner, line, "semantic error: local %q already declared in this scope", name)
		return &Symbol{}
	}
	s := &Symbol{ID: r.nextSymID, Name: name, Owner: owner, Type: typ, EnvSlot: -1}
	r.nextSymID++
	r.localDepth++
	owner.Locals = append(owner.Locals, s)
	top[name] = s
	return s
}

func (r *resolver) lookup(name string) (*Symbol, bool) {
	for i := len(r.scopes) - 1; i >= 0; i-- {
		if s, ok := r.scopes[i][name]; ok {
			return s, true
		}
	}
	return nil, false
}

func (r *resolver) global(name string) *Symbol {
	if g, ok := r.globals[name]; ok {
		return g
	}
	g := &Symbol{Name: name, IsGlobal: true, Type: Type{K: KUnknown}, EnvSlot: -1}
	r.globals[name] = g
	r.globalList = append(r.globalList, g)
	// A global declaration/assignment shadows a builtin of the same name,
	// including references resolved earlier in the program.
	if builtinNames[name] {
		for v, bn := range r.builtinRef {
			if bn == name {
				delete(r.builtinRef, v)
				r.varSym[v] = g
				g.UseCount++
			}
		}
	}
	return g
}

func (r *resolver) markCaptured(sym *Symbol) {
	if sym.IsGlobal {
		return
	}
	if sym.Owner == r.curFunc {
		return
	}
	if sym.EnvSlot < 0 {
		sym.Captured = true
		sym.EnvSlot = sym.Owner.EnvSlots
		sym.Owner.EnvSlots++
		sym.Owner.OwnCaptured = append(sym.Owner.OwnCaptured, sym)
	}
	// every function between the current function and the owner needs an env
	for f := r.curFunc; f != nil; f = f.Parent {
		f.NeedsEnv = true
		if f == sym.Owner {
			break
		}
	}
}

func (r *resolver) resolveVar(v *ast.Var, isAssign bool) *Symbol {
	if sym, ok := r.lookup(v.Name); ok {
		r.varSym[v] = sym
		r.markCaptured(sym)
		w := 1 << uint(minInt(r.loopDepth, 6))
		if isAssign {
			sym.AssignCount++
			sym.Weight += w
		} else {
			sym.UseCount++
			sym.Weight += w
		}
		return sym
	}
	if !isAssign {
		if existing, ok := r.globals[v.Name]; ok {
			r.varSym[v] = existing
			existing.UseCount++
			existing.Weight += 1 << uint(minInt(r.loopDepth, 6))
			return existing
		}
		if builtinNames[v.Name] {
			r.builtinRef[v] = v.Name
			return nil
		}
	}
	g := r.global(v.Name)
	r.varSym[v] = g
	if isAssign {
		g.AssignCount++
		g.Weight += 1 << uint(minInt(r.loopDepth, 6))
	} else {
		g.UseCount++
		g.Weight += 1 << uint(minInt(r.loopDepth, 6))
	}
	return g
}

// isScalarConstLit reports whether e is a literal scalar that can safely be
// inlined at each use of a constant binding.
func isScalarConstLit(e ast.Expr) bool {
	switch x := e.(type) {
	case *ast.IntLit, *ast.FloatLit, *ast.StringLit, *ast.BoolLit, *ast.NilLit:
		return true
	case *ast.UnaryExpr:
		if x.Op == "-" {
			switch x.X.(type) {
			case *ast.IntLit, *ast.FloatLit:
				return true
			}
		}
	}
	return false
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// ---------------- name resolution pass ----------------

// markEscapes identifies function symbols/literals whose value may be invoked
// dynamically (through tables, globals, aliases, or as call arguments). Such
// functions keep all parameters as dynamic Any.
func (r *resolver) markEscapes() {
	var walkExpr func(e ast.Expr, directCallee bool)
	var walkStmt func(st ast.Stmt)
	var walkList func(stmts []ast.Stmt)
	walkList = func(stmts []ast.Stmt) {
		for _, st := range stmts {
			walkStmt(st)
		}
	}
	walkExpr = func(e ast.Expr, directCallee bool) {
		if e == nil {
			return
		}
		switch x := e.(type) {
		case *ast.Var:
			if !directCallee {
				if sym := r.varSym[x]; sym != nil {
					sym.Escapes = true
				}
			}
		case *ast.ParenExpr:
			walkExpr(x.X, directCallee)
		case *ast.FuncLit:
			if fi := r.funcsByLit[x]; fi != nil {
				fi.Escaped = true
			}
			walkList(x.Body)
		case *ast.CallExpr:
			walkExpr(x.Callee, true)
			for _, a := range x.Args {
				walkExpr(a, false)
			}
		case *ast.MethodCallExpr:
			walkExpr(x.X, false)
			for _, a := range x.Args {
				walkExpr(a, false)
			}
		case *ast.UnaryExpr:
			walkExpr(x.X, false)
		case *ast.BinaryExpr:
			walkExpr(x.Left, false)
			walkExpr(x.Right, false)
		case *ast.IndexExpr:
			walkExpr(x.X, false)
			walkExpr(x.Index, false)
		case *ast.TableLit:
			for _, f := range x.Fields {
				walkExpr(f.Key, false)
				walkExpr(f.Value, false)
			}
		}
	}
	walkStmt = func(st ast.Stmt) {
		if st == nil {
			return
		}
		switch s := st.(type) {
		case *ast.LocalStmt:
			for _, v := range s.Values {
				walkExpr(v, false)
			}
		case *ast.LocalFuncStmt:
			if fi := r.funcsByLit[s.Func]; fi != nil {
				walkList(s.Func.Body)
			}
		case *ast.FuncDeclStmt:
			if fi := r.funcsByLit[s.Func]; fi != nil {
				if sym := r.funcDeclSym[s]; sym == nil || sym.IsGlobal {
					fi.Escaped = true
				}
				walkList(s.Func.Body)
			}
		case *ast.AssignStmt:
			for _, t := range s.Targets {
				if idx, ok := t.(*ast.IndexExpr); ok {
					walkExpr(idx.X, false)
					walkExpr(idx.Index, false)
				}
			}
			for _, v := range s.Values {
				walkExpr(v, false)
			}
		case *ast.ExprStmt:
			walkExpr(s.X, false)
		case *ast.ReturnStmt:
			for _, v := range s.Values {
				walkExpr(v, false)
			}
		case *ast.GroupStmt:
			walkList(s.Stmts)
		case *ast.DoStmt:
			walkList(s.Body)
		case *ast.DeferStmt:
			walkExpr(s.X, false)
		case *ast.WhileStmt:
			walkExpr(s.Cond, false)
			walkList(s.Body)
		case *ast.RepeatStmt:
			walkList(s.Body)
			walkExpr(s.Cond, false)
		case *ast.ForNumStmt:
			walkExpr(s.Start, false)
			walkExpr(s.Limit, false)
			walkExpr(s.Step, false)
			walkList(s.Body)
		case *ast.ForInStmt:
			walkExpr(s.Table, false)
			walkList(s.Body)
		case *ast.IfStmt:
			for _, c := range s.Clauses {
				walkExpr(c.Cond, false)
				walkList(c.Body)
			}
			walkList(s.Else)
		}
	}
	walkList(r.program.Stmts)
	for _, fn := range r.funcs {
		if fn.DeclSym != nil && fn.DeclSym.Escapes {
			fn.Escaped = true
		}
	}
}

func (r *resolver) resolveFunc(lit *ast.FuncLit, name string) *FuncInfo {
	parent := r.curFunc
	fn := &FuncInfo{ID: len(r.funcs), Name: name, Lit: lit, Parent: parent}
	r.funcs = append(r.funcs, fn)
	r.funcsByLit[lit] = fn
	parent.Children = append(parent.Children, fn)

	oldFunc := r.curFunc
	oldBreak := r.breakDepth
	oldLoopDepth := r.loopDepth
	oldLocalDepth := r.localDepth
	r.curFunc = fn
	r.breakDepth = nil
	r.loopDepth = 0
	r.localDepth = 0
	r.gotoCtxs = append(r.gotoCtxs, &gotoFuncCtx{fn: fn, curBlock: -1})
	r.pushScope(fn)
	for _, p := range lit.Params {
		s := r.declareAt(lit.Line, p, fn, Type{K: KUnknown})
		s.Param = true
		fn.Params = append(fn.Params, s)
	}
	if lit.Vararg {
		v := &Symbol{ID: r.nextSymID, Name: "...", Owner: fn, Type: Type{K: KTable}, EnvSlot: -1, Param: true, Vararg: true}
		r.nextSymID++
		fn.Locals = append(fn.Locals, v)
		fn.VarargSym = v
	}
	for _, st := range lit.Body {
		r.resolveStmt(fn, st)
	}
	r.resolveGotoCtx(fn)
	r.popScope()
	r.gotoCtxs = r.gotoCtxs[:len(r.gotoCtxs)-1]
	r.curFunc = oldFunc
	r.breakDepth = oldBreak
	r.loopDepth = oldLoopDepth
	r.localDepth = oldLocalDepth
	return fn
}

func (r *resolver) resolveFuncLitExpr(lit *ast.FuncLit, name string) *FuncInfo {
	return r.resolveFunc(lit, name)
}

// funcTargetName derives a readable display name for `function a.b.c()` and
// `function T:m()` declarations whose target is not a plain variable.
func funcTargetName(e ast.Expr) string {
	switch t := e.(type) {
	case *ast.Var:
		return t.Name
	case *ast.ParenExpr:
		return funcTargetName(t.X)
	case *ast.IndexExpr:
		key := ""
		if sl, ok := t.Index.(*ast.StringLit); ok {
			key = sl.Value
		}
		base := funcTargetName(t.X)
		if key == "" {
			return base
		}
		if base == "" {
			return key
		}
		return base + "." + key
	}
	return ""
}

func (r *resolver) resolveStmt(fn *FuncInfo, st ast.Stmt) {
	switch s := st.(type) {
	case *ast.LocalStmt:
		// Initializers are evaluated in the enclosing scope, before the new
		// names enter scope (so `local x = x + 1` reads the outer x).
		for _, v := range s.Values {
			r.resolveExpr(v)
		}
		syms := make([]*Symbol, len(s.Names))
		for i, n := range s.Names {
			syms[i] = r.declareAt(s.Line, n, fn, Type{K: KUnknown})
			if i < len(s.Values) {
				syms[i].HasInit = true
			}
			if s.Const {
				syms[i].Const = true
				if i < len(s.Values) {
					if isScalarConstLit(s.Values[i]) {
						syms[i].ConstInit = s.Values[i]
					}
				}
			}
		}
		r.localSyms[s] = syms
	case *ast.LocalFuncStmt:
		sym := r.declareAt(s.Line, s.Name, fn, Type{K: KUnknown})
		sym.HasInit = true
		r.localFuncSym[s] = sym
		display := s.Name
		if mid := s.Func.ModuleID; mid != "" && mid != "prelude" && strings.HasPrefix(s.Name, "__lu_module_") {
			display = "module " + mid
		}
		fi := r.resolveFunc(s.Func, display)
		if fi != nil {
			fi.DeclSym = sym
			fi.DeclAssign = sym.AssignCount
		}
	case *ast.FuncDeclStmt:
		var sym *Symbol
		if v, ok := s.Target.(*ast.Var); ok {
			sym = r.resolveVar(v, true)
		} else {
			r.resolveExpr(s.Target)
			r.recordStructMethod(s.Target)
		}
		r.funcDeclSym[s] = sym
		name := exprDisplayName(s.Target)
		if sym != nil {
			name = sym.Name
		} else {
			name = funcTargetName(s.Target)
		}
		fi := r.resolveFunc(s.Func, name)
		if fi != nil && sym != nil {
			fi.DeclSym = sym
			fi.DeclAssign = sym.AssignCount
		}
	case *ast.AssignStmt:
		for _, t := range s.Targets {
			switch tt := t.(type) {
			case *ast.Var:
				r.resolveVar(tt, true)
			case *ast.IndexExpr:
				r.resolveExpr(tt.X)
				r.resolveExpr(tt.Index)
				r.recordStructMethod(tt)
			}
		}
		for _, v := range s.Values {
			r.resolveExpr(v)
		}
	case *ast.GotoStmt:
		if blk := r.curLabelBlock(); blk != nil {
			blk.gotos = append(blk.gotos, &gotoRef{stmt: s, localDepth: r.localDepth, block: blk, fn: fn})
		} else {
			r.errAt(fn, s.Line, "semantic error: no visible label '%s' for goto", s.Name)
		}
	case *ast.LabelStmt:
		if blk := r.curLabelBlock(); blk != nil {
			if _, dup := blk.labels[s.Name]; dup {
				r.errAt(fn, s.Line, "semantic error: duplicate label '%s' in this block", s.Name)
				break
			}
			r.nextLabelID++
			d := &labelDecl{name: s.Name, line: s.Line, localDepth: r.localDepth, stmt: s, id: r.nextLabelID}
			blk.labels[s.Name] = d
			r.labelBlocks[s] = d
		}
	case *ast.InterfaceStmt:
		sym := r.declareAt(s.Line, s.Name, fn, Type{K: KTable})
		sym.HasInit = true
		r.ifaceSyms[s] = sym
		r.ifaceMethods[sym] = s.Methods
	case *ast.ImplementsStmt:
		structSym, ok := r.lookup(s.Struct)
		if !ok {
			r.errAt(fn, s.Line, "semantic error: unknown struct %q in implements clause", s.Struct)
			break
		}
		for _, iname := range s.Interfaces {
			isym, ok := r.lookup(iname)
			if !ok {
				r.errAt(fn, s.Line, "semantic error: unknown interface %q in implements clause", iname)
				break
			}
			if _, isIface := r.ifaceMethods[isym]; !isIface {
				r.errAt(fn, s.Line, "semantic error: %q is not an interface", iname)
				break
			}
			r.implSites = append(r.implSites, implSite{line: s.Line, fn: fn, structSym: structSym, ifaceSym: isym, structNm: s.Struct, ifaceNm: iname})
		}
	case *ast.GroupStmt:
		for _, b := range s.Stmts {
			r.resolveStmt(fn, b)
		}
	case *ast.ExprStmt:
		r.resolveExpr(s.X)
	case *ast.DeferStmt:
		r.desugarDefer(s)
		r.resolveExpr(s.X)
	case *ast.ReturnStmt:
		for _, v := range s.Values {
			r.resolveExpr(v)
		}
	case *ast.BreakStmt:
		if len(r.breakDepth) == 0 {
			r.errAt(fn, s.Line, "semantic error: break outside loop")
		}
	case *ast.ContinueStmt:
		if len(r.breakDepth) == 0 {
			r.errAt(fn, s.Line, "semantic error: continue outside loop")
		}
	case *ast.DoStmt:
		r.pushScope(fn)
		for _, b := range s.Body {
			r.resolveStmt(fn, b)
		}
		r.popScope()
	case *ast.WhileStmt:
		r.resolveExpr(s.Cond)
		r.pushScope(fn)
		r.loopDepth++
		r.breakDepth = append(r.breakDepth, 1)
		for _, b := range s.Body {
			r.resolveStmt(fn, b)
		}
		r.breakDepth = r.breakDepth[:len(r.breakDepth)-1]
		r.loopDepth--
		r.popScope()
	case *ast.RepeatStmt:
		r.pushScope(fn)
		r.loopDepth++
		r.breakDepth = append(r.breakDepth, 1)
		for _, b := range s.Body {
			r.resolveStmt(fn, b)
		}
		r.breakDepth = r.breakDepth[:len(r.breakDepth)-1]
		r.loopDepth--
		// condition is evaluated inside the body scope in Lua
		r.resolveExpr(s.Cond)
		r.popScope()
	case *ast.ForNumStmt:
		r.resolveExpr(s.Start)
		r.resolveExpr(s.Limit)
		if s.Step != nil {
			r.resolveExpr(s.Step)
		}
		r.pushScope(fn)
		v := r.declareAt(s.Line, s.Var, fn, Type{K: KUnknown})
		v.Weight += 64
		v.HasInit = true
		lim := &Symbol{ID: r.nextSymID, Name: "__forlimit", Owner: fn, Type: Type{K: KUnknown}, EnvSlot: -1, HasInit: true}
		r.nextSymID++
		step := &Symbol{ID: r.nextSymID, Name: "__forstep", Owner: fn, Type: Type{K: KUnknown}, EnvSlot: -1, HasInit: true}
		r.nextSymID++
		lim.Weight += 32
		step.Weight += 32
		fn.Locals = append(fn.Locals, lim, step)
		r.forInfos[s] = &forInfo{Sym: v, LimitSym: lim, StepSym: step}
		r.loopDepth++
		r.breakDepth = append(r.breakDepth, 1)
		for _, b := range s.Body {
			r.resolveStmt(fn, b)
		}
		r.breakDepth = r.breakDepth[:len(r.breakDepth)-1]
		r.loopDepth--
		r.popScope()
	case *ast.ForInStmt:
		r.resolveExpr(s.Table)
		r.pushScope(fn)
		// type inferred later; key/value are Any for pairs, Int/Any for ipairs
		var syms []*Symbol
		for _, n := range s.Names {
			sym := r.declareAt(s.Line, n, fn, Type{K: KUnknown})
			sym.Weight += 32
			sym.HasInit = true
			syms = append(syms, sym)
		}
		r.forInSyms[s] = syms
		r.loopDepth++
		r.breakDepth = append(r.breakDepth, 1)
		for _, b := range s.Body {
			r.resolveStmt(fn, b)
		}
		r.breakDepth = r.breakDepth[:len(r.breakDepth)-1]
		r.loopDepth--
		r.popScope()
	case *ast.IfStmt:
		for _, c := range s.Clauses {
			r.resolveExpr(c.Cond)
			r.pushScope(fn)
			for _, b := range c.Body {
				r.resolveStmt(fn, b)
			}
			r.popScope()
		}
		if len(s.Else) > 0 {
			r.pushScope(fn)
			for _, b := range s.Else {
				r.resolveStmt(fn, b)
			}
			r.popScope()
		}
	}
}

// deferBuiltinCallee reports whether a deferred call target is a builtin
// function/namespace member (which cannot be captured as a first-class value)
// rather than a user-defined callable value.
func (r *resolver) deferBuiltinCallee(e ast.Expr) bool {
	switch cal := unwrapParen(e).(type) {
	case *ast.Var:
		if _, ok := r.lookup(cal.Name); ok {
			return false
		}
		if _, ok := r.globals[cal.Name]; ok {
			return false
		}
		return builtinNames[cal.Name]
	case *ast.IndexExpr:
		v, ok := unwrapParen(cal.X).(*ast.Var)
		if !ok {
			return false
		}
		if _, ok := r.lookup(v.Name); ok {
			return false
		}
		if _, ok := r.globals[v.Name]; ok {
			return false
		}
		if !builtinNames[v.Name] {
			return false
		}
		sl, ok := unwrapParen(cal.Index).(*ast.StringLit)
		if !ok {
			return false
		}
		return isBuiltinMethod(v.Name, sl.Value) || (v.Name == "math" && (sl.Value == "pi" || sl.Value == "huge" || sl.Value == "maxinteger" || sl.Value == "mininteger"))
	}
	return false
}

// desugarDefer rewrites `defer X` into an ordinary call of a synthetic thunk
// whose arguments are the values captured at defer time:
//
//	defer f(a, b)      -> defer (function(c, p0, p1) return c(p0, p1) end)(f, a, b)
//	defer print(a)     -> defer (function(p0) return print(p0) end)(a)
//	defer obj:m(a)     -> defer (function(o, p0) return o:m(p0) end)(obj, a)
//	defer expr         -> defer (function(c) return c() end)(expr)
//
// Codegen then evaluates the thunk and its arguments immediately and pushes
// them on the per-thread cleanup stack; the thunk runs when the enclosing
// block or function exits.
func (r *resolver) desugarDefer(s *ast.DeferStmt) {
	line := s.Line
	modID := ""
	if r.curFunc != nil && r.curFunc.Lit != nil {
		modID = r.curFunc.Lit.ModuleID
	}
	switch x := unwrapParen(s.X).(type) {
	case *ast.CallExpr:
		params := make([]string, 0, len(x.Args)+1)
		var captured []ast.Expr
		var bodyCall *ast.CallExpr
		if r.deferBuiltinCallee(x.Callee) {
			argVars := make([]ast.Expr, len(x.Args))
			for i := range x.Args {
				name := fmt.Sprintf("__defer_arg%d", i)
				params = append(params, name)
				argVars[i] = &ast.Var{Line: line, Name: name}
			}
			captured = append(captured, x.Args...)
			bodyCall = &ast.CallExpr{Line: line, Callee: x.Callee, Args: argVars}
		} else {
			cname := "__defer_fn"
			params = append(params, cname)
			captured = append(captured, x.Callee)
			argVars := make([]ast.Expr, len(x.Args))
			for i := range x.Args {
				name := fmt.Sprintf("__defer_arg%d", i)
				params = append(params, name)
				captured = append(captured, x.Args[i])
				argVars[i] = &ast.Var{Line: line, Name: name}
			}
			bodyCall = &ast.CallExpr{Line: line, Callee: &ast.Var{Line: line, Name: cname}, Args: argVars}
		}
		thunk := &ast.FuncLit{Line: line, ModuleID: modID, Params: params, Body: []ast.Stmt{
			&ast.ReturnStmt{Line: line, Values: []ast.Expr{bodyCall}},
		}}
		s.X = &ast.CallExpr{Line: line, Callee: thunk, Args: captured}
	case *ast.MethodCallExpr:
		params := make([]string, 0, len(x.Args)+1)
		captured := make([]ast.Expr, 0, len(x.Args)+1)
		recvName := "__defer_recv"
		params = append(params, recvName)
		captured = append(captured, x.X)
		argVars := make([]ast.Expr, len(x.Args))
		for i := range x.Args {
			name := fmt.Sprintf("__defer_arg%d", i)
			params = append(params, name)
			captured = append(captured, x.Args[i])
			argVars[i] = &ast.Var{Line: line, Name: name}
		}
		bodyCall := &ast.MethodCallExpr{Line: line, X: &ast.Var{Line: line, Name: recvName}, Name: x.Name, Args: argVars}
		thunk := &ast.FuncLit{Line: line, ModuleID: modID, Params: params, Body: []ast.Stmt{
			&ast.ReturnStmt{Line: line, Values: []ast.Expr{bodyCall}},
		}}
		s.X = &ast.CallExpr{Line: line, Callee: thunk, Args: captured}
	default:
		thunk := &ast.FuncLit{Line: line, ModuleID: modID, Params: []string{"__defer_fn"}, Body: []ast.Stmt{
			&ast.ReturnStmt{Line: line, Values: []ast.Expr{&ast.CallExpr{Line: line, Callee: &ast.Var{Line: line, Name: "__defer_fn"}}}},
		}}
		s.X = &ast.CallExpr{Line: line, Callee: thunk, Args: []ast.Expr{s.X}}
	}
}

func (r *resolver) resolveExpr(e ast.Expr) {
	switch x := e.(type) {
	case *ast.Var:
		r.resolveVar(x, false)
	case *ast.FuncLit:
		r.resolveFuncLitExpr(x, "")
	case *ast.CallExpr:
		r.resolveExpr(x.Callee)
		for _, a := range x.Args {
			r.resolveExpr(a)
		}
	case *ast.MethodCallExpr:
		r.resolveExpr(x.X)
		for _, a := range x.Args {
			r.resolveExpr(a)
		}
	case *ast.UnaryExpr:
		r.resolveExpr(x.X)
	case *ast.BinaryExpr:
		r.resolveExpr(x.Left)
		r.resolveExpr(x.Right)
	case *ast.IndexExpr:
		r.resolveExpr(x.X)
		r.resolveExpr(x.Index)
	case *ast.TableLit:
		for _, f := range x.Fields {
			if f.Key != nil {
				r.resolveExpr(f.Key)
			}
			r.resolveExpr(f.Value)
		}
	case *ast.Vararg:
		// fine
	case *ast.ParenExpr:
		r.resolveExpr(x.X)
	case *ast.IntLit, *ast.FloatLit, *ast.StringLit, *ast.BoolLit, *ast.NilLit:
	default:
		r.errf("internal: unknown expr %T", e)
	}
}

// exprDisplayName derives a human-readable function name from a function
// declaration target (e.g. `function M.f()` -> "M.f", `function Point:sum()`
// -> "Point.sum").
func exprDisplayName(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.Var:
		return x.Name
	case *ast.ParenExpr:
		return exprDisplayName(x.X)
	case *ast.IndexExpr:
		if sl, ok := unwrapParen(x.Index).(*ast.StringLit); ok {
			if base := exprDisplayName(x.X); base != "" {
				return base + "." + sl.Value
			}
			return sl.Value
		}
	}
	return ""
}

// ---------------- type inference ----------------

func (r *resolver) joinType(a, b Type) Type {
	if a.K == KUnknown {
		return b
	}
	if b.K == KUnknown {
		return a
	}
	if a.K == b.K {
		if a.K == KFunc && a.Fn != b.Fn {
			return Type{K: KAny}
		}
		return a
	}
	if a.isNum() && b.isNum() {
		return Type{K: KFloat}
	}
	if (a.K == KInt || a.K == KFloat) && b.K == KAny {
		return Type{K: KAny}
	}
	if (b.K == KInt || b.K == KFloat) && a.K == KAny {
		return Type{K: KAny}
	}
	return Type{K: KAny}
}

func (r *resolver) joinSym(s *Symbol, t Type) {
	if s == nil || t.K == KUnknown {
		return
	}
	// Locals declared without an initializer hold nil until first assignment;
	// keep them boxed so reads before assignment observe nil (not 0/false/NULL).
	if !s.IsGlobal && !s.Param && !s.Vararg && !s.HasInit {
		if s.Type.K != KAny {
			s.Type = Type{K: KAny}
			r.changed = true
		}
		return
	}
	nt := r.joinType(s.Type, t)
	if nt != s.Type {
		s.Type = nt
		r.changed = true
	}
}

func (r *resolver) joinFuncReturn(fn *FuncInfo, t Type) {
	if t.K == KUnknown {
		return
	}
	nt := r.joinType(fn.ReturnType, t)
	if nt != fn.ReturnType {
		fn.ReturnType = nt
		r.changed = true
	}
}

func (r *resolver) symOfVar(v *ast.Var) *Symbol {
	return r.varSym[v]
}

func (r *resolver) inferAll() {
	for _, fn := range r.funcs {
		body := fn.Body
		if fn.Lit != nil {
			body = fn.Lit.Body
		}
		for _, st := range body {
			r.inferStmt(fn, st)
		}
	}
}

const maxReturnValues = 64

// inferLastValueTypes returns the static types produced when expr is the last
// expression of an assignment/return (where Lua expands multiple values).
// unbounded means the runtime count is unknown (up to maxReturnValues).
func (r *resolver) inferLastValueTypes(fn *FuncInfo, e ast.Expr) ([]Type, bool) {
	switch x := e.(type) {
	case *ast.ParenExpr:
		return []Type{r.inferExpr(fn, x)}, false
	case *ast.Vararg:
		if fn.VarargSym != nil {
			return nil, true
		}
		return []Type{{K: KAny}}, false
	case *ast.CallExpr:
		if name := r.builtinCallName(fn, x); name != "" {
			switch name {
			case "table.unpack", "thread.join", "thread.with", "pcall", "xpcall":
				return nil, true
			case "string.gsub":
				return []Type{{K: KString}, {K: KInt}}, false
			case "string.match":
				return nil, true
			case "select":
				if len(x.Args) > 0 {
					if sl, ok := x.Args[0].(*ast.StringLit); ok && sl.Value == "#" {
						return []Type{{K: KInt}}, false
					}
				}
				return nil, true
			}
			return []Type{r.inferCall(fn, x)}, false
		}
		// Infer call arguments even when the result is consumed through the
		// multi-assignment/expansion path, so callee parameters see every call
		// site (e.g. id(nil) alone must not leave a parameter typed nil).
		_ = r.inferCall(fn, x)
		ct := r.exprType(fn, x.Callee)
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
				return out, false
			}
			return []Type{f2.ReturnType}, false
		}
		if ct.K != KFunc || ct.Fn == nil {
			return nil, true
		}
		return []Type{{K: KAny}}, false
	case *ast.MethodCallExpr:
		if name := r.builtinCallName(fn, x); name != "" {
			if name == "string.gsub" {
				return []Type{{K: KString}, {K: KInt}}, false
			}
			if name == "string.match" {
				return nil, true
			}
			return []Type{r.inferMethodCall(fn, x)}, false
		}
		return nil, true
	}
	return []Type{r.inferExpr(fn, e)}, false
}

// exprCanReturnZero reports whether an expression used directly as a return
// value (or sole call argument) may produce zero values rather than one nil.
func (r *resolver) exprCanReturnZero(fn *FuncInfo, e ast.Expr) bool {
	switch x := e.(type) {
	case *ast.ParenExpr:
		return false
	case *ast.Vararg:
		return true
	case *ast.CallExpr:
		if name := r.builtinCallName(fn, x); name != "" {
			switch name {
			case "table.unpack", "thread.join", "thread.with":
				return true
			case "select":
				if len(x.Args) > 0 {
					if sl, ok := x.Args[0].(*ast.StringLit); ok && sl.Value == "#" {
						return false
					}
				}
				return true
			}
			return false
		}
		ct := r.exprType(fn, x.Callee)
		if ct.K == KFunc && ct.Fn != nil {
			return ct.Fn.CanReturnZero
		}
		return false
	case *ast.MethodCallExpr:
		return false
	}
	return false
}

// lastArgExpands reports whether a static call argument list expands its last
// expression to multiple (or zero) values.
func (r *resolver) lastArgExpands(fn *FuncInfo, args []ast.Expr) bool {
	if len(args) == 0 {
		return false
	}
	last := args[len(args)-1]
	switch last.(type) {
	case *ast.CallExpr, *ast.MethodCallExpr, *ast.Vararg:
	default:
		return false
	}
	ts, unbounded := r.inferLastValueTypes(fn, last)
	return unbounded || len(ts) > 1 || r.exprCanReturnZero(fn, last)
}

// returnValueShape expands one return expression list into per-position types
// (unbounded when the last expression can yield an unknown number of values).
func (r *resolver) returnValueShape(fn *FuncInfo, vals []ast.Expr) ([]Type, bool) {
	if len(vals) == 0 {
		return []Type{{K: KNil}}, false
	}
	var out []Type
	for i := 0; i < len(vals)-1; i++ {
		t := r.exprType(fn, vals[i])
		if t.K == KUnknown {
			t = Type{K: KAny}
		}
		out = append(out, t)
	}
	last := vals[len(vals)-1]
	ts, unbounded := r.inferLastValueTypes(fn, last)
	if unbounded {
		return nil, true
	}
	for _, t := range ts {
		if t.K == KUnknown {
			t = Type{K: KAny}
		}
		out = append(out, t)
	}
	if len(out) == 0 {
		out = append(out, Type{K: KNil})
	}
	return out, false
}

// computeReturnShapes infers ReturnTypes, ReturnCount and Multi for every
// function by walking its own return statements (not nested functions).
func (r *resolver) computeReturnShapes() {
	for _, fn := range r.funcs {
		if fn.IsMain {
			continue
		}
		body := fn.Body
		if fn.Lit != nil {
			body = fn.Lit.Body
		}
		type retInfo struct {
			types []Type
			n     int
		}
		var rets []retInfo
		zeroRet := false
		var walkStmt func(st ast.Stmt)
		var walkList func(stmts []ast.Stmt)
		walkList = func(stmts []ast.Stmt) {
			for _, st := range stmts {
				walkStmt(st)
			}
		}
		walkStmt = func(st ast.Stmt) {
			switch s := st.(type) {
			case *ast.ReturnStmt:
				if len(s.Values) == 0 || (len(s.Values) == 1 && r.exprCanReturnZero(fn, s.Values[0])) {
					zeroRet = true
				}
				ts, unbounded := r.returnValueShape(fn, s.Values)
				if unbounded {
					rets = append(rets, retInfo{n: maxReturnValues})
				} else {
					n := len(ts)
					if n > maxReturnValues {
						n = maxReturnValues
					}
					if n > len(ts) {
						ts = ts[:n]
					}
					rets = append(rets, retInfo{types: ts, n: n})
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
		falls := blockFallsThrough(body)
		if falls {
			zeroRet = true
			rets = append(rets, retInfo{types: []Type{{K: KNil}}, n: 1})
		}
		maxN := 1
		multi := zeroRet
		for _, ri := range rets {
			if ri.n > maxN {
				maxN = ri.n
			}
			if ri.n > 1 {
				multi = true
			}
		}
		types := make([]Type, maxN)
		used := make([]bool, maxN)
		for _, ri := range rets {
			for i := 0; i < maxN; i++ {
				var t Type
				if ri.types == nil {
					// unbounded: every position is dynamic
					t = Type{K: KAny}
				} else if i < ri.n {
					t = ri.types[i]
					if t.K == KUnknown {
						t = Type{K: KAny}
					}
				} else {
					t = Type{K: KNil}
				}
				if !used[i] {
					types[i] = t
					used[i] = true
				} else {
					types[i] = r.joinType(types[i], t)
				}
				if types[i].K == KUnknown {
					types[i] = Type{K: KAny}
				}
			}
		}
		if !fn.shapeInit {
			fn.shapeInit = true
			fn.ReturnTypes = types
			fn.ReturnCount = maxN
			fn.Multi = multi
			fn.CanReturnZero = zeroRet
			fn.ReturnType = types[0]
			r.changed = true
			continue
		}
		if fn.ReturnCount != maxN || fn.Multi != multi || fn.CanReturnZero != zeroRet || len(fn.ReturnTypes) != len(types) {
			fn.ReturnTypes = types
			fn.ReturnCount = maxN
			fn.Multi = multi
			fn.CanReturnZero = zeroRet
			fn.ReturnType = types[0]
			r.changed = true
			continue
		}
		diff := fn.ReturnType != types[0]
		for i := range types {
			if fn.ReturnTypes[i] != types[i] {
				diff = true
				break
			}
		}
		if diff {
			fn.ReturnTypes = types
			fn.ReturnType = types[0]
			r.changed = true
		}
	}
}

func (r *resolver) inferStmt(fn *FuncInfo, st ast.Stmt) {
	switch s := st.(type) {
	case *ast.LocalStmt:
		syms := r.localSyms[s]
		for i, v := range s.Values {
			if i == len(s.Values)-1 && len(syms) > len(s.Values) {
				// Last initializer expands to fill remaining locals.
				ts, unbounded := r.inferLastValueTypes(fn, v)
				for j := i; j < len(syms); j++ {
					if !syms[j].HasInit {
						continue
					}
					k := j - i
					if unbounded {
						r.joinSym(syms[j], Type{K: KAny})
					} else if k < len(ts) {
						r.joinSym(syms[j], ts[k])
					} else {
						r.joinSym(syms[j], Type{K: KNil})
					}
				}
				continue
			}
			t := r.inferExpr(fn, v)
			if i < len(syms) {
				r.joinSym(syms[i], t)
			}
		}
	case *ast.LocalFuncStmt:
		sym := r.localFuncSym[s]
		fi := r.funcsByLit[s.Func]
		if fi != nil {
			r.joinSym(sym, Type{K: KFunc, Fn: fi})
		}
	case *ast.FuncDeclStmt:
		sym := r.funcDeclSym[s]
		fi := r.funcsByLit[s.Func]
		if sym != nil && fi != nil {
			r.joinSym(sym, Type{K: KFunc, Fn: fi})
		} else {
			r.inferExpr(fn, s.Target)
		}
	case *ast.AssignStmt:
		for i, v := range s.Values {
			if i == len(s.Values)-1 && len(s.Targets) > len(s.Values) {
				ts, unbounded := r.inferLastValueTypes(fn, v)
				for j := i; j < len(s.Targets); j++ {
					k := j - i
					var t Type
					if unbounded {
						t = Type{K: KAny}
					} else if k < len(ts) {
						t = ts[k]
					} else {
						t = Type{K: KNil}
					}
					if tv, ok := s.Targets[j].(*ast.Var); ok {
						if sym := r.varSym[tv]; sym != nil {
							r.joinSym(sym, t)
						}
					} else {
						r.inferExpr(fn, s.Targets[j])
					}
				}
				continue
			}
			t := r.inferExpr(fn, v)
			if i < len(s.Targets) {
				op := ""
				if i < len(s.Ops) {
					op = s.Ops[i]
				}
				if tv, ok := s.Targets[i].(*ast.Var); ok {
					if sym := r.varSym[tv]; sym != nil {
						rt := t
						if op != "" {
							rt = r.compoundResultType(sym.Type, t, op)
						}
						r.joinSym(sym, rt)
					}
				} else {
					r.inferExpr(fn, s.Targets[i])
				}
			}
		}
		// Targets with no RHS value receive nil.
		for i := len(s.Values); i < len(s.Targets); i++ {
			if tv, ok := s.Targets[i].(*ast.Var); ok {
				if sym := r.varSym[tv]; sym != nil {
					r.joinSym(sym, Type{K: KAny})
				}
			} else {
				r.inferExpr(fn, s.Targets[i])
			}
		}
	case *ast.GroupStmt:
		for _, b := range s.Stmts {
			r.inferStmt(fn, b)
		}
	case *ast.ExprStmt:
		r.inferExpr(fn, s.X)
	case *ast.DeferStmt:
		r.inferExpr(fn, s.X)
	case *ast.ReturnStmt:
		if len(s.Values) == 0 {
			r.joinFuncReturn(fn, Type{K: KNil})
		} else {
			for i, v := range s.Values {
				t := r.inferExpr(fn, v)
				if i == 0 {
					r.joinFuncReturn(fn, t)
				}
			}
		}
	case *ast.BreakStmt, *ast.ContinueStmt:
	case *ast.DoStmt:
		for _, b := range s.Body {
			r.inferStmt(fn, b)
		}
	case *ast.WhileStmt:
		r.inferExpr(fn, s.Cond)
		for _, b := range s.Body {
			r.inferStmt(fn, b)
		}
	case *ast.RepeatStmt:
		for _, b := range s.Body {
			r.inferStmt(fn, b)
		}
		r.inferExpr(fn, s.Cond)
	case *ast.ForNumStmt:
		info := r.forInfos[s]
		t1 := r.inferExpr(fn, s.Start)
		t2 := r.inferExpr(fn, s.Limit)
		t3 := Type{K: KInt}
		if s.Step != nil {
			t3 = r.inferExpr(fn, s.Step)
		}
		loopT := r.joinType(r.joinType(t1, t2), t3)
		if loopT.K == KUnknown {
			loopT = Type{K: KInt}
		}
		if !(loopT.K == KInt || loopT.K == KFloat || loopT.K == KAny) {
			if loopT.K != KAny {
				// non numeric numeric loop: mark error later
			}
		}
		r.joinSym(info.Sym, loopT)
		r.joinSym(info.LimitSym, loopT)
		r.joinSym(info.StepSym, loopT)
		for _, b := range s.Body {
			r.inferStmt(fn, b)
		}
	case *ast.ForInStmt:
		r.inferExpr(fn, s.Table)
		syms := r.forInSyms[s]
		if s.Kind == "ipairs" {
			if len(syms) > 0 {
				r.joinSym(syms[0], Type{K: KInt})
			}
			for i := 1; i < len(syms); i++ {
				r.joinSym(syms[i], Type{K: KAny})
			}
		} else {
			for _, sym := range syms {
				r.joinSym(sym, Type{K: KAny})
			}
		}
		for _, b := range s.Body {
			r.inferStmt(fn, b)
		}
	case *ast.IfStmt:
		for _, c := range s.Clauses {
			r.inferExpr(fn, c.Cond)
			for _, b := range c.Body {
				r.inferStmt(fn, b)
			}
		}
		for _, b := range s.Else {
			r.inferStmt(fn, b)
		}
	}
}

func (r *resolver) compoundResultType(t1, t2 Type, op string) Type {
	switch op {
	case "..":
		if t1.K == KTable || t2.K == KTable {
			return Type{K: KAny}
		}
		return Type{K: KString}
	case "/", "^":
		if t1.K == KAny || t2.K == KAny || t1.K == KTable || t2.K == KTable {
			return Type{K: KAny}
		}
		return Type{K: KFloat}
	case "+", "-", "*", "//", "%":
		if t1.K == KAny || t2.K == KAny || t1.K == KTable || t2.K == KTable {
			return Type{K: KAny}
		}
		if t1.isNum() && t2.isNum() {
			if t1.K == KFloat || t2.K == KFloat {
				return Type{K: KFloat}
			}
			return Type{K: KInt}
		}
		if t1.K == KUnknown {
			return t2
		}
		if t2.K == KUnknown {
			return t1
		}
		// Invalid combination: leave the target type alone so validation rejects it.
		return t1
	}
	return t1
}

func blockFallsThrough(body []ast.Stmt) bool {
	for _, st := range body {
		if !stmtFallsThrough(st) {
			return false
		}
	}
	return true
}

func stmtFallsThrough(st ast.Stmt) bool {
	switch s := st.(type) {
	case *ast.ReturnStmt, *ast.BreakStmt, *ast.ContinueStmt:
		return false
	case *ast.DoStmt:
		return blockFallsThrough(s.Body)
	case *ast.GroupStmt:
		return blockFallsThrough(s.Stmts)
	case *ast.IfStmt:
		for _, c := range s.Clauses {
			if blockFallsThrough(c.Body) {
				return true
			}
		}
		if len(s.Else) == 0 {
			return true
		}
		return blockFallsThrough(s.Else)
	default:
		return true
	}
}

func (r *resolver) constrNum(fn *FuncInfo, e ast.Expr, target Type) {
	// Deliberately conservative: body operators and float-promoting builtins
	// must not freeze unknown parameters/globals to Int or Float.  Unconstrained
	// parameters stay dynamic (Any) unless direct call sites provide a type.
	_ = fn
	_ = e
	_ = target
}

// logicalResultType is the value-result type of `and`/`or`: operands of the
// same kind keep that kind, while heterogeneous operands are boxed as Any so
// the selected operand's runtime tag/precision is preserved.
func logicalResultType(a, b Type) Type {
	if a.K == KUnknown {
		return b
	}
	if b.K == KUnknown {
		return a
	}
	if a.K == b.K {
		if a.K == KFunc && a.Fn != b.Fn {
			return Type{K: KAny}
		}
		return a
	}
	return Type{K: KAny}
}

func numericKind(t1, t2 Type) (Type, bool) {
	ok1 := t1.K == KInt || t1.K == KFloat || t1.K == KUnknown || t1.K == KAny
	ok2 := t2.K == KInt || t2.K == KFloat || t2.K == KUnknown || t2.K == KAny
	if !ok1 || !ok2 {
		return Type{}, false
	}
	if t1.K == KAny || t2.K == KAny {
		return Type{K: KAny}, true
	}
	if t1.K == KFloat || t2.K == KFloat {
		return Type{K: KFloat}, true
	}
	return Type{K: KInt}, true
}

func (r *resolver) inferExpr(fn *FuncInfo, e ast.Expr) Type {
	switch x := e.(type) {
	case *ast.IntLit:
		return Type{K: KInt}
	case *ast.FloatLit:
		return Type{K: KFloat}
	case *ast.StringLit:
		return Type{K: KString}
	case *ast.BoolLit:
		return Type{K: KBool}
	case *ast.NilLit:
		return Type{K: KNil}
	case *ast.Var:
		if sym := r.varSym[x]; sym != nil {
			return sym.Type
		}
		return Type{K: KAny}
	case *ast.ParenExpr:
		return r.inferExpr(fn, x.X)
	case *ast.Vararg:
		return Type{K: KAny}
	case *ast.FuncLit:
		if fi := r.funcsByLit[x]; fi != nil {
			return Type{K: KFunc, Fn: fi}
		}
		return Type{K: KAny}
	case *ast.TableLit:
		for _, f := range x.Fields {
			if f.Key != nil {
				r.inferExpr(fn, f.Key)
			}
			r.inferExpr(fn, f.Value)
		}
		return Type{K: KTable}
	case *ast.IndexExpr:
		xt := r.inferExpr(fn, x.X)
		it := r.inferExpr(fn, x.Index)
		// builtin namespace constants
		if v, ok := unwrapParen(x.X).(*ast.Var); ok && r.builtinRef[v] == "math" {
			if sl, ok := unwrapParen(x.Index).(*ast.StringLit); ok {
				switch sl.Value {
				case "pi":
					return Type{K: KFloat}
				case "huge":
					return Type{K: KFloat}
				case "maxinteger":
					return Type{K: KInt}
				case "mininteger":
					return Type{K: KInt}
				}
			}
		}
		if xt.K == KString && (it.K == KInt || it.K == KAny || it.K == KUnknown) {
			return Type{K: KString}
		}
		if xt.K == KAny {
			return Type{K: KAny}
		}
		return Type{K: KAny}
	case *ast.UnaryExpr:
		t := r.inferExpr(fn, x.X)
		switch x.Op {
		case "-":
			// Tables use the __unm metamethod, returning a dynamic value.
			if t.K == KAny || t.K == KTable || t.K == KString || t.K == KBool || t.K == KFunc || t.K == KNil {
				return Type{K: KAny}
			}
			if t.K == KFloat {
				return Type{K: KFloat}
			}
			if t.K == KUnknown {
				r.constrNum(fn, x.X, Type{K: KInt})
				return Type{K: KInt}
			}
			return Type{K: KInt}
		case "not":
			return Type{K: KBool}
		case "#":
			return Type{K: KInt}
		case "~":
			if t.K == KUnknown {
				r.constrNum(fn, x.X, Type{K: KInt})
			}
			return Type{K: KInt}
		}
		return Type{K: KAny}
	case *ast.BinaryExpr:
		t1 := r.inferExpr(fn, x.Left)
		t2 := r.inferExpr(fn, x.Right)
		switch x.Op {
		case "+", "-", "*", "/", "//", "%", "^":
			nt, ok := numericKind(t1, t2)
			if !ok {
				if x.Op == "+" || x.Op == "-" || x.Op == "*" || x.Op == "/" || x.Op == "//" || x.Op == "%" || x.Op == "^" {
					// definitely invalid, validated later
					return Type{K: KAny}
				}
			}
			if x.Op == "/" || x.Op == "^" {
				// Lua / and ^ produce floats; non-numeric/table operands use
				// metamethods and yield a dynamic result.
				if !ok || nt.K == KAny {
					return Type{K: KAny}
				}
				r.constrNum(fn, x.Left, Type{K: KFloat})
				r.constrNum(fn, x.Right, Type{K: KFloat})
				return Type{K: KFloat}
			}
			if nt.K == KAny {
				return Type{K: KAny}
			}
			r.constrNum(fn, x.Left, nt)
			r.constrNum(fn, x.Right, nt)
			return nt
		case "&", "|", "~", "<<", ">>":
			r.constrNum(fn, x.Left, Type{K: KInt})
			r.constrNum(fn, x.Right, Type{K: KInt})
			return Type{K: KInt}
		case "..":
			return Type{K: KString}
		case "and", "or":
			return logicalResultType(t1, t2)
		case "==", "~=":
			return Type{K: KBool}
		case "<", "<=", ">", ">=":
			return Type{K: KBool}
		}
		return Type{K: KAny}
	case *ast.CallExpr:
		return r.inferCall(fn, x)
	case *ast.MethodCallExpr:
		return r.inferMethodCall(fn, x)
	}
	return Type{K: KAny}
}

func (r *resolver) builtinCallName(fn *FuncInfo, e ast.Expr) string {
	switch c := e.(type) {
	case *ast.CallExpr:
		switch cal := unwrapParen(c.Callee).(type) {
		case *ast.Var:
			if name, ok := r.builtinRef[cal]; ok {
				return name
			}
		case *ast.IndexExpr:
			if v, ok := unwrapParen(cal.X).(*ast.Var); ok {
				if ns, ok := r.builtinRef[v]; ok && isBuiltinNamespace(ns) {
					if sl, ok := unwrapParen(cal.Index).(*ast.StringLit); ok && isBuiltinMethod(ns, sl.Value) {
						return ns + "." + sl.Value
					}
				}
			}
		}
	case *ast.MethodCallExpr:
		xt := r.exprType(fn, c.X)
		// Table method names use codegen's runtime field-first dispatch for
		// known tables and dynamic receivers (also handles string receivers
		// for names shared with string methods, e.g. reverse/contains).
		if (xt.K == KTable || xt.K == KAny || xt.K == KUnknown) && isTableMethod(c.Name) {
			return ""
		}
		if (xt.K == KString || xt.K == KAny || xt.K == KUnknown) && isStringMethod(c.Name) {
			return "string." + c.Name
		}
	}
	return ""
}

// isDynStrMethod reports a string-method-named call on a dynamic receiver
// (KAny/KUnknown). Codegen dispatches these at runtime: table fields first,
// then the string builtin when the receiver is a string.
func (r *resolver) isDynStrMethod(fn *FuncInfo, m *ast.MethodCallExpr) bool {
	if !isStringMethod(m.Name) || isTableMethod(m.Name) {
		return false
	}
	k := r.exprType(fn, m.X).K
	return k == KAny || k == KUnknown
}

// builtinReturn computes the static result type of a builtin from the types
// of its full argument list (including the receiver for method-call sugar).
func builtinReturn(name string, ts []Type) Type {
	first := Type{K: KAny}
	if len(ts) > 0 {
		first = ts[0]
	}
	switch name {
	case "print", "error", "__setproto", "rawset":
		return Type{K: KNil}
	case "setmetatable":
		if len(ts) > 0 && ts[0].K == KTable {
			return Type{K: KTable}
		}
		return Type{K: KAny}
	case "getmetatable", "table.weakmode":
		return Type{K: KAny}
	case "implements":
		return Type{K: KBool}
	case "table.weak":
		return Type{K: KTable}
	case "require":
		return Type{K: KAny}
	case "pcall", "xpcall":
		// Protected calls return (true, results...) or (false, err); in a
		// single-value context only the boolean status is visible.
		return Type{K: KAny}
	case "ffi.callback", "coroutine.create", "coroutine.wrap", "coroutine.resume",
		"coroutine.yield", "coroutine.running":
		return Type{K: KAny}
	case "ffi.free_callback", "coroutine.isyieldable":
		return Type{K: KBool}
	case "coroutine.status":
		return Type{K: KString}
	case "assert":
		return first
	case "type", "tostring", "debug.traceback", "buffer.to_string",
		"string.trim", "string.replace", "string.pad_left", "string.pad_right", "string.hex":
		return Type{K: KString}
	case "tonumber", "pairs", "ipairs", "select", "table.remove", "table.unpack",
		"rawget", "ffi.sym", "ffi.call_i", "ffi.call_d", "ffi.call", "ffi.ptr_add",
		"ffi.alloc", "ffi.string", "thread.spawn", "thread.join", "thread.mutex",
		"thread.channel", "thread.recv", "thread.try_recv", "thread.with",
		"buffer.new", "buffer.from_string", "buffer.slice",
		"string.unhex", "table.index_of", "table.reduce", "io.read", "io.readfile", "io.size", "os.getenv", "ffi.load":
		return Type{K: KAny}
	case "rawlen", "string.len", "string.byte", "string.find", "os.time", "os.execute",
		"os.timestamp", "ffi.ptr_diff", "ffi.errno", "thread.id", "thread.count",
		"gc.count", "gc.threshold", "buffer.len",
		"buffer.get_u8", "buffer.get_i8", "buffer.get_u16", "buffer.get_i16",
		"buffer.get_u32", "buffer.get_i32", "buffer.get_i64", "buffer.get_u64":
		return Type{K: KInt}
	case "math.isnan", "math.isinf", "string.starts_with", "string.ends_with", "string.contains",
		"table.contains", "os.mkdir", "io.exists", "io.appendfile",
		"thread.is_done", "thread.is_closed", "gc.collect", "gc.step", "gc.is_paused":
		return Type{K: KBool}
	case "buffer.set_u8", "buffer.set_i8", "buffer.set_u16", "buffer.set_i16",
		"buffer.set_u32", "buffer.set_i32", "buffer.set_i64", "buffer.set_u64",
		"buffer.set_f32", "buffer.set_f64", "buffer.fill", "buffer.copy",
		"ffi.free", "ffi.write_u8", "ffi.write_i8", "ffi.write_u16", "ffi.write_i16",
		"ffi.write_u32", "ffi.write_i32", "ffi.write_i64", "ffi.write_f32", "ffi.write_f64",
		"thread.detach", "thread.yield", "thread.sleep", "thread.lock", "thread.unlock",
		"thread.send", "thread.close", "gc.pause", "gc.resume", "table.reverse":
		return Type{K: KNil}
	case "buffer.get_f32", "buffer.get_f64", "math.atan2", "math.hypot", "math.lerp",
		"math.log2", "math.log10", "math.cbrt", "ffi.read_f32", "ffi.read_f64":
		return Type{K: KFloat}
	case "string.split", "table.clone", "table.slice", "table.keys", "table.values",
		"table.map", "table.filter", "gc.stats":
		return Type{K: KTable}
	case "os.listdir", "debug.getinfo":
		return Type{K: KAny}
	case "math.clamp":
		// Runtime returns an integer only when all three arguments are
		// integers; any float makes the result a float, and any dynamic
		// argument keeps the result boxed (Any).
		if len(ts) < 3 {
			return Type{K: KAny}
		}
		sawFloat := false
		allInt := true
		for i := 0; i < 3; i++ {
			switch ts[i].K {
			case KAny, KUnknown:
				return Type{K: KAny}
			case KFloat:
				sawFloat = true
				allInt = false
			case KInt:
			default:
				allInt = false
			}
		}
		if allInt {
			return Type{K: KInt}
		}
		if sawFloat {
			return Type{K: KFloat}
		}
		return Type{K: KAny}
	case "math.abs":
		if first.K == KFloat {
			return Type{K: KFloat}
		}
		if first.K == KAny || first.K == KUnknown {
			return Type{K: KAny}
		}
		return Type{K: KInt}
	case "math.floor", "math.ceil", "math.sign", "math.round":
		return Type{K: KInt}
	case "math.tointeger", "math.type":
		return Type{K: KAny}
	case "math.ult":
		return Type{K: KBool}
	case "math.sqrt", "math.sin", "math.cos", "math.tan", "math.asin", "math.acos", "math.atan",
		"math.exp", "math.log", "math.deg", "math.rad", "math.pow", "math.fmod", "os.clock":
		return Type{K: KFloat}
	case "ffi.read_u8", "ffi.read_i8", "ffi.read_u16", "ffi.read_i16", "ffi.read_u32", "ffi.read_i32", "ffi.read_i64":
		return Type{K: KInt}
	case "math.min", "math.max":
		res := Type{K: KInt}
		for _, t := range ts {
			if t.K == KAny || t.K == KUnknown {
				return Type{K: KAny}
			}
			if t.K == KFloat {
				res = Type{K: KFloat}
			}
		}
		return res
	case "os.getcwd":
		return Type{K: KAny}
	case "string.sub", "string.upper", "string.lower", "string.rep", "string.reverse", "string.char", "string.format", "table.concat", "os.platform":
		return Type{K: KString}
	case "table.pack":
		return Type{K: KTable}
	case "table.insert", "table.clear", "table.sort", "os.exit", "os.sleep", "ffi.close":
		return Type{K: KNil}
	case "os.remove", "os.rename", "io.close", "io.flush", "io.write", "io.writefile":
		return Type{K: KBool}
	case "os.args":
		return Type{K: KTable}
	}
	if t, ok := stdlibBuiltinReturn(name); ok {
		return t
	}
	return Type{K: KAny}
}

func (r *resolver) inferCall(fn *FuncInfo, c *ast.CallExpr) Type {
	if name := r.builtinCallName(fn, c); name != "" {
		ts := make([]Type, len(c.Args))
		for i, a := range c.Args {
			ts[i] = r.inferExpr(fn, a)
		}
		// Lightweight constraints so unknown variables feeding numeric math
		// stay specialized instead of widening to Any.
		switch name {
		case "math.pow", "math.fmod", "math.sqrt", "math.sin", "math.cos", "math.tan", "math.asin",
			"math.acos", "math.atan", "math.exp", "math.log", "math.deg", "math.rad":
			for _, a := range c.Args {
				r.constrNum(fn, a, Type{K: KFloat})
			}
		case "math.min", "math.max":
			for i, t := range ts {
				if t.K == KUnknown {
					r.constrNum(fn, c.Args[i], Type{K: KInt})
				}
			}
		}
		return builtinReturn(name, ts)
	}

	ct := r.inferExpr(fn, c.Callee)
	argTypes := make([]Type, len(c.Args))
	for i, a := range c.Args {
		argTypes[i] = r.inferExpr(fn, a)
	}
	if ct.K == KFunc && ct.Fn != nil {
		f2 := ct.Fn
		if !f2.Escaped {
			for i, at := range argTypes {
				if i < len(f2.Params) {
					if at.K != KUnknown {
						r.joinSym(f2.Params[i], at)
					}
				}
			}
			// Missing arguments are nil; widen omitted parameters to Any so the
			// wrapper/callee observes nil instead of a zero/NULL default.
			for i := len(argTypes); i < len(f2.Params); i++ {
				r.joinSym(f2.Params[i], Type{K: KAny})
			}
		}
		return f2.ReturnType
	}
	if ct.K == KUnknown {
		return Type{K: KAny}
	}
	return Type{K: KAny}
}

func (r *resolver) inferMethodCall(fn *FuncInfo, m *ast.MethodCallExpr) Type {
	if r.isDynStrMethod(fn, m) {
		r.inferExpr(fn, m.X)
		for _, a := range m.Args {
			r.inferExpr(fn, a)
		}
		return Type{K: KAny}
	}
	if name := r.builtinCallName(fn, m); name != "" {
		rt := r.inferExpr(fn, m.X)
		ts := make([]Type, 0, len(m.Args)+1)
		ts = append(ts, rt)
		for _, a := range m.Args {
			ts = append(ts, r.inferExpr(fn, a))
		}
		if name == "string.sub" && len(m.Args) >= 2 {
			r.constrNum(fn, m.Args[0], Type{K: KInt})
			r.constrNum(fn, m.Args[1], Type{K: KInt})
		}
		return builtinReturn(name, ts)
	}
	// generic method: obj.name(obj, args) => dynamic call
	r.inferExpr(fn, m.X)
	for _, a := range m.Args {
		r.inferExpr(fn, a)
	}
	return Type{K: KAny}
}

// exprType returns the (stable) type of an expression for codegen.
func (r *resolver) exprType(fn *FuncInfo, e ast.Expr) Type {
	switch x := e.(type) {
	case *ast.IntLit:
		return Type{K: KInt}
	case *ast.FloatLit:
		return Type{K: KFloat}
	case *ast.StringLit:
		return Type{K: KString}
	case *ast.BoolLit:
		return Type{K: KBool}
	case *ast.NilLit:
		return Type{K: KNil}
	case *ast.Var:
		if sym := r.varSym[x]; sym != nil {
			return sym.Type
		}
		return Type{K: KAny}
	case *ast.ParenExpr:
		return r.exprType(fn, x.X)
	case *ast.Vararg:
		return Type{K: KAny}
	case *ast.FuncLit:
		if fi := r.funcsByLit[x]; fi != nil {
			return Type{K: KFunc, Fn: fi}
		}
		return Type{K: KAny}
	case *ast.TableLit:
		return Type{K: KTable}
	case *ast.IndexExpr:
		if v, ok := unwrapParen(x.X).(*ast.Var); ok && r.builtinRef[v] == "math" {
			if sl, ok := unwrapParen(x.Index).(*ast.StringLit); ok {
				switch sl.Value {
				case "pi", "huge":
					return Type{K: KFloat}
				case "maxinteger", "mininteger":
					return Type{K: KInt}
				}
			}
		}
		xt := r.exprType(fn, x.X)
		it := r.exprType(fn, x.Index)
		if xt.K == KString && (it.K == KInt || it.K == KAny || it.K == KUnknown) {
			return Type{K: KString}
		}
		return Type{K: KAny}
	case *ast.UnaryExpr:
		t := r.exprType(fn, x.X)
		switch x.Op {
		case "-":
			if t.K == KFloat {
				return Type{K: KFloat}
			}
			if !t.isNum() {
				return Type{K: KAny}
			}
			return Type{K: KInt}
		case "not":
			return Type{K: KBool}
		case "#":
			return Type{K: KInt}
		case "~":
			return Type{K: KInt}
		}
		return Type{K: KAny}
	case *ast.BinaryExpr:
		t1 := r.exprType(fn, x.Left)
		t2 := r.exprType(fn, x.Right)
		switch x.Op {
		case "+", "-", "*", "//", "%":
			if t1.K == KAny || t2.K == KAny || !t1.isNum() || !t2.isNum() {
				// Metamethods / dynamic values produce a boxed result; only
				// numeric operands can be unboxed to int/float.
				if t1.K == KUnknown || t2.K == KUnknown {
					return r.exprTypeBinaryNum(t1, t2)
				}
				return Type{K: KAny}
			}
			return r.exprTypeBinaryNum(t1, t2)
		case "/", "^":
			if t1.K == KAny || t2.K == KAny || t1.K == KUnknown || t2.K == KUnknown {
				return Type{K: KAny}
			}
			return Type{K: KFloat}
		case "&", "|", "~", "<<", ">>":
			return Type{K: KInt}
		case "..":
			return Type{K: KString}
		case "and", "or":
			return logicalResultType(t1, t2)
		case "==", "~=", "<", "<=", ">", ">=":
			return Type{K: KBool}
		}
		return Type{K: KAny}
	case *ast.CallExpr:
		return r.callReturnType(fn, x)
	case *ast.MethodCallExpr:
		return r.methodReturnType(fn, x)
	}
	return Type{K: KAny}
}

func (r *resolver) exprTypeBinaryNum(t1, t2 Type) Type {
	if t1.K == KAny || t2.K == KAny {
		return Type{K: KAny}
	}
	if t1.K == KTable || t2.K == KTable || t1.K == KString || t2.K == KString ||
		t1.K == KBool || t2.K == KBool || t1.K == KFunc || t2.K == KFunc {
		return Type{K: KAny}
	}
	if t1.K == KFloat || t2.K == KFloat {
		return Type{K: KFloat}
	}
	return Type{K: KInt}
}

func (r *resolver) callReturnType(fn *FuncInfo, c *ast.CallExpr) Type {
	if name := r.builtinCallName(fn, c); name != "" {
		ts := make([]Type, len(c.Args))
		for i, a := range c.Args {
			ts[i] = r.exprType(fn, a)
		}
		return builtinReturn(name, ts)
	}
	ct := r.exprType(fn, c.Callee)
	if ct.K == KFunc && ct.Fn != nil {
		return ct.Fn.ReturnType
	}
	return Type{K: KAny}
}

func (r *resolver) methodReturnType(fn *FuncInfo, m *ast.MethodCallExpr) Type {
	if r.isDynStrMethod(fn, m) {
		return Type{K: KAny}
	}
	if name := r.builtinCallName(fn, m); name != "" {
		ts := make([]Type, 0, len(m.Args)+1)
		ts = append(ts, r.exprType(fn, m.X))
		for _, a := range m.Args {
			ts = append(ts, r.exprType(fn, a))
		}
		return builtinReturn(name, ts)
	}
	return Type{K: KAny}
}

// finalize builds global slots and sorts globals deterministically.
func (r *resolver) finalize() {
	// global list order already deterministic by first encounter
	for i, g := range r.globalList {
		g.GSlot = i
	}
}

// ---------------- validation ----------------

func (r *resolver) validateFunc(fn *FuncInfo) error {
	body := fn.Body
	if fn.Lit != nil {
		body = fn.Lit.Body
	}
	for _, st := range body {
		if err := r.validateStmt(fn, st); err != nil {
			return err
		}
	}
	return nil
}

func (r *resolver) validateStmt(fn *FuncInfo, st ast.Stmt) error {
	if err := r.validateStmtInner(fn, st); err != nil {
		return withPos(err, r.fileForFunc(fn), stmtLineOf(st))
	}
	return nil
}

func (r *resolver) validateStmtInner(fn *FuncInfo, st ast.Stmt) error {
	switch s := st.(type) {
	case *ast.LocalStmt:
		for _, v := range s.Values {
			if err := r.validateExpr(fn, v); err != nil {
				return err
			}
		}
	case *ast.LocalFuncStmt:
	case *ast.FuncDeclStmt:
		if v, ok := s.Target.(*ast.Var); ok {
			if sym := r.varSym[v]; sym != nil && sym.Const {
				return fmt.Errorf("semantic error: cannot assign to constant %q", sym.Name)
			}
		}
		if err := r.validateExpr(fn, s.Func); err != nil {
			return err
		}
	case *ast.AssignStmt:
		for _, v := range s.Values {
			if err := r.validateExpr(fn, v); err != nil {
				return err
			}
		}
		for i, tgt := range s.Targets {
			if v, ok := tgt.(*ast.Var); ok {
				if sym := r.varSym[v]; sym != nil && sym.Const {
					return fmt.Errorf("semantic error: cannot assign to constant %q", sym.Name)
				}
			}
			if _, ok := tgt.(*ast.IndexExpr); ok {
				if err := r.validateExpr(fn, tgt); err != nil {
					return err
				}
			}
			if i < len(s.Ops) && s.Ops[i] != "" && i < len(s.Values) {
				op := s.Ops[i]
				t1 := r.exprType(fn, tgt)
				t2 := r.exprType(fn, s.Values[i])
				if err := validateBinaryTypes(op, t1, t2); err != nil {
					return fmt.Errorf("compound assignment: %v", err)
				}
			}
		}
	case *ast.GroupStmt:
		for _, b := range s.Stmts {
			if err := r.validateStmt(fn, b); err != nil {
				return err
			}
		}
	case *ast.ExprStmt:
		return r.validateExpr(fn, s.X)
	case *ast.DeferStmt:
		return r.validateExpr(fn, s.X)
	case *ast.ReturnStmt:
		if fn.IsMain {
			return fmt.Errorf("semantic error: return outside function")
		}
		for _, v := range s.Values {
			if err := r.validateExpr(fn, v); err != nil {
				return err
			}
		}
	case *ast.DoStmt:
		for _, b := range s.Body {
			if err := r.validateStmt(fn, b); err != nil {
				return err
			}
		}
	case *ast.WhileStmt:
		if err := r.validateExpr(fn, s.Cond); err != nil {
			return err
		}
		for _, b := range s.Body {
			if err := r.validateStmt(fn, b); err != nil {
				return err
			}
		}
	case *ast.RepeatStmt:
		for _, b := range s.Body {
			if err := r.validateStmt(fn, b); err != nil {
				return err
			}
		}
		return r.validateExpr(fn, s.Cond)
	case *ast.ForNumStmt:
		if err := r.validateExpr(fn, s.Start); err != nil {
			return err
		}
		if err := r.validateExpr(fn, s.Limit); err != nil {
			return err
		}
		if s.Step != nil {
			if err := r.validateExpr(fn, s.Step); err != nil {
				return err
			}
		}
		for _, bound := range []ast.Expr{s.Start, s.Limit, s.Step} {
			if bound == nil {
				continue
			}
			bt := r.exprType(fn, bound)
			if !(bt.K == KInt || bt.K == KFloat || bt.K == KAny || bt.K == KUnknown) {
				return fmt.Errorf("type error: numeric for loop requires numeric bounds, got %s", bt)
			}
		}
		for _, b := range s.Body {
			if err := r.validateStmt(fn, b); err != nil {
				return err
			}
		}
	case *ast.ForInStmt:
		if err := r.validateExpr(fn, s.Table); err != nil {
			return err
		}
		tt := r.exprType(fn, s.Table)
		if !(tt.K == KTable || tt.K == KAny || tt.K == KUnknown) {
			return fmt.Errorf("type error: %s() expects a table, got %s", s.Kind, tt)
		}
		for _, b := range s.Body {
			if err := r.validateStmt(fn, b); err != nil {
				return err
			}
		}
	case *ast.IfStmt:
		for _, c := range s.Clauses {
			if err := r.validateExpr(fn, c.Cond); err != nil {
				return err
			}
			for _, b := range c.Body {
				if err := r.validateStmt(fn, b); err != nil {
					return err
				}
			}
		}
		for _, b := range s.Else {
			if err := r.validateStmt(fn, b); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateBinaryTypes(op string, t1, t2 Type) error {
	anyT := func(t Type) bool { return t.K == KAny || t.K == KUnknown }
	switch op {
	case "+", "-", "*", "/", "//", "%", "^":
		// Tables are allowed: operator overloading is resolved at runtime via
		// the __add/__sub/... metamethods.
		if !(t1.isNum() || t1.K == KTable || anyT(t1)) || !(t2.isNum() || t2.K == KTable || anyT(t2)) {
			return fmt.Errorf("type error: arithmetic on %s and %s", t1, t2)
		}
	case "&", "|", "~", "<<", ">>":
		if !((t1.K == KInt || t1.K == KFloat || anyT(t1)) && (t2.K == KInt || t2.K == KFloat || anyT(t2))) {
			return fmt.Errorf("type error: bitwise op on %s and %s", t1, t2)
		}
	case "<", "<=", ">", ">=":
		if t1.K == KString && t2.K == KString {
			return nil
		}
		if t1.isNum() && t2.isNum() {
			return nil
		}
		// Tables compare through __lt/__le metamethods at runtime.
		if t1.K == KTable || t2.K == KTable {
			return nil
		}
		// Dynamic values may hold numbers or strings at runtime.
		if (anyT(t1) && (t2.isNum() || t2.K == KString || anyT(t2))) ||
			(anyT(t2) && (t1.isNum() || t1.K == KString || anyT(t1))) {
			return nil
		}
		return fmt.Errorf("type error: comparison on %s and %s", t1, t2)
	case "..":
		for _, t := range []Type{t1, t2} {
			if !(t.K == KString || t.isNum() || t.K == KBool || t.K == KNil || t.K == KTable || anyT(t)) {
				return fmt.Errorf("type error: cannot concatenate %s", t)
			}
		}
	}
	return nil
}

func kindAllowed(t Type, allowed ...TypeKind) bool {
	if t.K == KAny || t.K == KUnknown {
		return true
	}
	for _, a := range allowed {
		if t.K == a {
			return true
		}
	}
	return false
}

func (r *resolver) validateBuiltinArgs(fn *FuncInfo, name string, args []ast.Expr, method bool) error {
	ts := make([]Type, len(args))
	for i, a := range args {
		ts[i] = r.exprType(fn, a)
	}
	n := len(ts)
	// A multi-value last argument expands to an unknown number of runtime
	// arguments, so static arity checks only apply to the fixed prefix.
	expandable := r.lastArgExpands(fn, args)
	if err, handled := validateStdlibArgs(name, ts, args, expandable, method); handled {
		return err
	}
	arity := func(lo, hi int) error {
		if expandable && n > 0 {
			if hi >= 0 && n-1 > hi {
				return fmt.Errorf("type error: %s expects at most %d argument(s), got %d", name, hi, n-1)
			}
			return nil
		}
		if n < lo || (hi >= 0 && n > hi) {
			if lo == hi {
				return fmt.Errorf("type error: %s expects %d argument(s), got %d", name, lo, n)
			}
			if hi < 0 {
				return fmt.Errorf("type error: %s expects at least %d argument(s), got %d", name, lo, n)
			}
			return fmt.Errorf("type error: %s expects %d..%d arguments, got %d", name, lo, hi, n)
		}
		return nil
	}
	num := func(i int) error {
		if i >= len(ts) {
			return nil
		}
		if !kindAllowed(ts[i], KInt, KFloat) {
			return fmt.Errorf("type error: %s argument %d must be a number, got %s", name, i+1, ts[i])
		}
		return nil
	}
	integer := func(i int) error {
		if i >= len(ts) {
			return nil
		}
		// Float values are accepted in integer positions when they hold an
		// exact integral value; the runtime conversion checks integrality and
		// raises a clean error for fractional values.
		if !kindAllowed(ts[i], KInt, KFloat) {
			return fmt.Errorf("type error: %s argument %d must be an integer, got %s", name, i+1, ts[i])
		}
		return nil
	}
	str := func(i int) error {
		if i >= len(ts) {
			return nil
		}
		if !kindAllowed(ts[i], KString) {
			return fmt.Errorf("type error: %s argument %d must be a string, got %s", name, i+1, ts[i])
		}
		return nil
	}
	tbl := func(i int) error {
		if i >= len(ts) {
			return nil
		}
		if !kindAllowed(ts[i], KTable) {
			return fmt.Errorf("type error: %s argument %d must be a table, got %s", name, i+1, ts[i])
		}
		return nil
	}
	check := func(errs ...error) error {
		for _, err := range errs {
			if err != nil {
				return err
			}
		}
		return nil
	}
	switch name {
	case "print":
		return nil
	case "require":
		if err := arity(1, 1); err != nil {
			return err
		}
		return str(0)
	case "__setproto":
		if err := arity(2, 2); err != nil {
			return err
		}
		return check(tbl(0), tbl(1))
	case "setmetatable":
		if err := arity(2, 2); err != nil {
			return err
		}
		if err := tbl(0); err != nil {
			return err
		}
		if n > 1 && !kindAllowed(ts[1], KTable, KNil) {
			return fmt.Errorf("type error: setmetatable metatable must be a table or nil, got %s", ts[1])
		}
		return nil
	case "getmetatable":
		return arity(1, 1)
	case "implements":
		return arity(2, 2)
	case "table.weak":
		if err := arity(2, 2); err != nil {
			return err
		}
		return check(tbl(0), str(1))
	case "table.weakmode":
		if err := arity(1, 1); err != nil {
			return err
		}
		return tbl(0)
	case "type", "tostring", "error":
		return arity(1, 1)
	case "tonumber", "rawlen":
		if err := arity(1, 1); err != nil {
			return err
		}
		if name == "rawlen" {
			if !(ts[0].K == KString || ts[0].K == KTable || ts[0].K == KAny || ts[0].K == KUnknown) {
				return fmt.Errorf("type error: rawlen expects string or table, got %s", ts[0])
			}
		}
		return nil
	case "assert":
		return arity(1, 2)
	case "pcall":
		// The callee is checked at runtime: non-functions (including dynamic
		// values or numbers) are valid and make pcall return false, err.
		return arity(1, -1)
	case "xpcall":
		// Both the callee and the message handler are checked at runtime.
		return arity(2, -1)
	case "select":
		if err := arity(1, -1); err != nil {
			return err
		}
		if sl, ok := args[0].(*ast.StringLit); ok && sl.Value != "#" {
			return fmt.Errorf("type error: select format must be \"#\"")
		}
		return nil
	case "pairs", "ipairs":
		return fmt.Errorf("type error: %s() can only be used in a generic for loop", name)
	case "math.abs", "math.floor", "math.ceil", "math.sign", "math.round",
		"math.sqrt", "math.sin", "math.cos", "math.tan", "math.asin", "math.acos", "math.atan",
		"math.exp", "math.log", "math.deg", "math.rad":
		if err := arity(1, 1); err != nil {
			return err
		}
		return num(0)
	case "math.pow", "math.fmod":
		if err := arity(2, 2); err != nil {
			return err
		}
		return check(num(0), num(1))
	case "math.min", "math.max":
		if err := arity(1, -1); err != nil {
			return err
		}
		for i := range ts {
			if err := num(i); err != nil {
				return err
			}
		}
		return nil
	case "string.len", "string.upper", "string.lower", "string.reverse":
		if err := arity(1, 1); err != nil {
			return err
		}
		return str(0)
	case "string.sub":
		if err := arity(2, 3); err != nil {
			return err
		}
		return check(str(0), integer(1), func() error {
			if n > 2 {
				return integer(2)
			}
			return nil
		}())
	case "string.rep":
		if err := arity(2, 2); err != nil {
			return err
		}
		return check(str(0), integer(1))
	case "string.byte":
		if err := arity(1, 2); err != nil {
			return err
		}
		if err := str(0); err != nil {
			return err
		}
		if n > 1 {
			return integer(1)
		}
		return nil
	case "string.find":
		if err := arity(2, 2); err != nil {
			return err
		}
		return check(str(0), str(1))
	case "string.char":
		if err := arity(1, -1); err != nil {
			return err
		}
		for i := range ts {
			if err := integer(i); err != nil {
				return err
			}
		}
		return nil
	case "table.unpack":
		if err := arity(1, 3); err != nil {
			return err
		}
		if err := tbl(0); err != nil {
			return err
		}
		if n > 1 {
			return integer(1)
		}
		if n > 2 {
			return integer(2)
		}
		return nil
	case "table.pack":
		return nil
	case "string.format":
		if err := arity(1, -1); err != nil {
			return err
		}
		return str(0)
	case "table.sort":
		if err := arity(1, 2); err != nil {
			return err
		}
		if err := tbl(0); err != nil {
			return err
		}
		if n == 2 && !kindAllowed(ts[1], KFunc, KNil) {
			return fmt.Errorf("type error: table.sort comparator must be a function, got %s", ts[1])
		}
		return nil
	case "math.tointeger", "math.type":
		return arity(1, 1)
	case "math.ult":
		if err := arity(2, 2); err != nil {
			return err
		}
		return check(integer(0), integer(1))
	case "table.insert":
		if err := arity(2, 3); err != nil {
			return err
		}
		if err := tbl(0); err != nil {
			return err
		}
		if n == 3 {
			return integer(1)
		}
		return nil
	case "table.remove":
		if err := arity(1, 2); err != nil {
			return err
		}
		if err := tbl(0); err != nil {
			return err
		}
		if n == 2 {
			return integer(1)
		}
		return nil
	case "table.clear":
		if err := arity(1, 1); err != nil {
			return err
		}
		return tbl(0)
	case "table.concat":
		if err := arity(1, 2); err != nil {
			return err
		}
		if err := tbl(0); err != nil {
			return err
		}
		if n == 2 && ts[1].K != KNil {
			return str(1)
		}
		return nil
	case "io.open":
		if err := arity(2, 2); err != nil {
			return err
		}
		return check(str(0), str(1))
	case "io.close", "io.flush":
		return arity(1, 1)
	case "io.readfile":
		return arity(1, 1)
	case "io.writefile":
		return arity(2, 2)
	case "io.read":
		return arity(1, 2)
	case "io.write":
		return arity(2, -1)
	case "os.time", "os.clock", "os.getcwd", "os.platform", "os.args":
		return arity(0, 0)
	case "os.exit":
		return arity(0, 1)
	case "os.getenv", "os.remove", "os.execute":
		if err := arity(1, 1); err != nil {
			return err
		}
		return str(0)
	case "os.rename":
		if err := arity(2, 2); err != nil {
			return err
		}
		return check(str(0), str(1))
	case "os.sleep":
		if err := arity(1, 1); err != nil {
			return err
		}
		return num(0)
	case "ffi.load":
		if err := arity(1, 1); err != nil {
			return err
		}
		return str(0)
	case "ffi.sym":
		if err := arity(2, 2); err != nil {
			return err
		}
		return str(1)
	case "ffi.close":
		return arity(1, 1)
	case "ffi.call_i", "ffi.call_d":
		return arity(1, -1)
	case "rawget":
		if err := arity(2, 2); err != nil {
			return err
		}
		return tbl(0)
	case "rawset":
		if err := arity(3, 3); err != nil {
			return err
		}
		return tbl(0)
	case "string.split":
		if err := arity(2, 2); err != nil {
			return err
		}
		return check(str(0), str(1))
	case "string.trim":
		if err := arity(1, 2); err != nil {
			return err
		}
		if err := str(0); err != nil {
			return err
		}
		if n > 1 && ts[1].K != KNil {
			return str(1)
		}
		return nil
	case "string.starts_with", "string.ends_with", "string.contains":
		if err := arity(2, 2); err != nil {
			return err
		}
		return check(str(0), str(1))
	case "string.replace":
		if err := arity(3, 3); err != nil {
			return err
		}
		return check(str(0), str(1), str(2))
	case "string.pad_left", "string.pad_right":
		if err := arity(2, 3); err != nil {
			return err
		}
		if err := check(str(0), integer(1)); err != nil {
			return err
		}
		if n > 2 {
			return str(2)
		}
		return nil
	case "string.hex", "string.unhex":
		if err := arity(1, 1); err != nil {
			return err
		}
		return str(0)
	case "math.atan2", "math.hypot":
		if err := arity(2, 2); err != nil {
			return err
		}
		return check(num(0), num(1))
	case "math.lerp":
		if err := arity(3, 3); err != nil {
			return err
		}
		return check(num(0), num(1), num(2))
	case "math.clamp":
		if err := arity(3, 3); err != nil {
			return err
		}
		return check(num(0), num(1), num(2))
	case "math.log2", "math.log10", "math.cbrt", "math.isnan", "math.isinf":
		if err := arity(1, 1); err != nil {
			return err
		}
		return num(0)
	case "table.clone", "table.keys", "table.values", "table.reverse":
		if err := arity(1, 1); err != nil {
			return err
		}
		return tbl(0)
	case "table.contains", "table.index_of":
		if err := arity(2, 2); err != nil {
			return err
		}
		return tbl(0)
	case "table.slice":
		if err := arity(1, 3); err != nil {
			return err
		}
		if err := tbl(0); err != nil {
			return err
		}
		if n > 1 {
			if err := integer(1); err != nil {
				return err
			}
		}
		if n > 2 {
			return integer(2)
		}
		return nil
	case "table.map", "table.filter":
		if err := arity(2, 2); err != nil {
			return err
		}
		return tbl(0)
	case "table.reduce":
		if err := arity(2, 3); err != nil {
			return err
		}
		return tbl(0)
	case "os.mkdir", "os.listdir":
		if err := arity(1, 1); err != nil {
			return err
		}
		return str(0)
	case "os.timestamp":
		return arity(0, 0)
	case "io.exists", "io.size":
		if err := arity(1, 1); err != nil {
			return err
		}
		return str(0)
	case "io.appendfile":
		if err := arity(2, 2); err != nil {
			return err
		}
		return str(0)
	case "gc.collect", "gc.step", "gc.count", "gc.stats", "gc.pause", "gc.resume", "gc.is_paused":
		return arity(0, 0)
	case "gc.threshold":
		if err := arity(0, 1); err != nil {
			return err
		}
		if n == 1 {
			return integer(0)
		}
		return nil
	case "buffer.new":
		if err := arity(1, 2); err != nil {
			return err
		}
		if err := integer(0); err != nil {
			return err
		}
		if n > 1 {
			return integer(1)
		}
		return nil
	case "buffer.from_string":
		if err := arity(1, 1); err != nil {
			return err
		}
		return str(0)
	case "buffer.to_string":
		if err := arity(1, 3); err != nil {
			return err
		}
		if n > 1 {
			if err := integer(1); err != nil {
				return err
			}
		}
		if n > 2 {
			return integer(2)
		}
		return nil
	case "buffer.len":
		return arity(1, 1)
	case "buffer.slice":
		if err := arity(1, 3); err != nil {
			return err
		}
		if n > 1 {
			if err := integer(1); err != nil {
				return err
			}
		}
		if n > 2 {
			return integer(2)
		}
		return nil
	case "buffer.fill":
		if err := arity(2, 4); err != nil {
			return err
		}
		if err := integer(1); err != nil {
			return err
		}
		if n > 2 {
			if err := integer(2); err != nil {
				return err
			}
		}
		if n > 3 {
			return integer(3)
		}
		return nil
	case "buffer.copy":
		if err := arity(5, 5); err != nil {
			return err
		}
		return check(integer(1), integer(3), integer(4))
	case "thread.spawn", "thread.join", "thread.detach", "thread.is_done",
		"thread.lock", "thread.unlock", "thread.recv", "thread.try_recv",
		"thread.close", "thread.is_closed", "thread.free":
		if name == "thread.spawn" {
			return arity(1, -1)
		}
		return arity(1, 1)
	case "thread.yield", "thread.id", "thread.count", "thread.mutex":
		return arity(0, 0)
	case "thread.sleep":
		if err := arity(1, 1); err != nil {
			return err
		}
		return num(0)
	case "thread.channel":
		if n != 0 {
			return fmt.Errorf("type error: thread.channel does not take arguments (channels are unbounded)")
		}
		return nil
	case "thread.send":
		return arity(2, 2)
	case "thread.with":
		return arity(2, -1)
	case "debug.traceback":
		if err := arity(0, 2); err != nil {
			return err
		}
		return nil
	case "debug.getinfo":
		if err := arity(0, 1); err != nil {
			return err
		}
		if n == 1 {
			return num(0)
		}
		return nil
	case "ffi.call":
		if err := arity(2, -1); err != nil {
			return err
		}
		return nil
	case "ffi.callback":
		r.usesCallback = true
		if err := arity(2, 2); err != nil {
			return err
		}
		return nil
	case "ffi.free_callback":
		return arity(1, 1)
	case "coroutine.create", "coroutine.wrap", "coroutine.status":
		return arity(1, 1)
	case "coroutine.resume":
		return arity(1, -1)
	case "coroutine.yield":
		return arity(0, -1)
	case "coroutine.running", "coroutine.isyieldable":
		return arity(0, 0)
	case "ffi.ptr_add", "ffi.ptr_diff":
		if err := arity(2, 2); err != nil {
			return err
		}
		if name == "ffi.ptr_add" {
			return num(1)
		}
		return nil
	case "ffi.alloc":
		if err := arity(1, 1); err != nil {
			return err
		}
		return integer(0)
	case "ffi.free":
		return arity(1, 1)
	case "ffi.errno":
		return arity(0, 0)
	case "ffi.string":
		if err := arity(1, 2); err != nil {
			return err
		}
		if n > 1 {
			return integer(1)
		}
		return nil
	case "ffi.read_u8", "ffi.read_i8", "ffi.read_u16", "ffi.read_i16", "ffi.read_u32", "ffi.read_i32", "ffi.read_i64", "ffi.read_f32", "ffi.read_f64":
		if err := arity(1, 2); err != nil {
			return err
		}
		if n > 1 {
			return integer(1)
		}
		return nil
	case "ffi.write_u8", "ffi.write_i8", "ffi.write_u16", "ffi.write_i16", "ffi.write_u32", "ffi.write_i32", "ffi.write_i64", "ffi.write_f32", "ffi.write_f64":
		if err := arity(2, 3); err != nil {
			return err
		}
		if n > 2 {
			return integer(2)
		}
		return nil
	default:
		if strings.HasPrefix(name, "buffer.get_") || strings.HasPrefix(name, "buffer.set_") {
			isSet := strings.HasPrefix(name, "buffer.set_")
			if isSet {
				if err := arity(3, 3); err != nil {
					return err
				}
				return integer(1)
			}
			if err := arity(2, 2); err != nil {
				return err
			}
			return integer(1)
		}
	}
	return nil
}

func (r *resolver) validateExpr(fn *FuncInfo, e ast.Expr) error {
	if err := r.validateExprInner(fn, e); err != nil {
		return withPos(err, r.fileForFunc(fn), exprLineOf(e))
	}
	return nil
}

func (r *resolver) validateExprInner(fn *FuncInfo, e ast.Expr) error {
	switch x := e.(type) {
	case *ast.Var:
		if _, ok := r.varSym[x]; !ok {
			if _, ok := r.builtinRef[x]; !ok {
				return fmt.Errorf("semantic error: unknown identifier %q", x.Name)
			}
			// builtin namespace used as value (not called) is generally invalid
			if !builtinNames[x.Name] {
				return fmt.Errorf("semantic error: unknown identifier %q", x.Name)
			}
		}
	case *ast.ParenExpr:
		return r.validateExpr(fn, x.X)
	case *ast.FuncLit:
		if fi := r.funcsByLit[x]; fi != nil {
			return r.validateFunc(fi)
		}
	case *ast.CallExpr:
		if name := r.builtinCallName(fn, x); name != "" {
			for _, a := range x.Args {
				if err := r.validateExpr(fn, a); err != nil {
					return err
				}
			}
			if name == "require" {
				if len(x.Args) != 1 {
					return fmt.Errorf("type error: require expects 1 argument")
				}
				if _, ok := unwrapParen(x.Args[0]).(*ast.StringLit); !ok {
					return fmt.Errorf("type error: require expects a string literal module name")
				}
			}
			return r.validateBuiltinArgs(fn, name, x.Args, false)
		}
		ct := r.exprType(fn, x.Callee)
		if ct.K != KFunc && ct.K != KAny && ct.K != KUnknown && ct.K != KTable {
			if v, ok := x.Callee.(*ast.Var); ok {
				if _, isb := r.builtinRef[v]; isb {
					return fmt.Errorf("type error: %q is not callable (or unknown builtin function)", v.Name)
				}
			}
			return fmt.Errorf("type error: attempt to call a %s value", ct.K)
		}
		if err := r.validateExpr(fn, x.Callee); err != nil {
			return err
		}
		for _, a := range x.Args {
			if err := r.validateExpr(fn, a); err != nil {
				return err
			}
		}
	case *ast.MethodCallExpr:
		if err := r.validateExpr(fn, x.X); err != nil {
			return err
		}
		for _, a := range x.Args {
			if err := r.validateExpr(fn, a); err != nil {
				return err
			}
		}
		if name := r.builtinCallName(fn, x); name != "" && !r.isDynStrMethod(fn, x) {
			full := make([]ast.Expr, 0, len(x.Args)+1)
			full = append(full, x.X)
			full = append(full, x.Args...)
			return r.validateBuiltinArgs(fn, name, full, true)
		}
	case *ast.IndexExpr:
		if v, ok := unwrapParen(x.X).(*ast.Var); ok {
			if ns, isBuiltin := r.builtinRef[v]; isBuiltin {
				if ns == "math" {
					if sl, ok := unwrapParen(x.Index).(*ast.StringLit); ok {
						switch sl.Value {
						case "pi", "huge", "maxinteger", "mininteger":
							return nil
						}
					}
					return fmt.Errorf("semantic error: unsupported math field")
				}
				if isBuiltinNamespace(ns) {
					sl, ok := unwrapParen(x.Index).(*ast.StringLit)
					if !ok {
						return fmt.Errorf("semantic error: unsupported %s field", ns)
					}
					if !isBuiltinMethod(ns, sl.Value) {
						return fmt.Errorf("semantic error: unsupported %s field %q", ns, sl.Value)
					}
				}
			}
		}
		if err := r.validateExpr(fn, x.X); err != nil {
			return err
		}
		if err := r.validateExpr(fn, x.Index); err != nil {
			return err
		}
		xt := r.exprType(fn, x.X)
		it := r.exprType(fn, x.Index)
		if xt.K == KString && !(it.K == KInt || it.K == KFloat || it.K == KAny || it.K == KUnknown) {
			return fmt.Errorf("type error: string index must be an integer, got %s", it)
		}
	case *ast.UnaryExpr:
		if err := r.validateExpr(fn, x.X); err != nil {
			return err
		}
		t := r.exprType(fn, x.X)
		switch x.Op {
		case "-":
			if !(t.isNum() || t.K == KAny || t.K == KUnknown || t.K == KTable) {
				return fmt.Errorf("type error: unary - expects number, got %s", t)
			}
		case "~":
			if !(t.K == KInt || t.K == KFloat || t.K == KAny || t.K == KUnknown) {
				return fmt.Errorf("type error: bitwise ~ expects integer, got %s", t)
			}
		}
	case *ast.BinaryExpr:
		if err := r.validateExpr(fn, x.Left); err != nil {
			return err
		}
		if err := r.validateExpr(fn, x.Right); err != nil {
			return err
		}
		t1 := r.exprType(fn, x.Left)
		t2 := r.exprType(fn, x.Right)
		if err := validateBinaryTypes(x.Op, t1, t2); err != nil {
			return err
		}
	case *ast.TableLit:
		for _, f := range x.Fields {
			if f.Key != nil {
				if err := r.validateExpr(fn, f.Key); err != nil {
					return err
				}
			}
			if err := r.validateExpr(fn, f.Value); err != nil {
				return err
			}
		}
	case *ast.Vararg:
		if fn.VarargSym == nil {
			return fmt.Errorf("semantic error: '...' used outside vararg function")
		}
	}
	return nil
}

// sortLocalsByWeight returns a copy of symbols sorted descending by weight.
func sortLocalsByWeight(in []*Symbol) []*Symbol {
	out := make([]*Symbol, len(in))
	copy(out, in)
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].Weight > out[j].Weight
	})
	return out
}

var _ = strings.Builder{}
