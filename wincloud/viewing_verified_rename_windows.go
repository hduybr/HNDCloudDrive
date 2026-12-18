//go:build windows && amd64

package wincloud

import (
	"errors"
	"fmt"
	"runtime"

	"golang.org/x/sys/windows"
	"hnd/clouddrive/drive"
)

// Reconcile a verified provider-initiated CFAPI rename without attributing
// the Windows-generated NOT_IN_SYNC bit to the user. The pending transaction
// and original placeholder ID are rechecked before touching the in-sync flag.
// Only unhydrated, unedited native placeholders are eligible. A hydrated file
// could contain user bytes and must remain deferred until those bytes are
// independently verified.
func (p *dynamicProjection) confirmOwnReadOnlyRename(full string, node drive.NamespaceNode) error {
	if !p.fs.provider.denyChanges.Load() {
		return nil
	}
	utf, e := windows.UTF16PtrFromString(full)
	if e != nil {
		return e
	}
	h, e := windows.CreateFile(utf, windows.FILE_READ_ATTRIBUTES|windows.FILE_WRITE_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if e != nil {
		return errors.Join(errProjectionDeferred, e)
	}
	defer windows.CloseHandle(h)
	before, e := inspectNativeHandle(h, node.File.ID, p.state.LocalRoot)
	if e != nil {
		return errors.Join(errProjectionDeferred, e)
	}
	if node.File.MimeType == drive.FolderMime {
		if !before.directory {
			return errProjectionDeferred
		}
	} else {
		if node.File.Size == nil || before.directory || before.size != *node.File.Size ||
			before.stamp != node.File.SHA256 || !before.partial || before.onDisk != 0 {
			return fmt.Errorf("%w: remote rename contains a locally edited/hydrated payload", errProjectionDeferred)
		}
	}
	// Validate that the exact cloud change is still durably journaled.
	pending := p.state.Pending
	if pending == nil || !pending.Move || pending.Target.File.ID != node.File.ID ||
		pending.Target.Parent != node.Parent || pending.Target.LocalName != node.LocalName {
		return errors.New("refuse in-sync rename outside durable cloud transaction")
	}
	r, _, _ := setNativeInSync.Call(uintptr(h), 1, 0, 0)
	runtime.KeepAlive(utf)
	if e = hresult("mark verified remote rename in-sync", r); e != nil {
		return e
	}
	after, e := inspectNativeHandle(h, node.File.ID, p.state.LocalRoot)
	if e != nil || after.dirty || after.directory != before.directory ||
		after.size != before.size || after.stamp != before.stamp {
		return errors.Join(e, errors.New("verified remote rename did not become in-sync"))
	}
	return nil
}
