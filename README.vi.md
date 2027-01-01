# HND CloudDrive

[Code signing policy](docs/code-signing.md) · Unsigned preview / Bản thử nghiệm chưa ký số

[English](README.md) · [Kiến trúc](docs/design.md) · [Kết quả thử nghiệm](docs/validation.md)

**Google Drive · Microsoft OneDrive · Dropbox** — Chọn **Thêm tài khoản**, chọn dịch vụ và kiểm tra quyền trong trình duyệt. OneDrive và Dropbox dùng rclone. Thay đổi hoặc xóa tệp sẽ tác động lên dữ liệu đám mây. Chỉ đồng bộ ngoại tuyến toàn ổ khi bạn chủ động chọn và có đủ dung lượng. Với Dropbox, chỉ sao chép liên kết chia sẻ đã có. Nếu chưa có, mở Dropbox trên web để tạo liên kết và kiểm tra quyền.

## [Tải HND CloudDrive Full dev.97 cho Windows x64](https://github.com/hduybr/HNDCloudDrive/releases/download/v0.1.0-dev.97/HNDCloudDrive-Full-0.1.0-dev.97-win-x64-Setup.exe)

**Thử nghiệm, chưa ký số.** [Ghi chú và giờ build](https://github.com/hduybr/HNDCloudDrive/releases/tag/v0.1.0-dev.97) · [SHA-256](https://github.com/hduybr/HNDCloudDrive/releases/download/v0.1.0-dev.97/SHA256SUMS.txt) · [Hướng dẫn](docs/full.md)

**dev.99 chưa phát hành (gồm sửa lỗi dev.98):** Nếu đã chọn khởi động cùng Windows, ứng dụng chạy nền ở vùng thông báo thay vì bật cửa sổ chính. Bấm biểu tượng HND ở vùng thông báo hoặc mở từ Start/màn hình Desktop khi cần. Khi Google yêu cầu xác thực lại, nhấp phải đúng ổ Google và chọn **Đăng nhập lại Google…**. Phiên hết hạn thông thường vẫn được tự làm mới. Bản ứng viên dev.99 dựng cục bộ chưa ký số, ở chế độ `user-configured`: không nhúng OAuth client của dự án để thêm tài khoản Google mới. Liên kết tải phía trên vẫn là bộ cài dev.97 hiện có. [Danh sách kiểm tra OAuth và phát hành](docs/google-oauth-reconnect-release-checklist.vi.md).

[**Video cài trên Windows 11** · 1 phút 25 giây · MP4](https://github.com/hduybr/HNDCloudDrive/raw/refs/heads/main/docs/media/dev93/HND-CloudDrive-Windows11-dev93.mp4) · [Hướng dẫn từng bước](docs/windows-11.md) · [Đóng góp](CONTRIBUTING.md) · [Báo lỗi bảo mật](SECURITY.md)

<img src="docs/media/dev93/google.png" width="48%" alt="Hai tài khoản Google Drive trên Windows"> <img src="docs/media/dev93/others.png" width="48%" alt="OneDrive và Dropbox cùng kết nối">

*Ảnh thật của dev.93 trên máy thứ hai, đã che email và dung lượng. Ký tự ổ tùy máy. Microsoft có thể giới hạn yêu cầu khi thêm tài khoản OneDrive thứ hai.*

### Sử dụng bản Full

- Nhấp chuột phải vào ổ HND để thêm tài khoản. Với một tệp hoặc thư mục đã tải lên My Drive, chọn **Sao chép liên kết đám mây** hoặc **Mở trên web để chia sẻ**. Trên Windows 11, hãy xem **Hiển thị thêm tùy chọn**. Sao chép không cấp quyền. Kiểm tra tài khoản, người nhận và quyền trên Google trước khi chia sẻ. Cần có mạng và đường dẫn xác định được duy nhất. Chưa hỗ trợ ổ chỉ đọc và lối tắt.
- Trong This PC, mỗi ổ hiển thị email Google. Tên dài có thể bị rút gọn. RO đánh dấu ổ chỉ đọc. Hãy che email trước khi chia sẻ ảnh màn hình.
- Bấm lá cờ cạnh HND CloudDrive để chọn Việt Nam, English, 简体中文, 日本語 hoặc 한국어. Ứng dụng nhớ lựa chọn theo tài khoản Windows. Hộp thoại hệ thống và bộ cài dùng ngôn ngữ riêng.
- Đóng Workspace sau khi đồng bộ xong để nhường Z:. Cài Full, cho phép cài WinFsp nếu cần. Chọn **Thêm tài khoản → Google Drive** và chọn tài khoản trong trình duyệt. Bộ cài chính thức dev.97 đã tích hợp OAuth Desktop, không cần tệp JSON. Google chưa xác minh ứng dụng. Nếu Google cảnh báo hoặc chặn truy cập, hãy dừng và chờ phê duyệt. Quyền `drive` cho phép xem, tạo, sửa và xóa tệp trên Drive. Chỉ tiếp tục nếu bạn tin tưởng dự án và bộ cài.
- Nhấp đúp biểu tượng để mở ổ. Nhấn chuột phải hoặc **⋯** để chọn thao tác cho từng ổ. Nhấn icon HND để xem quyền riêng tư hoặc thoát. **Giới thiệu** hiện tác giả, số bản dựng và thời gian. Dung lượng Google có thể bao gồm Gmail và Google Photos.
- My Drive ưu tiên ổ Z: và chọn chữ cái trống tiếp theo nếu Z: đang bận khi thêm tài khoản. Chọn **+ Thêm tài khoản** để gắn thêm Y: hoặc chữ cái còn trống. Hỗ trợ thư mục con và đồng bộ theo nhu cầu, bỏ mức 64 tệp và 5 MiB của Workspace. Tài liệu Google mở bằng liên kết. Hạn mức Google và dung lượng đệm trên máy vẫn áp dụng.
- **Xóa hoặc sửa tệp trong ổ sẽ thay đổi dữ liệu thật trên Drive.** Thử trên bản sao và giữ bản sao lưu riêng. Nút × ẩn cửa sổ vào khay hệ thống. Nhấn biểu tượng HND để mở lại. Khi cài thủ công, đóng tệp, chờ tải lên xong rồi chọn **Thoát ứng dụng**. Workspace và Viewer là các bản riêng.
- **Mở tệp khi mất mạng.** Khi ổ đã rảnh, ứng dụng có thể chuyển sang bản trên máy và xác minh lại tài khoản trong nền. Muốn chắc chắn có một bản trước khi đi, nhấp phải vào tệp trên ổ trực tuyến và chọn **Luôn giữ trên thiết bị**. Dùng **Giải phóng dung lượng** để bỏ bản ghim đã lưu an toàn. Khi ổ hệ thống còn dưới 5 GiB, ứng dụng tạm dừng lưu tự động nội dung đọc mới và ưu tiên chế độ chỉ đọc ngoại tuyến.
- **Bản sửa ngoại tuyến.** Khi kết nối lại, ứng dụng lưu thay đổi của các tệp được theo dõi thành bản riêng có chữ **HND offline** ở thư mục gốc tài khoản. Bản gốc vẫn được giữ. Tệp mới, đổi tên hoặc xóa cần đối chiếu thủ công qua **Mở bản trên máy**. Hãy thử trước với bản sao và giữ bản sao lưu riêng.
- **Cập nhật từ dev.96.** Bấm biểu tượng HND → **Kiểm tra cập nhật**. Ứng dụng kiểm tra GitHub Releases khi mở và mỗi 24 giờ trong lúc chạy. Yêu cầu web này không kèm token tài khoản, email hay tên tệp. Chấm đỏ báo có bản thử Windows x64 mới trong nhánh 0.1.0-dev.
- Chọn **Để sau** để tiếp tục làm việc. Khi muốn nâng cấp, đóng tệp rồi chọn **Cập nhật ngay**. Ứng dụng đối chiếu SHA-256 với GitHub và SHA256SUMS.txt trước khi thoát và mở trình cài đặt có xác nhận. Nếu đang đồng bộ, đăng nhập hoặc có tệp đang mở, hãy chờ xong rồi thử lại. SHA-256 kiểm tra tính toàn vẹn của bản tải. Bản thử vẫn chưa ký số. Giữ nguyên bảo vệ Windows. Các bản cũ cần nâng cấp thủ công một lần.
- **Mục dùng chung…** gắn ổ chỉ đọc trong phiên hiện tại. **Đồng bộ ngay** tạo bản sao riêng của tệp thông thường trong My Drive. Sau lần sao chép đầu tiên, chọn **Tự đồng bộ** rồi **Có** để đồng bộ hai chiều mỗi 5 phút khi đang gắn ổ, hoặc tiếp tục bấm đồng bộ thủ công. Đọc [quy tắc xử lý xung đột và xóa](docs/full.md) trước khi dùng. [Quyền riêng tư](https://hduybr.github.io/HNDCloudDrive/privacy.html).

## [Tải Workspace dev.69 cho Windows x64](https://github.com/hduybr/HNDCloudDrive/releases/download/v0.1.0-dev.69/HNDCloudDrive-Workspace-0.1.0-dev.69-win-x64-Setup.exe)

**Bản thử nghiệm chưa ký số. Chỉ dùng bản sao để thử.** [Ngày giờ build và ghi chú](https://github.com/hduybr/HNDCloudDrive/releases/tag/v0.1.0-dev.69) · [SHA-256](https://github.com/hduybr/HNDCloudDrive/releases/download/v0.1.0-dev.69/SHA256SUMS.txt) · [Góp ý](https://github.com/hduybr/HNDCloudDrive/issues/new)

Workspace cài riêng, giữ nguyên Viewer dev.65. Đóng Workspace và kiểm tra thư mục trước khi cập nhật. Tệp tên tiếng Việt từng bị bỏ qua có thể được tải lên từ bản này. Kiểm tra SHA-256 của bộ cài, giữ nguyên bảo vệ Windows và mở **HND CloudDrive Workspace**. Chọn **Đăng nhập Google**, chọn JSON OAuth Desktop của bạn lần đầu rồi cấp quyền `drive.file` cho tệp của ứng dụng. Muốn dùng dự án ở chế độ Testing, thêm tài khoản vào Test users và bật Drive API.

- Chọn **Mở thư mục** hoặc dùng Z: khi còn trống. Thử tạo `Thu-nghiem.txt`, lưu và đóng tệp. Để ứng dụng chạy, chờ kiểm tra hoặc nhấn **Kiểm tra ngay**. Thu nhỏ cửa sổ để tiếp tục đồng bộ.
- Tối đa 64 tệp ở cấp gốc, mỗi tệp tối đa 5 MiB. Hỗ trợ tên tiếng Việt dựng sẵn có phần mở rộng, tối đa 100 byte UTF-8. Chưa hỗ trợ thư mục con, đồng bộ thao tác xóa, ghép máy khác hoặc toàn bộ My Drive.
- Google Drive lưu các phiên bản riêng của ứng dụng dạng .bin. Giữ bản gốc riêng. Không chỉnh sửa cấu trúc dữ liệu này trên web. Xem [cách thiết lập và giới hạn](docs/workspace.md).

## [Tải HND CloudDrive Preview cho Windows x64 (.exe)](https://github.com/hduybr/HNDCloudDrive/releases/download/v0.1.0-dev.65/HNDCloudDrive-Preview-0.1.0-dev.65-win-x64-Setup.exe)

**Phiên bản:** 0.1.0-dev.65  
**Ngày giờ build:** 22:40:22 – 18/12/2026 (giờ Việt Nam)  
**Tác giả:** Hoàng Ngọc Duy

[Ghi chú phát hành](https://github.com/hduybr/HNDCloudDrive/releases/tag/v0.1.0-dev.65) · [Mã kiểm tra SHA-256](https://github.com/hduybr/HNDCloudDrive/releases/download/v0.1.0-dev.65/SHA256SUMS.txt) · [Tất cả phiên bản](https://github.com/hduybr/HNDCloudDrive/releases) · [Gửi góp ý](https://github.com/hduybr/HNDCloudDrive/issues/new)

> **Bản thử nghiệm — chỉ đọc thông tin Google Drive (metadata-only).** Bộ cài chưa ký số, chưa dành cho sử dụng chính thức. Giữ nguyên các tính năng bảo vệ của Windows. Chưa nghiệm thu Windows 11.

### Các tính năng có thể trải nghiệm

- Đăng nhập bằng cấu hình OAuth Desktop riêng hợp lệ, xem dung lượng Google Drive và duyệt thông tin tệp, thư mục.
- Kết nối lại bằng cấu hình OAuth đã lưu.
- Chuyển đổi Tiếng Việt (mặc định) và English trong Cài đặt.
- Thử ổ X: với dữ liệu mẫu không cần đăng nhập.

Bản thử chưa hỗ trợ tải nội dung tài liệu, tải tệp lên, sửa hoặc xóa dữ liệu Google Drive, gắn ổ Z: cá nhân hay đồng bộ hai chiều.

### Cài đặt hoặc cập nhật

1. Tải bộ cài Windows x64 ở trên và kiểm tra SHA-256.
2. Đóng HND CloudDrive Preview nếu đang mở.
3. Chạy bộ cài để cài mới hoặc cập nhật trực tiếp.
4. Mở **HND CloudDrive Preview** từ menu Start.

Cập nhật trực tiếp được thiết kế để giữ phiên đăng nhập đã lưu. Nếu quyền hết hạn, chọn **Đăng nhập Google** để kết nối lại. Gỡ tại Cài đặt Windows → Ứng dụng; lịch sử khôi phục tệp mẫu vẫn còn trên máy.

### Kiểm tra bộ cài

Mở PowerShell tại thư mục chứa bộ cài:

    Get-FileHash -Algorithm SHA256 -Path ".\HNDCloudDrive-Preview-0.1.0-dev.65-win-x64-Setup.exe"

Mã SHA-256 chính xác:

    f3e24e3523d10d975f6850606fc479ba1dbbcbd374a41fd5fece6a6478edf44b

Không chạy bộ cài nếu mã không trùng khớp. SHA-256 trùng khớp không thay thế việc xác minh chữ ký số.

### Hướng dẫn đăng nhập Google Drive

Bộ cài không tích hợp cấu hình OAuth dùng chung. Sử dụng dự án Google Cloud đáng tin cậy do bạn quản lý.

1. Bật Google Drive API và thiết lập Google Auth Platform. Nếu ứng dụng ở chế độ External – Testing, thêm tài khoản vào Test users.
2. Thiết lập quyền `https://www.googleapis.com/auth/drive.metadata.readonly` trong Data Access.
3. Tạo OAuth client loại **Desktop app** và tải tệp JSON.
4. Mở bản thử, chọn **Đăng nhập Google** và chọn JSON trong lần đầu.
5. Kiểm tra tên ứng dụng và quyền trên trình duyệt. Dừng nếu dự án không đúng hoặc quyền rộng hơn yêu cầu.
6. Quay lại ứng dụng để xem dung lượng và My Drive. Nhấp đúp thư mục để duyệt hoặc tệp để xem chi tiết.

Ứng dụng sử dụng trình duyệt hệ thống, PKCE, callback cục bộ và Windows DPAPI để bảo vệ cấu hình cùng phiên đăng nhập theo tài khoản Windows hiện tại. Quyền đọc metadata có thể bao phủ tài khoản. Mở lại hoặc làm mới không tự bật trình duyệt. Chọn **Đăng nhập Google** để kết nối lại.

**Quên phiên** xóa cấu hình và phiên lưu cục bộ, không xóa JSON gốc hoặc thu hồi quyền Google. Thu hồi riêng tại [Kết nối tài khoản Google](https://myaccount.google.com/connections).

Xem [hướng dẫn thiết lập và bảo mật Google Drive](https://github.com/hduybr/HNDCloudDrive/blob/v0.1.0-dev.65/docs/viewer.md).

### Thử ổ X: không cần đăng nhập

Chọn **Thử ổ X:** và bảo đảm X: chưa được sử dụng. Sửa tệp mẫu `X:\HND-test.txt`, lưu, đóng trình soạn thảo rồi nhấn **OK** để xem bản khôi phục trong History. Chỉ dùng dữ liệu mẫu.

Dev.65 bổ sung kiểm thử workspace dành cho lập trình viên (`--workspace-self-test`), sử dụng tệp mẫu, thư mục tạm, bản lưu không ghi đè, kiểm tra SHA và mô phỏng khôi phục khi mất xác nhận. Kiểm thử không truy cập Google Drive và không chứng minh khả năng đồng bộ chính thức hoặc sao lưu lâu dài.

### Giới hạn và lưu ý an toàn

Cả bốn kiểm thử chặn xóa đã đạt trên máy thử Windows 10. Nhánh Cloud Files dùng cho dữ liệu cá nhân vẫn yêu cầu Windows 11. Bản Full dùng WinFsp. Đã [thử đồng bộ hai chiều](docs/validation.md) bằng tệp mẫu trên Drive. Chưa nghiệm thu Windows 11. Không đưa tài liệu cá nhân vào ổ X: hoặc dùng bản thử làm nơi sao lưu duy nhất.

### Cập nhật và gửi góp ý

Theo dõi [GitHub Releases](https://github.com/hduybr/HNDCloudDrive/releases) và kiểm tra SHA-256 mỗi lần cập nhật. Gửi lỗi thông thường hoặc đề xuất tại [GitHub Issues](https://github.com/hduybr/HNDCloudDrive/issues/new), ghi rõ phiên bản, bản build Windows, kết quả mong đợi và bước tái hiện bằng dữ liệu mẫu.

Nếu phát hiện vấn đề bảo mật hoặc nguy cơ mất dữ liệu, làm theo [hướng dẫn báo lỗi riêng tư](SECURITY.md). Không đăng nhật ký nhạy cảm, tên tài khoản, tên hoặc ID tệp thật, OAuth JSON, mã xác thực, token, URL callback hay tài liệu cá nhân.

## Lệnh kiểm thử cho bản tự biên dịch từ mã nguồn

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

Tệp bị xóa ngay khi chưa kịp lưu phiên bản vẫn có thể mất thay đổi. Ổ X: chỉ dùng để thử khôi phục cục bộ.

## Tính năng của bản dành cho lập trình viên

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
