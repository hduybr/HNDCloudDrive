//go:build windows && amd64

package wincloud

import (
	"os"
	"path/filepath"
	"testing"
)

func TestViewerLanguagePersistence(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	path, err := previewLanguagePath()
	if err != nil {
		t.Fatal(err)
	}
	if got := loadPreviewLanguage(); got != previewVietnamese {
		t.Fatalf("missing preference: %q", got)
	}
	for _, lang := range []previewLanguage{previewEnglish, previewVietnamese, previewEnglish} {
		if err = savePreviewLanguage(lang); err != nil {
			t.Fatal(err)
		}
		if got := loadPreviewLanguage(); got != lang {
			t.Fatalf("want %q, got %q", lang, got)
		}
	}
	if err = savePreviewLanguage("fr"); err == nil || loadPreviewLanguage() != previewEnglish {
		t.Fatal("invalid selection disturbed the previous preference")
	}
	for _, raw := range []string{"", "EN", "en\nwrong", "en\x00", "vi\n", "\xef\xbb\xbfen"} {
		if err = os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if got := loadPreviewLanguage(); got != previewVietnamese {
			t.Fatalf("invalid or Vietnamese preference %q loaded as %q", raw, got)
		}
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(entries) != 1 || entries[0].Name() != filepath.Base(path) {
		t.Fatalf("unexpected preference directory entries: %v, %v", entries, err)
	}
}

func TestViewerLanguageLabels(t *testing.T) {
	if viewerButtonLabel(previewVietnamese, vSettings, false) != "Cài đặt" ||
		viewerButtonLabel(previewEnglish, vSettings, false) != "Settings" ||
		viewerButtonLabel(previewEnglish, vConnect, true) != "Refresh" ||
		viewerButtonLabel(previewEnglish, vConnect, false) != "Sign in to Google" {
		t.Fatal("incorrect viewer settings or state-dependent label")
	}
	root := []viewerLocation{{id: "root", name: "root"}}
	if viewerPathLabel(previewEnglish, root, 0) != "0   ·   My Drive" ||
		viewerPathLabel(previewVietnamese, root, 0) != "0   ·   Drive của tôi" {
		t.Fatal("root label was not translated")
	}
	folder := append(root, viewerLocation{id: "folder", name: "Drive của tôi"})
	if got := viewerPathLabel(previewEnglish, folder, 1); got != "1   ·   Drive của tôi" {
		t.Fatalf("remote directory name changed: %q", got)
	}
}

func TestViewerLanguageIsolation(t *testing.T) {
	local, roaming := t.TempDir(), t.TempDir()
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv("APPDATA", roaming)
	session := filepath.Join(local, "HNDCloudDrive-Preview")
	if err := os.MkdirAll(session, 0700); err != nil {
		t.Fatal(err)
	}
	// These are generated sentinels, not encrypted personal data.
	for _, name := range []string{"metadata.dpapi", "desktop.dpapi"} {
		if err := os.WriteFile(filepath.Join(session, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := savePreviewLanguage(previewEnglish); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"metadata.dpapi", "desktop.dpapi"} {
		b, err := os.ReadFile(filepath.Join(session, name))
		if err != nil || string(b) != name {
			t.Fatalf("saved language changed %s: %v", name, err)
		}
	}
}

func TestViewerLanguageSaveFailureRetainsPreference(t *testing.T) {
	root := t.TempDir()
	t.Setenv("APPDATA", root)
	if err := savePreviewLanguage(previewEnglish); err != nil {
		t.Fatal(err)
	}
	// A config parent occupied by a file is not writable as a directory.
	blocked := t.TempDir()
	if err := os.WriteFile(filepath.Join(blocked, "HNDCloudDrive-Preview"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("APPDATA", blocked)
	if err := savePreviewLanguage(previewVietnamese); err == nil {
		t.Fatal("preference write unexpectedly succeeded")
	}
	t.Setenv("APPDATA", root)
	if got := loadPreviewLanguage(); got != previewEnglish {
		t.Fatalf("saved preference changed to %q", got)
	}
}
