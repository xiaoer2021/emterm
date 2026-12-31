<div align="center">

<img src="build/appicon.png" width="104" alt="EmTerm" />

# EmTerm

**Windows 上的 SSH 终端 · 文件传输 · 端口转发，一个 15 MB 的绿色 exe**

不用装 .NET、不用装 Electron，双击就跑；连上就自带监控面板，不用在服务器上装 agent。

[![version](https://img.shields.io/badge/version-0.4.26-5b9dff)](https://github.com/xiaoer2021/emterm/releases)
[![platform](https://img.shields.io/badge/platform-Windows%2010%2F11%20x64-5b9dff)](#安装)
[![license](https://img.shields.io/badge/license-MIT-7fd88f)](./LICENSE)
[![size](https://img.shields.io/badge/size-15%20MB-7fd88f)](#安装)

[下载最新版](https://github.com/xiaoer2021/emterm/releases/latest) · [功能](#功能) · [快捷键](#快捷键) · [从源码构建](#从源码构建)

</div>

![主界面](docs/screenshots/main.png)

---

## 亮点

- **工具面板是"抽屉"**：打开时窗口加宽、图标条收起，**终端列数一格不变**，不是盖住半个屏幕的悬浮窗
- **不用装 agent 看服务器状态**：CPU / 内存 / 磁盘 / 网络 / 路由 / 端口 / 进程全部直接读 `/proc`、`/sys`，还带 Docker、Nginx、systemd、K8s
- **服务能启停**：Nginx 启停/重载、Docker 服务与单个容器启停、防火墙开关，都在面板上点
- **进程看得懂也能安全收拾**：`java -jar dsh-8080.jar` 直接显示成业务名，能看它的日志，能先 SIGTERM 让它自己收尾
- **Nginx 配置能改**：内置编辑器带高亮、指令补全和模板，保存时自动 `nginx -t`，通过才 reload，不通过自动还原
- **日志会告诉你哪里坏了**：按次数列出具体报错，每条给「是什么 / 怎么处理 / 原始日志」
- **命令补全带中文注释**：900+ 条运维命令，输入两个字符就在光标下方弹出，`Tab` 或回车只补全、不直接执行（要执行再按一次回车）
- **文件拖进终端就上传**：拖到终端画面上松手，直接传到那台机器的**当前目录**（跟着 `cd` 走）
- **端口转发像跳板机**：本地 / 远程 / SOCKS5，内置 MySQL、Redis、PG 等预设，点一下就能用，不动服务器防火墙
- **AI 运维助手**：`Ctrl+Space` 复刻搜索框提问，自动带终端上下文；四档权限（每次询问 / 自动接收编辑（默认）/ 计划模式 / 完全访问），查看和编辑直接执行、真正有风险的操作才弹授权框（`2>&1`、`2>/dev/null` 等描述符重定向不再误拦截）；操作结果可展开原始输出，输入框上方新增可收起的**悬浮 Todo 列表**（默认收起显示进度，展开看全部步骤与成功/失败）；写文件走 base64 直写不再把 EOF 写进文件；侧边栏多会话、内嵌历史会话列表（显示最后使用时间）、模型自动识别；输入框右侧发送/停止按钮，处理中可一键停止。**对话请求不再设 120 秒硬超时**：慢模型或 AI 代理排队时会一直等下去（可随时点停止），连不上地址 / 代理没启动 / 代理或模型返回 5xx 会立刻报错并写明原因，方便区分是网络/代理问题还是服务端问题
- **换电脑一键迁移配置**：「关于」弹窗里 EmTerm 标题后面有「导出配置」「导入配置」：导出会把当前设备的全部会话（含保存的登录密码、私钥口令、VNC 密码、端口转发）、系统与 AI 设置、窗口尺寸、known_hosts 以及 AI 对话历史、命令历史、高亮规则、界面布局等全部本地数据打包成一个口令加密的 `.emcfg` 文件（scrypt + AES-256-GCM）；新电脑点「导入配置」输入同一个密码即可还原，导出的密码用本机 DPAPI 重新加密，换电脑 / 换 Windows 用户也能直接用
- **单文件 + 加密 + 后台更新**：一个 exe，配置用 DPAPI 加密；有新版本只在版本号后亮红点，下载在后台跑；下好之后直接关窗口就会自动换新版重启，也可以点「立即重启」

---

## 界面预览

**把文件拖进终端：松开就传到当前目录**

| 悬停时的提示 | 上传进度 |
| --- | --- |
| ![拖入终端](docs/screenshots/drop.png) | ![上传进度](docs/screenshots/drop-upload.gif) |

**文件传输（本机 ⇄ 远程） / 端口转发（带常用预设）**

| 文件传输 | 端口转发 |
| --- | --- |
| ![文件传输](docs/screenshots/transfer.png) | ![端口转发](docs/screenshots/forwards.png) |

**工具面板：一级只有 6 个页签，其余都收进分组**

![工具总览](docs/screenshots/tools-overview.png)

| 资源（处理器/内存/磁盘/网络） | 进程（识别 java/python，可安全结束、看日志） |
| --- | --- |
| ![内存](docs/screenshots/tools-mem.png) | ![进程](docs/screenshots/tools-proc.png) |

| 路由（在用出口 / 策略 / 系统分离，新建即开机自启） | 防火墙（放行端口下拉 + 端口测试） |
| --- | --- |
| ![路由](docs/screenshots/tools-route.png) | ![防火墙](docs/screenshots/tools-firewall.png) |

| Docker（服务与容器启停、日志按级别上色） | 容器日志 |
| --- | --- |
| ![常用服务](docs/screenshots/tools-docker.png) | ![容器日志](docs/screenshots/docker-log.png) |

**日志：按次数列出具体报错，每条给「是什么 / 怎么处理 / 原始日志」**

![日志](docs/screenshots/tools-logs.png)

**Nginx：面板里启停服务、改配置**

| Nginx 面板 | 配置编辑器（高亮 + 补全 + 模板，保存自动 nginx -t） |
| --- | --- |
| ![Nginx](docs/screenshots/tools-nginx.png) | ![配置编辑器](docs/screenshots/nginx-editor.png) |

**工具显示与排序：隐藏不需要的、拖动排序、二级可以提成一级**

![工具显示与排序](docs/screenshots/tool-settings.png)

**外观设置 · 高亮规则**

| 设置 | 高亮规则 |
| --- | --- |
| ![设置](docs/screenshots/settings.png) | ![高亮规则](docs/screenshots/highlight.png) |

**版本更新：只在版本号后面亮一个红点，下载在后台；下好后关窗口就自动升级**

![版本更新](docs/screenshots/update.png)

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
- 会话列表宽度、工具面板宽度都能拖，宽度会记住

**效率**
- `Ctrl+Space` 呼出 AI 助手（原会话搜索改为未连接时的选择流程），输入问题直接问 AI
- 命令补全面板 + 每台设备独立的历史命令
- 输出高亮规则（20 条正则，可改可关）
- 传输进度、上传圆环、通知统一在顶部居中出现

**AI 助手**
- 兼容 OpenAI `/v1/chat/completions` 的接口，可填地址、Key 和模型；「自动识别」从 `/v1/models` 拉取模型列表
- `Ctrl+Space` 弹出搜索框式窗口，未连接会话时先选择会话；**每次按 `Ctrl+Space` 都从空白会话开始**（上一段有内容才会新开；空白对话不会重复堆出多个「新对话」，旧对话仍在侧边栏会话列表里）；侧边栏 AI 页签支持多会话、自动命名和快捷问题
- 输入框上方一直显示「当前会话」（备注 + IP，掉线变灰点），弹窗里是顶部工具条、侧边栏是贴着输入框的胶囊，一眼确认问的是哪台机器
- 可选择附带终端上下文（会话信息、当前目录、选中文本、最近输出）；回复按 Markdown 渲染（标题、列表、**表格**、代码块配色），正文和自己的提问都能直接选中复制，命令逐条列出，可「复制」、单条「运行命令」，也可以直接用代码块右上角的「运行全部」批量执行（弹窗里点完自动收起）
- **运行前先授权**：点「运行命令 / 运行全部」会弹出确认框，写清本次事项、解决什么问题、要执行哪几条命令、每条会导致什么（sudo 提权、装包、重启服务、覆盖文件、删库、重启关机、改防火墙等高危项单独标红），同意后才逐条写进终端执行；取消则一条都不跑；**取消按钮带 30 秒倒计时，到点没选自动拒绝**；**点弹窗外或按 Esc 不会关闭授权框**（会抖一下提示，必须点「允许运行」或「取消」明确选择），切到别的窗口时倒计时暂停、回来后自动重置为 30 秒
- **批量执行有进度**：同意后命令按顺序逐条回车，终端右下角显示「运行中 3/10 · 命令」，可随时点「停止」中断后续命令；某条卡住（等密码、等 Y/n 确认、90 秒无输出）会停下来并点名是哪条命令，不会闷着头往下灌
- **AI 能直接动手，但改之前先问**：权限下拉有四档——每次询问（所有操作都弹授权）、自动接收编辑（默认，查看和编辑直接执行；命令分类查内置风险表，`java -version 2>&1`、`2>/dev/null`、`>&1` 这类伪风险写法按只读处理，删除/清空/卸载/安装/启停服务/提权/改权限/敏感文件等真正风险操作才弹授权）、计划模式（只输出方案和 Todo，不操作设备）、完全访问（全部直接执行）。拿真实输出作答，回答下方「AI 实际操作了 N 条」**默认整组收起**，标题上直接列查看/编辑/风险/失败/未执行的数量，点开再看逐条命令和真实输出，命令再多也不会把结论挤出屏幕；授权框里写清本次事项、要执行的命令和影响，你点「允许运行」它才真正执行，拒绝就只给手动步骤
- **AI 产出文件默认存本机，并显示文件卡片**：交付给用户的产出物（报告、文档、表格、Windows 脚本等）由 AI 用 `[[save: 文件名 | 用途描述]]` 保存到本机「文档\EmTerm」（文件名自动按「标题_主机IP_日期-时间戳」生成，例如 `安全报告_192.168.30.83_20261223-115959.html`，同一秒重名再加序号不覆盖）；需要在服务器生效的配置/部署脚本仍用 `[[write: 路径 | 用途描述]]` 写到服务器，两边都要就都生成，互不影响。每个产出在对话里显示**文件卡片**：左侧文件图标 + 文件名，下方文件大小与用途描述，右侧居中按钮；本机文件点「打开」直接用系统默认程序打开（不用再下载一份），服务器文件点「下载」弹出系统「另存为」由你选择保存位置（经 SFTP 下载，保存完成后自动打开所在文件夹并选中该文件）。模型配置里可选「AI 生成文件位置」：智能判断（推荐）/ 总是本机 / 总是服务器
- **任务没做完不会停在计划上等回复**：模型只回「先判断…再决定…」这类计划或进度说明、而 Todo 里还有未完成步骤时，后端会自动催它继续执行（最多续 5 次），不需要你手动催；确实缺少只能由用户提供的信息（密码、外部地址等）或是在向你提问时才会停下
- **悬浮 Todo 列表**：悬浮在 AI 输入框上方，默认收起只显示当前进度（完成数、进行中、待处理、失败），点击展开查看全部步骤，进行中 / 成功 / 失败一目了然。Todo 跟随 AI 会话保存，断开重连、重启软件后还在；AI 处理结束后不再残留转圈的「进行中」（按真实执行结果落实为成功 / 失败 / 未完成）
- **会话与页签**：会话右键「复制会话」为同一会话再开一个终端标签；「另存为…」生成副本会话并立即打开编辑框改名字/用户；顶部终端页签可左右拖拽排序；对话上翻后底部中间出现小巧的深色圆形向下箭头，一键回到最新；「+ 新建对话」旁的「历史会话」会把 AI 会话区切换成内嵌列表，显示每段对话的最后使用日期+时间，点一条直接打开，不再弹窗；输入框右侧的发送按钮空内容置灰、有内容高亮，AI 处理中变成停止按钮，可随时停止当前会话
- **从其它 SSH 客户端导入会话**：侧边栏「新建会话」旁的「导入会话」打开后自动扫描本机 iShellPro（`ishellpro.db`）、Xshell（`.xsh`）、MobaXterm（`MobaXterm.ini` / `.mxtsessions` / 注册表）、OpenSSH（`~/.ssh/config`）和 SecureCRT（`Sessions/*.ini`），也可以手动填路径或选文件 / 文件夹。全程只读源客户端（iShellPro 数据库先复制到临时目录再读，不改源文件）；iShellPro、Xshell、MobaXterm、SecureCRT 本机保存的登录密码会自动解密带入，导入后可直接连接（iShellPro 的私钥口令也会带入）；源客户端设了主密码 / 配置口令、换了电脑或当前 Windows 用户不匹配时解不开，仍会照常导入但不带密码并在备注提示。按「用户@主机:端口」自动跳过 EmTerm 已有或本次重复的会话，已有会话缺凭据而源里有密码时会自动补全，非 SSH 会话标「不支持」，导入的统一放到「未分组」
- **同一段会话记得上文**：追问「具体的登录和失败日志呢」会把这段会话最近几轮问答一起带给模型
- **思考中有动的反馈**：等待模型或正在执行命令时显示转圈动画和「AI 正在思考…（执行 df -hT）」；模型响应慢或代理排队时请求一直等待，不会 2 分钟就被掐断；连续采集/执行**总轮数不设上限**（单条回复最多 8 个操作），会一直做到模型给出最终结论，或你点右侧停止按钮为止
- **脚本不会被误当成命令逐行跑**：带 shebang、函数定义、`if/for/while`、`set -e` 的代码块识别成整段脚本，只给「复制全部 / 填入终端」，不会拆出一堆「运行命令」按钮（拆开执行必然报错）

**运维**
- 页签按组收拢：**综合 · 资源 · 进程 · 服务 · 网络 · 日志**，⚙ 里能隐藏、排序、把二级提成一级
- 设备监控：CPU / 内存 / 磁盘 / 网络，全部读 `/proc`、`/sys`，不需要装 agent
- **进程**：识别 java / python / node / nginx / mysql 等并显示真实业务名（如 `dsh-8080.jar`），带搜索、业务进程/全部/我的用户筛选；「安全结束」先发 SIGTERM；「日志」自动定位 systemd 单元 / journal / 输出文件
- **服务**：Docker 服务与单个容器启停、容器日志（最近 100/300 条、实时 50 条，按级别上色）；Nginx 启停/重载；systemd 服务；K8s 节点与 Pod
- **Nginx 配置**：高亮 + 指令补全 + 模板（反代/HTTPS/WebSocket/负载均衡），保存前自动 `nginx -t`，通过才 reload，失败自动还原；新建配置可选目录
- **防火墙**：firewalld 启停/开机自启、放行端口（下拉列表可搜索、逐条删除）、端口测试、iptables 规则按链解析并可隐藏 Docker
- **路由**：默认出口/本机网段一眼可见，策略路由与系统路由分开；新建路由可勾选写进 `/etc/rc.local` 实现开机生效，并自动检测是否已持久化
- **日志**：`journalctl` 或 `/var/log/*`，把具体报错按次数列出来，每条给「是什么（原因）/ 怎么处理 / 时间跨度 / 来源服务 / 原始日志」
- 大文件查找（扫出占满磁盘的文件）

---

## 安装

1. 打开 [Releases](https://github.com/xiaoer2021/emterm/releases/latest)，下载 `emterm.exe`
2. 放到任意目录，双击运行（免安装，绿色的）

**系统要求**：Windows 10 / 11 x64 + [WebView2 Runtime](https://developer.microsoft.com/microsoft-edge/webview2/)（Win11 自带；Win10 如果缺，程序启动时会弹出带进度条的安装向导）。

> 密码只在本机可解（DPAPI 绑定 Windows 账户），把 `%APPDATA%\EmTerm` 拷到别的电脑后需要重新填一次密码。
> 换电脑迁移请用「关于 → 导出配置」导出加密文件，在新电脑「关于 → 导入配置」输入同一个密码还原（会话密码会用新电脑的 DPAPI 重新加密，可直接连接）。

---

## 快捷键

| 快捷键 | 作用 |
| --- | --- |
| `Ctrl+Shift+T` | 新建会话 |
| `Ctrl+Shift+W` | 关闭当前标签 |
| `Ctrl+Shift+F` | 打开文件传输窗口 |
| `Ctrl+Space` / `Ctrl+K` | 打开 AI 助手搜索框 |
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

> 改了界面之后：先跑 `node smoke.mjs` 看 `build\ui-*.png` 有没有问题，再把需要的截图拷进 `docs\screenshots` 并更新下面的「界面预览」。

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

### 更新下载走哪条网络

- 代理：优先 `HTTPS_PROXY`/`HTTP_PROXY` 环境变量，没有就读 Windows「Internet 选项」里的手动代理
  （`ProxyEnable` + `ProxyServer`），都没有再直连。桌面双击启动的 exe 没有代理环境变量，
  以前会白白绕开系统代理。
- 兜底：代理这条走不通（拒绝连接、超时、隧道 502）就自动改直连再试一次，两样都失败才报错；
  代理软件关了但 IE 代理设置还留着时，不至于把更新彻底卡死。
- 下载：面板里已经拿到资源地址和大小，点「立即下载」不会再重新查一遍 Release，
  网络抖动时不会因为「检查」失败而下载不了。
- 速度：单个连接常被限到几十 KB/s，所以按 `Range` 切成多段并发拉（4~8 段，实测 3~4 倍），
  每段独立连接才能真并行；代理扛不住并发会自动降档，最后退回单连接 + 断点续传。
- 重启升级：新 exe 先复制到程序同目录（不从 `%TEMP%` 直接跑，避免被安全软件拦），
  再由它等旧进程退出后覆盖；覆盖失败会弹系统提示并说明手动替换路径，不再「点了没反应」。
- 下好之后不用管：关窗口（或点「立即重启」）都会走上面这套替换流程；点开面板时直接显示
  已下载状态，不会再查一次线上版本让你干等。

---

## 数据与代码结构

```
%APPDATA%\EmTerm\config.bin     # 会话与设置（DPAPI 加密，纯二进制）
%APPDATA%\EmTerm\known_hosts    # 已信任的主机密钥
%APPDATA%\EmTerm\WebView\      # AI 会话历史、命令历史、界面布局等本地数据（路径固定，升级不丢）
```

> 旧版本把本地数据放在 `%APPDATA%\<exe 文件名>\`，换个文件名（带版本号的发布包、升级后改名）就成了一份空数据，
> AI 历史被切成好几份、窗口里只看得到其中一份。
> 现在：
>
> - 数据统一放在 `%APPDATA%\EmTerm\WebView\`，与 exe 文件名无关。
> - 只认我们自己的键前缀 `emterm.`：**不管存在哪个目录下**（哪怕目录名完全不认识），只要里面是我们的数据就算。
> - 每次启动都会把所有旧目录里的数据**合并**进来（不是只挑一个）：AI 历史按对话 ID 去重，全部保留；
>   命令历史同一条取条数更多的；界面设置（面板宽度、布局、打开的页签…）**只认最后一次在用的那份数据**，
>   旧目录里早就收掉 / 改掉的过时布局不会被翻出来。旧目录原样保留，只读不删。
> - AI 权限每次打开都是「自动接收编辑」，不记住上次选的档位；运行期间临时切的只在这次有效。
> - AI 会话历史的键名统一成 `emterm.ai.v2.<设备>.<对话ID>`，设备 = `user@host:port`，
>   也就是「前缀 + 连接的设备 + 会话 ID」。旧的 `emterm.ai.history.<保存的会话ID>` 第一次启动时自动改写，
>   以后新建的对话都按这个规范自动存。

```
app.go / app_sftp.go / app_transfer.go / app_drop.go / app_forward.go
                                   暴露给前端的接口与事件
app_proc.go                        进程列表（识别 java/python/node）、安全结束、进程日志
app_route.go                       路由表 / 策略、新建与删除、开机自启写入
app_docker.go                      Docker 服务与容器操作、容器日志
app_nginx.go                       Nginx 状态、启停、配置读写（备份 / nginx -t / reload）
app_logs.go                        日志采集与归类、具体报错清单
app_ai.go                          AI 助手：chat completions 调用、模型列表识别、只读命令直接执行、写操作授权后执行
app_ai_local.go                    AI 本机产出（[[save]] 落盘到「文档\EmTerm」）与文件卡片「下载」另存为 / SFTP 下载
app_import.go                      从 iShellPro / Xshell / MobaXterm / OpenSSH / SecureCRT 只读扫描并导入会话
app_backup.go                      关于 → 导出/导入配置：口令加密（scrypt + AES-256-GCM）的 .emcfg 全量备份与还原
internal/store                     配置持久化 + DPAPI + 备份导入导出
internal/sshx                      SSH 连接、终端、SFTP、端口转发、错误中文化
frontend/src                       xterm 终端、会话侧栏、传输窗口、拖动上传、AI 面板、命令授权与批量运行、Markdown 渲染、工具面板
```

图形桌面（VNC over SSH）后端与 noVNC 视图仍在仓库里（`app_desktop*.go`、`desktop.ts`），但界面没有入口，暂不作为可用功能。

## 已知限制

- 仅 Windows（依赖 DPAPI 与 Wails/WebView2）
- 拖拽上传需要 WebView2 113+（旧版拿不到拖入文件的真实路径）
- 设备监控只支持 Linux（读 `/proc`、`/sys`）
- **非 root 登录时**：别的用户的进程只能看到名字（看不到完整命令/路径），也只能结束自己的进程；防火墙、路由、Nginx 的写操作需要 root
- 路由的「开机自动生效」写入 `/etc/rc.local`，需要 root；没有该文件会自动创建
- 日志分析依赖 `journalctl` 或 `/var/log/{messages,syslog,secure,auth.log,kern.log}`
- 远程当前目录依赖 shell 的 OSC 7 上报，换 fish 等未挂钩子的 shell 时回到主目录
- 只支持密码 / 私钥认证，暂未接 ssh-agent、ProxyJump
- 删除目录只删空目录（不做递归删除）
- 不支持本地 shell / 串口 / telnet

## 许可证

MIT，见 [LICENSE](./LICENSE)。
