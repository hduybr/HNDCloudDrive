//go:build windows && amd64

package wincloud

import (
	"bytes"
	"encoding/binary"
	"image/png"
	"io"
	"strings"
	"testing"

	"hnd/clouddrive/drive"
)

func TestCloudProviderIconsAreDistinctValidMultisizeICO(t *testing.T) {
	seen := map[string][]byte{}
	for _, provider := range []string{"google", "dropbox", "test", "google-full", "onedrive-full"} {
		b, e := makeProviderIcon(provider)
		if e != nil || len(b) < 200 {
			t.Fatalf("no icon for %s: %v", provider, e)
		}
		if binary.LittleEndian.Uint16(b[:2]) != 0 || binary.LittleEndian.Uint16(b[2:4]) != 1 {
			t.Fatalf("not ICO: %s", provider)
		}
		count := int(binary.LittleEndian.Uint16(b[4:6]))
		if count != 6 {
			t.Fatalf("provider %s has %d ICO sizes, want 6", provider, count)
		}
		for i := 0; i < count; i++ {
			entry := b[6+i*16 : 6+(i+1)*16]
			length := binary.LittleEndian.Uint32(entry[8:12])
			offset := binary.LittleEndian.Uint32(entry[12:16])
			if int(offset+length) > len(b) {
				t.Fatalf("invalid ICO offset for %s", provider)
			}
			decoded, e := png.Decode(bytes.NewReader(b[offset : offset+length]))
			if e != nil || decoded.Bounds().Dx() < 16 {
				t.Fatalf("invalid PNG icon for %s: %v", provider, e)
			}
		}
		for other, payload := range seen {
			if bytes.Equal(payload, b) {
				t.Fatalf("%s and %s have indistinguishable artwork", provider, other)
			}
		}
		seen[provider] = b
	}
	if _, e := makeProviderIcon("unconnected"); e == nil {
		t.Fatal("unknown provider icon accepted")
	}
}
func TestPersonalGoogleQuotaFormattingUsesCloudNotSSD(t *testing.T) {
	limit := int64(15 << 30)
	q := drive.AccountQuota{Email: "person@gmail.com", Limit: &limit, Usage: 19 << 29, DriveUsage: 7 << 30}
	got := personalCapacity(q)
	if got.Provider != "Google Drive" || got.Account != "person@gmail.com" || !strings.Contains(got.Display, "9.5 GB") ||
		!strings.Contains(got.Display, "15.0 GB") || !strings.Contains(got.Display, "5.5 GB") {
		t.Fatalf("unexpected account quota: %+v", got)
	}
	unlimited := personalCapacity(drive.AccountQuota{Usage: 50_000_000_000})
	if !unlimited.UnlimitedOrUnknown || unlimited.LimitBytes != 0 || !strings.Contains(unlimited.Display, "không được công bố") {
		t.Fatalf("missing quota was fabricated: %+v", unlimited)
	}
	if _, e := io.ReadAll(strings.NewReader(got.Display)); e != nil {
		t.Fatal(e)
	}
}
