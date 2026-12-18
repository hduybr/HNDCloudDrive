//go:build windows

package auth

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/oauth2"
)

// WindowsStore encrypts Google OAuth sessions with current-user DPAPI.
// The legacy store is unchanged; separately authorized accounts can be
// persisted under identity-bound paths without replacing its tokens.
type WindowsStore struct {
	path      string
	clientID  string
	accountID string
}

func NewWindowsStore(clientID string) (*WindowsStore, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return nil, errors.New("cannot locate user credential directory")
	}
	hash := sha256.Sum256([]byte(clientID))
	return &WindowsStore{path: filepath.Join(dir, "HNDCloudDrive", "auth", hex.EncodeToString(hash[:])+".dpapi"), clientID: clientID}, nil
}

// NewWindowsStoreForAccount creates a distinct user-bound DPAPI namespace for
// a verified Google permission ID. Callers MUST verify that identity against
// Google using the freshly authorized token before saving it here.
// This never migrates or overwrites the existing primary session.
func NewWindowsStoreForAccount(clientID, accountID string) (*WindowsStore, error) {
	if clientID == "" || len(clientID) > 512 || !validAccountID(accountID) {
		return nil, errors.New("invalid account-scoped OAuth identity")
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return nil, errors.New("cannot locate user credential directory")
	}
	clientHash := sha256.Sum256([]byte(clientID))
	accountHash := sha256.Sum256([]byte(accountID))
	root := filepath.Join(dir, "HNDCloudDrive", "auth", "accounts", hex.EncodeToString(clientHash[:]))
	return &WindowsStore{
		path:     filepath.Join(root, hex.EncodeToString(accountHash[:])+".dpapi"),
		clientID: clientID, accountID: accountID,
	}, nil
}

func validAccountID(value string) bool {
	if value == "" || len(value) > 512 {
		return false
	}
	for _, ch := range value {
		if !('a' <= ch && ch <= 'z' || 'A' <= ch && ch <= 'Z' || '0' <= ch && ch <= '9' || ch == '_' || ch == '-') {
			return false
		}
	}
	return true
}

type storedSession struct {
	ClientID  string        `json:"client_id"`
	AccountID string        `json:"account_id,omitempty"`
	Token     *oauth2.Token `json:"token"`
}

func (s *WindowsStore) Load() (*oauth2.Token, error) {
	b, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNoSession
	}
	if err != nil {
		return nil, errors.New("cannot read protected Google session")
	}
	raw, err := protect(b, false)
	if err != nil {
		return nil, err
	}
	defer clear(raw)
	var record storedSession
	if json.Unmarshal(raw, &record) != nil || record.ClientID != s.clientID || (s.accountID != "" && record.AccountID != s.accountID) || record.Token == nil || record.Token.RefreshToken == "" {
		return nil, errors.New("invalid saved Google session")
	}
	return record.Token, nil
}

func (s *WindowsStore) Save(t *oauth2.Token) error {
	if t == nil || t.RefreshToken == "" {
		return errors.New("refusing to save nonpersistent token")
	}
	raw, err := json.Marshal(storedSession{ClientID: s.clientID, AccountID: s.accountID, Token: t})
	if err != nil {
		return errors.New("cannot encode Google session")
	}
	defer clear(raw)
	b, err := protect(raw, true)
	if err != nil {
		return err
	}
	dir := filepath.Dir(s.path)
	if os.MkdirAll(dir, 0700) != nil {
		return errors.New("cannot create credential directory")
	}
	f, err := os.CreateTemp(dir, ".session-")
	if err != nil {
		return errors.New("cannot create protected session file")
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return errors.New("cannot persist protected session")
	}
	// Replace the previous protected file atomically on NTFS.
	from, err := syscall.UTF16PtrFromString(f.Name())
	if err != nil {
		return errors.New("invalid temporary session path")
	}
	to, err := syscall.UTF16PtrFromString(s.path)
	if err != nil {
		return errors.New("invalid session path")
	}
	ok, _, _ := moveFileEx.Call(uintptr(unsafe.Pointer(from)), uintptr(unsafe.Pointer(to)), 0x1|0x8)
	runtime.KeepAlive(from)
	runtime.KeepAlive(to)
	if ok == 0 {
		return errors.New("cannot replace protected session")
	}
	return nil
}

type dataBlob struct {
	size uint32
	data *byte
}

var crypt32 = syscall.NewLazyDLL("crypt32.dll")
var kernel32 = syscall.NewLazyDLL("kernel32.dll")
var cryptProtect = crypt32.NewProc("CryptProtectData")
var cryptUnprotect = crypt32.NewProc("CryptUnprotectData")
var localFree = kernel32.NewProc("LocalFree")
var moveFileEx = kernel32.NewProc("MoveFileExW")

func protect(in []byte, encrypt bool) ([]byte, error) {
	if len(in) == 0 || len(in) > 1<<20 {
		return nil, errors.New("invalid protected credential size")
	}
	src := dataBlob{size: uint32(len(in)), data: &in[0]}
	var out dataBlob
	proc := cryptUnprotect
	if encrypt {
		proc = cryptProtect
	}
	// CRYPTPROTECT_UI_FORBIDDEN, current-user scope (no machine flag).
	ok, _, _ := proc.Call(uintptr(unsafe.Pointer(&src)), 0, 0, 0, 0, 1, uintptr(unsafe.Pointer(&out)))
	runtime.KeepAlive(in)
	if ok == 0 {
		return nil, errors.New("Windows DPAPI operation failed")
	}
	if out.data != nil {
		defer localFree.Call(uintptr(unsafe.Pointer(out.data)))
	}
	if out.data == nil || out.size == 0 || out.size > 1<<20 {
		return nil, errors.New("invalid DPAPI output")
	}
	view := unsafe.Slice(out.data, int(out.size))
	result := append([]byte(nil), view...)
	clear(view)
	return result, nil
}
