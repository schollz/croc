package croc

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	log "github.com/schollz/croc/v11/src/logger"
)

// Gitignore matching for `croc send --git`.
//
// Rules are loaded hierarchically from regular `.gitignore` files from the
// enclosing `.git` boundary (or cwd when outside any git repository) down to
// each visited directory. Symlinked `.gitignore` files are skipped, and a
// single leading UTF-8 BOM is stripped before parsing lines, matching git.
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
		if seg == "**" && len(p.segs) > 0 && p.segs[len(p.segs)-1] == "**" {
			continue
		}
		p.segs = append(p.segs, normalizeGitGlob(seg))
	}
	if len(p.segs) > 0 && p.segs[len(p.segs)-1] == "**" {
		// Trailing /** matches entries strictly inside the prefix, not the prefix itself.
		p.segs[len(p.segs)-1] = "*"
		p.segs = append(p.segs, "**")
	}
	return p, true
}

var posixCharClasses = map[string]string{
	"alnum":  "0-9A-Za-z",
	"alpha":  "A-Za-z",
	"blank":  " \t",
	"cntrl":  "\x00-\x1f\x7f",
	"digit":  "0-9",
	"graph":  "!-~",
	"lower":  "a-z",
	"print":  " -~",
	"punct":  "!-/:-@[-`{-~",
	"space":  "\t-\r ",
	"upper":  "A-Z",
	"xdigit": "0-9A-Fa-f",
}

// normalizeGitGlob translates gitignore character-class syntax ([!...], POSIX
// classes like [:digit:], leading ] or literal -) into path.Match syntax.
func normalizeGitGlob(s string) string {
	if !strings.ContainsRune(s, '[') {
		return s
	}
	rs, b := []rune(s), strings.Builder{}
	atom := func(i int, esc bool) int {
		if rs[i] == '\\' && i+1 < len(rs) {
			b.WriteByte('\\')
			i++
		} else if esc && (rs[i] == ']' || rs[i] == '-') {
			b.WriteByte('\\')
		}
		b.WriteRune(rs[i])
		return i
	}
	for i := 0; i < len(rs); i++ {
		if rs[i] != '[' {
			i = atom(i, false)
			continue
		}
		b.WriteByte('[')
		if i++; i < len(rs) && (rs[i] == '!' || rs[i] == '^') {
			b.WriteByte('^')
			i++
		}
		for first := true; i < len(rs); i++ {
			if !first && rs[i] == ']' {
				b.WriteByte(']')
				break
			}
			first = false
			if rs[i] == '[' && i+1 < len(rs) && rs[i+1] == ':' {
				end := -1
				for j := i + 2; j+1 < len(rs); j++ {
					if rs[j] == ':' && rs[j+1] == ']' {
						end = j
						break
					}
				}
				if end >= 0 {
					expanded, ok := posixCharClasses[string(rs[i+2:end])]
					if !ok {
						return "["
					}
					b.WriteString(expanded)
					i = end + 1
					continue
				}
			}
			i = atom(i, true)
			if i+2 < len(rs) && rs[i+1] == '-' && rs[i+2] != ']' {
				b.WriteByte('-')
				i = atom(i+2, true)
			}
		}
	}
	return b.String()
}

func matchSegments(pSegs, tSegs []string) bool {
	pi, ti, starP, starT := 0, 0, -1, 0
	for ti < len(tSegs) {
		if pi < len(pSegs) && pSegs[pi] == "**" {
			starP, starT = pi, ti
			pi++
			continue
		}
		if pi < len(pSegs) {
			if ok, _ := path.Match(pSegs[pi], tSegs[ti]); ok {
				pi++
				ti++
				continue
			}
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
// the nearest enclosing .git root, or bounded to cwd outside any git repo.
func (c *gitIgnoreCache) ancestorDirs(abs, cwd string) []string {
	var dirs []string
	for cur := filepath.Dir(abs); cur != abs; cur = filepath.Dir(cur) {
		dirs = append(dirs, cur)
		if c.hasGitMarker(cur) {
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
			if isRepoRoot {
				ancestors = nil
			}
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
		reset := path != dir && cache.hasGitMarker(path)
		rule, ruleErr := cache.ruleFor(path)
		if ruleErr != nil {
			return ruleErr
		}
		if reset || rule != nil {
			frames = append(frames, frame{dir: path, saved: active})
			if reset {
				active = nil
			}
			if rule != nil {
				active = append(active[:len(active):len(active)], rule)
			}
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
