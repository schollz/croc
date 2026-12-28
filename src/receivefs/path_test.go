package receivefs

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestValidateEntriesInPlace(t *testing.T) {
	entries := []Entry{{Path: "folder/./file"}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := ValidateEntriesInPlace(ctx, entries); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled validation returned %v", err)
	}
	if _, err := ValidateEntries(entries); err != nil || entries[0].Path != "folder/./file" {
		t.Fatalf("copying validation changed input: %v, %v", entries, err)
	}
	if err := ValidateEntriesInPlace(t.Context(), entries); err != nil || entries[0].Path != "folder/file" {
		t.Fatalf("in-place normalization: %v, %v", entries, err)
	}
}

func TestNormalizeRejectsUnsafePortablePaths(t *testing.T) {
	tests := []string{
		"../escape", "safe/../escape", "/absolute", `C:\absolute`,
		`\\server\share`, "control\x1bname", "line\nname", "NUL",
		"con.txt", "COM1.log", "LPT9", "file:stream", "trailing.",
		"trailing ", "zero\u200bwidth",
	}
	for _, value := range tests {
		t.Run(value, func(t *testing.T) {
			if _, err := Normalize(value, false); !errors.Is(err, ErrUnsafePath) {
				t.Fatalf("Normalize(%q) error = %v, want ErrUnsafePath", value, err)
			}
		})
	}
}

func TestNormalizeProducesPortableNFCPaths(t *testing.T) {
	got, err := Normalize("folder\\e\u0301.txt", false)
	if err != nil {
		t.Fatal(err)
	}
	if got != "folder/é.txt" {
		t.Fatalf("normalized path = %q", got)
	}
	if got, err = Normalize("./folder//file.txt", false); err != nil || got != "folder/file.txt" {
		t.Fatalf("normalized repeated path = %q, %v", got, err)
	}
}

func TestNormalizeRejectsSensitiveComponents(t *testing.T) {
	rejected := []string{
		".ssh",
		".SSH/authorized_keys",
		".gnupg",
		"safe/.GnUpG/private-keys-v1.d/key",
		"repo/.git/.SSH/authorized_keys",
		"repo/.git/.GnUpG/private-keys-v1.d/key",
		"SSH~1",
		"ssh~2/config",
		"safe/Ssh~10/authorized_keys",
		"GNUPG~1",
		"safe/GnuPG~3/private-keys-v1.d/key",
		`repo\.git\SSH~1\authorized_keys`,
	}
	for _, value := range rejected {
		t.Run(value, func(t *testing.T) {
			if _, err := Normalize(value, false); !errors.Is(err, ErrSensitivePath) {
				t.Fatalf("Normalize(%q) error = %v, want ErrSensitivePath", value, err)
			}
		})
	}

	allowed := []string{
		".ssh-backup", "my.ssh", "safe/ssh", ".git-backup", "my.git",
		"ssh~", "ssh~a", "ssh~-1", "ssh~1.txt", "ssh~~1", "ssh~1~2",
		"ssh~١", "gnupg~１", "~1", "sshd~1", "report~1.pdf", "git~1/config",
	}
	for _, value := range allowed {
		t.Run("allowed/"+value, func(t *testing.T) {
			if _, err := Normalize(value, false); err != nil {
				t.Fatalf("Normalize(%q) error = %v", value, err)
			}
		})
	}
}

func TestNormalizeAllowsGitPaths(t *testing.T) {
	for input, want := range map[string]string{
		".git":                     ".git",
		".git/":                    ".git",
		"11/.git/":                 "11/.git",
		".git/config":              ".git/config",
		".git/hooks/post-checkout": ".git/hooks/post-checkout",
		"11/.GIT/objects/info/":    "11/.GIT/objects/info",
		`11\.GiT\refs\tags`:        "11/.GiT/refs/tags",
	} {
		t.Run(input, func(t *testing.T) {
			got, err := Normalize(input, false)
			if err != nil || got != want {
				t.Fatalf("Normalize(%q) = %q, %v; want %q", input, got, err, want)
			}
		})
	}
}

func TestPlainSpaces(t *testing.T) {
	for input, want := range map[string]string{
		"a\u00a0b\u202fc\u3000d\u2028e": "a b c d e",
		"\u202f\u202f雪\u00a0":           "  雪 ",
		"\xff\u00a0\xfe\u202f\xfd":      "\xff \xfe \xfd",
		"two  spaces":                   "two  spaces",
		"zero\u200bwidth":               "zero\u200bwidth",
		"latin1 \xe9\u00a0x":            "latin1 \xe9 x",
	} {
		if got := PlainSpaces(input); got != want {
			t.Errorf("PlainSpaces(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestValidateEntriesRejectsPortableCollisions(t *testing.T) {
	tests := [][]Entry{
		{{Path: "README", Kind: KindFile}, {Path: "readme", Kind: KindFile}},
		{{Path: "é.txt", Kind: KindFile}, {Path: "e\u0301.txt", Kind: KindFile}},
		{{Path: "parent", Kind: KindFile}, {Path: "parent/child", Kind: KindFile}},
		{{Path: "parent/child", Kind: KindFile}, {Path: "parent", Kind: KindFile}},
		{{Path: "link/child", Kind: KindFile}, {Path: "link", Kind: KindSymlink}},
		{{Path: "link", Kind: KindSymlink}, {Path: "link/child", Kind: KindFile}},
		{{Path: "Parent", Kind: KindFile}, {Path: "parent/child", Kind: KindFile}},
		{{Path: "é", Kind: KindSymlink}, {Path: "e\u0301/child", Kind: KindFile}},
		{{Path: "same", Kind: KindDirectory}, {Path: "same", Kind: KindFile}},
	}
	for _, entries := range tests {
		if _, err := ValidateEntries(entries); !errors.Is(err, ErrPathCollision) {
			t.Fatalf("ValidateEntries(%+v) error = %v, want collision", entries, err)
		}
	}
}

func BenchmarkValidateEntries200K(b *testing.B) {
	entries := make([]Entry, 200_000)
	for i := range entries {
		entries[i] = Entry{Path: fmt.Sprintf("folder/file-%06d", i), Kind: KindFile}
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := ValidateEntries(entries); err != nil {
			b.Fatal(err)
		}
	}
}

func TestValidateEntriesAllowsSharedDirectories(t *testing.T) {
	entries := []Entry{
		{Path: "folder/a.txt", Kind: KindFile},
		{Path: "folder/b.txt", Kind: KindFile},
		{Path: "empty", Kind: KindDirectory},
	}
	if _, err := ValidateEntries(entries); err != nil {
		t.Fatal(err)
	}
}

func FuzzNormalize(f *testing.F) {
	for _, seed := range []string{"file.txt", "../escape", `C:\NUL`, "a\x1bb", "e\u0301.txt"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, value string) {
		got, err := Normalize(value, false)
		if err != nil {
			return
		}
		if got == "" || got == "." || strings.Contains(got, "\\") {
			t.Fatalf("accepted non-canonical path %q from %q", got, value)
		}
		again, err := Normalize(got, false)
		if err != nil || again != got {
			t.Fatalf("normalization is not idempotent: %q -> %q, %v", got, again, err)
		}
	})
}

func FuzzValidateEntries(f *testing.F) {
	f.Add("alpha.txt", "beta.txt")
	f.Add("README", "readme")
	f.Add("parent", "parent/child")
	f.Fuzz(func(t *testing.T, first, second string) {
		_, _ = ValidateEntries([]Entry{{Path: first, Kind: KindFile}, {Path: second, Kind: KindFile}})
	})
}
