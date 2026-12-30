# Full · My Drive for Windows x64

**Google Drive · Microsoft OneDrive · Dropbox** — Chọn **Thêm tài khoản**, chọn dịch vụ và kiểm tra quyền trong trình duyệt. OneDrive và Dropbox dùng rclone. Thay đổi hoặc xóa tệp sẽ tác động lên dữ liệu đám mây. Chỉ đồng bộ ngoại tuyến toàn ổ khi bạn chủ động chọn và có đủ dung lượng. Với Dropbox, chỉ sao chép liên kết chia sẻ đã có. Nếu chưa có, mở Dropbox trên web để tạo liên kết và kiểm tra quyền.

## [Tải HND CloudDrive Full dev.97 cho Windows x64](https://github.com/hduybr/HNDCloudDrive/releases/download/v0.1.0-dev.97/HNDCloudDrive-Full-0.1.0-dev.97-win-x64-Setup.exe)

**Thử nghiệm, chưa ký số.** [Ghi chú và giờ build](https://github.com/hduybr/HNDCloudDrive/releases/tag/v0.1.0-dev.97) · [SHA-256](https://github.com/hduybr/HNDCloudDrive/releases/download/v0.1.0-dev.97/SHA256SUMS.txt)

**Lưu ý về dev.98 chưa phát hành.** Gói kiểm thử dựng từ mã nguồn ở chế độ `user-configured` không chứa cấu hình OAuth của dev.97 và không thay thế bộ cài chính thức cho người dùng hiện tại. Đăng nhập lại một ổ đã có dùng đúng OAuth client lưu trong hồ sơ ổ. Với một tài khoản mới, bản tự biên dịch có thể cần tệp JSON của Desktop client. Không thay client trong hồ sơ hiện có: refresh token được cấp cho client ban đầu. Ứng dụng tự làm mới phiên nếu Google còn cho phép; thu hồi quyền, chính sách quản trị hoặc hết hạn quyền có thể buộc người dùng xác thực lại. Lỗi mạng không có nghĩa là cần đăng xuất. [Kiểm tra OAuth trước khi phát hành](google-oauth-reconnect-release-checklist.vi.md).

**Nếu đã đăng nhập lại mà ổ vẫn chờ phục hồi:** Với ổ không có thay đổi đang chờ, ứng dụng có thể gắn lại bằng phiên mới. Nếu tiến trình cũ còn tệp mở hoặc dữ liệu chờ tải lên, ứng dụng giữ tiến trình đó thay vì ngắt cưỡng bức. Đóng tệp, giữ bản sao độc lập cho nội dung chưa tải lên, rồi mở **Hướng dẫn khôi phục ổ…** ở menu của ổ. **Mở bản trên máy** có thể giúp đối chiếu nhưng không bảo đảm chứa đủ mọi thay đổi đang chờ. Không xóa bộ đệm, hồ sơ hoặc buộc dừng tiến trình. Nếu ổ vẫn chưa phục hồi thì cần kiểm tra riêng; đăng nhập thành công chưa có nghĩa là đồng bộ xong. Nếu chỉ ổ dùng chung ở chế độ đọc còn giữ phiên cũ, đóng tệp của ổ đó, ngắt riêng ổ dùng chung này rồi mở lại từ My Drive đã kết nối đúng tài khoản; không ngắt các ổ của tài khoản khác. Nếu OAuth client của dự án bị từ chối, chủ dự án cần sửa cấu hình; đăng nhập lại nhiều lần không giải quyết được lỗi này.

- Nhấp chuột phải vào ổ HND để thêm tài khoản. Với một tệp hoặc thư mục đã tải lên My Drive, chọn **Sao chép liên kết đám mây** hoặc **Mở trên web để chia sẻ**. Trên Windows 11, hãy xem **Hiển thị thêm tùy chọn**. Sao chép không cấp quyền. Kiểm tra tài khoản, người nhận và quyền trên Google trước khi chia sẻ. Cần có mạng và đường dẫn xác định được duy nhất. Chưa hỗ trợ ổ chỉ đọc và lối tắt.
- Trong This PC, mỗi ổ hiển thị email Google. Tên dài có thể bị rút gọn. RO đánh dấu ổ chỉ đọc. Hãy che email trước khi chia sẻ ảnh màn hình.
- Bấm lá cờ cạnh HND CloudDrive để chọn Việt Nam, English, 简体中文, 日本語 hoặc 한국어. Ứng dụng nhớ lựa chọn theo tài khoản Windows. Hộp thoại hệ thống và bộ cài dùng ngôn ngữ riêng.
- Đóng Workspace sau khi đồng bộ xong để nhường Z:. Cài Full, cho phép cài WinFsp nếu cần. Chọn **Thêm tài khoản → Google Drive** và chọn tài khoản trong trình duyệt. Bộ cài chính thức dev.97 đã tích hợp OAuth Desktop, không cần tệp JSON. Google chưa xác minh ứng dụng. Nếu Google cảnh báo hoặc chặn truy cập, hãy dừng và chờ phê duyệt. Quyền `drive` cho phép xem, tạo, sửa và xóa tệp trên Drive. Chỉ tiếp tục nếu bạn tin tưởng dự án và bộ cài.
- My Drive ưu tiên ổ Z: và chọn chữ cái trống tiếp theo nếu Z: đang bận khi thêm tài khoản. Chọn **+ Thêm tài khoản** để gắn thêm Y: hoặc chữ cái còn trống. Hỗ trợ thư mục con và đồng bộ theo nhu cầu, bỏ mức 64 tệp và 5 MiB của Workspace. Tài liệu Google mở bằng liên kết. Hạn mức Google và dung lượng đệm trên máy vẫn áp dụng.
- **Xóa hoặc sửa tệp trong ổ sẽ thay đổi dữ liệu thật trên Drive.** Thử trên bản sao và giữ bản sao lưu riêng. Nút × thu nhỏ ứng dụng. Khi cài thủ công, đóng tệp, chờ tải lên xong rồi chọn **Thoát ứng dụng**. Workspace và Viewer là các bản riêng.
- **Cập nhật từ dev.96.** Bấm biểu tượng HND → **Kiểm tra cập nhật**. Ứng dụng kiểm tra GitHub Releases khi mở và mỗi 24 giờ trong lúc chạy. Yêu cầu web này không kèm token tài khoản, email hay tên tệp. Chấm đỏ báo có bản thử Windows x64 mới trong nhánh 0.1.0-dev.
- Chọn **Để sau** để tiếp tục làm việc. Khi muốn nâng cấp, đóng tệp rồi chọn **Cập nhật ngay**. Ứng dụng đối chiếu SHA-256 với GitHub và SHA256SUMS.txt trước khi thoát và mở trình cài đặt có xác nhận. Nếu đang đồng bộ, đăng nhập hoặc có tệp đang mở, hãy chờ xong rồi thử lại. SHA-256 kiểm tra tính toàn vẹn của bản tải. Bản thử vẫn chưa ký số. Giữ nguyên bảo vệ Windows. Các bản cũ cần nâng cấp thủ công một lần.

## Tệp gần đây và tệp ghim trong dev.97

- **Mở tệp khi mất mạng.** Khi ổ đã rảnh, ứng dụng có thể chuyển sang bản trên máy và xác minh lại tài khoản trong nền. Muốn chắc chắn có một bản trước khi đi, nhấp phải vào tệp trên ổ trực tuyến và chọn **Luôn giữ trên thiết bị**. Dùng **Giải phóng dung lượng** để bỏ bản ghim đã lưu an toàn. Khi ổ hệ thống còn dưới 5 GiB, ứng dụng tạm dừng lưu tự động nội dung đọc mới và ưu tiên chế độ chỉ đọc ngoại tuyến.
- **Bản sửa ngoại tuyến.** Khi kết nối lại, ứng dụng lưu thay đổi của các tệp được theo dõi thành bản riêng có chữ **HND offline** ở thư mục gốc tài khoản. Bản gốc vẫn được giữ. Tệp mới, đổi tên hoặc xóa cần đối chiếu thủ công qua **Mở bản trên máy**. Hãy thử trước với bản sao và giữ bản sao lưu riêng.

Ứng dụng dùng bản lưu theo từng tài khoản trên máy Windows này. Khi mất mạng, hãy đóng tệp đang mở và chờ ổ chuyển trạng thái. HND kiểm tra tín hiệu mạng của Windows và kết nối tới nhà cung cấp. Ổ chỉ chuyển khi không còn ghi dở. HND thử xác minh lại trong nền khi có mạng. Lỗi đăng nhập hoặc giới hạn yêu cầu của nhà cung cấp có thể cần xử lý riêng.

Chỉ các tệp thường đã tải đủ và còn trong bộ đệm mới có thể xuất hiện. Các lối tắt, tài liệu chỉ mở trên web và ổ dùng chung không thuộc chế độ này. Một tệp đã từng mở có thể chỉ tải một phần. Bản ghim là ảnh chụp nội dung lúc ghim. Nếu tệp trên đám mây đã thay đổi, hãy đối chiếu bản sửa trước khi giải phóng và ghim lại. Thao tác giải phóng chỉ bỏ bản sao ngoại tuyến, bộ đệm đọc tạm có thể còn giữ dữ liệu.

| Dung lượng còn trống khi gắn ổ | Mức đệm đọc tự động dự kiến cho các ổ chính |
| --- | --- |
| Dưới 5 GiB | Tạm dừng lưu nội dung đọc mới |
| Từ 5 đến dưới 20 GiB | 1 GiB |
| Từ 20 đến dưới 50 GiB | 3 GiB |
| Từ 50 đến dưới 100 GiB | 5 GiB |
| Từ 100 GiB | 10 GiB |

Mức trên là mục tiêu chia theo số tài khoản lúc gắn ổ. Hạn mức thực tế có thể khác do các bộ đệm cũ, tệp đang dùng, tệp chờ ghi, tệp ghim và bản làm việc ngoại tuyến. Việc ghim thủ công cần chừa ít nhất 1 GiB. Trong chế độ có thể chỉnh sửa, HND ưu tiên sao chép các tệp gần đây trong phạm vi nửa hạn mức của ổ. Ổ có thể chỉ hiện một phần cây thư mục. Dữ liệu trên máy chiếm dung lượng thật và không được ứng dụng mã hóa riêng.

Khi mạng trở lại, HND kiểm tra đúng tài khoản trước khi tải bản sửa lên. HND đọc lại bản riêng để kiểm tra SHA-256. Bước này dùng thêm băng thông. Nếu khôi phục chưa xong, giữ nguyên dữ liệu cục bộ và đóng tệp để HND thử lại. Dùng **Mở bản trên máy** để đối chiếu tệp ghim, bản sửa và các tệp tự tạo. Không sửa trực tiếp thư mục dữ liệu của ứng dụng. Giữ bản sao dự phòng trước khi gỡ ứng dụng.

Hai lệnh **Đồng bộ ngay** và **Tự đồng bộ** tiếp tục dùng thư mục ngoại tuyến toàn tài khoản riêng. Việc ghim một tệp không bật các lệnh này.

## Cài đặt và sử dụng

1. Windows 10 x64 từ build 19041 hoặc Windows 11 x64. Dùng PowerShell `Get-FileHash -Algorithm SHA256 .\HNDCloudDrive-Full-0.1.0-dev.97-win-x64-Setup.exe` rồi đối chiếu SHA256SUMS.txt. Giữ nguyên bảo vệ Windows. Bộ cài cần Internet và quyền quản trị nếu phải cài WinFsp. Có thể cài [WinFsp](https://winfsp.dev/) trước.
2. Với bộ cài chính thức, xem **Quyền riêng tư** rồi bấm **Đăng nhập Google**. Chỉ với bản tự biên dịch chưa tích hợp OAuth, bạn cần bật Google Drive API trong dự án của bạn. Cấu hình Google Auth Platform, thêm phạm vi `https://www.googleapis.com/auth/drive`, tạo OAuth Desktop app và tải JSON. Khi dự án đang Testing, thêm từng tài khoản trong Audience → Test users. Lỗi 403 cũng có thể do chính sách quản trị. Không gửi JSON hoặc mã xác thực trong Issues.
3. Chọn đúng tài khoản trong trình duyệt. Không chọn một tài khoản khác để thay thế phiên hết hạn. Trên dev.98, khi ứng dụng yêu cầu xác thực lại, nhấp phải đúng ổ My Drive rồi chọn **Đăng nhập lại Google…**. Chọn lại tài khoản cũ trong trình duyệt; nếu chọn nhầm hoặc hủy, ổ và bộ đệm cũ không bị thay thế. Trên dev.97 chưa có nút này: dùng **Thêm tài khoản** và chọn lại đúng tài khoản cũ. Mỗi người dùng Windows có phiên và thư mục đệm riêng cho từng tài khoản Google.
4. Nhấp đúp biểu tượng để mở ổ. Nhấn chuột phải hoặc chọn **⋯** để mở menu theo ổ. Ổ đã có người dùng sẽ không bị ghi đè. Khi mất mạng, một số dữ liệu đã lưu đệm có thể còn đọc được. Mở lại ứng dụng cần mạng để xác minh tài khoản. Có thể chọn tự chạy khi vào Windows trong bộ cài.
5. Chưa có chức năng tự gộp khi nhiều người cùng sửa. Không di chuyển tệp giữa hai tài khoản nếu chỉ muốn sao chép. Không xóa thư mục đệm khi còn tệp chờ tải. Khi gỡ, ứng dụng giữ dữ liệu cục bộ để phục hồi. Thu hồi quyền tại [Google](https://myaccount.google.com/connections) sau khi đối chiếu các bản đã tải lên.

## Thao tác nhanh

- Nhấn icon HND góc trên trái để thêm tài khoản, xem chính sách hoặc **Thoát ứng dụng**. Nút × thu nhỏ cửa sổ để tiếp tục chạy nền. **Giới thiệu** hiển thị tác giả, phiên bản, số build và ngày giờ Việt Nam.
- Nhấn dòng trạng thái phía dưới để xem chi tiết. Thông tin dung lượng lấy từ Google theo đúng tài khoản, cập nhật định kỳ khoảng 5 phút. Google có thể tính cả Gmail và Google Photos hoặc dùng hạn mức chung của tổ chức. Thanh trống khi Google chưa trả về hạn mức hữu hạn.
- Mỗi trang có tối đa hai ổ. Dùng bánh xe, nút chuyển trang, Page Up hoặc Page Down để xem các ổ tiếp theo. Dùng Tab hoặc phím mũi tên để chọn, Enter để mở, Shift+F10 để mở menu, Esc để đóng menu.
- Ổ dùng chung chỉ có thao tác mở và ngắt. Các thay đổi trên ổ My Drive trực tuyến ảnh hưởng trực tiếp đến Drive.

## Dùng ngoại tuyến và bộ nhớ dùng chung

- Nhấn chuột phải vào ổ tài khoản rồi chọn **Mục dùng chung…**. Chọn *Được chia sẻ với tôi* hoặc tên bộ nhớ dùng chung. Một ổ chỉ đọc sẽ xuất hiện ở ký tự còn trống. Nhấn chuột phải vào ổ này rồi chọn **Ngắt ổ đĩa** để đóng. Sau khi mở lại ứng dụng, hãy chọn lại mục cần dùng.
- Chọn My Drive rồi **Đồng bộ ngay** khi đang có mạng. Bước này tải toàn bộ tệp thông thường đủ điều kiện trong My Drive, có thể tốn nhiều thời gian, băng thông và dung lượng. Không tải tài liệu gốc của Google, lối tắt và một số tệp tạm của Windows. Phép tính dung lượng chỉ là ước tính. Dự phòng thêm chỗ cho tệp tải tạm và bản cũ.
- Khi hoàn tất, chọn **Mở thư mục ngoại tuyến**. Bạn có thể sửa bản này khi mất mạng. Khi có mạng, đóng tệp, chờ ổ trực tuyến tải lên xong rồi chọn lại **Đồng bộ ngay**. Hãy để ứng dụng chạy đến khi có kết quả. Tránh chỉnh sửa trên cả hai phía khi đang chạy. Không chép dữ liệu riêng khác vào đây vì lần đồng bộ tiếp theo sẽ tải chúng lên Drive.
- **Tự đồng bộ** mặc định tắt. Khi tạo xong bản ngoại tuyến, nhấn chuột phải vào đúng ổ My Drive rồi chọn **Tự đồng bộ**. Chọn **Có** để bật, **Không** để tắt hoặc **Hủy** để giữ nguyên. Tùy chọn được lưu riêng cho từng tài khoản. Khi mở lại ứng dụng, lần kiểm tra đầu tiên có thể bắt đầu sau một phút. Sau mỗi lần hoàn tất, ứng dụng chờ 5 phút. Ổ phải được gắn và không còn tệp chờ tải lên. Mỗi lần có thể phải quét toàn bộ cây thư mục, tốn băng thông và hạn mức Google. Chỉ một tài khoản đồng bộ ngoại tuyến tại một thời điểm. Nếu gặp tệp đang mở để ghi hoặc vừa sửa, ứng dụng thử lại sau một phút. Kiểm tra này không ngăn việc sửa tệp sau khi quá trình đã bắt đầu.
- Nếu hai bên cùng thay đổi giữa hai lần đồng bộ, kiểm tra các bản có đuôi .conflict1 và .conflict2 để chọn nội dung cần giữ. Bảo vệ này chỉ áp dụng cho bản ngoại tuyến. Thao tác trực tiếp trong Z: hoặc Y: vẫn có thể ghi đè phiên bản của người khác.
- Từ dev.75, cả đồng bộ thủ công và tự động đều kiểm tra tệp đang mở để ghi. Hãy đóng trình soạn thảo rồi thử lại. Ứng dụng kiểm tra đường dẫn trùng, xung đột giữa tên tệp và thư mục, cùng dung lượng cần tải. Dung lượng trống của ổ cứng vẫn cần dư cho các bản cũ.
- Nếu tất cả tệp đã đồng bộ trước đó đều thay đổi ở một phía, quá trình có thể dừng để tránh ghi đè hàng loạt. Điều này cũng áp dụng khi chỉ có một tệp. Hãy sao lưu riêng các bản đang có và đối chiếu hai bên. Không ép đồng bộ hoặc xóa lịch sử để bỏ qua cảnh báo.
- Khi phát hiện xóa, kể cả do đổi tên hoặc di chuyển, quy trình ngoại tuyến được cấu hình dừng. Kiểm tra hai bên và khôi phục đường dẫn thiếu trước khi thử lại. Nếu phải tạo lại cặp, thoát ứng dụng, sao lưu cả thư mục tài khoản bên trong `%LOCALAPPDATA%\HNDCloudDrive-Full\offline` sang nơi an toàn, chuyển thư mục đó ra khỏi vùng ngoại tuyến và đồng bộ lại từ đầu. Đối chiếu thủ công những sửa đổi chưa tải lên. Không xóa riêng thư mục state. Bản cũ và lần tải dở có thể nằm trong history-* và incomplete-*.
- Khi cài đặt, có thể chọn khởi động cùng Windows. Sau lần cấp quyền đầu tiên, ứng dụng dùng lại phiên đã lưu và thử lại khi mạng lỗi. Chế độ Testing của dự án OAuth ngoài tổ chức thường giới hạn phiên Drive trong 7 ngày. Production không loại bỏ lần cấp quyền đầu tiên, yêu cầu bảo mật hoặc việc cấp lại quyền đã hết hạn hay bị thu hồi. Xem [điều kiện của Google](https://developers.google.com/identity/protocols/oauth2#expiration) và [chính sách quyền riêng tư](https://hduybr.github.io/HNDCloudDrive/privacy.html).

## Scope and operation

My Drive letters reconnect on launch. Shared with me and Shared drives use separate, temporary read-only letters. Photos and Computers are outside the mounted root. Google-native documents appear as browser shortcuts where supported. Duplicate Drive names or Windows-incompatible paths may not map one-to-one.

The optional offline folder is a separate rclone bisync pair for ordinary My Drive files. It excludes native Google files, shortcuts and selected Windows metadata and temporary files. Initial resync requires a new empty local directory. After a successful initial copy, automatic runs are optional per account. Select Tự đồng bộ… and Yes to enable or No to disable. The first check after restart waits one minute. Subsequent runs wait five minutes after completion, require a mounted idle drive, and can scan the entire tree. A recent local save or open writer defers the run. This check cannot prevent a subsequent edit. Later runs use saved listings with conflict numbering, a zero-percent deletion guard and a local history folder. Renames and deletions can block reconciliation. Restore missing paths or move the entire account pair to a safe backup location before starting fresh. Keep local backups and reserve disk space for history. Never edit the pair while syncing. Only put data intended for upload in the offline My Drive folder. The online mount remains live and does not provide this conflict protection.

Writes are cached and uploaded after close. Listing changes are polled, so allow time for a second device to see edits. Deletes use the Drive trash option where available. This is a live filesystem with no undelete guarantee or conflict merger. Keep separate backups. Local storage must accommodate pending writes. Cached content can be evicted and is not a complete offline copy. No custom count or file-size cap is applied. Google limits, disk space and Windows path constraints remain.

OAuth uses a system browser, PKCE and loopback callback. Saved user profiles including refresh tokens use Windows DPAPI. A hash of the verified account ID separates cache roots. The signed-in Windows user and local administrators must be trusted. File cache contents are not DPAPI encrypted. The hash-checked mount process receives configuration via its environment, uses an in-memory rclone configuration and a randomly authenticated loopback control port per mount. Avoid sharing process dumps. Profile data remains under %LOCALAPPDATA%\\HNDCloudDrive-Full after uninstall. Sessions can expire or be revoked. The official Windows installer embeds a dedicated public Desktop client. Its client ID and native client secret can be extracted. They cannot grant access without user authorization. No account, token, cache or private development client is bundled. The repository contains no production client values. Existing accounts retain their original credentials until explicitly reauthorized.

## Build

Use Windows x64, Go 1.27.5 and Inno Setup 6 in a clean checkout. Run `powershell -NoProfile -File .\packaging\build-full.ps1`. The build uses github.com/akavel/rsrc v0.10.2 to embed the Windows app icon. The script checks archive and executable SHA-256 for [rclone v1.76.1](https://github.com/rclone/rclone/releases/tag/v1.76.1). Its upstream README and license are installed alongside the executable. Interactive Setup downloads [WinFsp 2.2](https://github.com/winfsp/winfsp/releases/tag/v2.2) if necessary with a pinned SHA-256. Silent installation requires the driver first. For diagnostics, share the version, OS, status and steps using invented filenames only.

The default build prompts for your own OAuth Desktop JSON on first use. For a distributable build, provide -PublicDesktopJson with the absolute path of a dedicated native Desktop client file outside the checkout. Never use a web client or a private developer credential. The build extracts only the two client fields through a temporary Go overlay. BUILD.txt records integrated-desktop or user-configured.

## Optional Windows signing

For a signed build, install the trusted code signing certificate under CurrentUser\My with access to its private key. Put the Windows SDK SignTool on PATH. Pass both `-SigningThumbprint` and `-TimestampUrl` (the provider’s HTTPS RFC 3161 endpoint) to `packaging/build-full.ps1`. SignTool uses SHA-256 for the file and timestamp. The build verifies the signer, trust and timestamp on the app before packaging and again on Setup before checksumming. With neither parameter it produces an unsigned preview. Check the mode in BUILD.txt. Never commit private keys.

## Microsoft OneDrive

Microsoft Graph can limit requests (HTTP 429) even after a successful browser sign-in. Leave the app open until the retry time shown in the status line. Sign-in and retries run in the background. You can continue to use connected drives. Exiting the app cancels a pending sign-in. If the session expires, try signing in later. Other accounts with automatic offline sync enabled keep their scheduled checks while you wait.

Choose **Thêm tài khoản → Microsoft OneDrive**. Microsoft displays the shared rclone client. Verify the app and account before granting access. The requested delegated scopes are User.Read, Files.ReadWrite and offline_access. This allows reading your profile, changing and deleting your files, and renewing authorization in the background. Organization policies may block consent. No app password or client secret is requested. Microsoft privacy information is at https://privacy.microsoft.com/privacystatement.

Each account keeps a separate Windows DPAPI profile, cache and offline working tree. A short-lived encrypted rclone config is used for token renewal. Drive identity is checked against Microsoft Graph. The default OneDrive is supported, excluding SharePoint site selection and shared libraries. The displayed email can appear in Explorer screenshots. Use sample files and wait for pending writes before disconnecting. Initial offline synchronization is opt-in and downloads the drive contents. Enable automatic sync only after an initial sync and backup.

In Explorer, copy a cloud link or open the item in a browser to manage access. Links are existing web URLs, not new permissions. Check who can already access them. Revoke the rclone grant in Microsoft account settings if needed. This can affect other tools using the same grant.

## Dropbox preview

Use **Add account → Dropbox** and review the rclone authorization screen. This preview uses the bundled rclone OAuth client. Access includes reading and changing files, including deletion. Revoke the grant in Dropbox connected apps if needed. Revoking a shared grant may also affect other rclone connections. Never send an access token or password to the project.

A verified account ID separates each protected profile, drive cache and offline copy. Team space usage may be unavailable. Offline sync is a full copy when explicitly enabled. Start with test data. Email labels appear in This PC. Existing shared links may grant access to anyone holding the link. Copy requires a unique direct link to the selected item. If unavailable, review sharing on dropbox.com.