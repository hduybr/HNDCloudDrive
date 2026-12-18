package drive

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode"
	"unicode/utf16"
)

const FolderMime = "application/vnd.google-apps.folder"
const PreviewMaxBytes int64 = 16 * 1024 * 1024

type TreeLister interface {
	List(context.Context, string, string) ([]File, string, error)
}
type TreeEntry struct {
	Path      []string
	File      File
	Directory bool
}
type TreePlan struct {
	Entries     []TreeEntry
	Unsupported int
}

func portableName(n string) bool {
	if n == "" || n == "." || n == ".." || strings.HasSuffix(n, ".") || strings.HasSuffix(n, " ") || strings.HasPrefix(strings.ToLower(n), "~hnd-") || len(utf16.Encode([]rune(n))) > 100 {
		return false
	}
	for _, r := range n {
		if unicode.IsControl(r) || strings.ContainsRune(`<>:"/\|?*`, r) {
			return false
		}
	}
	stem, _, _ := strings.Cut(n, ".")
	head := strings.ToUpper(strings.TrimRight(stem, " "))
	switch head {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return false
	}
	for _, prefix := range []string{"COM", "LPT"} {
		if strings.HasPrefix(head, prefix) && strings.Contains("123456789¹²³", strings.TrimPrefix(head, prefix)) && len([]rune(strings.TrimPrefix(head, prefix))) == 1 {
			return false
		}
	}
	return true
}
func fallbackName(id string) string {
	h := sha256.Sum256([]byte(id))
	return "~hnd-" + hex.EncodeToString(h[:])
}
func siblingNames(files []File) ([]string, error) {
	names := make([]string, len(files))
	counts := make(map[string]int, len(files))
	seen := make(map[string]bool, len(files))
	for i, f := range files {
		names[i] = foldNamespace(f.Name)
		counts[names[i]]++
	}
	for i, f := range files {
		if !validID(f.ID) {
			return nil, errors.New("invalid namespace identity")
		}
		key := names[i]
		names[i] = f.Name
		if !portableName(f.Name) || counts[key] > 1 {
			names[i] = fallbackName(f.ID)
			key = foldNamespace(names[i])
		}
		if seen[key] {
			return nil, errors.New("ambiguous projected sibling name")
		}
		seen[key] = true
	}
	return names, nil
}

// PlanPreviewTree enumerates metadata only. This bounded read-only prototype
// never enters shortcuts, never follows local paths, and never drops a
// duplicate identity or silently truncates a directory/page.
func PlanPreviewTree(ctx context.Context, source TreeLister, root string) (plan TreePlan, err error) {
	if !validID(root) || source == nil {
		return plan, errors.New("invalid tree root")
	}
	seen := map[string]bool{root: true}
	total := 0
	var walk func(string, []string, int) error
	walk = func(id string, parent []string, depth int) error {
		if depth > 8 {
			return errors.New("preview depth limit exceeded")
		}
		var all []File
		tokens := map[string]bool{}
		page := ""
		for {
			if err := ctx.Err(); err != nil {
				return err
			}
			if tokens[page] || len(tokens) >= 32 {
				return errors.New("directory pagination limit or cycle")
			}
			tokens[page] = true
			fs, next, e := source.List(ctx, id, page)
			if e != nil {
				return e
			}
			total += len(fs)
			if total > 128 {
				return errors.New("preview tree entry limit exceeded")
			}
			all = append(all, fs...)
			if next == "" {
				break
			}
			page = next
		}
		sort.Slice(all, func(i, j int) bool { return all[i].ID < all[j].ID })
		names, e := siblingNames(all)
		if e != nil {
			return e
		}
		for i, f := range all {
			if seen[f.ID] || f.Trashed {
				return errors.New("duplicate or removed tree identity")
			}
			seen[f.ID] = true
			path := append(append([]string(nil), parent...), names[i])
			units := 0
			for _, n := range path {
				units += len(utf16.Encode([]rune(n))) + 1
			}
			if units > 180 {
				return errors.New("preview path length limit exceeded")
			}
			if f.MimeType == FolderMime {
				plan.Entries = append(plan.Entries, TreeEntry{Path: path, File: f, Directory: true})
				if e = walk(f.ID, path, depth+1); e != nil {
					return e
				}
				continue
			}
			if _, e = key(f); e != nil || f.Size == nil || *f.Size > PreviewMaxBytes || *f.Size == 0 {
				plan.Unsupported++
				continue
			}
			plan.Entries = append(plan.Entries, TreeEntry{Path: path, File: f})
		}
		return nil
	}
	if err = walk(root, nil, 0); err != nil {
		return TreePlan{}, fmt.Errorf("tree plan incomplete: %w", err)
	}
	return plan, nil
}
