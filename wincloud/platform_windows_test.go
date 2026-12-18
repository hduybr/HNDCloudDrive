package wincloud

import "testing"

func TestPersonalDriveMinimumPlatform(t *testing.T) {
	for _, build := range []uint32{0, 19041, 19045, 21999, 22000, 26100} {
		if supportsPersonalDrive(Platform{Build: build}) != (build >= 22000) {
			t.Fatal(build)
		}
	}
}
