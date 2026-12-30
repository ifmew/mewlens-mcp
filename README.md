# 小爪机 MCP 连接器

在 Windows x64 上将[小爪机 Android](https://github.com/ifmew/mewlens)接入支持 stdio MCP 的智能体。一个进程连接一部手机，提供状态查询、相机取景、键鼠输入和语音工具。支持 Tailcat 自动重连与同网段 Wi-Fi 直连。

**[下载 0.16.4 连接器](https://github.com/ifmew/mewlens-mcp/releases/download/v0.16.4/xiaozhuaji-mcp.exe)** · [校验文件](https://github.com/ifmew/mewlens-mcp/releases/download/v0.16.4/xiaozhuaji-mcp.exe.sha256) · [下载含 APK 的完整试用包](https://github.com/ifmew/mewlens/releases/download/v0.16.4/xiaozhuaji-0.16.4-trial.zip)

## 键鼠接收器与连接器的分工

现场操作键鼠时，请把 [EmulStick 仿真键鼠接收器](https://github.com/ifmew/mewlens/blob/main/docs/emulstick.md) 插在目标电脑的 USB 口。手机通过蓝牙连接接收器，目标电脑无需开启蓝牙，也无需安装这个 EXE。**手机原生蓝牙 HID 直连电脑仅用于本地测试。** 单独取景、拍照或对讲无需接收器。

`xiaozhuaji-mcp.exe` 运行在智能体所在的 Windows 电脑上。手机连接 MCP 后，另点「选择电脑 → EmulStick · 搜索 USB 接收器」，核对地址末四位后连接。使用接收器时无需从目标电脑添加手机。

## 连接手机

1. 把 `xiaozhuaji-mcp.exe` 放在固定目录。由 MCP 客户端以 stdio 启动，首次使用建议加 `-capture`。无需双击程序。
2. 打开 Android 0.16.4，保持手机在前台。在「帮助」里点「复制给 Agent」，把整段内容发给可信的私密会话。
3. 智能体首次调用 `devices` 时传入邀请中的 `connection`。同一进程随后用 `devices({})` 检查 `online`、`sharing` 和 `camera`。不需要扫码或在手机上再次接听。
4. 先用 `take_photo({"device_id":"phone"})` 确认测试画面。操作键鼠前先核对接收器、输入焦点和输入法，并检查 `keyboard` 和 `pointer` 均已就绪。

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
| Tailcat | 只拨手机应用的 TCP 47843。支持直连或通过 DERP 中继。使用 `-capture` 并连接支持采集的手机后，再次调用 `tools/list` 可发现 [6 个采集工具](https://github.com/ifmew/mewlens/blob/v0.16.4/docs/capture.md)。 |
| 局域网 | 在配对页输入同一网段的手机私有 IPv4。手机使用明文 HTTP，同网段设备无需验证即可看画面和操作键鼠。仅在可信的独立网络启用。 |
| 手机「关闭 MCP」 | 收到关闭状态后进入 `suspended`，每 5 秒检查一次。重新开启后可自动重连。 |
| 手机「移除连接」 | 旧电脑和邀请立即失效。收到通知后进入 `removed`，删除本机配对并停止重试。离线期间收不到通知，可能仍显示重试。再次接入需要新邀请。 |
| 网络中断或进程重启 | 重新连接后先查 `devices({})`，再调用 `live_preview` 取得新的预览链接。键鼠、语音和采集操作不会自动重发。 |

同一 Windows 用户的进程共用一份 Tailcat 配对。连接器用当前用户的 DPAPI 加密，将记录写入 `%LOCALAPPDATA%\Xiaozhuaji\MCP\tailcat.bin`。独占锁避免两个进程同时使用同一身份。请使用可信的 Windows 账户，勿复制或上传配对文件。退出 EXE、结束聊天或手机切入后台会保留配对。

从 0.16.3 覆盖升级可沿用已保存的配对。请同时更新两端，旧版手机在关闭 MCP 时会撤销配对，旧版 EXE 无法识别新状态。切到局域网或在配对页点「断开本机连接」会保留 Tailcat 配对。更换中继前请先移除连接。

首次 `devices` 最多等待 35 秒，随后仍会在后台尝试连接。若使用旧版扫码流程，仍要核对指纹。`-headless` 会把本地页面地址写到标准错误流，使用时请关闭日志采集。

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

[Build](https://github.com/ifmew/mewlens-mcp/actions/workflows/build.yml) 在推送到 `main`、向 `main` 提交 PR、推送版本标签或手动运行时检查源码和 Git 历史，运行 Go、stdio 和浏览器测试，编译 Windows x64 连接器。可从运行页面下载 `windows-x64`，内含 EXE 和 SHA-256 文件，保留 7 天。

推送与 `main.go` 版本一致的 `v` 标签会创建附带这两个文件的预发布草稿。复核后公开连接器，再发布同版本的 [Android 试用包](https://github.com/ifmew/mewlens/releases)。

## 许可

项目自有代码采用 [Apache License 2.0](LICENSE)。Go、Tailcat 和 [jsQR](third_party/jsQR.LICENSE) 等第三方组件保留各自的[许可及声明](THIRD_PARTY.txt)。
