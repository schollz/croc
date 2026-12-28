// Package receivefs validates untrusted receive paths and provides filesystem
// operations rooted at a directory handle.
package receivefs

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// Kind identifies the type of object an untrusted manifest will create.
type Kind uint8

const (
	KindFile Kind = iota
	KindDirectory
	KindSymlink
)

// Entry is an untrusted destination path and its intended type.
type Entry struct {
	Path string
	Kind Kind
}

// ErrUnsafePath marks a path that is not safe to create portably.
var ErrUnsafePath = errors.New("unsafe receive path")

// ErrAbsoluteSymlinkTarget identifies links that transfers may skip without
// relaxing destination-path validation. Root.Symlink still refuses these links.
var ErrAbsoluteSymlinkTarget = errors.New("absolute symlink target")

// MaxSymlinkTargetBytes bounds untrusted target payloads before allocation.
const MaxSymlinkTargetBytes = 64 << 10

// ErrSensitivePath marks a path containing a component that receivers must
// never create from untrusted transfer metadata.
var ErrSensitivePath = errors.New("sensitive receive path")

// ErrPathCollision marks destinations that are ambiguous on a supported
// filesystem or conflict as file and directory paths.
var ErrPathCollision = errors.New("receive path collision")

var foldCase = cases.Fold()

// Normalize converts a portable relative path to NFC slash form. Root may be
// represented by an empty string or dot only when allowRoot is true. Keep the
// browser twin in web/src/protocol/metadata.ts aligned with these rules.
func Normalize(name string, allowRoot bool) (string, error) {
	if !utf8.ValidString(name) {
		return "", fmt.Errorf("%w: invalid UTF-8", ErrUnsafePath)
	}
	name = strings.ReplaceAll(name, "\\", "/")
	if name == "" || name == "." {
		if allowRoot {
			return ".", nil
		}
		return "", fmt.Errorf("%w: empty destination", ErrUnsafePath)
	}
	if strings.HasPrefix(name, "/") || hasWindowsVolume(name) {
		return "", fmt.Errorf("%w: absolute destination %q", ErrUnsafePath, name)
	}

	components := strings.Split(name, "/")
	normalized := make([]string, 0, len(components))
	for _, component := range components {
		if component == "" || component == "." {
			continue
		}
		if component == ".." {
			return "", fmt.Errorf("%w: parent traversal in %q", ErrUnsafePath, name)
		}
		component = norm.NFC.String(component)
		if err := validateComponent(component); err != nil {
			return "", fmt.Errorf("%w in %q: %v", ErrUnsafePath, name, err)
		}
		if ForbiddenComponent(component) {
			return "", fmt.Errorf("%w: %q in %q", ErrSensitivePath, component, name)
		}
		normalized = append(normalized, component)
	}
	if len(normalized) == 0 {
		if allowRoot {
			return ".", nil
		}
		return "", fmt.Errorf("%w: empty destination", ErrUnsafePath)
	}
	return strings.Join(normalized, "/"), nil
}

// PlainSpaces replaces the Unicode spaces of an outgoing name, which Normalize
// refuses, such as the U+202F that macOS puts before AM/PM in screenshot names.
func PlainSpaces(name string) string {
	var out strings.Builder
	start := 0
	for i, r := range name {
		if r < utf8.RuneSelf || !unicode.Is(unicode.Z, r) {
			continue
		}
		// Copy untouched bytes verbatim, including any invalid UTF-8.
		if start == 0 {
			out.Grow(len(name))
		}
		out.WriteString(name[start:i])
		out.WriteByte(' ')
		start = i + utf8.RuneLen(r)
	}
	if start == 0 {
		return name
	}
	out.WriteString(name[start:])
	return out.String()
}

// NormalizeSymlinkTarget validates the target of a symlink stored in linkDir.
// A target may start with ".." as long as it stays inside the receive root.
// ".." after another component is rejected, because that component may itself
// be a symlink and lexical resolution would not match the filesystem.
func NormalizeSymlinkTarget(linkDir, target string) (string, error) {
	cleanDir, err := Normalize(linkDir, true)
	if err != nil {
		return "", err
	}
	depth := 0
	if cleanDir != "." {
		depth = len(splitPath(cleanDir))
	}
	if target == "" || len(target) > MaxSymlinkTargetBytes || !utf8.ValidString(target) {
		return "", fmt.Errorf("%w: empty, oversized, or invalid UTF-8 symlink target", ErrUnsafePath)
	}
	for _, r := range target {
		if unicode.IsControl(r) || !unicode.IsGraphic(r) || !unicode.IsPrint(r) {
			return "", fmt.Errorf("%w: non-printable character in symlink target", ErrUnsafePath)
		}
	}
	rest := strings.ReplaceAll(target, "\\", "/")
	if strings.HasPrefix(rest, "/") || (hasWindowsVolume(rest) && strings.HasPrefix(rest[2:], "/")) {
		return "", fmt.Errorf("%w: %w: %q", ErrUnsafePath, ErrAbsoluteSymlinkTarget, target)
	}
	parents := 0
	for {
		component, tail, found := strings.Cut(rest, "/")
		if component != "." && component != ".." {
			break
		}
		if component == ".." {
			parents++
		}
		rest = tail
		if !found {
			break
		}
	}
	if parents > depth {
		return "", fmt.Errorf("%w: %q escapes the receive directory", ErrUnsafePath, target)
	}
	clean, err := Normalize(rest, true)
	if err != nil {
		return "", err
	}
	if clean == "." && parents > 0 {
		return strings.TrimSuffix(strings.Repeat("../", parents), "/"), nil
	}
	return strings.Repeat("../", parents) + clean, nil
}

// ForbiddenComponent reports whether a normalized path component names a
// sensitive receiver-owned directory. Matching uses the same portable Unicode
// collision key as manifest duplicate detection. Git metadata is allowed so
// repositories can be transferred intact.
func ForbiddenComponent(component string) bool {
	key := CollisionKey(component)
	// Map common NTFS 8.3 aliases (SSH~1) back to their dotted names.
	// Hash-based aliases cannot be recognized lexically.
	if stem, tail, alias := strings.Cut(key, "~"); alias {
		if tail == "" {
			return false
		}
		for _, digit := range tail {
			if digit < '0' || digit > '9' {
				return false
			}
		}
		key = "." + stem
	}
	switch key {
	case ".ssh", ".gnupg":
		return true
	default:
		return false
	}
}

func hasWindowsVolume(name string) bool {
	if strings.HasPrefix(name, "//") {
		return true
	}
	return len(name) >= 2 && ((name[0] >= 'a' && name[0] <= 'z') ||
		(name[0] >= 'A' && name[0] <= 'Z')) && name[1] == ':'
}

func validateComponent(component string) error {
	for _, r := range component {
		if unicode.IsControl(r) || !unicode.IsGraphic(r) || !unicode.IsPrint(r) {
			return fmt.Errorf("non-printable character U+%04X", r)
		}
	}
	if strings.Contains(component, ":") {
		return errors.New("Windows alternate-data-stream syntax")
	}
	if strings.HasSuffix(component, ".") || strings.HasSuffix(component, " ") {
		return errors.New("Windows-trimmed trailing character")
	}
	stem := component
	if dot := strings.IndexByte(stem, '.'); dot >= 0 {
		stem = stem[:dot]
	}
	upper := strings.ToUpper(stem)
	if isWindowsDeviceName(upper) {
		return errors.New("Windows reserved device name")
	}
	return nil
}

func isWindowsDeviceName(stem string) bool {
	switch stem {
	case "CON", "PRN", "AUX", "NUL", "CLOCK$", "CONIN$", "CONOUT$":
		return true
	}
	if len(stem) == 4 && (strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT")) {
		return stem[3] >= '1' && stem[3] <= '9'
	}
	if len([]rune(stem)) == 4 && (strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT")) {
		last := []rune(stem)[3]
		return last == '¹' || last == '²' || last == '³'
	}
	return false
}

// CollisionKey returns the portable comparison form used for duplicate
// detection on case-insensitive and normalization-insensitive filesystems.
func CollisionKey(name string) string {
	return foldCase.String(norm.NFC.String(name))
}

// ValidateEntries normalizes a complete untrusted manifest and rejects exact,
// case-folded, normalization-equivalent, and file/directory collisions.
func ValidateEntries(entries []Entry) ([]Entry, error) {
	normalized := slices.Clone(entries)
	if err := ValidateEntriesInPlace(context.Background(), normalized); err != nil {
		return nil, err
	}
	return normalized, nil
}

// ValidateEntriesInPlace validates and normalizes a scratch manifest. On error
// the entries may be partially normalized and must be discarded.
func ValidateEntriesInPlace(ctx context.Context, entries []Entry) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	byKey := make(map[string]Entry, len(entries))
	for i, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		clean, err := Normalize(entry.Path, entry.Kind == KindDirectory)
		if err != nil {
			return err
		}
		key := CollisionKey(clean)
		if previous, exists := byKey[key]; exists {
			return fmt.Errorf("%w: %q conflicts with %q", ErrPathCollision, clean, previous.Path)
		}
		entries[i].Path = clean
		byKey[key] = entries[i]
	}

	// Siblings in a directory walk share the same ancestors. The complete
	// index is immutable here, so check consecutive siblings only once.
	var lastParent string
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		ancestor := path.Dir(entry.Path)
		if ancestor == lastParent {
			continue
		}
		lastParent = ancestor
		for ancestor != "." && ancestor != "/" {
			if existing, ok := byKey[CollisionKey(ancestor)]; ok && existing.Kind != KindDirectory {
				return fmt.Errorf("%w: %q is beneath non-directory %q", ErrPathCollision, entry.Path, existing.Path)
			}
			ancestor = path.Dir(ancestor)
		}
	}
	return nil
}
