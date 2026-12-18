# HND CloudDrive

[English](README.md) · [Kiến trúc](docs/design.md) · [Kết quả thử nghiệm](docs/validation.md)

HND CloudDrive đưa Google Drive vào File Explorer trên Windows 11 x64. Mục tiêu là mở nhanh tài liệu đã lưu cục bộ, tiếp tục làm việc khi mất mạng và giữ lại những thay đổi chưa được máy chủ xác nhận.

**Bản thử nghiệm 0.1.0-dev.59 chỉ dành cho phát triển.** Bốn kiểm thử chặn xóa thất bại trên Windows 10. Bản này chặn cài đặt và đồng bộ trên nền tảng đó. Chưa nghiệm thu trên Windows 11. Hãy dùng hồ sơ Windows riêng và dữ liệu mẫu, giữ bản sao độc lập của tài liệu quan trọng.

## Dùng thử cục bộ

Bản này có hai chế độ tách biệt với ổ cá nhân. Sau khi biên dịch, chạy từng lệnh từ PowerShell.

- `./bin/HNDCloudDrive.exe --local-demo` mở ổ X: tạm thời với tệp mẫu và bản khôi phục. Nhấn OK để đóng ổ và mở thư mục History, hoặc Cancel để chỉ đóng ổ. Mỗi lần thử giữ một thư mục riêng tại `%LOCALAPPDATA%\HNDCloudDrive-Samples`. Nếu X: đang bận, chương trình dừng. Chỉ các thay đổi trên tệp mẫu HND-test.txt được theo dõi trong khi cửa sổ đang mở.
- `./bin/HNDCloudDrive.exe --local-check-ui` hiển thị kết quả đọc, lưu, khôi phục và chặn xóa. Dùng `--local-check` để xem kết quả dạng văn bản. Mã thoát khác 0 nghĩa là chưa đủ điều kiện.
- `--local-demo-test` tự đối chiếu hai tệp qua X: rồi đóng ổ. `--native-check` chỉ kiểm tra đọc, ghi và khôi phục.

Không cần cấu hình OAuth cho các lệnh trên. Việc mở được ổ mẫu không chứng minh ổ Z: an toàn.

### Thử khôi phục tệp

1. Đổi vài chữ trong `X:\HND-test.txt`, lưu và đóng trình soạn thảo.
2. Nhấn OK để mở History. So sánh nội dung bản mới nhất với phần vừa sửa. Thư mục này nằm ngoài ổ X: và vẫn còn sau khi đóng ổ.
3. Nếu muốn thử xóa, chỉ dùng tệp mẫu và kiểm tra bản lưu đã xuất hiện trong History trước. Mỗi phiên có tối đa 64 phiên bản kể cả bản đầu, mỗi phiên bản tối đa 1 MiB.

Ứng dụng lưu xong lần sửa cuối trước khi mở History. Khi đã đủ 64 phiên bản, bạn vẫn có thể đóng tệp nếu nội dung không đổi. Nếu lần sửa mới vượt giới hạn, hãy mở thư mục ghi trong cảnh báo và sao chép tệp mẫu sang nơi khác. Xem [kết quả đo tốc độ khôi phục](docs/validation.md#offline-recovery).

Tệp bị xóa ngay khi chưa kịp lưu phiên bản vẫn có thể mất thay đổi. Bản này chưa sửa được lỗi chặn xóa của Windows 10.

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
