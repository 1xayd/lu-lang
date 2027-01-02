# Project manifest and package manager

Lu projects can declare dependencies in a `lu.project` manifest next to
`main.lu`. `lucc install` resolves them into `.lu/packages/` and writes a
deterministic `lu.lock`. There is **no remote registry**: every dependency is
either a local path or a git repository (URL or local repository path).

## Manifest: `lu.project`

A small TOML-like format:

```toml
# lu.project
name = "myapp"
version = "0.1.0"

[dependencies]
mathlib = { path = "../mathlib", version = "^1.0.0" }
json = { git = "https://example.com/json.git", tag = "v1.2.0", version = "~1.2.0" }
sdl = { git = "../vendor/sdl", branch = "main" }
pinned = { git = "https://example.com/x.git", rev = "abc1234" }
local-pkg = "../local-pkg"        # bare string = path dependency
```

- Top-level keys: `name` (defaults to `"project"`), `version` (semantic
  version), and the `[dependencies]` table. Unknown keys/sections are errors.
- Dependency names match `[A-Za-z_][A-Za-z0-9_-]*`.
- Each dependency has exactly one source:
  - `path = "..."` - a directory relative to the manifest's directory (or
    absolute). A bare string value is shorthand for `path`.
  - `git = "..."` with at most one of `tag`, `branch`, `rev` (default: the
    repository's default `HEAD`). `git` may be a URL (`https://`, `ssh://`,
    `git@host:...`, `file://`, ...) or a local repository path relative to the
    manifest directory.
- `version = "..."` is an optional semantic-version constraint checked against
  the dependency's own `lu.project` `version`. If the dependency has no
  `version` while a constraint is given, resolution fails.
- Source identity is the **resolved canonical location**, not the literal
  relative spec. Path dependencies are made absolute, cleaned and
  symlink-resolved; local git repositories are canonicalised the same way. Two
  declarations of one dependency name that reach different directories
  therefore conflict (`dependency name conflict for "a": path:../shared (-> ...)
  vs path:../shared (-> ...)`), while equivalent specs that reach the same
  directory are one source. Relative specs remain in `lu.lock`/messages as
  display metadata.
- Dependency names live in a flat, case-insensitive namespace on Windows and
  macOS. Names that differ only by case (`Pkg` vs `pkg`) are rejected as a
  conflict instead of silently overwriting one installed directory.
- Comments start with `#`.

## Semantic versions and constraints

Dependency versions are semantic versions `MAJOR.MINOR.PATCH` (a leading `v`,
1-2 component shorthand like `1.2`, and `-prerelease`/`+build` suffixes are
accepted). Ordering compares major/minor/patch and then the pre-release per
SemVer 2.0.0: `1.0.0-alpha < 1.0.0-beta < 1.0.0`, numeric identifiers compare
numerically and sort before alphanumeric ones, and build metadata is ignored.
`=1.0.0` therefore does not match `1.0.0-alpha`; write `=1.0.0-alpha` to pin a
pre-release explicitly. Constraints are comma-separated conjunctions (AND):

| Constraint | Meaning |
|---|---|
| `1.2.3` or `=1.2.3` | exactly 1.2.3 |
| `^1.2.3` | `>=1.2.3 <2.0.0`; for `0.x.y`: `^0.2.3` = `>=0.2.3 <0.3.0`, `^0.0.3` = `>=0.0.3 <0.0.4` (left-most non-zero component is fixed) |
| `~1.2.3` | `>=1.2.3 <1.3.0` (patch-level changes) |
| `>=1.0.0`, `>1.0.0`, `<=1.0.0`, `<1.0.0` | range comparisons |
| `*` or empty | any version |
| `>=1.0.0, <2.0.0` | conjunction of terms |

Exact tags/revs remain the source of truth for git dependencies; the `version`
constraint validates the checked-out package's manifest version (useful for
path deps and for guarding git tags/branches).

## Commands

```bash
lucc install [project-dir] [-update]     # alias: lucc sync
lucc add <name> <path|git-url> [--path p | --git url] [--tag t|--branch b|--rev r]
         [--version constraint] [--dir project-dir] [-update]
lucc remove <name> [--dir project-dir] [-update]   # alias: lucc rm
```

- `install`/`sync`: reads the manifest in `project-dir` (or searches upward
  from the current directory for `lu.project`, like `add`/`remove`), resolves
  the full dependency graph, installs every package into
  `<project>/.lu/packages/<name>/`, prunes packages no longer in the graph, and
  writes `<project>/lu.lock`. Resolution happens in a staging directory; the
  live packages and lock file are only replaced after the whole graph
  validates, so a failed install leaves the previous contents and lock intact.
- `add`: adds/replaces a dependency in `lu.project`, then installs. Relative
  paths are interpreted from the current directory and stored relative to the
  project directory. A positional source containing `://`, starting with
  `git@`, or ending in `.git` is treated as a git dependency; anything else is
  a path. If the install fails, the previous `lu.project` bytes are restored.
- `remove`: removes the dependency from `lu.project`, deletes its installed
  directory, and rewrites `lu.lock`/packages for the remaining graph. A failed
  install also restores the previous manifest, so the project never ends up
  with a manifest the package tree does not match.

Running `lucc run` / `compile` / `build` / `embed` does **not** install
dependencies automatically; a missing declared dependency produces a clean
error telling you to run `lucc install`.

## How `require` resolves manifest dependencies

For a project rooted at the entry file's directory, `require("name")` first
checks the normal relative/project-root candidates (`name.lu`, dotted nested
paths, `name/init.lu`), then the managed packages directory:

- `require("dep")` loads the package entry file from
  `.lu/packages/dep/` in this order: `init.lu`, `main.lu`, `dep.lu`,
  `src/init.lu`, `src/dep.lu`.
- `require("dep.sub")` or `require("dep/sub")` loads a module inside the
  package: `dep/sub.lu`, `dep/sub/init.lu`, then the same under `src/`.
- Modules inside a package can `require` sibling files relatively, or any
  installed dependency by name (flat package namespace). Transitive
  dependencies are installed at the top level of `.lu/packages`, e.g. a
  package `b` that depends on `a` can `require("a")`.

This works uniformly for `run`, `compile`, `build`, `debug`, `embed`, and
`CheckProject` (embedded modules are discovered by the same loader).

## Installed packages, cache and `lu.lock`

- `.lu/packages/<name>/` holds a copy of each resolved package:
  - path deps: regular files copied from the source directory (skipping
    `.git`, `.lu`, `node_modules`, and `lu.lock`);
  - git deps: the tree at the resolved commit exported with `git archive`
    (no `.git` directory).
- Installs are staged under `.lu/install-*` and committed by moving the old
  package tree aside and then swapping the staged tree in; `lu.lock` is
  written atomically last. Validation failures (missing source, version
  mismatch, source conflict, cycle) abort before the live tree or lock is
  touched. Copying a directory onto itself, into itself, or from inside its
  own destination is rejected before anything is deleted.
- `.lu/cache/git/<hash>/` is a bare mirror cache of each git URL used for
  resolving refs and exporting commits. `install` updates mirrors with
  `git remote update --prune`; local git repository paths work without network.
- `lu.lock` is written deterministically (packages sorted by name):

```
# lu.lock - generated by lucc install. Deterministic; do not edit by hand.
version = 1

[[package]]
name = "a"
source = "path:../a"
version = "1.2.3"
commit = ""
digest = "sha256:..."
```

`source` is `path:<manifest path spec>` or `git:<git spec>#tag=...` /
`#branch=...` / `#rev=...` (the manifest reference is part of the source, so
changing tag/branch/rev invalidates the lock entry). `commit` is the full git
commit for git deps. `digest` is a SHA-256 over the installed files (sorted
paths + lengths + contents, excluding `.git`, `.lu`, `lu.lock`).

Determinism and pinning:

- If `lu.lock` exists and a git dependency's manifest source/ref is unchanged,
  `lucc install` reuses the locked commit (as long as it exists in the cache)
  and writes byte-identical lock output for unchanged inputs. Use
  `lucc install -update` (or `lucc update`) to re-resolve moving branches/tags
  to new commits.
- Path dependencies are always refreshed from their source directory, and the
  lock digest updates if their contents changed.
- Deleting `.lu/packages` is safe: `install` recreates packages from the paths
  or from the git cache (or by cloning again).

## Errors handled cleanly

- Missing `lu.project`, malformed manifest lines/fields, invalid names,
  invalid semver/constraints, both `path` and `git`, multiple ref kinds.
- Missing path dependencies or non-directory paths; git clone/fetch/ref
  failures with git's diagnostics.
- Version constraint mismatch against the dependency's manifest version.
- Cyclic dependencies (`cyclic dependency: a -> b -> a`).
- Dependency name conflicts (two different sources claiming the same package
  name, including names that differ only by case on Windows/macOS:
  `dependency name conflict for "x": ...`).
- A failed `install` leaves the previous `.lu/packages` contents and `lu.lock`
  unchanged; a failed `add`/`remove` also restores the previous `lu.project`.
- A package directory without a recognizable entry file fails at `require`
  time with `module not found`.

## Limitations

- Flat package namespace: all transitive packages live in one
  `.lu/packages/<name>` directory, so two versions/forks with the same name
  conflict. There is no version solver beyond "each name resolves once, first
  constraint wins; all constraints are validated".
- Git dep URLs inside a git-hosted package that are relative local paths are
  resolved relative to the installed package directory (self-contained
  packages should use absolute URLs or path deps only for local projects).
- Symlinks inside git archives are skipped.
- No registry, checksums/signatures, or private auth configuration beyond
  what `git` itself provides (GIT_TERMINAL_PROMPT=0 is set for install calls).
- `lu.project` is a fixed subset (name/version/dependencies); unknown keys are
  rejected to catch typos.

## Tests

`codegen/round5_packages_test.go` covers semver parsing/constraints, manifest
parse/format/validation, lock determinism, local path + local git repository
installs (tags, transitive deps, submodules, version constraints), missing
paths, version mismatches, cycles, name conflicts, `require` resolution
(including installed packages without network), and add/remove.
`TestPackageManagerCLIEndToEnd` in `round5_integration_test.go` exercises the
`lucc install`/`sync`/`add`/`remove`/`run` CLI flow end to end.
