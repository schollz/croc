package croc

import (
	"archive/zip"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestGetFilesInfoNestedGitIgnore verifies hierarchical .gitignore rules,
// negation/re-ignore, sibling/cwd isolation, and .git repository boundaries
// (regression test for https://github.com/schollz/croc/issues/1555).
func TestGetFilesInfoNestedGitIgnore(t *testing.T) {
	collect := func(t *testing.T, cwd string, args []string, zipfolder bool) []string {
		t.Helper()
		t.Chdir(cwd)
		infos, _, _, err := GetFilesInfo(args, zipfolder, true, nil)
		if err != nil {
			t.Fatalf("GetFilesInfo(%v, zip=%v): %v", args, zipfolder, err)
		}
		var got []string
		if !zipfolder {
			for _, fi := range infos {
				got = append(got, fi.FolderRemote+fi.Name)
			}
		} else if len(infos) > 0 {
			zp := filepath.Join(infos[0].FolderSource, infos[0].Name)
			defer os.Remove(zp)
			zr, err := zip.OpenReader(zp)
			if err != nil {
				t.Fatalf("open zip: %v", err)
			}
			defer zr.Close()
			for _, f := range zr.File {
				if !f.FileInfo().IsDir() {
					got = append(got, f.Name)
				}
			}
		}
		slices.Sort(got)
		return got
	}

	type query struct {
		name, chdir string
		args, want  []string
		zip         bool
	}
	fixtures := []struct {
		name    string
		rules   map[string]string
		files   []string
		queries []query
	}{
		{
			name: "hierarchy_negation_and_patterns",
			rules: map[string]string{
				"proj/.gitignore":         "*.log\ndist/\nignored/\nproj/\na/*\n!a/keep\ndocs/gen/\n",
				"proj/web/.gitignore":     ".env\n!keep.log\n!dist/\n",
				"proj/web/sub/.gitignore": "keep.log\n",
				"proj/same/.gitignore":    "out\n.env\n!out\n",
				"proj/ignored/.gitignore": "!sub/\n!keep\n",
			},
			files: []string{
				"proj/r.log", "proj/main.go", "proj/dist/d", "proj/a/d", "proj/a/keep", "proj/a/sub/d",
				"proj/other/a/keep", "proj/docs/gen/api", "proj/docs/guide", "proj/sub/docs/gen/keep",
				"proj/web/.env", "proj/web/d.log", "proj/web/keep.log", "proj/web/dist/.env",
				"proj/web/dist/d.log", "proj/web/dist/ok", "proj/web/sub/keep.log", "proj/web/sub/ok",
				"proj/same/out/.env", "proj/same/out/ok", "proj/ignored/keep", "proj/ignored/sub/keep",
				"proj/sub/proj/d", "proj/sub/keep",
			},
			queries: []query{
				{name: "root", chdir: ".", args: []string{"proj"}, zip: true, want: []string{
					"proj/.gitignore", "proj/a/keep", "proj/docs/guide", "proj/main.go", "proj/other/a/keep",
					"proj/same/.gitignore", "proj/same/out/ok", "proj/sub/docs/gen/keep", "proj/sub/keep",
					"proj/web/.gitignore", "proj/web/dist/ok", "proj/web/keep.log", "proj/web/sub/.gitignore", "proj/web/sub/ok",
				}},
				{name: "subfolder", chdir: "proj", args: []string{"web"}, zip: true, want: []string{"web/.gitignore", "web/dist/ok", "web/keep.log", "web/sub/.gitignore", "web/sub/ok"}},
				{name: "ignored_parent", chdir: "proj", args: []string{"ignored/sub"}, zip: true},
				{name: "single_files", chdir: "proj", args: []string{"web/.env", "web/d.log", "web/keep.log", "web/dist/ok"}, want: []string{"./keep.log", "./ok"}},
			},
		},
		{
			name: "nested_without_root_and_cwd_isolation",
			rules: map[string]string{
				"home/.gitignore":          "*\nwork/\n",
				"home/work/web/.gitignore": ".env\nnode_modules/\n/dist\napi/\n*.txt\n",
				"home/work/api/.gitignore": "*.tmp\n",
			},
			files: []string{
				"home/work/.env", "home/work/dist/root", "home/work/notes.txt",
				"home/work/web/.env", "home/work/web/app.js", "home/work/web/drop.txt",
				"home/work/web/node_modules/pkg/i.js", "home/work/web/dist/drop", "home/work/web/sub/dist/ok",
				"home/work/web2/.env", "home/work/web-extra/.env", "home/work/api/s.go", "home/work/api/d.tmp",
			},
			queries: []query{
				{name: "stray_parent_and_nested", chdir: "home/work", args: []string{"."}, zip: true, want: []string{
					"work/.env", "work/api/.gitignore", "work/api/s.go", "work/dist/root", "work/notes.txt",
					"work/web-extra/.env", "work/web/.gitignore", "work/web/app.js", "work/web/sub/dist/ok", "work/web2/.env",
				}},
				{name: "sibling_files", chdir: "home/work/web", args: []string{"../api", "../notes.txt"}, want: []string{"./notes.txt", "api/.gitignore", "api/s.go"}},
				{name: "sibling_dir_zip", chdir: "home/work/web", args: []string{"../api"}, zip: true, want: []string{"api/.gitignore", "api/s.go"}},
				{name: "dotdot_parent", chdir: "home/work/web", args: []string{".."}, zip: true, want: []string{
					"work/.env", "work/api/.gitignore", "work/api/s.go", "work/dist/root", "work/notes.txt",
					"work/web-extra/.env", "work/web/.gitignore", "work/web/app.js", "work/web/sub/dist/ok", "work/web2/.env",
				}},
			},
		},
		{
			name: "git_repo_boundaries",
			rules: map[string]string{
				"outer/.gitignore":      ".env\n*.secret\nvendor_repo/\n",
				"outer/repo/.gitignore": "*.tmp\n",
				"outer/web/.gitignore":  "*\napi/\n*.txt\n",
			},
			files: []string{
				"outer/.git", "outer/main.go", "outer/top.secret", "outer/notes.txt",
				"outer/bare/.git", "outer/bare/.env", "outer/bare/keep.secret", "outer/bare/keep.txt",
				"outer/repo/.git", "outer/repo/sub/.env", "outer/repo/sub/a.secret", "outer/repo/sub/b.tmp", "outer/repo/sub/ok.txt",
				"outer/vendor_repo/.git", "outer/vendor_repo/v.go",
				"outer/web/keep.js", "outer/api/s.go", "outer/api/d.secret", "outer/zzz/d.secret", "outer/zzz/ok",
			},
			queries: []query{
				{name: "walk_outer", chdir: ".", args: []string{"outer"}, zip: true, want: []string{
					"outer/.git", "outer/.gitignore", "outer/api/s.go", "outer/bare/.git", "outer/bare/keep.txt",
					"outer/main.go", "outer/notes.txt", "outer/repo/.git", "outer/repo/.gitignore", "outer/repo/sub/ok.txt", "outer/zzz/ok",
				}},
				{name: "nested_repo_arg", chdir: "outer", args: []string{"repo"}, zip: true, want: []string{
					"repo/.git", "repo/.gitignore", "repo/sub/ok.txt",
				}},
				{name: "nested_repo_file", chdir: "outer", args: []string{"repo/sub/.env", "repo/sub/ok.txt"}, want: []string{"./ok.txt"}},
				{name: "nested_repo_sub", chdir: "outer/repo", args: []string{"sub"}, zip: true, want: []string{"sub/.env", "sub/a.secret", "sub/ok.txt"}},
				{name: "ignored_nested_repo", chdir: "outer", args: []string{"vendor_repo"}, zip: true},
				{name: "wildcard_outer", chdir: "outer", args: []string{"*"}, want: []string{
					"./.git", "./.gitignore", "./main.go", "./notes.txt", "api/s.go", "bare/.git", "bare/keep.txt",
					"repo/.git", "repo/.gitignore", "repo/sub/ok.txt", "zzz/ok",
				}},
				{name: "dot_repo_subdir", chdir: "outer/api", args: []string{"."}, want: []string{"api/s.go"}},
				{name: "sibling_shared_repo", chdir: "outer/web", args: []string{"../api", "../notes.txt", "../top.secret"}, want: []string{"./notes.txt", "api/s.go"}},
				{name: "dot_nested_repo_root", chdir: "outer/vendor_repo", args: []string{"."}, want: []string{"vendor_repo/.git", "vendor_repo/v.go"}},
			},
		},
	}

	for _, fx := range fixtures {
		t.Run(fx.name, func(t *testing.T) {
			root := t.TempDir()
			write := func(rel, body string) {
				p := filepath.Join(root, filepath.FromSlash(rel))
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			for rel, body := range fx.rules {
				write(rel, body)
			}
			for _, rel := range fx.files {
				write(rel, "x")
			}
			for _, q := range fx.queries {
				for _, z := range []bool{false, true} {
					if z && !q.zip {
						continue
					}
					t.Run(fmt.Sprintf("%s/zip=%v", q.name, z), func(t *testing.T) {
						assert.Equal(t, q.want, collect(t, filepath.Join(root, filepath.FromSlash(q.chdir)), q.args, z))
					})
				}
			}
		})
	}
}

func TestGitIgnorePatternMatching(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "repo")
	type tc struct {
		rel         string
		isDir, want bool
	}
	check := func(lines []string, cases []tc) {
		var patterns []gitIgnorePattern
		for _, l := range lines {
			if p, ok := parseGitIgnorePattern(l); ok {
				patterns = append(patterns, p)
			}
		}
		rule := &gitIgnoreRule{dir: dir, patterns: patterns}
		for _, c := range cases {
			assert.Equalf(t, c.want, rule.apply(filepath.Join(dir, filepath.FromSlash(c.rel)), c.isDir, false), "%s (dir=%v)", c.rel, c.isDir)
		}
	}
	check([]string{"**/foo", "abc/**", "!abc/keep.txt", "a/**/b", "deep/**/", "foo/***/bar"}, []tc{
		{"foo", false, true}, {"x/y/foo", true, true}, {"abc", true, false}, {"abc/drop", false, true},
		{"abc/keep.txt", false, false}, {"abc/s/f", false, true}, {"a/b", false, true}, {"a/x/y/b", false, true},
		{"x/a/b", false, false}, {"deep", true, false}, {"deep/f", false, false}, {"deep/s", true, true},
		{"foo/bar", false, true}, {"foo/one/bar", false, true}, {"foo/one/two/bar", false, true}, {"x/foo/one/two/bar", false, false},
	})
	check([]string{
		"# c", " #lead", "\\#h", "\\!b", "tr\\   \r", "pl   \r",
		"a?c", "f[0-9]", "g[!0-9]", "h[]a]", "k[-a]", "m[a-]", "foo(1)+$b", "bad[c", "end\\",
		"report[[:digit:]]", "non[[:digit:]_]", "inv[![:digit:]]", "cls[[:alpha:]][[:xdigit:]]",
		"mix[[:digit:]-z]", "p[[:punct:]]", "badcls[[:unknown:]]", "lit[:digit:]",
		"secret-??.txt", "single-?.txt",
	}, []tc{
		{"# c", false, false}, {" #lead", false, true}, {"#h", false, true}, {"!b", false, true},
		{"tr ", false, true}, {"tr", false, false}, {"pl", false, true}, {"abc", false, true},
		{"ac", false, false}, {"f5", false, true}, {"fx", false, false}, {"gx", false, true},
		{"g5", false, false}, {"h]", false, true}, {"ha", false, true}, {"k-", false, true},
		{"m-", false, true}, {"foo(1)+$b", false, true}, {"bad[c", false, false}, {"end\\", false, false},
		{"report1", false, true}, {"reporta", false, false}, {"report12", false, false},
		{"non_", false, true}, {"non7", false, true}, {"inv1", false, false}, {"inva", false, true},
		{"clsaF", false, true}, {"cls1F", false, false}, {"mix5", false, true}, {"mix-", false, true},
		{"mixz", false, true}, {"mixb", false, false}, {"p-", false, true}, {"p]", false, true},
		{"pa", false, false}, {"badcls:", false, false}, {"litd", false, true}, {"lit1", false, false},
		{"secret-ø.txt", false, true}, {"secret-ab.txt", false, true}, {"secret-a.txt", false, false},
		{"single-ø.txt", false, false}, {"single-a.txt", false, true},
	})

	bomRule := &gitIgnoreRule{dir: dir, patterns: parseGitIgnorePatterns([]byte("\xef\xbb\xbf.env\r\n*.log\r\n"))}
	assert.True(t, bomRule.apply(filepath.Join(dir, ".env"), false, false))
	assert.True(t, bomRule.apply(filepath.Join(dir, "app.log"), false, false))
	assert.False(t, bomRule.apply(filepath.Join(dir, "main.go"), false, false))

	root := t.TempDir()
	work := filepath.Join(root, "work")
	target := filepath.Join(work, "sub", "f")
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	cache := gitIgnoreCache{gitDirs: map[string]bool{}}
	assert.Equal(t, []string{work, filepath.Join(work, "sub")}, cache.ancestorDirs(target, work))
	assert.Empty(t, cache.ancestorDirs(work, work))
	assert.Empty(t, cache.ancestorDirs(filepath.Join(root, "other", "f"), work))
}

// TestGetFilesInfoGitIgnoreVsGitCheckIgnore compares croc's gitignore handling
// directly against `git check-ignore` for symlinked `.gitignore` files, UTF-8
// BOM handling, and `core.ignorecase=true` (where croc intentionally remains
// case-sensitive; see the package doc in gitignore.go).
func TestGetFilesInfoGitIgnoreVsGitCheckIgnore(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not available")
	}

	emptyGitConfig := filepath.Join(t.TempDir(), "empty.gitconfig")
	if err := os.WriteFile(emptyGitConfig, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	gitEnv := append(os.Environ(),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL="+emptyGitConfig,
	)

	runGit := func(t *testing.T, dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = gitEnv
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	gitCheckIgnore := func(t *testing.T, dir, rel string) bool {
		t.Helper()
		cmd := exec.Command("git", "-C", dir, "check-ignore", "-q", "--", rel)
		cmd.Env = gitEnv
		err := cmd.Run()
		if err == nil {
			return true
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return false
		}
		t.Fatalf("git check-ignore %q: %v", rel, err)
		return false
	}

	crocIncluded := func(t *testing.T, dir string, args []string, zipfolder bool) map[string]bool {
		t.Helper()
		t.Chdir(dir)
		infos, _, _, err := GetFilesInfo(args, zipfolder, true, nil)
		if err != nil {
			t.Fatalf("GetFilesInfo(%v, zip=%v): %v", args, zipfolder, err)
		}
		included := make(map[string]bool, len(infos))
		if !zipfolder {
			for _, fi := range infos {
				abs, err := filepath.Abs(filepath.Join(fi.FolderSource, fi.Name))
				if err != nil {
					t.Fatal(err)
				}
				rel, err := filepath.Rel(dir, abs)
				if err != nil {
					t.Fatal(err)
				}
				included[filepath.ToSlash(rel)] = true
			}
			return included
		}
		for _, fi := range infos {
			zp := filepath.Join(fi.FolderSource, fi.Name)
			zr, err := zip.OpenReader(zp)
			if err != nil {
				_ = os.Remove(zp)
				t.Fatalf("open zip %s: %v", zp, err)
			}
			rootPrefix := strings.TrimSuffix(fi.Name, ".zip") + "/"
			for _, f := range zr.File {
				if f.FileInfo().IsDir() {
					continue
				}
				rel := strings.TrimPrefix(f.Name, rootPrefix)
				if len(args) == 1 && args[0] != "." {
					rel = filepath.ToSlash(filepath.Join(args[0], filepath.FromSlash(rel)))
				}
				included[rel] = true
			}
			_ = zr.Close()
			_ = os.Remove(zp)
		}
		return included
	}

	writeFile := func(t *testing.T, root, rel string, data []byte) {
		t.Helper()
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	initRepo := func(t *testing.T, ignoreCase bool) string {
		t.Helper()
		dir := filepath.Join(t.TempDir(), "repo")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		runGit(t, dir, "init", "-q")
		val := "false"
		if ignoreCase {
			val = "true"
		}
		runGit(t, dir, "config", "core.ignorecase", val)
		runGit(t, dir, "config", "core.symlinks", "true")
		return dir
	}

	t.Run("symlinked_gitignore", func(t *testing.T) {
		// Root symlinked .gitignore should be skipped by both git and croc.
		rootRepo := initRepo(t, false)
		writeFile(t, rootRepo, "rules.txt", []byte(".env\n*.secret\n"))
		if err := os.Symlink("rules.txt", filepath.Join(rootRepo, ".gitignore")); err != nil {
			t.Skipf("symlink privileges unavailable: %v", err)
		}
		for _, rel := range []string{".env", "a.secret", "keep.txt"} {
			writeFile(t, rootRepo, rel, []byte("x"))
		}
		included := crocIncluded(t, rootRepo, []string{"."}, false)
		for _, rel := range []string{".env", "a.secret", "keep.txt"} {
			gitIgnored := gitCheckIgnore(t, rootRepo, rel)
			crocIgnored := !included[rel]
			assert.Falsef(t, gitIgnored, "git should skip symlinked root .gitignore for %s", rel)
			assert.Equalf(t, gitIgnored, crocIgnored, "mismatch vs git check-ignore for %s", rel)
		}

		// Nested symlinked .gitignore should be skipped while parent regular .gitignore still applies,
		// and a dangling symlinked .gitignore should be skipped without error.
		nestedRepo := initRepo(t, false)
		writeFile(t, nestedRepo, ".gitignore", []byte("*.log\n"))
		writeFile(t, nestedRepo, "nested_rules.txt", []byte(".env\n!keep.log\n"))
		writeFile(t, nestedRepo, "sub/.env", []byte("x"))
		writeFile(t, nestedRepo, "sub/keep.log", []byte("x"))
		writeFile(t, nestedRepo, "sub/drop.log", []byte("x"))
		writeFile(t, nestedRepo, "dangling/.env", []byte("x"))
		if err := os.Symlink("../nested_rules.txt", filepath.Join(nestedRepo, "sub", ".gitignore")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("../does_not_exist", filepath.Join(nestedRepo, "dangling", ".gitignore")); err != nil {
			t.Fatal(err)
		}
		included = crocIncluded(t, nestedRepo, []string{"."}, false)
		for _, tc := range []struct {
			rel  string
			want bool
		}{
			{"sub/.env", false},
			{"sub/keep.log", true},
			{"sub/drop.log", true},
			{"dangling/.env", false},
		} {
			gitIgnored := gitCheckIgnore(t, nestedRepo, tc.rel)
			crocIgnored := !included[tc.rel]
			assert.Equalf(t, tc.want, gitIgnored, "git check-ignore %s", tc.rel)
			assert.Equalf(t, gitIgnored, crocIgnored, "mismatch vs git check-ignore for %s", tc.rel)
		}
	})

	t.Run("utf8_bom", func(t *testing.T) {
		repo := initRepo(t, false)
		writeFile(t, repo, ".gitignore", []byte("\xef\xbb\xbf.env\n*.log\n!keep.log\n"))
		writeFile(t, repo, "sub/.gitignore", []byte("\xef\xbb\xbf# comment\r\nsecret.txt\r\n"))
		writeFile(t, repo, "line2/.gitignore", []byte("first.txt\n\xef\xbb\xbfline2.env\n"))
		writeFile(t, repo, "double/.gitignore", []byte("\xef\xbb\xbf\xef\xbb\xbfdouble.env\n"))
		cases := []struct {
			rel  string
			want bool
		}{
			{".env", true},
			{"app.log", true},
			{"keep.log", false},
			{"main.go", false},
			{"sub/# comment", false},
			{"sub/secret.txt", true},
			{"line2/line2.env", false},
			{"double/double.env", false},
		}
		for _, tc := range cases {
			writeFile(t, repo, tc.rel, []byte("x"))
		}
		included := crocIncluded(t, repo, []string{"."}, false)
		for _, tc := range cases {
			gitIgnored := gitCheckIgnore(t, repo, tc.rel)
			crocIgnored := !included[tc.rel]
			assert.Equalf(t, tc.want, gitIgnored, "git check-ignore %s", tc.rel)
			assert.Equalf(t, gitIgnored, crocIgnored, "mismatch vs git check-ignore for %s", tc.rel)
		}
	})

	t.Run("nested_repo_parent_rules", func(t *testing.T) {
		repo := initRepo(t, false)
		writeFile(t, repo, ".gitignore", []byte(".env\n*.log\n"))
		for _, subName := range []string{"sub", "sub2"} {
			subDir := filepath.Join(repo, subName)
			if err := os.MkdirAll(subDir, 0o755); err != nil {
				t.Fatal(err)
			}
			runGit(t, subDir, "init", "-q")
		}
		writeFile(t, repo, "sub2/.gitignore", []byte("*.tmp\n!keep.log\n"))
		cases := []struct {
			rel  string
			want bool
		}{
			{".env", true},
			{"root.txt", false},
			{"sub/.env", true},
			{"sub/drop.log", true},
			{"sub/keep.txt", false},
			{"sub2/.env", true},
			{"sub2/a.tmp", true},
			{"sub2/drop.log", true},
			{"sub2/keep.log", false},
			{"sub2/ok.txt", false},
		}
		for _, tc := range cases {
			writeFile(t, repo, tc.rel, []byte("x"))
		}
		for _, zipfolder := range []bool{false, true} {
			t.Run(fmt.Sprintf("root/zip=%v", zipfolder), func(t *testing.T) {
				included := crocIncluded(t, repo, []string{"."}, zipfolder)
				for _, tc := range cases {
					gitIgnored := gitCheckIgnore(t, repo, tc.rel)
					crocIgnored := !included[tc.rel]
					assert.Equalf(t, tc.want, gitIgnored, "git check-ignore %s", tc.rel)
					assert.Equalf(t, gitIgnored, crocIgnored, "mismatch vs git check-ignore for %s (zip=%v)", tc.rel, zipfolder)
				}
			})
			t.Run(fmt.Sprintf("sub_arg/zip=%v", zipfolder), func(t *testing.T) {
				included := crocIncluded(t, repo, []string{"sub"}, zipfolder)
				for _, tc := range cases {
					if !strings.HasPrefix(tc.rel, "sub/") {
						continue
					}
					gitIgnored := gitCheckIgnore(t, repo, tc.rel)
					crocIgnored := !included[tc.rel]
					assert.Equalf(t, tc.want, gitIgnored, "git check-ignore %s", tc.rel)
					assert.Equalf(t, gitIgnored, crocIgnored, "mismatch vs git check-ignore for %s (zip=%v)", tc.rel, zipfolder)
				}
			})
		}
	})

	t.Run("multistar_and_utf8_byte_wildcards", func(t *testing.T) {
		repo := initRepo(t, false)
		writeFile(t, repo, ".gitignore", []byte("foo/***/bar\nsecret-??.txt\nsingle-?.txt\nbyte-[!a-z][!a-z].txt\n"))
		cases := []struct {
			rel  string
			want bool
		}{
			{"foo/bar", true},
			{"foo/one/bar", true},
			{"foo/one/two/bar", true},
			{"x/foo/one/two/bar", false},
			{"secret-ø.txt", true},
			{"secret-ab.txt", true},
			{"secret-a.txt", false},
			{"secret-øa.txt", false},
			{"single-ø.txt", false},
			{"single-a.txt", true},
			{"byte-ø.txt", true},
			{"byte-12.txt", true},
			{"byte-ab.txt", false},
		}
		for _, tc := range cases {
			writeFile(t, repo, tc.rel, []byte("x"))
		}
		for _, zipfolder := range []bool{false, true} {
			t.Run(fmt.Sprintf("zip=%v", zipfolder), func(t *testing.T) {
				included := crocIncluded(t, repo, []string{"."}, zipfolder)
				for _, tc := range cases {
					gitIgnored := gitCheckIgnore(t, repo, tc.rel)
					crocIgnored := !included[tc.rel]
					assert.Equalf(t, tc.want, gitIgnored, "git check-ignore %s", tc.rel)
					assert.Equalf(t, gitIgnored, crocIgnored, "mismatch vs git check-ignore for %s (zip=%v)", tc.rel, zipfolder)
				}
			})
		}
	})

	t.Run("core_ignorecase_true", func(t *testing.T) {
		repo := initRepo(t, true)
		writeFile(t, repo, ".gitignore", []byte(".env\n*.log\nbuild/\n!KEEP.log\n"))
		// Use case-insensitively distinct filenames so the test runs identically
		// on case-insensitive macOS/Windows filesystems as well as Linux.
		cases := []struct {
			rel      string
			wantGit  bool
			wantCroc bool
		}{
			{".env", true, true},
			{"app.log", true, true},
			{"UPPER.LOG", true, false},     // documented difference: croc matches case-sensitively
			{"BUILD/out.txt", true, false}, // documented difference: croc matches case-sensitively
			{"keep.log", false, true},      // documented difference: !KEEP.log only un-ignores case-insensitively in git
			{"readme.txt", false, false},
		}
		for _, tc := range cases {
			writeFile(t, repo, tc.rel, []byte("x"))
		}
		included := crocIncluded(t, repo, []string{"."}, false)
		for _, tc := range cases {
			assert.Equalf(t, tc.wantGit, gitCheckIgnore(t, repo, tc.rel), "git check-ignore %s", tc.rel)
			assert.Equalf(t, tc.wantCroc, !included[tc.rel], "croc ignore %s", tc.rel)
		}
	})
}

func TestGetFilesInfoSkipsExcludedGitIgnore(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("requires enforced Unix file permissions")
	}
	for _, zipped := range []bool{false, true} {
		for _, exact := range []bool{false, true} {
			t.Run(fmt.Sprintf("zip=%t/exact=%t", zipped, exact), func(t *testing.T) {
				t.Chdir(t.TempDir())
				if err := os.MkdirAll("proj/private", 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile("proj/private/.gitignore", []byte(".env\n"), 0); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile("proj/keep", []byte("keep"), 0o600); err != nil {
					t.Fatal(err)
				}
				// Without the exclusion, fail rather than silently skipping unreadable rules.
				args := []string{"proj"}
				_, _, _, err := GetFilesInfo(args, zipped, true, nil)
				if !errors.Is(err, os.ErrPermission) {
					t.Fatalf("unreadable rules: got %v, want permission error", err)
				}
				var substrings, paths []string
				if exact {
					paths = []string{"private"}
				} else {
					substrings = []string{"PROJ/PRIV"}
				}
				files, folders, _, err := GetFilesInfoWithExactExclusions(args, zipped, true, substrings, paths)
				if err != nil || len(files) != 1 || len(folders) != 0 {
					t.Fatalf("files=%v, folders=%v, err=%v", files, folders, err)
				}
				if !zipped {
					assert.Equal(t, "keep", files[0].Name)
					return
				}
				z, err := zip.OpenReader(files[0].Name)
				if err != nil {
					t.Fatal(err)
				}
				defer z.Close()
				var names []string
				for _, f := range z.File {
					names = append(names, f.Name)
				}
				assert.Equal(t, []string{"proj/", "proj/keep"}, names)
			})
		}
	}
}

func TestMatchPOSIXSpaceClass(t *testing.T) {
	for _, b := range []byte{' ', '\t', '\n', '\v', '\f', '\r'} {
		matched, valid := matchPOSIXClass("space", b)
		assert.True(t, valid, "expected space class to be valid")
		assert.True(t, matched, "expected 0x%02x to match [:space:]", b)
	}
	matched, valid := matchPOSIXClass("space", 'a')
	assert.True(t, valid)
	assert.False(t, matched)
}
