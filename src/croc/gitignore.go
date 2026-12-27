package croc

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	log "github.com/schollz/croc/v11/src/logger"
)

// Gitignore matching for `croc send --git`.
//
// Rules are loaded hierarchically from regular `.gitignore` files from the
// enclosing `.git` boundary (or cwd when outside any git repository) down to
// each visited directory, keeping parent rules active across nested `.git`
// repositories (matching `git check-ignore` from the parent repository).
// Symlinked `.gitignore` files are skipped, a single leading UTF-8 BOM is
// stripped before parsing lines, and segment wildcards (`*`, `?`, `[...]`,
// `**`/`***`) match raw bytes to align with git's `wildmatch`.
//
// Intentional differences from `git check-ignore`:
//   - Case sensitivity (`core.ignorecase=true`): croc does not read `.git/config`
//     or global/system git configuration, so patterns are always matched
//     case-sensitively. When `core.ignorecase=true` is set (including git's
//     default on case-insensitive macOS/Windows filesystems), `git check-ignore`
//     matches patterns and negations case-insensitively (e.g. `*.log` ignores
//     `UPPER.LOG`, `build/` ignores `BUILD/out.txt`, and `!KEEP.log` un-ignores
//     `keep.log`), whereas croc requires exact case matches.
//   - Other git ignore sources and index state: croc only evaluates `.gitignore`
//     files on disk; it does not read `.git/info/exclude`, `core.excludesFile`,
//     or the git index (so tracked files matching a `.gitignore` rule are still
//     excluded).
var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

type gitIgnorePattern struct {
	negate, dirOnly bool
	segs            []string
}

func parseGitIgnorePatterns(data []byte) []gitIgnorePattern {
	data = bytes.TrimPrefix(data, utf8BOM)
	var patterns []gitIgnorePattern
	for line := range strings.SplitSeq(string(data), "\n") {
		if p, ok := parseGitIgnorePattern(line); ok {
			patterns = append(patterns, p)
		}
	}
	return patterns
}

func parseGitIgnorePattern(line string) (gitIgnorePattern, bool) {
	line = strings.TrimRight(line, "\r")
	if line == "" || line[0] == '#' {
		return gitIgnorePattern{}, false
	}
	// Strip unescaped trailing ASCII spaces per gitignore(5).
	for len(line) > 0 && line[len(line)-1] == ' ' {
		bs := 0
		for i := len(line) - 2; i >= 0 && line[i] == '\\'; i-- {
			bs++
		}
		if bs%2 == 1 {
			break
		}
		line = line[:len(line)-1]
	}
	var p gitIgnorePattern
	line, p.negate = strings.CutPrefix(line, "!")
	line, p.dirOnly = strings.CutSuffix(line, "/")
	if line == "" {
		return gitIgnorePattern{}, false
	}
	if !strings.Contains(line, "/") {
		line = "**/" + line
	} else if line = strings.TrimPrefix(line, "/"); line == "" {
		return gitIgnorePattern{}, false
	}
	for seg := range strings.SplitSeq(line, "/") {
		if isDoubleStarSeg(seg) {
			seg = "**"
			if len(p.segs) > 0 && p.segs[len(p.segs)-1] == "**" {
				continue
			}
		}
		p.segs = append(p.segs, seg)
	}
	if len(p.segs) > 0 && p.segs[len(p.segs)-1] == "**" {
		// Trailing /** matches entries strictly inside the prefix, not the prefix itself.
		p.segs[len(p.segs)-1] = "*"
		p.segs = append(p.segs, "**")
	}
	return p, true
}

func isDoubleStarSeg(seg string) bool {
	return len(seg) >= 2 && strings.Trim(seg, "*") == ""
}

func matchPOSIXClass(class string, b byte) (matched, valid bool) {
	switch class {
	case "alnum":
		return (b >= '0' && b <= '9') || (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z'), true
	case "alpha":
		return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z'), true
	case "blank":
		return b == ' ' || b == '\t', true
	case "cntrl":
		return b <= 0x1f || b == 0x7f, true
	case "digit":
		return b >= '0' && b <= '9', true
	case "graph":
		return b >= '!' && b <= '~', true
	case "lower":
		return b >= 'a' && b <= 'z', true
	case "print":
		return b >= ' ' && b <= '~', true
	case "punct":
		return (b >= '!' && b <= '/') || (b >= ':' && b <= '@') || (b >= '[' && b <= '`') || (b >= '{' && b <= '~'), true
	case "space":
		return b == ' ' || b == '\t' || b == '\n' || b == '\r', true
	case "upper":
		return b >= 'A' && b <= 'Z', true
	case "xdigit":
		return (b >= '0' && b <= '9') || (b >= 'A' && b <= 'F') || (b >= 'a' && b <= 'f'), true
	default:
		return false, false
	}
}

func matchGitCharClass(pat string, pi int, b byte) (matched bool, next int, ok bool) {
	pi++ // skip '['
	negated := false
	if pi < len(pat) && (pat[pi] == '!' || pat[pi] == '^') {
		negated = true
		pi++
	}
	for first := true; pi < len(pat); {
		if !first && pat[pi] == ']' {
			if negated {
				matched = !matched
			}
			return matched, pi + 1, true
		}
		first = false
		if pat[pi] == '[' && pi+1 < len(pat) && pat[pi+1] == ':' {
			if end := strings.Index(pat[pi+2:], ":]"); end >= 0 {
				m, valid := matchPOSIXClass(pat[pi+2:pi+2+end], b)
				if !valid {
					return false, 0, false
				}
				if m {
					matched = true
				}
				pi += 2 + end + 2
				continue
			}
		}
		lo := pat[pi]
		if lo == '\\' {
			pi++
			if pi >= len(pat) {
				return false, 0, false
			}
			lo = pat[pi]
		}
		pi++
		if b == lo {
			matched = true
		}
		if pi+1 < len(pat) && pat[pi] == '-' && pat[pi+1] != ']' {
			pi++ // skip '-'
			hi := pat[pi]
			if hi == '\\' {
				pi++
				if pi >= len(pat) {
					return false, 0, false
				}
				hi = pat[pi]
			}
			pi++
			if b >= lo && b <= hi {
				matched = true
			}
		}
	}
	return false, 0, false
}

// matchGitSegment matches a single path segment byte-by-byte using git's
// wildmatch rules (so `?` and `[...]` match a single byte, not a UTF-8 rune).
func matchGitSegment(pat, name string) bool {
	pi, ni, starP, starN := 0, 0, -1, 0
	for ni < len(name) {
		if pi < len(pat) {
			switch pat[pi] {
			case '*':
				for pi < len(pat) && pat[pi] == '*' {
					pi++
				}
				starP, starN = pi, ni
				continue
			case '?':
				pi++
				ni++
				continue
			case '[':
				matched, next, ok := matchGitCharClass(pat, pi, name[ni])
				if !ok {
					return false
				}
				if matched {
					pi = next
					ni++
					continue
				}
			case '\\':
				if pi+1 >= len(pat) {
					return false
				}
				if pat[pi+1] == name[ni] {
					pi += 2
					ni++
					continue
				}
			default:
				if pat[pi] == name[ni] {
					pi++
					ni++
					continue
				}
			}
		}
		if starP < 0 {
			return false
		}
		starN++
		ni, pi = starN, starP
	}
	for pi < len(pat) && pat[pi] == '*' {
		pi++
	}
	return pi == len(pat)
}

func matchSegments(pSegs, tSegs []string) bool {
	pi, ti, starP, starT := 0, 0, -1, 0
	for ti < len(tSegs) {
		if pi < len(pSegs) && pSegs[pi] == "**" {
			starP, starT = pi, ti
			pi++
			continue
		}
		if pi < len(pSegs) && matchGitSegment(pSegs[pi], tSegs[ti]) {
			pi++
			ti++
			continue
		}
		if starP < 0 {
			return false
		}
		starT++
		ti, pi = starT, starP+1
	}
	for pi < len(pSegs) && pSegs[pi] == "**" {
		pi++
	}
	return pi == len(pSegs)
}

type gitIgnoreRule struct {
	dir      string
	patterns []gitIgnorePattern
}

func (r *gitIgnoreRule) apply(absPath string, isDir, ignored bool) bool {
	relPath, err := filepath.Rel(r.dir, absPath)
	if err != nil || relPath == "." || relPath == ".." || strings.HasPrefix(relPath, ".."+string(os.PathSeparator)) {
		return ignored
	}
	segs := strings.Split(filepath.ToSlash(relPath), "/")
	for _, p := range r.patterns {
		if (!p.dirOnly || isDir) && p.negate == ignored && matchSegments(p.segs, segs) {
			ignored = !p.negate
		}
	}
	return ignored
}

func gitRulesMatch(rules []*gitIgnoreRule, absPath string, isDir bool) bool {
	ignored := false
	for _, rule := range rules {
		ignored = rule.apply(absPath, isDir, ignored)
	}
	return ignored
}

type gitIgnoreCache struct {
	rules   map[string]*gitIgnoreRule
	gitDirs map[string]bool
}

func (c *gitIgnoreCache) ruleFor(dir string) (*gitIgnoreRule, error) {
	if rule, ok := c.rules[dir]; ok {
		return rule, nil
	}
	ignorePath := filepath.Join(dir, ".gitignore")
	var rule *gitIgnoreRule
	// Use Lstat and require a regular file so symlinked `.gitignore` files are
	// skipped rather than followed, matching git.
	if info, err := os.Lstat(ignorePath); err == nil && info.Mode().IsRegular() {
		data, err := os.ReadFile(ignorePath)
		if err != nil {
			return nil, err
		}
		if patterns := parseGitIgnorePatterns(data); len(patterns) > 0 {
			rule = &gitIgnoreRule{dir: dir, patterns: patterns}
		}
	}
	c.rules[dir] = rule
	return rule, nil
}

func (c *gitIgnoreCache) hasGitMarker(dir string) bool {
	if has, ok := c.gitDirs[dir]; ok {
		return has
	}
	_, err := os.Stat(filepath.Join(dir, ".git"))
	c.gitDirs[dir] = err == nil
	return err == nil
}

// ancestorDirs returns directories strictly above abs (outermost first) up to
// the nearest enclosing .git root at or above cwd (when abs is under cwd), or
// bounded to cwd outside any git repo.
func (c *gitIgnoreCache) ancestorDirs(abs, cwd string) []string {
	var dirs []string
	underCwd := cwd != "" && isChild(cwd, abs)
	for cur := filepath.Dir(abs); cur != abs; cur = filepath.Dir(cur) {
		dirs = append(dirs, cur)
		// Keep climbing past nested .git directories strictly below cwd so
		// parent rules stay active for paths targeting nested repositories.
		nestedBelowCwd := underCwd && cur != cwd && isChild(cwd, cur)
		if !nestedBelowCwd && c.hasGitMarker(cur) {
			slices.Reverse(dirs)
			return dirs
		}
		if filepath.Dir(cur) == cur {
			break
		}
	}
	idx := slices.Index(dirs, cwd)
	if idx < 0 {
		return nil
	}
	dirs = dirs[:idx+1]
	slices.Reverse(dirs)
	return dirs
}

func (c *gitIgnoreCache) ancestorRules(abs, cwd string) ([]*gitIgnoreRule, bool, error) {
	var rules []*gitIgnoreRule
	for _, dir := range c.ancestorDirs(abs, cwd) {
		if len(rules) > 0 && gitRulesMatch(rules, dir, true) {
			return nil, true, nil
		}
		rule, err := c.ruleFor(dir)
		if err != nil {
			return nil, false, err
		}
		if rule != nil {
			rules = append(rules, rule)
		}
	}
	return rules, false, nil
}

func collectGitIgnoredPaths(ctx context.Context, paths []string) (map[string]bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ignoredPaths := make(map[string]bool)
	cache := gitIgnoreCache{rules: map[string]*gitIgnoreRule{}, gitDirs: map[string]bool{}}
	cwd, _ := os.Getwd()
	if cwd != "" {
		cwd = filepath.Clean(cwd)
	}
	for _, p := range paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		abs, err := filepath.Abs(p)
		if err != nil {
			return nil, err
		}
		info, statErr := os.Lstat(p)
		if statErr != nil {
			continue
		}
		isDir := info.IsDir()
		isRepoRoot := isDir && cache.hasGitMarker(abs)
		var ancestors []*gitIgnoreRule
		if !(isRepoRoot && abs == cwd) {
			var ancestorIgnored bool
			if ancestors, ancestorIgnored, err = cache.ancestorRules(abs, cwd); err != nil {
				return nil, err
			}
			if ancestorIgnored || gitRulesMatch(ancestors, abs, isDir) {
				ignoredPaths[abs] = true
				continue
			}
		}
		if isDir {
			if err = gitWalk(ctx, abs, ancestors, &cache, ignoredPaths); err != nil {
				return nil, err
			}
		}
	}
	return ignoredPaths, nil
}

func gitWalk(ctx context.Context, dir string, active []*gitIgnoreRule, cache *gitIgnoreCache, files map[string]bool) error {
	type frame struct {
		dir   string
		saved []*gitIgnoreRule
	}
	var frames []frame

	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if err != nil {
			return err
		}
		for len(frames) > 0 && !isChild(frames[len(frames)-1].dir, path) {
			active = frames[len(frames)-1].saved
			frames = frames[:len(frames)-1]
		}
		if path != dir && gitRulesMatch(active, path, info.IsDir()) {
			files[path] = true
			if info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !info.IsDir() {
			return nil
		}
		rule, ruleErr := cache.ruleFor(path)
		if ruleErr != nil {
			return ruleErr
		}
		if rule != nil {
			frames = append(frames, frame{dir: path, saved: active})
			active = append(active[:len(active):len(active)], rule)
		}
		return nil
	})
	if err != nil && !errors.Is(err, context.Canceled) {
		log.Errorf("filepath error")
	}
	return err
}

func isChild(parentPath, childPath string) bool {
	relPath, err := filepath.Rel(parentPath, childPath)
	if err != nil {
		return false
	}
	// Only "." or a component that is exactly ".." (optionally followed by more
	// path segments) means childPath is not under parentPath. A bare HasPrefix
	// on ".." wrongly rejects legitimate children whose name merely starts with
	// ".." (e.g. "..cache"), matching the pathWithin helper in utils.
	return relPath != ".." && !strings.HasPrefix(relPath, ".."+string(os.PathSeparator))
}
