# Google Drive viewer · HND CloudDrive Preview

## Tiếng Việt

Từ dev.62, mở **Cài đặt → Ngôn ngữ → English** để chuyển giao diện. Tiếng Việt là mặc định. Ứng dụng nhớ lựa chọn sau khi mở lại; đổi ngôn ngữ không đăng nhập lại hoặc tải lại danh sách.

Bản dev.61 dùng tài khoản Google thật để xem dung lượng, thư mục và thông tin tệp. Người thử cần một dự án Google Cloud cho phép tài khoản đó đăng nhập. Bộ cài không chứa thông tin OAuth của tác giả. Nếu chỉ thử ổ X: thì bỏ qua các bước đăng nhập.

1. Trong [Google Cloud Console](https://console.cloud.google.com/), dùng dự án thử nghiệm của bạn và bật [Google Drive API](https://console.cloud.google.com/apis/library/drive.googleapis.com). Trong Google Auth Platform, thiết lập thông tin ứng dụng và đối tượng. Nếu là ứng dụng External ở chế độ Testing, thêm email thử vào Test users.
2. Trong Data Access, chọn quyền `https://www.googleapis.com/auth/drive.metadata.readonly`. Tại [Clients](https://console.cloud.google.com/auth/clients), tạo OAuth client loại **Desktop app**. Tải JSON và cất riêng trên máy. Không dùng khóa service account hoặc cấu hình web.
3. Mở **HND CloudDrive Preview → Đăng nhập Google**. Lần đầu, chọn JSON vừa lưu. Kiểm tra tên ứng dụng và quyền trên trang Google. Chỉ tiếp tục nếu đúng dự án và chỉ có quyền xem thông tin tệp. Không bỏ qua cảnh báo bảo mật.
4. Sau khi trình duyệt báo đã nhận phản hồi, quay lại ứng dụng. Nhấp đúp thư mục để duyệt, nhấp đúp tệp để xem loại và kích thước nếu có. **Quay lại** trở về trang trước. **Làm mới** cập nhật thư mục hiện tại.
5. Đóng và mở lại để kiểm tra phiên. **Quên phiên** xóa hai bản cục bộ đã mã hóa. Nếu muốn thu hồi quyền tại Google, vào [Kết nối tài khoản](https://myaccount.google.com/connections). Khi đổi dự án hoặc tài khoản, chọn Quên phiên trước khi kết nối lại.

Từ dev.63, nếu Google báo phiên hết hạn hoặc bị thu hồi, chọn **Đăng nhập Google** để kết nối lại mà không cần chọn lại tệp JSON. Mở lại ứng dụng hoặc nhấn Làm mới không tự mở trình duyệt. **Quên phiên** chỉ cần khi muốn xóa cấu hình cục bộ, chẳng hạn để đổi dự án OAuth.

Nếu không đăng nhập được, kiểm tra Drive API, danh sách tài khoản được phép, loại OAuth client và mạng. Nếu cửa sổ đã đóng hoặc phiên đợi quá 5 phút, hãy bắt đầu lại từ ứng dụng. Không gửi JSON, URL callback, mã xác thực, email hoặc tên tệp khi báo lỗi.

## English

In dev.62 or later, choose **Cài đặt (Settings) → Ngôn ngữ (Language) → English**. The same Settings menu can switch back to **Tiếng Việt**. The viewer applies the choice immediately and remembers it across restarts, separately from the Google session. Your files and folder names are not translated.

Use a Google Cloud test project you control. Enable the [Drive API](https://console.cloud.google.com/apis/library/drive.googleapis.com), configure Google Auth Platform branding and audience, and allow the testing account. Select the Drive metadata read-only scope in Data Access. Create a **Desktop app** [OAuth client](https://console.cloud.google.com/auth/clients) and keep the downloaded JSON private. The installer includes no shared OAuth client.

Choose **Sign in**, select that JSON on first use and review Google's consent screen in your browser. The app asks for `drive.metadata.readonly` only. If you see a different project or broader permissions, stop. Return to the viewer for quota and My Drive. Double-click folders to browse or files to see details. Back returns to the previous location or page. Refresh reloads the current view. Reopen to reuse a valid session. Test access can expire or be revoked. In dev.63 or later, choose **Sign in to Google** to reconnect with the saved Desktop OAuth configuration. Opening or refreshing the app does not start browser sign-in on its own. Use **Forget session** if you intend to remove the local configuration, for example before changing OAuth projects.

## Privacy and boundaries

The app uses the system browser, PKCE and a local callback. Google receives OAuth requests and Drive metadata reads. The viewer requests account identity and quota, plus the names, identifiers, types, sizes, hashes and related metadata of listed files. It does not send these to the maintainer. The permission can cover metadata across the account. The viewer does not request document bytes, upload files, write to Drive or create a personal drive mount.

The configuration and token are kept separately from the developer client under `%LOCALAPPDATA%\HNDCloudDrive-Preview` using current-user Windows DPAPI. The viewer reopens a saved session without launching the browser. Forget removes its local copies. Uninstall also targets those two files. The original OAuth JSON stays where you saved it. To revoke the Google grant use [Google Account connections](https://myaccount.google.com/connections).

The optional X: demo uses generated files only. It never mirrors your account. Its history is retained on uninstall. The four native delete checks passed on the Windows 10 test host in dev.75. Personal Cloud Files setup remains gated.

[Google desktop OAuth](https://developers.google.com/identity/protocols/oauth2/native-app) · [Drive scopes](https://developers.google.com/workspace/drive/api/guides/api-specific-auth) · [Validation](validation.md)
