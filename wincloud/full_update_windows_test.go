//go:build windows && amd64

package wincloud

import (
	"hnd/clouddrive/internal/previewupdate"
	"testing"
	"time"
)

func TestUpdateIcon(t *testing.T) {
	h := updateIcon()
	if h == 0 {
		t.Fatal("no notification icon")
	}
	trayUser.NewProc("DestroyIcon").Call(h)
}
func TestUpdateMenuLanguagesAndConsent(t *testing.T) {
	for i, label := range []string{"Cập nhật ngay", "Update now", "立即更新", "今すぐ更新", "지금 업데이트"} {
		f := &fullWindow{lang: i}
		f.updates.available.Version = "0.1.0-dev.97"
		f.appMenu()
		if f.menu.entries[3].id != checkUpdateID {
			t.Fatal("update entry missing")
		}
		f.activate(menuID + 3)
		if len(f.menu.entries) != 2 || f.tr(f.menu.entries[0].label) != label || f.menu.entries[0].id != installUpdateID || f.menu.entries[1].id != laterUpdateID {
			t.Fatal("wrong actions")
		}
		f.keyboard(13)
		if f.menu != nil || f.updates.download != nil || f.updates.available.Version == "" {
			t.Fatal("Later must retain offer without fetching")
		}
	}
}
func TestUpdateResultAndCooldown(t *testing.T) {
	var dest *previewupdate.Package
	f := fullWindow{}
	ch := make(chan updateResult, 1)
	f.updates = panelUpdates{onExit: &dest, next: time.Now().Add(24 * time.Hour), checking: ch}
	f.checkRelease(true)
	if !f.updates.manual || ch != f.updates.checking {
		t.Fatal("duplicate check")
	}
	ch <- updateResult{}
	f.updateTick()
	if f.updates.notice != "Đang dùng bản mới nhất." || f.updates.download != nil || f.updates.checking != nil {
		t.Fatal("self update")
	}
	f.updates.checking = ch
	f.updates.manual = true
	ch <- updateResult{failed: true}
	f.updateTick()
	if f.updates.notice != "Chưa kiểm tra được bản mới." {
		t.Fatal("network error reported as current")
	}
	f.updates.notice = ""
	f.updates.checking = ch
	ch <- updateResult{failed: true}
	f.updateTick()
	if f.updates.notice != "" || f.updates.download != nil {
		t.Fatal("background failure interrupted work")
	}
}
func TestUpdateRequiresCleanExit(t *testing.T) {
	for _, allow := range []bool{false, true} {
		var dest *previewupdate.Package
		p := new(previewupdate.Package)
		ch := make(chan *previewupdate.Package, 1)
		ch <- p
		changes := make(chan FullAction, 1)
		f := fullWindow{result: make(chan FullView, 1), run: func(a FullAction) FullView { changes <- a; return FullView{Exit: allow} }}
		f.updates = panelUpdates{onExit: &dest, next: time.Now().Add(time.Hour), download: ch, cancel: func() {}}
		f.updateTick()
		if dest != nil || f.updates.staged != p {
			t.Fatal("bypassed exit preflight")
		}
		a := <-changes
		if !a.Upgrade || a.Command != 607 {
			t.Fatal("wrong command")
		}
		v := <-f.result
		f.finishUpdate(v.Exit)
		if (dest == p) != allow || f.updates.staged != nil {
			t.Fatal("unsafe handoff")
		}
		f.finishUpdate(true)
		if !allow && dest != nil {
			t.Fatal("normal exit reopened a rejected update")
		}
	}
}
func TestUpdateSkipsActiveTransfer(t *testing.T) {
	f := fullWindow{view: FullView{Drives: []FullDrive{{Mounted: true, Ready: true, Idle: false}}}}
	f.updates.available.Version = "0.1.0-dev.100"
	f.downloadRelease()
	if f.updates.download != nil || f.updateSummary() == "" {
		t.Fatal("download while busy")
	}
}
func TestUpdateFailedStageStaysOpen(t *testing.T) {
	var dest *previewupdate.Package
	ch := make(chan *previewupdate.Package, 1)
	ch <- nil
	f := fullWindow{updates: panelUpdates{onExit: &dest, next: time.Now().Add(time.Hour), download: ch, cancel: func() {}}}
	f.updateTick()
	if f.busy || dest != nil || f.updates.staged != nil || f.updateSummary() == "" {
		t.Fatal("bad stage triggered exit")
	}
}
