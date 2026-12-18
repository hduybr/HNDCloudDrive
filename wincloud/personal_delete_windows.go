//go:build windows && amd64

package wincloud

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"

	"hnd/clouddrive/drive"
)

// An empty enrolled directory is eligible only if its exact local CFAPI
// placeholder remains pristine and no descendant is known in the ledger.
// The background worker separately checks actual Google folder membership.
func emptyEnrolledFolder(index drive.NamespaceIndex, id string) bool {
	for _, child := range index.Nodes {
		if child.Parent == id {
			return false
		}
	}
	return true
}
func (p *dynamicProjection) cleanEmptyPersonalFolder(n drive.NamespaceNode, full string) bool {
	if n.File.MimeType != drive.FolderMime || n.File.Size != nil ||
		n.File.ID == p.state.Applied.RootID || n.LocalName != n.File.Name ||
		!emptyEnrolledFolder(p.state.Applied, n.File.ID) {
		return false
	}
	return p.localFolderEmpty(n, full)
}
func (p *dynamicProjection) localFolderEmpty(n drive.NamespaceNode, full string) bool {
	info, err := p.inspect(full, n, true)
	if err != nil || !info.directory || info.dirty {
		return false
	}
	entries, err := os.ReadDir(full)
	return err == nil && len(entries) == 0
}

// Validation runs before installing the CFAPI Delete callback, never from
// the callback itself: Windows may hold the source with an exclusive Delete
// handle, so re-opening it during ACK_DELETE can fail with READ_ONLY_VOLUME.
// This is a bounded admission check, not proof against a concurrent edit
// after admission; that race remains a release safety gate.
type personalDeleteCandidate struct {
	node drive.NamespaceNode
	path string
	root uint64
}

func confirmPersonalDeleteClean(c personalDeleteCandidate) error {
	path, e := windows.UTF16PtrFromString(c.path)
	if e != nil {
		return e
	}
	handle, e := windows.CreateFile(path, windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if e != nil {
		return errors.New("Google local placeholder cannot be reopened for delete verification")
	}
	defer windows.CloseHandle(handle)
	info, e := inspectNativeHandle(handle, c.node.File.ID, c.root)
	if e != nil || info.dirty {
		return errors.New("Google file has unsynced changes or its Cloud Files identity changed")
	}
	if c.node.File.MimeType == drive.FolderMime {
		if !info.directory || c.node.File.Size != nil {
			return errors.New("Google folder identity or type changed before Delete")
		}
		entries, readErr := os.ReadDir(c.path)
		if readErr != nil || len(entries) != 0 {
			return errors.New("Google folder gained local contents before Delete")
		}
		return nil
	}
	if info.directory || c.node.File.Size == nil ||
		info.size != *c.node.File.Size || info.stamp != c.node.File.SHA256 {
		return errors.New("Google file was modified after delete enrollment")
	}
	return nil
}

// ConfigurePersonalVaultDelete accepts only pristine empty registered folders. The CFAPI callback
// fsyncs an immutable C: intent before Explorer is allowed to delete.
// Unknown/dirty/nonempty/native objects continue to be protected.
func ConfigurePersonalVaultDelete(w *personalWriter) error {
	if w == nil || w.p == nil || w.p.fs == nil || w.scope == nil || w.vault == nil ||
		w.vaultID == "" || w.vault.vault != w.vaultID ||
		w.vault.account != w.account || w.vault.root != w.scope.Root.ID ||
		w.p.state.Account != w.account || w.p.state.Applied.RootID != w.scope.Root.ID ||
		filepath.Base(w.p.fs.path) != "My Drive (Read Only)" ||
		!w.p.fs.provider.denyChanges.Load() {
		return errors.New("Google Recovery vault not safely bound to personal Z:")
	}
	clean := make(map[string]personalDeleteCandidate)
	// Every post-admission Cloud Files file close invalidates the old proof.
	// The next quiet worker cycle must verify the file again. This fence is
	// deliberately conservative: even a read-only close denies stale Delete.
	touched := new(sync.Map)
	// Build the parent set once. Include protected and unprojectable children:
	// no folder containing any enrolled item may enter the delete allowlist.
	applied := w.p.state.Applied
	occupied := make(map[string]bool)
	for _, n := range applied.Nodes {
		occupied[n.Parent] = true
	}
	for id, n := range applied.Nodes {
		if n.File.MimeType != drive.FolderMime || n.File.ID != id || n.File.Size != nil ||
			n.LocalName != n.File.Name || id == applied.RootID || occupied[id] ||
			w.p.protected[id] || id == w.vaultID || !eligibleProjection(n) || n.File.Trashed {
			continue
		}
		full, err := projectionPath(w.p.fs.path, w.p.state.Applied, id)
		if err != nil {
			continue
		}
		candidate := personalDeleteCandidate{node: n, path: full, root: w.p.state.LocalRoot}
		if w.p.localFolderEmpty(n, full) && confirmPersonalDeleteClean(candidate) == nil {
			clean[id] = candidate
		}
	}
	onClose := func(info *callbackInfo) {
		if info == nil || info.Identity == nil || info.IdentityLength == 0 ||
			info.IdentityLength > 512 {
			return
		}
		id, _, valid := decodeNativeIdentity(string(unsafe.Slice(
			(*byte)(info.Identity), int(info.IdentityLength))))
		if valid {
			// Notify the single-owner snapshot worker of a closed
			// placeholder. Never read a file or contact Google here.
			notifyPersonalLocalClose(w.localWake)
			if _, ok := clean[id]; ok {
				touched.Store(id, true)
			}
		}
	}
	// Capture no mutable p.state pointers in the callback closure.
	handler := func(info *callbackInfo) error {
		if info == nil || info.Identity == nil || info.IdentityLength < 1 || info.IdentityLength > 512 {
			return errors.New("unknown personal Google delete")
		}
		id, stamp, valid := decodeNativeIdentity(string(unsafe.Slice(
			(*byte)(info.Identity), int(info.IdentityLength))))
		candidate, ok := clean[id]
		if !valid || !ok {
			return errors.New("unregistered personal Google delete")
		}
		if _, recentlyClosed := touched.Load(id); recentlyClosed {
			return errors.New("Google file changed or was opened after delete enrollment; recheck required")
		}
		n := candidate.node
		if n.File.MimeType != drive.FolderMime || stamp != "" || info.FileSize != 0 {
			return errors.New("only enrolled pristine empty Google folders can be deleted safely")
		}
		// Windows can hold an exclusive Delete handle inside this callback.
		// Never reopen/hydrate the placeholder from here; doing so can fail
		// with STATUS_CLOUD_FILE_READ_ONLY_VOLUME. The eligibility snapshot
		// is built outside the callback, before the durable C: receipt.
		_, err := w.vault.Stage(n)
		return err
	}
	provider := w.p.fs.provider
	provider.mu.Lock()
	provider.stageScopedDelete = handler
	provider.onFileClose = onClose
	provider.mu.Unlock()
	return nil
}
