//go:build windows && amd64

package wincloud

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// This is a non-destructive offline safety net, not a cloud upload.
// An unknown user-created file in the viewing-only Google volume is copied
// to a separate C: content-addressed snapshot with SHA-256 verification.
// It NEVER moves/removes the source and never calls any Drive endpoint.
// Repeated scans avoid unnecessary CPU/disk churn via verified deduplication.
type PersonalSafetySnapshot struct {
	Schema      int    `json:"schema"`
	AccountHash string `json:"account_hash"`
	LocalRoot   uint64 `json:"local_root"`
	Relative    string `json:"relative"`
	SHA256      string `json:"sha256"`
	Size        int64  `json:"size"`
	CreatedAt   string `json:"created_at"`
}

// BackupUnknownPersonalFiles runs quietly after mounting a previously bound
// personal CFAPI namespace. It is bounded to at most 16 ordinary local-only
// files totaling 64 MiB per pass. Dirty registered placeholders and unknown
// directory trees are left untouched for explicit/manual recovery.
func BackupUnknownPersonalFiles(p *dynamicProjection) (int, error) {
	if p == nil || p.fs == nil || filepath.Base(p.fs.path) != "My Drive (Read Only)" ||
		p.state.Account == "" {
		return 0, errors.New("unknown personal Google viewing root")
	}
	actual, e := rootIdentity(p.fs.path)
	if e != nil || actual != p.state.LocalRoot {
		return 0, errors.New("personal root identity changed")
	}
	differences, e := ListPersonalLocalDifferences(p)
	if e != nil {
		return 0, e
	}
	if len(differences) > personalRecoveryFileMax {
		return 0, errors.New("too many local discrepancies for background snapshot")
	}
	accountHash := sha256.Sum256([]byte("HND-local-safety-v1\x00" + p.state.Account))
	accountDir := hex.EncodeToString(accountHash[:])
	root, e := os.UserCacheDir()
	if e != nil {
		return 0, e
	}
	parent := filepath.Join(root, "HNDCloudDrive", "SafetySnapshots", accountDir)
	if e = os.MkdirAll(parent, 0700); e != nil {
		return 0, e
	}
	if e = privateDir(parent); e != nil {
		return 0, e
	}
	var total int64
	created := 0
	for _, difference := range differences {
		if !strings.HasPrefix(difference, unknownPersonalPrefix) {
			// Do not attempt to copy a dirty enrolled Google placeholder;
			// it could be an unfinished hydration or a user's in-place edit.
			continue
		}
		relative := strings.TrimPrefix(difference, unknownPersonalPrefix)
		if !filepath.IsLocal(relative) || filepath.Clean(relative) != relative {
			return created, errors.New("invalid safety snapshot relative path")
		}
		// Background backup handles flat user-created files only.
		// Unknown nested directories need separate manual verification.
		if filepath.Dir(relative) != "." {
			continue
		}
		source := filepath.Join(p.fs.path, relative)
		if !strings.HasPrefix(strings.ToLower(source), strings.ToLower(filepath.Clean(p.fs.path))+string(os.PathSeparator)) {
			return created, errors.New("safety snapshot path escaped Google root")
		}
		if e = verifyPlainRecoveryFile(source); e != nil {
			return created, e
		}
		st, e := os.Lstat(source)
		if e != nil || !st.Mode().IsRegular() || st.Size() < 0 || st.Size() > personalRecoveryItemMax {
			return created, errors.New("safety snapshot source is not an ordinary bounded file")
		}
		if total > personalRecoveryItemMax-st.Size() {
			return created, errors.New("safety snapshot daily disk budget exceeded")
		}
		total += st.Size()
		sha, size, e := sha256FileBounded(source, personalRecoveryItemMax)
		if e != nil || size != st.Size() {
			return created, errors.New("user safety source changed during checksum")
		}
		id := sha256.Sum256([]byte(p.state.Account + "\x00" + strconv.FormatUint(p.state.LocalRoot, 10) + "\x00" + relative + "\x00" + sha))
		filename := hex.EncodeToString(id[:])
		body := filepath.Join(parent, filename+".blob")
		manifest := filepath.Join(parent, filename+".json")
		if old, e := os.ReadFile(manifest); e == nil {
			var receipt PersonalSafetySnapshot
			if e = json.Unmarshal(old, &receipt); e != nil ||
				receipt.Schema != 1 || receipt.AccountHash != accountDir ||
				receipt.LocalRoot != p.state.LocalRoot || receipt.Relative != relative ||
				receipt.SHA256 != sha || receipt.Size != size {
				return created, errors.New("existing C: safety receipt is corrupted")
			}
			existingSHA, existingSize, e := sha256FileBounded(body, personalRecoveryItemMax)
			if e != nil || existingSize != size || existingSHA != sha {
				return created, errors.New("existing C: safety snapshot checksum invalid")
			}
			continue // exact copy already safely retained on C:
		} else if !errors.Is(e, os.ErrNotExist) {
			return created, e
		}
		if _, e = os.Lstat(body); errors.Is(e, os.ErrNotExist) {
			digest, copied, e := copyVerifiedUserData(source, body, size)
			if e != nil || digest != sha || copied != size {
				return created, errors.New("C: safety backup was not fully verified; original untouched")
			}
		} else if e != nil {
			return created, e
		}
		// If a prior crash left a full blob but no receipt, adopt it only
		// after rechecking the entire SHA-256 against the original.
		checkSHA, checkSize, e := sha256FileBounded(body, personalRecoveryItemMax)
		if e != nil || checkSHA != sha || checkSize != size {
			return created, errors.New("C: safety backup verification failed; original untouched")
		}
		receipt := PersonalSafetySnapshot{Schema: 1, AccountHash: accountDir,
			LocalRoot: p.state.LocalRoot, Relative: relative, SHA256: sha, Size: size,
			CreatedAt: time.Now().UTC().Format(time.RFC3339)}
		raw, e := json.Marshal(receipt)
		if e != nil {
			return created, e
		}
		f, e := os.OpenFile(manifest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return created, e
		}
		_, e = f.Write(raw)
		if e == nil {
			e = f.Sync()
		}
		e = errors.Join(e, f.Close())
		if e != nil {
			return created, fmt.Errorf("safety snapshot receipt not durable: %w", e)
		}
		created++
	}
	return created, nil
}
