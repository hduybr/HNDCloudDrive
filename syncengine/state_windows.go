//go:build windows

package syncengine

import (
	"encoding/json"
	"errors"
	"golang.org/x/sys/windows"
	"os"
	"path/filepath"
)

type Entry struct {
	ID      string
	Version string
	SHA256  string
	LastJob string
	// Lineage is the original baseline for sequential queued edits. Reset
	// whenever an independent remote version is applied.
	Lineage         string
	Conflict        string
	IncomingVersion string
}
type State struct {
	Cursor string
	Files  map[string]Entry
}

func load(path string) (State, error) {
	var s State
	b, e := os.ReadFile(path)
	if e != nil {
		return s, e
	}
	if len(b) > 16<<20 {
		return s, errors.New("sync state exceeds preview limit")
	}
	e = json.Unmarshal(b, &s)
	if e != nil || s.Cursor == "" || s.Files == nil {
		return State{}, errors.New("invalid durable sync state")
	}
	for n, f := range s.Files {
		if !validTrackedPath(n) || !validEntry(f) {
			return State{}, errors.New("invalid tracked entry")
		}
	}
	return s, nil
}
func save(path string, s State) error {
	if s.Cursor == "" || s.Files == nil {
		return errors.New("invalid sync state")
	}
	b, e := json.Marshal(s)
	if e != nil {
		return e
	}
	if len(b) > 16<<20 {
		return errors.New("sync state exceeds preview limit")
	}
	if e = os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		return e
	}
	f, e := os.CreateTemp(filepath.Dir(path), ".sync-state-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	_, e = f.Write(b)
	if e == nil {
		e = f.Sync()
	}
	if ce := f.Close(); e == nil {
		e = ce
	}
	if e != nil {
		return e
	}
	a, e := windows.UTF16PtrFromString(f.Name())
	if e != nil {
		return e
	}
	z, e := windows.UTF16PtrFromString(path)
	if e != nil {
		return e
	}
	return windows.MoveFileEx(a, z, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}
