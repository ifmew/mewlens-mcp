# MewLens MCP（小爪机连接器）

**让 Windows 上的 AI 编程助手自己拍下一张照片。**

远端拿到报错的照片，想接着看对应的代码。看完代码，又想知道谁调用了这个方法。每多一个问题，现场同事就要再找一次位置、拍一张照片、发回去。等修改建议传到现场，还得手动改完、跑一遍测试，再拍结果。

把装有[MewLens（小爪机）](https://github.com/ifmew/mewlens)的 Android 手机架在屏幕前，在**智能体所在的 Windows x64 电脑**上启动连接器。智能体就能通过 stdio MCP 调用手机相机，按需拍照、核对结果。

每个连接器进程连接一部手机，支持 Tailcat 自动重连与同网段 Wi-Fi 直连。手机与连接器之间需要网络连接，隔离环境里的目标电脑无需联网，也无需安装连接器。

**[下载 0.16.4 连接器](https://github.com/ifmew/mewlens-mcp/releases/download/v0.16.4/xiaozhuaji-mcp.exe)** · [校验文件](https://github.com/ifmew/mewlens-mcp/releases/download/v0.16.4/xiaozhuaji-mcp.exe.sha256) · [下载含 APK 的完整试用包](https://github.com/ifmew/mewlens/releases/download/v0.16.4/xiaozhuaji-0.16.4-trial.zip)

## 一次排查中，哪些事可以交给助手？

| 远端想确认的事 | 助手可以怎么做 |
| --- | --- |
| 这行代码到底写了什么？ | 用 `take_photo` 拍摄当前画面。小字看不清时，传入 `hd=true` 再拍一张。 |
| 调用这个方法时传了什么参数？ | 由现场人员打开调用处，助手自行拍照。获准操作键鼠后，助手也可以通过 `act_and_observe` 在编辑器里查找，逐步核对画面。 |
| 刚才的改动生效了吗？ | 现场人员确认改动并重跑测试后，助手重新拍摄输出，对照前后结果。若已获准代为操作，助手也能用键鼠重跑指定测试。 |

请先确认现场允许拍屏和共享，并允许所选模型处理画面。只需看图时，请保持手机与键鼠断开。语音对讲另需现场许可。

现场允许外接 USB 设备和远程输入时，把 [EmulStick 仿真键鼠接收器](https://github.com/ifmew/mewlens/blob/main/docs/emulstick.md) 插到**目标电脑**上。在手机上点「选择电脑 → EmulStick · 搜索 USB 接收器」，核对地址末四位后连接。手机通过蓝牙连接接收器，目标电脑会识别 USB 键盘和鼠标，无需开启蓝牙。**手机原生蓝牙 HID 直连电脑仅用于本地测试。**

## 连接手机

Windows 版文件名仍为 `xiaozhuaji-mcp.exe`。已配置的 `fieldlens` 服务和手机配对信息可继续使用。

1. 把 `xiaozhuaji-mcp.exe` 放在固定目录。由 MCP 客户端以 stdio 启动，首次使用建议加 `-capture`。无需双击程序。
2. 打开 Android 0.16.4 或更新版本，保持手机在前台。在「帮助」里点「复制给 Agent」，把整段内容发给可信的私密会话。
3. 智能体首次调用 `devices` 时传入邀请中的 `connection`。同一进程随后用 `devices({})` 检查 `online`、`sharing` 和 `camera`。不需要扫码或在手机上再次接听。
4. 先用 `take_photo({"device_id":"phone"})` 确认测试画面。可以打开一份不含敏感信息的测试报告，让助手试着回答下面的问题。

> 请找出画面中第一个失败的用例，把预期值和实际值列成两栏。看不清就用高清模式再拍一张，仍看不清再告诉我需要放大哪几行。先不要操作键鼠。

如需操作键鼠，请先核对接收器、输入焦点和输入法，并检查 `keyboard` 和 `pointer` 均已就绪。

使用 Codex CLI 时，在 EXE 所在目录打开 PowerShell 并执行一次，然后重启客户端。

```powershell
codex mcp add fieldlens -- (Resolve-Path .\xiaozhuaji-mcp.exe).Path -capture
```

其他客户端可在 MCP 设置中将命令设为 EXE 的绝对路径，参数设为 `["-capture"]`。升级时请同时更新 APK 和 EXE，并重启服务。

> [!WARNING]
> 邀请相当于访问授权，首个接入的连接器可使用相机、语音和已连接的键鼠。请勿把邀请放入启动参数、配置、日志或 Issue，也不要分享本地配对页和预览页的地址。**「关闭 MCP」保留配对。撤销 Tailcat 授权请在手机点「帮助 → 连接管理 → 移除连接」。**

## 会话和工具

| 使用场景 | 行为 |
| --- | --- |
| 尚未连接 | `tools/list` 提供 [9 个基础工具](tools.json)。无已保存配对时，调用无参数 `devices` 可打开本地配对页。 |
| Tailcat | 只拨手机应用的 TCP 47843。支持直连或通过 DERP 中继。使用 `-capture` 并连接支持采集的手机后，再次调用 `tools/list` 可发现 [6 个采集工具](https://github.com/ifmew/mewlens/blob/main/docs/capture.md)。 |
| 局域网 | 在配对页输入同一网段的手机私有 IPv4。手机使用明文 HTTP，同网段设备无需验证即可看画面和操作键鼠。仅在可信的独立网络启用。 |
| 手机「关闭 MCP」 | 收到关闭状态后进入 `suspended`，每 5 秒检查一次。重新开启后可自动重连。 |
| 手机「移除连接」 | 旧电脑和邀请立即失效。收到通知后进入 `removed`，删除本机配对并停止重试。离线期间收不到通知，可能仍显示重试。再次接入需要新邀请。 |
| 网络中断或进程重启 | 重新连接后先查 `devices({})`，再调用 `live_preview` 取得新的预览链接。键鼠、语音和采集操作不会自动重发。 |

同一 Windows 用户的进程共用一份 Tailcat 配对。连接器用当前用户的 DPAPI 加密，将记录写入 `%LOCALAPPDATA%\Xiaozhuaji\MCP\tailcat.bin`。独占锁避免两个进程同时使用同一身份。请使用可信的 Windows 账户，勿复制或上传配对文件。退出 EXE、结束聊天或手机切入后台会保留配对。

从 0.16.3 覆盖升级可沿用已保存的配对。请同时更新两端，旧版手机在关闭 MCP 时会撤销配对，旧版 EXE 无法识别新状态。切到局域网或在配对页点「断开本机连接」会保留 Tailcat 配对。更换中继前请先移除连接。

首次 `devices` 最多等待 35 秒，随后仍会在后台尝试连接。若使用旧版扫码流程，仍要核对指纹。`-headless` 会把本地页面地址写到标准错误流，使用时请关闭日志采集。

## 怎么抓取一个文件

手机决定支持哪些参数，先用 `tools/list` 查看。连接器保留手机返回的工具标题、参数和只读提示。0.16.4 试用包只支持按行采集。使用当前源码构建的 0.16.11 手机端时，默认按页采集并返回 2 位灰度 PNG，传 `text_bits=0` 可取彩色原图。

1. 用 `take_photo` 核对已打开的文件和编辑器焦点，再用 `capture_file` 启动，保存返回的 `job_id`。整页模式会发 Ctrl+Home 和 PageDown，按行模式使用滚轮。
2. 用 `capture_status` 查询同一任务。手机 0.16.11 起可看 `finished` 和 `next_tool`。结束只代表停止采集，仍要核对首尾和漏行。
3. 有已封存的图片时，直接用 `capture_range` 分批取 PNG。按页提供 `start_page`、`end_page`，按行提供 `start_line`、`end_line`。每次都带 `device_id="phone"` 和原 `job_id`。

要核对图块和源帧才用 `capture_result`。需要停止时用 `capture_cancel`，再查进度等封存结束。仅按行任务可在重新拍照核对后用 `capture_retry` 从首个缺口续采。不要自动重发键鼠操作。详见[采集示例和恢复条件](https://github.com/ifmew/mewlens/blob/main/docs/capture.md)。

## 构建与验证

在 Windows x64 上安装 PowerShell 7 和 Go 1.27.4 或更高版本。在本仓库根目录执行以下命令，无需检出 Android 源码。

```powershell
go mod download
go mod verify
go test ./...
go vet ./...
.\build.ps1
Get-FileHash .\dist\xiaozhuaji-mcp.exe -Algorithm SHA256
```

默认构建生成 `dist/xiaozhuaji-mcp.exe` 和同名 `.sha256`。可选的离线检查用独立配置目录运行，无需连接手机。

| 检查 | 命令 | 依赖 |
| --- | --- | --- |
| MCP 初始化、ping、工具发现与未连接时的行为 | `python -B smoke.py` | Python 3.12 与 MCP Python SDK |
| 配对表单、扫码和预览重连 | `node --test pair.test.cjs` | Node.js、Playwright 和 Chrome |

协议调整后，请对照手机的 `tools/list` 更新 `tools.json`，同步检查 `preview.html`。更新 Go 依赖后，在 Windows x64 下设置 `$env:CGO_ENABLED='0'`，运行 `.\notices.ps1 -Target "$PWD\THIRD_PARTY.txt"` 并检查声明。

## GitHub Actions

[MewLens MCP](https://github.com/ifmew/mewlens-mcp/actions/workflows/build.yml) 在推送到 `main`、向 `main` 提交 PR、推送版本标签或手动运行时检查源码和 Git 历史，运行 Go、stdio 和浏览器测试，编译 Windows x64 连接器。可从运行页面下载 `windows-x64`，内含 EXE 和 SHA-256 文件，保留 7 天。

推送与 `main.go` 版本一致的 `v` 标签会创建附带这两个文件的预发布草稿。复核后公开连接器，再发布同版本的 [Android 试用包](https://github.com/ifmew/mewlens/releases)。

## 许可

项目自有代码采用 [Apache License 2.0](LICENSE)。Go、Tailcat 和 [jsQR](third_party/jsQR.LICENSE) 等第三方组件保留各自的[许可及声明](THIRD_PARTY.txt)。
