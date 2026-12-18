//go:build windows && amd64

package wincloud

import "errors"

// The delete veto was acknowledged but did not retain fixture files on
// Cloud Files build 19041.1081. Require a Windows 11 generation platform.
// A minimum build alone does not certify a release.
func supportsPersonalDrive(p Platform) bool { return p.Build >= 22000 }

func CheckSupportedPlatform() error {
	p, e := PlatformInfo()
	if e != nil || !supportsPersonalDrive(p) {
		return errors.New("HND CloudDrive requires Windows 11 x64 Cloud Files (build 22000 or newer). Sync and setup were not started")
	}
	return nil
}

func ShowUnsupportedPlatform() {
	setupMessage("HND CloudDrive requires Windows 11 x64 with Cloud Files. Setup and sync were stopped to protect local changes.", 0x30)
}
