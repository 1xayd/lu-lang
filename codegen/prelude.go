package codegen

import (
	"fmt"

	"lu/ast"
)

// preludeSrc implements the builtin vector and matrix APIs (vec2, vec3, vec4,
// mat4) as an always-available Lu prelude. It is injected only into programs
// that mention one of these names, so programs that do not use them pay no
// compile-time or startup cost.
const preludeSrc = `
vec2 = {}
function vec2.new(x, y)
  local x0 = x or 0
  local y0 = y or 0
  local v = { x0, y0, x = x0, y = y0 }
  __setproto(v, vec2)
  return v
end
function vec2.zero() return vec2.new(0, 0) end
function vec2.one() return vec2.new(1, 1) end
function vec2.from(v)
  return vec2.new(v.x or v[1], v.y or v[2])
end
function vec2.add(a, b) return vec2.new(a.x + b.x, a.y + b.y) end
function vec2.sub(a, b) return vec2.new(a.x - b.x, a.y - b.y) end
function vec2.mul(a, b)
  if type(b) == "table" then return vec2.new(a.x * b.x, a.y * b.y) end
  return vec2.new(a.x * b, a.y * b)
end
function vec2.div(a, b)
  if type(b) == "table" then return vec2.new(a.x / b.x, a.y / b.y) end
  return vec2.new(a.x / b, a.y / b)
end
function vec2.scale(a, s) return vec2.new(a.x * s, a.y * s) end
function vec2.neg(a) return vec2.new(-a.x, -a.y) end
function vec2.dot(a, b) return a.x * b.x + a.y * b.y end
function vec2.len(a) return math.sqrt(a.x * a.x + a.y * a.y) end
function vec2.length(a) return vec2.len(a) end
function vec2.normalize(a)
  local l = vec2.len(a)
  if l == 0 then return vec2.new(0, 0) end
  return vec2.div(a, l)
end
function vec2.lerp(a, b, t) return vec2.new(a.x + (b.x - a.x) * t, a.y + (b.y - a.y) * t) end
function vec2.dist(a, b) return vec2.len(vec2.sub(a, b)) end
function vec2.unpack(a) return a.x, a.y end
function vec2.tostring(a) return "(" .. tostring(a.x) .. ", " .. tostring(a.y) .. ")" end

vec3 = {}
function vec3.new(x, y, z)
  local x0 = x or 0
  local y0 = y or 0
  local z0 = z or 0
  local v = { x0, y0, z0, x = x0, y = y0, z = z0 }
  __setproto(v, vec3)
  return v
end
function vec3.zero() return vec3.new(0, 0, 0) end
function vec3.one() return vec3.new(1, 1, 1) end
function vec3.from(v)
  if type(v) == "table" then return vec3.new(v.x or v[1], v.y or v[2], v.z or v[3]) end
  return vec3.new(v, v, v)
end
function vec3.add(a, b) return vec3.new(a.x + b.x, a.y + b.y, a.z + b.z) end
function vec3.sub(a, b) return vec3.new(a.x - b.x, a.y - b.y, a.z - b.z) end
function vec3.mul(a, b)
  if type(b) == "table" then return vec3.new(a.x * b.x, a.y * b.y, a.z * b.z) end
  return vec3.new(a.x * b, a.y * b, a.z * b)
end
function vec3.div(a, b)
  if type(b) == "table" then return vec3.new(a.x / b.x, a.y / b.y, a.z / b.z) end
  return vec3.new(a.x / b, a.y / b, a.z / b)
end
function vec3.scale(a, s) return vec3.new(a.x * s, a.y * s, a.z * s) end
function vec3.neg(a) return vec3.new(-a.x, -a.y, -a.z) end
function vec3.dot(a, b) return a.x * b.x + a.y * b.y + a.z * b.z end
function vec3.cross(a, b)
  return vec3.new(a.y * b.z - a.z * b.y, a.z * b.x - a.x * b.z, a.x * b.y - a.y * b.x)
end
function vec3.len(a) return math.sqrt(a.x * a.x + a.y * a.y + a.z * a.z) end
function vec3.length(a) return vec3.len(a) end
function vec3.normalize(a)
  local l = vec3.len(a)
  if l == 0 then return vec3.new(0, 0, 0) end
  return vec3.div(a, l)
end
function vec3.lerp(a, b, t) return vec3.new(a.x + (b.x - a.x) * t, a.y + (b.y - a.y) * t, a.z + (b.z - a.z) * t) end
function vec3.dist(a, b) return vec3.len(vec3.sub(a, b)) end
function vec3.unpack(a) return a.x, a.y, a.z end
function vec3.tostring(a) return "(" .. tostring(a.x) .. ", " .. tostring(a.y) .. ", " .. tostring(a.z) .. ")" end

vec4 = {}
function vec4.new(x, y, z, w)
  local x0 = x or 0
  local y0 = y or 0
  local z0 = z or 0
  local w0 = w or 0
  local v = { x0, y0, z0, w0, x = x0, y = y0, z = z0, w = w0 }
  __setproto(v, vec4)
  return v
end
function vec4.zero() return vec4.new(0, 0, 0, 0) end
function vec4.one() return vec4.new(1, 1, 1, 1) end
function vec4.from(v)
  if type(v) == "table" then return vec4.new(v.x or v[1], v.y or v[2], v.z or v[3], v.w or v[4]) end
  return vec4.new(v, v, v, v)
end
function vec4.add(a, b) return vec4.new(a.x + b.x, a.y + b.y, a.z + b.z, a.w + b.w) end
function vec4.sub(a, b) return vec4.new(a.x - b.x, a.y - b.y, a.z - b.z, a.w - b.w) end
function vec4.mul(a, b)
  if type(b) == "table" then return vec4.new(a.x * b.x, a.y * b.y, a.z * b.z, a.w * b.w) end
  return vec4.new(a.x * b, a.y * b, a.z * b, a.w * b)
end
function vec4.div(a, b)
  if type(b) == "table" then return vec4.new(a.x / b.x, a.y / b.y, a.z / b.z, a.w / b.w) end
  return vec4.new(a.x / b, a.y / b, a.z / b, a.w / b)
end
function vec4.scale(a, s) return vec4.new(a.x * s, a.y * s, a.z * s, a.w * s) end
function vec4.neg(a) return vec4.new(-a.x, -a.y, -a.z, -a.w) end
function vec4.dot(a, b) return a.x * b.x + a.y * b.y + a.z * b.z + a.w * b.w end
function vec4.len(a) return math.sqrt(a.x * a.x + a.y * a.y + a.z * a.z + a.w * a.w) end
function vec4.length(a) return vec4.len(a) end
function vec4.normalize(a)
  local l = vec4.len(a)
  if l == 0 then return vec4.new(0, 0, 0, 0) end
  return vec4.div(a, l)
end
function vec4.lerp(a, b, t)
  return vec4.new(a.x + (b.x - a.x) * t, a.y + (b.y - a.y) * t, a.z + (b.z - a.z) * t, a.w + (b.w - a.w) * t)
end
function vec4.unpack(a) return a.x, a.y, a.z, a.w end
function vec4.tostring(a) return "(" .. tostring(a.x) .. ", " .. tostring(a.y) .. ", " .. tostring(a.z) .. ", " .. tostring(a.w) .. ")" end

mat4 = {}
function mat4.identity()
  local m = {}
  for i = 1, 16 do m[i] = 0 end
  m[1] = 1
  m[6] = 1
  m[11] = 1
  m[16] = 1
  __setproto(m, mat4)
  return m
end
function mat4.new(...)
  local args = table.pack(...)
  if args.n == 0 then return mat4.identity() end
  local m = {}
  for i = 1, 16 do
    m[i] = args[i] or 0
  end
  __setproto(m, mat4)
  return m
end
function mat4.translate(x, y, z)
  x = x or 0
  y = y or 0
  z = z or 0
  local m = mat4.identity()
  m[4] = x
  m[8] = y
  m[12] = z
  return m
end
function mat4.scale(x, y, z)
  if y == nil then y = x end
  if z == nil then z = x end
  local m = mat4.identity()
  m[1] = x
  m[6] = y
  m[11] = z
  return m
end
function mat4.rotate_x(a)
  local c = math.cos(a)
  local s = math.sin(a)
  local m = mat4.identity()
  m[6] = c
  m[7] = -s
  m[10] = s
  m[11] = c
  return m
end
function mat4.rotate_y(a)
  local c = math.cos(a)
  local s = math.sin(a)
  local m = mat4.identity()
  m[1] = c
  m[3] = s
  m[9] = -s
  m[11] = c
  return m
end
function mat4.rotate_z(a)
  local c = math.cos(a)
  local s = math.sin(a)
  local m = mat4.identity()
  m[1] = c
  m[2] = -s
  m[5] = s
  m[6] = c
  return m
end
function mat4.mul(a, b)
  local m = {}
  for r = 0, 3 do
    for c = 0, 3 do
      local s = 0
      for k = 0, 3 do
        s = s + a[r * 4 + k + 1] * b[k * 4 + c + 1]
      end
      m[r * 4 + c + 1] = s
    end
  end
  __setproto(m, mat4)
  return m
end
function mat4.multiply(a, b) return mat4.mul(a, b) end
function mat4.transpose(a)
  local m = {}
  for r = 0, 3 do
    for c = 0, 3 do
      m[r * 4 + c + 1] = a[c * 4 + r + 1]
    end
  end
  __setproto(m, mat4)
  return m
end
function mat4.transform_point(m, x, y, z)
  if type(x) == "table" then x, y, z = x.x, x.y, x.z end
  x = x or 0
  y = y or 0
  z = z or 0
  local nx = m[1] * x + m[2] * y + m[3] * z + m[4]
  local ny = m[5] * x + m[6] * y + m[7] * z + m[8]
  local nz = m[9] * x + m[10] * y + m[11] * z + m[12]
  local w = m[13] * x + m[14] * y + m[15] * z + m[16]
  if w ~= 0 and w ~= 1 then
    nx = nx / w
    ny = ny / w
    nz = nz / w
  end
  return vec3.new(nx, ny, nz)
end
function mat4.transform_dir(m, v)
  local x = v.x or v[1] or 0
  local y = v.y or v[2] or 0
  local z = v.z or v[3] or 0
  return vec3.new(m[1] * x + m[2] * y + m[3] * z, m[5] * x + m[6] * y + m[7] * z, m[9] * x + m[10] * y + m[11] * z)
end
function mat4.perspective(fov, aspect, near, far)
  local f = 1 / math.tan(fov / 2)
  local m = {}
  for i = 1, 16 do m[i] = 0 end
  m[1] = f / aspect
  m[6] = f
  m[11] = (far + near) / (near - far)
  m[12] = (2 * far * near) / (near - far)
  m[15] = -1
  __setproto(m, mat4)
  return m
end
function mat4.look_at(eye, target, up)
  local zx = eye.x - target.x
  local zy = eye.y - target.y
  local zz = eye.z - target.z
  local zl = math.sqrt(zx * zx + zy * zy + zz * zz)
  if zl == 0 then zx, zy, zz = 0, 0, 1 else zx, zy, zz = zx / zl, zy / zl, zz / zl end
  local xx = up.y * zz - up.z * zy
  local xy = up.z * zx - up.x * zz
  local xz = up.x * zy - up.y * zx
  local xl = math.sqrt(xx * xx + xy * xy + xz * xz)
  if xl == 0 then xx, xy, xz = 1, 0, 0 else xx, xy, xz = xx / xl, xy / xl, xz / xl end
  local yx = zy * xz - zz * xy
  local yy = zz * xx - zx * xz
  local yz = zx * xy - zy * xx
  local m = mat4.identity()
  m[1] = xx
  m[2] = xy
  m[3] = xz
  m[4] = -(xx * eye.x + xy * eye.y + xz * eye.z)
  m[5] = yx
  m[6] = yy
  m[7] = yz
  m[8] = -(yx * eye.x + yy * eye.y + yz * eye.z)
  m[9] = zx
  m[10] = zy
  m[11] = zz
  m[12] = -(zx * eye.x + zy * eye.y + zz * eye.z)
  return m
end
function mat4.tostring(m)
  return "mat4(" .. table.concat(m, ", ") .. ")"
end
`

// programMentions reports whether any expression references one of the given
// namespace names.
func programMentions(p *ast.Program, wanted map[string]bool) bool {
	found := false
	var walkExpr func(ast.Expr)
	var walkStmt func(ast.Stmt)
	walkExpr = func(e ast.Expr) {
		if found || e == nil {
			return
		}
		switch x := e.(type) {
		case *ast.Var:
			if wanted[x.Name] {
				found = true
			}
		case *ast.CallExpr:
			walkExpr(x.Callee)
			for _, a := range x.Args {
				walkExpr(a)
			}
		case *ast.MethodCallExpr:
			walkExpr(x.X)
			for _, a := range x.Args {
				walkExpr(a)
			}
		case *ast.UnaryExpr:
			walkExpr(x.X)
		case *ast.BinaryExpr:
			walkExpr(x.Left)
			walkExpr(x.Right)
		case *ast.IndexExpr:
			walkExpr(x.X)
			walkExpr(x.Index)
		case *ast.ParenExpr:
			walkExpr(x.X)
		case *ast.TableLit:
			for _, f := range x.Fields {
				walkExpr(f.Key)
				walkExpr(f.Value)
			}
		case *ast.FuncLit:
			for _, st := range x.Body {
				walkStmt(st)
			}
		}
	}
	walkStmt = func(st ast.Stmt) {
		if found || st == nil {
			return
		}
		switch s := st.(type) {
		case *ast.LocalStmt:
			for _, v := range s.Values {
				walkExpr(v)
			}
		case *ast.LocalFuncStmt:
			for _, b := range s.Func.Body {
				walkStmt(b)
			}
		case *ast.FuncDeclStmt:
			walkExpr(s.Target)
			for _, b := range s.Func.Body {
				walkStmt(b)
			}
		case *ast.AssignStmt:
			for _, t := range s.Targets {
				walkExpr(t)
			}
			for _, v := range s.Values {
				walkExpr(v)
			}
		case *ast.ExprStmt:
			walkExpr(s.X)
		case *ast.ReturnStmt:
			for _, v := range s.Values {
				walkExpr(v)
			}
		case *ast.GroupStmt:
			for _, b := range s.Stmts {
				walkStmt(b)
			}
		case *ast.DoStmt:
			for _, b := range s.Body {
				walkStmt(b)
			}
		case *ast.WhileStmt:
			walkExpr(s.Cond)
			for _, b := range s.Body {
				walkStmt(b)
			}
		case *ast.RepeatStmt:
			for _, b := range s.Body {
				walkStmt(b)
			}
			walkExpr(s.Cond)
		case *ast.ForNumStmt:
			walkExpr(s.Start)
			walkExpr(s.Limit)
			walkExpr(s.Step)
			for _, b := range s.Body {
				walkStmt(b)
			}
		case *ast.ForInStmt:
			walkExpr(s.Table)
			for _, b := range s.Body {
				walkStmt(b)
			}
		case *ast.IfStmt:
			for _, c := range s.Clauses {
				walkExpr(c.Cond)
				for _, b := range c.Body {
					walkStmt(b)
				}
			}
			for _, b := range s.Else {
				walkStmt(b)
			}
		}
	}
	for _, st := range p.Stmts {
		walkStmt(st)
	}
	return found
}

// stripPreludeDebugInfo removes source line numbers from the builtin prelude
// and tags its functions so debug trace/breakpoints and stack traces never
// confuse prelude lines with user source lines.
func stripPreludeDebugInfo(p *ast.Program) {
	var fixExpr func(ast.Expr)
	var fixStmt func(ast.Stmt)
	fixList := func(stmts []ast.Stmt) {
		for _, st := range stmts {
			fixStmt(st)
		}
	}
	fixExpr = func(e ast.Expr) {
		if e == nil {
			return
		}
		switch x := e.(type) {
		case *ast.IntLit:
			x.Line = 0
		case *ast.FloatLit:
			x.Line = 0
		case *ast.StringLit:
			x.Line = 0
		case *ast.BoolLit:
			x.Line = 0
		case *ast.NilLit:
			x.Line = 0
		case *ast.ParenExpr:
			x.Line = 0
			fixExpr(x.X)
		case *ast.Var:
			x.Line = 0
		case *ast.Vararg:
			x.Line = 0
		case *ast.FuncLit:
			x.Line = 0
			x.ModuleID = "prelude"
			fixList(x.Body)
		case *ast.CallExpr:
			x.Line = 0
			fixExpr(x.Callee)
			for _, a := range x.Args {
				fixExpr(a)
			}
		case *ast.MethodCallExpr:
			x.Line = 0
			fixExpr(x.X)
			for _, a := range x.Args {
				fixExpr(a)
			}
		case *ast.UnaryExpr:
			x.Line = 0
			fixExpr(x.X)
		case *ast.BinaryExpr:
			x.Line = 0
			fixExpr(x.Left)
			fixExpr(x.Right)
		case *ast.IndexExpr:
			fixExpr(x.X)
			fixExpr(x.Index)
		case *ast.TableLit:
			x.Line = 0
			for _, f := range x.Fields {
				fixExpr(f.Key)
				fixExpr(f.Value)
			}
		}
	}
	fixStmt = func(st ast.Stmt) {
		if st == nil {
			return
		}
		switch s := st.(type) {
		case *ast.LocalStmt:
			s.Line = 0
			for _, v := range s.Values {
				fixExpr(v)
			}
		case *ast.LocalFuncStmt:
			s.Line = 0
			fixExpr(s.Func)
		case *ast.FuncDeclStmt:
			s.Line = 0
			fixExpr(s.Target)
			fixExpr(s.Func)
		case *ast.AssignStmt:
			s.Line = 0
			for _, t := range s.Targets {
				fixExpr(t)
			}
			for _, v := range s.Values {
				fixExpr(v)
			}
		case *ast.ExprStmt:
			s.Line = 0
			fixExpr(s.X)
		case *ast.ReturnStmt:
			s.Line = 0
			for _, v := range s.Values {
				fixExpr(v)
			}
		case *ast.BreakStmt:
			s.Line = 0
		case *ast.ContinueStmt:
			s.Line = 0
		case *ast.GroupStmt:
			fixList(s.Stmts)
		case *ast.DoStmt:
			s.Line = 0
			fixList(s.Body)
		case *ast.WhileStmt:
			s.Line = 0
			fixExpr(s.Cond)
			fixList(s.Body)
		case *ast.RepeatStmt:
			s.Line = 0
			fixList(s.Body)
			fixExpr(s.Cond)
		case *ast.ForNumStmt:
			s.Line = 0
			fixExpr(s.Start)
			fixExpr(s.Limit)
			fixExpr(s.Step)
			fixList(s.Body)
		case *ast.ForInStmt:
			s.Line = 0
			fixExpr(s.Table)
			fixList(s.Body)
		case *ast.IfStmt:
			s.Line = 0
			for i := range s.Clauses {
				s.Clauses[i].Line = 0
				fixExpr(s.Clauses[i].Cond)
				fixList(s.Clauses[i].Body)
			}
			fixList(s.Else)
		}
	}
	fixList(p.Stmts)
}

func withPrelude(prog *ast.Program) (*ast.Program, error) {
	var src string
	if programMentions(prog, map[string]bool{"vec2": true, "vec3": true, "vec4": true, "mat4": true}) {
		src += preludeSrc
	}
	if programMentions(prog, map[string]bool{"test": true}) {
		src += "\n" + testPreludeSrc
	}
	if programMentions(prog, map[string]bool{"argparse": true}) {
		src += "\n" + argparsePreludeSrc
	}
	if src == "" {
		return prog, nil
	}
	pre, err := ParseSource(src)
	if err != nil {
		return nil, fmt.Errorf("internal prelude parse error: %w", err)
	}
	stripPreludeDebugInfo(pre)
	out := &ast.Program{Stmts: make([]ast.Stmt, 0, len(pre.Stmts)+len(prog.Stmts))}
	out.Stmts = append(out.Stmts, pre.Stmts...)
	out.Stmts = append(out.Stmts, prog.Stmts...)
	return out, nil
}
