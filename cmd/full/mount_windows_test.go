//go:build windows && amd64

package main

import (
	"encoding/json"
	"golang.org/x/oauth2"
	"hnd/clouddrive/auth"
	"strings"
	"testing"
)

func TestMountEnvIsolation(t *testing.T) {
	t.Setenv("RCLONE_DRIVE_TOKEN_URL", "https://example.invalid")
	t.Setenv("RCLONE_RC_NO_AUTH", "true")
	a := &auth.FullAccount{ID: "A", Client: json.RawMessage(`{"installed":{"client_id":"fake.apps.googleusercontent.com","client_secret":"synthetic"}}`), Token: &oauth2.Token{AccessToken: "sample"}}
	env, e := childEnv(a)
	if e != nil {
		t.Fatal(e)
	}
	flat := strings.Join(env, "\n")
	if strings.Contains(flat, "example.invalid") || strings.Contains(flat, "NO_AUTH") || !strings.Contains(flat, "RCLONE_CONFIG_HND_SCOPE=drive") {
		t.Fatal("environment not isolated")
	}
	b := *a
	b.ID = "B"
	if b.Key() == a.Key() {
		t.Fatal("overlapping caches")
	}
}
func TestPendingBlocksShutdown(t *testing.T) {
	for _, s := range []cacheStats{{UploadsInProgress: 1}, {UploadsQueued: 1}, {ErroredFiles: 1}, {OutOfSpace: true}} {
		if !s.busy() {
			t.Fatal("unsafe close")
		}
	}
	if (cacheStats{}).busy() {
		t.Fatal("idle")
	}
}
