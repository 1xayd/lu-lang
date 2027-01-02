package codegen

// testPreludeSrc implements the Lu-level `test` namespace (describe/it/expect
// assertions, hooks, failure reporting and benchmarks). It is injected only
// into programs that mention `test`.
const testPreludeSrc = `
test = {}
test._tests = {}
test._stack = {}
test._setups = {}
test._teardowns = {}
test._prefix = ""

local function test_fmt(v)
  local t = type(v)
  if t == "string" or t == "number" or t == "boolean" or t == "nil" then
    return string.format("%q", v)
  end
  return t
end

function test.reset()
  test._tests = {}
  test._stack = {}
  test._setups = {}
  test._teardowns = {}
  test._prefix = ""
end

function test.describe(name, fn)
  local savedPrefix = test._prefix
  local savedStack = test._stack
  local frames = {}
  for i = 1, #savedStack do
    table.insert(frames, savedStack[i])
  end
  table.insert(frames, { befores = {}, afters = {} })
  if savedPrefix == "" then
    test._prefix = name
  else
    test._prefix = savedPrefix .. " > " .. name
  end
  test._stack = frames
  local ok, err = pcall(fn)
  test._prefix = savedPrefix
  test._stack = savedStack
  if not ok then
    error("test.describe(" .. name .. "): error while defining tests: " .. test_fmt(err))
  end
end

function test.before(fn)
  if #test._stack == 0 then
    error("test.before must be called inside test.describe")
  end
  table.insert(test._stack[#test._stack].befores, fn)
end

function test.after(fn)
  if #test._stack == 0 then
    error("test.after must be called inside test.describe")
  end
  table.insert(test._stack[#test._stack].afters, fn)
end

function test.setup(fn)
  table.insert(test._setups, fn)
end

function test.teardown(fn)
  table.insert(test._teardowns, fn)
end

function test.it(name, fn)
  local full = name
  if test._prefix ~= "" then
    full = test._prefix .. " > " .. name
  end
  -- Keep references to the enclosing describe frames so hooks registered
  -- later in the same block still apply to tests defined earlier.
  local frames = {}
  for i = 1, #test._stack do
    frames[i] = test._stack[i]
  end
  table.insert(test._tests, { name = full, fn = fn, frames = frames })
end

function test.test(name, fn)
  test.it(name, fn)
end

function test.expect(v)
  local e = {}
  e.value = v
  e.to_be = function(x)
    if v ~= x then
      error("expected " .. test_fmt(v) .. " to be " .. test_fmt(x))
    end
    return e
  end
  e.to_equal = e.to_be
  e.not_to_be = function(x)
    if v == x then
      error("expected " .. test_fmt(v) .. " not to be " .. test_fmt(x))
    end
    return e
  end
  e.to_be_truthy = function()
    if not v then
      error("expected " .. test_fmt(v) .. " to be truthy")
    end
    return e
  end
  e.to_be_falsy = function()
    if v then
      error("expected " .. test_fmt(v) .. " to be falsy")
    end
    return e
  end
  e.to_be_nil = function()
    if v ~= nil then
      error("expected " .. test_fmt(v) .. " to be nil")
    end
    return e
  end
  e.to_contain = function(x)
    local found = false
    if type(v) == "string" then
      found = string.contains(v, x)
    elseif type(v) == "table" then
      for i = 1, #v do
        if v[i] == x then
          found = true
          break
        end
      end
    end
    if not found then
      error("expected " .. test_fmt(v) .. " to contain " .. test_fmt(x))
    end
    return e
  end
  e.to_be_close = function(x, eps)
    if eps == nil then
      eps = 1e-9
    end
    local d = v - x
    if d < 0 then
      d = -d
    end
    if d > eps then
      error("expected " .. test_fmt(v) .. " to be close to " .. test_fmt(x))
    end
    return e
  end
  return e
end

function test.ok(cond, msg)
  if not cond then
    error(msg or "expected condition to be truthy")
  end
  return true
end

function test.eq(a, b, msg)
  if a ~= b then
    local m = msg or "values differ"
    error(m .. ": expected " .. test_fmt(a) .. " == " .. test_fmt(b))
  end
  return true
end

function test.neq(a, b, msg)
  if a == b then
    local m = msg or "values should differ"
    error(m .. ": expected " .. test_fmt(a) .. " ~= " .. test_fmt(b))
  end
  return true
end

function test.raises(fn, msg)
  local ok, err = pcall(fn)
  if ok then
    error("expected an error to be raised")
  end
  if msg ~= nil then
    local es = test_fmt(err)
    if not string.contains(es, msg) then
      error("expected error containing " .. test_fmt(msg) .. ", got " .. es)
    end
  end
  return err
end

function test.run()
  local passed = 0
  local failed = 0
  local failures = {}
  local setupErr = nil
  for i = 1, #test._setups do
    local ok, err = pcall(test._setups[i])
    if not ok then
      setupErr = err
      print("SETUP FAILED: " .. test_fmt(err))
      break
    end
  end
  if setupErr ~= nil then
    failed = failed + 1
    table.insert(failures, { name = "setup", error = setupErr })
  else
    for i = 1, #test._tests do
      local rec = test._tests[i]
      local befores = {}
      local afters = {}
      local frames = rec.frames or {}
      for fi = 1, #frames do
        local fr = frames[fi]
        for j = 1, #fr.befores do
          table.insert(befores, fr.befores[j])
        end
        for j = 1, #fr.afters do
          table.insert(afters, fr.afters[j])
        end
      end
      local terr = nil
      for j = 1, #befores do
        local ok, err = pcall(befores[j])
        if not ok then
          terr = err
          break
        end
      end
      if terr == nil then
        local ok, err = pcall(rec.fn)
        if not ok then
          terr = err
        end
      end
      for j = #afters, 1, -1 do
        local ok, err = pcall(afters[j])
        if not ok and terr == nil then
          terr = err
        end
      end
      if terr == nil then
        passed = passed + 1
        print("PASS " .. rec.name)
      else
        failed = failed + 1
        print("FAIL " .. rec.name)
        print("  " .. test_fmt(terr))
        table.insert(failures, { name = rec.name, error = terr })
      end
    end
  end
  for i = 1, #test._teardowns do
    local ok, err = pcall(test._teardowns[i])
    if not ok then
      failed = failed + 1
      print("FAIL teardown")
      print("  " .. test_fmt(err))
      table.insert(failures, { name = "teardown", error = err })
    end
  end
  print(string.format("test: %d passed, %d failed, %d total", passed, failed, passed + failed))
  return { passed = passed, failed = failed, total = passed + failed, failures = failures }
end

function test.benchmark(name, fn, iterations)
  local n = iterations or 1000
  local t0 = os.clock()
  for i = 1, n do
    fn(i)
  end
  local elapsed = os.clock() - t0
  local ms = elapsed * 1000.0
  local ns = 0.0
  if n > 0 then
    ns = elapsed * 1000000000.0 / n
  end
  print(string.format("benchmark %s: %d iterations in %.3f ms (%.1f ns/op)", name, n, ms, ns))
  return { name = name, iterations = n, seconds = elapsed, ms = ms, ns_per_op = ns }
end
`

// argparsePreludeSrc implements the Lu-level `argparse` namespace (flags,
// options, positionals, help and error reporting). Injected only when the
// program mentions `argparse`.
const argparsePreludeSrc = `
argparse = {}

local function argparse_strip(spec)
  if string.starts_with(spec, "--") then
    return string.sub(spec, 3)
  end
  if string.starts_with(spec, "-") then
    return string.sub(spec, 2)
  end
  return spec
end

local function argparse_field(spec)
  return string.replace(argparse_strip(spec), "-", "_")
end

local function argparse_fmt(v)
  local t = type(v)
  if t == "string" or t == "number" or t == "boolean" then
    return string.format("%q", v)
  end
  return "nil"
end

local function argparse_usage(p)
  local s = "Usage: " .. p._name
  if #p._flags + #p._options > 0 then
    s = s .. " [options]"
  end
  for i = 1, #p._positionals do
    local pos = p._positionals[i]
    if pos.required then
      s = s .. " <" .. pos.name .. ">"
    else
      s = s .. " [" .. pos.name .. "]"
    end
  end
  return s
end

local function argparse_two_names(short, long)
  if short ~= nil and long ~= nil then
    return short .. ", " .. long
  end
  if long ~= nil then
    return "    " .. long
  end
  return short
end

function argparse.new(name, description)
  local p = {
    _name = name or "program",
    _desc = description or "",
    _flags = {},
    _options = {},
    _positionals = {},
  }
  __setproto(p, argparse)
  return p
end

function argparse:flag(short, long, help)
  if short == nil and long == nil then
    error("argparse: flag needs at least one name")
  end
  local field = ""
  if short ~= nil then
    field = argparse_field(short)
  end
  if long ~= nil then
    field = argparse_field(long)
  end
  table.insert(self._flags, { short = short, long = long, help = help or "", field = field })
  return self
end

function argparse:option(short, long, default, help)
  if short == nil and long == nil then
    error("argparse: option needs at least one name")
  end
  local field = ""
  if short ~= nil then
    field = argparse_field(short)
  end
  if long ~= nil then
    field = argparse_field(long)
  end
  table.insert(self._options, { short = short, long = long, default = default, help = help or "", field = field })
  return self
end

function argparse:positional(name, help, required)
  local req = true
  if required ~= nil then
    req = required
  end
  table.insert(self._positionals, { name = name, help = help or "", required = req, field = argparse_field(name) })
  return self
end

function argparse:usage()
  return argparse_usage(self)
end

function argparse:help()
  local lines = {}
  table.insert(lines, argparse_usage(self))
  if self._desc ~= "" then
    table.insert(lines, "")
    table.insert(lines, self._desc)
  end
  local has_h = false
  local has_help = false
  for i = 1, #self._flags do
    local f = self._flags[i]
    if f.short == "-h" or f.long == "-h" then has_h = true end
    if f.short == "--help" or f.long == "--help" then has_help = true end
  end
  for i = 1, #self._options do
    local o = self._options[i]
    if o.short == "-h" or o.long == "-h" then has_h = true end
    if o.short == "--help" or o.long == "--help" then has_help = true end
  end
  table.insert(lines, "")
  table.insert(lines, "Options:")
  if not has_h and not has_help then
    table.insert(lines, "  -h, --help  show this help message")
  elseif has_h and not has_help then
    table.insert(lines, "      --help  show this help message")
  elseif not has_h and has_help then
    table.insert(lines, "  -h          show this help message")
  end
  for i = 1, #self._flags do
    local f = self._flags[i]
    table.insert(lines, "  " .. argparse_two_names(f.short, f.long) .. "  " .. f.help)
  end
  for i = 1, #self._options do
    local o = self._options[i]
    local line = "  " .. argparse_two_names(o.short, o.long) .. " <value>  " .. o.help
    if o.default ~= nil then
      line = line .. " (default: " .. argparse_fmt(o.default) .. ")"
    end
    table.insert(lines, line)
  end
  if #self._positionals > 0 then
    table.insert(lines, "")
    table.insert(lines, "Arguments:")
    for i = 1, #self._positionals do
      local pos = self._positionals[i]
      local line = "  " .. pos.name .. "  " .. pos.help
      if not pos.required then
        line = line .. " (optional)"
      end
      table.insert(lines, line)
    end
  end
  return table.concat(lines, "\n")
end

function argparse:parse(args)
  local argv = {}
  if args == nil then
    local raw = os.args()
    for i = 2, #raw do
      table.insert(argv, raw[i])
    end
  else
    for i = 1, #args do
      table.insert(argv, args[i])
    end
  end
  local result = {}
  for i = 1, #self._flags do
    result[self._flags[i].field] = false
  end
  for i = 1, #self._options do
    result[self._options[i].field] = self._options[i].default
  end
  local posIndex = 0
  local onlyPos = false
  local i = 1
  while i <= #argv do
    local tok = argv[i]
    if onlyPos then
      posIndex = posIndex + 1
      if posIndex > #self._positionals then
        error("argparse: unexpected argument " .. argparse_fmt(tok) .. "\n" .. argparse_usage(self))
      end
      result[self._positionals[posIndex].field] = tok
    elseif tok == "--" then
      onlyPos = true
    elseif string.starts_with(tok, "-") and #tok > 1 then
      local eq = string.find(tok, "=")
      local name = tok
      local inlineVal = nil
      if string.starts_with(tok, "--") and eq > 0 then
        name = string.sub(tok, 1, eq - 1)
        inlineVal = string.sub(tok, eq + 1)
      end
      local matched = false
      for j = 1, #self._flags do
        local f = self._flags[j]
        if f.short == name or f.long == name then
          if inlineVal ~= nil then
            error("argparse: flag " .. name .. " does not take a value\n" .. argparse_usage(self))
          end
          result[f.field] = true
          matched = true
          break
        end
      end
      if not matched then
        for j = 1, #self._options do
          local o = self._options[j]
          if o.short == name or o.long == name then
            local val = inlineVal
            if val == nil then
              i = i + 1
              if i > #argv then
                error("argparse: option " .. name .. " requires a value\n" .. argparse_usage(self))
              end
              val = argv[i]
            end
            result[o.field] = val
            matched = true
            break
          end
        end
      end
      if not matched and not string.starts_with(tok, "--") and #tok > 2 then
        local sh = string.sub(tok, 1, 2)
        local val = string.sub(tok, 3)
        for j = 1, #self._options do
          local o = self._options[j]
          if o.short == sh then
            result[o.field] = val
            matched = true
            break
          end
        end
      end
      if not matched then
        -- Implicit help applies only when -h/--help was not declared as a
        -- flag or option (declared aliases were handled above).
        if inlineVal == nil and (tok == "-h" or tok == "--help") then
          error(self:help())
        end
        error("argparse: unknown option " .. name .. "\n" .. argparse_usage(self))
      end
    else
      posIndex = posIndex + 1
      if posIndex > #self._positionals then
        error("argparse: unexpected argument " .. argparse_fmt(tok) .. "\n" .. argparse_usage(self))
      end
      result[self._positionals[posIndex].field] = tok
    end
    i = i + 1
  end
  for j = 1, #self._positionals do
    local pos = self._positionals[j]
    if pos.required and result[pos.field] == nil then
      error("argparse: missing required argument " .. pos.name .. "\n" .. argparse_usage(self))
    end
  end
  return result
end
`
