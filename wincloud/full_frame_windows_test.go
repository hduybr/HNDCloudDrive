//go:build windows && amd64

package wincloud

import (
	"runtime"
	"testing"
)

func TestLocalizedPanelFrame(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	screen, _, _ := trayUser.NewProc("GetDC").Call(0)
	if screen == 0 {
		t.Skip("no desktop")
	}
	defer trayUser.NewProc("ReleaseDC").Call(0, screen)
	dc, _, _ := panelGDI.NewProc("CreateCompatibleDC").Call(screen)
	defer panelGDI.NewProc("DeleteDC").Call(dc)
	bmp, _, _ := panelGDI.NewProc("CreateCompatibleBitmap").Call(screen, panelW*2, panelH*2)
	defer panelGDI.NewProc("DeleteObject").Call(bmp)
	old, _, _ := panelGDI.NewProc("SelectObject").Call(dc, bmp)
	defer panelGDI.NewProc("SelectObject").Call(dc, old)
	f := fullWindow{}
	if err := f.images.load(); err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"Tiếng Anh", "English", "英语", "英語", "영어"} {
		f.lang = i
		f.languageMenu()
		if f.menu.entries[1].label != want {
			t.Fatal(i)
		}
		for j, item := range f.menu.entries {
			if item.id != languageID+1+j || item.label == "" {
				t.Fatal(i, j)
			}
		}
		for _, pct := range []int{100, 125, 150} {
			panelGDI.NewProc("SetMapMode").Call(dc, 8)
			panelGDI.NewProc("SetWindowExtEx").Call(dc, 100, 100, 0)
			panelGDI.NewProc("SetViewportExtEx").Call(dc, uintptr(pct), uintptr(pct), 0)
			f.paintFrame(dc)
			dark := 0
			for y := 125; y < 151; y += 2 {
				for x := 225; x < 375; x += 2 {
					rgb, _, _ := panelGDI.NewProc("GetPixel").Call(dc, uintptr(x), uintptr(y))
					if rgb&255 < 120 {
						dark++
					}
				}
			}
			if dark < 3 {
				t.Fatalf("missing menu ink lang=%d scale=%d", i, pct)
			}
		}
	}
}
