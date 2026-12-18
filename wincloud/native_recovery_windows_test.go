//go:build windows && amd64

package wincloud

import (
	"hnd/clouddrive/drive"
	"strings"
	"testing"
)

func TestNativeIdentityStamp(t *testing.T) {
	hash := strings.Repeat("a", 64)
	id, stamp, ok := decodeNativeIdentity(encodeNativeIdentity(drive.File{ID: "file_A", SHA256: hash}))
	if !ok || id != "file_A" || stamp != hash {
		t.Fatal("stamp roundtrip failed")
	}
	if id, stamp, ok = decodeNativeIdentity("legacy_A"); !ok || id != "legacy_A" || stamp != "" {
		t.Fatal("legacy identity failed")
	}
	for _, bad := range []string{"", "HND1|file_A|bad", "HND1||" + hash, "HND2|file_A|" + hash, "HND1|file_A|" + strings.ToUpper(hash), "HND1|file_A|" + hash + "|extra"} {
		if _, _, ok := decodeNativeIdentity(bad); ok {
			t.Fatal("invalid identity accepted")
		}
	}
}
