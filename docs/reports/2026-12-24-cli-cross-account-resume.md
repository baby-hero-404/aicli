# Nghiên cứu: chuyển tài khoản giữa một hội thoại CLI

**Ngày nghiên cứu: 24/12/2026.** Phạm vi: Codex 0.180.0, Claude Code 2.1.357, Antigravity 1.6.3 và `oh-my-pi` trên `main`.

## Kết luận chính

- **Codex:** có cơ chế chặn resume khác tài khoản hoặc workspace, nhưng mặc định đang tắt trong source 0.180.0. Không tìm thấy cơ chế tự loại bỏ encrypted reasoning khi gặp `invalid_encrypted_content` trong đường xử lý HTTP 400.
- **Claude:** có hai lớp kiểm tra độc lập. CLI có thể dừng trước khi gửi request; kể cả vượt qua bước đó, server vẫn có thể trả HTTP 403 khi khác tổ chức.
- **agy:** có bằng chứng từ một dự án khác đã chuyển thành công hội thoại qua hai tài khoản Google thật bằng cách chép SQLite và thư mục `brain`. Chưa xác nhận trên 1.6.3.
- **Codex app-server hỗ trợ chính thức việc nạp history có phân biệt vai trò user/assistant vào phiên mới.** Đây là phát hiện hữu ích nhất cho kiến trúc CLI-only của `aicli`.
- **Không nên đồng nhất chuyển tài khoản với tự động xoay tài khoản khi hết quota.** Hai hành vi có rủi ro điều khoản dịch vụ khác nhau.

### Giới hạn kiểm chứng

Không có hai tài khoản được cấp quyền thử nghiệm cho từng hãng trong môi trường nghiên cứu này. Vì vậy **chưa chạy thử cross-account thực tế**, không tiêu quota, không đọc hay sao chép credential.

Bằng chứng hiện có của chính repository tại [evidence.md:225–275](../openspecs/aicli-v0.4/evidence.md#L225-L275) xác nhận resume và đổi model trên ba phiên bản yêu cầu, nhưng chỉ với một login mỗi hãng.

Tôi đã đối chiếu 95 trang/tệp nguồn chính, gồm mã nguồn, tài liệu của ba hãng, các dự án tích hợp và báo cáo lỗi. Các tài liệu cùng hãng không được tính là kiểm chứng độc lập.

Quy ước mức chắc chắn áp dụng cho toàn bộ báo cáo:

| Nhãn | Ý nghĩa |
|---|---|
| **Đã chạy** | Trực tiếp thực hiện thử nghiệm thật trong nghiên cứu này |
| **Đọc code** | Xác định từ mã nguồn, test hoặc SDK phát hành |
| **Tài liệu** | Hợp đồng hoặc hành vi do nhà cung cấp công bố |
| **Nghe nói** | Báo cáo thử nghiệm của người khác, chưa tái hiện |
| **Chưa kiểm chứng** | Chưa đủ bằng chứng cho đúng phiên bản và tình huống |

---

# 1. Bảng kết quả chuyển tài khoản

Tất cả các dòng dưới đây đều được đánh giá ngày **24/12/2026**. Thông báo trích từ code hoặc tài liệu được ghi rõ, không phải log giả lập.

| CLI + phiên bản | Trường hợp | Chạy được? | Thông báo nguyên văn | Exit code | Cách kiểm chứng |
|---|---|---|---|---|---|
| Codex 0.180.0 | ChatGPT cá nhân A → cá nhân B | Chưa kiểm chứng | Chưa có log thật; có lỗi C1 nếu bật kiểm tra account | Chưa kiểm chứng; nhánh C1 là `1` | [Đọc code](https://github.com/openai/codex/blob/rust-v0.180.0/codex-rs/app-server/src/request_processors/thread_resume_account.rs#L12-L46) |
| Codex 0.180.0 | Workspace A → workspace B | Chưa kiểm chứng | C1 nếu bật kiểm tra workspace | Chưa kiểm chứng; nhánh C1 là `1` | [Đọc test mock](https://github.com/openai/codex/blob/rust-v0.180.0/codex-rs/app-server/tests/suite/v2/thread_resume_account_tests.rs#L22-L44) |
| Codex 0.180.0 | ChatGPT → API key | Chưa kiểm chứng | Không bị nhánh C1 chặn; chưa có phản hồi server thật | Chưa kiểm chứng | [Đọc code](https://github.com/openai/codex/blob/rust-v0.180.0/codex-rs/app-server/src/request_processors/thread_resume_account.rs#L25-L31) |
| Claude 2.1.357 | claude.ai A → B, `--resume` | Chưa kiểm chứng | A1 khi phát hiện đổi đăng nhập | Khác `0` khi thất bại; chưa rõ số cụ thể | [Tài liệu lỗi](https://code.claude.com/docs/en/errors) |
| Claude 2.1.357 | A → B với `--allow-account-switch` | Chưa kiểm chứng | Có thể gặp HTTP 403 nếu khác tổ chức | Chưa kiểm chứng | [Tài liệu Anthropic](https://platform.claude.com/docs/en/build-with-claude/preserved-thinking#another-organization-403) |
| Claude 2.1.357 | A → B với `--fork-session` | Chưa kiểm chứng | Chưa có log thật | Chưa kiểm chứng | [Tài liệu CLI](https://code.claude.com/docs/en/cli-reference#cli-flags) |
| agy 1.6.3 | Chép phiên A → B | Chưa kiểm chứng | Chưa có log đúng phiên bản | Chưa kiểm chứng | [Báo cáo chạy thật phiên bản khác hoặc không rõ phiên bản](https://github.com/ebibibi/ebi-agent-chat-relay/pull/1824) |
| agy 1.6.3 | Model `-low` kết hợp `--effort high` và ngược lại | Chưa kiểm chứng | Chưa có log đúng phiên bản | Chưa kiểm chứng | [Tài liệu effort](https://antigravity.google/docs/cli/commands/effort/) |

Các ca lượt đầu có dùng tool cũng **chưa kiểm chứng** trên cả ba CLI.

### C1 — Codex: lỗi nguyên văn trong mã nguồn 0.180.0

```text
This thread was created with a different ChatGPT account or workspace. Sign in with the original account to resume it.
```

JSON-RPC error code: `-32600`. Đây không phải process exit code.

Nguồn: [snapshot chính thức](https://github.com/openai/codex/blob/rust-v0.180.0/codex-rs/app-server/tests/suite/v2/snapshots/all__suite__v2__thread_resume__account_tests__thread_resume_account_mismatch.snap#L5-L8).

### A1 — Claude: tiền tố lỗi nguyên văn do Anthropic công bố

```text
This session was started with <sign-in>, and this run would send its history using
```

Anthropic còn liệt kê một thông báo riêng:

```text
Nothing was sent: this session can't continue on your current sign-in
```

Đây là hai mục khác nhau trong [Error reference](https://code.claude.com/docs/en/errors), không phải hai dòng chắc chắn xuất hiện cùng nhau. Chưa xác định đầy đủ nội dung, stdout/stderr và exit code của `-p` trên 2.1.357.

---

# 2. Codex 0.180.0

Nguồn được ghim theo [release rust-v0.180.0](https://github.com/openai/codex/releases/tag/rust-v0.180.0), commit `cc8ab2ea5654c15673ca3095fee461c88429a0c3`.

## 2.1. Codex thực sự có kiểm tra chủ sở hữu phiên

**Đọc code.** Trong `features/src/lib.rs`:

```rust
FeatureSpec {
    id: Feature::CliResumeAccountCheck,
    audience: Audience::General,
    key: "cli_resume_account_check",
    stage: Stage::UnderDevelopment,
    default_enabled: false,
},
```

Nguồn: [features/src/lib.rs:1278–1284](https://github.com/openai/codex/blob/rust-v0.180.0/codex-rs/features/src/lib.rs#L1278-L1284).

Điều này giải thích tại sao việc thử đổi login trước đây có thể không bị CLI chặn. Tuy nhiên, giá trị mặc định trong source không chứng minh mọi runtime đều đang tắt tính năng.

Khi tính năng được bật, logic kiểm tra như sau:

```mermaid
flowchart TD
    A[Resume thread] --> B{Account check bật?}
    B -->|Không| F[Tiếp tục nạp history]
    B -->|Có| C{Có metadata chủ sở hữu?}
    C -->|Không| F
    C -->|Có| D{Login hiện tại là ChatGPT?}
    D -->|Không| F
    D -->|Có| E{User ID và account ID khớp?}
    E -->|Không| G[Từ chối trước inference]
    E -->|Có| F
    F --> H[Server xử lý request]
    H --> I{Server chấp nhận history?}
```

| Tình huống | Khi account check bật |
|---|---|
| Khác ChatGPT user ID | Từ chối nếu có metadata tương ứng |
| Cùng user, khác workspace/account ID | Từ chối nếu có metadata tương ứng |
| Chuyển sang API key | Bỏ qua bước so sánh ChatGPT identity |
| Phiên cũ không có metadata chủ sở hữu | Bỏ qua bước kiểm tra này |

Nguồn: [thread_resume_account.rs](https://github.com/openai/codex/blob/rust-v0.180.0/codex-rs/app-server/src/request_processors/thread_resume_account.rs#L12-L46), [test matrix](https://github.com/openai/codex/blob/rust-v0.180.0/codex-rs/app-server/tests/suite/v2/thread_resume_account_tests.rs#L22-L44).

Các test trên sử dụng mock server. **Chúng chứng minh hành vi phía client, không chứng minh server OpenAI chấp nhận history của B.**

### Exit code

**Đọc code.** Khi `thread/resume` trả lỗi và lỗi truyền lên `codex exec`, CLI in lỗi ra stderr và gọi `std::process::exit(1)`.

Nguồn: [exec/src/lib.rs:1240–1260](https://github.com/openai/codex/blob/rust-v0.180.0/codex-rs/exec/src/lib.rs#L1240-L1260), [cli/src/main.rs:1315–1320](https://github.com/openai/codex/blob/rust-v0.180.0/codex-rs/cli/src/main.rs#L1315-L1320).

Đó là exit code của nhánh lỗi này, không phải kết quả quan sát từ hai tài khoản thật.

## 2.2. Có tự bỏ `encrypted_content` không?

**Đọc code — không tìm thấy cơ chế đó trong đường xử lý lỗi HTTP 400 của bản 0.180.0.**

Có ba bằng chứng:

1. Khi xây request, logic `clear_encrypted_content()` nằm trong nhánh `!is_openai`. Ngay cả ở nhánh đó, `Reasoning`, `Compaction` và `ContextCompaction` cũng được loại khỏi thao tác clear.
2. HTTP 400 thông thường được chuyển thành `CodexErr::InvalidRequest`.
3. `InvalidRequest` được xếp vào `RetryPolicy::Never`.

Nguồn:

- [core/src/client.rs:1451–1480](https://github.com/openai/codex/blob/rust-v0.180.0/codex-rs/core/src/client.rs#L1451-L1480)
- [codex-api/src/api_bridge.rs:199–238](https://github.com/openai/codex/blob/rust-v0.180.0/codex-rs/codex-api/src/api_bridge.rs#L199-L238)
- [protocol/src/error.rs:491–553](https://github.com/openai/codex/blob/rust-v0.180.0/codex-rs/protocol/src/error.rs#L491-L553)

Không nên thiết kế `aicli` với giả định Codex sẽ tự sửa lịch sử khi encrypted reasoning không còn hợp lệ.

### Bằng chứng server từ phiên bản cũ

**Nghe nói.** Trong [OpenAI issue #3942](https://github.com/openai/codex/issues/3942), người dùng Codex CLI 0.101.0 báo lỗi khi chuyển từ ChatGPT login sang API key rồi resume.

Phần thông báo không chứa encrypted blob:

```text
organization_id did not match the target organization.
```

```json
{
  "type": "invalid_request_error",
  "param": null,
  "code": "invalid_encrypted_content"
}
```

Lỗi xảy ra khi thực hiện remote compaction. Không dùng báo cáo này để kết luận mọi trường hợp A → B đều thất bại trên 0.180.0.

---

# 3. Claude Code 2.1.357

Nguồn: [release 2.1.357](https://github.com/anthropics/claude-code/releases/tag/v2.1.357), [changelog](https://github.com/anthropics/claude-code/blob/main/CHANGELOG.md).

## 3.1. Khi nào `claude -p` dừng?

**Tài liệu chính thức.** Anthropic đã triển khai kiểm tra này qua nhiều phiên bản.

| Phiên bản | Thay đổi |
|---|---|
| [2.1.339](https://github.com/anthropics/claude-code/releases/tag/v2.1.339) | Hộp thoại khi phiên thuộc tài khoản khác trong interactive mode |
| [2.1.341](https://github.com/anthropics/claude-code/releases/tag/v2.1.341) | `claude -p` dừng trước khi tiếp tục phiên của tài khoản hoặc API key khác; triển khai dần |
| [2.1.347](https://github.com/anthropics/claude-code/releases/tag/v2.1.347) | Mở rộng kiểm tra thay đổi account/org cho các môi trường khác |
| [2.1.348](https://github.com/anthropics/claude-code/releases/tag/v2.1.348) | Dừng khi chuyển từ Claude subscription sang Console API key; nêu rõ lựa chọn fork hoặc allow switch |

Changelog 2.1.341 ghi nguyên văn:

> Changed `claude -p` to stop before continuing another account's or API key's session (rolling out).

Điểm quan trọng là **rolling out**. Không thể suy ra mọi bản cài 2.1.357 đều có cùng trạng thái feature gate.

[Tài liệu headless](https://code.claude.com/docs/en/headless#basic-usage) chỉ cam kết thành công trả `0`, thất bại trả mã khác `0`. Không công bố mã riêng cho lỗi account mismatch.

Khi thử nghiệm với `aicli`, cần giữ `--verbose` cùng `--output-format stream-json`, đúng như [claudeprofile.go:74–75](../../cli/claude/claudeprofile/claudeprofile.go#L74-L75), tránh nhầm lỗi cấu hình stream với lỗi tài khoản.

## 3.2. `--allow-account-switch` và `--fork-session`

**Tài liệu chính thức.**

| Thuộc tính | `--allow-account-switch` | `--fork-session` |
|---|---|---|
| Mục đích | Đồng ý tiếp tục bằng đăng nhập hiện tại | Tạo nhánh hội thoại mới |
| Session ID | Giữ ID khi resume bình thường | ID mới |
| Mang theo lịch sử cũ | Có | Có |
| Giữ nguyên transcript gốc | Không tạo bản sao riêng | Có |
| Tự đăng nhập B | Không | Không |
| Bảo đảm server chấp nhận | Không | Không |
| Bảo đảm loại bỏ thinking cũ | Không | Không |

Nguồn: [CLI reference](https://code.claude.com/docs/en/cli-reference#cli-flags), [Manage sessions](https://code.claude.com/docs/en/sessions#branch-a-session), [SDK sessions](https://code.claude.com/docs/en/agent-sdk/sessions#fork-a-session).

`--fork-session` không phải cơ chế làm sạch dữ liệu. Nếu hội thoại cũ chứa dữ liệu nhạy cảm, bản fork vẫn mang lịch sử đó sang.

## 3.3. Thinking cũ bị bỏ hay báo lỗi?

**Cả hai đều có thể xảy ra, nhưng do các cơ chế khác nhau.**

### Trường hợp 1: Thinking hợp lệ nhưng thuộc tài khoản không liên kết

Anthropic công bố rõ:

> In any other account, the API drops those blocks and doesn’t bill them. The drop doesn’t fail the request.

Áp dụng cho các model được tài liệu liệt kê:

- Claude Fable 5.2, Mythos 5.2.
- Claude Opus 5.6.
- Claude Sonnet 5.6, 5.5.
- Claude Haiku 5.5.

Nguồn: [Preserved thinking — Accounts and cloud platforms](https://platform.claude.com/docs/en/build-with-claude/preserved-thinking#accounts-and-cloud-platforms).

Đây là hành vi **server bỏ reasoning block**, không nhất thiết CLI đã xóa block trước khi gửi.

### Trường hợp 2: Hội thoại thuộc tổ chức khác

Cùng tài liệu ghi:

> In Claude Code and the Claude Agent SDK, continuing a conversation from another organization can cause a 403 error on any model.

Nguồn: [A 403 error for a conversation from another organization](https://platform.claude.com/docs/en/build-with-claude/preserved-thinking#another-organization-403).

Đây là kiểm tra độc lập với khả năng giải mã thinking. Không được suy ra hai tài khoản cá nhân luôn gặp 403 hoặc luôn được phép.

### Trường hợp 3: Thinking signature bị thiếu hoặc thay đổi

Anthropic công bố lỗi HTTP 400:

```text
messages.{i}.content.{j}: Invalid `signature` in `thinking` block
```

Hoặc:

```text
messages.{i}.content.{j}.thinking.signature: Field required
```

Nguồn: [Thinking troubleshooting](https://platform.claude.com/docs/en/build-with-claude/thinking-troubleshooting#errors).

Đặc biệt, khi trả tool result cho một lượt chưa hoàn tất, Anthropic yêu cầu giữ nguyên thinking block của lượt đó. [Thinking blocks reference](https://platform.claude.com/docs/en/build-with-claude/thinking/reference/blocks#signatures).

### Claude Code có tự sửa không?

**Tài liệu changelog: có, trong một số trường hợp cụ thể.**

- [2.1.152](https://github.com/anthropics/claude-code/blob/main/CHANGELOG.md#21152): chủ động loại stale thinking signature sau đổi model hoặc login, có retry dự phòng.
- [2.1.282](https://github.com/anthropics/claude-code/blob/main/CHANGELOG.md#21282): khi gặp lỗi invalid data trong `redacted_thinking`, bỏ thinking của hội thoại và retry một lần.

Không có căn cứ để khẳng định Claude Code luôn loại mọi thinking cũ khi đổi login.

---

# 4. Antigravity CLI 1.6.3

Nguồn: [release 1.6.3](https://github.com/google-antigravity/antigravity-cli/releases/tag/1.6.3), commit `bd19bb8ddc09cb755b6f1c9e311b501013d4200d`.

## 4.1. Hội thoại nằm ở máy hay server?

**Tài liệu và code tích hợp:** với `agy -p` thông thường, trạng thái hội thoại dùng để resume được lưu cục bộ.

Google ghi rõ trong [changelog](https://github.com/google-antigravity/antigravity-cli/blob/1.6.3/CHANGELOG.md#L754) rằng các hội thoại local được lưu ở:

```text
~/.gemini/antigravity-cli/conversations/
```

Cần phân biệt:

| Chế độ | Nơi quản lý hội thoại |
|---|---|
| `agy -p` thông thường | Local, tiến trình standalone |
| `agy --conversation <id>` | Nạp hội thoại đã lưu |
| Shared CLI server | Server cục bộ phục vụ interactive session |
| `--remote-agent` | Môi trường cloud do Google quản lý |

Nguồn: [Managing conversations](https://antigravity.google/docs/cli/conversations/), [Shared local CLI server](https://antigravity.google/docs/cli/agent-view/#shared-local-cli-server), [Remote Agents](https://antigravity.google/docs/remote-agents/).

Lưu local không đồng nghĩa với Google không nhận hoặc không lưu bất kỳ dữ liệu inference nào. Việc thu thập và retention phụ thuộc [điều khoản dịch vụ](https://antigravity.google/terms/).

## 4.2. Chép phiên sang tài khoản B có chạy tiếp được không?

Tìm thấy một bằng chứng khá sát yêu cầu.

**Nghe nói — báo cáo thử nghiệm thật ngày 09/12/2026:** [ebi-agent-chat-relay PR #1824](https://github.com/ebibibi/ebi-agent-chat-relay/pull/1824).

Tác giả viết:

> With two different Google accounts, the operator resumed the same conversation main → sub → main and verified facts introduced on both accounts remained available.

Họ đã:

1. Dùng hai Google account khác nhau.
2. Tách HOME của từng account.
3. Chép database hội thoại và `brain/<id>/`.
4. Resume cùng conversation ID.
5. Chuyển trở lại account đầu tiên và kiểm tra dữ kiện đã ghi nhớ.

Mã nguồn thực hiện việc chép:

- [account_transcripts.py:74–124](https://github.com/ebibibi/ebi-agent-chat-relay/blob/e7123b0baf08faaac101665e0fc36566a7bcef7e/claude_code_core/account_transcripts.py#L74-L124)
- [antigravity_runner.py:346–369](https://github.com/ebibibi/ebi-agent-chat-relay/blob/e7123b0baf08faaac101665e0fc36566a7bcef7e/claude_code_core/antigravity_runner.py#L346-L369)

Dự án dùng SQLite `backup()` thay vì chỉ `cp` file `.db`.

**Giới hạn:** PR không xác định chính xác phiên bản agy, không cung cấp exit code và không xác nhận ca tool theo yêu cầu. Do đó, 1.6.3 vẫn là **chưa kiểm chứng**.

## 4.3. `--effort` khi model đã có hậu tố `-low` hoặc `-high`

**Tài liệu chính thức** xác nhận `--effort` có tác dụng cho lần chạy hiện tại, không đổi thiết lập mặc định.

[Tài liệu `/effort`](https://antigravity.google/docs/cli/commands/effort/#inspect-or-override-effort-in-headless-mode) còn cung cấp cách đọc cấu hình effort đang hoạt động.

**Nghe nói — RimZ, agy 1.5.29, ngày 11/12/2026:** dự án này ghi nhận CLI từ chối kết hợp model có effort suffix với `--effort` khác giá trị.

Nguồn: [Antigravity adapter reference — Models](https://github.com/rimio-ai/rimz/blob/main/docs/externals/agent-adapter/antigravity-reference.md#models).

[Changelog tại tag 1.6.3](https://github.com/google-antigravity/antigravity-cli/blob/1.6.3/CHANGELOG.md#L293-L297) xác nhận có hỗ trợ explicit effort override khi chọn model family, nhưng không quy định thứ tự ưu tiên khi suffix và flag mâu thuẫn.

**Chưa kiểm chứng trên 1.6.3.**

Các lệnh nên dùng để phân biệt trường hợp này, chưa chạy trong nghiên cứu:

```bash
agy models

agy --model "$MODEL_LOW" \
    -p "/effort" --output-format json

agy --model "$MODEL_LOW" --effort high \
    -p "/effort" --output-format json

agy --model "$MODEL_HIGH" --effort low \
    -p "/effort" --output-format json

agy --model "$MODEL_BASE" --effort high \
    -p "/effort" --output-format json
```

Khuyến nghị cho adapter: chưa kết hợp hai cách biểu diễn effort nếu chưa có bằng chứng tương thích. Không tự cắt suffix của model ID chỉ dựa trên chuỗi.

---

# 5. File phiên của từng CLI

## 5.1. Codex

**Đọc code 0.180.0.** Root mặc định là `$CODEX_HOME`, nếu không cấu hình thì `~/.codex`.

```text
.codex/
├── sessions/
│   └── YYYY/MM/DD/
│       ├── rollout-<timestamp>-<thread-id>.jsonl
│       └── rollout-<timestamp>-<thread-id>.jsonl.zst
├── archived_sessions/
├── session_index.jsonl
├── state_*.sqlite
└── auth.json
```

| File | Vai trò | Cần cho resume? |
|---|---|---|
| `rollout-*.jsonl` | History chính, JSONL | Có, với phiên local thông thường |
| `rollout-*.jsonl.zst` | Phiên bản nén Zstandard | Thay cho JSONL nếu được nén |
| Rollout được tham chiếu bởi `history_base` | Phần lịch sử kế thừa | Có nếu phiên phụ thuộc |
| `state_*.sqlite` | Metadata, truy vấn và index | Không phải nguồn history chính |
| `session_index.jsonl` | Index tên phiên | Không phải history chính |
| `auth.json` | Credential | Không chuyển cùng phiên |

Một số rollout có thêm rollout ID trong tên file, đặc biệt sau thay đổi lịch sử. Không nên chỉ nhận đúng một mẫu filename.

Nguồn:

- [recorder.rs:1869–1883](https://github.com/openai/codex/blob/rust-v0.180.0/codex-rs/rollout/src/recorder.rs#L1869-L1883)
- [rollout_file_name.rs](https://github.com/openai/codex/blob/rust-v0.180.0/codex-rs/rollout/src/rollout_file_name.rs#L41-L74)
- [compression.rs](https://github.com/openai/codex/blob/rust-v0.180.0/codex-rs/rollout/src/compression.rs#L63-L107)
- [Thread Store](https://github.com/openai/codex/blob/rust-v0.180.0/codex-rs/thread-store/README.md#L21-L25)

### Có token hoặc email không?

`SessionMeta` có thể chứa:

- `creator_user_id`
- `creator_account_id`
- `cwd`
- thông tin CLI, instructions
- `history_base`

Rollout còn lưu message, reasoning, tool call và tool output.

Không thấy trường OAuth token hay email bắt buộc trong `SessionMeta`. Tuy nhiên, prompt hoặc tool output có thể chứa cả hai.

Nguồn: [SessionMeta](https://github.com/openai/codex/blob/rust-v0.180.0/codex-rs/protocol/src/protocol.rs#L3640-L3708), [rollout persistence policy](https://github.com/openai/codex/blob/rust-v0.180.0/codex-rs/rollout/src/policy.rs#L92-L114), [Credential storage](https://developers.openai.com/codex/auth/#credential-storage).

`encrypted_content` không phải OAuth token, nhưng vẫn là dữ liệu nhạy cảm và không nên coi là có thể chuyển tự do giữa các tài khoản.

## 5.2. Claude Code

**Tài liệu chính thức + đọc SDK 0.3.357.**

```text
~/.claude/
├── projects/
│   └── <encoded-cwd>/
│       ├── <session-id>.jsonl
│       └── <session-id>/
│           ├── subagents/
│           └── tool-results/
├── file-history/
│   └── <session-id>/
├── history.jsonl
└── .credentials.json

~/.claude.json
```

Có thể thay root bằng `CLAUDE_CONFIG_DIR`.

| File | Vai trò | Cần cho resume? |
|---|---|---|
| `projects/<encoded-cwd>/<id>.jsonl` | Transcript chính, JSONL plaintext | Có |
| `<id>/subagents/` | Transcript của subagent | Tùy phiên |
| `<id>/tool-results/` | Kết quả tool lớn | Khi cần nội dung được tham chiếu |
| `file-history/<id>/` | Checkpoint file, phục vụ restore | Không cho chat thông thường |
| `history.jsonl` | Lịch sử prompt terminal | Không |
| `.credentials.json` | OAuth credentials trên Linux | Không chuyển cùng phiên |
| `~/.claude.json` | Account details và cấu hình | Không chuyển cùng phiên |

Anthropic chính thức hướng dẫn chuyển transcript `.jsonl` giữa các máy để resume. Điều đó chứng minh khả năng chuyển **máy**, không bảo đảm khả năng chuyển **tài khoản**.

Nguồn: [Where transcripts are stored](https://code.claude.com/docs/en/sessions#where-transcripts-are-stored), [Resume across hosts](https://code.claude.com/docs/en/agent-sdk/sessions#resume-across-hosts), [Application data](https://code.claude.com/docs/en/claude-directory#application-data).

### Có token hoặc email không?

Phát hiện đáng chú ý trong [SDK 0.3.357, `sdk.mjs`](https://unpkg.com/@anthropic-ai/claude-agent-sdk@0.3.357/sdk.mjs): parser nhận bản ghi `session-owner` có các trường như:

```text
accountUuid
organizationUuid
workspaceId
profileAccountUuid
```

Đây là identity metadata, không phải access token.

Transcript còn chứa request parameters, system prompt, tool definitions và tool results. Không có bảo đảm loại bỏ email hoặc secret xuất hiện trong nội dung này.

Credential được lưu riêng theo [Authentication — Credential management](https://code.claude.com/docs/en/authentication#credential-management).

## 5.3. Antigravity

**Tài liệu, code tích hợp và quan sát từ phiên bản trước.**

```text
~/.gemini/
└── antigravity-cli/
    ├── conversations/
    │   ├── <conversation-id>.db
    │   ├── <conversation-id>.db-wal
    │   └── <conversation-id>.db-shm
    ├── conversation_summaries.db
    ├── brain/
    │   └── <conversation-id>/
    │       └── .system_generated/
    │           └── logs/
    │               ├── transcript.jsonl
    │               ├── transcript_full.jsonl
    │               └── chunks/
    ├── cache/
    │   └── last_conversations.json
    ├── antigravity-oauth-token
    ├── antigravity-oauth-token-unified
    └── antigravity-oauth-token-unified-session
```

| File | Định dạng và vai trò | Cần cho resume? |
|---|---|---|
| `conversations/<id>.db` | SQLite chứa trajectory, dữ liệu protobuf | Nguồn trạng thái chính |
| `.db-wal` | SQLite write-ahead log | Có thể chứa dữ liệu chưa checkpoint |
| `.db-shm` | SQLite shared-memory index | File phụ của SQLite |
| `brain/<id>/` | Artifact, log, dữ liệu phụ | Nên giữ trong bản sao thử nghiệm |
| `transcript_full.jsonl` | Nội dung chi tiết theo step | Đọc history, không thay được DB |
| `transcript.jsonl` | Transcript rút gọn | Không đủ để resume |
| `conversation_summaries.db` | Danh sách và metadata phiên | Chưa chứng minh bắt buộc khi truyền ID |
| `cache/last_conversations.json` | Workspace → ID gần nhất | Dùng cho `-c` |
| `antigravity-oauth-token*` | Credential và marker xác thực | Không chuyển cùng phiên |

Nguồn:

- [OMP agy-session-store.ts:34–54](https://github.com/can1357/oh-my-pi/blob/b5d5c0788df0edc83b960a1765eae2158de9b53e/packages/coding-agent/src/session/agy-session-store.ts#L34-L54) — dựa trên agy 1.5.27.
- [RimZ — Transcripts and local state](https://github.com/rimio-ai/rimz/blob/main/docs/externals/agent-adapter/antigravity-reference.md#transcripts-and-local-state).
- [Google — Resume cache](https://antigravity.google/docs/cli/commands/resume/#under-the-hood-the-session-cache).
- [agyprofile.go:77–88](../../cli/agy/agyprofile/agyprofile.go#L77-L88).
- [SQLite WAL format](https://sqlite.org/walformat.html).

Có báo cáo về trường hợp fallback sang `<id>.pb` khi khởi tạo SQLite thất bại: [Antigravity issue #1602](https://github.com/google-antigravity/antigravity-cli/issues/1602). Không nên coi mọi file `.db` tồn tại là một hội thoại hợp lệ.

### Có token hoặc email không?

- File đăng nhập có thể chứa cả email và OAuth token. [Issue #2053](https://github.com/google-antigravity/antigravity-cli/issues/2053).
- Google từng sửa lỗi `agy acp` lưu MCP environment variables, HTTP headers và token vào saved conversations và fork. [Changelog](https://github.com/google-antigravity/antigravity-cli/blob/1.6.3/CHANGELOG.md#L508).
- Chưa có bằng chứng bảo đảm DB và transcript 1.6.3 không chứa dữ liệu nhạy cảm.

### Kết luận về an toàn khi chép phiên

Không CLI nào trong ba CLI có thể được xem là cung cấp một thư mục phiên mặc nhiên sạch credential.

Đặc biệt, chính [docs/aicli-run.md:90–95](../aicli-run.md#L90-L95) mô tả trường hợp credential staging chồng lên session mount; tiến trình bị kill có thể để lại credential trong thư mục này.

**Không nên triển khai `MoveLogin` bằng cách copy toàn bộ session directory rồi loại trừ vài tên file đăng nhập.**

---

# 6. Có API chính thức để nạp history dạng chữ vào phiên mới không?

## Tổng hợp

| Giao diện | Nạp text làm context | Nạp user/assistant đúng vai trò, không inference lại | Đánh giá |
|---|---|---|---|
| Codex `exec` | Có, qua prompt | Không thấy giao diện chính thức | Tài liệu |
| **Codex app-server** | Có | **Có** | Đọc code + tài liệu |
| Claude stdin `stream-json` | Có | Không có hợp đồng ổn định | Tài liệu |
| Claude Agent SDK | Có | Cách truyền assistant hiện đã deprecated | Đọc SDK |
| Claude SessionStore | Có thể khôi phục transcript thật | Không phải API dựng history tùy ý | Đọc SDK |
| agy stdin `stream-json` | Có | Không | Tài liệu |
| agy hooks | Có | Không hỗ trợ assistant history tùy ý | Tài liệu |
| agy ACP | Load/resume/fork phiên có sẵn | Không thấy import text tùy ý | Tài liệu |

## 6.1. Codex app-server — lựa chọn tốt nhất

**Đọc code + tài liệu chính thức.**

Codex hỗ trợ RPC:

```text
thread/inject_items
```

RPC này:

- Thêm item vào model-visible history.
- Không khởi động một lượt inference.
- Persist item vào rollout.
- Đưa item vào request tiếp theo.

Nguồn: [OpenAI app-server — Inject items into a thread](https://developers.openai.com/codex/app-server/#inject-items-into-a-thread), [test chính thức 0.180.0](https://github.com/openai/codex/blob/rust-v0.180.0/codex-rs/app-server/tests/suite/v2/thread_inject_items.rs#L99-L222).

Vẫn chạy CLI, không gọi model HTTP API trực tiếp:

```bash
codex app-server --listen stdio://
```

Sau `initialize`, tạo thread mới dưới tài khoản B bằng `thread/start`, rồi gửi RPC dạng:

```json
{
  "id": 2,
  "method": "thread/inject_items",
  "params": {
    "threadId": "<new-thread-id>",
    "items": [
      {
        "type": "message",
        "role": "user",
        "content": [
          {
            "type": "input_text",
            "text": "Hãy ghi nhớ từ hổ phách."
          }
        ]
      },
      {
        "type": "message",
        "role": "assistant",
        "content": [
          {
            "type": "output_text",
            "text": "Tôi đã ghi nhớ."
          }
        ]
      }
    ]
  }
}
```

Sau đó dùng `turn/start` cho câu hỏi mới.

Đây là ví dụ theo protocol, chưa chạy thử với hai login.

**Không cần mang theo** encrypted reasoning, signature, token hoặc metadata chủ sở hữu phiên A nếu mục tiêu là tạo hội thoại mới từ nội dung đã được phép chuyển.

Codex còn có `thread/resume.history`, nhưng source ghi rõ:

```text
[UNSTABLE] FOR CODEX CLOUD - DO NOT USE.
```

Nguồn: [thread.rs:397–426](https://github.com/openai/codex/blob/rust-v0.180.0/codex-rs/app-server-protocol/src/protocol/v2/thread.rs#L397-L426).

Không nên chọn giao diện này làm contract cho `aicli`.

## 6.2. Claude stdin và Agent SDK

### `--input-format stream-json`

Đây là giao thức gửi message theo dòng, không phải định dạng import transcript.

`--replay-user-messages` chỉ phát lại user message trên stdout để xác nhận đã nhận, không khôi phục assistant history.

Nguồn: [CLI reference](https://code.claude.com/docs/en/cli-reference#cli-flags).

### Agent SDK 0.3.357

**Đọc code.** TypeScript SDK khai báo:

```typescript
prompt: string | AsyncIterable<SDKUserMessage>
```

`SDKUserMessage` hỗ trợ:

```typescript
shouldQuery?: boolean
```

Khi `false`, message được thêm mà chưa gọi model, nhưng được gộp vào user message tiếp theo. Không phải API phục hồi từng vai trò.

Nguồn: [sdk.d.ts 0.3.357](https://unpkg.com/@anthropic-ai/claude-agent-sdk@0.3.357/sdk.d.ts), phần `query` và `SDKUserMessage`.

Một chi tiết quan trọng: SDK từng cho truyền assistant message và `compact_boundary` vào prompt stream.

Từ 0.3.345, hành vi đó đã bị **deprecated**. Bundle 0.3.357 vẫn cảnh báo rồi chuyển frame xuống subprocess, nhưng cảnh báo bản sau sẽ từ chối bằng `TypeError`.

Nguồn: [SDK changelog 0.3.345](https://github.com/anthropics/claude-agent-sdk-typescript/blob/main/CHANGELOG.md#03345), [sdk.mjs 0.3.357](https://unpkg.com/@anthropic-ai/claude-agent-sdk@0.3.357/sdk.mjs).

Không nên phụ thuộc vào đường này cho production.

### SessionStore

SDK có API chính thức:

```text
importSessionToStore(...)
import_session_to_store(...)
```

Nhưng mục đích là import transcript Claude có sẵn vào storage, sau đó khôi phục các record nguyên dạng và đúng thứ tự.

Không phải API nhận một danh sách `{role, content}` tùy ý.

Nguồn: [Session storage](https://code.claude.com/docs/en/agent-sdk/session-storage), [Python session_import.py](https://github.com/anthropics/claude-agent-sdk-python/blob/v0.2.204/src/claude_agent_sdk/_internal/session_import.py#L27-L66).

### Cách chính thức khác: SessionStart hook

Claude Code có thể thêm context qua `hookSpecificOutput.additionalContext` khi khởi động phiên.

Đây là lựa chọn phù hợp cho handoff summary mà không cần nối summary vào prompt người dùng. Nó không phục hồi vai trò từng message.

Nguồn: [Claude hooks — SessionStart](https://code.claude.com/docs/en/hooks#sessionstart-decision-control).

## 6.3. agy

Google cho phép `--input-format stream-json`, nhưng tài liệu ghi rõ:

> Each prompt executes a full turn and emits its own `result` event.

Nguồn: [Headless — Stream prompts from stdin](https://antigravity.google/docs/cli/headless/#stream-prompts-from-stdin).

Vì vậy, gửi lại 20 message cũ bằng cách này có thể tạo 20 lượt mới, không phải import.

### Hooks

`SessionStart` và `PreInvocation` hỗ trợ `injectSteps`, gồm `userMessage` và `systemMessage`.

Ví dụ truyền context đã được duyệt:

```json
{
  "injectSteps": [
    {
      "userMessage": "Ngữ cảnh từ phiên trước: ..."
    }
  ]
}
```

Google xác nhận các step này được lưu trong conversation history.

Nguồn: [Antigravity hooks](https://antigravity.google/docs/hooks/#preinvocation).

Không nên biến nội dung tool hoặc history không tin cậy thành system instruction.

### ACP

ACP hỗ trợ load, resume, fork các phiên có sẵn, nhưng chưa tìm thấy API chính thức để dựng hội thoại nhiều lượt từ text tùy ý.

Nguồn: [ACP sessions](https://antigravity.google/docs/ide/extensions/acp/#sessions).

Yêu cầu tính năng tương tự đang được thảo luận ở [issue #567](https://github.com/google-antigravity/antigravity-cli/issues/567).

---

# 7. Nghiên cứu oh-my-pi

**Đọc code ngày 24/12/2026.**

Repository: [can1357/oh-my-pi](https://github.com/can1357/oh-my-pi).

Commit `main` tại thời điểm đọc:

```text
b5d5c0788df0edc83b960a1765eae2158de9b53e
```

Version `19.8.14`. [Commit cố định](https://github.com/can1357/oh-my-pi/commit/b5d5c0788df0edc83b960a1765eae2158de9b53e).

Điểm khác biệt về kiến trúc: OMP quản lý lịch sử trung gian và có nhiều provider adapter trực tiếp. Nó có quyền kiểm soát message trước khi gửi mà một wrapper chỉ gọi `codex exec` không có.

## 7.1. `transform-messages.ts`

Nguồn: [transform-messages.ts tại commit đã ghim](https://github.com/can1357/oh-my-pi/blob/b5d5c0788df0edc83b960a1765eae2158de9b53e/packages/ai/src/providers/transform-messages.ts).

### Thinking

| Trường hợp | Cách xử lý |
|---|---|
| Cùng provider, API và model, dữ liệu tương thích | Giữ representation native |
| Đổi provider, target hiểu reasoning native | Có thể giữ reasoning nhưng bỏ signature không tương thích |
| Reasoning nhìn thấy được từ model khác | Có thể chuyển sang assistant text |
| Thinking Claude gắn credential cũ | Bỏ khi xác định credential khác và target yêu cầu signature |
| Thinking phụ thuộc history prefix đã bị thay đổi | Bỏ phần ràng buộc không còn hợp lệ |
| Redacted/opaque thinking không thể sử dụng | Không cố tái tạo thành nội dung chữ |
| Claude reasoning không có signature hợp lệ khi chuyển sang Claude | Bỏ thay vì giả lập signature |

Kiểm tra credential chỉ được kích hoạt khi biết cả ID nguồn lẫn ID đích và hai giá trị khác nhau. Unknown provenance không đồng nghĩa với đã xác định khác account.

Nguồn: [dòng 1231–1257](https://github.com/can1357/oh-my-pi/blob/b5d5c0788df0edc83b960a1765eae2158de9b53e/packages/ai/src/providers/transform-messages.ts#L1231-L1257), [1401–1494](https://github.com/can1357/oh-my-pi/blob/b5d5c0788df0edc83b960a1765eae2158de9b53e/packages/ai/src/providers/transform-messages.ts#L1401-L1494).

### Tool call

OMP không đơn giản chuyển toàn bộ tool call thành text.

Nó cố gắng:

1. Giữ tool name và arguments hợp lệ.
2. Bỏ `thoughtSignature` không còn tương thích.
3. Chuẩn hóa tool call ID theo quy tắc của provider đích.
4. Ghi mapping ID cũ → ID mới.
5. Dùng mapping đó cho tool result tương ứng.
6. Loại các server-side tool block không có representation tương thích ở đích.

Ví dụ ID dạng `call_A|fc_R` có thể phải chuyển thành một ID hợp lệ khác khi sang Anthropic.

Nguồn: [dòng 1527–1568](https://github.com/can1357/oh-my-pi/blob/b5d5c0788df0edc83b960a1765eae2158de9b53e/packages/ai/src/providers/transform-messages.ts#L1527-L1568).

### Tool result

| Tình trạng | Cách xử lý |
|---|---|
| Có call tương ứng | Ghép bằng ID đã chuẩn hóa |
| Result xuất hiện muộn nhưng có thật | Tìm và đưa về đúng vị trí |
| Thiếu result | Tạo synthetic error `No result provided` |
| Turn bị abort | Có thể tạo synthetic error `aborted` |
| Result trùng | Không phát lại lần thứ hai |
| Result mồ côi trong chuỗi tool đang chờ | Loại bỏ để không phá cấu trúc |
| Result mồ côi ngoài chuỗi đang chờ | Có thể giữ text trong `<stale-tool-result>` với role `user` |

Điểm đáng học: **không chạy lại tool để sửa history**. Synthetic result mô tả việc thiếu kết quả, không giả vờ tool đã thành công.

Nguồn: [dòng 1655–1700](https://github.com/can1357/oh-my-pi/blob/b5d5c0788df0edc83b960a1765eae2158de9b53e/packages/ai/src/providers/transform-messages.ts#L1655-L1700), [1757–1848](https://github.com/can1357/oh-my-pi/blob/b5d5c0788df0edc83b960a1765eae2158de9b53e/packages/ai/src/providers/transform-messages.ts#L1757-L1848).

## 7.2. PR #17610 sửa gì?

[PR #17610](https://github.com/can1357/oh-my-pi/pull/17610), merge ngày 17/11/2026.

Hai thay đổi chính:

**Thứ nhất:** không loại bỏ toàn bộ reasoning chỉ vì đổi credential hoặc thay đổi history prefix.

Reasoning dạng chữ do model không phải Claude tạo ra không nhất thiết chịu ràng buộc signature của Claude. OMP giữ lại phần phù hợp dưới dạng text.

**Thứ hai:** xử lý trường hợp Claude từ chối request với loại:

```text
reasoning_extraction
```

Nếu request trước đó đã chuyển reasoning của model khác thành text, OMP có thể:

- Retry một lần trên cùng model, bỏ phần reasoning đã chuyển thành text.
- Không đưa lại phần đó cho model bị từ chối trong phiên này.
- Chỉ thực hiện khi còn retry budget và thỏa điều kiện an toàn.

Nguồn hiện tại: [turn-recovery.ts:3704–3726](https://github.com/can1357/oh-my-pi/blob/b5d5c0788df0edc83b960a1765eae2158de9b53e/packages/coding-agent/src/session/turn-recovery.ts#L3704-L3726).

PR này không phải giải pháp tổng quát cho lỗi khác account hoặc HTTP 403.

### Một phát hiện bổ sung liên quan trực tiếp Codex

OMP có cơ chế mà tôi không tìm thấy trong đường HTTP 400 của Codex CLI 0.180.0.

Trong adapter OpenAI Responses, khi server từ chối encrypted reasoning được replay, OMP:

- Bỏ encrypted reasoning cũ.
- Reset trạng thái request chain.
- Dựng lại request từ transcript.
- Giữ text, tool call và tool result.
- Thử lại một lần.

Nguồn: [openai-responses.ts:1139–1167](https://github.com/can1357/oh-my-pi/blob/b5d5c0788df0edc83b960a1765eae2158de9b53e/packages/ai/src/providers/openai-responses.ts#L1139-L1167).

Đây là logic của adapter OMP, không phải bằng chứng Codex CLI cũng thực hiện như vậy.

## 7.3. `credential_pin` khi hết quota

Nguồn: [credential-pin.ts](https://github.com/can1357/oh-my-pi/blob/b5d5c0788df0edc83b960a1765eae2158de9b53e/packages/coding-agent/src/session/credential-pin.ts#L1-L97).

Mục đích chính là giữ account affinity để tận dụng prompt cache sau khi đóng và mở lại phiên.

OMP lưu một định danh băm theo provider và phạm vi account/billing, không lưu OAuth token vào bản ghi pin.

```mermaid
flowchart TD
    A[Resume OMP session] --> B[Đọc credential_pin]
    B --> C{Account còn đủ điều kiện?}
    C -->|Có| D[Ưu tiên account cũ]
    C -->|Không| E[Tìm account khác đủ điều kiện]
    D --> F{Gặp usage limit?}
    F -->|Không| G[Tiếp tục hội thoại]
    F -->|Có| H[Đánh dấu cooldown]
    H --> E
    E --> I{Có account khác?}
    I -->|Có| J{Retry an toàn và còn budget?}
    J -->|Có| K[Tiếp tục cùng history, cache lạnh]
    J -->|Không| L[Dừng hoặc xử lý theo policy]
    I -->|Không| M[Chờ reset, fallback hoặc báo lỗi]
```

**Có giữ history không? Có.**

OMP không mặc định xóa toàn bộ hội thoại lúc account hết quota. Nó tiếp tục từ session hiện có, có thể loại bỏ assistant tail thất bại trước retry và cập nhật pin khi account phục vụ thay đổi.

Nếu không còn account hợp lệ, xử lý tiếp phụ thuộc reset, retry và fallback policy.

Nguồn:

- [select.ts:1167–1195](https://github.com/can1357/oh-my-pi/blob/b5d5c0788df0edc83b960a1765eae2158de9b53e/packages/ai/src/auth/select.ts#L1167-L1195)
- [rotation.ts:561–619](https://github.com/can1357/oh-my-pi/blob/b5d5c0788df0edc83b960a1765eae2158de9b53e/packages/ai/src/auth/rotation.ts#L561-L619)
- [turn-recovery.ts:3477–3535](https://github.com/can1357/oh-my-pi/blob/b5d5c0788df0edc83b960a1765eae2158de9b53e/packages/coding-agent/src/session/turn-recovery.ts#L3477-L3535)
- [turn-recovery.ts:4033–4054](https://github.com/can1357/oh-my-pi/blob/b5d5c0788df0edc83b960a1765eae2158de9b53e/packages/coding-agent/src/session/turn-recovery.ts#L4033-L4054)

Khả năng giữ history này đến từ việc OMP sở hữu history trung gian. Không thể áp dụng nguyên xi cho một vendor CLI giữ toàn bộ trạng thái riêng.

## 7.4. Compaction và handoff

### Cấu trúc bản tóm tắt

| Compaction | Handoff |
|---|---|
| Goal | Goal |
| Constraints & Preferences | Constraints & Preferences |
| Progress: Done | Progress: Done |
| Progress: In Progress | Progress: In Progress |
| Progress: Blocked | Progress: Pending |
| Key Decisions | Key Decisions |
| Next Steps | Critical Context |
| Critical Context | Next Steps |
| Additional Notes | — |

Nguồn prompt thật:

- [compaction-summary.md](https://github.com/can1357/oh-my-pi/blob/b5d5c0788df0edc83b960a1765eae2158de9b53e/packages/agent/src/compaction/prompts/compaction-summary.md)
- [handoff-document.md](https://github.com/can1357/oh-my-pi/blob/b5d5c0788df0edc83b960a1765eae2158de9b53e/packages/agent/src/compaction/prompts/handoff-document.md)

Handoff yêu cầu bảo toàn chi tiết kỹ thuật như đường dẫn, symbol, command đã chạy, kết quả test, lỗi quan sát được, quyết định và công việc đang dang dở.

OMP còn bổ sung danh sách file đã đọc hoặc sửa vào phần summary. [session-maintenance.ts:560–569](https://github.com/can1357/oh-my-pi/blob/b5d5c0788df0edc83b960a1765eae2158de9b53e/packages/coding-agent/src/session/session-maintenance.ts#L560-L569).

### Giới hạn token

**Đọc code tại commit đã ghim.** Đây là giới hạn output của từng bước sinh summary, không phải kích thước toàn bộ context window.

| Thành phần | Giới hạn mặc định |
|---|---:|
| `DEFAULT_RESERVE_TOKENS` | 16.384 |
| Regular compaction summary | 13.107 |
| Handoff document | 16.384 |
| Turn-prefix summary | 8.192 |
| Short summary | 512 |

Công thức regular compaction:

```text
min(floor(0.8 × reserveTokens), 16384)
```

Khi cấu hình `summaryMaxTokens`, giá trị cấu hình thay thế công thức trên, bị giới hạn bởi khả năng output của model nếu biết.

Handoff dùng `MAX_SUMMARY_TOKENS = 16384`. Nếu bị cắt với `stopReason: "length"`, handoff thất bại thay vì chấp nhận tài liệu chưa hoàn chỉnh.

Nguồn: [compaction.ts:246–259](https://github.com/can1357/oh-my-pi/blob/b5d5c0788df0edc83b960a1765eae2158de9b53e/packages/agent/src/compaction/compaction.ts#L246-L259), [1283–1292](https://github.com/can1357/oh-my-pi/blob/b5d5c0788df0edc83b960a1765eae2158de9b53e/packages/agent/src/compaction/compaction.ts#L1283-L1292), [2747](https://github.com/can1357/oh-my-pi/blob/b5d5c0788df0edc83b960a1765eae2158de9b53e/packages/agent/src/compaction/compaction.ts#L2747).

Lưu ý: `/handoff` trong OMP hiện là alias của `/compact handoff`, commit summary vào cùng session và giữ phần history gần nhất. Không mặc định tạo một vendor session mới.

Nguồn: [docs/compaction.md:385–395](https://github.com/can1357/oh-my-pi/blob/b5d5c0788df0edc83b960a1765eae2158de9b53e/docs/compaction.md#L385-L395).

---

# 8. Hai công cụ khác cũng bọc CLI

## 8.1. Ebi Agent Chat Relay — chép native transcript

Repository: [ebibibi/ebi-agent-chat-relay](https://github.com/ebibibi/ebi-agent-chat-relay).

Commit đọc: `e7123b0baf08faaac101665e0fc36566a7bcef7e`.

**Đọc code.** Dự án thực sự chạy subprocess CLI, gồm [Codex runner](https://github.com/ebibibi/ebi-agent-chat-relay/blob/e7123b0baf08faaac101665e0fc36566a7bcef7e/claude_code_core/codex_runner.py#L512-L535) và [agy runner](https://github.com/ebibibi/ebi-agent-chat-relay/blob/e7123b0baf08faaac101665e0fc36566a7bcef7e/claude_code_core/antigravity_runner.py#L346-L369).

| CLI | Xử lý khi đổi account profile |
|---|---|
| Claude | Copy JSONL và thư mục phụ của session |
| Codex | Copy rollout JSONL đúng relative path |
| agy | SQLite backup và copy `brain/<id>/` |

Nếu copy thất bại:

- Claude/Codex: có thể tạo phiên mới và chuyển history dạng chữ.
- agy: nếu còn phiên nguồn nhưng không copy được, giữ account và session cũ; nếu không tìm thấy phiên nguồn, bắt đầu mới.

Nguồn: [account_router.py:180–208](https://github.com/ebibibi/ebi-agent-chat-relay/blob/e7123b0baf08faaac101665e0fc36566a7bcef7e/claude_code_core/account_router.py#L180-L208).

**Điểm cần cảnh giác:** [tài liệu measured behaviour](https://github.com/ebibibi/ebi-agent-chat-relay/blob/e7123b0baf08faaac101665e0fc36566a7bcef7e/docs/account-pools.md#L149-L162) cho Claude 2.1.289 và Codex 0.160.0 chỉ thử hai thư mục cùng một account.

Riêng agy mới có báo cáo hai account khác nhau.

## 8.2. Happier — mỗi provider giữ một native session

Repository: [happier-dev/happier](https://github.com/happier-dev/happier).

Commit đọc: `37e9563bd6c1b41861e97e770e8a4ca6234237e3`.

Happier chạy Codex qua `codex app-server --listen stdio://`.

Nguồn: [createCodexAppServerClient.ts:387–405](https://github.com/happier-dev/happier/blob/37e9563bd6c1b41861e97e770e8a4ca6234237e3/apps/cli/src/backends/codex/appServer/client/createCodexAppServerClient.ts#L387-L405).

**Tài liệu + đọc code.** Khi người dùng chuyển từ Claude sang Codex:

1. Chỉ cho chuyển khi agent hiện tại hoàn toàn idle.
2. Giữ nguyên session ở tầng ứng dụng Happier.
3. Tạo native conversation mới cho Codex.
4. Đưa vào một bản lịch sử dạng chữ có giới hạn.
5. Khi quay lại Claude trên cùng máy, resume native conversation của Claude và chỉ bổ sung phần hội thoại đã diễn ra trong thời gian Claude vắng mặt, nếu có thể resume.

```mermaid
sequenceDiagram
    participant U as Người dùng
    participant H as Happier session
    participant C as Claude session A
    participant X as Codex session B
    U->>H: Lượt 1
    H->>C: Prompt
    C-->>H: Kết quả 1
    U->>H: Chuyển sang Codex
    H->>X: Context chữ và lượt 2
    X-->>H: Kết quả 2
    U->>H: Quay lại Claude
    H->>C: Resume A và phần lịch sử mới
    C-->>H: Kết quả 3
```

Bản handoff có thể gồm plan, yêu cầu gần nhất, cuối hội thoại và con trỏ tới transcript đầy đủ. Giới hạn theo số ký tự, không phải số message. Không tự động chuyển hình ảnh hoặc file đính kèm cũ.

Nguồn: [Continue with another Agent](https://docs.happier.dev/sessions/continue-with-another-agent).

**Đây là mô hình tôi đánh giá phù hợp hơn với `aicli`** nếu cần duy trì trải nghiệm một hội thoại xuyên provider nhưng vẫn tôn trọng native session của từng CLI.

---

# 9. Điều khoản dịch vụ về xoay vòng nhiều tài khoản

Đối chiếu ngày 24/12/2026. Đây là phân tích điều khoản kỹ thuật, không phải tư vấn pháp lý.

Cần phân biệt ba hành vi:

1. Một người sở hữu nhiều account hợp lệ.
2. Chủ động chuyển giữa account cá nhân và công việc.
3. Tự động xoay account nhằm tiếp tục sử dụng khi chạm giới hạn.

## 9.1. OpenAI

OpenAI có [hướng dẫn chính thức sử dụng nhiều ChatGPT account](https://help.openai.com/en/articles/20001068-using-multiple-chatgpt-accounts-on-web-and-mobile).

Tuy nhiên, [Terms of Use](https://openai.com/policies/terms-of-use/) cấm:

> circumvent any rate limits or restrictions or bypass any protective measures or safety mitigations

Và đáng chú ý hơn, [Sign in with ChatGPT Terms, mục 3.1](https://openai.com/policies/sign-in-with-chatgpt-terms/) ghi rõ với ứng dụng chọn ChatGPT Plan scope, developer không được cho phép hoặc khuyến khích:

> Creating multiple accounts, splitting usage, rotating accounts, or otherwise bypassing usage limits.

Điều khoản SIWC chỉ áp dụng trong phạm vi tích hợp tương ứng; không tự động suy rộng nguyên văn cho mọi cách gọi Codex CLI. [Services Agreement §3.3](https://openai.com/policies/services-agreement/) cũng có giới hạn riêng cho khách hàng business.

**Đánh giá:** hỗ trợ nhiều account để người dùng lựa chọn có cơ sở. Tự động chuyển account nhằm vượt giới hạn usage có rủi ro điều khoản rõ ràng.

## 9.2. Anthropic

Claude Code chính thức hỗ trợ nhiều account bằng cách sử dụng các `CLAUDE_CONFIG_DIR` khác nhau.

Nguồn: [Log in with multiple accounts](https://code.claude.com/docs/en/authentication#log-in-with-multiple-accounts).

Nhưng:

- [Consumer Terms](https://www.anthropic.com/legal/consumer-terms) hạn chế truy cập tự động ngoài những phương thức được cho phép và cấm bypass protective measures.
- [Usage Policy](https://www.anthropic.com/legal/aup) cấm cố ý vượt các giới hạn hoặc guardrail của sản phẩm.

**Điểm đặc biệt quan trọng cho thư viện chạy container:** [Claude Code — Authentication and credential use](https://code.claude.com/docs/en/legal-and-compliance#authentication-and-credential-use) ghi:

> developers may not collect, store, or intermediate Claude.ai credentials or session tokens

Anthropic phân biệt trường hợp người dùng tự đăng nhập vào binary Claude Code nguyên bản với việc một ứng dụng bên thứ ba thu thập credential và định tuyến request thay người dùng.

Điều này cần được xem xét riêng nếu `aicli` được dùng làm dịch vụ quản lý nhiều OAuth account, chứ không chỉ là công cụ chạy local của chính chủ tài khoản.

**Chưa tìm thấy điều khoản cho phép rõ ràng một cá nhân tự động cộng dồn quota của nhiều subscription.**

## 9.3. Google Antigravity

Google xác nhận một người có thể có nhiều Google account hợp lệ, ví dụ tài khoản cá nhân và tài khoản công việc. [Google Account policy](https://support.google.com/accounts/answer/40695?hl=en).

[Google Terms](https://policies.google.com/terms?hl=en-US) cấm bypass systems hoặc protective measures.

[Antigravity Terms §6](https://antigravity.google/terms/) quy định:

- Không sử dụng trực tiếp entitlement hoặc OAuth credentials bên ngoài official runtime.
- Không sửa hoặc bypass runtime.
- Không biến Antigravity thành raw model proxy.
- Không chia sẻ, pooling hoặc bán lại individual entitlement giữa nhiều người dùng.

Mặt tích cực: [FAQ chính thức](https://antigravity.google/docs/faq/) xác nhận:

> running the unmodified Antigravity CLI in headless mode (`agy -p`)—including calling it as a tool or subagent from another harness—is permitted

Như vậy, gọi CLI nguyên bản trong headless mode có cơ sở chính thức.

Điều khoản pooling nói rõ **across multiple users**. Không nên diễn giải thành lệnh cấm tuyệt đối việc một người có hai account. Nhưng cũng không có nghĩa việc tự động xoay nhiều account để tránh quota đã được cho phép.

Nếu sử dụng Google Cloud credentials, cần xem thêm [Google Cloud Terms §3.3](https://cloud.google.com/terms), trong đó có điều khoản về circumvent usage limits hoặc quotas.

## Tổng hợp rủi ro

| Hành vi | OpenAI | Anthropic | Google Antigravity |
|---|---|---|---|
| Một người có nhiều account | Có hỗ trợ | Có hỗ trợ | Có hỗ trợ |
| Chuyển account chủ động | Có cơ sở | Có cơ sở | Có cơ sở |
| Chuyển history giữa hai account | Chưa có cam kết chung | Có kiểm tra và giới hạn theo org | Chưa có cam kết chung |
| Tự động xoay account để vượt quota | Rủi ro rất cao, có điều khoản trực tiếp | Rủi ro cao | Chưa được cho phép rõ ràng; có giới hạn chống bypass |
| Dịch vụ bên thứ ba quản lý OAuth thay người dùng | Phụ thuộc phạm vi tích hợp | Có hạn chế trực tiếp | Có hạn chế trực tiếp |

---

# 10. Khuyến nghị kiến trúc cho aicli

Đây là **đề xuất kỹ thuật** dựa trên các bằng chứng trên, chưa phải hành vi đã kiểm chứng hay thay đổi code.

Tôi đề xuất tách **logical conversation** của `aicli` khỏi **native session** của CLI.

```mermaid
flowchart TD
    A[aicli Conversation] --> B[History trung gian đã được phép lưu]
    A --> C[Native session binding]
    C --> D{Yêu cầu tiếp theo}
    D -->|Cùng login| E[Native resume]
    D -->|Đổi login có chủ đích| F{Đã kiểm chứng khả năng chuyển?}
    F -->|Có và được cấp quyền| G[Resume trên bản sao phiên]
    F -->|Không| H[Tạo native session mới]
    D -->|Đổi provider| H
    B --> I[Chọn nội dung được phép chuyển]
    I --> J[History chữ hoặc handoff summary]
    J --> H
    H --> K[Binding mới]
```

### Ba cấp tiếp tục hội thoại

| Cấp | Cách thực hiện | Khi sử dụng |
|---|---|---|
| Native resume | Resume native session ID | Cùng login, hoặc đã có bằng chứng cross-login chính xác |
| Structured replay | Nạp user/assistant text vào phiên mới | Codex app-server |
| Text handoff | Summary và context được duyệt | Claude, agy hoặc đổi provider |

Với thiết kế này:

- Người dùng vẫn nhìn thấy một hội thoại liên tục.
- Không cần giả định vendor session ID có thể chuyển giữa mọi account.
- Không cần chuyển encrypted reasoning.
- Không phải tự sửa JSONL nội bộ của Claude hay protobuf SQLite của agy.
- Không tự động chạy lại tool đã thực thi.
- Có thể giữ native session cũ để quay lại, nhưng chỉ có một binding active tại một thời điểm.

Nó cũng phù hợp với hướng kiểm soát `Routing.MoveLogins` và quyền transfer đang được mô tả trong [docs/routing.md](../routing.md#L117-L126).

**Mặc định tôi sẽ chưa bật native cross-account resume cho bất kỳ CLI nào trong ba CLI.** Không phải vì đã chứng minh chúng không hoạt động, mà vì chưa có bằng chứng đầy đủ cho đúng phiên bản, login mode và tình huống.

---

# 11. Những gì chưa trả lời được

| Câu hỏi | Trạng thái | Lý do |
|---|---|---|
| Codex hai ChatGPT cá nhân thật | Chưa kiểm chứng | Cần hai login hợp lệ |
| Codex hai workspace thật | Chưa kiểm chứng | Cần quyền sử dụng hai workspace |
| Codex ChatGPT → API key trên 0.180.0 | Chưa kiểm chứng | Cần subscription và API key có quyền sử dụng |
| Phản hồi server khi encrypted reasoning thuộc account cũ | Chưa kiểm chứng | Source client không chứng minh server behavior |
| Claude hai claude.ai trên 2.1.357 | Chưa kiểm chứng | Cần hai subscription login |
| Claude account mismatch exit code cụ thể | Chưa kiểm chứng | Tài liệu chỉ ghi non-zero; implementation CLI native không công khai đầy đủ |
| Claude `--fork-session` tự vượt kiểm tra giữa hai claude.ai hay không | Chưa kiểm chứng | Release chỉ nêu rõ một số trường hợp |
| agy 1.6.3 chép `.db` đơn lẻ có đủ không | Chưa kiểm chứng | Báo cáo thành công còn copy `brain/` |
| agy 1.6.3 ưu tiên suffix hay flag effort | Chưa kiểm chứng | Chỉ có quan sát phiên bản cũ |
| Từng file phiên thực tế có chứa email/token không | Chưa kiểm chứng | Chưa kiểm tra bản sao phiên thật; schema không thể bảo đảm nội dung tool |
| Tất cả các ca chuyển account sau khi sử dụng tool | Chưa kiểm chứng | Chưa có bộ account thử nghiệm |
| Điều khoản cho phép tự động cộng quota nhiều subscription của cùng một người | Chưa có căn cứ cho phép chung | Các hãng phân biệt loại dịch vụ, entitlement và cách tích hợp |

## Ma trận thử nghiệm thật còn thiếu

Khi có môi trường và quyền sử dụng account phù hợp, bộ kiểm chứng tối thiểu nên gồm:

| Trường hợp | Ca chỉ text | Ca có tool |
|---|---:|---:|
| Codex cá nhân → cá nhân | 2 lượt | 2 lượt |
| Codex workspace → workspace | 2 lượt | 2 lượt |
| Codex ChatGPT → API key | 2 lượt | 2 lượt |
| Claude → Claude, resume thường | 2 lượt | 2 lượt |
| Claude → Claude, allow switch | 2 lượt | 2 lượt |
| Claude → Claude, fork | 2 lượt | 2 lượt |
| agy → agy, DB và brain | 2 lượt | 2 lượt |
| agy → agy, chỉ DB | 2 lượt | 2 lượt |

Tổng cộng **16 ca, 32 lượt dự kiến**, chưa tính các phép kiểm tra effort.

Mỗi ca nên dùng một từ ngẫu nhiên khác nhau, model rẻ nhất khả dụng cho cả hai login, và snapshot riêng. Ca có tool nên yêu cầu A đọc một từ ngẫu nhiên từ file chỉ tồn tại trong workspace thử nghiệm A; B không được tiếp cận file đó.

Điều kiện thành công không chỉ là B trả lời đúng từ. Cần xác nhận độc lập tiến trình thứ hai thực sự sử dụng B, không vô tình tiếp tục sử dụng credential của A. Chỉ ghi nhận định danh thử nghiệm ẩn danh, terminal event, thông báo đã lọc dữ liệu nhạy cảm và process exit code.

**Ưu tiên tiếp theo:** kiểm chứng Codex app-server `thread/inject_items` và agy SQLite migration. Hai hướng này có bằng chứng kỹ thuật mạnh nhất để xây dựng khả năng tiếp tục hội thoại mà vẫn giữ nguyên nguyên tắc CLI-only của `aicli`.
