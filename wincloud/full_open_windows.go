//go:build windows && amd64

package wincloud

import (
	"golang.org/x/sys/windows"
	"time"
)

type openWait struct {
	FullDrive
	until time.Time
}

func (f *fullWindow) openSelected() {
	for _, d := range f.view.Drives {
		if d.Letter == f.selected && d.Mounted {
			f.requestOpen(d)
			return
		}
	}
}
func (f *fullWindow) requestOpen(d FullDrive) {
	l := d.Letter
	if len(l) != 1 || l[0] < 'E' || l[0] > 'Z' || !d.Mounted || d.MountDone == nil {
		return
	}
	select {
	case <-d.MountDone:
		return
	default:
	}
	if !d.Ready {
		if f.waiting == nil {
			f.waiting = make(map[string]openWait)
		}
		now := time.Now()
		prev, ok := f.waiting[l]
		if !ok || prev.MountDone != d.MountDone || prev.Email != d.Email || !now.Before(prev.until) {
			f.waiting[l] = openWait{d, now.Add(12 * time.Second)}
		}
		// A click can advance the next probe but must never postpone it.
		if probe := now.Add(200 * time.Millisecond); f.next.IsZero() || probe.Before(f.next) {
			f.next = probe
		}
		f.view.Status = "Đang kết nối…"
		f.invalidate()
		return
	}
	if f.opening == nil {
		f.opening = make(map[string]time.Time)
		f.openResult = make(chan string, 32)
	}
	if time.Since(f.opening[l]) < 650*time.Millisecond {
		return
	}
	f.opening[l] = time.Now()
	done := d.MountDone
	result := f.openResult
	go func() {
		_, ok, e := currentDosTarget(l[0])
		select {
		case <-done:
			return
		default:
		}
		if e != nil || !ok || windows.ShellExecute(0, nil, trayUTF(l+":\\"), nil, nil, 1) != nil {
			select {
			case result <- l:
			default:
			}
		}
	}()
}
func (f *fullWindow) resumeOpens() {
	for l, prev := range f.waiting {
		delete(f.waiting, l)
		if time.Now().After(prev.until) {
			f.view.Status = "Chưa mở được ổ đĩa."
			f.invalidate()
			continue
		}
		for _, d := range f.view.Drives {
			if d.Letter == l && prev.MountDone == d.MountDone && d.Email == prev.Email {
				f.requestOpen(d)
				if w, ok := f.waiting[l]; ok {
					w.until = prev.until
					f.waiting[l] = w
				}
				break
			}
		}
	}
}
