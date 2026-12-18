//go:build windows

package drive

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

const namespaceStoreLimit = 128 << 20

type namespaceEnvelope struct {
	Schema  int
	Account string
	Index   NamespaceIndex
}

// SaveNamespaceIndex atomically replaces the desired remote metadata and
// its cursor as one unit. Only the single owner of the account catalog may
// call this. This file is NOT permission to mutate remote objects; the
// write engine must use independently authorized enrollment and baselines.
func SaveNamespaceIndex(path, account string, index NamespaceIndex, l NamespaceLimits) error {
	if account == "" || !filepath.IsAbs(path) {
		return errors.New("invalid catalog location/account")
	}
	if e := index.Validate(l); e != nil {
		return e
	}
	if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		return e
	}
	raw, e := json.Marshal(namespaceEnvelope{Schema: 1, Account: account, Index: index})
	if e != nil {
		return e
	}
	if len(raw) > namespaceStoreLimit {
		return errors.New("namespace catalog storage budget exceeded")
	}
	f, e := os.CreateTemp(filepath.Dir(path), ".namespace-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	_, e = f.Write(raw)
	if e == nil {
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
	b, e := windows.UTF16PtrFromString(path)
	if e != nil {
		return e
	}
	return windows.MoveFileEx(a, b, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}
func LoadNamespaceIndex(path, account, root string, l NamespaceLimits) (NamespaceIndex, error) {
	if account == "" || !validID(root) || !filepath.IsAbs(path) {
		return NamespaceIndex{}, errors.New("invalid catalog location/account/root")
	}
	st, e := os.Lstat(path)
	if e != nil {
		return NamespaceIndex{}, e
	}
	if !st.Mode().IsRegular() || st.Size() > namespaceStoreLimit {
		return NamespaceIndex{}, errors.New("invalid catalog file")
	}
	f, e := os.Open(path)
	if e != nil {
		return NamespaceIndex{}, e
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, namespaceStoreLimit+1))
	if e != nil {
		return NamespaceIndex{}, e
	}
	var data namespaceEnvelope
	if len(b) > namespaceStoreLimit || json.Unmarshal(b, &data) != nil || data.Schema != 1 || data.Account != account || data.Index.RootID != root {
		return NamespaceIndex{}, errors.New("namespace catalog binding mismatch")
	}
	if e = data.Index.Validate(l); e != nil {
		return NamespaceIndex{}, e
	}
	return data.Index, nil
}
