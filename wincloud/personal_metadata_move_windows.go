//go:build windows && amd64

package wincloud

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
	"hnd/clouddrive/drive"
)

// commitMetadataOnlyMove acknowledges a verified local Explorer rename
// without downloading or uploading even one byte of an untouched binary.
// The remote server has already atomically moved the SAME Google Drive ID
// against a strong ETag, and the local queue records that exact ACK on C:.
//
// Keep the original journal if Windows cannot confirm its own path/identity:
// the next cycle will resume idempotently rather than create a second file.
func (p *dynamicProjection) commitMetadataOnlyMove(i localProjectionIntent,
	node drive.NamespaceNode, next drive.NamespaceIndex, full string) (drive.NamespaceNode, error) {
	m := i.Mutation
	if !i.MetadataOnly || m.Kind != "move" || m.Directory ||
		m.Before.File.ID != node.File.ID || node.File.ID != m.ID ||
		node.File.SHA256 != m.SHA256 || node.File.Size == nil ||
		*node.File.Size != m.Size || node.Parent != m.Parent || node.LocalName != m.Name {
		return drive.NamespaceNode{}, errors.New("unverified metadata-only cloud move")
	}
	path, e := windows.UTF16PtrFromString(full)
	if e != nil {
		return drive.NamespaceNode{}, e
	}
	h, e := windows.CreateFile(path,
		windows.FILE_READ_ATTRIBUTES|windows.FILE_WRITE_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if e != nil {
		return drive.NamespaceNode{}, e
	}
	defer windows.CloseHandle(h)
	before, e := localProjectionInfo(h, p.state.LocalRoot)
	if e != nil {
		return drive.NamespaceNode{}, e
	}
	if !p.matchLocal(i, before) {
		return drive.NamespaceNode{}, errProjectionDeferred
	}
	// CfSetInSyncState changes metadata only, does not hydrate the blob.
	r, _, _ := setNativeInSync.Call(uintptr(h), 1, 0, 0)
	if e = hresult("acknowledge verified metadata-only move", r); e != nil {
		return drive.NamespaceNode{}, e
	}
	after, e := localProjectionInfo(h, p.state.LocalRoot)
	if e != nil || after.Info.dirty || after.ID != node.File.ID ||
		after.Info.stamp != node.File.SHA256 || after.Info.size != m.Size {
		return drive.NamespaceNode{}, errors.Join(e, errors.New("metadata-only file move not in-sync"))
	}
	state := p.state
	state.Applied = next
	if e = p.save(state); e != nil {
		return drive.NamespaceNode{}, e
	}
	p.fs.provider.mu.Lock()
	p.fs.provider.byID[node.File.ID] = node.File
	delete(p.fs.provider.blocked, node.File.ID)
	p.fs.provider.mu.Unlock()
	if e = os.Remove(p.localIntentPath()); e != nil {
		return drive.NamespaceNode{}, e
	}
	return node, nil
}
