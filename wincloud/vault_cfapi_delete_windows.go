//go:build windows && amd64

package wincloud

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"unsafe"

	"hnd/clouddrive/drive"
)

// EnableGeneratedScopedDeleteCallback is an isolated integration fixture,
// NOT general personal Z: deletion enablement. Only a freshly generated
// HNDCloudDrive-dynamic-<nonce> Google mutation scope may turn this on.
//
// Cloud Files' delete callback may run while Windows owns an exclusive
// source-file handle: never try to open/hydrate that placeholder or call
// Google inside the callback. Only prevalidated immutable metadata is
// read and the private C: intent is synchronously fsynced before ACK.
func EnableGeneratedScopedDeleteCallback(ctx context.Context, p *dynamicProjection, scope *drive.MutationScope, q *VaultQueue) error {
	if p == nil || p.fs == nil || scope == nil || q == nil || !p.fs.connected ||
		!p.fs.provider.denyChanges.Load() ||
		!strings.HasPrefix(scope.Root.Name, "HNDCloudDrive-dynamic-") ||
		len(scope.Root.Name) != len("HNDCloudDrive-dynamic-")+24 ||
		p.state.Applied.RootID != scope.Root.ID ||
		p.state.Account != q.account || q.root != scope.Root.ID {
		return errors.New("user My Drive and non-generated roots cannot enable delete callback")
	}
	if e := scope.Verify(ctx); e != nil {
		return e
	}
	enrolled := scope.Enrollment()
	authorized := map[string]bool{}
	for _, id := range enrolled.Issued {
		authorized[id] = true
	}
	if !authorized[q.vault] {
		return errors.New("recovery vault not owned by generated Google scope")
	}
	dirRoot := filepath.Clean(p.fs.path)
	candidates := map[string]drive.NamespaceNode{}
	for id, node := range p.state.Applied.Nodes {
		if !authorized[id] || node.File.MimeType == drive.FolderMime {
			continue
		}
		if node.File.Size == nil || *node.File.Size < 0 || node.File.SHA256 == "" ||
			node.File.ID != id || node.File.Trashed {
			return errors.New("unverified generated deletion placeholder")
		}
		path, e := projectionPath(dirRoot, p.state.Applied, id)
		if e != nil {
			return e
		}
		info, e := p.inspect(path, node, false)
		if e != nil || info.dirty || info.directory || info.size != *node.File.Size {
			return errors.New("generated file is not a pristine deletion baseline")
		}
		candidates[id] = node
	}
	if len(candidates) == 0 {
		return errors.New("no pristine generated files to delete")
	}
	// A private immutable mapping is captured before CFAPI callback registration.
	handler := func(info *callbackInfo) error {
		if info == nil || info.Identity == nil || info.IdentityLength == 0 || info.IdentityLength > 512 {
			return errors.New("unverified delete identity")
		}
		id, stamp, ok := decodeNativeIdentity(string(unsafe.Slice((*byte)(info.Identity), int(info.IdentityLength))))
		node, issued := candidates[id]
		if !ok || !issued || stamp == "" || stamp != node.File.SHA256 ||
			node.File.Size == nil || info.FileSize != *node.File.Size {
			return errors.New("delete callback did not match an unchanged generated file ID and checksum")
		}
		_, e := q.Stage(node)
		return e
	}
	p.fs.provider.mu.Lock()
	defer p.fs.provider.mu.Unlock()
	if p.fs.provider.stageScopedDelete != nil {
		return errors.New("generated cloud deletion callback already active")
	}
	p.fs.provider.stageScopedDelete = handler
	return nil
}

// DisableGeneratedScopedDeleteCallback is safe during scope teardown only
// after Windows' disconnected CFAPI callback has stopped.
func DisableGeneratedScopedDeleteCallback(p *dynamicProjection) {
	if p == nil || p.fs == nil {
		return
	}
	p.fs.provider.mu.Lock()
	p.fs.provider.stageScopedDelete = nil
	p.fs.provider.mu.Unlock()
}
