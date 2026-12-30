//go:build windows && amd64

package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"hnd/clouddrive/auth"
	"hnd/clouddrive/wincloud"
)

const Version = "0.1.0-dev.99"

var BuildStamp = "unstamped"

type controller struct {
	googleEpoch      map[string]uint64
	googleShareStale map[string]string // shared letter -> immutable owner ID
	googleOwner      map[string]googleClientBinding
	googleBlocked    map[string]string // letter -> immutable profile key; controller-owned
	googleRebind     map[string]string
	pendingMS        *pendingMSLogin
	msFlight         *msFlight

	quotas      map[string]*quotaPoll
	auto        map[string]*autoSchedule
	shares      map[string]shareView
	choices     []sharedRoot
	choiceOwner string
	jobs        map[string]chan error
	results     map[string]string
	mounts      map[string]*mount
	notes       map[string]string
	retry       map[string]time.Time
}

func launch(target string) error {
	p, e := windows.UTF16PtrFromString(target)
	if e != nil {
		return e
	}
	return windows.ShellExecute(0, nil, p, nil, nil, 1)
}
func browser(url string) error {
	if !strings.HasPrefix(url, "https://accounts.google.com/") {
		return auth.ErrFullAccount
	}
	return launch(url)
}
func (c *controller) run(action wincloud.FullAction) wincloud.FullView {
	return c.runAccounts(action, auth.FullAccounts, auth.ReauthorizeFull)
}

func (c *controller) runAccounts(action wincloud.FullAction, list func() ([]*auth.FullAccount, error), signin googleSignIn) wincloud.FullView {
	ctx := context.Background()
	var result wincloud.FullView
	if c.shares == nil {
		c.auto = map[string]*autoSchedule{}
		c.shares = map[string]shareView{}
		c.jobs = map[string]chan error{}
		c.results = map[string]string{}
	}
	if len(c.jobs) > 0 && (action.Command == wincloud.RetryGoogleConfig || action.Command == wincloud.ReauthorizeGoogle || action.Command == 607 || action.Command == 603 || action.Command == 618 || action.Command == 616 || action.Command == 605 || action.Command == 606 || action.Command == 609 || action.Command >= 1000) {
		action.Command = 0
		result.Status = "Đang đồng bộ ngoại tuyến. Vui lòng chờ hoàn tất."
	}
	if action.Command == 607 && action.Upgrade && (c.msFlight != nil || c.pendingMS != nil) {
		action.Command = -1
	}
	if action.Command == 607 && !c.canExit() {
		result.Status = "Chưa thể thoát. Hãy đóng tệp đang mở và chờ tải lên hoàn tất."
		action.Command = -1
	}
	if action.Command == 607 {
		for key, m := range c.mounts {
			if m.stop() != nil {
				result.Status = "Chưa thể thoát. Hãy đóng tệp đang mở và chờ tải lên hoàn tất."
				break
			}
			delete(c.mounts, key)
			delete(c.retry, key)
			c.notes[key] = "Đã ngắt"
		}
		if len(c.mounts) == 0 {
			c.cancelMS()
			return wincloud.FullView{Exit: true}
		}
	}
	if action.Command == 612 {
		if launch("https://hduybr.github.io/HNDCloudDrive/privacy.html") != nil {
			result.Status = "Không mở được chính sách quyền riêng tư."
		}
	}
	// A pending login must not replace normal offline scheduling on every tick.
	autoTick := action.Command == 0
	var verifiedOne *auth.FullAccount
	if autoTick && (c.pendingMS != nil || c.msFlight != nil) && len(c.jobs) == 0 {
		if c.pendingMS.waiting(time.Now()) {
			result.Status = c.msStatus()
		} else {
			action.Command = 616
			action.Letter = "" // The retry does not target the selected drive.
		}
	}
	if c.msFlight != nil && c.msFlight.browser && (action.Command == 603 || action.Command == 618) {
		action.Command = -1
		result.Status = c.msStatus()
	}
	if action.Command == 603 || action.Command == 618 || action.Command == 616 {
		var a *auth.FullAccount
		var e error
		if action.Command == 618 {
			a, e = c.authorizeDropbox(ctx)
		} else if action.Command == 616 {
			a, e = c.stepMS(ctx)
		} else {
			a, e = auth.AuthorizeFull(ctx, action.Path, browser)
		}
		if e == errDBDuplicate {
			result.Owner = a.Letter
			result.Status = "Tài khoản Dropbox này đã kết nối."
			action = wincloud.FullAction{}
		} else if e == errOneMounted {
			result.DuplicateOne = a.Letter
			result.Owner = a.Letter
			action = wincloud.FullAction{}
		} else if e != nil {
			result.Status = "Chưa kết nối được. Hãy kiểm tra mạng và quyền Drive. Nếu Google chặn ứng dụng, hãy dừng và kiểm tra bản phát hành."
			if action.Command == 618 {
				result.Status = "Không thể kết nối Dropbox. Kiểm tra mạng và quyền truy cập."
			} else if e == errMSWaiting {
				result.Status = c.msStatus()
			} else if e == errMSLimited {
				result.Status = "Microsoft đang giới hạn yêu cầu. Hãy thử thêm OneDrive sau."
			} else if action.Command == 616 {
				result.Status = "Không kết nối được OneDrive. Kiểm tra mạng, tài khoản và quyền Microsoft."
			}
		} else {
			if action.Command == 616 {
				verifiedOne = a
			}
			if action.Command == 603 && a != nil {
				c.advanceGoogle(a)
				c.markGoogleShares(a)
				delete(c.googleBlocked, a.Letter)
				delete(c.googleOwner, a.Letter)
			}
			action.Letter = a.Letter
			action.Command = 605
			result.Owner = a.Letter
			result.Status = "Đăng nhập thành công. Đã lưu phiên trên máy này."
		}
	}
	accounts, e := list()
	if e != nil {
		return wincloud.FullView{Status: "Không đọc được hồ sơ đã lưu. Dữ liệu vẫn được giữ nguyên."}
	}
	if len(accounts) == 0 && result.Status == "" {
		result.Status = "Chọn Google Drive, OneDrive hoặc Dropbox để đăng nhập."
	}
	driveCount.Store(int32(len(accounts)))
	if action.Command == 1 {
		c.startAccounts(ctx, accounts, initialConnect, action.Update)
	}
	for _, a := range accounts {
		l := a.Letter
		m := c.mounts[l]
		cmd := 0
		if l == action.Letter {
			cmd = action.Command
		}
		if c.holdGoogleWork(a, cmd) {
			if c.needsOwner(a) {
				result.Status = googleClientSetup
			} else if c.needsGoogle(a) {
				result.Status = googleSignInNeeded
			} else {
				result.Status = googleRebindPending
			}
			cmd = 0
		}
		if (m == nil || m.local == nil) && !a.IsOneDrive() && !a.IsDropbox() && (cmd == 609 || cmd >= 1000) {
			c.chooseShare(ctx, a, cmd, &result, accounts)
		}
		if m != nil && !m.alive() {
			m.cancelProbe()
			delete(c.mounts, l)
			m = nil
			c.notes[l] = "Lỗi gắn ổ. Kiểm tra WinFsp."
			c.retry[l] = time.Now().Add(time.Minute)
		}
		// A saved client configuration changed: allow a silent check using the new client.
		if prev, ok := c.googleOwner[l]; ok && googleProfile(a) && prev != clientBinding(a) {
			delete(c.googleOwner, l)
			if m == nil {
				c.retry[l] = time.Time{}
			} else {
				m.nextProbe = time.Time{}
				m.nextGoogleCheck = time.Time{}
			}
		}
		if cmd == wincloud.RetryGoogleConfig {
			cmd = 0
			if c.needsOwner(a) && action.AccountKey == a.Key() {
				delete(c.googleOwner, l)
				if m == nil {
					cmd = 605
				} else {
					m.nextProbe = time.Time{}
					m.nextGoogleCheck = time.Time{}
				}
			}
		}
		if cmd == wincloud.ReauthorizeGoogle {
			cmd = 0
			if c.needsGoogle(a) && action.AccountKey == a.Key() {
				status, ok := c.reauthorizeGoogle(ctx, a, action.AccountKey, signin)
				result.Status = status
				if ok && m == nil {
					cmd = 605
				}
				if ok && m != nil {
					if c.googleRebind == nil {
						c.googleRebind = map[string]string{}
					}
					c.googleRebind[l] = a.Key()
				}
				if ok && m != nil && m.local != nil {
					m.nextProbe = time.Time{}
				}
			}
		}
		if c.googlePaused(a) && cmd == 605 {
			cmd = 0
		}
		// Never dismount an active or dirty drive to update child credentials.
		if c.awaitingRebind(a) && !c.googlePaused(a) && (m == nil || m.local == nil && m.canStop()) && len(c.jobs) == 0 && (cmd == 0 || cmd == 605) {
			cmd = 605
		}
		if cmd == 606 || cmd == 605 {
			if m != nil && m.stop() != nil {
				result.Status = "Ổ đang bận hoặc có tệp chờ tải lên. Hãy thử lại sau."
				cmd = 0
			} else {
				delete(c.googleRebind, l)
				delete(c.mounts, l)
				delete(c.retry, l)
				c.notes[l] = "Đã ngắt"
				m = nil
			}
		}
		again, pending := c.retry[l]
		if m == nil && !c.googlePaused(a) && (cmd == 605 || pending && time.Now().After(again)) {
			delete(c.retry, l)
			if sameEnrollment(a, verifiedOne) {
				m, c.notes[l] = mountChecked(a, oneDriveInfo{})
				if m != nil {
					c.deferFirstQuota(a)
				}
			} else {
				var dialErr error
				m, c.notes[l], dialErr = initialConnect(ctx, a)
				c.noteGoogleFailure(a, dialErr)
			}
			if m != nil {
				c.mounts[l] = m
			} else if !c.googlePaused(a) {
				c.retry[l] = time.Now().Add(time.Minute)
			}
		}
		if action.Command == 0 {
			m = c.networkTick(a, m)
		}
		label := c.notes[l]
		ready, idle := false, false
		if m != nil {
			s, e := m.stats()
			if e != nil || !occupied(l) {
				label = "Đang kết nối…"
			} else {
				m.decorate()
				ready = true
				idle = !s.busy()
				switch {
				case s.OutOfSpace:
					label = "Thiếu dung lượng đệm"
				case s.ErroredFiles > 0:
					label = "Có lỗi tải lên. Giữ ổ kết nối."
				case s.busy():
					label = fmt.Sprintf("Đang tải lên %d tệp", s.UploadsQueued+s.UploadsInProgress)
				case m.local != nil:
					label = localLabel(m)
				default:
					label = "Đã gắn ổ · Không có tệp chờ tải lên"
				}
				if cmd == 604 {
					if launch(l+":\\") != nil {
						result.Status = "Chưa mở được ổ đĩa."
					}
				}
			}
		} else if cmd == 604 {
			result.Status = "Chọn Kết nối lại để gắn ổ."
		}
		live := m == nil || m.local == nil
		var offline string
		if live || cmd == 611 || cmd == 615 {
			offline = c.offline(ctx, a, cmd, m, autoTick && cmd == 0 && live && !c.googlePaused(a) && !c.awaitingRebind(a))
		} else if cmd == 610 || cmd == 614 {
			result.Status = localLabel(m)
		}
		if !c.googlePaused(a) && !c.awaitingRebind(a) && live && ready && idle && autoTick && cmd == 0 && c.msFlight == nil {
			c.resumeQuick(a, m)
		}
		if offline != "" && l == action.Letter && result.Status == "" {
			result.Status = offline
		}
		if cmd == 619 {
			q, e := quickRoot(a)
			if e != nil || launch(q.files) != nil {
				result.Status = "Không mở được vùng ngoại tuyến."
			}
		}
		auto := c.auto[a.Key()]
		card := driveIdentity(a)
		card.Local = !live
		card.Status = label
		c.decorateGoogle(a, &card)
		if card.RecoveryPending && l == action.Letter && action.Command == wincloud.ReauthorizeGoogle {
			result.Status = googleRebindPending
		}
		card.Mounted = m != nil
		card.Ready = ready
		card.Idle = idle
		card.Auto = auto != nil && auto.enabled
		card.Offline = offline
		if m != nil {
			card.MountDone = m.done
		}
		if c.jobs[l] != nil {
			card.Idle = false
			card.Status = "Đang đồng bộ ngoại tuyến…"
		}
		if ready && live && !c.googlePaused(a) && !c.awaitingRebind(a) {
			card.Quota = c.mountedQuota(a, m)
		}
		result.Drives = append(result.Drives, card)
	}
	c.showShares(action, &result)
	if c.msFlight != nil && len(c.jobs) == 0 {
		result.Refresh = c.msFlight.done
	}

	return result
}
func fullLaunchMode(args []string) (background, valid bool) {
	if len(args) == 0 {
		return false, true
	}
	if len(args) == 1 && args[0] == "--startup" {
		return true, true
	}
	return false, false
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--remove-explorer-menus" {
		wincloud.RemoveFullExplorerMenus()
		return
	}
	if len(os.Args) == 3 && strings.HasPrefix(os.Args[1], "--explorer-") {
		e := explorerCommand(os.Args[1], os.Args[2])
		if os.Args[1] == "--explorer-pin" || os.Args[1] == "--explorer-release" {
			wincloud.ExplorerCacheResult(os.Args[1] == "--explorer-pin", e == nil)
			if e != nil {
				os.Exit(1)
			}
			return
		}
		if e != nil {
			wincloud.ExplorerError()
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println(Version, BuildStamp)
		return
	}
	background, ok := fullLaunchMode(os.Args[1:])
	if !ok {
		os.Exit(2)
	}
	title := "HND CloudDrive · " + Version
	if t, e := time.Parse(time.RFC3339, BuildStamp); e == nil {
		title += " · " + t.Format("02/01/2006 15:04:05") + " ICT"
	}
	c := controller{mounts: map[string]*mount{}, notes: map[string]string{}, retry: map[string]time.Time{}}
	if wincloud.RunFullPanel(title, Version, BuildStamp, auth.HasDesktopClient(), background, c.run) != nil {
		os.Exit(1)
	}
}
