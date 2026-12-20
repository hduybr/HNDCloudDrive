// Package workspaceproduct orchestrates a small, dedicated, opt-in workspace.
// It has no access to ordinary My Drive data, public Preview or Cloud Files.
package workspaceproduct

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"regexp"

	"hnd/clouddrive/workspace"
)

const (
	MaxDocuments         = 64
	MaxDataSize    int64 = 5 << 20
	maxScanEntries       = 256
)

var (
	ErrScope     = errors.New("product workspace identity or filename is not accepted")
	ErrInventory = errors.New("product workspace inventory is incomplete or inconsistent")
	ErrDocument  = errors.New("one or more workspace documents could not be synchronized")
	ErrLimit     = errors.New("product workspace capacity exceeded; no reconciliation started")
	ErrBusy      = errors.New("product workspace worker is already running")
	workspaceID  = regexp.MustCompile("^[A-Za-z0-9_-]{1,100}$")
	digest       = regexp.MustCompile("^[0-9a-f]{64}$")
)

type Document struct {
	Name string
	Key  string
}

func DocumentForName(s string) (Document, error) {
	key, e := workspace.ProductDocumentKey(s)
	if e != nil {
		return Document{}, ErrScope
	}
	return Document{Name: s, Key: key}, nil
}

func content(b []byte) (hash string, n int64) {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:]), int64(len(b))
}

// isTransientName recognizes known incomplete editor/browser downloads.
// It never uses a broad substring test against ordinary user filenames.
func isTransientName(name string) bool { return workspace.ProductTransientName(name) }
