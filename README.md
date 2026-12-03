<div align="center">

<img src="build/appicon.png" width="104" alt="EmTerm" />

# EmTerm

**Windows 上的 SSH 终端 · 文件传输 · 端口转发，一个 15 MB 的绿色 exe**

不用装 .NET、不用装 Electron，双击就跑；连上就自带监控面板，不用在服务器上装 agent。

[![version](https://img.shields.io/badge/version-0.2.6-5b9dff)](https://github.com/xiaoer2021/emterm/releases)
[![platform](https://img.shields.io/badge/platform-Windows%2010%2F11%20x64-5b9dff)](#安装)
[![license](https://img.shields.io/badge/license-MIT-7fd88f)](./LICENSE)
[![size](https://img.shields.io/badge/size-15%20MB-7fd88f)](#安装)

[下载最新版](https://github.com/xiaoer2021/emterm/releases/latest) · [功能](#功能) · [快捷键](#快捷键) · [从源码构建](#从源码构建)

</div>

[![主界面](docs/screenshots/main.png)](docs/screenshots/main.png)

---

## 亮点

- **工具面板是"抽屉"，不是浮层**：打开时窗口自动加宽、图标条收起，**终端列数一格都不变**；收起时窗口还原。不是那种盖住半个屏幕的悬浮窗。
- **不用装 agent 就能看服务器状态**：连上 Linux 主机点「工具」，CPU / 内存 / 磁盘 / 网络 / 负载趋势 / 分区 / 网卡 / 路由 / 监听端口 / 进程排行直接从 `/proc`、`/sys` 读，零依赖、不留文件；还带 Docker 容器、常用服务（nginx、mysql、redis、sshd、k3s…）和 K8s 概览。
- **命令补全带中文注释**：内置 900+ 条运维命令（systemd、防火墙、Docker、K8s、MySQL/PG/Redis、LVM、NFS、日志排查…），每条都有中文说明；输入两个字符就在光标下方弹出完整列表，`↑↓` 选、`Tab` 补全、回车直接执行，自己敲过的命令也会进这台设备的历史。
- **文件直接拖进终端就上传**：从资源管理器把文件或整个目录拖到终端画面上，松手就传到那台机器的**当前目录**（跟 `cd` 走，shell 通过 OSC 7 上报路径），走 SFTP/SSH，不用另开传输窗口。
- **文件传输是双栏平铺**：左边本机、右边远程，都按图标铺开；双击即传，多选累加，右键复制/粘贴式传输，传完自动高亮并滚到那个文件。
- **输出高亮一眼看到重点**：20 条可开关、可改色、可改正则的规则（URL、IPv4/IPv6、时间戳、UUID、ERROR/WARN/INFO、成功/失败、内存大小、文件路径、MAC、彩虹括号），长日志一秒扫完。
- **端口转发像跳板机一样用**：本地 / 远程 / SOCKS5 三种，内置 MySQL、Redis、PostgreSQL、内网 Web、MongoDB 预设，点一下填好，直接「添加并启动」。流量走 SSH，不动服务器防火墙。
- **单文件、加密、可自助更新**：整个程序只有一个 exe，配置存在 `%APPDATA%\EmTerm\config.bin`，用 Windows DPAPI 加密（换电脑解不开，也就带不走密码）。启动后静默检查新版本，只在标题栏版本号后面亮一个呼吸红点——不弹窗、不偷跑流量，点进去才看说明、才下载、才替换。

---

## 界面预览

**工具面板滑出：窗口变宽，终端列数不变**

[![工具面板滑出](docs/screenshots/tools-drawer.gif)](docs/screenshots/tools-drawer.gif)

**把文件拖进终端：松开就传到当前目录**

| 悬停时的提示 | 上传进度 |
| --- | --- |
| [![拖入终端](docs/screenshots/drop.png)](docs/screenshots/drop.png) | [![上传进度](docs/screenshots/drop-upload.gif)](docs/screenshots/drop-upload.gif) |

**文件传输（本机 ⇄ 远程） / 端口转发（带常用预设）**

| 文件传输 | 端口转发 |
| --- | --- |
| [![文件传输](docs/screenshots/transfer.png)](docs/screenshots/transfer.png) | [![端口转发](docs/screenshots/forwards.png)](docs/screenshots/forwards.png) |

**处理器 / 负载趋势 · 常用服务（Docker + systemd）**

| 处理器 | 常用服务 |
| --- | --- |
| [![处理器](docs/screenshots/tools-cpu.png)](docs/screenshots/tools-cpu.png) | [![常用服务](docs/screenshots/tools-docker.png)](docs/screenshots/tools-docker.png) |

**外观设置 · 高亮规则**

| 设置 | 高亮规则 |
| --- | --- |
| [![设置](docs/screenshots/settings.png)](docs/screenshots/settings.png) | [![高亮规则](docs/screenshots/highlight.png)](docs/screenshots/highlight.png) |

**版本更新：只在版本号后面亮一个红点，点开才看说明、才下载**

[![版本更新](docs/screenshots/update.png)](docs/screenshots/update.png)

---

## 功能

**连接与终端**
- SSH 密码 / 私钥认证，主机指纹首次确认后写入 `known_hosts`，指纹变化直接告警
- 多标签、分屏（左右/上下，按"会话组"成组打开）、沉浸式全屏
- WebGL 渲染、UTF-8/emoji、鼠标协议、可配回滚行数、行号、光标闪烁
- 连接自动挂彩色提示符（bash/zsh），并通过 OSC 7 上报当前目录
- 中文错误：认证失败、端口未开、超时、拒绝连接都会给出原因和排查方向，同时保留原始报错

**外观**
- 29 套终端配色（Dracula、Catppuccin、Solarized、One Half、Gruvbox、Monokai、GitHub…）
- 深色/浅色一键切换，切换时自动选中该组的默认主题
- 字体（内置 Cascadia Mono，随 exe 打包）、字号、字重、行高、内边距都可调

**效率**
- `Ctrl+Space` 呼出会话搜索，输入名称/用户/IP 过滤，回车直连
- 命令补全面板 + 每台设备独立的历史命令
- 输出高亮规则（20 条正则，可改可关）
- 传输进度、上传圆环、通知统一在顶部居中出现

**运维**
- 设备监控：综合 / 处理器 / 内存 / 磁盘 / 网络 / 常用服务 / K8s
- 大文件查找（扫出占满磁盘的文件）
- 监听端口、连接状态、路由表、Docker 容器、systemd 服务

---

## 安装

1. 打开 [Releases](https://github.com/xiaoer2021/emterm/releases/latest)，下载 `emterm-vX.Y.Z-windows-amd64.exe`
2. 放到任意目录，双击运行（免安装，绿色的）

**系统要求**：Windows 10 / 11 x64 + [WebView2 Runtime](https://developer.microsoft.com/microsoft-edge/webview2/)（Win11 自带；Win10 如果缺，程序启动时会弹出带进度条的安装向导）。

> 密码只在本机可解（DPAPI 绑定 Windows 账户），把 `%APPDATA%\EmTerm` 拷到别的电脑后需要重新填一次密码。

---

## 快捷键

| 快捷键 | 作用 |
| --- | --- |
| `Ctrl+Shift+T` | 新建会话 |
| `Ctrl+Shift+W` | 关闭当前标签 |
| `Ctrl+Shift+F` | 打开文件传输窗口 |
| `Ctrl+Space` | 搜索并连接会话 |
| `Ctrl+Tab` / `Ctrl+Shift+Tab` | 切换标签 |
| `Ctrl+Shift+C` / `Ctrl+Shift+V` | 复制 / 粘贴 |
| `Ctrl+鼠标滚轮` | 缩放字号 |
| `Esc` | 关闭面板 / 退出沉浸式 |

鼠标：选中即复制，右键粘贴（有选中内容时右键为复制），中键关闭标签，把文件拖进终端即上传。

---

## 从源码构建

```powershell
# 依赖：Go 1.21+、Node 18+、wails CLI、WebView2 Runtime
go install github.com/wailsapp/wails/v2/cmd/wails@latest
wails build
# 产物：build\bin\emterm.exe
```

开发模式（前端热更新）：`wails dev`

### 测试

```powershell
go test ./...                  # 后端：DPAPI、存储、SSH、SFTP、转发（内置测试 SSH 服务器）
cd frontend; npm run build
node smoke.mjs                 # 界面冒烟：无头 Chrome + 模拟后端，截图输出到 build\ui-*.png
node shots.mjs                 # 重新生成 README 的截图和动图（docs\screenshots，需要 Python + Pillow）
```

本地联调用的 SSH 服务器：

```powershell
go run ./cmd/devsshd -addr 127.0.0.1:2222 -user test -pass secret -root .\tmp
# 然后在 EmTerm 里新建会话：127.0.0.1:2222 / test / secret
```

### 发布新版本

1. 改 `app.go` 的 `appVersion`（如 `0.2.6`）
2. `git tag v0.2.6 && git push --tags`
3. 基于 tag 建 Release，上传 `build\bin\emterm.exe`
4. Release 正文就是客户端「版本更新」面板里显示的说明

客户端的更新源在 `app_update.go` 的 `updateRepo`；fork 后可以改这一行，或构建时覆盖：
`wails build -ldflags "-X main.updateRepo=你的用户名/emterm"`

---

## 数据与代码结构

```
%APPDATA%\EmTerm\config.bin     # 会话与设置（DPAPI 加密，纯二进制）
%APPDATA%\EmTerm\known_hosts    # 已信任的主机密钥
```

```
app.go / app_sftp.go / app_transfer.go / app_drop.go / app_forward.go
                                   暴露给前端的接口与事件
internal/store                     配置持久化 + DPAPI
internal/sshx                      SSH 连接、终端、SFTP、端口转发、错误中文化
frontend/src                       xterm 终端、会话侧栏、传输窗口、拖动上传、对话框
```

图形桌面（VNC over SSH）后端与 noVNC 视图仍在仓库里（`app_desktop*.go`、`desktop.ts`），但界面没有入口，暂不作为可用功能。

## 已知限制

- 仅 Windows（依赖 DPAPI 与 Wails/WebView2）
- 拖拽上传需要 WebView2 113+（旧版拿不到拖入文件的真实路径）
- 设备监控只支持 Linux（读 `/proc`、`/sys`）
- 远程当前目录依赖 shell 的 OSC 7 上报，换 fish 等未挂钩子的 shell 时回到主目录
- 只支持密码 / 私钥认证，暂未接 ssh-agent、ProxyJump
- 删除目录只删空目录（不做递归删除）
- 不支持本地 shell / 串口 / telnet

## 许可证

MIT，见 [LICENSE](./LICENSE)。
