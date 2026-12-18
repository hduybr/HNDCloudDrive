//go:build windows && amd64

package wincloud

import (
	"strings"
	"testing"
)

func TestPinSelectionRespectsUserIntentAndIntegrity(t *testing.T) {
	clean := nativeInfo{size: 4096, stamp: strings.Repeat("a", 64), partial: true}
	if !shouldHydratePin(fileAttributePinned, clean, 4096, false) {
		t.Fatal("pinned clean placeholder must be eligible for offline hydration")
	}
	cases := []struct {
		name      string
		attrs     uint32
		info      nativeInfo
		size      int64
		protected bool
	}{
		{"not pinned", 0, clean, 4096, false},
		{"protected conflict", fileAttributePinned, clean, 4096, true},
		{"dirty local edit", fileAttributePinned, nativeInfo{size: 4096, stamp: clean.stamp, partial: true, dirty: true}, 4096, false},
		{"already hydrated", fileAttributePinned, nativeInfo{size: 4096, stamp: clean.stamp}, 4096, false},
		{"directory", fileAttributePinned, nativeInfo{size: 4096, stamp: clean.stamp, partial: true, directory: true}, 4096, false},
		{"mismatched size", fileAttributePinned, clean, 4097, false},
		{"no identity stamp", fileAttributePinned, nativeInfo{size: 4096, partial: true}, 4096, false},
		{"zero file", fileAttributePinned, nativeInfo{size: 0, stamp: clean.stamp, partial: true}, 0, false},
		{"unsupported oversize", fileAttributePinned, nativeInfo{size: projectionMaxBytes + 1, stamp: clean.stamp, partial: true}, projectionMaxBytes + 1, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if shouldHydratePin(c.attrs, c.info, c.size, c.protected) {
				t.Fatal("unsafe offline hydration admitted")
			}
		})
	}
}

func TestAppStatusShowsOfflinePending(t *testing.T) {
	st := appStatus(UnifiedReport{LastPhase: "idle", PinRequested: 3, PinReady: 1, PinWaiting: 2})
	if !strings.Contains(st.Text, "2 tệp chờ tải offline") || st.Report.PinnedReady != 1 || st.Report.PinnedWaiting != 2 {
		t.Fatalf("pinned state missing in tray: %+v", st)
	}
	offline := appStatus(UnifiedReport{LastPhase: "offline", PinRequested: 1, PinReady: 0, PinWaiting: 1})
	if !strings.Contains(offline.Text, "Ngoại tuyến") || offline.Report.PinnedWaiting != 1 {
		t.Fatalf("offline pin state missing: %+v", offline)
	}
}
