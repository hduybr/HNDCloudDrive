//go:build windows

package workspaceproduct

import (
	"errors"
	"os"
	"path/filepath"

	"hnd/clouddrive/workspace"
	"hnd/clouddrive/workspace/gdrive"
)

const desktopIndexDir = "DriveDocumentIndex"
const desktopIndexSeal = "desktop-drive-document-index.dpapi"

// OpenDocumentIndex accepts no caller-supplied folder ID. Both seals and the
// index must match the exact local owner and the existing workspace anchor.
// Legacy absence is returned only if the directory and marker are both absent.
func (s *DesktopState) OpenDocumentIndex() (*gdrive.ProductIndexState, error) {
	if s == nil {
		return nil, ErrDesktopState
	}
	canonical, key, release, e := workspace.LockGuardedNTFSDirectory(s.dir)
	if e != nil {
		return nil, ErrDesktopState
	}
	defer release()
	if key != s.seed.RootKey {
		return nil, ErrDesktopState
	}
	return s.readDocumentIndex(canonical, key)
}

func (s *DesktopState) readDocumentIndex(canonical, key string) (*gdrive.ProductIndexState, error) {
	var b gdrive.Binding
	p := filepath.Join(s.dir, desktopIndexDir)
	seal := filepath.Join(canonical, desktopIndexSeal)
	if err := readDesktopSeal(seal, key, &b); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if _, e := os.Lstat(p); errors.Is(e, os.ErrNotExist) {
				return nil, nil
			}
		}
		return nil, ErrDesktopState
	}
	anchor, e := s.openAnchor(canonical)
	if e != nil || anchor.Binding() != b {
		return nil, ErrDesktopState
	}
	return gdrive.OpenProductIndexState(p, b)
}

// SealDocumentIndex is allowed only immediately after reserving/sealing a new
// app-owned anchor, and before activating that anchor in Google Drive.
func (s *DesktopState) SealDocumentIndex() (*gdrive.ProductIndexState, error) {
	if s == nil {
		return nil, ErrDesktopState
	}
	canonical, key, release, e := workspace.LockGuardedNTFSDirectory(s.dir)
	if e != nil {
		return nil, ErrDesktopState
	}
	defer release()
	if key != s.seed.RootKey {
		return nil, ErrDesktopState
	}
	have, e := s.readDocumentIndex(canonical, key)
	if e != nil || have != nil {
		return have, e
	}
	anchor, e := s.openAnchor(canonical)
	if e != nil {
		return nil, e
	}
	b := anchor.Binding()
	if e = writeDesktopSeal(filepath.Join(canonical, desktopIndexSeal), key, b); e != nil {
		return nil, e
	}
	return gdrive.CreateProductIndexState(filepath.Join(s.dir, desktopIndexDir), b)
}
