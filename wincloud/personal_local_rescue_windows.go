//go:build windows && amd64

package wincloud

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

const personalRecoveryItemMax int64 = 64 << 20
const personalRecoveryFileMax = 16
const unknownPersonalPrefix = "Tệp chưa có trong danh mục: "

type personalRecoveryReceipt struct {
	Schema           int    `json:"schema"`
	OriginalRelative string `json:"original_relative"`
	OriginalFile     string `json:"original_file"`
	VerifiedBackup   string `json:"verified_backup"`
	SHA256           string `json:"sha256"`
	Size             int64  `json:"size"`
	CreatedAt        string `json:"created_at"`
}

// These files have NOT been uploaded to Google. Rescue is available only
// after the user explicitly confirms in the viewing-only tray. Do not call
// this procedure automatically from sync/watchers or on program startup.
//
// Only untracked, ordinary, single-link user files are eligible. A dirty
// projected placeholder, directory, reparse point, hardlink or >64MiB file
// needs manual recovery rather than any attempt to move data here.
func RescueUnknownPersonalFiles(p *dynamicProjection) (string, int, error) {
	if p == nil || p.fs == nil || filepath.Base(p.fs.path) != "My Drive (Read Only)" {
		return "", 0, errors.New("recovery is available only for the verified personal viewing root")
	}
	actual, e := rootIdentity(p.fs.path)
	if e != nil || actual != p.state.LocalRoot {
		return "", 0, errors.New("personal recovery root identity changed")
	}
	issues, e := ListPersonalLocalDifferences(p)
	if e != nil {
		return "", 0, e
	}
	if len(issues) == 0 {
		return "", 0, errors.New("no local-only files require recovery")
	}
	if len(issues) > personalRecoveryFileMax {
		return "", 0, errors.New("too many local-only files; manual review required")
	}
	root := filepath.Clean(p.fs.path)
	type item struct {
		source, relative string
		size             int64
	}
	var candidates []item
	var total int64
	for _, issue := range issues {
		if !strings.HasPrefix(issue, unknownPersonalPrefix) {
			return "", 0, errors.New("modified cloud placeholder or directory requires manual review")
		}
		relative := strings.TrimPrefix(issue, unknownPersonalPrefix)
		if !filepath.IsLocal(relative) || filepath.Clean(relative) != relative {
			return "", 0, errors.New("invalid local-only file path")
		}
		source := filepath.Join(root, relative)
		resolved, e := filepath.Rel(root, source)
		if e != nil || resolved != relative {
			return "", 0, errors.New("untrusted local-only file parent")
		}
		// Walk every parent to reject unexpected reparse directories.
		parent := filepath.Dir(source)
		for !strings.EqualFold(parent, root) {
			st, statErr := os.Lstat(parent)
			if statErr != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
				return "", 0, errors.New("local-only file has untrusted parent")
			}
			up := filepath.Dir(parent)
			if up == parent || strings.HasPrefix(strings.ToLower(root), strings.ToLower(parent)+string(os.PathSeparator)) {
				return "", 0, errors.New("local-only file parent escaped root")
			}
			parent = up
		}
		stat, e := os.Lstat(source)
		if e != nil || !stat.Mode().IsRegular() || stat.Size() < 0 || stat.Size() > personalRecoveryItemMax {
			return "", 0, errors.New("unsafe or oversized local-only file; manual review required")
		}
		if total > personalRecoveryItemMax-stat.Size() {
			return "", 0, errors.New("local-only recovery exceeds bounded disk budget")
		}
		total += stat.Size()
		if e = verifyPlainRecoveryFile(source); e != nil {
			return "", 0, e
		}
		candidates = append(candidates, item{source, relative, stat.Size()})
	}
	base, e := os.UserCacheDir()
	if e != nil {
		return "", 0, e
	}
	parent := filepath.Join(base, "HNDCloudDrive", "Recovery")
	if e = os.MkdirAll(parent, 0700); e != nil {
		return "", 0, e
	}
	if e = privateDir(parent); e != nil {
		return "", 0, e
	}
	var nonce [12]byte
	if _, e = rand.Read(nonce[:]); e != nil {
		return "", 0, e
	}
	recoveryDir := filepath.Join(parent, "MyDrive-"+time.Now().Format("20060102T150405")+"-"+hex.EncodeToString(nonce[:]))
	if e = os.Mkdir(recoveryDir, 0700); e != nil {
		return "", 0, e
	}
	if e = privateDir(recoveryDir); e != nil {
		return recoveryDir, 0, e
	}
	completed := 0
	for i, candidate := range candidates {
		folder := filepath.Join(recoveryDir, fmt.Sprintf("item-%03d", i+1))
		if e = os.Mkdir(folder, 0700); e != nil {
			return recoveryDir, completed, e
		}
		name := filepath.Base(candidate.source)
		copyPath := filepath.Join(folder, "verified-copy-"+name)
		originalPath := filepath.Join(folder, "original-"+name)
		digest, size, e := copyVerifiedUserData(candidate.source, copyPath, candidate.size)
		if e != nil {
			return recoveryDir, completed, e
		}
		// Crash-safe receipt is durable BEFORE the original is moved.
		receipt := personalRecoveryReceipt{
			Schema: 1, OriginalRelative: candidate.relative,
			OriginalFile: originalPath, VerifiedBackup: copyPath, SHA256: digest, Size: size,
			CreatedAt: time.Now().Format(time.RFC3339),
		}
		raw, e := json.MarshalIndent(receipt, "", "  ")
		if e != nil {
			return recoveryDir, completed, e
		}
		receiptFile, e := os.OpenFile(filepath.Join(folder, "RECEIPT.json"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return recoveryDir, completed, e
		}
		_, e = receiptFile.Write(raw)
		if e == nil {
			e = receiptFile.Sync()
		}
		e = errors.Join(e, receiptFile.Close())
		if e != nil {
			return recoveryDir, completed, e
		}
		// No REPLACE_EXISTING or COPY_ALLOWED: an atomic same-volume rename
		// must succeed, or the original is left at its original location.
		src, e := windows.UTF16PtrFromString(candidate.source)
		if e != nil {
			return recoveryDir, completed, e
		}
		dst, e := windows.UTF16PtrFromString(originalPath)
		if e != nil {
			return recoveryDir, completed, e
		}
		if e = windows.MoveFileEx(src, dst, windows.MOVEFILE_WRITE_THROUGH); e != nil {
			return recoveryDir, completed, fmt.Errorf("local-only original retained at Z:; backup kept: %w", e)
		}
		movedDigest, movedSize, e := sha256FileBounded(originalPath, personalRecoveryItemMax)
		if e != nil || movedDigest != digest || movedSize != size {
			return recoveryDir, completed, errors.New("moved original changed while recovering; both copies retained, manual review required")
		}
		completed++
	}
	return recoveryDir, completed, nil
}

func verifyPlainRecoveryFile(path string) error {
	p, e := windows.UTF16PtrFromString(path)
	if e != nil {
		return e
	}
	h, e := windows.CreateFile(p, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|
		windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if e != nil {
		return e
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if e = windows.GetFileInformationByHandle(h, &info); e != nil {
		return e
	}
	if info.NumberOfLinks != 1 || info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
		info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
		return errors.New("recovery refuses hardlinks and reparse points")
	}
	return nil
}
func sha256FileBounded(path string, limit int64) (string, int64, error) {
	f, e := os.Open(path)
	if e != nil {
		return "", 0, e
	}
	defer f.Close()
	hash := sha256.New()
	size, e := io.Copy(hash, io.LimitReader(f, limit+1))
	if e != nil || size > limit {
		return "", 0, errors.New("recovery file hash exceeds safe size")
	}
	return hex.EncodeToString(hash.Sum(nil)), size, nil
}
func copyVerifiedUserData(src, dst string, expected int64) (string, int64, error) {
	before, e := snapshotFileInfo(src)
	if e != nil || !before.Mode().IsRegular() || before.Size() != expected {
		return "", 0, errors.New("local file changed before recovery")
	}
	input, e := os.Open(src)
	if e != nil {
		return "", 0, e
	}
	current, e := input.Stat()
	if e != nil || !os.SameFile(before, current) {
		input.Close()
		return "", 0, errors.New("user file replaced while opening for recovery")
	}
	output, e := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		input.Close()
		return "", 0, e
	}
	hash := sha256.New()
	size, copyErr := io.Copy(io.MultiWriter(output, hash), io.LimitReader(input, personalRecoveryItemMax+1))
	closeIn := input.Close()
	syncErr := output.Sync()
	closeOut := output.Close()
	if e = errors.Join(copyErr, closeIn, syncErr, closeOut); e != nil {
		return "", 0, e
	}
	if size != expected {
		return "", 0, errors.New("user file changed during local recovery copy")
	}
	digest := hex.EncodeToString(hash.Sum(nil))
	copiedDigest, copiedSize, e := sha256FileBounded(dst, personalRecoveryItemMax)
	if e != nil || copiedDigest != digest || copiedSize != size {
		return "", 0, errors.New("recovery backup checksum mismatch")
	}
	after, e := snapshotFileInfo(src)
	if e != nil || !os.SameFile(before, after) || after.Size() != size {
		return "", 0, errors.New("user file replaced before recovery move")
	}
	currentHash, currentSize, e := sha256FileBounded(src, personalRecoveryItemMax)
	if e != nil || currentHash != digest || currentSize != size {
		return "", 0, errors.New("user file modified after backup; original untouched")
	}
	return digest, size, nil
}
