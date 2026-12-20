//go:build windows && amd64

package wincloud

import "context"

// WorkspaceUIBackend is supplied only by the scoped workspace product. Status
// must be a cheap, read-only snapshot: no OAuth, network I/O or file mutations.
// Enable is the only operation allowed to start Google authorization; it must
// only enroll/fetch the app-owned workspace for the verified account, and must
// not mount a drive or change the independent metadata viewer. OpenFolder must
// revalidate its own bound local directory; no path is ever supplied by the UI.
// Operations are serialized by a window and should honor context cancellation.
// A backend must enforce its own per-workspace ownership across processes.
type WorkspaceUIBackend interface {
	Status(context.Context) (WorkspaceUIStatus, error)
	Enable(context.Context) error
	Sync(context.Context) error
	OpenFolder(context.Context) error
}

type WorkspaceUIConnectivity uint8

const (
	WorkspaceUIUnknown WorkspaceUIConnectivity = iota
	WorkspaceUIOnline
	WorkspaceUIOffline
)

// Verified is a positive assertion by the worker, not a default. It is only
// set after online reconciliation, exact remote readback for any upload and
// verified local apply/receipt for any download for this same bound workspace.
// Invalidate it on any new edit, interrupted run or binding/connection change.
type WorkspaceUIStatus struct {
	Configured, FolderReady, NeedsSignIn, InProgress, Verified bool
	Checking, AuthUnavailable, Attention, LastCheck            bool
	Connectivity                                               WorkspaceUIConnectivity
	Letter                                                     bool
	Skipped, Pending, Conflicts                                uint32
}

type workspaceUIAction uint8

const (
	wuRefresh workspaceUIAction = iota
	wuEnable
	wuOpen
	wuSync
)

type workspaceUIModel struct {
	status                                WorkspaceUIStatus
	hasStatus, busy, failure, importError bool
	action                                workspaceUIAction
}

type workspaceUIPresentation struct {
	title, description, status, enableLabel string
	enable, open, sync                      bool
}

func (m workspaceUIModel) view(lang previewLanguage) workspaceUIPresentation {
	pick := lang.pick
	p := workspaceUIPresentation{
		title: pick("HND CloudDrive · Thư mục đồng bộ", "HND CloudDrive · Sync folder"),
		description: pick(
			"Chỉ đồng bộ thư mục do HND CloudDrive tạo. Không đồng bộ hoặc xóa các tệp Drive khác.",
			"Only the folder HND CloudDrive creates is synced. Other Drive files aren't synced or deleted.",
		),
		enableLabel: pick("Đăng nhập Google", "Sign in with Google"),
	}
	s := m.status
	if s.FolderReady {
		p.description = pick("Dùng Mở thư mục để làm việc. Tối đa 64 tệp, mỗi tệp 5 MiB. Hỗ trợ tên tiếng Việt có phần mở rộng. Không đồng bộ thư mục con.", "Use Open folder. Up to 64 files, 5 MiB each. Use English or Vietnamese names with an extension and no subfolders.")
		if s.Letter {
			p.description = pick("Ổ Z: · Thư mục riêng, tối đa 64 tệp, mỗi tệp 5 MiB. Hỗ trợ tên tiếng Việt có phần mở rộng. Không đồng bộ thư mục con hoặc thao tác xóa.", "Z: · Dedicated folder, up to 64 files, 5 MiB each. Use English or Vietnamese names with an extension. Subfolders and deletions are not synced.")
		}
	}
	if s.Configured && s.FolderReady && !s.NeedsSignIn {
		p.enableLabel = pick("Đã đăng nhập", "Signed in")
	}
	if s.Configured && s.NeedsSignIn {
		p.enableLabel = pick("Đăng nhập lại Google", "Sign in to Google again")
	}
	if !m.hasStatus {
		if m.busy {
			p.status = pick("Đang kiểm tra trạng thái…", "Checking status…")
		} else {
			p.status = pick("Chưa kiểm tra được trạng thái.", "Couldn't check status.")
			p.sync = true // only reload state, never authorize/create
		}
		return p
	}
	if s.Checking {
		p.status = pick("Đang kiểm tra trạng thái…", "Checking status…")
		return p
	}
	if !m.busy {
		p.open = s.Configured && s.FolderReady
		p.enable = !s.AuthUnavailable && !s.InProgress && ((!s.Configured && !s.Attention && s.Connectivity != WorkspaceUIOffline) || s.NeedsSignIn)
		p.sync = !s.AuthUnavailable && !s.InProgress && s.Configured && !s.NeedsSignIn
	}
	if s.AuthUnavailable {
		p.status = pick("Bản này chưa có cấu hình đồng bộ Google.", "Google sync isn't configured in this build.")
		return p
	}
	switch {
	case m.busy && m.action == wuEnable:
		p.status = pick("Đang thiết lập. Hoàn tất trong trình duyệt nếu Google yêu cầu.", "Setting up. Continue in your browser if Google asks.")
	case (m.busy && m.action == wuSync) || s.InProgress:
		p.status = pick("Đang đồng bộ. Bạn có thể tiếp tục dùng thư mục cục bộ.", "Syncing. You can keep using the local folder.")
	case s.Configured && s.NeedsSignIn:
		p.status = pick("Cần đăng nhập lại. Chưa có xác nhận đồng bộ mới.", "Sign in again. New changes haven't been verified.")
	case s.Conflicts > 0:
		p.status = pick("Có bản sửa khác nhau. HND CloudDrive chưa gộp chúng.", "There are conflicting edits. HND CloudDrive hasn't merged them.")
	case s.Connectivity == WorkspaceUIOffline:
		if s.Pending != 0 {
			p.status = pick("Ngoại tuyến. Còn thay đổi đang chờ đồng bộ.", "Offline. Changes are waiting to sync.")
		} else if s.FolderReady {
			p.status = pick("Ngoại tuyến. Bạn vẫn mở được thư mục cục bộ.", "Offline. You can still open the local folder.")
		} else {
			p.status = pick("Ngoại tuyến. Chưa thể kiểm tra đồng bộ.", "Offline. Sync can't be checked yet.")
		}
	case m.importError:
		p.status = pick("Không đọc được cấu hình. Chọn lại tệp JSON OAuth loại Desktop app trên máy.", "Select a valid local Desktop app OAuth JSON file and try again.")
	case m.failure:
		p.status = pick("Chưa xác minh được thao tác vừa rồi. Bạn có thể thử lại.", "Couldn't verify the last action. You can try again.")
	case s.Attention:
		p.status = pick("Chưa kiểm tra xong. HND CloudDrive sẽ thử lại.", "The check didn't finish. HND CloudDrive will retry.")
	case !s.Configured:
		p.status = pick("Chưa bật. Chọn Đăng nhập Google. Lần đầu cần tệp JSON OAuth loại Desktop app.", "Off. Choose Sign in with Google. Select your Desktop app OAuth JSON on first use.")
	case !s.FolderReady:
		p.status = pick("Thư mục chưa sẵn sàng. Chưa đồng bộ.", "Folder not ready. Not synced.")
	case s.Skipped > 0:
		p.status = pick("Có mục bị bỏ qua. Kiểm tra tên, định dạng hoặc tệp đang mở.", "Some items were skipped. Check names, file types and open files.")
	case s.Pending > 0:
		p.status = pick("Còn thay đổi đang chờ đồng bộ.", "Changes are waiting to sync.")
	case s.Connectivity == WorkspaceUIOnline && s.Verified:
		p.status = pick("Đã xác minh đồng bộ hai chiều.", "Two-way sync verified.")
	case s.Connectivity == WorkspaceUIOnline && s.LastCheck:
		p.status = pick("Lượt kiểm tra gần nhất không còn thay đổi chờ.", "No pending changes at the last check.")
	default:
		p.status = pick("Chưa xác minh đồng bộ hai chiều.", "Two-way sync not yet verified.")
	}
	return p
}
