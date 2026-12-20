//go:build windows && amd64

package wincloud

import "testing"

func TestFullProviderMenu(t *testing.T) {
	f := fullWindow{}
	f.activate(603)
	if f.menu == nil || len(f.menu.entries) != 3 || f.menu.entries[2].label != "Dropbox" || f.menu.entries[2].id != 618 || f.menu.entries[0].label != "Google Drive" || f.menu.entries[1].label != "Microsoft OneDrive" {
		t.Fatal("provider selection")
	}
	for _, r := range driveActions(FullDrive{Microsoft: true, Mounted: true}) {
		if r.id == 609 {
			t.Fatal("Google shared drive menu on Microsoft account")
		}
	}
	v := FullView{Drives: []FullDrive{{Letter: "Z"}, {Letter: "Y"}, {Letter: "X", Microsoft: true, Title: "OneDrive"}}, Owner: "X"}
	f.menu = nil
	f.result = make(chan FullView, 1)
	f.result <- v
	f.tick()
	if f.page != 1 || f.focus != firstCard {
		t.Fatal("new account hidden")
	}
	d, ok := f.card(firstCard)
	if !ok || d.heading() != "OneDrive (X:)" {
		t.Fatal("wrong provider label")
	}
}
