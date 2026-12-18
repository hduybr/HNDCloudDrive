# HND CloudDrive

[English](README.md) · [Kiến trúc](docs/design.md) · [Kết quả thử nghiệm](docs/validation.md)

HND CloudDrive đưa Google Drive vào File Explorer trên Windows 11 x64. Mục tiêu là mở nhanh tài liệu đã lưu cục bộ, tiếp tục làm việc khi mất mạng và giữ lại những thay đổi chưa được máy chủ xác nhận.

**Bản thử nghiệm 0.1.0-dev.56 chỉ dành cho phát triển.** Bốn kiểm thử chặn xóa thất bại trên Windows 10. Bản này chặn cài đặt và đồng bộ trên nền tảng đó. Chưa nghiệm thu trên Windows 11. Hãy dùng hồ sơ Windows riêng và dữ liệu mẫu, giữ bản sao độc lập của tài liệu quan trọng.

## Phạm vi hiện tại

- Ổ chính ưu tiên Z:. Thanh dung lượng của Explorer phản ánh ổ đĩa cục bộ. Hạn mức Google được tính riêng.
- Tệp đã có trong bộ nhớ đệm có thể mở ngoại tuyến. Tệp chưa tải cần mạng.
- Tài khoản bổ sung chỉ dùng để xem. Google Docs, Sheets và Slides mở bằng trình duyệt.
- Ứng dụng hạn chế xóa tệp thường và thư mục còn dữ liệu. Cơ chế khôi phục chỉ áp dụng cho thư mục trống đủ điều kiện.

## Tự kiểm tra mã nguồn

Cài Go 1.27.5 và Git trên Windows 11 x64, dùng ổ NTFS. Mở PowerShell ở thư mục dự án. Các lệnh sau không yêu cầu đăng nhập Google.

```powershell
go mod download
go mod verify
go vet ./...
go build -trimpath -o .\bin\HNDCloudDrive.exe ./cmd/clouddrive
.\bin\HNDCloudDrive.exe --version
go test -count=1 -timeout=180s ./...
```

Kiểm thử Cloud Files tạo thư mục đồng bộ tạm và thao tác trên tệp mẫu. Muốn chạy riêng phần bộ nhớ đệm và hàng đợi, dùng `go test ./drive ./journal`.

Xem [hướng dẫn đóng góp](CONTRIBUTING.md) và [quy tắc báo lỗi riêng tư](SECURITY.md). Không đưa khóa OAuth, dữ liệu người dùng hoặc nhật ký gốc lên GitHub.

Tác giả [Hoàng Ngọc Duy](https://github.com/hduybr) · [Giấy phép MIT](LICENSE).
