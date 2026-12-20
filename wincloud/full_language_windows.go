//go:build windows && amd64

package wincloud

import (
	"golang.org/x/sys/windows/registry"
	"math"
	"strings"
	"unsafe"
)

const languageID = 760
const localeKey = `Software\HNDCloudDrive\Full`

var languages = [3]string{"Việt Nam", "English", "简体中文"}
var tags = [3]string{"vi-VN", "en-US", "zh-CN"}

func savedLanguage() int {
	k, e := registry.OpenKey(registry.CURRENT_USER, localeKey, registry.QUERY_VALUE)
	if e != nil {
		return 0
	}
	defer k.Close()
	val, _, _ := k.GetStringValue("Language")
	for i, tag := range tags {
		if val == tag {
			return i
		}
	}
	return 0
}
func (f *fullWindow) setLanguage(i int) {
	if i < 0 || i >= len(tags) {
		return
	}
	f.lang = i
	f.syncExplorer(f.view.Drives)
	k, _, e := registry.CreateKey(registry.CURRENT_USER, localeKey, registry.SET_VALUE)
	if e == nil {
		defer k.Close()
		e = k.SetStringValue("Language", tags[i])
	}
	if e != nil {
		f.view.Status = "Không lưu được ngôn ngữ."
	}
}
func (f *fullWindow) languageMenu() {
	m := &panelMenu{title: f.tr("Ngôn ngữ"), x: 180, y: 52}
	for i, name := range languages {
		m.entries = append(m.entries, panelItem{name, "", languageID + 1 + i})
	}
	f.menu = m
	f.hover = 0
	f.focus = menuID + f.lang
}

// Only translate application strings. Never pass user file names, email
// addresses, or shared drive names through the dictionary.
var translations = map[string][2]string{
	"Đồng bộ ổ ": {"Sync drive ", "同步驱动器 "},
	"Đã gắn ổ":   {"Connected", "已连接"},
	"Tài khoản Dropbox này đã kết nối.":                                         {"This Dropbox account is already connected.", "此 Dropbox 账号已连接。"},
	"Không thể kết nối Dropbox. Kiểm tra mạng và quyền truy cập.":               {"Check your connection and Dropbox permissions.", "请检查网络和 Dropbox 权限。"},
	"Hãy đăng nhập Dropbox và kiểm tra quyền của rclone.":                       {"Sign in to Dropbox and review rclone permissions.", "请登录 Dropbox 并检查 rclone 权限。"},
	"Chọn Google Drive, OneDrive hoặc Dropbox để đăng nhập.":                    {"Select Google Drive, OneDrive or Dropbox to sign in.", "请选择 Google Drive、OneDrive 或 Dropbox 登录。"},
	"Hãy đăng nhập Microsoft và cấp quyền cho rclone.":                          {"Sign in to Microsoft and review rclone permissions.", "请登录 Microsoft 并查看 rclone 权限。"},
	"OneDrive sẽ tự thử lại lúc %s.":                                            {"OneDrive will retry at %s.", "OneDrive 将于 %s 自动重试。"},
	"OneDrive đang chờ Microsoft. Ứng dụng sẽ tự thử lại.":                      {"Waiting for Microsoft. OneDrive will retry automatically.", "正在等待微软响应。OneDrive 将自动重试。"},
	"Microsoft đang giới hạn yêu cầu. Hãy thử thêm OneDrive sau.":               {"Microsoft is limiting requests. Try adding OneDrive later.", "微软正在限制请求。请稍后再尝试添加 OneDrive。"},
	"Không kết nối được OneDrive. Kiểm tra mạng, tài khoản và quyền Microsoft.": {"Check your connection and Microsoft account permissions.", "请检查网络和 Microsoft 账号权限。"},
	"Ngôn ngữ":                 {"Language", "语言"},
	"Không lưu được ngôn ngữ.": {"Could not save language.", "无法保存语言。"},
	"Build":                    {"Build", "构建号"},
	"Hãy chọn tài khoản và xác nhận quyền trong trình duyệt Google.": {"Choose an account and review permissions in your browser.", "请在浏览器中选择账号并确认权限。"},
	"Đang tìm bộ nhớ dùng chung…":                                    {"Finding shared drives…", "正在查找共享云端硬盘…"},
	"Đồng bộ My Drive ":                                              {"Sync My Drive ", "同步我的云端硬盘 "},
	": với thư mục riêng trên máy? Lần đầu tải về các tệp thông thường. Các lần tiếp theo có thể sửa tệp thật trên cả hai phía. Hãy đóng tệp đang sửa và sao lưu trước. Xung đột giữ hai bản.": {": with a dedicated local folder? The first run downloads eligible files. Later runs can modify real files on both sides. Close editors and back up first. Conflicts keep both copies.", ": 与本地专用文件夹？首次同步会下载普通文件，以后可能修改两端的实际文件。请先关闭编辑器并备份。发生冲突时保留两个版本。"},
	"Bản ngoại tuyến · Đồng bộ hai chiều":   {"Offline copy · Two-way sync", "离线副本 · 双向同步"},
	"Tự đồng bộ thư mục ngoại tuyến của ổ ": {"Automatically sync drive ", "自动同步驱动器 "},
	": mỗi 5 phút khi ứng dụng đang chạy? Tệp mới và thay đổi được tải lên Drive và tải về máy. Có thể tốn băng thông. Đóng tệp khi sửa xong.\r\n\r\nChọn Có (Yes) để bật, Không (No) để tắt hoặc Hủy (Cancel) để giữ nguyên.": {": every five minutes while the app is running? New and changed files transfer both ways and use bandwidth. Close files after editing.\r\n\r\nYes enables sync, No disables it, Cancel keeps your setting.", ": 的离线文件夹？应用运行时每五分钟双向同步一次新建和修改的文件，会消耗流量。编辑后请关闭文件。\r\n\r\n选“是”启用，选“否”停用，选“取消”保留原设置。"},
	"Tự đồng bộ hai chiều · ":                 {"Automatic two-way sync · ", "自动双向同步 · "},
	"Đang kiểm tra hàng đợi trước khi thoát…": {"Checking pending uploads before exiting…", "退出前正在检查上传队列…"},
	"Đang kiểm tra phiên đăng nhập…":          {"Checking sign-in…", "正在检查登录状态…"},
	"Đang kết nối lại…":                       {"Reconnecting…", "正在重新连接…"},
	"Đang kiểm tra tệp chờ tải lên…":          {"Checking for pending uploads…", "正在检查待上传文件…"},
	"Mở ổ đĩa":                                {"Open drive", "打开驱动器"},
	"Kết nối lại":                             {"Reconnect", "重新连接"},
	"Mục dùng chung…":                         {"Shared drives…", "共享云端硬盘…"},
	"Mở thư mục ngoại tuyến":                  {"Open offline folder", "打开离线文件夹"},
	"Đồng bộ ngay":                            {"Sync now", "立即同步"},
	"Tự đồng bộ":                              {"Automatic sync", "自动同步"},
	"Ngắt ổ đĩa":                              {"Disconnect drive", "断开驱动器"},
	"Thêm tài khoản":                          {"Add account", "添加账号"},
	"Quyền riêng tư":                          {"Privacy", "隐私政策"},
	"Giới thiệu":                              {"About", "关于"},
	"Thoát ứng dụng":                          {"Quit", "退出应用"},
	"\r\n\r\nThay đổi trên ổ trực tuyến sẽ cập nhật Drive, kể cả thao tác xóa. Nhấn biểu tượng HND để thoát ứng dụng.": {"\r\n\r\nChanges on an online drive also affect cloud storage, including deletions. Click the HND icon to quit.", "\r\n\r\n在线驱动器上的更改（包括删除）会同步到云端硬盘。点击 HND 图标可退出应用。"},
	"HND CloudDrive · Trạng thái":  {"HND CloudDrive · Status", "HND CloudDrive · 状态"},
	"Chưa có thông tin dung lượng": {"Storage unavailable", "暂无存储空间信息"},
	"Đã dùng ":                     {"Used ", "已用 "},
	"Chưa ghi":                     {"Not recorded", "未记录"},
	"+  Thêm tài khoản":            {"+  Add account", "+  添加账号"},
	"Đăng nhập Google":             {"Sign in with Google", "使用 Google 登录"},
	"Kết nối Google Drive":         {"Connect Google Drive", "连接 Google 云端硬盘"},
	"Đăng nhập để mở tài khoản dưới dạng ổ đĩa trên máy.": {"Sign in to use your account as a local drive.", "登录后即可像使用本地磁盘一样访问云端硬盘。"},
	"Quyền Drive cho phép đọc, tạo, sửa và xóa tệp thật.": {"Drive access allows reading, creating, editing and deleting real files.", "授权后可以读取、新建、修改和删除真实文件。"},
	"%d ổ đã kết nối":                        {"Connected drives: %d", "已连接 %d 个驱动器"},
	"Menu ứng dụng · Quyền riêng tư · Thoát": {"App menu · Privacy · Quit", "应用菜单 · 隐私政策 · 退出"},
	"Phiên bản ":                             {"Version ", "版本 "},
	"Tác giả":                                {"Author", "作者"},
	"Ngày build":                             {"Build date", "构建日期"},
	"Giờ build":                              {"Build time", "构建时间"},
	"Đóng":                                   {"Close", "关闭"},
	"Đang đồng bộ ngoại tuyến. Vui lòng chờ hoàn tất.":              {"Offline sync in progress. Please wait.", "正在离线同步，请稍候。"},
	"Chưa thể thoát. Hãy đóng tệp đang mở và chờ tải lên hoàn tất.": {"Cannot quit. Close open files and wait for uploads.", "暂时无法退出。请关闭文件并等待上传完成。"},
	"Đã ngắt": {"Disconnected", "已断开"},
	"Không mở được chính sách quyền riêng tư.": {"Cannot open the privacy policy.", "无法打开隐私政策。"},
	"Chưa kết nối được. Hãy kiểm tra mạng và quyền Drive. Nếu Google chặn ứng dụng, hãy dừng và kiểm tra bản phát hành.": {"Check your connection and Drive permissions. If Google blocks access, stop and check the release.", "请检查网络和云端硬盘权限。如果 Google 阻止访问，请停止操作并检查版本。"},
	"Đăng nhập thành công. Đã lưu phiên trên máy này.":                                                                   {"Signed in. Session saved on this computer.", "登录成功，登录状态已保存在本机。"},
	"Không đọc được hồ sơ đã lưu. Dữ liệu vẫn được giữ nguyên.":                                                          {"Cannot read saved profiles. Your data is unchanged.", "无法读取已保存的账号。数据未更改。"},
	"Chọn Đăng nhập Google để mở trình duyệt. Bạn sẽ chọn tài khoản và cấp quyền đọc, sửa, tạo, xóa tệp trên Drive.":     {"Sign in with Google to choose an account and authorize reading, editing, creating and deleting Drive files.", "请使用 Google 登录，选择账号并授权读取、修改、新建和删除云端文件。"},
	"Bản tự biên dịch. Chọn Đăng nhập Google và mở tệp JSON OAuth Desktop của bạn.":                                      {"Custom build. Sign in and select your Desktop OAuth JSON file.", "自编译版本。请登录并选择桌面 OAuth JSON 文件。"},
	"Lỗi gắn ổ. Kiểm tra WinFsp.":                                         {"Mount failed. Check WinFsp.", "挂载失败，请检查 WinFsp。"},
	"Ổ đang bận hoặc có tệp chờ tải lên. Hãy thử lại sau.":                {"Drive busy or uploads pending. Try later.", "驱动器忙或有待上传文件，请稍后重试。"},
	"Đang kết nối…":                                                       {"Connecting…", "正在连接…"},
	"Thiếu dung lượng đệm":                                                {"Insufficient cache space", "缓存空间不足"},
	"Có lỗi tải lên. Giữ ổ kết nối.":                                      {"Upload error. Keep the drive connected.", "上传失败，请保持连接。"},
	"Đang tải lên %d tệp":                                                 {"Files uploading: %d", "正在上传 %d 个文件"},
	"Đã gắn ổ · Không có tệp chờ tải lên":                                 {"Mounted · No pending uploads", "已挂载 · 无待上传文件"},
	"Chưa mở được ổ đĩa.":                                                 {"Cannot open the drive.", "无法打开驱动器。"},
	"Chọn Kết nối lại để gắn ổ.":                                          {"Select Reconnect to mount the drive.", "请选择“重新连接”以挂载驱动器。"},
	"Đang đồng bộ ngoại tuyến…":                                           {"Syncing offline files…", "正在同步离线文件…"},
	"Đã đồng bộ ngoại tuyến. Xem các tệp .conflict nếu hai bên cùng sửa.": {"Offline sync complete. Check .conflict files if both sides changed.", "离线同步完成。如果两端都有修改，请检查 .conflict 文件。"},
	"Hãy đóng tệp đang sửa và đồng bộ lại.":                               {"Close the file being edited and sync again.", "请关闭正在编辑的文件并重新同步。"},
	"Tệp đang mở hoặc vừa sửa. Sẽ kiểm tra lại sau một phút.":             {"File open or recently saved. Retrying in one minute.", "文件正在使用或刚刚保存，一分钟后重试。"},
	"Chưa xác minh được tài khoản. Kiểm tra mạng và phiên đăng nhập.":     {"Cannot verify account. Check network and sign-in.", "无法验证账号，请检查网络和登录状态。"},
	"Đã dừng vì tất cả tệp cũ đều thay đổi. Sao lưu và đối chiếu hai bên trước khi tiếp tục.": {"Stopped because all existing files changed. Back up and compare both sides before continuing.", "所有原有文件均已更改，已停止同步。继续之前请备份并比较两端文件。"},
	"Đã chặn xóa hoặc đổi tên ngoại tuyến. Khôi phục đường dẫn bị thiếu trước khi thử lại.":   {"Offline deletion or rename blocked. Restore the missing path before retrying.", "已阻止离线删除或重命名。请先恢复缺失的路径再重试。"},
	"Thiếu chỗ trống cho bản ngoại tuyến.":                                                    {"Not enough disk space for offline files.", "本地空间不足，无法存储离线文件。"},
	"Đã dừng vì đường dẫn trùng, không an toàn hoặc bản đầu còn dở.":                          {"Stopped due to duplicate or unsafe paths, or an incomplete first copy.", "路径重复、不安全或首次复制未完成，已停止同步。"},
	"Đồng bộ chưa xong. Kiểm tra mạng, dung lượng, tệp bị xóa và bản sao trước khi thử lại.":  {"Sync incomplete. Check network, space, deleted files and backups before retrying.", "同步未完成。重试前请检查网络、空间、已删除文件和备份。"},
	"Đang đồng bộ ngoại tuyến… Hãy chờ trước khi sửa tệp hoặc thoát.":                         {"Syncing offline files… Wait before editing or quitting.", "正在同步离线文件，请等待完成后再编辑或退出。"},
	"Không mở được vùng ngoại tuyến.":                                                         {"Cannot open offline storage.", "无法打开离线存储。"},
	"Hãy hoàn tất Đồng bộ ngoại tuyến trước khi bật tự động.":                                 {"Complete the first sync before enabling automatic sync.", "请先完成首次同步再启用自动同步。"},
	"Không lưu được tùy chọn tự đồng bộ.":                                                     {"Cannot save automatic sync settings.", "无法保存自动同步设置。"},
	"Đã tắt tự đồng bộ cho ổ ":                                                                {"Automatic sync disabled for drive ", "已关闭自动同步，驱动器 "},
	"Đã bật tự đồng bộ mỗi 5 phút cho ổ ":                                                     {"Five-minute automatic sync enabled for drive ", "已启用每五分钟自动同步，驱动器 "},
	": khi ứng dụng đang chạy.":                                                               {": while the app is running.", ":（应用运行期间）。"},
	"Hãy đồng bộ ngoại tuyến trước.":                                                          {"Sync offline files first.", "请先同步离线文件。"},
	"Đã tạm dừng tự đồng bộ. Kiểm tra bản ngoại tuyến và bật lại.":                            {"Automatic sync paused. Check offline files and re-enable it.", "自动同步已暂停。请检查离线文件后重新启用。"},
	"Chờ tài khoản khác đồng bộ ngoại tuyến xong.":                                            {"Wait for the other account to finish syncing.", "请等待其他账号完成同步。"},
	"Kết nối ổ trước khi đồng bộ.":                                                            {"Connect the drive before syncing.", "同步前请连接驱动器。"},
	"Chờ ổ trực tuyến tải lên xong.":                                                          {"Wait for uploads to finish.", "请等待上传完成。"},
	"Ổ ": {"Drive ", "驱动器 "},
	": đang bận. Đóng ứng dụng đang dùng ổ rồi kết nối lại.": {": is busy. Close apps using it and reconnect.", ": 正忙。请关闭正在使用它的应用并重新连接。"},
	"Cần đăng nhập lại đúng tài khoản.":                      {"Sign in again with the same account.", "请使用原账号重新登录。"},
	"Chưa xác minh được tài khoản. Kiểm tra kết nối mạng.":   {"Account verification failed. Check the network.", "账号验证失败，请检查网络。"},
	"Không khởi động được ổ. Kiểm tra WinFsp và bộ cài.":     {"Cannot mount. Check WinFsp and the installation.", "挂载失败。请检查 WinFsp 和安装文件。"},
	"Đang gắn ổ %s: …":                            {"Mounting %s: …", "正在挂载 %s: …"},
	"Không kiểm tra được phiên. Thử kết nối lại.": {"Cannot verify session. Try reconnecting.", "无法验证登录状态，请重新连接。"},
	"Được chia sẻ với tôi":                        {"Shared with me", "与我共享"},
	"Không tải được danh sách bộ nhớ dùng chung.": {"Cannot load shared drives.", "无法加载共享云端硬盘。"},
	"Đã có ổ ":                               {"Already mounted as ", "已挂载到 "},
	": cho mục này.":                         {": for this item.", ":。"},
	"Không xác minh được tài khoản.":         {"Cannot verify account.", "无法验证账号。"},
	"Không khởi động được ổ dùng chung.":     {"Cannot mount shared drive.", "无法挂载共享云端硬盘。"},
	"Đang gắn %s: chỉ đọc cho tài khoản %s:": {"Mounting %s: read-only for account %s:", "正在挂载只读驱动器 %s:，所属账号 %s:"},
	"Không còn ký tự ổ trống.":               {"No drive letters available.", "没有可用的驱动器号。"},
	"Ổ dùng chung đã dừng.":                  {"Shared drive stopped.", "共享云端硬盘已停止。"},
	"Chỉ đọc":                                {"Read-only", "只读"},
	"Chưa mở được ổ dùng chung.":             {"Cannot open shared drive.", "无法打开共享云端硬盘。"},
	"Ổ đang bận.":                            {"Drive is busy.", "驱动器正忙。"},
	"Hãy chọn ổ My Drive của tài khoản.":     {"Select the account’s My Drive.", "请选择账号的“我的云端硬盘”。"},
}

func (f *fullWindow) tr(s string) string {
	if f.lang == 0 || s == "" {
		return s
	}
	if x, ok := translations[s]; ok {
		return x[f.lang-1]
	}
	return s
}
func (f *fullWindow) localStatus(s string) string {
	if f.lang == 0 {
		return s
	}
	if rest, ok := strings.CutPrefix(s, "Đã dùng "); ok {
		return f.tr("Đã dùng ") + strings.ReplaceAll(rest, ",", ".")
	}
	if f.tr(s) != s {
		return f.tr(s)
	}
	for _, pattern := range []string{"OneDrive sẽ tự thử lại lúc %s.", "Đang tải lên %d tệp", "Đang gắn ổ %s: …", "Đang gắn %s: chỉ đọc cho tài khoản %s:"} {
		marker := "%s"
		if strings.Contains(pattern, "%d") {
			marker = "%d"
		}
		vi := strings.Split(pattern, marker)
		en := strings.Split(f.tr(pattern), marker)
		if !strings.HasPrefix(s, vi[0]) || !strings.HasSuffix(s, vi[len(vi)-1]) {
			continue
		}
		rest := strings.TrimSuffix(strings.TrimPrefix(s, vi[0]), vi[len(vi)-1])
		if len(vi) == 2 {
			return en[0] + rest + en[1]
		}
		if a, b, ok := strings.Cut(rest, vi[1]); ok {
			return en[0] + a + en[1] + b + en[2]
		}
	}
	for _, pre := range []string{"Đã tắt tự đồng bộ cho ổ ", "Đã bật tự đồng bộ mỗi 5 phút cho ổ ", "Đã có ổ ", "Ổ "} {
		if rest, ok := strings.CutPrefix(s, pre); ok && len(rest) > 0 {
			return f.tr(pre) + rest[:1] + f.tr(rest[1:])
		}
	}
	return s
}

// Draw flags directly because older Windows fonts show regional letters.
func (g panelCanvas) flag(x, y, index int) {
	const red = 0xe0202a
	g.box(x, y, 18, 12, 1, red, red)
	if index == 1 {
		for i := 1; i < 12; i += 2 {
			g.box(x, y+i, 18, 1, 0, white, white)
		}
		g.box(x, y, 9, 7, 0, 0x254490, 0x254490)
		for i := 0; i < 3; i++ {
			for j := 0; j < 2; j++ {
				g.box(x+1+i*3, y+1+j*3, 1, 1, 0, white, white)
			}
		}
		return
	}
	star := func(cx, cy, r float64) {
		var pts [10]trayPoint
		for i := range pts {
			a := float64(i) * math.Pi / 5
			rad := r
			if i%2 != 0 {
				rad *= .414
			}
			pts[i] = trayPoint{int32(math.Round(2 * (float64(x) + cx + rad*math.Sin(a)))), int32(math.Round(2 * (float64(y) + cy - rad*math.Cos(a))))}
		}
		brush, _, _ := panelGDI.NewProc("CreateSolidBrush").Call(panelColor(0xffe234))
		pen, _, _ := panelGDI.NewProc("GetStockObject").Call(8)
		sel := panelGDI.NewProc("SelectObject")
		old, _, _ := sel.Call(uintptr(g), brush)
		op, _, _ := sel.Call(uintptr(g), pen)
		panelGDI.NewProc("Polygon").Call(uintptr(g), uintptr(unsafe.Pointer(&pts[0])), 10)
		sel.Call(uintptr(g), op)
		sel.Call(uintptr(g), old)
		panelGDI.NewProc("DeleteObject").Call(brush)
	}
	if index == 0 {
		star(9, 6, 5)
	} else {
		star(3.5, 3.5, 3)
		star(7, 1, 1)
		star(9, 3, 1)
		star(9, 5, 1)
		star(7, 7, 1)
	}
}
