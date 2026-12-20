//go:build windows && amd64 && !hnd_workspace_public_oauth

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDesktopReadinessDoesNotProvisionAndRejectsWriterArgs(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LOCALAPPDATA", dir)
	var out, errOut bytes.Buffer
	if code := run([]string{"--check-ready"}, &out, &errOut); code != 0 || errOut.Len() != 0 {
		t.Fatal(code, errOut.String())
	}
	var info struct {
		Version, Author string
		OAuthReady      bool `json:"oauth_ready"`
	}
	if err := json.Unmarshal(out.Bytes(), &info); err != nil || info.OAuthReady || info.Version != Version || info.Author != Author {
		t.Fatal("expected clean not-ready profile", err)
	}
	out.Reset()
	if code := run([]string{"--version"}, &out, &errOut); code != 0 || !strings.Contains(out.String(), Version) {
		t.Fatal("wrong stamp")
	}
	for _, args := range [][]string{{"--install"}, {"--setup"}, {"--google-fixture", "--create-one-folder-six-versions"}, {"--check-ready", dir}, {"--sync-live-test"}, {"--restore-google-drive"}, {"--open", filepath.Join(dir, "outside")}} {
		out.Reset()
		errOut.Reset()
		if code := run(args, &out, &errOut); code != 2 || out.Len() != 0 {
			t.Fatal("unsafe option", args, code)
		}
	}
	rows, err := os.ReadDir(dir)
	if err != nil || len(rows) != 0 {
		t.Fatal("read-only commands changed the test profile", err)
	}
}
