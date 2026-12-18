//go:build windows && amd64

package wincloud

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
	"time"

	"hnd/clouddrive/drive"
)

// A quota snapshot is only display data. It never grants space to queued
// writes and is never a replacement for a fresh Google quota response.
// Store it outside Z: to avoid exposing an HND metadata file in My Drive.
type googleQuotaSnapshot struct {
	Schema     int                `json:"schema"`
	AccountID  string             `json:"account_id"`
	RecordedAt time.Time          `json:"recorded_at"`
	Quota      drive.AccountQuota `json:"quota"`
}

const googleQuotaSchema = 1
const maxQuotaSnapshotBytes = 4096

func validateGoogleQuota(account string, q drive.AccountQuota) error {
	if account == "" || len(account) > 512 || q.AccountID != account ||
		q.Usage < 0 || q.DriveUsage < 0 || q.TrashUsage < 0 ||
		q.DriveUsage > q.Usage && q.Usage != 0 ||
		q.Limit != nil && *q.Limit < 0 {
		return errors.New("Google quota not bound to the verified current account")
	}
	return nil
}

func saveGoogleQuotaSnapshot(dir, account string, q drive.AccountQuota, now time.Time) error {
	if err := validateGoogleQuota(account, q); err != nil {
		return err
	}
	if err := privateDir(dir); err != nil {
		return err
	}
	state := googleQuotaSnapshot{Schema: googleQuotaSchema, AccountID: account, RecordedAt: now.UTC(), Quota: q}
	data, err := json.Marshal(state)
	if err != nil || len(data) > maxQuotaSnapshotBytes {
		return errors.New("invalid Google quota snapshot")
	}
	// Never follow a pre-existing symlink/reparse point placed at our state path.
	target := filepath.Join(dir, "cloud-quota.json")
	if existing, e := os.Lstat(target); e == nil && !existing.Mode().IsRegular() {
		return errors.New("unsafe existing Google quota state")
	} else if e != nil && !errors.Is(e, os.ErrNotExist) {
		return e
	}
	f, err := os.CreateTemp(dir, ".cloud-quota-*.tmp")
	if err != nil {
		return err
	}
	temp := f.Name()
	defer os.Remove(temp)
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(temp, target)
}

func loadGoogleQuotaSnapshot(dir, account string, now time.Time) (drive.AccountQuota, time.Time, error) {
	var empty drive.AccountQuota
	if err := privateDir(dir); err != nil {
		return empty, time.Time{}, err
	}
	file := filepath.Join(dir, "cloud-quota.json")
	st, err := os.Lstat(file)
	if err != nil {
		return empty, time.Time{}, err
	}
	if !st.Mode().IsRegular() || st.Size() < 1 || st.Size() > maxQuotaSnapshotBytes {
		return empty, time.Time{}, errors.New("unsafe Google quota cache file")
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return empty, time.Time{}, err
	}
	var v googleQuotaSnapshot
	if err := json.Unmarshal(data, &v); err != nil ||
		v.Schema != googleQuotaSchema || v.AccountID != account ||
		validateGoogleQuota(account, v.Quota) != nil ||
		v.RecordedAt.IsZero() || v.RecordedAt.After(now.Add(2*time.Minute)) ||
		v.RecordedAt.Before(now.Add(-365*24*time.Hour)) {
		return empty, time.Time{}, errors.New("stale, corrupted or cross-account Google quota snapshot")
	}
	return v.Quota, v.RecordedAt, nil
}

// Explorer's SUBST bar remains the physical NTFS size; changing that bar
// genuinely requires a separate file-system driver. Show only the truthful
// cloud quota in the HND-owned drive name, and mark cached numbers clearly.
func googleQuotaDriveLabel(q ProviderCapacity, stale bool) string {
	if q.UnlimitedOrUnknown {
		return "Google Drive" // Never invent 'unlimited' or a 0-byte limit
	}
	remaining := q.LimitBytes - q.UsageBytes
	if remaining < 0 {
		remaining = 0
	}
	label := fmt.Sprintf("Google Drive · dùng %s · còn %s / %s", prettyQuotaBytes(q.UsageBytes), prettyQuotaBytes(remaining), prettyQuotaBytes(q.LimitBytes))
	if stale {
		label += " (gần nhất)"
	}
	return label
}

// Targeted shell update only for the exact known mapped letter. It changes
// no disk geometry, mount, data, or kernel configuration.
func notifyGoogleQuotaDriveLabel(letter string) {
	if len(letter) != 2 || letter[1] != ':' {
		return
	}
	path, err := windows.UTF16PtrFromString(letter + "\\")
	if err != nil {
		return
	}
	const shcneUpdateItem = 0x00002000
	const shcnfPathW = 0x0005
	hndNotifyAssociations.Call(shcneUpdateItem, shcnfPathW, uintptr(unsafe.Pointer(path)), 0)
	runtime.KeepAlive(path)
}
