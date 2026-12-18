//go:build windows && amd64

package wincloud

import (
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Cloud Files must remain registered against a real NTFS directory.
// A DOS drive-letter alias exposes that registered folder in "This PC"
// without trying to register CFAPI directly at a drive-root partition.
type CloudDriveLetter struct {
	Letter string
	Root   string
	Reused bool
}

const cloudLetterOrder = "ZXVTRPNLJHF"

var queryCloudDosDevice = windows.NewLazySystemDLL("kernel32.dll").NewProc("QueryDosDeviceW")

func cloudLetterPreference(personal bool) string {
	if personal {
		return cloudLetterOrder
	}
	return cloudLetterOrder[1:] // X: first for the explicitly isolated test root.
}

func currentDosTarget(letter byte) (string, bool, error) {
	name, err := windows.UTF16PtrFromString(fmt.Sprintf("%c:", letter))
	if err != nil {
		return "", false, err
	}
	var out [2048]uint16
	n, _, callErr := queryCloudDosDevice.Call(uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&out[0])), uintptr(len(out)))
	runtime.KeepAlive(name)
	if n == 0 {
		if errors.Is(callErr, windows.ERROR_FILE_NOT_FOUND) ||
			errors.Is(callErr, windows.ERROR_PATH_NOT_FOUND) ||
			errors.Is(callErr, windows.ERROR_INVALID_PARAMETER) {
			return "", false, nil
		}
		return "", false, fmt.Errorf("cannot inspect existing Windows drive letter: %w", callErr)
	}
	return windows.UTF16ToString(out[:]), true, nil
}

func isOwnSubstMapping(target, root string) bool {
	if !strings.HasPrefix(target, `\??\`) {
		return false
	}
	actual := strings.TrimPrefix(target, `\??\`)
	if !filepath.IsAbs(actual) {
		return false
	}
	return strings.EqualFold(filepath.Clean(actual), filepath.Clean(root))
}

func cloudLetterOccupied(letter byte, mask uint32) bool {
	if letter < 'A' || letter > 'Z' {
		return true
	}
	return mask&(1<<uint(letter-'A')) != 0
}

// AssignCloudDriveLetter never overwrites an occupied letter, never changes
// C:/D: and never follows a guessed root. It validates the exact registered
// CFAPI sync-root identity and serializes all HND processes with a separate
// per-user lock outside any queue or enrollment directory.
//
// On Windows login the alias may not persist, so startup repeats this
// idempotent assignment. A preexisting identical mapping is adopted.
func AssignCloudDriveLetter(root string, registeredRoot uint64, personal bool) (CloudDriveLetter, error) {
	return assignHNDCloudLetter(root, registeredRoot, personal, false)
}

// AssignAdditionalGoogleLetter reserves Z: for primary My Drive and X: for
// the generated test drive, then allocates V:/T:/R:... to enrolled accounts.
func AssignAdditionalGoogleLetter(root string, registeredRoot uint64, accountID string) (CloudDriveLetter, error) {
	if e := validateAdditionalRoot(root, accountID, registeredRoot); e != nil {
		return CloudDriveLetter{}, e
	}
	return assignHNDCloudLetter(root, registeredRoot, true, true)
}
func assignHNDCloudLetter(root string, registeredRoot uint64, personal, additional bool) (CloudDriveLetter, error) {
	var result CloudDriveLetter
	root = filepath.Clean(root)
	if registeredRoot == 0 || !filepath.IsAbs(root) {
		return result, errors.New("invalid registered Cloud Files root")
	}
	actualID, err := rootIdentity(root)
	if err != nil || actualID != registeredRoot {
		return result, errors.New("Cloud Files root registration changed")
	}
	appDir, err := AppStateDir()
	if err != nil {
		return result, err
	}
	base := filepath.Dir(appDir)
	if err = privateDir(base); err != nil {
		return result, err
	}
	// Only previously verified local HND roots are admitted, not arbitrary
	// registered folders owned by another sync provider.
	expected := filepath.Join(base, "AppPreview", "Dynamic Preview")
	if personal {
		expected = filepath.Join(base, "MyDriveReadOnly", "My Drive (Read Only)")
	}
	if !additional && !strings.EqualFold(expected, root) {
		return result, errors.New("refusing to map an unknown Cloud Files root")
	}
	lease, err := acquirePreview(filepath.Join(base, "DriveLetterMap"))
	if err != nil {
		return result, err
	}
	defer lease.Close()

	options := cloudLetterPreference(personal)
	if additional {
		options = "VTRPNLJHF"
	}

	mask, err := windows.GetLogicalDrives()
	if err != nil {
		return result, err
	}

	// Find an already-owned alias first; don't allocate a second letter if
	// another letter becomes free after a previous fallback assignment.
	for i := 0; i < len(options); i++ {
		letter := options[i]
		target, exists, e := currentDosTarget(letter)
		if e != nil {
			return result, e
		}
		if exists && isOwnSubstMapping(target, root) {
			if !cloudLetterOccupied(letter, mask) {
				return result, errors.New("Windows mapping exists without drive availability")
			}
			return CloudDriveLetter{Letter: fmt.Sprintf("%c:", letter), Root: root, Reused: true}, nil
		}
	}

	for i := 0; i < len(options); i++ {
		letter := options[i]
		if cloudLetterOccupied(letter, mask) {
			continue
		}
		target, exists, e := currentDosTarget(letter)
		if e != nil {
			return result, e
		}
		if exists || target != "" {
			continue
		}

		// No cmd.exe or PowerShell interpolation of a user-specific path.
		// SUBST refuses occupied letters itself; a second identity check
		// after the call is mandatory before reporting success.
		if output, e := exec.Command("subst.exe", fmt.Sprintf("%c:", letter), root).CombinedOutput(); e != nil {
			return result, fmt.Errorf("Windows could not assign a Cloud Files letter: %w (%s)", e, strings.TrimSpace(string(output)))
		}
		actual, nowExists, e := currentDosTarget(letter)
		if e != nil {
			return result, e
		}
		if !nowExists || !isOwnSubstMapping(actual, root) {
			return result, errors.New("Windows drive mapping was unexpectedly modified")
		}
		now, e := windows.GetLogicalDrives()
		if e != nil || !cloudLetterOccupied(letter, now) {
			return result, errors.New("assigned Windows drive letter is not visible")
		}
		return CloudDriveLetter{Letter: fmt.Sprintf("%c:", letter), Root: root}, nil
	}
	return result, errors.New("no free HND CloudDrive letter (Z, X, V, T, R...)")
}
