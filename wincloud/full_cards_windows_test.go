//go:build windows && amd64

package wincloud

import (
	"bytes"
	"image/png"
	"testing"
)

func TestFullDriveMenus(t *testing.T) {
	for _, tc := range []struct {
		d    FullDrive
		want []int
	}{
		{FullDrive{Mounted: true}, []int{604, 619, 609, 611, 610, 614, 606}},
		{FullDrive{}, []int{605, 619, 609, 611, 614}},
		{FullDrive{Mounted: true, Local: true}, []int{604, 619, 611, 606}},
		{FullDrive{Shared: true, Mounted: true}, []int{604, 606}},
	} {
		got := driveActions(tc.d)
		if len(got) != len(tc.want) {
			t.Fatalf("wrong action count: %v", got)
		}
		for i, entry := range got {
			if entry.id != tc.want[i] || entry.label == "" {
				t.Fatal(entry)
			}
		}
	}
}
func TestFullCompactTargets(t *testing.T) {
	f := &fullWindow{view: FullView{Drives: []FullDrive{{Letter: "Z", Mounted: true}, {Letter: "Y", Mounted: true}, {Letter: "X", Shared: true, Mounted: true}}}}
	if f.hit(338, 34) != 603 || f.hit(467, 304) != aboutID || f.hit(33, 26) != logoID {
		t.Fatal("toolbar targets")
	}
	for _, tc := range []struct {
		x      int
		letter string
	}{{243, "Z"}, {496, "Y"}} {
		id := f.hit(tc.x, 91)
		d, ok := f.card(id)
		if !ok || d.Letter != tc.letter || id < firstMore {
			t.Fatal("wrong drive")
		}
		f.activate(id)
		if f.menu == nil || f.menu.letter != d.Letter || f.menu.y+len(f.menu.entries)*34+42 > panelH {
			t.Fatal("menu bounds")
		}
		for i := range f.menu.entries {
			if f.hit(f.menu.x+15, f.menu.y+45+i*34) != i+menuID {
				t.Fatal("menu target")
			}
		}
		f.keyboard(27)
	}
	f.changePage(1)
	if d, ok := f.card(f.hit(245, 172)); !ok || d.Letter != "X" {
		t.Fatal("single last card")
	}
	if _, ok := f.card(secondCard); ok {
		t.Fatal("phantom card")
	}
	f.changePage(1)
	if f.page != 1 {
		t.Fatal("advanced past end")
	}
	f.activate(aboutID)
	if !f.about || f.hit(300, 290) != dismissID {
		t.Fatal("about")
	}
	f.keyboard(27)
	if f.about {
		t.Fatal("escape")
	}
}
func TestFullPendingActionKeepsOwner(t *testing.T) {
	got := make(chan FullAction, 1)
	f := &fullWindow{selected: "Z", busy: true, result: make(chan FullView, 1), run: func(a FullAction) FullView { got <- a; return FullView{} }}
	f.start(606)
	f.selected = "Y"
	f.result <- FullView{Drives: []FullDrive{{Letter: "Y"}, {Letter: "Z"}}}
	f.tick()
	if act := <-got; act.Letter != "Z" || act.Command != 606 {
		t.Fatalf("retargeted action: %v", act)
	}
}
func TestFullBranding(t *testing.T) {
	for _, src := range [][]byte{fullLogo, blueDrive, tealDrive} {
		cfg, e := png.DecodeConfig(bytes.NewReader(src))
		if e != nil || cfg.Width < 128 || cfg.Height < 128 {
			t.Fatal("invalid asset")
		}
	}
	b, date, clock := fullBuildLabels("0.1.0-dev.76", "2026-12-19T19:30:15Z")
	if b != "76" || date != "20/12/2026" || clock != "02:30:15 (GMT+7)" {
		t.Fatal(b, date, clock)
	}
	_, d, c := fullBuildLabels("0.1.0-dev.76", "unstamped")
	if d != "Chưa ghi" || c != "Chưa ghi" {
		t.Fatal("fabricated stamp")
	}
}
func TestFullCardQuota(t *testing.T) {
	fixtures := map[FullQuota]string{
		{}: "Chưa có thông tin dung lượng",
		{Known: true, Used: 6200000000, Limit: 15000000000}: "Đã dùng 6,2 GB / 15 GB",
		{Known: true, Used: 2048000}:                        "Đã dùng 2 MB",
		{Known: true, Used: 0, Limit: 2000000000000}:        "Đã dùng 0 / 2 TB",
	}
	for q, want := range fixtures {
		if got := q.summary(); got != want {
			t.Fatalf("%v got %s", q, got)
		}
	}
}
