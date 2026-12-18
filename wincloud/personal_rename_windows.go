//go:build windows && amd64

package wincloud

import (
	"errors"
	"unsafe"

	"hnd/clouddrive/drive"
)

const (
	renameSourceInScope uint32 = 0x2
	renameTargetInScope uint32 = 0x4
)

// CF_CALLBACK_PARAMETERS.Rename is an aligned C union. The source/target
// scope bits are supplied by the Cloud Files driver, not guessed from a
// user-entered filesystem path. Never perform network or disk I/O here.
type renameCallbackParameters struct {
	ParamSize  uint32
	_          uint32
	Flags      uint32
	_          uint32
	TargetPath uintptr
}

// AllowLocalRenameOnBoundRoot authorizes the OS to perform ordinary in-root
// Explorer rename/move on already-enrolled placeholders. After the OS commit
// the existing C: local-queue captures the durable move and conditional
// cloud patch. If a move is undone before capture, no cloud op is queued.
// Deleting objects remains a separate vault-journaled operation.
func AllowLocalRenameOnBoundRoot(p *dynamicProjection) error {
	if p == nil || p.fs == nil || !p.fs.connected ||
		!p.fs.provider.denyChanges.Load() ||
		p.state.Account == "" || p.state.LocalRoot == 0 {
		return errors.New("invalid Google Cloud Files root for renaming")
	}
	current, e := rootIdentity(p.fs.path)
	if e != nil || current != p.state.LocalRoot {
		return errors.New("Google root replaced")
	}
	nodes := make(map[string]drive.NamespaceNode, len(p.state.Applied.Nodes))
	for id, n := range p.state.Applied.Nodes {
		if n.File.ID == id && eligibleProjection(n) && !n.File.Trashed && n.File.MimeType != drive.WorkspaceLinkMime {
			nodes[id] = n
		}
	}
	handler := func(info *callbackInfo, params *fetchParams) error {
		if info == nil || params == nil || params.Size < uint32(unsafe.Sizeof(renameCallbackParameters{})) ||
			params.Flags&(renameSourceInScope|renameTargetInScope) != (renameSourceInScope|renameTargetInScope) ||
			info.Identity == nil || info.IdentityLength == 0 || info.IdentityLength > 512 {
			return errors.New("rename not entirely inside enrolled Google volume")
		}
		id, stamp, valid := decodeNativeIdentity(string(unsafe.Slice((*byte)(info.Identity), int(info.IdentityLength))))
		n, known := nodes[id]
		if !valid || !known {
			return errors.New("unrecognized Google rename identity")
		}
		if n.File.MimeType != drive.FolderMime {
			if stamp == "" || stamp != n.File.SHA256 || n.File.Size == nil || info.FileSize != *n.File.Size {
				return errors.New("rename identity/content version changed")
			}
		}
		// Windows already checked the TargetPath, it is non-null and
		// inside this registered root. No user-controlled strings cross
		// into the Google API from the callback.
		rp := (*renameCallbackParameters)(unsafe.Pointer(params))
		if rp.TargetPath == 0 {
			return errors.New("missing Windows rename target")
		}
		return nil
	}
	p.fs.provider.mu.Lock()
	p.fs.provider.allowUserRename = handler
	p.fs.provider.mu.Unlock()
	return nil
}
