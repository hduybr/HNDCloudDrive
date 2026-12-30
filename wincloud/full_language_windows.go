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

var languages = [5]string{"Việt Nam", "English", "简体中文", "日本語", "한국어"}
var languageNames = [5][5]string{
	{"Tiếng Việt", "Tiếng Anh", "Tiếng Trung giản thể", "Tiếng Nhật", "Tiếng Hàn"},
	{"Vietnamese", "English", "Simplified Chinese", "Japanese", "Korean"},
	{"越南语", "英语", "简体中文", "日语", "韩语"},
	{"ベトナム語", "英語", "簡体字中国語", "日本語", "韓国語"},
	{"베트남어", "영어", "중국어 간체", "일본어", "한국어"},
}
var tags = [5]string{"vi-VN", "en-US", "zh-CN", "ja-JP", "ko-KR"}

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
	for i, name := range languageNames[f.lang] {
		m.entries = append(m.entries, panelItem{name, "", languageID + 1 + i})
	}
	f.menu = m
	f.hover = 0
	f.focus = menuID + f.lang
}

// Only translate application strings. Never pass user file names, email
// addresses, or shared drive names through the dictionary.
var translations = map[string][4]string{
	"Đã lưu bản sửa riêng trên đám mây (HND offline).": {"Edits saved as separate cloud copies (HND offline).", "更改已另存至云端 (HND offline)。", "編集をクラウドに別名保存しました (HND offline)。", "클라우드에 편집본을 별도로 저장했습니다 (HND offline)."},
	"Còn bản sửa trên máy. Sẽ thử lại sau.":            {"Local changes are pending. Will retry.", "本地更改待处理。稍后重试。", "未送信の編集があります。再試行します。", "로컬 변경 사항이 남아 있습니다. 다시 시도합니다."},
	"Mở bản trên máy":                                  {"Open local copies", "打开本地副本", "ローカルコピーを開く", "로컬 복사본 열기"},
	"Ngoại tuyến · Chỉ đọc":                            {"Offline · Read-only", "离线 · 只读", "オフライン · 読み取り専用", "오프라인 · 읽기 전용"},
	"Ngoại tuyến · Bản trên máy":                       {"Offline · Local files", "离线 · 本地文件", "オフライン · ローカル", "오프라인 · 로컬 파일"},
	"Kiểm tra cập nhật":                                {"Check for updates", "检查更新", "更新を確認", "업데이트 확인"},
	"Bản mới":                                          {"New version", "新版本", "新しいバージョン", "새 버전"},
	"Đã có bản mới":                                    {"Update available", "有可用更新", "更新があります", "업데이트 있음"},
	"Đã có bản mới. Nhấn để xem.":                      {"An update is available. Click to review.", "有可用更新。点击查看。", "更新があります。クリックして確認してください。", "업데이트가 있습니다. 클릭하여 확인하세요."},
	"Cập nhật ngay":                                    {"Update now", "立即更新", "今すぐ更新", "지금 업데이트"},
	"Để sau":                                           {"Later", "稍后", "後で", "나중에"},
	"Đang tải và kiểm tra SHA-256…":                    {"Downloading and checking SHA-256…", "正在下载并验证 SHA-256…", "ダウンロードと SHA-256 の確認中…", "다운로드 및 SHA-256 확인 중…"},
	"Đang kiểm tra cập nhật…":                          {"Checking for updates…", "正在检查更新…", "更新を確認中…", "업데이트 확인 중…"},
	"Chưa kiểm tra được bản mới.":                      {"Could not check for updates.", "无法检查更新。", "更新を確認できません。", "업데이트를 확인할 수 없습니다."},
	"Đang dùng bản mới nhất.":                          {"You're up to date.", "已是最新版本。", "最新バージョンです。", "최신 버전입니다."},
	"Lỗi tải hoặc xác minh bộ cài.":                    {"Download or verification failed.", "下载或验证失败。", "ダウンロードまたは検証に失敗しました。", "다운로드 또는 확인에 실패했습니다."},
	"Đang bận. Hãy thử cập nhật lại.":                  {"Busy. Try updating again later.", "正忙。请稍后重试。", "処理中です。後でお試しください。", "작업 중입니다. 나중에 다시 시도하세요."},
	"Không mở được bộ cài. Hãy mở lại HND CloudDrive.": {"Setup could not start. Reopen HND CloudDrive.", "无法启动安装程序。请重新打开 HND CloudDrive。", "セットアップを開始できません。HND CloudDrive を再起動してください。", "설치 프로그램을 시작하지 못했습니다. HND CloudDrive를 다시 여세요."},
	"Đồng bộ ổ ":                                       {"Sync drive ", "同步驱动器 ", "ドライブを同期 ", "드라이브 동기화 "},
	"Đã gắn ổ":                                         {"Connected", "已连接", "接続済み", "연결됨"},
	"Tài khoản Dropbox này đã kết nối.":                {"This Dropbox account is already connected.", "此 Dropbox 账号已连接。", "このDropboxアカウントは接続済みです。", "이미 연결된 Dropbox 계정입니다."},
	"Không thể kết nối Dropbox. Kiểm tra mạng và quyền truy cập.":               {"Check your connection and Dropbox permissions.", "请检查网络和 Dropbox 权限。", "接続とDropboxの権限を確認してください。", "연결과 Dropbox 권한을 확인하세요."},
	"Hãy đăng nhập Dropbox và kiểm tra quyền của rclone.":                       {"Sign in to Dropbox and review rclone permissions.", "请登录 Dropbox 并检查 rclone 权限。", "Dropboxにログインしてrcloneの権限を確認してください。", "Dropbox에 로그인하고 rclone 권한을 확인하세요."},
	"Chọn Google Drive, OneDrive hoặc Dropbox để đăng nhập.":                    {"Select Google Drive, OneDrive or Dropbox to sign in.", "请选择 Google Drive、OneDrive 或 Dropbox 登录。", "Google Drive、OneDrive、Dropboxから選択してください。", "Google Drive, OneDrive 또는 Dropbox를 선택하세요."},
	"Hãy đăng nhập Microsoft và cấp quyền cho rclone.":                          {"Sign in to Microsoft and review rclone permissions.", "请登录 Microsoft 并查看 rclone 权限。", "Microsoftにサインインしてrcloneの権限を確認してください。", "Microsoft에 로그인하고 rclone 권한을 확인하세요."},
	"OneDrive sẽ tự thử lại lúc %s.":                                            {"OneDrive will retry at %s.", "OneDrive 将于 %s 自动重试。", "OneDriveは%sに再試行します。", "OneDrive가 %s에 다시 시도합니다."},
	"OneDrive đang chờ Microsoft. Ứng dụng sẽ tự thử lại.":                      {"Waiting for Microsoft. OneDrive will retry automatically.", "正在等待微软响应。OneDrive 将自动重试。", "Microsoftの応答待ちです。自動で再試行します。", "Microsoft 응답을 기다리는 중입니다. 자동으로 다시 시도합니다."},
	"Microsoft đang giới hạn yêu cầu. Hãy thử thêm OneDrive sau.":               {"Microsoft is limiting requests. Try adding OneDrive later.", "微软正在限制请求。请稍后再尝试添加 OneDrive。", "Microsoftの要求制限中です。後でOneDriveを追加してください。", "Microsoft에서 요청을 제한했습니다. 나중에 OneDrive를 추가하세요."},
	"Không kết nối được OneDrive. Kiểm tra mạng, tài khoản và quyền Microsoft.": {"Check your connection and Microsoft account permissions.", "请检查网络和 Microsoft 账号权限。", "接続とMicrosoftアカウントの権限を確認してください。", "연결과 Microsoft 계정 권한을 확인하세요."},
	"Ngôn ngữ":                 {"Language", "语言", "言語", "언어"},
	"Không lưu được ngôn ngữ.": {"Could not save language.", "无法保存语言。", "言語を保存できません。", "언어를 저장할 수 없습니다."},
	"Build":                    {"Build", "构建号", "ビルド", "빌드"},
	"Hãy chọn tài khoản và xác nhận quyền trong trình duyệt Google.": {"Choose an account and review permissions in your browser.", "请在浏览器中选择账号并确认权限。", "ブラウザーでアカウントを選び、権限を確認してください。", "브라우저에서 계정을 선택하고 권한을 확인하세요."},
	"Đang tìm bộ nhớ dùng chung…":                                    {"Finding shared drives…", "正在查找共享云端硬盘…", "共有ドライブを検索中…", "공유 드라이브 검색 중…"},
	"Đồng bộ My Drive ":                                              {"Sync My Drive ", "同步我的云端硬盘 ", "マイドライブを同期 ", "내 드라이브 동기화 "},
	": với thư mục riêng trên máy? Lần đầu tải về các tệp thông thường. Các lần tiếp theo có thể sửa tệp thật trên cả hai phía. Hãy đóng tệp đang sửa và sao lưu trước. Xung đột giữ hai bản.": {": with a dedicated local folder? The first run downloads eligible files. Later runs can modify real files on both sides. Close editors and back up first. Conflicts keep both copies.", ": 与本地专用文件夹？首次同步会下载普通文件，以后可能修改两端的实际文件。请先关闭编辑器并备份。发生冲突时保留两个版本。", ": を専用のローカルフォルダーと同期しますか？初回は対象ファイルをダウンロードします。次回から両方のファイルが変更されることがあります。編集中のファイルを閉じ、先にバックアップしてください。競合時は両方を保持します。", ": 드라이브를 전용 로컬 폴더와 동기화할까요? 처음에는 대상 파일을 다운로드합니다. 이후 양쪽의 실제 파일이 변경될 수 있습니다. 편집 중인 파일을 닫고 먼저 백업하세요. 충돌 시 두 버전 모두 보관합니다."},
	"Bản ngoại tuyến · Đồng bộ hai chiều":   {"Offline copy · Two-way sync", "离线副本 · 双向同步", "オフラインコピー · 双方向同期", "오프라인 복사본 · 양방향 동기화"},
	"Tự đồng bộ thư mục ngoại tuyến của ổ ": {"Automatically sync drive ", "自动同步驱动器 ", "ドライブを自動同期 ", "드라이브 자동 동기화 "},
	": mỗi 5 phút khi ứng dụng đang chạy? Tệp mới và thay đổi được tải lên Drive và tải về máy. Có thể tốn băng thông. Đóng tệp khi sửa xong.\r\n\r\nChọn Có (Yes) để bật, Không (No) để tắt hoặc Hủy (Cancel) để giữ nguyên.": {": every five minutes while the app is running? New and changed files transfer both ways and use bandwidth. Close files after editing.\r\n\r\nYes enables sync, No disables it, Cancel keeps your setting.", ": 的离线文件夹？应用运行时每五分钟双向同步一次新建和修改的文件，会消耗流量。编辑后请关闭文件。\r\n\r\n选“是”启用，选“否”停用，选“取消”保留原设置。", ": をアプリ実行中に5分ごとに同期しますか？新規・変更ファイルを双方向に転送するため通信量が増えます。編集後はファイルを閉じてください。\r\n\r\n「はい」で有効、「いいえ」で無効、「キャンセル」で設定を維持します。", ": 드라이브를 앱 실행 중 5분마다 동기화할까요? 새 파일과 변경된 파일을 양방향으로 전송하므로 데이터가 사용됩니다. 편집 후 파일을 닫으세요.\r\n\r\n예를 누르면 켜고 아니요를 누르면 끕니다. 취소하면 기존 설정을 유지합니다."},
	"Tự đồng bộ hai chiều · ":                 {"Automatic two-way sync · ", "自动双向同步 · ", "自動双方向同期 · ", "자동 양방향 동기화 · "},
	"Đang kiểm tra hàng đợi trước khi thoát…": {"Checking pending uploads before exiting…", "退出前正在检查上传队列…", "終了前にアップロードを確認中…", "종료 전 업로드 확인 중…"},
	"Đang kiểm tra phiên đăng nhập…":          {"Checking sign-in…", "正在检查登录状态…", "サインインを確認中…", "로그인 확인 중…"},
	"Đang kết nối lại…":                       {"Reconnecting…", "正在重新连接…", "再接続中…", "다시 연결 중…"},
	"Đang kiểm tra tệp chờ tải lên…":          {"Checking for pending uploads…", "正在检查待上传文件…", "アップロード待ちを確認中…", "대기 중인 업로드 확인 중…"},
	"Mở ổ đĩa":                                {"Open drive", "打开驱动器", "ドライブを開く", "드라이브 열기"},
	"Google từ chối cấu hình OAuth của ứng dụng. Chủ dự án cần kiểm tra mã ứng dụng.": {"Google rejected the app configuration. The project owner should check the OAuth client.", "Google 拒绝了应用配置。项目所有者应检查 OAuth 客户端。", "Google がアプリの設定を拒否しました。プロジェクト所有者は OAuth クライアントを確認してください。", "Google에서 앱 구성을 거부했습니다. 프로젝트 소유자가 OAuth 클라이언트를 확인해야 합니다."},
	"Đăng nhập lại Google…":                                                         {"Sign in to Google again…", "重新登录 Google…", "Google に再ログイン…", "Google에 다시 로그인…"},
	"Không có yêu cầu đăng nhập lại cho ổ này.":                                     {"This drive does not need sign-in.", "此驱动器无需重新登录。", "このドライブは再ログイン不要です。", "이 드라이브는 다시 로그인할 필요가 없습니다."},
	"Sai tài khoản Google. Ổ và dữ liệu cũ được giữ nguyên.":                        {"Wrong Google account. Your drive and data are unchanged.", "Google 账号不匹配。驱动器和数据未更改。", "Google アカウントが違います。ドライブとデータは変更されていません。", "다른 Google 계정입니다. 드라이브와 데이터는 변경되지 않았습니다."},
	"Chưa đăng nhập lại. Ổ và dữ liệu cũ được giữ nguyên.":                          {"Sign-in was not completed. Your drive and data are unchanged.", "未完成登录。驱动器和数据未更改。", "ログインは完了していません。ドライブとデータは変更されていません。", "로그인을 완료하지 않았습니다. 드라이브와 데이터는 변경되지 않았습니다."},
	"Đã đăng nhập lại đúng tài khoản Google.":                                       {"Signed back in to the original Google account.", "已重新登录原 Google 账号。", "元の Google アカウントに再ログインしました。", "원래 Google 계정으로 다시 로그인했습니다."},
	"Đã đăng nhập lại · Chờ phục hồi ổ cũ":                                          {"Signed in again · Old mount needs recovery", "已重新登录 · 旧挂载需恢复", "再ログイン済み · 旧マウントを復旧待ち", "다시 로그인됨 · 기존 드라이브 복구 대기"},
	"Đóng tệp, ngắt ổ dùng chung rồi mở lại từ ổ Google chính sau khi kết nối lại.": {"Close files, disconnect this shared drive and reopen it from the reconnected primary Google drive.", "关闭文件，断开此共享驱动器，然后从重新连接的主 Google 驱动器打开。", "ファイルを閉じて共有ドライブを切断し、再接続した Google ドライブから開き直してください。", "파일을 닫고 공유 드라이브를 분리한 뒤 다시 연결된 기본 Google 드라이브에서 여세요."},
	"Hướng dẫn khôi phục ổ…":                                                        {"Drive recovery guidance…", "驱动器恢复说明…", "ドライブ復旧の手順…", "드라이브 복구 안내…"},
	"Kiểm tra lại cấu hình Google":                                                  {"Recheck Google configuration", "重新检查 Google 配置", "Google の設定を再確認", "Google 구성 다시 확인"},
	"Đóng tệp đang mở và sao lưu riêng các chỉnh sửa còn chờ. Mở bản trên máy để kiểm tra tệp đã lưu; thư mục này có thể không chứa hết tệp chờ tải. Không xóa bộ đệm hoặc ép tắt tiến trình. Nếu hàng đợi vẫn kẹt, hãy yêu cầu hỗ trợ khôi phục.": {"Close open files and independently back up pending edits. Open the local copy to inspect saved files; it may not contain every pending upload. Do not clear the cache or force-stop the process. Request recovery help if the queue remains stuck.", "关闭文件并单独备份待处理的编辑。本地副本可能不含所有待上传文件。不要清空缓存或强制终止进程。若队列仍卡住，请寻求恢复支持。", "開いたファイルを閉じ、保留中の変更を別にバックアップしてください。ローカルのコピーはすべてのアップロード待ちファイルを含むとは限りません。キャッシュ削除や強制終了はせず、解決しない場合は復旧サポートへ。", "파일을 닫고 보류 중인 편집 내용을 별도로 백업하세요. 로컬 사본에 업로드 대기 파일이 모두 있지는 않을 수 있습니다. 캐시를 삭제하거나 강제 종료하지 마세요. 대기열이 풀리지 않으면 복구 지원을 요청하세요."},
	"Kết nối lại":            {"Reconnect", "重新连接", "再接続", "다시 연결"},
	"Mục dùng chung…":        {"Shared drives…", "共享云端硬盘…", "共有ドライブ…", "공유 드라이브…"},
	"Mở thư mục ngoại tuyến": {"Open offline folder", "打开离线文件夹", "オフラインフォルダーを開く", "오프라인 폴더 열기"},
	"Đồng bộ ngay":           {"Sync now", "立即同步", "今すぐ同期", "지금 동기화"},
	"Tự đồng bộ":             {"Automatic sync", "自动同步", "自動同期", "자동 동기화"},
	"Ngắt ổ đĩa":             {"Disconnect drive", "断开驱动器", "ドライブを切断", "드라이브 연결 해제"},
	"Thêm tài khoản":         {"Add account", "添加账号", "アカウント追加", "계정 추가"},
	"Quyền riêng tư":         {"Privacy", "隐私政策", "プライバシー", "개인정보 보호"},
	"Giới thiệu":             {"About", "关于", "このアプリについて", "앱 정보"},
	"Thoát ứng dụng":         {"Quit", "退出应用", "終了", "종료"},
	"\r\n\r\nThay đổi trên ổ trực tuyến sẽ cập nhật Drive, kể cả thao tác xóa. Nhấn biểu tượng HND để thoát ứng dụng.": {"\r\n\r\nChanges on an online drive also affect cloud storage, including deletions. Click the HND icon to quit.", "\r\n\r\n在线驱动器上的更改（包括删除）会同步到云端硬盘。点击 HND 图标可退出应用。", "\r\n\r\n削除を含む変更はクラウドにも反映されます。終了するにはHNDアイコンをクリックしてください。", "\r\n\r\n삭제를 포함한 변경 사항은 클라우드에도 적용됩니다. 종료하려면 HND 아이콘을 클릭하세요."},
	"HND CloudDrive · Trạng thái":  {"HND CloudDrive · Status", "HND CloudDrive · 状态", "HND CloudDrive · 状態", "HND CloudDrive · 상태"},
	"Chưa có thông tin dung lượng": {"Storage unavailable", "暂无存储空间信息", "容量情報なし", "용량 정보 없음"},
	"Đã dùng ":                     {"Used ", "已用 ", "使用量 ", "사용량 "},
	"Chưa ghi":                     {"Not recorded", "未记录", "記録なし", "기록 없음"},
	"+  Thêm tài khoản":            {"+  Add account", "+  添加账号", "+  アカウント追加", "+  계정 추가"},
	"Đăng nhập Google":             {"Sign in with Google", "使用 Google 登录", "Googleでログイン", "Google로 로그인"},
	"Kết nối Google Drive":         {"Connect Google Drive", "连接 Google 云端硬盘", "Google Driveに接続", "Google Drive 연결"},
	"Đăng nhập để mở tài khoản dưới dạng ổ đĩa trên máy.": {"Sign in to use your account as a local drive.", "登录后即可像使用本地磁盘一样访问云端硬盘。", "ログインするとローカルドライブとして使えます。", "로그인하면 로컬 드라이브처럼 사용할 수 있습니다."},
	"Quyền Drive cho phép đọc, tạo, sửa và xóa tệp thật.": {"Drive access allows reading, creating, editing and deleting real files.", "授权后可以读取、新建、修改和删除真实文件。", "権限を許可すると実際のファイルの読み取り、作成、編集、削除が可能になります。", "권한을 허용하면 실제 파일을 읽고 만들고 편집하고 삭제할 수 있습니다."},
	"%d ổ đã kết nối":                        {"Connected drives: %d", "已连接 %d 个驱动器", "接続済みドライブ数 %d", "연결된 드라이브 %d개"},
	"Menu ứng dụng · Quyền riêng tư · Thoát": {"App menu · Privacy · Quit", "应用菜单 · 隐私政策 · 退出", "メニュー · プライバシー · 終了", "메뉴 · 개인정보 보호 · 종료"},
	"Phiên bản ":                             {"Version ", "版本 ", "バージョン ", "버전 "},
	"Tác giả":                                {"Author", "作者", "開発者", "개발자"},
	"Ngày build":                             {"Build date", "构建日期", "ビルド日", "빌드 날짜"},
	"Giờ build":                              {"Build time", "构建时间", "ビルド時刻", "빌드 시간"},
	"Đóng":                                   {"Close", "关闭", "閉じる", "닫기"},
	"Đang đồng bộ ngoại tuyến. Vui lòng chờ hoàn tất.":              {"Offline sync in progress. Please wait.", "正在离线同步，请稍候。", "オフライン同期中です。お待ちください。", "오프라인 동기화 중입니다. 잠시 기다려 주세요."},
	"Chưa thể thoát. Hãy đóng tệp đang mở và chờ tải lên hoàn tất.": {"Cannot quit. Close open files and wait for uploads.", "暂时无法退出。请关闭文件并等待上传完成。", "終了できません。ファイルを閉じてアップロード完了までお待ちください。", "종료할 수 없습니다. 파일을 닫고 업로드가 끝날 때까지 기다리세요."},
	"Đã ngắt": {"Disconnected", "已断开", "切断済み", "연결 해제됨"},
	"Không mở được chính sách quyền riêng tư.": {"Cannot open the privacy policy.", "无法打开隐私政策。", "プライバシーポリシーを開けません。", "개인정보 처리방침을 열 수 없습니다."},
	"Chưa kết nối được. Hãy kiểm tra mạng và quyền Drive. Nếu Google chặn ứng dụng, hãy dừng và kiểm tra bản phát hành.": {"Check your connection and Drive permissions. If Google blocks access, stop and check the release.", "请检查网络和云端硬盘权限。如果 Google 阻止访问，请停止操作并检查版本。", "接続とDriveの権限を確認してください。Googleがアクセスを拒否した場合は中止し、リリース情報を確認してください。", "연결과 Drive 권한을 확인하세요. Google이 차단하면 중단하고 릴리스 정보를 확인하세요."},
	"Đăng nhập thành công. Đã lưu phiên trên máy này.":                                                                   {"Signed in. Session saved on this computer.", "登录成功，登录状态已保存在本机。", "サインインしました。このPCにセッションを保存しました。", "로그인했습니다. 이 PC에 세션을 저장했습니다."},
	"Không đọc được hồ sơ đã lưu. Dữ liệu vẫn được giữ nguyên.":                                                          {"Cannot read saved profiles. Your data is unchanged.", "无法读取已保存的账号。数据未更改。", "保存済みの設定を読み込めません。データは変更されていません。", "저장된 설정을 읽을 수 없습니다. 데이터는 변경되지 않았습니다."},
	"Chọn Đăng nhập Google để mở trình duyệt. Bạn sẽ chọn tài khoản và cấp quyền đọc, sửa, tạo, xóa tệp trên Drive.":     {"Sign in with Google to choose an account and authorize reading, editing, creating and deleting Drive files.", "请使用 Google 登录，选择账号并授权读取、修改、新建和删除云端文件。", "Googleでログインし、アカウントを選んでファイルの読み取り、編集、作成、削除を許可してください。", "Google에 로그인하고 계정을 선택한 후 파일 읽기, 편집, 생성 및 삭제를 허용하세요."},
	"Bản tự biên dịch. Chọn Đăng nhập Google và mở tệp JSON OAuth Desktop của bạn.":                                      {"Custom build. Sign in and select your Desktop OAuth JSON file.", "自编译版本。请登录并选择桌面 OAuth JSON 文件。", "カスタム版です。ログインしてデスクトップ用OAuth JSONを選んでください。", "사용자 지정 빌드입니다. 로그인하고 데스크톱 OAuth JSON 파일을 선택하세요."},
	"Lỗi gắn ổ. Kiểm tra WinFsp.":                                         {"Mount failed. Check WinFsp.", "挂载失败，请检查 WinFsp。", "接続できません。WinFspを確認してください。", "연결 실패. WinFsp를 확인하세요."},
	"Ổ đang bận hoặc có tệp chờ tải lên. Hãy thử lại sau.":                {"Drive busy or uploads pending. Try later.", "驱动器忙或有待上传文件，请稍后重试。", "使用中またはアップロード待ちです。後で再試行してください。", "사용 중이거나 업로드 대기 중입니다. 나중에 다시 시도하세요."},
	"Đang kết nối…":                                                       {"Connecting…", "正在连接…", "接続中…", "연결 중…"},
	"Thiếu dung lượng đệm":                                                {"Insufficient cache space", "缓存空间不足", "キャッシュ容量不足", "캐시 공간 부족"},
	"Có lỗi tải lên. Giữ ổ kết nối.":                                      {"Upload error. Keep the drive connected.", "上传失败，请保持连接。", "アップロードエラー。接続を維持してください。", "업로드 오류. 연결을 유지하세요."},
	"Đang tải lên %d tệp":                                                 {"Files uploading: %d", "正在上传 %d 个文件", "%d 件をアップロード中", "%d 개 파일 업로드 중"},
	"Đã gắn ổ · Không có tệp chờ tải lên":                                 {"Mounted · No pending uploads", "已挂载 · 无待上传文件", "接続済み · アップロード待ちなし", "연결됨 · 대기 중인 업로드 없음"},
	"Chưa mở được ổ đĩa.":                                                 {"Cannot open the drive.", "无法打开驱动器。", "ドライブを開けません。", "드라이브를 열 수 없습니다."},
	"Chọn Kết nối lại để gắn ổ.":                                          {"Select Reconnect to mount the drive.", "请选择“重新连接”以挂载驱动器。", "「再接続」を選んでください。", "다시 연결을 선택하세요."},
	"Đang đồng bộ ngoại tuyến…":                                           {"Syncing offline files…", "正在同步离线文件…", "オフライン同期中…", "오프라인 동기화 중…"},
	"Đã đồng bộ ngoại tuyến. Xem các tệp .conflict nếu hai bên cùng sửa.": {"Offline sync complete. Check .conflict files if both sides changed.", "离线同步完成。如果两端都有修改，请检查 .conflict 文件。", "同期完了。両方で編集した場合は.conflictファイルを確認してください。", "동기화 완료. 양쪽에서 수정했다면 .conflict 파일을 확인하세요."},
	"Hãy đóng tệp đang sửa và đồng bộ lại.":                               {"Close the file being edited and sync again.", "请关闭正在编辑的文件并重新同步。", "編集中のファイルを閉じて再同期してください。", "편집 중인 파일을 닫고 다시 동기화하세요."},
	"Tệp đang mở hoặc vừa sửa. Sẽ kiểm tra lại sau một phút.":             {"File open or recently saved. Retrying in one minute.", "文件正在使用或刚刚保存，一分钟后重试。", "使用中または保存直後です。1分後に再試行します。", "사용 중이거나 방금 저장했습니다. 1분 후 다시 시도합니다."},
	"Chưa xác minh được tài khoản. Kiểm tra mạng và phiên đăng nhập.":     {"Cannot verify account. Check network and sign-in.", "无法验证账号，请检查网络和登录状态。", "接続とサインインを確認してください。", "연결과 로그인 상태를 확인하세요."},
	"Đã dừng vì tất cả tệp cũ đều thay đổi. Sao lưu và đối chiếu hai bên trước khi tiếp tục.": {"Stopped because all existing files changed. Back up and compare both sides before continuing.", "所有原有文件均已更改，已停止同步。继续之前请备份并比较两端文件。", "全ファイルが変更されたため停止しました。再開前にバックアップし、両方を比較してください。", "모든 파일이 변경되어 중지했습니다. 계속하기 전에 백업하고 양쪽을 비교하세요."},
	"Đã chặn xóa hoặc đổi tên ngoại tuyến. Khôi phục đường dẫn bị thiếu trước khi thử lại.":   {"Offline deletion or rename blocked. Restore the missing path before retrying.", "已阻止离线删除或重命名。请先恢复缺失的路径再重试。", "オフラインでの削除または名前変更をブロックしました。元のパスを復元してください。", "오프라인 삭제 또는 이름 변경을 차단했습니다. 원래 경로를 복원하세요."},
	"Thiếu chỗ trống cho bản ngoại tuyến.":                                                    {"Not enough disk space for offline files.", "本地空间不足，无法存储离线文件。", "オフライン保存用の空き容量が不足しています。", "오프라인 저장 공간이 부족합니다."},
	"Đã dừng vì đường dẫn trùng, không an toàn hoặc bản đầu còn dở.":                          {"Stopped due to duplicate or unsafe paths, or an incomplete first copy.", "路径重复、不安全或首次复制未完成，已停止同步。", "パスの重複、安全でないパス、または初回コピー未完了のため停止しました。", "경로 중복, 안전하지 않은 경로 또는 초기 복사 미완료로 중지했습니다."},
	"Đồng bộ chưa xong. Kiểm tra mạng, dung lượng, tệp bị xóa và bản sao trước khi thử lại.":  {"Sync incomplete. Check network, space, deleted files and backups before retrying.", "同步未完成。重试前请检查网络、空间、已删除文件和备份。", "同期未完了。接続、容量、削除ファイル、バックアップを確認してください。", "동기화 미완료. 연결, 공간, 삭제된 파일과 백업을 확인하세요."},
	"Đang đồng bộ ngoại tuyến… Hãy chờ trước khi sửa tệp hoặc thoát.":                         {"Syncing offline files… Wait before editing or quitting.", "正在同步离线文件，请等待完成后再编辑或退出。", "同期中…編集や終了は完了までお待ちください。", "동기화 중… 완료 후 편집하거나 종료하세요."},
	"Không mở được vùng ngoại tuyến.":                                                         {"Cannot open offline storage.", "无法打开离线存储。", "オフライン領域を開けません。", "오프라인 저장소를 열 수 없습니다."},
	"Hãy hoàn tất Đồng bộ ngoại tuyến trước khi bật tự động.":                                 {"Complete the first sync before enabling automatic sync.", "请先完成首次同步再启用自动同步。", "初回同期の完了後に自動同期を有効にしてください。", "첫 동기화를 완료한 후 자동 동기화를 켜세요."},
	"Không lưu được tùy chọn tự đồng bộ.":                                                     {"Cannot save automatic sync settings.", "无法保存自动同步设置。", "自動同期設定を保存できません。", "자동 동기화 설정을 저장할 수 없습니다."},
	"Đã tắt tự đồng bộ cho ổ ":                                                                {"Automatic sync disabled for drive ", "已关闭自动同步，驱动器 ", "自動同期を無効にしました ", "자동 동기화를 껐습니다 "},
	"Đã bật tự đồng bộ mỗi 5 phút cho ổ ":                                                     {"Five-minute automatic sync enabled for drive ", "已启用每五分钟自动同步，驱动器 ", "5分ごとの自動同期を有効にしました ", "5분마다 자동 동기화를 켰습니다 "},
	": khi ứng dụng đang chạy.":                                                               {": while the app is running.", ":（应用运行期间）。", ":（アプリ実行中）", ": (앱 실행 중)"},
	"Hãy đồng bộ ngoại tuyến trước.":                                                          {"Sync offline files first.", "请先同步离线文件。", "先にオフライン同期を行ってください。", "먼저 오프라인 동기화를 실행하세요."},
	"Đã tạm dừng tự đồng bộ. Kiểm tra bản ngoại tuyến và bật lại.":                            {"Automatic sync paused. Check offline files and re-enable it.", "自动同步已暂停。请检查离线文件后重新启用。", "自動同期を一時停止しました。オフラインファイルを確認して再度有効にしてください。", "자동 동기화가 일시 중지되었습니다. 오프라인 파일을 확인하고 다시 켜세요."},
	"Chờ tài khoản khác đồng bộ ngoại tuyến xong.":                                            {"Wait for the other account to finish syncing.", "请等待其他账号完成同步。", "他のアカウントの同期完了をお待ちください。", "다른 계정의 동기화가 끝날 때까지 기다리세요."},
	"Kết nối ổ trước khi đồng bộ.":                                                            {"Connect the drive before syncing.", "同步前请连接驱动器。", "同期する前に接続してください。", "동기화 전에 드라이브를 연결하세요."},
	"Chờ ổ trực tuyến tải lên xong.":                                                          {"Wait for uploads to finish.", "请等待上传完成。", "アップロード完了をお待ちください。", "업로드가 끝날 때까지 기다리세요."},
	"Ổ ": {"Drive ", "驱动器 ", "ドライブ ", "드라이브 "},
	": đang bận. Đóng ứng dụng đang dùng ổ rồi kết nối lại.": {": is busy. Close apps using it and reconnect.", ": 正忙。请关闭正在使用它的应用并重新连接。", ": は使用中です。使用中のアプリを閉じて再接続してください。", ": 사용 중입니다. 사용 중인 앱을 닫고 다시 연결하세요."},
	"Cần đăng nhập lại đúng tài khoản.":                      {"Sign in again with the same account.", "请使用原账号重新登录。", "同じアカウントで再度サインインしてください。", "같은 계정으로 다시 로그인하세요."},
	"Chưa xác minh được tài khoản. Kiểm tra kết nối mạng.":   {"Account verification failed. Check the network.", "账号验证失败，请检查网络。", "アカウントを確認できません。接続を確認してください。", "계정을 확인할 수 없습니다. 연결을 확인하세요."},
	"Không khởi động được ổ. Kiểm tra WinFsp và bộ cài.":     {"Cannot mount. Check WinFsp and the installation.", "挂载失败。请检查 WinFsp 和安装文件。", "接続できません。WinFspとインストール状態を確認してください。", "연결할 수 없습니다. WinFsp와 설치 상태를 확인하세요."},
	"Đang gắn ổ %s: …":                            {"Mounting %s: …", "正在挂载 %s: …", "ドライブ %s: に接続中…", "드라이브 %s: 연결 중…"},
	"Không kiểm tra được phiên. Thử kết nối lại.": {"Cannot verify session. Try reconnecting.", "无法验证登录状态，请重新连接。", "セッションを確認できません。再接続してください。", "세션을 확인할 수 없습니다. 다시 연결하세요."},
	"Được chia sẻ với tôi":                        {"Shared with me", "与我共享", "共有アイテム", "나와 공유됨"},
	"Không tải được danh sách bộ nhớ dùng chung.": {"Cannot load shared drives.", "无法加载共享云端硬盘。", "共有ドライブを読み込めません。", "공유 드라이브를 불러올 수 없습니다."},
	"Đã có ổ ":                               {"Already mounted as ", "已挂载到 ", "接続済みのドライブ ", "이미 연결된 드라이브 "},
	": cho mục này.":                         {": for this item.", ":。", ": に割り当て済みです。", ": 에 할당되어 있습니다."},
	"Không xác minh được tài khoản.":         {"Cannot verify account.", "无法验证账号。", "アカウントを確認できません。", "계정을 확인할 수 없습니다."},
	"Không khởi động được ổ dùng chung.":     {"Cannot mount shared drive.", "无法挂载共享云端硬盘。", "共有ドライブに接続できません。", "공유 드라이브에 연결할 수 없습니다."},
	"Đang gắn %s: chỉ đọc cho tài khoản %s:": {"Mounting %s: read-only for account %s:", "正在挂载只读驱动器 %s:，所属账号 %s:", "%s: を読み取り専用で接続中（アカウント %s:）", "%s: 읽기 전용으로 연결 중 (계정 %s:)"},
	"Không còn ký tự ổ trống.":               {"No drive letters available.", "没有可用的驱动器号。", "空きドライブ文字がありません。", "사용 가능한 드라이브 문자가 없습니다."},
	"Ổ dùng chung đã dừng.":                  {"Shared drive stopped.", "共享云端硬盘已停止。", "共有ドライブを停止しました。", "공유 드라이브를 중지했습니다."},
	"Chỉ đọc":                                {"Read-only", "只读", "読み取り専用", "읽기 전용"},
	"Chưa mở được ổ dùng chung.":             {"Cannot open shared drive.", "无法打开共享云端硬盘。", "共有ドライブを開けません。", "공유 드라이브를 열 수 없습니다."},
	"Ổ đang bận.":                            {"Drive is busy.", "驱动器正忙。", "ドライブは使用中です。", "드라이브 사용 중입니다."},
	"Hãy chọn ổ My Drive của tài khoản.":     {"Select the account’s My Drive.", "请选择账号的“我的云端硬盘”。", "アカウントのマイドライブを選択してください。", "계정의 내 드라이브를 선택하세요."},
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
	if index == 3 || index == 4 {
		g.box(x, y, 18, 12, 1, white, 0xdde1ea)
		if index == 3 {
			g.box(x+5, y+2, 8, 8, 4, 0xbc002d, 0xbc002d)
			return
		}
		const blue = 0x003478
		g.box(x+6, y+3, 6, 6, 3, red, red)
		g.box(x+6, y+6, 6, 2, 1, blue, blue)
		g.box(x+7, y+7, 4, 2, 1, blue, blue)
		g.box(x+6, y+4, 3, 3, 1, red, red)
		g.box(x+9, y+5, 3, 3, 1, blue, blue)
		for _, p := range [][2]int{{2, 3}, {3, 2}, {3, 4}, {4, 3}, {13, 2}, {14, 3}, {13, 4}, {15, 4}, {2, 8}, {3, 9}, {4, 8}, {13, 8}, {14, 9}, {15, 8}} {
			g.box(x+p[0], y+p[1], 1, 1, 0, 0x202020, 0x202020)
		}
		return
	}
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
		old, _, _ := sel.Call(g.dc, brush)
		op, _, _ := sel.Call(g.dc, pen)
		panelGDI.NewProc("Polygon").Call(g.dc, uintptr(unsafe.Pointer(&pts[0])), 10)
		sel.Call(g.dc, op)
		sel.Call(g.dc, old)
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
