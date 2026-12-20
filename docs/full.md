# Full · My Drive for Windows x64

## [Tải HND CloudDrive Full dev.72 cho Windows x64](https://github.com/hduybr/HNDCloudDrive/releases/download/v0.1.0-dev.72/HNDCloudDrive-Full-0.1.0-dev.72-win-x64-Setup.exe)

**Thử nghiệm, chưa ký số.** [Ghi chú và giờ build](https://github.com/hduybr/HNDCloudDrive/releases/tag/v0.1.0-dev.72) · [SHA-256](https://github.com/hduybr/HNDCloudDrive/releases/download/v0.1.0-dev.72/SHA256SUMS.txt)

- Đóng Workspace sau khi đồng bộ xong để nhường Z:. Cài Full, cho phép cài WinFsp nếu cần. Chọn **Đăng nhập Google** và mở JSON OAuth Desktop của bạn. Quyền `drive` cho phép xem, tạo, sửa và xóa tệp trên Drive. Chỉ tiếp tục nếu bạn tin tưởng dự án và bộ cài.
- My Drive dùng ổ Z:. Chọn **+ Thêm tài khoản** để gắn thêm Y: hoặc chữ cái còn trống. Hỗ trợ thư mục con và đồng bộ theo nhu cầu, bỏ mức 64 tệp và 5 MiB của Workspace. Tài liệu Google mở bằng liên kết. Hạn mức Google và dung lượng đệm trên máy vẫn áp dụng.
- **Xóa hoặc sửa tệp trong ổ sẽ thay đổi dữ liệu thật trên Drive.** Thử trên bản sao và giữ bản sao lưu riêng. Nút × thu nhỏ ứng dụng. Đóng các tệp đang sửa, chờ tải lên xong rồi chọn **Thoát ứng dụng** trước khi cập nhật. Workspace và Viewer là các bản riêng.

## Cài đặt và sử dụng

1. Windows 10 x64 từ build 19041 hoặc Windows 11 x64. Dùng PowerShell `Get-FileHash -Algorithm SHA256 .\HNDCloudDrive-Full-0.1.0-dev.72-win-x64-Setup.exe` rồi đối chiếu SHA256SUMS.txt. Giữ nguyên bảo vệ Windows. Bộ cài cần Internet và quyền quản trị nếu phải cài WinFsp. Có thể cài [WinFsp](https://winfsp.dev/) trước.
2. Bật Google Drive API trong dự án của bạn. Cấu hình Google Auth Platform, thêm phạm vi `https://www.googleapis.com/auth/drive`, tạo OAuth Desktop app và tải JSON. Khi dự án đang Testing, thêm từng tài khoản trong Audience → Test users. Lỗi 403 cũng có thể do chính sách quản trị. Không gửi JSON hoặc mã xác thực trong Issues.
3. Chọn đúng tài khoản trong trình duyệt. Không chọn một tài khoản khác để thay thế phiên hết hạn. Để cấp lại quyền, dùng nút thêm và chọn lại đúng tài khoản cũ. Mỗi người dùng Windows có phiên và thư mục đệm riêng cho từng tài khoản Google.
4. Nhấp đúp dòng tài khoản để mở ổ. Ổ đã có người dùng sẽ không bị ghi đè. Khi mất mạng, một số dữ liệu đã lưu đệm có thể còn đọc được. Mở lại ứng dụng cần mạng để xác minh tài khoản. Có thể chọn tự chạy khi vào Windows trong bộ cài.
5. Chưa có chức năng tự gộp khi nhiều người cùng sửa. Không di chuyển tệp giữa hai tài khoản nếu chỉ muốn sao chép. Không xóa thư mục đệm khi còn tệp chờ tải. Khi gỡ, ứng dụng giữ dữ liệu cục bộ để phục hồi. Thu hồi quyền tại [Google](https://myaccount.google.com/connections) sau khi đối chiếu các bản đã tải lên.

## Dùng ngoại tuyến và bộ nhớ dùng chung

- Chọn một dòng tài khoản rồi chọn **Mục dùng chung…**. Chọn *Được chia sẻ với tôi* hoặc tên bộ nhớ dùng chung. Một ổ chỉ đọc sẽ xuất hiện ở ký tự còn trống. Chọn dòng này và **Ngắt ổ** để đóng. Sau khi mở lại ứng dụng, hãy chọn lại mục cần dùng.
- Chọn My Drive rồi **Đồng bộ ngoại tuyến…** khi đang có mạng. Bước này tải toàn bộ tệp thông thường đủ điều kiện trong My Drive, có thể tốn nhiều thời gian, băng thông và dung lượng. Không tải tài liệu gốc của Google, lối tắt và một số tệp tạm của Windows. Phép tính dung lượng chỉ là ước tính. Dự phòng thêm chỗ cho tệp tải tạm và bản cũ.
- Khi hoàn tất, chọn **Mở thư mục ngoại tuyến**. Bạn có thể sửa bản này khi mất mạng. Khi có mạng, đóng tệp, chờ ổ trực tuyến tải lên xong rồi chọn lại **Đồng bộ ngoại tuyến…**. Hãy để ứng dụng chạy đến khi có kết quả. Tránh chỉnh sửa trên cả hai phía khi đang chạy. Không chép dữ liệu riêng khác vào đây vì lần đồng bộ tiếp theo sẽ tải chúng lên Drive.
- Nếu hai bên cùng thay đổi giữa hai lần đồng bộ, kiểm tra các bản có đuôi .conflict1 và .conflict2 để chọn nội dung cần giữ. Bảo vệ này chỉ áp dụng cho bản ngoại tuyến. Thao tác trực tiếp trong Z: hoặc Y: vẫn có thể ghi đè phiên bản của người khác.
- Khi phát hiện xóa, kể cả do đổi tên hoặc di chuyển, quy trình ngoại tuyến được cấu hình dừng. Kiểm tra hai bên và khôi phục đường dẫn thiếu trước khi thử lại. Nếu phải tạo lại cặp, thoát ứng dụng, sao lưu cả thư mục tài khoản bên trong `%LOCALAPPDATA%\HNDCloudDrive-Full\offline` sang nơi an toàn, chuyển thư mục đó ra khỏi vùng ngoại tuyến và đồng bộ lại từ đầu. Đối chiếu thủ công những sửa đổi chưa tải lên. Không xóa riêng thư mục state. Bản cũ và lần tải dở có thể nằm trong history-* và incomplete-*.
- Khi cài đặt, có thể chọn khởi động cùng Windows. Sau lần cấp quyền đầu tiên, ứng dụng dùng lại phiên đã lưu và thử lại khi mạng lỗi. Chế độ Testing của dự án OAuth ngoài tổ chức thường giới hạn phiên Drive trong 7 ngày. Production không loại bỏ lần cấp quyền đầu tiên, yêu cầu bảo mật hoặc việc cấp lại quyền đã hết hạn hay bị thu hồi. Xem [điều kiện của Google](https://developers.google.com/identity/protocols/oauth2#expiration) và [chính sách quyền riêng tư](https://hduybr.github.io/HNDCloudDrive/privacy.html).

## Scope and operation

My Drive letters reconnect on launch. Shared with me and Shared drives use separate, temporary read-only letters. Photos and Computers are outside the mounted root. Google-native documents appear as browser shortcuts where supported. Duplicate Drive names or Windows-incompatible paths may not map one-to-one.

The optional offline folder is a separate, manual rclone bisync pair for ordinary My Drive files. It excludes native Google files, shortcuts and selected Windows metadata and temporary files. Initial resync requires a new empty local directory. Later runs use saved listings with conflict numbering, a zero-percent deletion guard and a local history folder. Renames and deletions can block reconciliation. Restore missing paths or move the entire account pair to a safe backup location before starting fresh. Keep local backups and reserve disk space for history. Never edit the pair while syncing. Only put data intended for upload in the offline My Drive folder. The online mount remains live and does not provide this conflict protection.

Writes are cached and uploaded after close. Listing changes are polled, so allow time for a second device to see edits. Deletes use the Drive trash option where available. This is a live filesystem with no undelete guarantee or conflict merger. Keep separate backups. Local storage must accommodate pending writes. Cached content can be evicted and is not a complete offline copy. No custom count or file-size cap is applied. Google limits, disk space and Windows path constraints remain.

OAuth uses a system browser, PKCE and loopback callback. The desktop client and refresh token are protected at rest using user-scoped Windows DPAPI. A hash of the verified account ID separates cache roots. The signed-in Windows user and local administrators must be trusted. File cache contents are not DPAPI encrypted. The hash-checked mount process receives configuration via its environment, uses an in-memory rclone configuration and a randomly authenticated loopback control port per mount. Avoid sharing process dumps. Profile data remains under %LOCALAPPDATA%\\HNDCloudDrive-Full after uninstall. Sessions can expire or be revoked. No OAuth client, token, cache, test data or private Google project is bundled.

## Build

Use Windows x64, Go 1.27.5 and Inno Setup 6 in a clean checkout. Run `powershell -NoProfile -File .\packaging\build-full.ps1`. The script checks archive and executable SHA-256 for [rclone v1.76.1](https://github.com/rclone/rclone/releases/tag/v1.76.1). Its upstream README and license are installed alongside the executable. Interactive Setup downloads [WinFsp 2.2](https://github.com/winfsp/winfsp/releases/tag/v2.2) if necessary with a pinned SHA-256. Silent installation requires the driver first. For diagnostics, share the version, OS, status and steps using invented filenames only.
