//go:build windows && amd64

package wincloud

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"hnd/clouddrive/journal"
)

func historyFixture(t *testing.T) (string, *demoHistory) {
	t.Helper()
	parent := t.TempDir()
	root := filepath.Join(parent, "root")
	if e := os.Mkdir(root, 0700); e != nil {
		t.Fatal(e)
	}
	file := filepath.Join(root, sampleDocument)
	seed := []byte("initial")
	if e := os.WriteFile(file, seed, 0600); e != nil {
		t.Fatal(e)
	}
	q, e := journal.Open(filepath.Join(parent, "queue"))
	if e != nil {
		t.Fatal(e)
	}
	if _, e = q.Stage(sampleDocument, "v1", bytes.NewReader(seed)); e != nil {
		t.Fatal(e)
	}
	h, e := startDemoHistory(root)
	if e != nil {
		t.Fatal(e)
	}
	return file, h
}

func waitForVersion(t *testing.T, h *demoHistory, want []byte) string {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		entries, e := os.ReadDir(h.folder)
		if e != nil {
			t.Fatal(e)
		}
		for _, entry := range entries {
			if filepath.Ext(entry.Name()) != ".txt" {
				continue
			}
			p := filepath.Join(h.folder, entry.Name())
			data, e := os.ReadFile(p)
			if e == nil && bytes.Equal(data, want) {
				return p
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("no verified version appeared")
	return ""
}
func writeDemoEdit(t *testing.T, file string, data []byte) {
	t.Helper()
	for i := 0; i < 30; i++ {
		if e := os.WriteFile(file, data, 0600); e == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("file remained locked")
}
func TestDemoSameSizeEditSurvivesExternalRemoval(t *testing.T) {
	file, h := historyFixture(t)
	defer func() {
		if e := h.stop(); e != nil {
			t.Error(e)
		}
	}()
	edit := []byte("changed")
	writeDemoEdit(t, file, edit)
	saved := waitForVersion(t, h, edit)
	if e := os.Remove(file); e != nil {
		t.Fatal(e)
	}
	if _, e := os.Stat(file); !errors.Is(e, os.ErrNotExist) {
		t.Fatal("deletion was not exercised")
	}
	got, e := os.ReadFile(saved)
	if e != nil || !bytes.Equal(got, edit) {
		t.Fatal("saved version lost")
	}
	pending, e := h.queue.Pending()
	if e != nil || len(pending) != 2 {
		t.Fatal("expected initial and changed snapshots")
	}
	hash := sha256.Sum256(got)
	if pending[1].SHA256 != hex.EncodeToString(hash[:]) {
		t.Fatal("wrong staged hash")
	}
}

func TestDemoCheckpointOnImmediateClose(t *testing.T) {
	file, h := historyFixture(t)
	edit := []byte("last keystroke")
	writeDemoEdit(t, file, edit)
	if e := h.stop(); e != nil {
		t.Fatal(e)
	}
	waitForVersion(t, h, edit)
	jobs, e := h.queue.Pending()
	if e != nil || len(jobs) != 2 {
		t.Fatal("lost or duplicated final snapshot")
	}
}

func TestDemoHistoryOnlyWatchesSample(t *testing.T) {
	file, h := historyFixture(t)
	other := filepath.Join(filepath.Dir(file), "unrelated.txt")
	if e := os.WriteFile(other, []byte("do not copy"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := h.stop(); e != nil {
		t.Fatal(e)
	}
	if h.watcher.Checkpoint("unrelated.txt") == nil {
		t.Fatal("untracked checkpoint accepted")
	}
	if jobs, e := h.queue.Pending(); e != nil || len(jobs) != 1 {
		t.Fatal("captured unrelated content")
	}
}
func TestDemoHistoryRejectsOversizedEdit(t *testing.T) {
	file, h := historyFixture(t)
	writeDemoEdit(t, file, make([]byte, sampleMaxSize+1))
	if e := h.stop(); e == nil {
		t.Fatal("oversized edit accepted")
	}
	if jobs, e := h.queue.Pending(); e != nil || len(jobs) != 1 {
		t.Fatal("unexpected snapshot")
	}
	if st, e := os.Stat(file); e != nil || st.Size() != sampleMaxSize+1 {
		t.Fatal("edited file changed")
	}
}
func TestDemoHistoryRefusesLinkedSource(t *testing.T) {
	file, h := historyFixture(t)
	if e := os.Link(file, file+".linked"); e != nil {
		t.Fatal(e)
	}
	if e := h.stop(); e == nil {
		t.Fatal("hard link accepted")
	}
}

func TestDemoHistoryAtCapacity(t *testing.T) {
	file, h := historyFixture(t)
	// Manually drive checkpoints after shutdown to avoid timing assumptions.
	if err := h.stop(); err != nil {
		t.Fatal(err)
	}
	for n := 1; n < sampleMaxVersions; n++ {
		writeDemoEdit(t, file, []byte{byte(n)})
		if err := h.watcher.Checkpoint(sampleDocument); err != nil {
			t.Fatal(n, err)
		}
	}
	if err := h.watcher.Checkpoint(sampleDocument); err != nil {
		t.Fatal("unchanged checkpoint at capacity", err)
	}
	newer := []byte("over the limit")
	writeDemoEdit(t, file, newer)
	if err := h.watcher.Checkpoint(sampleDocument); !errors.Is(err, journal.ErrFull) {
		t.Fatal("expected limit", err)
	}
	if data, err := os.ReadFile(file); err != nil || !bytes.Equal(data, newer) {
		t.Fatal("working file changed", err)
	}
	if entries, err := os.ReadDir(h.folder); err != nil || len(entries) != sampleMaxVersions {
		t.Fatal("lost history", err)
	}
	if jobs, err := h.queue.Pending(); err != nil || len(jobs) != sampleMaxVersions {
		t.Fatal("queue limit", err)
	}
}
