//go:build windows && amd64

package wincloud

import (
	"errors"
	"os"
)

func AdditionalGoogleViewerAlreadyRunning(accountID string) (bool, error) {
	dir, e := additionalGoogleDir(accountID)
	if e != nil {
		return false, e
	}
	ownerDir := dir + ".owner"
	if _, e = os.Lstat(ownerDir); errors.Is(e, os.ErrNotExist) {
		return false, nil
	} else if e != nil {
		return false, e
	}
	lease, e := acquirePreview(ownerDir)
	if errors.Is(e, ErrPreviewAlreadyRunning) {
		return true, nil
	}
	if e != nil {
		return false, e
	}
	lease.Close()
	return false, nil
}
