# HND CloudDrive Full: nghiệm thu đăng nhập lại Google Drive và chuẩn bị phát hành

Áp dụng cho bản sửa tiếp theo sau Full dev.97 (nhánh sửa lỗi đăng nhập lại). Đây là **danh sách điều kiện cần kiểm chứng**, không phải biên bản cho biết bản sửa đã vượt qua kiểm thử hoặc đã được Google phê duyệt.

## 1. Kịch bản tái hiện và giới hạn kết luận

- Kịch bản nghiệm thu: trên Windows với hai ổ Google Drive A/B, làm hết hiệu lực hoặc thu hồi thử grant của từng tài khoản. Kiểm tra khả năng đăng nhập lại độc lập và xác nhận Dropbox/OneDrive không bị ảnh hưởng. Đây là kịch bản cần thực hiện, không phải kết quả đã xác nhận từ một máy hay tài khoản cụ thể.
- [Hướng dẫn Full](full.md) và [README dự án](https://github.com/hduybr/HNDCloudDrive) của dev.97 mô tả bộ cài có OAuth Desktop riêng cho Google Drive, dùng phạm vi `https://www.googleapis.com/auth/drive` và đang chờ Google xét duyệt tại thời điểm phát hành đó. Không suy đoán trạng thái Console hiện nay từ tài liệu cũ.
- Dev.97 có đường gián tiếp để cấp quyền lại: **Thêm tài khoản**, rồi chọn chính tài khoản Google cũ. Mục tiêu bản sửa là làm thao tác đăng nhập lại từng tài khoản dễ tìm hơn và không gây nhầm ổ.
- Nguyên nhân mất phiên phải được xác nhận riêng cho từng trường hợp bằng lỗi OAuth/API đã phân loại, thời điểm cấp quyền và trạng thái của đúng dự án OAuth. Việc phải đăng nhập lại không đủ để kết luận Google đã từ chối ứng dụng hoặc có vấn đề thanh toán. Tài liệu này không phải biên bản xác minh Console, tài khoản hay tài chính.

### Vì sao có thể phải đăng nhập lại?

Theo [Google: quản lý đối tượng sử dụng ứng dụng và trạng thái phát hành](https://support.google.com/cloud/answer/15549945), dự án OAuth **External + Testing** khi yêu cầu quyền Google Drive có thời hạn cấp quyền và refresh token là 7 ngày kể từ lúc cấp. Ngoại lệ chỉ xin các quyền nhận dạng cơ bản (ví dụ tên, email, hồ sơ) không áp dụng cho yêu cầu quyền toàn Drive. Cần kiểm tra đúng dự án, trạng thái Audience và thời gian được cấp quyền trước khi kết luận đây là nguyên nhân. Không phải mọi ứng dụng Google cứ 7 ngày lại cần đăng nhập.

Lỗi refresh token `invalid_grant` cũng có thể xuất hiện khi người dùng thu hồi quyền hoặc vì các nguyên nhân khác. Token truy cập hết hạn thông thường phải được làm mới; không nên tự động yêu cầu đăng nhập chỉ vì access token hết hạn. Xem [các trường hợp refresh token hết hiệu lực](https://developers.google.com/identity/protocols/oauth2#expiration).

## 2. Đăng nhập lại đúng tài khoản

Dành cho người dùng Full, không áp dụng lẫn với Viewer hoặc Workspace (các bản có phạm vi quyền và cách sử dụng khác nhau).

1. Kiểm tra nhãn tài khoản gắn với ổ cần nối lại. Nếu còn tệp đang mở hoặc dữ liệu chờ tải lên, giữ nguyên thư mục đệm và các bản sao cục bộ; không xóa tài khoản hoặc ổ để thử sửa.
2. Trên dev.97, theo hướng dẫn hiện hành, vào **Thêm tài khoản → Google Drive** và chọn lại đúng tài khoản cũ. Nếu phiên bản mới đã có nút **Đăng nhập lại** và vượt qua các kiểm tra bên dưới, ưu tiên nút gắn với tài khoản/ổ bị lỗi.
3. Trình duyệt hệ thống phải mở trang đăng nhập Google thật. Kiểm tra tên ứng dụng, dự án và phạm vi quyền xin cấp. Bộ cài Full chính thức không cần nhập OAuth JSON từ bên ngoài; bản tự biên dịch không tích hợp OAuth có hướng dẫn riêng trong [docs/full.md](full.md).
4. Chỉ cấp quyền cho đúng tài khoản của ổ đã chọn. Nếu xuất hiện cảnh báo ứng dụng chưa xác minh hoặc bị Google chặn, dừng theo hướng dẫn Full và xử lý nguyên nhân; không bỏ qua cảnh báo, không vô hiệu hóa bảo vệ của Windows hay chính sách Google Workspace.
5. Sau khi trở lại ứng dụng, kiểm tra đúng tài khoản, ổ gắn lại đúng vị trí và mở được tệp mẫu không quan trọng. Không tiếp tục thao tác đồng bộ thay đổi dữ liệu nếu chưa xác nhận đúng tài khoản. Nếu chọn nhầm tài khoản hoặc hủy đăng nhập, ứng dụng phải bảo toàn các ổ hiện có và dữ liệu chờ.

## 3. Kiểm tra cần thực hiện bởi chủ dự án Google Cloud

Mở [Google Auth Platform](https://console.cloud.google.com/auth/overview) **bằng tài khoản chủ dự án hoặc tài khoản có quyền quản lý đúng dự án chứa OAuth Desktop client của Full**. Không tạo dự án mới hay dùng OAuth client của Workspace để thay thế trong lúc chẩn đoán.

| Mục | Bằng chứng cần thu |
| --- | --- |
| Project | Project được chọn chính là dự án sử dụng cho Desktop client của Full. |
| Audience | External/Internal (hoặc chế độ phù hợp), Publishing status Testing/In production và điều kiện cấp quyền của các tài khoản thử nghiệm. Không công bố địa chỉ tài khoản thử nghiệm. |
| Clients | Đây là Desktop client đúng của ứng dụng, không phải Web/iOS/Android client. Đối chiếu cục bộ, không sao chép OAuth JSON hoặc thông tin bí mật vào biên bản. |
| Data Access | Quyền khai báo khớp quyền thực tế mà chương trình xin; `drive` là phạm vi restricted. Xem [phân loại các quyền Drive](https://developers.google.com/workspace/drive/api/guides/api-specific-auth). |
| Verification Center | Trạng thái của review, các việc còn yêu cầu thực hiện và phạm vi được duyệt. Kiểm tra liên hệ nhà phát triển nếu Google chờ phản hồi. |
| APIs & Services | Google Drive API đã bật; phân biệt sự cố quota/chính sách với lỗi quyền. |

Để lưu biên bản chỉ cần ghi trạng thái và thời điểm quan sát, không ghi token, mã ủy quyền, thông tin hồi đáp chứa mã, OAuth JSON, bí mật client, tên tài khoản hoặc thông tin thanh toán.

Đối với phát hành rộng rãi dùng quyền `drive`, cần đáp ứng các yêu cầu [xác minh phạm vi restricted](https://developers.google.com/identity/protocols/oauth2/production-readiness/restricted-scope-verification): khai báo ứng dụng, trang chủ, chính sách riêng tư, xác thực miền nếu được yêu cầu, giải trình phạm vi quyền và video trình diễn. Đối chiếu chính sách dữ liệu, xác định có truyền/xử lý dữ liệu hạn chế qua máy chủ bên thứ ba hay không và thực hiện đánh giá bảo mật khi Google yêu cầu. Không kết luận phải trả phí đánh giá hay được miễn khi chưa xác nhận kiến trúc thực tế và yêu cầu của Google. Chuyển sang **In production** không phải là đã qua xác minh. Quyền `drive.file` chỉ cấp quyền đối với các tệp được ứng dụng tạo hoặc được người dùng cho phép cụ thể; không thể coi đó là quyền tương đương việc gắn toàn bộ ổ Drive.

Nếu gặp tài khoản cơ quan/trường bị từ chối do chính sách quản trị, chủ tài khoản cần làm việc với quản trị viên Google Workspace; thay đổi trạng thái của dự án OAuth không tự động giải quyết chính sách tổ chức.

### Kiểm tra tài chính chỉ khi có căn cứ cần đối chiếu

Nếu có thông báo Google Cloud Billing hoặc cần xác nhận dư nợ, vào [Billing](https://console.cloud.google.com/billing) → chọn tài khoản thanh toán gắn với dự án → **Transactions** hoặc **Payment status** (tùy loại tài khoản), kiểm tra kỳ hóa đơn và trạng thái thanh toán. Không cung cấp số thẻ hoặc thông tin ngân hàng. Xem [hướng dẫn kiểm tra chứng từ và hóa đơn](https://docs.cloud.google.com/billing/docs/how-to/get-invoice).

[Standard Tier của Google Workspace APIs](https://developers.google.com/workspace/guides/quota-usage-tiers) có giới hạn sử dụng miễn phí, không bắt buộc liên kết Cloud Billing để bắt đầu. Các gói sử dụng mở rộng, quota, phí đánh giá bảo mật (nếu có) và quy trình xét duyệt OAuth là các vấn đề riêng. Không yêu cầu bật thanh toán chỉ để sửa nút đăng nhập lại.

## 4. Checklist nghiệm thu trước phát hành

Dùng hai tài khoản Google đã được phép thử nghiệm A/B, dữ liệu mẫu không chứa thông tin thật, một profile Windows kiểm thử và ổ đĩa có đủ dung lượng. Đánh dấu sau khi quan sát thực tế; các ô chưa tích nghĩa là chưa có kết quả xác nhận trong tài liệu này.

### Xác thực và khôi phục phiên

- [ ] Khi phiên A bị thu hồi hoặc hết hiệu lực, trạng thái và thông báo chỉ rõ A cần nối lại. Có nút/đường dẫn rõ ràng để nối lại A, không phải tháo ổ B.
- [ ] Khi access token hết hạn nhưng refresh token còn hiệu lực, gia hạn tự động không cần mở trình duyệt. Lỗi mạng, `429` hoặc lỗi dịch vụ tạm thời phải được phân loại và có cách thử lại; không ép đăng nhập trong vòng lặp. Chỉ các lỗi quyền thực sự mới yêu cầu người dùng xác thực hoặc xử lý quyền.
- [ ] OAuth Desktop mở trình duyệt hệ thống, dùng PKCE, kiểm tra state, nhận callback loopback trên cùng máy; không lộ token/mã ủy quyền trong log, không lưu client JSON hay token vào Git. Phiên bảo vệ bằng cơ chế dành cho người dùng Windows hiện tại. Xem [Desktop OAuth](https://developers.google.com/identity/protocols/oauth2/native-app).
- [ ] Tái cấp quyền thành công cho chính A, kiểm đúng chủ tài khoản trước khi thay phiên; A trở lại đúng ký tự ổ, B vẫn nguyên. Kiểm tra refresh token không bị thay bằng rỗng khi phản hồi làm mới không trả token mới.
- [ ] Hủy, từ chối, chọn nhầm tài khoản, callback thiếu/sai hoặc callback lỗi: giữ nguyên cấu hình A/B, không đổi ánh xạ ổ, không tự tạo tài khoản khác để thay A, không ghi đè hoặc xóa dữ liệu cục bộ/chờ tải lên.
- [ ] Lặp lại cho B, và kiểm tra khi cả A/B mất quyền. Kiểm tra sau khi khởi động lại chương trình và sau khi đăng nhập lại Windows. Mỗi tài khoản giữ trạng thái riêng.
- [ ] Không dựa vào việc ổ hiện trong Explorer để kết luận đã đồng bộ: mở/đọc tệp mẫu đúng tài khoản, kiểm tra trạng thái và tệp chờ. Nếu kiểm tra ghi, thực hiện trên dữ liệu thử nghiệm tạo riêng và kiểm tra kết quả hai phía, không dùng tệp cá nhân.
- [ ] Dropbox và OneDrive vẫn hoạt động. Kiểm tra đăng nhập lại Google không làm thay đổi token, thư mục đệm, cấu hình hoặc ánh xạ ổ của hai nhà cung cấp này.
- [ ] Không xóa dữ liệu đang chờ, không tự ghi đè bản cloud thay đổi và không thực hiện xóa đồng bộ khi quyền hoặc mạng chưa xác nhận. Kiểm thử mất điện/thoát app và thử lại với bản sao.

### Đóng gói và phát hành

- [ ] Chạy các bộ kiểm thử hồi quy, kiểm thử trên máy Windows và kiểm tra bằng chính giao diện người dùng. Ghi phiên bản, môi trường, kịch bản, kết quả pass/fail/blocked rõ ràng; test giả lập không thay thế test OAuth và ổ thật.
- [ ] Nếu Google yêu cầu xác minh và chưa xác nhận hoàn thành, chỉ công bố đúng phạm vi bản preview đã kiểm thử; không ghi Google đã duyệt hoặc ứng dụng sẵn sàng dùng rộng rãi. Xác minh OAuth và phát hành mã nguồn trên GitHub là hai quy trình riêng.
- [ ] Giữ rõ nhãn chưa ký số nếu bộ cài chưa ký, cung cấp kiểm tra SHA-256, không hướng dẫn bỏ qua cảnh báo bảo mật; xem hướng dẫn nâng cấp và bảo toàn bản sao khi lỗi.
- [ ] Kiểm tra nội dung Git/release assets không có thông tin bí mật, thông tin nhận dạng người dùng, nhật ký riêng, mã callback, token, OAuth JSON, đường dẫn/mã tệp thực tế hay dữ liệu cá nhân. Dùng biên bản đã loại dữ liệu nhạy cảm. Không coi kết quả cài đặt/xác minh trên thiết bị thật là thành công khi chưa kiểm tra trực tiếp.
- [ ] Những hạng mục đang chờ thực nghiệm OAuth, xác minh dự án, ký số hoặc nghiệm thu Windows phải được ghi rõ trong release notes.

Tài liệu thêm của Google: [xử lý lỗi Google Drive](https://developers.google.com/workspace/drive/api/guides/handle-errors), [quy trình gửi ứng dụng để xác minh](https://support.google.com/cloud/answer/13461325), [chính sách dữ liệu người dùng](https://developers.google.com/workspace/workspace-api-user-data-developer-policy), [điều khoản Drive API](https://developers.google.com/workspace/drive/api/terms).
