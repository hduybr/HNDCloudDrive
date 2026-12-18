//go:build windows && amd64

package wincloud

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"hnd/clouddrive/auth"
)

// Windows 11 may place a traditional shell verb under "Show more options".
// The AQS AppliesTo condition hides the command on ordinary physical drives;
// the target-side authorization check is the real security boundary.
const googleAddDriveVerb = `SOFTWARE\Classes\Drive\shell\HNDCloudDrive.AddGoogle`
const googleAboutDriveVerb = `SOFTWARE\Classes\Drive\shell\HNDCloudDrive.About`

var hndNotifyAssociations = windows.NewLazySystemDLL("shell32.dll").NewProc("SHChangeNotify")

func verifiedOwnedHNDLetter(letter byte, root string) bool {
	if len(root) < 4 || !filepath.IsAbs(root) {
		return false
	}
	if local, e := ExistingAppWorkspace(); e == nil && strings.EqualFold(local, root) {
		return true
	}
	if letter == 'Z' && PendingGoogleSignInDrive() {
		pending, e := pendingGoogleRoot()
		return e == nil && strings.EqualFold(root, pending)
	}
	if local, _, e := PreviouslyEnrolledMyDrive(); e == nil && strings.EqualFold(local, root) {
		return true
	}
	// Scoped accounts are validated against both their encrypted registry
	// and their immutable account-bound projection ledger.
	appDir, e := AppStateDir()
	if e != nil {
		return false
	}
	base := filepath.Join(filepath.Dir(appDir), "GoogleAccounts")
	relative, e := filepath.Rel(base, root)
	if e != nil || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return false
	}
	parts := strings.Split(relative, string(filepath.Separator))
	if len(parts) != 2 || parts[1] != "My Drive (Read Only)" {
		return false
	}
	conf, e := InstalledConfig()
	if e != nil {
		return false
	}
	cfg, e := auth.ReadDesktopConfig(conf)
	if e != nil {
		return false
	}
	registry, e := auth.NewWindowsAccountRegistry(cfg.ClientID)
	if e != nil {
		return false
	}
	accounts, e := registry.List()
	if e != nil {
		return false
	}
	for _, a := range accounts {
		expected, e := additionalGoogleRoot(a.ID)
		if e != nil || !strings.EqualFold(expected, root) {
			continue
		}
		diskID, e := rootIdentity(root)
		if e == nil && validateAdditionalRoot(root, a.ID, diskID) == nil {
			return true
		}
	}
	_ = letter
	return false
}
func OwnedDriveLetter(letter byte) (bool, error) {
	found, exists, e := currentDosTarget(letter)
	if e != nil {
		return false, e
	}
	if !exists || !strings.HasPrefix(found, `\??\`) {
		return false, nil
	}
	root := strings.TrimPrefix(found, `\??\`)
	return verifiedOwnedHNDLetter(letter, root), nil
}
func existingHNDAliases() ([]string, error) {
	var letters []string
	for _, letter := range cloudLetterOrder {
		owned, e := OwnedDriveLetter(byte(letter))
		if e != nil {
			return nil, e
		}
		if owned {
			letters = append(letters, string(letter))
		}
	}
	sort.Strings(letters)
	return letters, nil
}

func driveVerbAQS(letters []string) (string, error) {
	if len(letters) == 0 {
		return "", errors.New("no enrolled HND drive available for Explorer command")
	}
	var rules []string
	seen := map[string]bool{}
	for _, letter := range letters {
		if len(letter) != 1 || !strings.Contains(cloudLetterOrder, letter) || seen[letter] {
			return "", errors.New("unsafe drive letter in context filter")
		}
		seen[letter] = true
		// Windows Shell evaluates ItemPathDisplay as 'Z:\\', not 'Z:'.
		// Canonical equality is required for the verb to appear on this drive;
		// the target command still verifies the exact HND SUBST owner.
		rules = append(rules, fmt.Sprintf(`System.ItemPathDisplay:="%s:\"`, letter))
	}
	return strings.Join(rules, " OR "), nil
}

// RegisterDriveAddAccountVerb writes only per-user Shell registry keys, and
// never claims an existing third-party verb or installs a global hook.
// The command must still reject any source root not verified as an HND alias.
func RegisterDriveAddAccountVerb(executable string) error {
	if filepath.Base(executable) != "HNDCloudDrive.exe" || !filepath.IsAbs(executable) {
		return errors.New("untrusted application path for Explorer command")
	}
	actual, e := os.Lstat(executable)
	if e != nil || !actual.Mode().IsRegular() {
		return errors.New("installed HND executable unavailable")
	}
	letters, e := existingHNDAliases()
	if e != nil {
		return e
	}
	if len(letters) == 0 {
		return nil
	}
	condition, e := driveVerbAQS(letters)
	if e != nil {
		return e
	}
	k, e := registry.OpenKey(registry.CURRENT_USER, googleAddDriveVerb, registry.QUERY_VALUE)
	if e == nil {
		owner, _, oe := k.GetStringValue("HNDOwner")
		k.Close()
		if oe != nil || owner != "HNDCloudDrive" {
			return errors.New("Explorer drive verb belongs to another application")
		}
	} else if !errors.Is(e, registry.ErrNotExist) {
		return e
	}
	key, _, e := registry.CreateKey(registry.CURRENT_USER, googleAddDriveVerb, registry.QUERY_VALUE|registry.SET_VALUE)
	if e != nil {
		return e
	}
	for name, value := range map[string]string{
		"HNDOwner":  "HNDCloudDrive",
		"MUIVerb":   "HND CloudDrive — Thêm tài khoản Google",
		"AppliesTo": condition,
	} {
		if e = key.SetStringValue(name, value); e != nil {
			key.Close()
			return e
		}
	}
	key.Close()
	commandKey, _, e := registry.CreateKey(registry.CURRENT_USER, googleAddDriveVerb+`\command`, registry.SET_VALUE)
	if e != nil {
		return e
	}
	// %1 is *always* checked as an HND-owned exact letter before OAuth opens.
	if strings.Contains(executable, `"`) {
		return errors.New("invalid executable path")
	}
	line := `"` + executable + `" --add-google-from-drive "%1"`
	e = commandKey.SetStringValue("", line)
	closeErr := commandKey.Close()
	if e != nil {
		return e
	}
	if closeErr != nil {
		return closeErr
	}
	if e := registerAboutDriveVerb(executable, condition); e != nil {
		return e
	}
	if e := registerPrimaryGoogleLoginVerb(executable); e != nil {
		return e
	}
	// Make the new classic Explorer context verb visible without requiring
	// a shell restart, logging out or disturbing any open user windows.
	hndNotifyAssociations.Call(0x08000000, 0, 0, 0) // SHCNE_ASSOCCHANGED, SHCNF_IDLIST
	return nil
}
func registerAboutDriveVerb(executable, condition string) error {
	k, err := registry.OpenKey(registry.CURRENT_USER, googleAboutDriveVerb, registry.QUERY_VALUE)
	if err == nil {
		owner, _, e := k.GetStringValue("HNDOwner")
		k.Close()
		if e != nil || owner != "HNDCloudDrive" {
			return errors.New("Explorer About verb belongs to another application")
		}
	} else if !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	k, _, err = registry.CreateKey(registry.CURRENT_USER, googleAboutDriveVerb, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return err
	}
	for name, value := range map[string]string{
		"HNDOwner":  "HNDCloudDrive",
		"MUIVerb":   "HND CloudDrive — Giới thiệu",
		"AppliesTo": condition,
	} {
		if err = k.SetStringValue(name, value); err != nil {
			k.Close()
			return err
		}
	}
	if err = k.Close(); err != nil {
		return err
	}
	cmd, _, err := registry.CreateKey(registry.CURRENT_USER, googleAboutDriveVerb+`\command`, registry.SET_VALUE)
	if err != nil {
		return err
	}
	line := `"` + executable + `" --about-from-drive "%1"`
	err = cmd.SetStringValue("", line)
	closeErr := cmd.Close()
	if err != nil {
		return err
	}
	return closeErr
}
func registerPrimaryGoogleLoginVerb(executable string) error {
	keyPath := `SOFTWARE\Classes\Drive\shell\HNDCloudDrive.LoginGoogle`
	if owned, e := OwnedDriveLetter('Z'); e != nil {
		return e
	} else if !owned {
		return nil
	}
	condition, e := driveVerbAQS([]string{"Z"})
	if e != nil {
		return e
	}
	k, e := registry.OpenKey(registry.CURRENT_USER, keyPath, registry.QUERY_VALUE)
	if e == nil {
		owner, _, oe := k.GetStringValue("HNDOwner")
		k.Close()
		if oe != nil || owner != "HNDCloudDrive" {
			return errors.New("Google login shell action owned by another app")
		}
	} else if !errors.Is(e, registry.ErrNotExist) {
		return e
	}
	k, _, e = registry.CreateKey(registry.CURRENT_USER, keyPath, registry.QUERY_VALUE|registry.SET_VALUE)
	if e != nil {
		return e
	}
	for name, value := range map[string]string{
		"HNDOwner":  "HNDCloudDrive",
		"MUIVerb":   "HND CloudDrive — Đăng nhập Google",
		"AppliesTo": condition,
	} {
		if e = k.SetStringValue(name, value); e != nil {
			k.Close()
			return e
		}
	}
	if e = k.Close(); e != nil {
		return e
	}
	cmd, _, e := registry.CreateKey(registry.CURRENT_USER, keyPath+`\command`, registry.SET_VALUE)
	if e != nil {
		return e
	}
	line := `"` + executable + `" --login-from-drive "%1"`
	e = cmd.SetStringValue("", line)
	ce := cmd.Close()
	return errors.Join(e, ce)
}
func VerifyAddAccountSourceDrive(root string) error {
	if len(root) < 2 {
		return errors.New("select an HND CloudDrive in This PC")
	}
	letter := root[0]
	if letter < 'A' || letter > 'Z' || root[1] != ':' {
		return errors.New("invalid selected Cloud Files letter")
	}
	normalized := strings.TrimSuffix(strings.TrimSuffix(root[2:], `\`), "/")
	if normalized != "" {
		return errors.New("account action requires a drive root, not a user file")
	}
	owned, e := OwnedDriveLetter(letter)
	if e != nil {
		return e
	}
	if !owned {
		return errors.New("this drive is not managed by HND CloudDrive")
	}
	return nil
}
