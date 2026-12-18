//go:build windows && amd64

package wincloud

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"hnd/clouddrive/drive"
)

// ExistingAppWorkspace verifies a previously enrolled CFAPI root without
// connecting another sync worker, touching Google, deleting a snapshot or
// changing the current owner's exclusive workspace lease.
func ExistingAppWorkspace() (string, error) {
	dir, err := AppStateDir()
	if err != nil {
		return "", err
	}
	if err = privateDir(dir); err != nil {
		return "", err
	}
	file := filepath.Join(dir, "applied.json")
	st, err := os.Lstat(file)
	if err != nil || !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > projectionLimit {
		return "", errors.New("the existing Cloud Files ledger is not ready")
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	var ledger projectionLedger
	if err = json.Unmarshal(raw, &ledger); err != nil {
		return "", errors.New("the existing Cloud Files ledger is invalid")
	}
	if ledger.Schema != 1 || ledger.LocalRoot == 0 || ledger.Account == "" || ledger.Applied.RootID == "" {
		return "", errors.New("the existing Cloud Files root is not enrolled")
	}
	if err = ledger.Applied.Validate(drive.DefaultNamespaceLimits()); err != nil {
		return "", fmt.Errorf("the existing Cloud Files ledger requires recovery: %w", err)
	}
	root := filepath.Join(dir, "Dynamic Preview")
	currentRoot, err := rootIdentity(root)
	if err != nil || currentRoot != ledger.LocalRoot {
		return "", errors.New("the existing Cloud Files registration is not ready")
	}
	return root, nil
}

// A Start Menu click when the tray is already running opens the existing
// workspace, rather than creating a second owner or showing a Google error.
func OpenExistingAppWorkspace() error {
	root, err := ExistingAppWorkspace()
	if err != nil {
		return err
	}
	id, err := rootIdentity(root)
	if err != nil {
		return err
	}
	mapped, e := AssignCloudDriveLetter(root, id, false)
	if e == nil && mapped.Letter != "" {
		root = mapped.Letter + string(filepath.Separator)
	}
	return exec.Command("explorer.exe", root).Start()
}

// The already-running tray owns the only writer. This brief probe neither
// starts another sync worker nor contacts Google or changes local queue files.
func AppAlreadyRunning() (bool, error) {
	dir, err := AppStateDir()
	if err != nil {
		return false, err
	}
	lease, err := acquirePreview(dir)
	if errors.Is(err, ErrPreviewAlreadyRunning) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	lease.Close()
	return false, nil
}

// The saved account and CFAPI identity can be reattached to Z: even when
// Google is currently unreachable. This never trusts a guessed path.
func PreviouslyEnrolledMyDrive() (string, uint64, error) {
	appDir, err := AppStateDir()
	if err != nil {
		return "", 0, err
	}
	dir := filepath.Join(filepath.Dir(appDir), "MyDriveReadOnly")
	if err := privateDir(dir); err != nil {
		return "", 0, err
	}
	name := filepath.Join(dir, "applied.json")
	st, err := os.Lstat(name)
	if err != nil || !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > projectionLimit {
		return "", 0, errors.New("My Drive has not been enrolled on this PC")
	}
	b, err := os.ReadFile(name)
	if err != nil {
		return "", 0, err
	}
	var ledger projectionLedger
	if json.Unmarshal(b, &ledger) != nil || ledger.Schema != 1 || ledger.Account == "" ||
		ledger.LocalRoot == 0 || ledger.Applied.RootID == "" {
		return "", 0, errors.New("invalid saved personal Drive root")
	}
	if err := ledger.Applied.Validate(drive.DefaultNamespaceLimits()); err != nil {
		return "", 0, err
	}
	root := filepath.Join(dir, "My Drive (Read Only)")
	current, err := rootIdentity(root)
	if err != nil || current != ledger.LocalRoot {
		return "", 0, errors.New("saved personal Drive registration changed")
	}
	return root, current, nil
}

func myDriveViewerOwnerDir() (string, error) {
	appDir, e := AppStateDir()
	if e != nil {
		return "", e
	}
	return filepath.Join(filepath.Dir(appDir), "MyDriveViewOwner"), nil
}
func acquireMyDriveViewerOwner() (*previewLease, error) {
	ownerDir, e := myDriveViewerOwnerDir()
	if e != nil {
		return nil, e
	}
	return acquirePreview(ownerDir)
}

// A second click on My Drive opens the existing Z: workspace rather than
// starting another viewing provider or displaying a misleading Google error.
func MyDriveViewerAlreadyRunning() (bool, error) {
	dir, err := myDriveViewerOwnerDir()
	if err != nil {
		return false, err
	}
	if _, err = os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	lease, err := acquirePreview(dir)
	if errors.Is(err, ErrPreviewAlreadyRunning) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	lease.Close()
	return false, nil
}
func OpenExistingMyDriveWorkspace() error {
	root, id, err := PreviouslyEnrolledMyDrive()
	if err != nil {
		return err
	}
	mapped, err := AssignCloudDriveLetter(root, id, true)
	if err == nil && mapped.Letter != "" {
		root = mapped.Letter + string(filepath.Separator)
	}
	return exec.Command("explorer.exe", root).Start()
}
