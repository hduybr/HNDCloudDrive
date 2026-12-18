//go:build windows && amd64

package wincloud

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hnd/clouddrive/drive"
)

func TestGoogleQuotaStateAccountBindingAndOfflineRestore(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 2, 2, 0, 0, 0, time.UTC)
	limit := int64(15_000_000_000)
	q := drive.AccountQuota{AccountID: "google-user-1", Email: "first@example.com", Limit: &limit,
		Usage: 9_500_000_000, DriveUsage: 7_000_000_000, TrashUsage: 150_000_000}
	if err := saveGoogleQuotaSnapshot(dir, q.AccountID, q, now); err != nil {
		t.Fatal(err)
	}
	if err := saveGoogleQuotaSnapshot(dir, q.AccountID, q, now.Add(time.Minute)); err != nil {
		t.Fatalf("atomic quota refresh failed: %v", err)
	}
	got, when, err := loadGoogleQuotaSnapshot(dir, q.AccountID, now.Add(15*time.Minute))
	if err != nil || got.Limit == nil || *got.Limit != limit || got.Usage != q.Usage || got.DriveUsage != q.DriveUsage || !when.Equal(now.Add(time.Minute)) {
		t.Fatalf("offline quota was not restored from correct account: %+v %v %v", got, when, err)
	}
	if _, _, err = loadGoogleQuotaSnapshot(dir, "second-user", now); err == nil {
		t.Fatal("quota cache leaked between Google identities")
	}
	if err = saveGoogleQuotaSnapshot(dir, "second-user", q, now); err == nil {
		t.Fatal("cross-account quota write accepted")
	}
	if _, _, err = loadGoogleQuotaSnapshot(dir, q.AccountID, now.Add(400*24*time.Hour)); err == nil {
		t.Fatal("unbounded stale cloud quota accepted")
	}
	if _, _, err = loadGoogleQuotaSnapshot(dir, q.AccountID, now.Add(-3*time.Minute)); err == nil {
		t.Fatal("future-dated cloud quota accepted")
	}
}

func TestGoogleQuotaCacheRejectsUnexpectedWindowsReparse(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "cloud-quota.json")
	if err := os.Mkdir(file, 0700); err != nil {
		t.Fatal(err)
	}
	q := drive.AccountQuota{AccountID: "a", Usage: 20}
	if err := saveGoogleQuotaSnapshot(dir, "a", q, time.Now()); err == nil {
		t.Fatal("replaced directory accepted as quota cache")
	}
	_, _, err := loadGoogleQuotaSnapshot(dir, "a", time.Now())
	if err == nil || errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unsafe path not detected: %v", err)
	}
}

func TestGoogleQuotaExplorerLabelUsesCloudOnly(t *testing.T) {
	limit := int64(15 << 30)
	q := personalCapacity(drive.AccountQuota{AccountID: "a", Limit: &limit, Usage: 19 << 29, DriveUsage: 7 << 30})
	label := googleQuotaDriveLabel(q, false)
	if !strings.Contains(label, "dùng 9.5 GB") || !strings.Contains(label, "còn 5.5 GB") || !strings.Contains(label, "15.0 GB") || strings.Contains(label, "254.9") {
		t.Fatalf("Explorer quota label not Google cloud quota: %q", label)
	}
	if !strings.Contains(googleQuotaDriveLabel(q, true), "gần nhất") {
		t.Fatal("cached quota value not marked")
	}
	unknown := googleQuotaDriveLabel(personalCapacity(drive.AccountQuota{Usage: 10}), false)
	if unknown != "Google Drive" {
		t.Fatalf("unbounded quota was fabricated: %s", unknown)
	}
	over := personalCapacity(drive.AccountQuota{AccountID: "a", Limit: &limit, Usage: 20_000_000_000})
	if !strings.Contains(googleQuotaDriveLabel(over, false), "0 B") {
		t.Fatal("over-capacity remaining must clamp at zero")
	}
}
