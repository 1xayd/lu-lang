package ast

type Program struct{ Stmts []Stmt }

type Stmt interface{ stmtNode() }

// LocalStmt declares one or more locals: local a, b = 1, 2
type LocalStmt struct {
	Line   int
	Names  []string
	Values []Expr
	// Const marks compile-time constants declared with `const` or `enum`.
	// Constant symbols are folded at use sites when they hold scalars and
	// cannot be reassigned.
	Const bool
}

func (*LocalStmt) stmtNode() {}

// GotoStmt is `goto label`. Labels are function-scoped like Lua: a label is
// visible in the block where it is declared and all nested blocks.
type GotoStmt struct {
	Line int
	Name string
}

func (*GotoStmt) stmtNode() {}

// LabelStmt is `::label::`.
type LabelStmt struct {
	Line int
	Name string
}

func (*LabelStmt) stmtNode() {}

// InterfaceStmt declares a lightweight trait/interface:
//
//	interface Shape { area, name }
//
// It creates a table value (Shape) with a method-name list plus a `check`
// helper, and enables `struct X implements Shape` validation.
type InterfaceStmt struct {
	Line    int
	Name    string
	Methods []string
}

func (*InterfaceStmt) stmtNode() {}

// ImplementsStmt is emitted by the parser after a struct declaration that
// carries an `implements Iface, ...` clause. The resolver verifies that the
// struct table defines every method required by each interface.
type ImplementsStmt struct {
	Line       int
	Struct     string
	Interfaces []string
}

func (*ImplementsStmt) stmtNode() {}

// LocalFuncStmt declares a recursive local function: local function f(...) ... end
type LocalFuncStmt struct {
	Line int
	Name string
	Func *FuncLit
}

func (*LocalFuncStmt) stmtNode() {}

// AssignStmt is a (possibly multiple) assignment. Ops[i] is "" for a plain
// assignment or one of "+", "-", "*", "/", "//", "%", "^", ".." for compound
// assignments (only valid with a single target).
type AssignStmt struct {
	Line    int
	Targets []Expr
	Values  []Expr
	Ops     []string
}

func (*AssignStmt) stmtNode() {}

// FuncDeclStmt is function name(...) ... end or function a.b(...) ... end.
type FuncDeclStmt struct {
	Line   int
	Target Expr
	Func   *FuncLit
}

func (*FuncDeclStmt) stmtNode() {}

type ExprStmt struct {
	Line int
	X    Expr
}

func (*ExprStmt) stmtNode() {}

// GroupStmt executes its statements in the enclosing scope (used for syntax
// desugaring such as struct declarations).
type GroupStmt struct{ Stmts []Stmt }

func (*GroupStmt) stmtNode() {}

type ReturnStmt struct {
	Line   int
	Values []Expr
}

func (*ReturnStmt) stmtNode() {}

type BreakStmt struct{ Line int }

func (*BreakStmt) stmtNode() {}

type ContinueStmt struct{ Line int }

func (*ContinueStmt) stmtNode() {}

type DoStmt struct {
	Line int
	Body []Stmt
}

func (*DoStmt) stmtNode() {}

// DeferStmt schedules a callable to run when the enclosing block/function
// exits (LIFO). X is normally a CallExpr or MethodCallExpr whose callee and
// arguments are evaluated at the defer statement; a non-call expression is
// evaluated at defer time as a zero-argument function value.
type DeferStmt struct {
	Line int
	X    Expr
}

func (*DeferStmt) stmtNode() {}

type WhileStmt struct {
	Line int
	Cond Expr
	Body []Stmt
}

func (*WhileStmt) stmtNode() {}

type RepeatStmt struct {
	Line int
	Body []Stmt
	Cond Expr
}

func (*RepeatStmt) stmtNode() {}

type ForNumStmt struct {
	Line  int
	Var   string
	Start Expr
	Limit Expr
	Step  Expr // nil means 1
	Body  []Stmt
}

func (*ForNumStmt) stmtNode() {}

// ForInStmt is for k [, v] in pairs(t)/ipairs(t) do ... end. Kind is "pairs" or "ipairs".
type ForInStmt struct {
	Line  int
	Names []string
	Kind  string
	Table Expr
	Body  []Stmt
}

func (*ForInStmt) stmtNode() {}

type IfClause struct {
	Line int
	Cond Expr
	Body []Stmt
}
type IfStmt struct {
	Line    int
	Clauses []IfClause
	Else    []Stmt
}

func (*IfStmt) stmtNode() {}

type Expr interface{ exprNode() }

type IntLit struct {
	Line  int
	Value int64
}

func (*IntLit) exprNode() {}

type FloatLit struct {
	Line  int
	Value float64
}

func (*FloatLit) exprNode() {}

type StringLit struct {
	Line  int
	Value string
}

func (*StringLit) exprNode() {}

type BoolLit struct {
	Line  int
	Value bool
}

func (*BoolLit) exprNode() {}

type NilLit struct{ Line int }

func (*NilLit) exprNode() {}

// ParenExpr preserves parentheses so they are rejected as assignment targets
// while remaining transparent for evaluation and typing.
type ParenExpr struct {
	Line int
	X    Expr
}

func (*ParenExpr) exprNode() {}

type Var struct {
	Line int
	Name string
}

func (*Var) exprNode() {}

type Vararg struct{ Line int }

func (*Vararg) exprNode() {}

type FuncLit struct {
	Line     int
	Params   []string
	Vararg   bool
	Body     []Stmt
	ModuleID string // set for synthetic module loader functions
}

func (*FuncLit) exprNode() {}

type CallExpr struct {
	Line   int
	Callee Expr
	Args   []Expr
}

func (*CallExpr) exprNode() {}

// MethodCallExpr is obj:name(args). It desugars to obj.name(obj, args) at
// runtime but keeps the receiver evaluation single.
type MethodCallExpr struct {
	Line int
	X    Expr
	Name string
	Args []Expr
}

func (*MethodCallExpr) exprNode() {}

type UnaryExpr struct {
	Line int
	Op   string // "-", "not", "#", "~"
	X    Expr
}

func (*UnaryExpr) exprNode() {}

type BinaryExpr struct {
	Line  int
	Op    string // + - * / // % ^ .. == ~= < <= > >= and or & | ~ << >>
	Left  Expr
	Right Expr
}

func (*BinaryExpr) exprNode() {}

type IndexExpr struct {
	X     Expr
	Index Expr
}

func (*IndexExpr) exprNode() {}

type TableField struct {
	Key   Expr // nil for positional array fields
	Value Expr
}

type TableLit struct {
	Line   int
	Fields []TableField
}

func (*TableLit) exprNode() {}
