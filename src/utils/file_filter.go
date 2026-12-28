package utils

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// FileFilter selects entries for one source tree, before reading directories.
// Ignore may maintain state across the depth-first walk (e.g. .gitignore rules).
type FileFilter struct {
	substrings []string
	exact      map[string]bool
	Ignore     func(absPath string, isDir bool) (bool, error)

	// SelectedRoot identifies the requested directory, which may have been
	// entered through a link. Descendant links are never followed.
	SelectedRoot os.FileInfo
}

// NewFileFilter normalizes command-line or library exclusions once per transfer.
func NewFileFilter(exclusions, exact []string) FileFilter {
	var f FileFilter
	for _, pattern := range exclusions {
		f.substrings = append(f.substrings, strings.ToLower(pattern))
	}
	if len(exact) > 0 {
		f.exact = make(map[string]bool, len(exact))
		for _, pattern := range exact {
			f.exact[NormalizeRelativePath(pattern)] = true
		}
	}
	return f
}

// Excluded checks --exclude against the transfer path (including the top
// folder) and --exclude-file against the path relative to that folder.
func (f FileFilter) Excluded(name, rel string) bool {
	if len(f.substrings) != 0 {
		name = strings.ToLower(name)
		for _, pattern := range f.substrings {
			if strings.Contains(name, pattern) {
				return true
			}
		}
	}
	return len(f.exact) != 0 && f.exact[NormalizeRelativePath(rel)]
}

// Walk visits a selected root and its included descendants. base is the
// top-level name as it appears in the transfer or archive.
func (f FileFilter) Walk(ctx context.Context, root, base string, visit func(absPath, name string, info os.FileInfo) error) error {
	root, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	start := root
	if f.SelectedRoot != nil {
		// A trailing separator makes WalkDir enter a linked root. Check the
		// identity of the directory it actually opened before visiting children.
		start += string(os.PathSeparator)
	}
	return filepath.WalkDir(start, func(absPath string, entry fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			return walkErr
		}
		absPath = filepath.Clean(absPath)
		name := base
		if absPath != root {
			rel, err := filepath.Rel(root, absPath)
			if err != nil {
				return err
			}
			name = filepath.ToSlash(filepath.Join(base, rel))
			skip := f.Excluded(name, rel)
			if !skip && f.Ignore != nil {
				skip, err = f.Ignore(absPath, entry.IsDir())
				if err != nil {
					return err
				}
			}
			if skip {
				if entry.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if absPath == root && f.SelectedRoot != nil && !os.SameFile(f.SelectedRoot, info) {
			return fmt.Errorf("source directory changed before walking %q", root)
		}
		return visit(absPath, name, info)
	})
}
