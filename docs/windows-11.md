# HND CloudDrive Full on Windows 11 · dev.93

[Video · Tiếng Việt · 1:25 · MP4](https://github.com/hduybr/HNDCloudDrive/raw/refs/heads/main/docs/media/dev93/HND-CloudDrive-Windows11-dev93.mp4) · [Release](https://github.com/hduybr/HNDCloudDrive/releases/tag/v0.1.0-dev.93) · [Safety and sync behavior](full.md)

The recording uses a Windows 11 installation and a second Windows PC with connected drives. It skips the installation wait and private sign-in. The account labels and storage details are masked. The drive letters shown are examples.

## Cài đặt trên Windows 11 x64

1. Tải bộ cài **Full** và **SHA256SUMS.txt** từ cùng bản phát hành. Nếu đang nâng cấp, đóng các tệp đang sửa, chờ tải lên xong và chọn **Thoát ứng dụng** từ biểu tượng HND. Nút × chỉ ẩn cửa sổ vào khay hệ thống.
2. Mở PowerShell trong thư mục chứa bộ cài. Chạy lệnh sau và so sánh đủ 64 ký tự với dòng dành cho bộ cài trong SHA256SUMS.txt. Nếu không khớp, dừng lại. Đây là bản thử chưa ký số. Mã băm không xác thực danh tính nhà phát hành. Giữ nguyên các biện pháp bảo vệ Windows.

```powershell
(Get-FileHash .\HNDCloudDrive-Full-0.1.0-dev.93-win-x64-Setup.exe -Algorithm SHA256).Hash
```

3. Nhấp đúp bộ cài. Đánh dấu tùy chọn chạy khi đăng nhập Windows nếu cần. Chọn **Next → Install**. Khi thiếu WinFsp, bộ cài cần Internet và Windows có thể yêu cầu quyền quản trị. Kiểm tra nguồn trước khi đồng ý.
4. Giữ dấu chọn **Open HND CloudDrive Full** và nhấn **Finish**. Bấm lá cờ để chọn ngôn ngữ.

<img src="media/dev93/tasks.png" width="47%" alt="Tùy chọn chạy khi đăng nhập Windows"> <img src="media/dev93/finish.png" width="47%" alt="Mở HND CloudDrive sau khi cài đặt">

5. Chọn **Thêm tài khoản**. Xác nhận dịch vụ, tài khoản và quyền trong trình duyệt. Google OAuth đang chờ xác minh. Dừng nếu Google cảnh báo hoặc chặn. OneDrive và Dropbox dùng rclone. Không gửi mật khẩu, mã xác nhận hay tệp OAuth cho dự án.
6. Quay lại ứng dụng. Nhấp đúp thẻ đã kết nối hoặc mở **This PC**. Dùng mũi tên để đổi trang khi có nhiều ổ. Khi Microsoft giới hạn yêu cầu (HTTP 429), hãy để ứng dụng chờ theo giờ hiển thị. Mở được web chưa có nghĩa là ổ đã kết nối.

<img src="media/dev93/languages.png" width="47%" alt="Menu năm ngôn ngữ"> <img src="media/dev93/choose.png" width="47%" alt="Chọn Google Drive, Microsoft OneDrive hoặc Dropbox">

**Dùng thử an toàn.** Thử với tài khoản riêng chỉ có dữ liệu mẫu. Chỉnh sửa và xóa có thể tác động đến dữ liệu thật. Không cần bật đồng bộ ngoại tuyến để mở ổ. Đồng bộ ngoại tuyến lần đầu có thể tải toàn bộ tệp đủ điều kiện của tài khoản.

## English quick start

1. Download the Full installer and checksum list from the same release. Compare the complete hash using the command above. This preview is unsigned. Keep Windows protections enabled. Before upgrading, wait for uploads and quit from the HND menu.
2. Run Setup. Starting at sign-in is optional. Choose **Next → Install**. Installing a missing WinFsp dependency may require Internet and administrator approval. Select **Finish** to launch.
3. Select the flag for language, then **Add account**. Review the account and permissions. Google verification is pending. Stop on Google warnings or blocks. Microsoft and Dropbox use rclone OAuth. Microsoft may throttle a second account.
4. Double-click a connected drive or open **This PC**. Use sample data and independent backups. Changes and deletions affect cloud files. Offline sync is optional and its first run can download the entire eligible dataset. Closing the panel leaves the app in the notification area.

[Validation record](validation.md) · [Contributing](../CONTRIBUTING.md) · [Report security or data loss privately](../SECURITY.md)
