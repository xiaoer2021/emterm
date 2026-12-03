# EmTerm

轻量的 Windows SSH / SFTP 终端。Go 后端 + Wails + xterm.js，产物是单个 exe，不含 Electron/Chromium。

## 功能

- **窗口**：无边框窗口，标题栏和最小化/最大化/关闭都是自绘的；顶部两行分别放品牌与窗口按钮、搜索与功能入口
- **主题**：29 套终端配色（Dracula、Catppuccin、Solarized、One Half、Gruvbox、Monokai、GitHub 等），带预览面板，点一下即时应用，界面深浅跟着主题走
- **终端**：多标签、UTF-8/emoji、鼠标协议、可配回滚行数、WebGL 渲染；连接后顶部有会话信息栏（状态、主机、终端尺寸、工具/文件/转发/清屏/重连/关闭）
- **工具面板**：点会话栏的「工具」打开右侧监控面板，分「综合 / 处理器 / 内存 / 磁盘 / 网络」五个页签，实时显示 CPU、内存、磁盘、网络速率、负载趋势、分区和网卡；数据来自远程 `/proc`，不需要装 agent（仅 Linux）。打开面板先返回一份快照，CPU/网速约 1 秒后补齐
- **字体**：内置 Cascadia Mono（随 exe 打包，换电脑外观不变），默认 16px / 字重 500；字号、字重、行高、字体族都能在设置里改
- **连接体验**：连接时显示「正在连接」浮层（转圈 + 目标地址），失败直接给出中文原因（认证失败 / 超时 / 拒绝连接…）
- **彩色提示符**：连接后自动为 bash / zsh 设置彩色提示符（账号主机名绿色、路径蓝色）
- **会话搜索**：`Ctrl+Space` 呼出悬浮面板，输入名称/用户名/IP 过滤，↑↓ 选择、回车直连（顶部不再占一行搜索框）
- **命令补全**：本地记录历史命令 + 内置常用命令，输入前几个字符就在光标后给出灰色补全，按 `Tab` 接受
- **缩放**：`Ctrl + 鼠标滚轮` 调字号，底部状态栏显示当前字号
- **右侧工具栏**：工具 / 文件传输 / 端口转发收进右侧竖条，会话栏只留名称、账号、尺寸
- **配置加密**：会话和设置加密保存在 `config.bin`（Windows DPAPI），不能用文本编辑器直接打开
- **凭据**：密码用 Windows DPAPI 加密存本地，只有当前 Windows 账户能解开；编辑会话时可勾选「显示」查看明文
- **主机密钥**：首次连接弹窗确认指纹并写入 `known_hosts`，之后密钥变化直接报警
- **文件传输**：独立传输窗口，左侧本机 / 右侧远程，可拖拽互传、多选（Ctrl/Shift）、整目录上传下载，底部是传输队列与逐个进度
- **拖进终端即上传**：把文件或整个目录从资源管理器拖到任意终端画面上，松手就上传到那台机器的**当前目录**（shell 通过 OSC 7 上报，跟着 `cd` 走；还没上报过时用主目录并在副标题里说明）。拖动时面板上盖一层「松开就上传 + 目标路径」的蒙层；上传时终端正中显示圆环进度与百分比，完成后打勾「上传完成」并在 3 秒后自动消失，失败也在这个圆环里说明原因（不再弹底部提示）
- **图形桌面（实验性，暂未接入界面）**：VNC over SSH 的后端与 noVNC 视图已经在仓库里（`app_desktop*.go`、`frontend/src/desktop.ts`），但界面上没有入口，默认用不到；这部分还在打磨，所以先不作为可用功能对外承诺
- **端口转发**：本地转发、远程转发、SOCKS5 动态代理，按会话保存并可随连接自动启动
- **错误提示**：所有失败原因都翻译成中文并给出排查方向（认证失败、端口未开、超时、权限不足、SFTP 未启用等），同时保留原始技术细节
- **保活**：45 秒一次 keepalive，避免空闲断连
- **自动更新**：启动后静默检查 GitHub Releases，**不弹窗、不偷偷下载**——只有标题栏版本号后面点亮一个会呼吸的红点；点它（或点版本号）才打开「版本更新」面板（当前/最新版本、更新说明、下载进度），确认后点「立即更新」才下载并替换重启；也可以在面板里「忽略本次更新」，这个版本就不再亮红点。设置里能关掉启动检查。GitHub 接口被限流时会自动退回 `releases/latest` 跳转页取版本号
- 支持 `emterm.exe <会话名或ID>` 直接连接某个会话

## 快捷键

| 快捷键 | 作用 |
| --- | --- |
| `Ctrl+Shift+T` | 新建会话 |
| `Ctrl+Shift+W` | 关闭当前标签 |
| `Ctrl+Shift+F` | 打开文件传输窗口 |
| `Ctrl+Tab` / `Ctrl+Shift+Tab` | 切换标签 |
| `Ctrl+Space` | 搜索并连接会话 |
| `Ctrl+Shift+C` / `Ctrl+Shift+V` | 复制 / 粘贴 |
| `Ctrl+鼠标滚轮` | 缩放终端字号 |

鼠标：选中即复制、右键粘贴（有选中内容时右键为复制）、中键点击关闭标签、标签右键可重连；把文件/目录拖进终端画面即上传。会话右键可以「打开终端」。

## 构建

```powershell
# 依赖：Go 1.21+、Node 18+、WebView2 Runtime（Win10/11 一般自带）、wails CLI
go install github.com/wailsapp/wails/v2/cmd/wails@latest
wails build
# 产物：build\bin\emterm.exe
```

开发模式（前端热更新）：`wails dev`

## 发布新版本

1. 改 `app.go` 里的 `appVersion`（例如 `0.2.0`）
2. `git tag v0.2.0`，`git push --tags`
3. 在 GitHub 上基于这个 tag 建 Release，把 `build\bin\emterm.exe` 传上去（建议命名 `emterm-windows-amd64.exe`）
4. Release 正文写清楚这次改了什么，客户端会原样展示在「版本更新」面板里

客户端默认从 `app_update.go` 里的 `updateRepo`（`owner/repo`）读取最新 Release；
fork 之后可以改这一行，或者构建时覆盖：`wails build -ldflags "-X main.updateRepo=你的用户名/emterm"`。

## 测试

```powershell
go test ./...                 # 后端：DPAPI、存储、SSH、SFTP、转发（内置测试 SSH 服务器）
cd frontend; npm run build
node smoke.mjs                # 界面冒烟测试：无头 Chrome + 模拟后端，截图输出到 build\ui-*.png
```

`cmd/devsshd` 是一个只用于本地联调的 SSH 服务器：

```powershell
go run ./cmd/devsshd -addr 127.0.0.1:2222 -user test -pass secret -root .\tmp
# 然后 emterm.exe 里新建会话：127.0.0.1:2222 / test / secret
```

## 数据位置

```
%APPDATA%\EmTerm\config.bin     # 会话与设置（DPAPI 加密，纯二进制，无法直接打开）
%APPDATA%\EmTerm\known_hosts    # 已信任的主机密钥
```

首次启动会自动迁移 `%APPDATA%\LightTerm` 下的旧配置。删除这两个文件即可回到初始状态。

换电脑时把 `%APPDATA%\EmTerm` 整个目录拷过去即可，会话和设置都在里面；但密码是用 Windows DPAPI 加密的，换电脑或换 Windows 账户后解不开，需要重新输入一次密码。

字体文件是 `frontend/public/fonts/CascadiaMono.ttf`，图标母版是 `build/appicon.png`——这两个是源码资产，复制/迁移项目时不要漏掉（少了 appicon.png，Wails 会用自带的默认图标重新生成，任务栏就会变回 W）。

## 代码结构

```
app.go / app_sftp.go / app_transfer.go / app_drop.go / app_forward.go /
app_desktop.go                                           暴露给前端的接口与事件（含 VNC 隧道与回环 WebSocket）
internal/store                                            配置持久化 + DPAPI
internal/sshx                                             SSH 连接、终端、SFTP、端口转发、错误中文化
frontend/src                                              xterm 终端、noVNC 图形桌面、会话侧栏、拖拽上传、传输窗口、对话框
```

## 已知限制

- 仅 Windows（DPAPI 与 Wails WebView2）
- 拖拽上传需要 WebView2 Runtime 113 以上（旧版拿不到拖入文件的真实路径，会弹提示让你升级）
- 图形桌面（实验性）要求**远程**有 VNC 服务在跑（KDE 的 krfb、GNOME 远程桌面、x11vnc、TigerVNC 任一即可）。Windows 这头不用装任何东西，但远程如果是最小化安装的服务器、根本没装桌面环境，得先在服务器上把图形界面装起来——这一点跟用 RDP 需要 xrdp、用 X11 转发需要 X server 是一回事
- 远程当前目录靠 shell 的 OSC 7 上报（连接时已为 bash/zsh 挂好钩子）；换成 fish 等其它 shell 时落点退回主目录
- 只支持 SSH 密码 / 私钥认证，暂未接 ssh-agent、ProxyJump
- 删除目录时只删空目录（不做递归删除）
- 不支持本地 shell / 串口 / telnet

## 许可证

MIT，见 [LICENSE](./LICENSE)。
