# Workspace Desktop for Windows x64

## [Tải Workspace dev.69 cho Windows x64](https://github.com/hduybr/HNDCloudDrive/releases/download/v0.1.0-dev.69/HNDCloudDrive-Workspace-0.1.0-dev.69-win-x64-Setup.exe)

**Bản thử nghiệm chưa ký số. Chỉ dùng bản sao để thử.** [Ngày giờ build và ghi chú](https://github.com/hduybr/HNDCloudDrive/releases/tag/v0.1.0-dev.69) · [SHA-256](https://github.com/hduybr/HNDCloudDrive/releases/download/v0.1.0-dev.69/SHA256SUMS.txt) · [Góp ý](https://github.com/hduybr/HNDCloudDrive/issues/new)

Workspace cài riêng, giữ nguyên Viewer dev.65. Đóng Workspace trước khi cập nhật. Kiểm tra SHA-256 của bộ cài, giữ nguyên bảo vệ Windows và mở **HND CloudDrive Workspace**. Chọn **Đăng nhập Google**, chọn JSON OAuth Desktop của bạn lần đầu rồi cấp quyền `drive.file` cho tệp của ứng dụng. Muốn dùng dự án ở chế độ Testing, thêm tài khoản vào Test users và bật Drive API.

- Chọn **Mở thư mục** hoặc dùng Z: khi còn trống. Thử tạo `Thu-nghiem.txt`, lưu và đóng tệp. Để ứng dụng chạy, chờ kiểm tra hoặc nhấn **Kiểm tra ngay**. Thu nhỏ cửa sổ để tiếp tục đồng bộ.
- Tối đa 64 tệp ở cấp gốc, mỗi tệp tối đa 5 MiB. Hỗ trợ tên tiếng Việt dựng sẵn có phần mở rộng, tối đa 100 byte UTF-8. Chưa hỗ trợ thư mục con, đồng bộ thao tác xóa, ghép máy khác hoặc toàn bộ My Drive.
- Google Drive lưu các phiên bản riêng của ứng dụng dạng .bin. Giữ bản gốc riêng. Không chỉnh sửa cấu trúc dữ liệu này trên web. Xem [cách thiết lập và giới hạn](docs/workspace.md).

## Setup and recovery

1. Create an OAuth Desktop app in your own trusted Google Cloud project. Enable Google Drive API and configure Google Auth Platform for https://www.googleapis.com/auth/drive.file. Add your test account if applicable. Never place a client JSON in the sync folder or upload it with a bug report.
2. Verify the checksum with PowerShell `Get-FileHash -Algorithm SHA256 .\HNDCloudDrive-Workspace-0.1.0-dev.69-win-x64-Setup.exe`. Run Setup on Windows 10 build 19041 or later or Windows 11 x64 with a local NTFS profile. This build is unsigned. Quit if Windows blocks installation.
3. Select Sign in with Google. Choose your own Desktop JSON once. Confirm the correct project, account and file scope in the system browser. Return to the app to check enrollment. A browser callback alone does not prove sign-in. The app creates its own Drive folder, uses a PKCE loopback flow and stores its client and session with Windows DPAPI. This installer includes no client or user data. The local installation stays bound to that client and account. Reauthorize the same account if Google revokes access.
4. Keep the window open or minimized. Open folder always uses the bound directory. Z: is an optional local alias while running. Its space indicator refers to the local disk. Closing Workspace stops polling. Reopen it manually after Windows restarts. A missing or occupied letter does not redirect synchronization to another drive.
5. Test with disposable copies. New files require multiple stable observations. Keep names within 100 UTF-8 bytes, starting with a letter or digit and using English and precomposed Vietnamese letters, numbers, spaces, dots, underscores and hyphens, with a file extension. Avoid Windows reserved names. Subdirectories, transient editor files, hard links and reparse points are excluded. Never treat pending, skipped, offline or conflict messages as upload confirmation.
6. The app works on a dedicated flat directory with versioned content, not a general My Drive mirror. Copies consume Google quota. A .bin extension does not provide encryption. Do not rename, edit or delete internal cloud files. Retain local copies and the original Windows profile. No general restore to a new PC or independent device pairing is available. On conflict, copy the local document outside the workspace before troubleshooting. Deletion is never propagated.
7. Uninstall from Windows Settings. Local documents, configuration and the protected session are retained for recovery. Revoke access separately in [Google Account connections](https://myaccount.google.com/connections). Never share auth files, callback URLs or private filenames in [issues](https://github.com/hduybr/HNDCloudDrive/issues/new).

## Build

Use the pinned Go toolchain and Inno Setup 6 on Windows x64 in a clean checkout. Run `powershell -NoProfile -File .\packaging\build-workspace.ps1`. The user-configured build uses no linker credential. The optional fixed-client tag `hnd_workspace_public_oauth` is a separate mode that rejects local provisioning if no distribution client is supplied.
