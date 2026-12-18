package drive

import (
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// WorkspaceLinkMime is an internal, LOCAL-ONLY representation of a Google
// Workspace file. It is never uploaded or written as cloud metadata.
// Google-native Docs, Sheets and Slides cannot use files.get?alt=media.
const WorkspaceLinkMime = "application/x-hnd-google-workspace-link"

// WorkspaceLinkBytes returns a standard Windows InternetShortcut. The Drive
// identifier is validated before it is interpolated into a fixed Google URL.
// No OAuth token or private file content is embedded in the shortcut.
func WorkspaceLinkBytes(id string) ([]byte, error) {
	if !validID(id) {
		return nil, errors.New("invalid Google Workspace link ID")
	}
	return []byte("[InternetShortcut]\r\nURL=https://drive.google.com/open?id=" + id + "\r\n"), nil
}
func isWorkspaceNative(f File) bool {
	return f.MimeType != FolderMime && strings.HasPrefix(f.MimeType, "application/vnd.google-apps.")
}

// ProjectWorkspaceLinks creates a separate, immutable Windows view of a
// validated *raw Google* catalog. The raw feed and change cursor are never
// rewritten: the caller saves those unmodified in desired.json, and uses the
// returned view solely for CFAPI projection and content retrieval.
//
// Preserve actual binary file names whenever a native .url link would
// collide. A Google-native link gets a deterministic, portable fallback
// instead of renaming the user's existing binary file.
func ProjectWorkspaceLinks(raw NamespaceIndex) (NamespaceIndex, error) {
	limits := DefaultNamespaceLimits()
	if e := raw.Validate(limits); e != nil {
		return NamespaceIndex{}, e
	}
	out := NamespaceIndex{RootID: raw.RootID, Cursor: raw.Cursor,
		Nodes: copyNodes(raw.Nodes), Departed: copyNodes(raw.Departed)}
	used := map[string]bool{}
	for _, n := range out.Nodes {
		if !isWorkspaceNative(n.File) {
			used[n.Parent+"\x00"+foldNamespace(n.LocalName)] = true
		}
	}
	ids := make([]string, 0)
	for id, n := range out.Nodes {
		if isWorkspaceNative(n.File) {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids) // The same catalog always generates the same link names.
	for _, id := range ids {
		n := out.Nodes[id]
		body, e := WorkspaceLinkBytes(id)
		if e != nil {
			return NamespaceIndex{}, e
		}
		preferred := n.File.Name + ".url"
		display := preferred
		token := n.Parent + "\x00" + foldNamespace(display)
		if !portableName(display) || used[token] {
			sum := sha256.Sum256([]byte(id))
			display = fmt.Sprintf("Google-link-%s.url", hex.EncodeToString(sum[:16]))
			token = n.Parent + "\x00" + foldNamespace(display)
			if used[token] {
				return NamespaceIndex{}, errors.New("Google Workspace shortcut name collision")
			}
		}
		used[token] = true
		h := sha256.Sum256(body)
		m := md5.Sum(body)
		length := int64(len(body))
		n.File.Name = display
		n.LocalName = display
		n.File.MimeType = WorkspaceLinkMime
		n.File.Size = &length
		n.File.SHA256 = hex.EncodeToString(h[:])
		n.File.MD5 = hex.EncodeToString(m[:])
		n.File.Capabilities.CanDownload = true
		out.Nodes[id] = n
	}
	if e := out.Validate(limits); e != nil {
		return NamespaceIndex{}, e
	}
	return out, nil
}
