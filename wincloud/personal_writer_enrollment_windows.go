//go:build windows && amd64

package wincloud

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
	"hnd/clouddrive/auth"
	"hnd/clouddrive/drive"
)

type personalWriterEnrollment struct {
	Schema       int
	Account      string
	Root         string
	Reservations []string
}

const personalWriterSchema = 38

func personalWriterFile(dir string) string { return filepath.Join(dir, "personal-writer.dpapi") }

func loadPersonalWriter(dir string, store *auth.WindowsStore, account, root string) ([]string, error) {
	file := personalWriterFile(dir)
	st, e := os.Lstat(file)
	if errors.Is(e, os.ErrNotExist) {
		return nil, nil
	}
	if e != nil {
		return nil, e
	}
	if !st.Mode().IsRegular() || st.Size() < 1 || st.Size() > 1<<20 {
		return nil, errors.New("invalid personal writer account storage")
	}
	sealed, e := os.ReadFile(file)
	if e != nil {
		return nil, e
	}
	raw, e := store.UnsealFixtureScope(sealed)
	if e != nil {
		return nil, e
	}
	var out personalWriterEnrollment
	if e = json.Unmarshal(raw, &out); e != nil {
		return nil, e
	}
	if out.Schema != personalWriterSchema || out.Account != account || out.Root != root ||
		len(out.Reservations) > 4096 {
		return nil, errors.New("personal writer encrypted account/root mismatch")
	}
	return out.Reservations, nil
}

// Save every server-generated ID before a cloud create request is issued.
// A lost response can be replayed on the same ID without creating duplicates.
func savePersonalWriter(dir string, store *auth.WindowsStore, account, root string, scope *drive.MutationScope) error {
	ids, e := scope.PersonalReservations()
	if e != nil {
		return e
	}
	raw, e := json.Marshal(personalWriterEnrollment{Schema: personalWriterSchema, Account: account, Root: root, Reservations: ids})
	if e != nil {
		return e
	}
	sealed, e := store.SealFixtureScope(raw)
	if e != nil {
		return e
	}
	if e = os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	if e = privateDir(dir); e != nil {
		return e
	}
	f, e := os.CreateTemp(dir, ".personal-writer-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(sealed); e == nil {
		e = f.Sync()
	}
	e = errors.Join(e, f.Close())
	if e != nil {
		return e
	}
	a, e := windows.UTF16PtrFromString(f.Name())
	if e != nil {
		return e
	}
	b, e := windows.UTF16PtrFromString(personalWriterFile(dir))
	if e != nil {
		return e
	}
	return windows.MoveFileEx(a, b, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}
