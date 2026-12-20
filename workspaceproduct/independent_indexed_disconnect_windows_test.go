//go:build windows

package workspaceproduct_test

import (
	"context"
	"errors"
	"net"
	"net/http"
	"path/filepath"
	"testing"
)

type qaIndexReconnectTransport struct {
	online   bool
	blocked  int
	provider *qaIndexCloud
}

func (f *qaIndexReconnectTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if !f.online {
		f.blocked++
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("generated fixture network unavailable")}
	}
	return f.provider.RoundTrip(r)
}

func TestIndependentIndexedOrdinaryFolderReconnect(t *testing.T) {
	// Both peers use ordinary NTFS fixture directories and an in-memory
	// provider. The disconnected transport cannot access real Drive or sign-in.
	provider := &qaIndexCloud{t: t, entries: map[string]qaIndexObject{}}
	wire := &qaIndexReconnectTransport{online: true, provider: provider}
	oldTransport := http.DefaultTransport
	http.DefaultTransport = wire
	t.Cleanup(func() { http.DefaultTransport = oldTransport })

	top := t.TempDir()
	writer := qaIndexNewPeer(t, filepath.Join(top, "writer"), true)
	reader := qaIndexNewPeer(t, filepath.Join(top, "reader"), false)
	writer.write(t, qaIndexFile, "synced base")
	if r := writer.step(t); r.Published != 1 || provider.folderCreates != 1 || provider.fileCreates != 1 {
		t.Fatalf("baseline was not published exactly once: %+v", r)
	}
	if r := reader.step(t); r.Pulled != 1 {
		t.Fatalf("baseline was not pulled by the reader: %+v", r)
	}
	reader.check(t, qaIndexFile, "synced base")

	beforeReserves, beforeFolders, beforeVersions := provider.reservations, provider.folderCreates, provider.fileCreates
	wire.online = false
	for _, content := range []string{"first offline edit", "last complete offline edit"} {
		writer.write(t, qaIndexFile, content)
		beforeBlocked := wire.blocked
		r, err := writer.coordinator.Cycle(context.Background())
		if err == nil || wire.blocked <= beforeBlocked || r.Published != 0 || r.Pulled != 0 || r.Registered != 0 {
			t.Fatalf("disconnected cycle did not fail closed: %+v, %v", r, err)
		}
		writer.check(t, qaIndexFile, content)
		reader.check(t, qaIndexFile, "synced base")
		if provider.reservations != beforeReserves || provider.folderCreates != beforeFolders || provider.fileCreates != beforeVersions {
			t.Fatal("disconnected cycle changed the mock remote workspace")
		}
	}

	// Reconnect on the same bound coordinate path; no enrollment or consent
	// step is needed. The worker syncs current complete bytes, not every
	// unstaged intermediate save.
	wire.online = true
	if r := writer.step(t); r.Published != 1 || provider.folderCreates != beforeFolders || provider.fileCreates != beforeVersions+1 {
		t.Fatalf("reconnect didn't publish exactly one revision to the existing folder: %+v", r)
	}
	if r := reader.step(t); r.Pulled != 1 {
		t.Fatalf("reader did not pull reconnected revision: %+v", r)
	}
	writer.check(t, qaIndexFile, "last complete offline edit")
	reader.check(t, qaIndexFile, "last complete offline edit")

	if r := writer.step(t); r.Published != 0 || r.Pulled != 0 {
		t.Fatalf("subsequent writer pass duplicated settled work: %+v", r)
	}
	if r := reader.step(t); r.Published != 0 || r.Pulled != 0 {
		t.Fatalf("subsequent reader pass duplicated settled work: %+v", r)
	}
	if provider.folderCreates != beforeFolders || provider.fileCreates != beforeVersions+1 {
		t.Fatal("settled passes duplicated the remote folder or its revision")
	}
}
