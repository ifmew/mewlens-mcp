# 小爪机 MCP 0.14.0

Windows x64 的本地 stdio 连接器。独立构建的 `dist/xiaozhuaji-mcp.exe` 适用于小爪机 Android 0.14.0 至 0.14.2。只连接一台手机，只支持 Tailcat 和同网段 Wi-Fi，手机保留相机、麦克风和蓝牙键鼠的控制权。

## 使用

把 EXE 放在固定路径。以 Codex CLI 为例，在解压目录用 PowerShell 注册一次，命令里不放配对码。

```powershell
codex mcp add xiaozhuaji -- (Resolve-Path .\xiaozhuaji-mcp.exe).Path
```

也可以在支持 stdio 的智能体中把可执行文件绝对路径设为 command，args 留空。如果配置过同一手机的 HTTP MCP，请避免两个服务同时操作同一设备。

1. 在手机开启 MCP，点「选择网络」。使用 Tailcat 时，选择普通共享时长，生成配对码。手机保持前台。
2. 刷新智能体的工具，调用 `devices()`。连接器在该 Windows 登录会话的默认浏览器里打开本机配对窗口。首次会提示未连接。
3. 在该窗口选 Tailcat，点击「扫码」用电脑摄像头扫描手机二维码，或粘贴配对码。自建中继请展开「使用私有 DERP」，填写和手机完全相同的 TLS 域名。Android 0.14.1 起可在核对指纹时勾选「长任务 · 持续到断开」，只对本次配对有效。指纹两端一致才在手机上允许。选局域网时只需输入手机内网 IPv4。
4. 再调用 `devices()`，确认 `online`、`sharing`、`camera`。设备 ID 为 `phone`。取景用 `live_preview`，单张照片用 `take_photo`。语音先 `call`，手机接听后再带 `call_id` 调用 `listen`、`speak`，结束用 `hangup`。操作键鼠前应核对画面、焦点和蓝牙状态。结果不确定时先核对，避免重发。
5. 连接器页面的「断开连接」结束本地会话。Tailcat 还会通知手机停止共享。网络异常、强制结束进程或授权尚未完成时，请在手机上关闭 MCP。局域网模式需在手机关闭共享。关闭浏览器标签页不会断开连接。每个 stdio 进程只管理自己的会话，双击 EXE 仅供独立连接测试。

长任务没有总时长上限。此版本连接器在空闲时仍会约每 15 秒发起一次 MCP 心跳。手机连续 90 秒未收到已确认电脑的新连接就会自动关闭长任务共享。请在工作完成后主动断开，智能体结束任务时连接器可能仍在线。

Android 0.14.2 修复了部分手机无法发布直连地址的问题，可继续使用这个版本的 EXE。手机可能先显示「DERP 中继」，打洞成功后显示「已直连」。

## 连接范围

- 本地网页绑定随机 `127.0.0.1` 端口。配对操作要求一次启动生成的窗口令牌、准确的 Host 和同源 POST。网页不引用外部资源。Tailcat 配对码只经本地窗口传入，未作为 MCP 参数、命令行参数或配置文件保存。不要将它发给智能体。`-headless` 仅供本机诊断，启动时将窗口地址写至 stderr，该地址也应保密。
- Tailcat v0.8.0 只拨手机的 TCP 47843。默认使用公共 DERP 引导连接，无法打洞时可能通过它转发端到端加密的流量。可改用受信任的私有 DERP。手机审批本次临时公钥。新进程或新共享需重新配对。不会加入个人虚拟局域网或发布子网路由。
- 局域网直连使用明文 HTTP。电脑和手机需在可信的独立私有 IPv4 网段。手机局域网模式允许同网段访问。电脑端的配对窗口不改变手机的访问范围。
- `tools.json` 来自 Android 0.14.0 的 `tools/list`。`preview.html` 来自该版本内置预览页。协议变更时同步更新。只代理当次 `live_preview` 返回的取景路径及语音子路径，不转发任意地址或手机提供的网页脚本。切换会话后需要重新调用 `live_preview`。
- `third_party/jsQR.js` 源自 jsqr 1.4.0。许可收录在 `THIRD_PARTY.txt` 中，可从配对窗口打开。

## 构建与检查

需要 PowerShell 7 和 Go 1.27.4 或更高版本，首次构建需要下载 go.sum 锁定的模块。产物和 SHA-256 校验文件位于 dist 目录。构建独立于 Android 仓库。

```powershell
go mod verify
go test ./...
go vet ./...
.\build.ps1
```

可选运行 `python -B smoke.py` 验证 MCP Python SDK，或在已装 Chrome 和 Playwright 时运行 `node --test pair.test.cjs`。Android 仓库的 `tests/tailcat_avd.py` 提供跨仓集成测试。更新依赖后在 Windows x64、CGO_ENABLED=0 环境重新运行 `.\notices.ps1 -Target "$pwd\THIRD_PARTY.txt"` 并检查许可证。
