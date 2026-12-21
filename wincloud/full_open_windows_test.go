//go:build windows && amd64

package wincloud

import (
	"testing"
	"time"
)

func TestFullDiskPaint(t *testing.T) {
	var img panelImages
	if err := img.load(); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, panelW*panelH*16)
	for i, d := range img.disks {
		x := 81 + 255*i
		d.blitDisk(b, x, 93)
		at := ((2*93+diskH/2)*panelW*2 + x*2 + diskW/2) * 4
		if b[at+2] > 100 || b[at+1] < 80 || b[at] < 120 {
			t.Fatalf("missing cloud %d", i)
		}
	}
}
func TestFullOpenDuringLogin(t *testing.T) {
	done := make(chan struct{})
	d := FullDrive{Letter: "Y", Mounted: true, MountDone: done}
	f := fullWindow{busy: true, progress: "OAuth", view: FullView{Drives: []FullDrive{d}}}
	f.open(d)
	if len(f.waiting) != 1 || f.pending.Command != 0 {
		t.Fatal("open lost behind login")
	}
	limit := f.waiting["Y"].until
	f.resumeOpens()
	if f.waiting["Y"].until != limit {
		t.Fatal("retry reset deadline")
	}
	f.view.Drives[0].MountDone = make(chan struct{})
	f.resumeOpens()
	if len(f.waiting) != 0 {
		t.Fatal("retargeted stale request")
	}
	f.waiting["Y"] = openWait{d, time.Now().Add(-time.Second)}
	f.resumeOpens()
	if len(f.waiting) != 0 || f.view.Status != "Chưa mở được ổ đĩa." {
		t.Fatal("timeout")
	}
	close(done)
	f.open(d)
	if len(f.waiting) != 0 {
		t.Fatal("closed session")
	}
}

func TestReadinessCadence(t *testing.T) {
	now := time.Now()
	f := fullWindow{}
	v := FullView{Drives: []FullDrive{{Mounted: true, MountDone: make(chan struct{})}}}
	f.scheduleRefresh(v, now)
	if f.next.Sub(now) > 250*time.Millisecond {
		t.Fatal("slow initial check")
	}
	f.view = v
	now = now.Add(6 * time.Second)
	f.scheduleRefresh(v, now)
	if f.next.Sub(now) != 3*time.Second {
		t.Fatal("unbounded polling")
	}
	v.Drives[0].Ready = true
	f.scheduleRefresh(v, now)
	if f.next.Sub(now) != 3*time.Second {
		t.Fatal("ready drive")
	}
}

func TestPartialViewKeepsControllerSerialized(t *testing.T) {
	f := fullWindow{busy: true, progress: "loading", result: make(chan FullView, 2)}
	f.result <- FullView{Partial: true, Drives: []FullDrive{{Letter: "W", Mounted: true, Ready: true}}}
	f.tick()
	if !f.busy || len(f.view.Drives) != 1 || !f.view.Drives[0].Ready {
		t.Fatal("partial view")
	}
	f.result <- FullView{}
	f.tick()
	if f.busy || f.progress != "" || len(f.view.Drives) != 0 {
		t.Fatal("final view")
	}
}

func TestRequestOpenPreservesEarlierProbe(t *testing.T) {
	d := FullDrive{Letter: "Y", Mounted: true, MountDone: make(chan struct{})}
	earlier := time.Now().Add(30 * time.Millisecond)
	f := fullWindow{next: earlier}
	f.requestOpen(d)
	if !f.next.Equal(earlier) {
		t.Fatal("opening the drive postponed its readiness check")
	}
	deadline := f.waiting[d.Letter].until
	f.requestOpen(d)
	if f.waiting[d.Letter].until != deadline {
		t.Fatal("repeat click extended pending open")
	}
	f.next = time.Now().Add(3 * time.Second)
	f.requestOpen(d)
	if time.Until(f.next) > 200*time.Millisecond {
		t.Fatal("pending open must use the fast readiness cadence")
	}
}
