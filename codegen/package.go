package codegen

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

// This file implements the dependency/project manifest side of the package
// manager: parsing lu.project, semantic-version constraints, the deterministic
// lu.lock file, fetching local-path and git dependencies into .lu/packages,
// and detecting missing/cyclic/conflicting dependencies. There is no remote
// registry: every dependency is either a local path or a git repository.

const ManifestFileName = "lu.project"
const LockFileName = "lu.lock"

// Dependency is one entry of the [dependencies] table in lu.project.
type Dependency struct {
	Name    string
	Path    string // local path dependency (relative to the manifest directory)
	Git     string // git URL or local repository path
	Tag     string
	Branch  string
	Rev     string
	Version string // optional semantic-version constraint
}

// Manifest is a parsed lu.project file.
type Manifest struct {
	Name    string
	Version string
	Deps    []Dependency // sorted by Name
}

var depNameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*$`)

// Lookup returns the dependency with the given name.
func (m *Manifest) Lookup(name string) (Dependency, bool) {
	if m == nil {
		return Dependency{}, false
	}
	for _, d := range m.Deps {
		if d.Name == name {
			return d, true
		}
	}
	return Dependency{}, false
}

// HasDependency reports whether name is declared in the manifest.
func (m *Manifest) HasDependency(name string) bool {
	_, ok := m.Lookup(name)
	return ok
}

// ManifestPath returns the lu.project path for a project directory.
func ManifestPath(dir string) string { return filepath.Join(dir, ManifestFileName) }

// LoadManifest reads and parses <dir>/lu.project. A missing file returns
// (nil, nil) when optional is true and an error otherwise.
func LoadManifest(dir string, optional bool) (*Manifest, error) {
	p := ManifestPath(dir)
	data, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if optional {
				return nil, nil
			}
			return nil, fmt.Errorf("no %s found in %s", ManifestFileName, dir)
		}
		return nil, err
	}
	m, err := ParseManifest(string(data))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	return m, nil
}

// stripManifestComment removes a # comment that is outside a quoted string.
func stripManifestComment(line string) string {
	inStr := false
	esc := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if inStr {
			if esc {
				esc = false
			} else if c == '\\' {
				esc = true
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		if c == '"' {
			inStr = true
		} else if c == '#' {
			return line[:i]
		}
	}
	return line
}

// parseManifestString parses a quoted string literal starting at s[0]=='"'.
// It returns the decoded value and the remaining unparsed suffix.
func parseManifestString(s string) (string, string, error) {
	if len(s) == 0 || s[0] != '"' {
		return "", "", fmt.Errorf("expected quoted string")
	}
	var b strings.Builder
	for i := 1; i < len(s); i++ {
		c := s[i]
		if c == '"' {
			return b.String(), s[i+1:], nil
		}
		if c == '\\' {
			if i+1 >= len(s) {
				return "", "", fmt.Errorf("unterminated escape in string")
			}
			i++
			switch s[i] {
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 'r':
				b.WriteByte('\r')
			case '"':
				b.WriteByte('"')
			case '\\':
				b.WriteByte('\\')
			default:
				return "", "", fmt.Errorf("unsupported escape \\%c", s[i])
			}
			continue
		}
		b.WriteByte(c)
	}
	return "", "", fmt.Errorf("unterminated string")
}

func splitInlineTable(s string) ([]string, error) {
	s = strings.TrimSpace(s)
	if len(s) < 2 || s[0] != '{' || s[len(s)-1] != '}' {
		return nil, fmt.Errorf("expected inline table { ... }")
	}
	body := s[1 : len(s)-1]
	var parts []string
	inStr := false
	esc := false
	start := 0
	for i := 0; i < len(body); i++ {
		c := body[i]
		if inStr {
			if esc {
				esc = false
			} else if c == '\\' {
				esc = true
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		if c == '"' {
			inStr = true
		} else if c == ',' {
			parts = append(parts, body[start:i])
			start = i + 1
		}
	}
	if inStr {
		return nil, fmt.Errorf("unterminated string in inline table")
	}
	if strings.TrimSpace(body[start:]) != "" {
		parts = append(parts, body[start:])
	}
	return parts, nil
}

// ParseManifest parses the lu.project TOML-like subset:
//
//	name = "myapp"
//	version = "1.2.0"
//
//	[dependencies]
//	a = { path = "../a", version = "^1.0.0" }
//	b = { git = "https://example.com/b.git", tag = "v0.3.0" }
//	c = "../c"
func ParseManifest(src string) (*Manifest, error) {
	m := &Manifest{}
	depMap := map[string]Dependency{}
	section := ""
	seenDep := map[string]bool{}
	lines := strings.Split(src, "\n")
	for ln, raw := range lines {
		line := strings.TrimSpace(stripManifestComment(strings.TrimRight(raw, "\r")))
		lineNo := ln + 1
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") {
			if !strings.HasSuffix(line, "]") {
				return nil, fmt.Errorf("line %d: malformed section header", lineNo)
			}
			section = strings.TrimSpace(line[1 : len(line)-1])
			switch section {
			case "dependencies", "package":
			default:
				return nil, fmt.Errorf("line %d: unsupported section [%s] (supported: [dependencies])", lineNo, section)
			}
			continue
		}
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			return nil, fmt.Errorf("line %d: expected key = value", lineNo)
		}
		key := strings.TrimSpace(line[:eq])
		val := strings.TrimSpace(line[eq+1:])
		if key == "" {
			return nil, fmt.Errorf("line %d: empty key", lineNo)
		}
		if section == "dependencies" {
			if !depNameRe.MatchString(key) {
				return nil, fmt.Errorf("line %d: invalid dependency name %q", lineNo, key)
			}
			if seenDep[key] {
				return nil, fmt.Errorf("line %d: duplicate dependency %q", lineNo, key)
			}
			seenDep[key] = true
			dep := Dependency{Name: key}
			if strings.HasPrefix(val, "{") {
				parts, err := splitInlineTable(val)
				if err != nil {
					return nil, fmt.Errorf("line %d: %v", lineNo, err)
				}
				for _, part := range parts {
					part = strings.TrimSpace(part)
					if part == "" {
						continue
					}
					pe := strings.IndexByte(part, '=')
					if pe <= 0 {
						return nil, fmt.Errorf("line %d: malformed dependency field %q", lineNo, part)
					}
					fk := strings.TrimSpace(part[:pe])
					fv, rest, err := parseManifestString(strings.TrimSpace(part[pe+1:]))
					if err != nil {
						return nil, fmt.Errorf("line %d: %s: %v", lineNo, fk, err)
					}
					if strings.TrimSpace(rest) != "" {
						return nil, fmt.Errorf("line %d: unexpected trailing text after %s", lineNo, fk)
					}
					switch fk {
					case "path":
						dep.Path = fv
					case "git":
						dep.Git = fv
					case "tag":
						dep.Tag = fv
					case "branch":
						dep.Branch = fv
					case "rev":
						dep.Rev = fv
					case "version":
						dep.Version = fv
					default:
						return nil, fmt.Errorf("line %d: unknown dependency field %q", lineNo, fk)
					}
				}
			} else if strings.HasPrefix(val, "\"") {
				// A bare string dependency is a local path.
				fv, rest, err := parseManifestString(val)
				if err != nil {
					return nil, fmt.Errorf("line %d: %v", lineNo, err)
				}
				if strings.TrimSpace(rest) != "" {
					return nil, fmt.Errorf("line %d: unexpected trailing text", lineNo)
				}
				dep.Path = fv
			} else {
				return nil, fmt.Errorf("line %d: dependency value must be a quoted path or { ... } table", lineNo)
			}
			if err := ValidateDependency(&dep); err != nil {
				return nil, fmt.Errorf("line %d: %v", lineNo, err)
			}
			depMap[key] = dep
			continue
		}
		// Top-level / [package] keys
		if !strings.HasPrefix(val, "\"") {
			return nil, fmt.Errorf("line %d: %s must be a quoted string", lineNo, key)
		}
		fv, rest, err := parseManifestString(val)
		if err != nil {
			return nil, fmt.Errorf("line %d: %v", lineNo, err)
		}
		if strings.TrimSpace(rest) != "" {
			return nil, fmt.Errorf("line %d: unexpected trailing text", lineNo)
		}
		switch key {
		case "name":
			m.Name = fv
		case "version":
			m.Version = fv
		default:
			return nil, fmt.Errorf("line %d: unsupported manifest key %q", lineNo, key)
		}
	}
	for _, d := range depMap {
		m.Deps = append(m.Deps, d)
	}
	sort.Slice(m.Deps, func(i, j int) bool { return m.Deps[i].Name < m.Deps[j].Name })
	if m.Name == "" {
		m.Name = "project"
	}
	if m.Version != "" {
		if _, err := ParseSemVer(m.Version); err != nil {
			return nil, fmt.Errorf("invalid manifest version %q: %v", m.Version, err)
		}
	}
	return m, nil
}

// ValidateDependency checks that a dependency has exactly one source and
// well-formed fields.
func ValidateDependency(d *Dependency) error {
	if !depNameRe.MatchString(d.Name) {
		return fmt.Errorf("invalid dependency name %q", d.Name)
	}
	if d.Path != "" && d.Git != "" {
		return fmt.Errorf("dependency %q: specify either path or git, not both", d.Name)
	}
	if d.Path == "" && d.Git == "" {
		return fmt.Errorf("dependency %q: must specify path or git", d.Name)
	}
	refs := 0
	for _, s := range []string{d.Tag, d.Branch, d.Rev} {
		if s != "" {
			refs++
		}
	}
	if refs > 1 {
		return fmt.Errorf("dependency %q: specify at most one of tag, branch, rev", d.Name)
	}
	if d.Path != "" && refs > 0 {
		return fmt.Errorf("dependency %q: tag/branch/rev are only valid for git dependencies", d.Name)
	}
	if d.Version != "" {
		if _, err := ParseConstraint(d.Version); err != nil {
			return fmt.Errorf("dependency %q: invalid version constraint %q: %v", d.Name, d.Version, err)
		}
	}
	return nil
}

// FormatManifest renders a manifest in canonical form (dependencies sorted).
func FormatManifest(m *Manifest) string {
	var sb strings.Builder
	sb.WriteString("# lu.project - Lu project manifest (managed by lucc add/remove)\n")
	name := m.Name
	if name == "" {
		name = "project"
	}
	fmt.Fprintf(&sb, "name = \"%s\"\n", escapeManifestString(name))
	if m.Version != "" {
		fmt.Fprintf(&sb, "version = \"%s\"\n", escapeManifestString(m.Version))
	}
	sb.WriteString("\n[dependencies]\n")
	deps := append([]Dependency(nil), m.Deps...)
	sort.Slice(deps, func(i, j int) bool { return deps[i].Name < deps[j].Name })
	for _, d := range deps {
		fmt.Fprintf(&sb, "%s = { ", d.Name)
		var fields []string
		if d.Path != "" {
			fields = append(fields, fmt.Sprintf("path = \"%s\"", escapeManifestString(d.Path)))
		}
		if d.Git != "" {
			fields = append(fields, fmt.Sprintf("git = \"%s\"", escapeManifestString(d.Git)))
		}
		if d.Tag != "" {
			fields = append(fields, fmt.Sprintf("tag = \"%s\"", escapeManifestString(d.Tag)))
		}
		if d.Branch != "" {
			fields = append(fields, fmt.Sprintf("branch = \"%s\"", escapeManifestString(d.Branch)))
		}
		if d.Rev != "" {
			fields = append(fields, fmt.Sprintf("rev = \"%s\"", escapeManifestString(d.Rev)))
		}
		if d.Version != "" {
			fields = append(fields, fmt.Sprintf("version = \"%s\"", escapeManifestString(d.Version)))
		}
		sb.WriteString(strings.Join(fields, ", "))
		sb.WriteString(" }\n")
	}
	return sb.String()
}

func escapeManifestString(s string) string {
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			sb.WriteString("\\\\")
		case '"':
			sb.WriteString("\\\"")
		case '\n':
			sb.WriteString("\\n")
		case '\t':
			sb.WriteString("\\t")
		case '\r':
			sb.WriteString("\\r")
		default:
			sb.WriteByte(s[i])
		}
	}
	return sb.String()
}

// ---------------- semantic versions ----------------

// SemVer is a parsed semantic version (major.minor.patch with optional
// prerelease/build metadata ignored for ordering).
type SemVer struct {
	Major, Minor, Patch int
	Pre                 string
}

func (v SemVer) String() string {
	s := fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch)
	if v.Pre != "" {
		s += "-" + v.Pre
	}
	return s
}

// ParseSemVer parses X.Y.Z (also accepting a leading "v" and 1-2 components,
// missing components defaulting to 0). Pre-release (-...) and build (+...)
// suffixes are accepted; build metadata is ignored for ordering while the
// pre-release participates in comparison and constraint matching.
func ParseSemVer(s string) (SemVer, error) {
	orig := s
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "v")
	if s == "" {
		return SemVer{}, fmt.Errorf("empty version")
	}
	var v SemVer
	if i := strings.IndexByte(s, '+'); i >= 0 {
		s = s[:i]
	}
	if i := strings.IndexByte(s, '-'); i >= 0 {
		v.Pre = s[i+1:]
		s = s[:i]
	}
	parts := strings.Split(s, ".")
	if len(parts) < 1 || len(parts) > 3 {
		return SemVer{}, fmt.Errorf("invalid version %q (expected major.minor.patch)", orig)
	}
	nums := [3]int{}
	for i, p := range parts {
		if p == "" {
			return SemVer{}, fmt.Errorf("invalid version %q", orig)
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return SemVer{}, fmt.Errorf("invalid version %q", orig)
		}
		nums[i] = n
	}
	v.Major, v.Minor, v.Patch = nums[0], nums[1], nums[2]
	return v, nil
}

// CompareSemVer returns -1, 0 or 1 comparing a and b by major/minor/patch and
// pre-release identifiers (SemVer 2.0.0 precedence: a release sorts after any
// of its pre-releases; dot-separated numeric identifiers compare numerically
// and sort before alphanumeric ones).
func CompareSemVer(a, b SemVer) int {
	if a.Major != b.Major {
		if a.Major < b.Major {
			return -1
		}
		return 1
	}
	if a.Minor != b.Minor {
		if a.Minor < b.Minor {
			return -1
		}
		return 1
	}
	if a.Patch != b.Patch {
		if a.Patch < b.Patch {
			return -1
		}
		return 1
	}
	return comparePrerelease(a.Pre, b.Pre)
}

// comparePrerelease compares dot-separated pre-release identifier lists.
func comparePrerelease(a, b string) int {
	if a == b {
		return 0
	}
	if a == "" {
		return 1 // release > pre-release
	}
	if b == "" {
		return -1
	}
	as := strings.Split(a, ".")
	bs := strings.Split(b, ".")
	for i := 0; i < len(as) && i < len(bs); i++ {
		x, y := as[i], bs[i]
		xn, xerr := strconv.ParseUint(x, 10, 64)
		yn, yerr := strconv.ParseUint(y, 10, 64)
		switch {
		case xerr == nil && yerr == nil:
			if xn != yn {
				if xn < yn {
					return -1
				}
				return 1
			}
		case xerr == nil:
			return -1 // numeric identifiers have lower precedence
		case yerr == nil:
			return 1
		default:
			if x != y {
				if x < y {
					return -1
				}
				return 1
			}
		}
	}
	if len(as) != len(bs) {
		if len(as) < len(bs) {
			return -1
		}
		return 1
	}
	return 0
}

type constraintTerm struct {
	op  string // "^", "~", ">=", "<=", ">", "<", "=", or "" (exact)
	ver SemVer
	any bool
}

// VersionConstraint is a conjunction (comma-separated) of semver range terms.
type VersionConstraint struct {
	Raw   string
	Terms []constraintTerm
}

// ParseConstraint parses constraints such as "1.2.3", "^1.2.0", "~0.4.1",
// ">=1.0.0, <2.0.0" or "*" (any). "^" allows changes that do not modify the
// left-most non-zero component; "~" allows patch-level changes.
func ParseConstraint(s string) (VersionConstraint, error) {
	c := VersionConstraint{Raw: strings.TrimSpace(s)}
	if c.Raw == "" || c.Raw == "*" {
		return c, nil
	}
	for _, part := range strings.Split(c.Raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			return c, fmt.Errorf("empty constraint term")
		}
		if part == "*" {
			c.Terms = append(c.Terms, constraintTerm{any: true})
			continue
		}
		op := ""
		for _, cand := range []string{">=", "<=", "==", "^", "~", ">", "<", "="} {
			if strings.HasPrefix(part, cand) {
				op = cand
				part = strings.TrimSpace(part[len(cand):])
				break
			}
		}
		v, err := ParseSemVer(part)
		if err != nil {
			return c, fmt.Errorf("invalid constraint term %q: %v", part, err)
		}
		if op == "==" {
			op = "="
		}
		c.Terms = append(c.Terms, constraintTerm{op: op, ver: v})
	}
	return c, nil
}

// Match reports whether v satisfies the constraint.
func (c VersionConstraint) Match(v SemVer) bool {
	for _, t := range c.Terms {
		if t.any {
			continue
		}
		cmp := CompareSemVer(v, t.ver)
		switch t.op {
		case "", "=":
			if cmp != 0 {
				return false
			}
		case ">=":
			if cmp < 0 {
				return false
			}
		case "<=":
			if cmp > 0 {
				return false
			}
		case ">":
			if cmp <= 0 {
				return false
			}
		case "<":
			if cmp >= 0 {
				return false
			}
		case "^":
			if cmp < 0 {
				return false
			}
			var upper SemVer
			switch {
			case t.ver.Major > 0:
				upper = SemVer{Major: t.ver.Major + 1}
			case t.ver.Minor > 0:
				upper = SemVer{Minor: t.ver.Minor + 1}
			default:
				upper = SemVer{Patch: t.ver.Patch + 1}
			}
			if CompareSemVer(v, upper) >= 0 {
				return false
			}
		case "~":
			if cmp < 0 {
				return false
			}
			upper := SemVer{Major: t.ver.Major, Minor: t.ver.Minor + 1}
			if CompareSemVer(v, upper) >= 0 {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// ---------------- lu.lock ----------------

// LockPackage records one resolved dependency in lu.lock.
type LockPackage struct {
	Name    string
	Source  string // "path:<spec>" or "git:<url>#<ref>"
	Version string
	Commit  string // full git commit for git deps, empty for path deps
	Digest  string // "sha256:<hex>" of the installed package files
}

// LockFile is the parsed lu.lock file.
type LockFile struct {
	Version  int
	Packages []LockPackage // sorted by Name
}

// Lookup returns the locked package with the given name.
func (l *LockFile) Lookup(name string) (LockPackage, bool) {
	if l == nil {
		return LockPackage{}, false
	}
	for _, p := range l.Packages {
		if p.Name == name {
			return p, true
		}
	}
	return LockPackage{}, false
}

// ParseLock parses the deterministic lu.lock format emitted by FormatLock.
func ParseLock(src string) (*LockFile, error) {
	lf := &LockFile{Version: 1}
	var cur *LockPackage
	lines := strings.Split(src, "\n")
	flush := func() {
		if cur != nil {
			lf.Packages = append(lf.Packages, *cur)
			cur = nil
		}
	}
	for ln, raw := range lines {
		line := strings.TrimSpace(strings.TrimRight(raw, "\r"))
		lineNo := ln + 1
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if line == "[[package]]" {
			flush()
			cur = &LockPackage{}
			continue
		}
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			return nil, fmt.Errorf("lu.lock line %d: expected key = value", lineNo)
		}
		key := strings.TrimSpace(line[:eq])
		val := strings.TrimSpace(line[eq+1:])
		if !strings.HasPrefix(val, "\"") {
			n, err := strconv.Atoi(val)
			if err != nil {
				return nil, fmt.Errorf("lu.lock line %d: invalid value", lineNo)
			}
			if key == "version" {
				lf.Version = n
			}
			continue
		}
		fv, rest, err := parseManifestString(val)
		if err != nil || strings.TrimSpace(rest) != "" {
			return nil, fmt.Errorf("lu.lock line %d: invalid string value", lineNo)
		}
		if cur == nil {
			return nil, fmt.Errorf("lu.lock line %d: field %q outside [[package]]", lineNo, key)
		}
		switch key {
		case "name":
			cur.Name = fv
		case "source":
			cur.Source = fv
		case "version":
			cur.Version = fv
		case "commit":
			cur.Commit = fv
		case "digest":
			cur.Digest = fv
		default:
			return nil, fmt.Errorf("lu.lock line %d: unknown field %q", lineNo, key)
		}
	}
	flush()
	sort.Slice(lf.Packages, func(i, j int) bool { return lf.Packages[i].Name < lf.Packages[j].Name })
	return lf, nil
}

// FormatLock renders a lock file deterministically (sorted by package name).
func FormatLock(lf *LockFile) string {
	var sb strings.Builder
	sb.WriteString("# lu.lock - generated by lucc install. Deterministic; do not edit by hand.\n")
	sb.WriteString("version = 1\n")
	pkgs := append([]LockPackage(nil), lf.Packages...)
	sort.Slice(pkgs, func(i, j int) bool { return pkgs[i].Name < pkgs[j].Name })
	for _, p := range pkgs {
		sb.WriteString("\n[[package]]\n")
		fmt.Fprintf(&sb, "name = \"%s\"\n", escapeManifestString(p.Name))
		fmt.Fprintf(&sb, "source = \"%s\"\n", escapeManifestString(p.Source))
		fmt.Fprintf(&sb, "version = \"%s\"\n", escapeManifestString(p.Version))
		fmt.Fprintf(&sb, "commit = \"%s\"\n", escapeManifestString(p.Commit))
		fmt.Fprintf(&sb, "digest = \"%s\"\n", escapeManifestString(p.Digest))
	}
	return sb.String()
}

// ---------------- install / sync ----------------

// PackagesDir returns the managed package directory for a project root.
func PackagesDir(rootDir string) string { return filepath.Join(rootDir, ".lu", "packages") }

// InjectManifestIntoProject loads <dir>/lu.project when present and resolves
// path dependencies relative to the project root. Used by LoadProject.
func loadProjectManifest(dir string) (*Manifest, error) {
	return LoadManifest(dir, true)
}

type resolvedPkg struct {
	Name     string
	Source   string // display spec from the manifest that first resolved it
	Identity string // canonical source identity (absolute/case-folded)
	Version  string
	Commit   string
	Digest   string
}

type installCtx struct {
	rootDir  string
	pkgDir   string // staging directory used while resolving
	finalDir string // real .lu/packages destination
	cacheDir string
	lock     *LockFile
	update   bool
	resolved map[string]*resolvedPkg // key: folded dependency name
	visiting map[string]int          // key: folded dependency name
	origins  map[string]bool         // canonical paths currently being resolved
	stack    []string
}

// foldDepCase reports whether dependency names must be compared
// case-insensitively because the default filesystem is (Windows/macOS).
func foldDepCase(goos string) bool {
	return goos == "windows" || goos == "darwin"
}

func depNameKey(name string) string {
	if foldDepCase(runtime.GOOS) {
		return strings.ToLower(name)
	}
	return name
}

// canonicalDependencyPath resolves p to an absolute, symlink-resolved, cleaned
// path (falling back to a cleaned absolute path when it does not exist yet).
func canonicalDependencyPath(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		abs = p
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	return filepath.Clean(abs)
}

// canonicalDepKey returns the case-folded path key used for identity/cycle
// checks.
func canonicalDepKey(p string) string {
	key := filepath.ToSlash(canonicalDependencyPath(p))
	if foldDepCase(runtime.GOOS) {
		key = strings.ToLower(key)
	}
	return key
}

// describeDepSource renders a dependency source for conflict diagnostics,
// including the resolved canonical location when it differs from the display
// spec (two different directories can share the same relative path text).
func describeDepSource(display, identity string) string {
	if strings.HasPrefix(identity, "path:") {
		return fmt.Sprintf("%s (-> %s)", display, strings.TrimPrefix(identity, "path:"))
	}
	return display
}

// dependencyIdentity returns the canonical identity used to compare dependency
// sources. Display specs (relative manifest paths) are kept separately for
// lu.lock and error messages.
func dependencyIdentity(dep Dependency, originDir string) string {
	if dep.Path != "" {
		p := dep.Path
		if !filepath.IsAbs(p) {
			p = filepath.Join(originDir, p)
		}
		key := filepath.ToSlash(canonicalDependencyPath(p))
		if foldDepCase(runtime.GOOS) {
			key = strings.ToLower(key)
		}
		return "path:" + key
	}
	u := dep.Git
	if !looksLikeRemoteURL(u) {
		p := u
		if !filepath.IsAbs(p) {
			p = filepath.Join(originDir, p)
		}
		u = filepath.ToSlash(canonicalDependencyPath(p))
		if foldDepCase(runtime.GOOS) {
			u = strings.ToLower(u)
		}
	}
	s := "git:" + u
	switch {
	case dep.Tag != "":
		s += "#tag=" + dep.Tag
	case dep.Branch != "":
		s += "#branch=" + dep.Branch
	case dep.Rev != "":
		s += "#rev=" + dep.Rev
	}
	return s
}

func (c *installCtx) lockEntryFor(name, source string) (LockPackage, bool) {
	if c.update || c.lock == nil {
		return LockPackage{}, false
	}
	lp, ok := c.lock.Lookup(name)
	if !ok || lp.Source != source {
		return LockPackage{}, false
	}
	return lp, true
}

// InstallProject resolves lu.project dependencies, materializes them into
// <dir>/.lu/packages/<name>, and writes a deterministic lu.lock. When update
// is false an existing lu.lock is honored: git dependencies pinned in the
// lock stay at their locked commit as long as their manifest source/ref is
// unchanged. Path dependencies are always refreshed from their source folder.
func InstallProject(dir string, update bool) (*LockFile, error) {
	absRoot, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if st, err := os.Stat(absRoot); err == nil && !st.IsDir() {
		absRoot = filepath.Dir(absRoot)
	}
	manifest, err := LoadManifest(absRoot, false)
	if err != nil {
		return nil, err
	}
	finalDir := PackagesDir(absRoot)
	luDir := filepath.Dir(finalDir)
	if err := os.MkdirAll(luDir, 0o755); err != nil {
		return nil, err
	}
	// Resolve and materialize the whole graph into a staging directory first.
	// The live .lu/packages tree and lu.lock are only replaced after every
	// dependency validated, so a failed install cannot leave incompatible
	// package contents next to an old lock.
	stageDir, err := os.MkdirTemp(luDir, "install-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(stageDir)
	ctx := &installCtx{
		rootDir:  absRoot,
		pkgDir:   stageDir,
		finalDir: finalDir,
		cacheDir: filepath.Join(absRoot, ".lu", "cache", "git"),
		update:   update,
		resolved: map[string]*resolvedPkg{},
		visiting: map[string]int{},
		origins:  map[string]bool{},
	}
	ctx.origins[canonicalDepKey(absRoot)] = true
	if !update {
		if data, err := os.ReadFile(filepath.Join(absRoot, LockFileName)); err == nil {
			lf, perr := ParseLock(string(data))
			if perr != nil {
				return nil, perr
			}
			ctx.lock = lf
		}
	}
	if err := ctx.resolveManifest(manifest, absRoot); err != nil {
		return nil, err
	}
	lf := &LockFile{Version: 1}
	byName := make([]*resolvedPkg, 0, len(ctx.resolved))
	for _, rp := range ctx.resolved {
		byName = append(byName, rp)
	}
	sort.Slice(byName, func(i, j int) bool { return byName[i].Name < byName[j].Name })
	for _, rp := range byName {
		lf.Packages = append(lf.Packages, LockPackage{
			Name: rp.Name, Source: rp.Source, Version: rp.Version, Commit: rp.Commit, Digest: rp.Digest,
		})
	}
	lockPath := filepath.Join(absRoot, LockFileName)
	if err := commitInstall(stageDir, finalDir, lockPath, FormatLock(lf)); err != nil {
		return nil, err
	}
	return lf, nil
}

func (c *installCtx) resolveManifest(m *Manifest, originDir string) error {
	for _, dep := range m.Deps {
		if err := c.resolveDep(dep, originDir); err != nil {
			return err
		}
	}
	return nil
}

// writeFileAtomic replaces path with data using a temporary file in the same
// directory and a rename, so readers never observe a partially written file.
func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".lu-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		tmp.Close()
		os.Remove(tmpName)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return err
	}
	return nil
}

// commitInstall swaps the staged packages into the live packages directory and
// then writes lu.lock. Existing packages are moved aside first so any failure
// can restore the previous tree; the lock is only replaced after the packages
// are in place.
func commitInstall(stageDir, pkgDir, lockPath, lockData string) error {
	parent := filepath.Dir(pkgDir)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	backupDir, err := os.MkdirTemp(parent, "packages-backup-*")
	if err != nil {
		return err
	}
	var oldNames, newNames []string
	restore := func() {
		for _, name := range newNames {
			_ = os.RemoveAll(filepath.Join(pkgDir, name))
		}
		for _, name := range oldNames {
			_ = os.Rename(filepath.Join(backupDir, name), filepath.Join(pkgDir, name))
		}
		_ = os.RemoveAll(backupDir)
	}
	if entries, rerr := os.ReadDir(pkgDir); rerr == nil {
		for _, e := range entries {
			name := e.Name()
			if err := os.Rename(filepath.Join(pkgDir, name), filepath.Join(backupDir, name)); err != nil {
				restore()
				return err
			}
			oldNames = append(oldNames, name)
		}
	} else if !os.IsNotExist(rerr) {
		_ = os.RemoveAll(backupDir)
		return rerr
	}
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		restore()
		return err
	}
	entries, err := os.ReadDir(stageDir)
	if err != nil {
		restore()
		return err
	}
	for _, e := range entries {
		name := e.Name()
		if err := os.Rename(filepath.Join(stageDir, name), filepath.Join(pkgDir, name)); err != nil {
			restore()
			return err
		}
		newNames = append(newNames, name)
	}
	if err := writeFileAtomic(lockPath, []byte(lockData), 0o644); err != nil {
		restore()
		return err
	}
	return os.RemoveAll(backupDir)
}

func (c *installCtx) resolveDep(dep Dependency, originDir string) error {
	if err := ValidateDependency(&dep); err != nil {
		return err
	}
	_, displaySource := dependencySourceStrings(dep)
	identity := dependencyIdentity(dep, originDir)
	nameKey := depNameKey(dep.Name)
	if c.visiting[nameKey] == 1 {
		chain := append(append([]string{}, c.stack...), dep.Name)
		return fmt.Errorf("cyclic dependency: %s", strings.Join(chain, " -> "))
	}
	if rp, ok := c.resolved[nameKey]; ok {
		if rp.Identity != identity {
			if foldDepCase(runtime.GOOS) && strings.EqualFold(rp.Name, dep.Name) && rp.Name != dep.Name {
				return fmt.Errorf("dependency name conflict for %q: %q and %q differ only by case on a case-insensitive filesystem", dep.Name, rp.Name, dep.Name)
			}
			return fmt.Errorf("dependency name conflict for %q: %s vs %s", dep.Name, describeDepSource(rp.Source, rp.Identity), describeDepSource(displaySource, identity))
		}
		if rp.Name != dep.Name {
			return fmt.Errorf("dependency name conflict for %q: %q and %q differ only by case on a case-insensitive filesystem", dep.Name, rp.Name, dep.Name)
		}
		// Already resolved to the same canonical source (diamond dependency);
		// still verify version constraint.
		if dep.Version != "" {
			v, err := ParseSemVer(rp.Version)
			if err != nil {
				return fmt.Errorf("dependency %q: installed version %q is not valid semver: %v", dep.Name, rp.Version, err)
			}
			con, err := ParseConstraint(dep.Version)
			if err != nil {
				return fmt.Errorf("dependency %q: %v", dep.Name, err)
			}
			if !con.Match(v) {
				return fmt.Errorf("dependency %q: version %s does not satisfy %q", dep.Name, rp.Version, dep.Version)
			}
		}
		return nil
	}
	dest := filepath.Join(c.pkgDir, dep.Name)
	var commit, childOrigin string
	if dep.Path != "" {
		src := dep.Path
		if !filepath.IsAbs(src) {
			src = filepath.Join(originDir, src)
		}
		src = filepath.Clean(src)
		st, err := os.Stat(src)
		if err != nil || !st.IsDir() {
			return fmt.Errorf("dependency %q: path %q does not exist or is not a directory", dep.Name, src)
		}
		if c.origins[canonicalDepKey(src)] {
			chain := append(append([]string{}, c.stack...), dep.Name)
			return fmt.Errorf("cyclic dependency: %s", strings.Join(chain, " -> "))
		}
		finalDest := filepath.Join(c.finalDir, dep.Name)
		if sameFilePath(canonicalDependencyPath(src), canonicalDependencyPath(finalDest)) {
			return fmt.Errorf("dependency %q: source and destination are the same directory (%s)", dep.Name, src)
		}
		if err := copyDir(src, dest); err != nil {
			return fmt.Errorf("dependency %q: %v", dep.Name, err)
		}
		childOrigin = src
	} else {
		url := dep.Git
		if !looksLikeRemoteURL(url) {
			p := url
			if !filepath.IsAbs(p) {
				p = filepath.Join(originDir, p)
			}
			if st, err := os.Stat(p); err == nil && st.IsDir() {
				url = filepath.Clean(p)
			}
		}
		cacheDir := c.gitCacheDir(url)
		if err := ensureGitMirror(url, cacheDir); err != nil {
			return fmt.Errorf("dependency %q: %v", dep.Name, err)
		}
		locked, hasLock := c.lockEntryFor(dep.Name, displaySource)
		commit = ""
		if hasLock && locked.Commit != "" && gitCommitExists(cacheDir, locked.Commit) {
			commit = locked.Commit
		}
		if commit == "" {
			var err error
			commit, err = resolveGitCommit(cacheDir, dep)
			if err != nil {
				return fmt.Errorf("dependency %q: %v", dep.Name, err)
			}
		}
		if err := extractGitArchive(cacheDir, commit, dest); err != nil {
			return fmt.Errorf("dependency %q: %v", dep.Name, err)
		}
		childOrigin = dest
	}
	depManifest, err := LoadManifest(dest, true)
	if err != nil {
		return fmt.Errorf("dependency %q: %v", dep.Name, err)
	}
	version := ""
	if depManifest != nil {
		version = depManifest.Version
	}
	if dep.Version != "" {
		if version == "" {
			return fmt.Errorf("dependency %q: version constraint %q given but the dependency has no version in its lu.project", dep.Name, dep.Version)
		}
		v, err := ParseSemVer(version)
		if err != nil {
			return fmt.Errorf("dependency %q: invalid version %q in its lu.project: %v", dep.Name, version, err)
		}
		con, err := ParseConstraint(dep.Version)
		if err != nil {
			return fmt.Errorf("dependency %q: %v", dep.Name, err)
		}
		if !con.Match(v) {
			return fmt.Errorf("dependency %q: version %s does not satisfy %q", dep.Name, version, dep.Version)
		}
	}
	digest, err := hashDir(dest)
	if err != nil {
		return err
	}
	rp := &resolvedPkg{Name: dep.Name, Source: displaySource, Identity: identity, Version: version, Commit: commit, Digest: digest}
	c.resolved[nameKey] = rp
	if depManifest == nil || len(depManifest.Deps) == 0 {
		return nil
	}
	c.visiting[nameKey] = 1
	c.stack = append(c.stack, dep.Name)
	if childOrigin != "" {
		originKey := canonicalDepKey(childOrigin)
		c.origins[originKey] = true
		defer delete(c.origins, originKey)
	}
	err = c.resolveManifest(depManifest, childOrigin)
	c.stack = c.stack[:len(c.stack)-1]
	c.visiting[nameKey] = 2
	if err != nil {
		return err
	}
	return nil
}

// dependencySourceStrings returns the manifest-relative spec and the canonical
// lock source string for a dependency. The lock source encodes the manifest
// reference (path spec or git url + ref) so that changing tag/branch/rev
// invalidates the locked pin.
func dependencySourceStrings(dep Dependency) (string, string) {
	if dep.Path != "" {
		return "path:" + filepath.ToSlash(dep.Path), "path:" + filepath.ToSlash(dep.Path)
	}
	s := "git:" + dep.Git
	switch {
	case dep.Tag != "":
		s += "#tag=" + dep.Tag
	case dep.Branch != "":
		s += "#branch=" + dep.Branch
	case dep.Rev != "":
		s += "#rev=" + dep.Rev
	}
	return s, s
}

func looksLikeRemoteURL(s string) bool {
	ls := strings.ToLower(s)
	if strings.Contains(ls, "://") {
		return true
	}
	if strings.HasPrefix(ls, "git@") || strings.HasPrefix(ls, "ssh:") {
		return true
	}
	// scp-like "host:path" syntax (but not a Windows drive letter).
	if i := strings.IndexByte(s, ':'); i > 1 && !strings.ContainsAny(s[:i], `/\`) {
		return true
	}
	return false
}

func (c *installCtx) gitCacheDir(url string) string {
	h := sha256.Sum256([]byte(url))
	return filepath.Join(c.cacheDir, hex.EncodeToString(h[:8]))
}

func runGit(args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	if err != nil {
		return out.String(), fmt.Errorf("git %s failed: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(out.String()))
	}
	return out.String(), nil
}

func ensureGitMirror(url, dir string) error {
	if st, err := os.Stat(filepath.Join(dir, "HEAD")); err == nil && !st.IsDir() {
		out, err := runGit("--git-dir", dir, "remote", "update", "--prune")
		if err != nil {
			return fmt.Errorf("updating git cache for %s: %v", url, err)
		}
		_ = out
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return err
	}
	_ = os.RemoveAll(dir)
	if _, err := runGit("clone", "--mirror", "--quiet", url, dir); err != nil {
		return fmt.Errorf("cloning git dependency %s: %v", url, err)
	}
	return nil
}

func gitCommitExists(cacheDir, commit string) bool {
	cmd := exec.Command("git", "--git-dir", cacheDir, "cat-file", "-e", commit+"^{commit}")
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	return cmd.Run() == nil
}

func resolveGitCommit(cacheDir string, dep Dependency) (string, error) {
	ref := "HEAD^{commit}"
	switch {
	case dep.Tag != "":
		ref = "refs/tags/" + dep.Tag + "^{commit}"
	case dep.Branch != "":
		ref = "refs/heads/" + dep.Branch + "^{commit}"
	case dep.Rev != "":
		ref = dep.Rev + "^{commit}"
	}
	out, err := runGit("--git-dir", cacheDir, "rev-parse", "--verify", "--quiet", ref)
	if err != nil {
		return "", fmt.Errorf("cannot resolve git reference %q: %v", strings.TrimSuffix(ref, "^{commit}"), err)
	}
	commit := strings.TrimSpace(out)
	if commit == "" {
		return "", fmt.Errorf("cannot resolve git reference %q", strings.TrimSuffix(ref, "^{commit}"))
	}
	return commit, nil
}

func extractGitArchive(cacheDir, commit, dest string) error {
	cmd := exec.Command("git", "--git-dir", cacheDir, "archive", "--format=tar", commit)
	var out bytes.Buffer
	var errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git archive %s failed: %v: %s", commit, err, strings.TrimSpace(errb.String()))
	}
	if err := os.RemoveAll(dest); err != nil {
		return err
	}
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	tr := tar.NewReader(&out)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("reading git archive: %v", err)
		}
		name := filepath.FromSlash(hdr.Name)
		clean := filepath.Clean(name)
		if clean == "." {
			continue
		}
		if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			return fmt.Errorf("git archive contains unsafe path %q", hdr.Name)
		}
		target := filepath.Join(dest, clean)
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			mode := os.FileMode(0o644)
			if hdr.Mode&0o111 != 0 {
				mode = 0o755
			}
			f, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
			if err != nil {
				return err
			}
			if _, err := io.Copy(f, tr); err != nil {
				f.Close()
				return err
			}
			if err := f.Close(); err != nil {
				return err
			}
		case tar.TypeSymlink:
			// Symlinks are skipped for safety/portability of package contents.
		case tar.TypeXGlobalHeader, tar.TypeXHeader:
		}
	}
	return nil
}

// copyDir copies regular files from src to dst, skipping VCS/managed dirs
// (.git, .lu) and lu.lock. Existing dst is replaced. Overlapping source and
// destination directories are rejected before anything is deleted.
func copyDir(src, dst string) error {
	absSrc := canonicalDependencyPath(src)
	absDst := canonicalDependencyPath(dst)
	if sameFilePath(absSrc, absDst) {
		return fmt.Errorf("source and destination are the same directory")
	}
	if pathContains(absSrc, absDst) {
		return fmt.Errorf("destination %q is inside source directory %q", dst, src)
	}
	if pathContains(absDst, absSrc) {
		return fmt.Errorf("source directory %q is inside destination %q", src, dst)
	}
	if err := os.RemoveAll(dst); err != nil {
		return err
	}
	return filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, rerr := filepath.Rel(src, path)
		if rerr != nil {
			return rerr
		}
		if rel == "." {
			return os.MkdirAll(dst, 0o755)
		}
		base := filepath.Base(path)
		if info.IsDir() {
			if base == ".git" || base == ".lu" || base == "node_modules" {
				return filepath.SkipDir
			}
			return os.MkdirAll(filepath.Join(dst, rel), 0o755)
		}
		if rel == LockFileName {
			return nil
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		out := filepath.Join(dst, rel)
		if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
			return err
		}
		mode := os.FileMode(0o644)
		if info.Mode()&0o111 != 0 {
			mode = 0o755
		}
		return os.WriteFile(out, data, mode)
	})
}

// sameFilePath compares two cleaned absolute paths, folding case on
// case-insensitive filesystems.
func sameFilePath(a, b string) bool {
	if foldDepCase(runtime.GOOS) {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// pathContains reports whether child is strictly inside parent.
func pathContains(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil || rel == "." || filepath.IsAbs(rel) {
		return false
	}
	sep := string(filepath.Separator)
	return rel != ".." && !strings.HasPrefix(rel, ".."+sep)
}

// hashDir computes a deterministic content digest over the regular files of a
// package directory (excluding .git, .lu and lu.lock).
func hashDir(dir string) (string, error) {
	var files []string
	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, rerr := filepath.Rel(dir, path)
		if rerr != nil {
			return rerr
		}
		if rel == "." {
			return nil
		}
		if info.IsDir() {
			base := filepath.Base(path)
			if base == ".git" || base == ".lu" {
				return filepath.SkipDir
			}
			return nil
		}
		if !info.Mode().IsRegular() || rel == LockFileName {
			return nil
		}
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return "", err
	}
	sort.Strings(files)
	h := sha256.New()
	for _, rel := range files {
		data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil {
			return "", err
		}
		fmt.Fprintf(h, "%s\x00%d\x00", rel, len(data))
		h.Write(data)
		h.Write([]byte{0})
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), nil
}

// ---------------- add / remove ----------------

// FindProjectRoot finds the directory containing lu.project by walking up from
// start (a file is resolved to its directory first).
func FindProjectRoot(start string) (string, error) {
	abs, err := filepath.Abs(start)
	if err != nil {
		return "", err
	}
	if st, err := os.Stat(abs); err == nil && !st.IsDir() {
		abs = filepath.Dir(abs)
	}
	dir := abs
	for {
		if st, err := os.Stat(filepath.Join(dir, ManifestFileName)); err == nil && !st.IsDir() {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("no %s found in %s or any parent directory", ManifestFileName, abs)
		}
		dir = parent
	}
}

// AddDependency adds (or replaces) a dependency in <dir>/lu.project and runs
// an install. Relative path dependencies are stored relative to the project
// directory. The manifest write is rolled back when the install fails.
func AddDependency(dir string, dep Dependency, update bool) (*LockFile, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	m, err := LoadManifest(abs, false)
	if err != nil {
		return nil, err
	}
	if err := ValidateDependency(&dep); err != nil {
		return nil, err
	}
	if dep.Path != "" {
		p := dep.Path
		if filepath.IsAbs(p) {
			if rel, rerr := filepath.Rel(abs, p); rerr == nil {
				p = rel
			}
		}
		dep.Path = filepath.ToSlash(filepath.Clean(p))
	}
	replaced := false
	for i := range m.Deps {
		if depNameKey(m.Deps[i].Name) == depNameKey(dep.Name) {
			if m.Deps[i].Name != dep.Name {
				return nil, fmt.Errorf("dependency name %q conflicts with %q (names differ only by case on a case-insensitive filesystem)", dep.Name, m.Deps[i].Name)
			}
			m.Deps[i] = dep
			replaced = true
			break
		}
	}
	if !replaced {
		m.Deps = append(m.Deps, dep)
	}
	sort.Slice(m.Deps, func(i, j int) bool { return m.Deps[i].Name < m.Deps[j].Name })
	return installWithManifest(abs, m, update)
}

// RemoveDependency removes a dependency from lu.project, uninstalls it from
// .lu/packages, and rewrites lu.lock. The manifest write is rolled back when
// the install fails.
func RemoveDependency(dir, name string, update bool) (*LockFile, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	m, err := LoadManifest(abs, false)
	if err != nil {
		return nil, err
	}
	key := depNameKey(name)
	found := false
	out := m.Deps[:0]
	for _, d := range m.Deps {
		if depNameKey(d.Name) == key {
			found = true
			continue
		}
		out = append(out, d)
	}
	if !found {
		return nil, fmt.Errorf("dependency %q is not listed in %s", name, ManifestPath(abs))
	}
	m.Deps = out
	return installWithManifest(abs, m, update)
}

// installWithManifest atomically writes the manifest, installs the graph, and
// restores the previous manifest bytes (and leaves packages/lock untouched)
// if the install fails.
func installWithManifest(abs string, m *Manifest, update bool) (*LockFile, error) {
	manifestPath := ManifestPath(abs)
	old, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil, err
	}
	if err := writeFileAtomic(manifestPath, []byte(FormatManifest(m)), 0o644); err != nil {
		return nil, err
	}
	lf, ierr := InstallProject(abs, update)
	if ierr == nil {
		return lf, nil
	}
	if rerr := writeFileAtomic(manifestPath, old, 0o644); rerr != nil {
		return nil, fmt.Errorf("%v (also failed to restore %s: %v)", ierr, ManifestFileName, rerr)
	}
	return nil, ierr
}
