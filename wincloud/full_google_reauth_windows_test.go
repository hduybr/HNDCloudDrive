//go:build windows && amd64

package wincloud

import "testing"

func TestGoogleRecoveryAndOwnerMenus(t *testing.T) {
	for _, tc := range []struct {
		d    FullDrive
		want int
	}{{FullDrive{RecoveryPending: true, Mounted: true}, statusID}, {FullDrive{GoogleConfigTarget: "K"}, RetryGoogleConfig}} {
		found := false
		for _, a := range driveActions(tc.d) {
			if a.id == tc.want {
				found = true
			}
			if a.id == ReauthorizeGoogle || a.id == 610 || a.id == 614 || a.id == 609 {
				t.Fatal("unsafe retry or new consent offered", a.id)
			}
		}
		if !found {
			t.Fatal("no guidance or explicit owner retry")
		}
	}
	for _, a := range driveActions(FullDrive{Shared: true, Mounted: true, SharedNeedsReopen: true}) {
		if a.id != 606 {
			t.Fatal("stale shared child still offered open")
		}
	}
	f := &fullWindow{selected: "W", busy: true, view: FullView{Drives: []FullDrive{{Letter: "W", GoogleConfigTarget: "owner-only"}}}}
	f.startFor(ReauthorizeGoogle, "owner-only")
	if f.pending.Command != 0 {
		t.Fatal("config issue opened consent")
	}
	f.startFor(RetryGoogleConfig, "owner-only")
	if f.pending.Command != RetryGoogleConfig {
		t.Fatal("manual owner retry missing")
	}
}
func TestGoogleReauthMenuIsSpecificAndBound(t *testing.T) {
	for _, row := range []struct {
		d    FullDrive
		want bool
	}{
		{FullDrive{Letter: "Z", GoogleTarget: "key-A"}, true}, {FullDrive{Letter: "Y", GoogleTarget: "key-B", Mounted: true, Local: true}, true},
		{FullDrive{GoogleTarget: "key", Dropbox: true}, false}, {FullDrive{GoogleTarget: "key", Microsoft: true}, false}, {FullDrive{GoogleTarget: "key", Shared: true}, false}, {FullDrive{}, false},
	} {
		n := 0
		for _, action := range driveActions(row.d) {
			if action.id == ReauthorizeGoogle {
				n++
			}
		}
		if (n == 1) != row.want || n > 1 {
			t.Fatal("wrong provider/duplicate action")
		}
	}
	f := &fullWindow{selected: "Z", busy: true, view: FullView{Drives: []FullDrive{{Letter: "Z", GoogleTarget: "key-A"}, {Letter: "Y", GoogleTarget: "key-B"}}}}
	f.startFor(ReauthorizeGoogle, "key-B")
	if f.pending.Command != 0 {
		t.Fatal("reassigned letter allowed")
	}
	f.startFor(ReauthorizeGoogle, "key-A")
	if f.pending.Command != ReauthorizeGoogle || f.pending.Letter != "Z" || f.pending.AccountKey != "key-A" {
		t.Fatal("lost account owner while UI busy")
	}
}
