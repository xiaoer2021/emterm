package main

import (
	"crypto/rand"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"emterm/internal/sshx"
	"emterm/internal/store"
)

// 远程桌面「准备」：探清远程到底是 X11 还是 Wayland、装没装 VNC、桌面在不在跑，
// 然后该装就装、该起就起。全部逻辑放在远程的一段 sh 里，Go 只负责解析它的输出。
//
// 脚本只输出三类行：
//
//	S:xxx  给用户看的步骤说明（中文）
//	I:xxx  原始日志（安装/启动报错之类）
//	k:v    机器可读的事实
const desktopProbeScript = `MODE="${EMTERM_MODE:-facts}"
INSTALL="${EMTERM_INSTALL:-0}"
VNCPASS="${EMTERM_VNCPASS:-}"
VLOG=/tmp/emterm-vnc.log
ILOG=/tmp/emterm-install.log

say() { printf 'S:%s\n' "$*"; }
kv() { printf '%s:%s\n' "$1" "$2"; }
raw() { sed 's/^/I:/'; }

listening() {
  if command -v ss >/dev/null 2>&1; then
    ss -ltn 2>/dev/null | awk '{print $4}' | grep -qE "[:.]$1\$"
  elif command -v netstat >/dev/null 2>&1; then
    netstat -ltn 2>/dev/null | awk 'NR>2{print $4}' | grep -qE "[:.]$1\$"
  else
    return 1
  fi
}

osname=$(. /etc/os-release 2>/dev/null; printf '%s' "${PRETTY_NAME:-}")
[ -n "$osname" ] || osname=$(uname -sr 2>/dev/null)
kv os "$osname"
kv uid "$(id -u 2>/dev/null)"

pm=
for c in apt-get dnf yum zypper pacman apk; do
  if command -v "$c" >/dev/null 2>&1; then pm=$c; break; fi
done
kv pm "$pm"

xorg=0
ps -eo comm= 2>/dev/null | grep -qx 'Xorg' && xorg=1
xwayland=0
ps -eo comm= 2>/dev/null | grep -qx 'Xwayland' && xwayland=1
kv xorg "$xorg"
kv xwayland "$xwayland"

disp=
if [ -S /tmp/.X11-unix/X0 ]; then
  disp=:0
else
  for f in /tmp/.X11-unix/X*; do
    if [ -S "$f" ]; then disp=":${f##*/X}"; break; fi
  done
fi
kv display "$disp"

owner=
for p in gnome-shell plasmashell kwin_wayland xfce4-session mate-session lxsession cinnamon startplasma-wayland; do
  owner=$(ps -eo user=,comm= 2>/dev/null | awk -v n="$p" '$2==n{print $1; exit}')
  if [ -n "$owner" ]; then break; fi
done
kv owner "$owner"

if [ "$xorg" = 1 ]; then
  sess=x11
elif [ "$xwayland" = 1 ]; then
  sess=wayland
else
  sess=none
fi
kv session "$sess"

xa=
for f in /run/user/*/gdm/Xauthority /run/user/*/gdm/xauthority /run/user/*/lightdm/xauth* /run/user/*/.mutter-Xwaylandauth.* /root/.Xauthority /home/*/.Xauthority; do
  if [ -f "$f" ] && [ -r "$f" ]; then xa=$f; break; fi
done
kv xauth "$xa"

bins=
for b in x11vnc vncserver tigervncserver Xtigervnc x0vncserver wayvnc krfb vino-server grdctl; do
  if command -v "$b" >/dev/null 2>&1; then bins="$bins $b"; fi
done
kv bins "$(echo $bins)"

# GNOME 自带远程桌面（grd）默认是 prompt 认证：每连一次都要在那台机器上点一次 Accept。
# 那个确认框一旦点不动（gnome-shell 的 portal 接口没响应、窗口被别的层挡着），画面就永远
# 出不来，而且客户端这边只会干等到超时。所以先把当前认证方式探出来，后面好决定要不要
# 直接改成密码模式——改完就再也不弹框，连接跟 SSH 一样干脆。
grd_auth=
if command -v gsettings >/dev/null 2>&1; then
  grd_auth=$(gsettings get org.gnome.desktop.remote-desktop.vnc auth-method 2>/dev/null | tr -d "'\"[:space:]")
fi
kv grdauth "$grd_auth"

# grd 是「每个登录用户自己的」服务，只有 SSH 进来的用户本身就是桌面主人时才配得动
me=$(id -un 2>/dev/null)
grd_ok=0
if command -v grdctl >/dev/null 2>&1 && { [ -z "$owner" ] || [ "$owner" = "$me" ]; }; then
  grd_ok=1
fi
kv grdok "$grd_ok"

# grd 在不少发行版上会在「客户端连上、开始抓屏」那一刻直接段错误退出
# （栈顶在 vnc_socket_grab_func / on_stream_param_changed，都是 pipewire 抓屏那段）。
# 客户端看到的现象就是「点完 Accept 立刻断开」，而服务端只留一行 core-dump。
# 这种崩溃是它自己的 bug，改认证方式、重启服务都救不了，只能换抓屏方式。
grd_crash=0
if command -v journalctl >/dev/null 2>&1; then
  grd_crash=$(journalctl --user -u gnome-remote-desktop --since '-2 hours' --no-pager 2>/dev/null | grep -cE 'dumped core|core-dump')
fi
case $grd_crash in ''|*[!0-9]*) grd_crash=0 ;; esac
kv grdcrash "$grd_crash"

ports=
if command -v ss >/dev/null 2>&1; then
  ports=$(ss -ltn 2>/dev/null | awk '{print $4}' | grep -oE '[0-9]+$' | sort -un | awk '$1>=5900 && $1<=5910{print $1}' | tr '\n' ' ')
elif command -v netstat >/dev/null 2>&1; then
  ports=$(netstat -ltn 2>/dev/null | awk 'NR>2{print $4}' | grep -oE '[0-9]+$' | sort -un | awk '$1>=5900 && $1<=5910{print $1}' | tr '\n' ' ')
fi
kv ports "$(echo $ports)"

if [ "$MODE" != prepare ]; then
  exit 0
fi

# ---------- GNOME 自带远程桌面：改成密码模式，摆脱「点 Accept 没反应」 ----------
# grd 的 prompt 认证靠 gnome-shell 弹一个确认框、再回一个 token 给服务端。这一环特别脆：
# 点了没反应、或者那个框根本没人能点到，连接就永远停在「等确认」，客户端只能干等到超时。
# 密码模式没有这个来回，连上就直进——而且不用装任何东西。
grd_use_bus() {
  export XDG_RUNTIME_DIR="${XDG_RUNTIME_DIR:-/run/user/$(id -u 2>/dev/null)}"
  if [ -z "$DBUS_SESSION_BUS_ADDRESS" ] && [ -S "$XDG_RUNTIME_DIR/bus" ]; then
    export DBUS_SESSION_BUS_ADDRESS="unix:path=$XDG_RUNTIME_DIR/bus"
  fi
}

# 命令随版本变：新版是 vnc set-password PASSWORD（密码当位置参数传），
# 更早的 GNOME 只有交互式的 vnc password（喂两遍确认）。两种都试。
grd_set_pass() {
  grdctl vnc set-password "$1" >/dev/null 2>&1 && return 0
  printf '%s\n%s\n' "$1" "$1" | grdctl vnc password >/dev/null 2>&1 && return 0
  return 1
}

# 返回 0 成功、2 设不了密码、3 配置写了但端口没起来
grd_bring_up() {
  grd_use_bus
  # 认证方式：优先用 grdctl 自己提供的子命令，没有就直接写 gsettings
  grdctl vnc set-auth-method password >/dev/null 2>&1 ||
    gsettings set org.gnome.desktop.remote-desktop.vnc auth-method 'password' >/dev/null 2>&1
  gsettings set org.gnome.desktop.remote-desktop.vnc view-only false >/dev/null 2>&1
  grdctl vnc disable-view-only >/dev/null 2>&1
  grd_set_pass "$1" || return 2
  grdctl vnc enable >/dev/null 2>&1
  systemctl --user restart gnome-remote-desktop >/dev/null 2>&1
  i=0
  while [ $i -lt 25 ]; do
    if listening 5900; then return 0; fi
    i=$((i+1))
    sleep 1
  done
  return 3
}

grd_tail() {
  grd_use_bus
  say "gnome-remote-desktop 当前状态："
  grdctl status 2>&1 | sed -n '1,16p' | raw
  say "它的最近日志："
  journalctl --user -u gnome-remote-desktop -n 12 --no-pager 2>/dev/null | raw
}

# 某个端口上到底是不是 gnome-remote-desktop 在听？同用户的进程名 ss -ltnp 看得到。
# 必须按端口过滤：机器上可能同时有 x11vnc 在 5901、grd 在 5900，只按进程名 grep
# 会把两者混为一谈，进而误判要不要绕开。
# 判断不出来时按「是」处理——宁可多修一次，也别因为工具缺失漏修。
is_grd_listening() {
  p=${1:-5900}
  if ! ss -ltnp >/dev/null 2>&1; then
    return 0
  fi
  ss -ltnp 2>/dev/null | grep -E "[:.]$p[[:space:]]" | grep -q 'gnome-remote-desk'
}

# ---------- 有人已经在听，直接用 ----------
# 例外：GNOME 自带那个最近崩过就别再往里连了。它平时能听、连上就段错误退出，
# 从端口上看完全正常，只有真连一次才知道——所以这里靠崩溃记录提前避开。
grd_broken=0
if [ "${grd_crash:-0}" != 0 ] && [ "$sess" = x11 ]; then
  grd_broken=1
fi

for p in $ports; do
  if [ "$grd_broken" = 1 ] && [ "$p" = 5900 ] && is_grd_listening 5900; then
    say "远程 5900 上的 GNOME 自带屏幕共享最近崩溃过（段错误）：平时它正常在听，客户端一连上、开始抓屏它就退出"
    say "它的配置我不动，另外起一个 x11vnc 换端口抓 X11 画面，绕开这个崩溃"
    continue
  fi
  if [ "$p" = 5900 ] && [ "$grd_ok" = 1 ] && [ "$grd_auth" != password ] && [ -n "$VNCPASS" ] && is_grd_listening; then
    say "5900 上确实是 GNOME 自带的屏幕共享，但它现在是「每连一次都要在那台机器上点一次确认」的模式"
    say "那个确认框正是点了没反应、画面一直不出来的根源。改成密码模式，以后不用再点"
    grd_bring_up "$VNCPASS"
    case $? in
      0)
        say "改好了：密码认证，5900 已经重新在听，不再需要任何人去点确认"
        kv method grd
        kv port 5900
        kv grdpass "$VNCPASS"
        exit 0
        ;;
      2) say "认证方式没改成（设不了 VNC 密码），原因记在下面" ;;
      3) say "配置写进去了，但 5900 没有在 25 秒内重新起来" ;;
    esac
    grd_tail
    say "先按原样连，那台机器上还得点一次 Accept"
  fi
  say "远程已经有 VNC 在 $p 上监听，直接用它"
  kv method existing
  kv port "$p"
  exit 0
done

if [ "$sess" = none ]; then
  say "远程没有正在运行的图形会话（既没有 Xorg 也没有 Xwayland）"
  say "先登录到那台机器的桌面，再回来点一次"
  exit 3
fi

# ---------- 没人在听，但机器自带 GNOME 远程桌面：一个软件都不用装 ----------
# 崩过的就别再指望了——密码模式救不了段错误，白等 25 秒还得再崩一次。
if [ "$grd_ok" = 1 ] && [ "$grd_broken" != 1 ] && [ -n "$VNCPASS" ]; then
  say "这台机器自带 GNOME 远程桌面（grdctl），一个软件都不用装"
  say "直接开成密码模式：不装 x11vnc，也不需要任何人去点 Accept"
  grd_bring_up "$VNCPASS"
  case $? in
    0)
      say "开好了：5900 端口、密码认证，画面可以连了"
      kv method grd
      kv port 5900
      kv grdpass "$VNCPASS"
      exit 0
      ;;
    2) say "设 VNC 密码失败（多半是这台机器的密钥环没解锁），看下面的服务日志" ;;
    3) say "配置写进去了，但 5900 没有在 25 秒内起来，看下面的服务日志" ;;
  esac
  grd_tail
  say "GNOME 自带远程桌面没配起来，接着试别的办法"
fi

if [ "$sess" = wayland ]; then
  say "远程是 Wayland 会话（这是图形栈的限制，不是配置问题）：x11vnc 这类只认 X11 的抓屏工具在 Wayland 下拿不到整屏画面"
  say "办法一：在那台机器上打开「设置 → 共享 / 屏幕共享」（GNOME 端口 5900，KDE 用 krfb），把界面里设的密码填到本会话的「VNC 密码」，再点「重试」"
  say "办法二：注销后在登录界面点右下角齿轮，选带 Xorg 的会话（如 Ubuntu on Xorg）重新登录，再点「自动准备」"
  exit 4
fi

# ---------- X11：保证有能抓现有画面的 VNC（x11vnc 或 x0vncserver） ----------
# 麒麟 V10 / openEuler / 统信 UOS 这些国产系统的源里通常没有 x11vnc，但一定有
# tigervnc-server——它带的 x0vncserver 干的是同一件事：直接抓现有 X11 画面，
# 不经过 pipewire，所以 GNOME 自带共享那个段错误跟它无关。两个谁在就用谁。
VNCBIN=
if command -v x11vnc >/dev/null 2>&1; then
  VNCBIN=x11vnc
elif command -v x0vncserver >/dev/null 2>&1; then
  VNCBIN=x0vncserver
fi

if [ -z "$VNCBIN" ]; then
  if [ "$INSTALL" != 1 ]; then
    say "远程有 X11 会话，但没装能抓现有画面的 VNC（x11vnc / x0vncserver 都没有）"
    say "点下面的「自动准备远程桌面」，我会装一个并直接起起来"
    exit 5
  fi
  if [ -z "$pm" ]; then
    say "远程没有可用的包管理器，装不了 VNC 服务端"
    exit 6
  fi
  sudo=
  if [ "$(id -u 2>/dev/null)" != 0 ] && command -v sudo >/dev/null 2>&1; then
    sudo="sudo -n"
  fi
  say "先试装 x11vnc；软件源里没有的话（麒麟/欧拉这类系统很常见），自动改装 tigervnc-server"
  case $pm in
    apt-get)
      DEBIAN_FRONTEND=noninteractive $sudo apt-get install -y x11vnc >"$ILOG" 2>&1
      if ! command -v x11vnc >/dev/null 2>&1; then
        DEBIAN_FRONTEND=noninteractive $sudo apt-get update >"$ILOG" 2>&1
        DEBIAN_FRONTEND=noninteractive $sudo apt-get install -y x11vnc >>"$ILOG" 2>&1
      fi
      ;;
    dnf|yum) $sudo $pm install -y x11vnc >"$ILOG" 2>&1 ;;
    zypper) $sudo zypper --non-interactive install x11vnc >"$ILOG" 2>&1 ;;
    pacman) $sudo pacman -S --noconfirm --needed x11vnc >"$ILOG" 2>&1 ;;
    apk) $sudo apk add x11vnc >"$ILOG" 2>&1 ;;
  esac

  if command -v x11vnc >/dev/null 2>&1; then
    VNCBIN=x11vnc
  else
    say "x11vnc 装不上，改装 tigervnc-server（里面的 x0vncserver 效果一样）"
    case $pm in
      apt-get)
        DEBIAN_FRONTEND=noninteractive $sudo apt-get install -y tigervnc-standalone-server tigervnc-common >"$ILOG" 2>&1
        ;;
      dnf|yum) $sudo $pm install -y tigervnc-server tigervnc >"$ILOG" 2>&1 ;;
      zypper) $sudo zypper --non-interactive install tigervnc >"$ILOG" 2>&1 ;;
      pacman) $sudo pacman -S --noconfirm --needed tigervnc >"$ILOG" 2>&1 ;;
      apk) $sudo apk add tigervnc >"$ILOG" 2>&1 ;;
    esac
    if command -v x0vncserver >/dev/null 2>&1; then
      VNCBIN=x0vncserver
    fi
  fi

  if [ -z "$VNCBIN" ]; then
    say "x11vnc 和 tigervnc 都装不上，安装日志最后几行："
    tail -n 12 "$ILOG" 2>/dev/null | raw
    exit 7
  fi
  say "$VNCBIN 装好了"
fi

if [ -z "$disp" ]; then
  say "找不到 X 显示（/tmp/.X11-unix 是空的），桌面可能没在跑"
  exit 8
fi

# 挑一个没被占用的端口。GNOME 自带那个会死赖在 5900 上（哪怕一连上就崩），
# 所以崩过的话直接从 5901 起，别去抢它的位置，也别改它任何配置。
free_port() {
  p=$1
  while [ "$p" -le 5910 ]; do
    if ! listening "$p"; then printf '%s' "$p"; return 0; fi
    p=$((p+1))
  done
  return 1
}

if [ "$grd_broken" = 1 ]; then
  xport=$(free_port 5901)
else
  xport=$(free_port 5900)
fi
if [ -z "$xport" ]; then
  say "远程 5900–5910 都被占用了，找不到空端口给 x11vnc"
  exit 9
fi

# $1 = 可用的 xauth 文件（可为空）。两个二进制的参数不一样，分开写。
try_start() {
  if [ "$VNCBIN" = x11vnc ]; then
    if [ -n "$1" ]; then
      x11vnc -display "$disp" -auth "$1" -rfbport "$xport" -localhost -forever -shared -nopw -bg -o "$VLOG" >/tmp/emterm-vnc-start.log 2>&1
    else
      x11vnc -display "$disp" -auth guess -rfbport "$xport" -localhost -forever -shared -nopw -bg -o "$VLOG" >/tmp/emterm-vnc-start.log 2>&1
    fi
  else
    # x0vncserver：靠 XAUTHORITY 环境变量读认证，免密是 -SecurityTypes None（不是 -nopw）。
    # 用 nohup 脱钩，免得 SSH 会话一关把它一起杀掉。
    if [ -n "$1" ]; then
      nohup env DISPLAY="$disp" XAUTHORITY="$1" x0vncserver -rfbport "$xport" -localhost -SecurityTypes None >"$VLOG" 2>&1 &
    else
      nohup env DISPLAY="$disp" x0vncserver -rfbport "$xport" -localhost -SecurityTypes None >"$VLOG" 2>&1 &
    fi
  fi
  i=0
  while [ $i -lt 8 ]; do
    if listening "$xport"; then return 0; fi
    i=$((i+1))
    sleep 1
  done
  return 1
}

say "启动 $VNCBIN：DISPLAY=$disp、端口 $xport（只监听本机回环，靠 SSH 隧道访问）"
say "它直接读 X11 的显示内容，不经过 pipewire，所以 GNOME 那个崩溃跟它无关"
# 先带认证文件试；失败再退一步（x11vnc 自动 guess，x0vncserver 不带 XAUTHORITY）
if try_start "$xa"; then
  say "已经在 $xport 上监听，画面可以连了"
  kv method x11vnc
  kv port "$xport"
  exit 0
fi
say "第一次没起来，换个认证方式再试一次"
if try_start ""; then
  say "已经在 $xport 上监听，画面可以连了"
  kv method x11vnc
  kv port "$xport"
  exit 0
fi

say "$VNCBIN 起不来，日志最后几行："
tail -n 15 "$VLOG" 2>/dev/null | raw
tail -n 8 /tmp/emterm-vnc-start.log 2>/dev/null | raw
exit 9
`

// PrepareResult 是「自动准备」的结果，前端拿它显示过程并决定下一步。
type PrepareResult struct {
	OK      bool   `json:"ok"`
	Port    int    `json:"port"`
	Session string `json:"session"`
	Hint    string `json:"hint"`
	Log     string `json:"log"`
	// 走 GNOME 自带远程桌面时，这个是我们刚设到远程 grd 上的 VNC 密码，
	// 前端拿它直接连、顺手存进会话，用户不用自己去「屏幕共享」里设。
	Pass string `json:"pass"`
	// 这次是怎么把桌面弄起来的：grd / x11vnc / existing（远程本来就有服务在跑）
	Method string `json:"method"`
}

// vncFacts 是远程探测出来的事实，用来拼人话的诊断。
type vncFacts struct {
	OS       string
	PM       string
	Session  string // x11 / wayland / none
	Display  string
	Xauth    string
	Owner    string
	Bins     []string
	Ports    []int
	GrdAuth  string   // GNOME 自带远程桌面的认证方式：prompt / password / 空
	GrdOK    bool     // SSH 用户就是桌面主人，改得动它的配置
	GrdPass  string   // 我们刚设上去的密码（只有 prepare 才会带回来）
	GrdCrash int      // 最近两小时 gnome-remote-desktop 崩过几次（core-dump 计数）
	Method   string   // 这次用哪种方式把桌面弄起来的：grd / x11vnc / existing
	RawLines []string // 探测过程里除 k:v 之外的说明
}

func (f vncFacts) has(bin string) bool {
	for _, b := range f.Bins {
		if b == bin {
			return true
		}
	}
	return false
}

// hasAnyVNC 判断远程是否装了任意一种能用的 VNC 服务端。
func (f vncFacts) hasAnyVNC() bool {
	for _, b := range f.Bins {
		switch b {
		case "x11vnc", "vncserver", "tigervncserver", "Xtigervnc", "x0vncserver", "wayvnc", "krfb", "vino-server":
			return true
		}
	}
	return false
}

// wantsX11VNC 判断「现在打开桌面是不是注定白撞一次」。
// 只在 X11 会话下有意义：Wayland 里 x11vnc 抓不到整屏，硬装也没用。
func (f vncFacts) wantsX11VNC(port int, listening bool) bool {
	if f.Session != "x11" {
		return false
	}
	// GNOME 自带那个最近崩过：端口看着是通的，但客户端一连上它就退，连一次崩一次
	if f.GrdCrash > 0 {
		return true
	}
	if listening {
		return false
	}
	// 端口上根本没人听：手边有 x11vnc 就起，没有就装，总比让你看着「连不上」强
	return true
}

// otherPorts 返回除 port 之外还在监听的 VNC 端口。
func (f vncFacts) otherPorts(port int) []string {
	var out []string
	for _, p := range f.Ports {
		if p != port {
			out = append(out, strconv.Itoa(p))
		}
	}
	return out
}

func parseProbe(out string) vncFacts {
	var f vncFacts
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			continue
		}
		switch {
		case strings.HasPrefix(line, "S:"):
			f.RawLines = append(f.RawLines, strings.TrimPrefix(line, "S:"))
		case strings.HasPrefix(line, "I:"):
			f.RawLines = append(f.RawLines, "  "+strings.TrimPrefix(line, "I:"))
		case strings.HasPrefix(line, "os:"):
			f.OS = strings.TrimPrefix(line, "os:")
		case strings.HasPrefix(line, "pm:"):
			f.PM = strings.TrimPrefix(line, "pm:")
		case strings.HasPrefix(line, "session:"):
			f.Session = strings.TrimPrefix(line, "session:")
		case strings.HasPrefix(line, "display:"):
			f.Display = strings.TrimPrefix(line, "display:")
		case strings.HasPrefix(line, "xauth:"):
			f.Xauth = strings.TrimPrefix(line, "xauth:")
		case strings.HasPrefix(line, "owner:"):
			f.Owner = strings.TrimPrefix(line, "owner:")
		case strings.HasPrefix(line, "bins:"):
			f.Bins = strings.Fields(strings.TrimPrefix(line, "bins:"))
		case strings.HasPrefix(line, "grdauth:"):
			f.GrdAuth = strings.TrimSpace(strings.TrimPrefix(line, "grdauth:"))
		case strings.HasPrefix(line, "grdok:"):
			f.GrdOK = strings.TrimSpace(strings.TrimPrefix(line, "grdok:")) == "1"
		case strings.HasPrefix(line, "grdpass:"):
			f.GrdPass = strings.TrimSpace(strings.TrimPrefix(line, "grdpass:"))
		case strings.HasPrefix(line, "grdcrash:"):
			f.GrdCrash, _ = strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "grdcrash:")))
		case strings.HasPrefix(line, "method:"):
			f.Method = strings.TrimSpace(strings.TrimPrefix(line, "method:"))
		case strings.HasPrefix(line, "ports:"):
			for _, p := range strings.Fields(strings.TrimPrefix(line, "ports:")) {
				if n, err := strconv.Atoi(p); err == nil {
					f.Ports = append(f.Ports, n)
				}
			}
		case strings.HasPrefix(line, "port:"):
			if n, err := strconv.Atoi(strings.TrimPrefix(line, "port:")); err == nil {
				f.Ports = append(f.Ports, n)
			}
		}
	}
	return f
}

func boolEnv(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// probeDesktop 只读地探一遍远程，不动任何东西。
func probeDesktop(c *sshx.Client) (vncFacts, string, error) {
	out, err := c.ExecTimeout("EMTERM_MODE=facts sh -c "+shellQuote(desktopProbeScript), 25*time.Second)
	f := parseProbe(out)
	if err != nil {
		msg := strings.TrimSpace(out)
		if msg == "" {
			msg = err.Error()
		}
		return f, msg, err
	}
	return f, strings.Join(f.RawLines, "\n"), nil
}

// diagnoseFacts 把事实翻成人话：这台机器上到底缺什么。
func diagnoseFacts(f vncFacts, port int) string {
	var hints []string

	if f.OS != "" {
		hints = append(hints, "远程系统："+f.OS)
	}
	switch f.Session {
	case "wayland":
		hints = append(hints, "图形会话：Wayland"+
			iff(f.Owner != "", "（"+f.Owner+"）")+"——x11vnc 这类抓屏工具在 Wayland 下拿不到整屏画面")
		if f.has("grdctl") {
			hints = append(hints, "这台机器本来就带 GNOME 远程桌面（grdctl），一个软件都不用装：打开「设置 → 共享 → 屏幕共享」就有了")
		}
		hints = append(hints, "可用办法：① 在远程打开「设置 → 共享 / 屏幕共享」（GNOME 是 VNC/5900，KDE 用 krfb），"+
			"把界面里设的密码填到本会话的「VNC 密码」再重试；② 注销后登录界面点齿轮选 Xorg 会话，再用「自动准备远程桌面」")
	case "x11":
		d := f.Display
		if d == "" {
			d = ":0"
		}
		hints = append(hints, "图形会话：X11（"+d+"）"+iff(f.Owner != "", "，桌面属于 "+f.Owner+"，可以直接抓屏"))
		switch {
		case f.has("x11vnc"):
			hints = append(hints, fmt.Sprintf("已装 x11vnc，但没在跑。可以手动起：x11vnc -display %s -localhost -rfbport %d -forever -shared -nopw -bg", d, port))
		case f.has("x0vncserver"):
			hints = append(hints, fmt.Sprintf("已装 TigerVNC（x0vncserver），但没在跑。可以手动起：x0vncserver -rfbport %d -localhost -SecurityTypes None", port))
		case f.has("grdctl") && f.GrdCrash == 0:
			hints = append(hints, "这台机器自带 GNOME 远程桌面（grdctl），不用装 VNC：打开「设置 → 共享 → 屏幕共享」即可，"+
				"把界面里设的密码填到本会话的「VNC 密码」再重试")
		case f.has("grdctl"):
			hints = append(hints, "自带的 GNOME 屏幕共享在这台机器上用不了（原因见上），点「自动准备远程桌面」我会装一个直接抓 X11 画面的 VNC 服务（x11vnc 或 tigervnc）")
		default:
			hints = append(hints, "没装任何 VNC 服务端。点下面的「自动准备远程桌面」，会装一个直接抓 X11 画面的 VNC 并启动（优先 x11vnc，源里没有就用 tigervnc）")
		}
	case "none":
		hints = append(hints, "这台机器上没有正在运行的图形会话（没有 Xorg，也没有 Xwayland）。先登录到桌面，再来开图形桌面")
	default:
		hints = append(hints, "没能判断出远程的图形会话类型（可能限制了 ps/ss 之类的命令）")
	}

	// GNOME 自带的屏幕共享在部分发行版上会在「客户端连上、开始抓屏」那一刻段错误退出
	// （栈顶是 vnc_socket_grab_func / on_stream_param_changed，属于 pipewire 抓屏那段）。
	// 现象是「点完 Accept 立刻断开」，服务端只留一行 core-dump。这是它自己的 bug，
	// 改认证方式、重启服务都救不了，只能换抓屏方式——所以诊断必须先说这件事。
	if f.GrdCrash > 0 {
		hints = append(hints, fmt.Sprintf(
			"关键：这台机器上的 GNOME 自带屏幕共享最近崩了 %d 次（core-dump / 段错误）。"+
				"它是「客户端连上、刚开始抓屏」的那一刻自己退出的，所以你看到的就是点了 Accept 立刻断开——"+
				"能弹确认框说明认证是通的，问题全在它抓屏那一步。这是 gnome-remote-desktop 自身的 bug，"+
				"改成密码模式、重启服务都不会好。点下面的「自动准备远程桌面」，我换个端口起一个直接读 X11 画面的 VNC 服务，"+
				"不经过 pipewire，绕开它（优先 x11vnc；麒麟/欧拉这类源里没有的话会自动改装 tigervnc）", f.GrdCrash))
	}

	// GNOME 自带的屏幕共享默认是 prompt 认证：每次连接都要在那台机器上点一次 Accept。
	// 这个确认框一点不动，客户端就只能干等到超时——所以这里直接点明，并给出改法。
	// 已经崩过的情况上面说清了，这里不再重复，免得把人往错误方向带。
	switch {
	case f.GrdCrash > 0:
		// 崩过就别再提认证方式了
	case f.GrdOK && f.GrdAuth != "password":
		hints = append(hints, "这台机器的屏幕共享现在是「每连接一次都要在那台机器上点一次 Accept」的模式。"+
			"那个确认框卡住是常事：点了没反应、框被别的窗口挡住、或者根本没人在屏幕前，画面就永远不出来。"+
			"点下面的「自动准备远程桌面」，我把它改成密码模式（不装任何软件），以后连上直进、不再弹框")
	case f.GrdAuth == "prompt":
		hints = append(hints, "屏幕共享是「每次连接都要点确认」的模式，但当前 SSH 用户不是桌面主人（桌面属于 "+
			f.Owner+"），改不了它的配置。用桌面主人的账号连一次，或者在那台机器上打开「设置 → 共享」手动把认证方式改成密码")
	}

	if others := f.otherPorts(port); len(others) > 0 {
		hints = append(hints, fmt.Sprintf("另外远程已经有 VNC 在 %s 上监听，把会话里的桌面端口改成 %s 也能直接连",
			strings.Join(others, " / "), strings.Join(others, " 或 ")))
	}
	return strings.Join(hints, "\n")
}

func iff(cond bool, s string) string {
	if cond {
		return s
	}
	return ""
}

// runPrepareScript 在已有 SSH 连接上跑一遍远程准备脚本，返回解析后的事实和原始输出。
// 「自动准备」按钮和「打开桌面时自动修复」都走这一条，保证两边行为完全一致。
func runPrepareScript(client *sshx.Client, allowInstall bool, pass string) (vncFacts, string, error) {
	if pass == "" {
		pass = newVNCPassword()
	}
	env := "EMTERM_MODE=prepare EMTERM_INSTALL=" + boolEnv(allowInstall) +
		" EMTERM_VNCPASS=" + shellQuote(pass)
	// 走 GNOME 自带远程桌面时要重启服务、装包时还要等包管理器，给足时间
	out, err := client.ExecTimeout(env+" sh -c "+shellQuote(desktopProbeScript), 300*time.Second)
	return parseProbe(out), out, err
}

// autoPrepare 在打开桌面时静默修一次：只有探测出「注定连不上」才会走到这里，
// 所以不会打扰本来正常的机器。装包只会在确实缺服务时发生，且同一会话只自动试一次。
func (a *App) autoPrepare(client *sshx.Client) (int, string, bool) {
	f, _, err := runPrepareScript(client, true, newVNCPassword())
	port := 0
	for _, p := range f.Ports {
		if p > 0 {
			port = p
		}
	}
	if err != nil && port == 0 {
		return 0, "", false
	}
	if port == 0 {
		return 0, "", false
	}
	return port, autoNote(f), true
}

func autoNote(f vncFacts) string {
	switch f.Method {
	case "x11vnc":
		return "远程那套屏幕共享连上就崩（GNOME 自带共享的 pipewire 抓屏 bug），已经自动改用 x11vnc 直接读 X11 画面——你不用点任何东西"
	case "grd":
		return "已经把远程屏幕共享自动切成密码模式，连上直接进，不再需要那台机器上有人点确认"
	case "existing":
		return "远程本来就有 VNC 在跑，直接连它"
	}
	return ""
}

// PrepareDesktop 主动把远程桌面准备好：能装就装、能起就起，并把过程回给前端。
func (a *App) PrepareDesktop(sessionID string, allowInstall bool) (PrepareResult, error) {
	_, client, err := a.dialFor(sessionID)
	if err != nil {
		return PrepareResult{}, err
	}
	defer client.Close()

	// 密码模式要带一个密码过去。由我们生成、走 SSH 通道下发到远程的 grd，
	// 同一份再回给前端自动存进会话——用户全程不用自己去「屏幕共享」里设密码。
	f, out, runErr := runPrepareScript(client, allowInstall, newVNCPassword())
	res := PrepareResult{
		Session: f.Session,
		Log:     strings.Join(f.RawLines, "\n"),
		Pass:    f.GrdPass,
		Method:  f.Method,
	}
	for _, p := range f.Ports {
		// 脚本只会在真正就绪时输出 port，这里以端口存在为准
		res.Port = p
	}
	res.OK = res.Port > 0
	if res.OK {
		// 打开桌面时优先连这个端口，别再按监听表猜回 5900
		a.setPreparedPort(sessionID, res.Port)
	} else {
		res.Hint = diagnoseFacts(f, res.Port)
		if runErr != nil && strings.TrimSpace(res.Log) == "" {
			res.Log = strings.TrimSpace(out)
			if res.Log == "" {
				res.Log = runErr.Error()
			}
		}
	}
	return res, nil
}

// newVNCPassword 生成 8 位纯字母数字的 VNC 密码。
// 经典 VNC 认证只认前 8 位，部分服务端对特殊字符也不友好，所以刻意只用字母数字，
// 并且去掉 l/1/o/0 这类容易看错的字符。
func newVNCPassword() string {
	const alphabet = "abcdefghijkmnpqrstuvwxyz23456789"
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "emterm88"
	}
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return string(b)
}

// dialFor 按会话配置拨一条 SSH 连接（打开桌面和准备桌面都用它）。
func (a *App) dialFor(sessionID string) (*store.Session, *sshx.Client, error) {
	if a.store == nil || a.ssh == nil {
		return nil, nil, errors.New("配置未加载: " + a.boot)
	}
	s, err := a.store.Session(sessionID)
	if err != nil {
		return nil, nil, err
	}
	pw, err := a.store.Password(sessionID)
	if err != nil {
		return nil, nil, err
	}
	kp, err := a.store.KeyPassphrase(sessionID)
	if err != nil {
		return nil, nil, err
	}
	cfg := a.store.Settings()
	client, err := a.ssh.Dial(sshx.Options{
		Host:      s.Host,
		Port:      s.Port,
		User:      s.User,
		Auth:      s.Auth,
		Password:  pw,
		KeyPath:   s.KeyPath,
		KeyPass:   kp,
		Timeout:   time.Duration(cfg.ConnectTimeout) * time.Second,
		KeepAlive: time.Duration(cfg.KeepAlive) * time.Second,
	})
	if err != nil {
		if host, fp, ok := sshx.PendingFingerprint(err); ok {
			return nil, nil, fmt.Errorf(
				"首次连接 %s，还没有信任这台机器的主机密钥（%s）。先在终端里连一次并在弹窗里点「信任并连接」，之后就能开图形桌面了",
				host, fp)
		}
		return nil, nil, sshx.Explain(err)
	}
	return &s, client, nil
}
