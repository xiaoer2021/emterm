package main

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// 图形桌面的画面就是「WebSocket 字节 <-> VNC 字节」来回搬，
// 这里用一个本地 echo 服务验证这条桥在两个方向上都不丢数据。
func TestBridgeEcho(t *testing.T) {
	echo, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer echo.Close()
	go func() {
		for {
			c, err := echo.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_, _ = io.Copy(c, c)
			}()
		}
	}()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := vncUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		conn, err := net.Dial("tcp", echo.Addr().String())
		if err != nil {
			_ = ws.Close()
			return
		}
		bridge(ws, conn)
	}))
	defer srv.Close()

	dialer := websocket.Dialer{HandshakeTimeout: 3 * time.Second}
	ws, _, err := dialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatalf("dial ws: %v", err)
	}
	defer ws.Close()

	// 超长一点，覆盖一次写不完的分片
	payload := strings.Repeat("emterm-vnc-", 9000)
	if err := ws.WriteMessage(websocket.BinaryMessage, []byte(payload)); err != nil {
		t.Fatalf("write: %v", err)
	}

	_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	var got []byte
	for len(got) < len(payload) {
		_, data, err := ws.ReadMessage()
		if err != nil {
			t.Fatalf("read: %v (收到 %d/%d 字节)", err, len(got), len(payload))
		}
		got = append(got, data...)
	}
	if string(got) != payload {
		t.Fatalf("回声内容不一致：收到 %d 字节，期望 %d", len(got), len(payload))
	}
}

func TestShellQuote(t *testing.T) {
	cases := map[string]string{
		"x11vnc -display :0": `'x11vnc -display :0'`,
		`echo "it's here"`:   `'echo "it'\''s here"'`,
		"a b; c":             `'a b; c'`,
	}
	for in, want := range cases {
		if got := shellQuote(in); got != want {
			t.Errorf("shellQuote(%q) = %q, 期望 %q", in, got, want)
		}
	}
}

func TestParseProbe(t *testing.T) {
	out := strings.Join([]string{
		"os:Ubuntu 22.04.4 LTS",
		"uid:0",
		"pm:apt-get",
		"xorg:1",
		"xwayland:0",
		"display::0",
		"owner:root",
		"session:x11",
		"xauth:/run/user/1000/gdm/Xauthority",
		"bins:x11vnc vncserver",
		"ports:5901 5902",
		"S:正在检查",
		"I:some raw line",
		"port:5900",
	}, "\n")

	f := parseProbe(out)
	if f.Session != "x11" || f.Display != ":0" || f.PM != "apt-get" {
		t.Fatalf("解析结果不对: %+v", f)
	}
	if !f.has("x11vnc") || f.has("wayvnc") {
		t.Fatalf("bins 解析不对: %v", f.Bins)
	}
	if !f.hasAnyVNC() {
		t.Fatal("应该认为装了 VNC 服务端")
	}
	if got := len(f.Ports); got != 3 {
		t.Fatalf("端口数 = %d, 期望 3（两个在听 + 一个 port:）", got)
	}
	if got := f.otherPorts(5900); len(got) != 2 || got[0] != "5901" {
		t.Fatalf("otherPorts 不对: %v", got)
	}
	if len(f.RawLines) != 2 {
		t.Fatalf("说明行数 = %d, 期望 2", len(f.RawLines))
	}
}

func TestDiagnoseFacts(t *testing.T) {
	// X11 有会话但没装 VNC：要引导到「自动准备」
	f := vncFacts{Session: "x11", Display: ":0", Owner: "demo", OS: "Ubuntu 22.04"}
	got := diagnoseFacts(f, 5900)
	if !strings.Contains(got, "自动准备远程桌面") || !strings.Contains(got, "x11vnc") {
		t.Fatalf("X11 无服务端时的建议不对：%s", got)
	}

	// Wayland：必须说清楚抓不到整屏，并给两条出路
	f = vncFacts{Session: "wayland", Owner: "demo"}
	got = diagnoseFacts(f, 5900)
	if !strings.Contains(got, "Wayland") || !strings.Contains(got, "屏幕共享") || !strings.Contains(got, "VNC 密码") {
		t.Fatalf("Wayland 的建议不对：%s", got)
	}

	// GNOME 自带远程桌面：不该再劝人装 x11vnc
	f = vncFacts{Session: "wayland", Bins: []string{"grdctl"}}
	if got = diagnoseFacts(f, 5900); !strings.Contains(got, "GNOME 远程桌面") || !strings.Contains(got, "屏幕共享") {
		t.Fatalf("有 grdctl 时应该指向系统自带共享：%s", got)
	}

	// 没有图形会话
	f = vncFacts{Session: "none"}
	if got = diagnoseFacts(f, 5900); !strings.Contains(got, "图形会话") {
		t.Fatalf("无会话时的建议不对：%s", got)
	}

	// 别处已经有 VNC 在听
	f = vncFacts{Session: "x11", Display: ":0", Ports: []int{5901}}
	if got = diagnoseFacts(f, 5900); !strings.Contains(got, "5901") {
		t.Fatalf("应该提示 5901 已经在监听：%s", got)
	}
}

func TestParseListenAddrs(t *testing.T) {
	out := strings.Join([]string{
		"0.0.0.0:22",
		"[::]:22",
		"127.0.0.1:5900",
		"198.51.100.5:5900",
		"*:111",
		":::5901",
		"[::1]:631",
		"garbage",
		"1.2.3.4:notaport",
	}, "\n")

	got := parseListenAddrs(out)
	if len(got) != 7 {
		t.Fatalf("解析出 %d 条，期望 7 条（无效行应被丢掉）：%+v", len(got), got)
	}
	if got[2].Host != "127.0.0.1" || got[2].Port != 5900 {
		t.Fatalf("第 3 条解析不对：%+v", got[2])
	}
	if got[3].Host != "198.51.100.5" || got[3].Port != 5900 {
		t.Fatalf("双网卡地址解析不对：%+v", got[3])
	}
}

func TestVNCCandidates(t *testing.T) {
	// 双网卡：VNC 只绑在其中一块网卡上，通配地址不算候选（回环已覆盖）
	entries := parseListenAddrs("0.0.0.0:5900\n198.51.100.52:5900\n198.51.100.15:5900\n")

	got := vncCandidates(entries, 5900, "")
	want := []string{"198.51.100.52", "198.51.100.15", "127.0.0.1"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("候选顺序 = %v，期望 %v", got, want)
	}

	// 手填的地址排最前
	got = vncCandidates(entries, 5900, "10.1.1.9")
	if len(got) != 4 || got[0] != "10.1.1.9" {
		t.Fatalf("手填地址应排第一：%v", got)
	}

	// 别的端口不参与
	if got = vncCandidates(entries, 5901, ""); len(got) != 1 || got[0] != "127.0.0.1" {
		t.Fatalf("没监听时只该有回环：%v", got)
	}
}

func TestParseProbeGrd(t *testing.T) {
	out := strings.Join([]string{
		"os:Ubuntu 24.04 LTS",
		"session:wayland",
		"owner:designer",
		"bins:grdctl",
		"grdauth:prompt",
		"grdok:1",
		"S:改成密码模式",
		"grdpass:ab3kd9xq",
		"port:5900",
	}, "\n")

	f := parseProbe(out)
	if f.GrdAuth != "prompt" {
		t.Fatalf("认证方式 = %q，期望 prompt", f.GrdAuth)
	}
	if !f.GrdOK {
		t.Fatal("grdok:1 应该解析成 true")
	}
	if f.GrdPass != "ab3kd9xq" {
		t.Fatalf("回传密码 = %q", f.GrdPass)
	}
	// 密码不能混进「说明日志」，否则会被原样显示在诊断弹窗里
	for _, line := range f.RawLines {
		if strings.Contains(line, "ab3kd9xq") {
			t.Fatal("密码不该出现在给用户看的日志里")
		}
	}
	if len(f.Ports) != 1 || f.Ports[0] != 5900 {
		t.Fatalf("端口解析不对：%v", f.Ports)
	}
}

func TestDiagnoseFactsGrdPrompt(t *testing.T) {
	// 桌面主人 + prompt 模式：要说清「点不动」的根因，并指向自动准备
	f := vncFacts{Session: "x11", Display: ":0", Owner: "designer", GrdOK: true, GrdAuth: "prompt"}
	got := diagnoseFacts(f, 5900)
	if !strings.Contains(got, "点一次 Accept") || !strings.Contains(got, "自动准备远程桌面") {
		t.Fatalf("prompt 模式的诊断不对：%s", got)
	}
	if !strings.Contains(got, "密码模式") {
		t.Fatalf("应该说明改成密码模式：%s", got)
	}

	// 已经是密码模式：不要再唠叨
	f = vncFacts{Session: "x11", Display: ":0", Owner: "designer", GrdOK: true, GrdAuth: "password"}
	if got = diagnoseFacts(f, 5900); strings.Contains(got, "点一次 Accept") {
		t.Fatalf("密码模式不该再提示点确认：%s", got)
	}

	// SSH 用户不是桌面主人：改不动，要说清楚谁才能改
	f = vncFacts{Session: "x11", Display: ":0", Owner: "designer", GrdAuth: "prompt"}
	if got = diagnoseFacts(f, 5900); !strings.Contains(got, "不是桌面主人") {
		t.Fatalf("权限不足时的提示不对：%s", got)
	}
}

func TestNewVNCPassword(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 200; i++ {
		p := newVNCPassword()
		if len(p) != 8 {
			t.Fatalf("密码长度 = %d，VNC 只认前 8 位", len(p))
		}
		for _, c := range p {
			if !strings.ContainsRune("abcdefghijkmnpqrstuvwxyz23456789", c) {
				t.Fatalf("密码里有不该出现的字符 %q：%s", c, p)
			}
		}
		seen[p] = true
	}
	if len(seen) < 190 {
		t.Fatalf("200 次里只有 %d 个不同的密码，随机性不够", len(seen))
	}
}

func TestParseProbeGrdCrash(t *testing.T) {
	out := strings.Join([]string{
		"session:x11",
		"grdcrash:2",
		"method:x11vnc",
		"port:5901",
	}, "\n")
	f := parseProbe(out)
	if f.GrdCrash != 2 {
		t.Fatalf("崩溃计数 = %d，期望 2", f.GrdCrash)
	}
	if f.Method != "x11vnc" {
		t.Fatalf("方式 = %q，期望 x11vnc", f.Method)
	}
	if len(f.Ports) != 1 || f.Ports[0] != 5901 {
		t.Fatalf("端口解析不对：%v", f.Ports)
	}

	// journalctl 输出里出现非数字时不能把整个诊断带崩
	f = parseProbe("grdcrash:abc")
	if f.GrdCrash != 0 {
		t.Fatalf("非法计数应归零，实际 %d", f.GrdCrash)
	}
}

func TestDiagnoseFactsGrdCrashed(t *testing.T) {
	// 崩溃过：必须说清「连上就崩，改认证没用」，并把出路指向 x11vnc
	f := vncFacts{Session: "x11", Display: ":0", Owner: "root", GrdOK: true, GrdAuth: "prompt", GrdCrash: 3}
	got := diagnoseFacts(f, 5900)
	if !strings.Contains(got, "崩了 3 次") {
		t.Fatalf("应该点明崩溃次数：%s", got)
	}
	if !strings.Contains(got, "x11vnc") {
		t.Fatalf("应该指向 x11vnc：%s", got)
	}
	if strings.Contains(got, "我把它改成密码模式") {
		t.Fatalf("已经崩了还劝人改密码模式，会把人带偏：%s", got)
	}
}

func TestWantsX11VNC(t *testing.T) {
	cases := []struct {
		name      string
		f         vncFacts
		listening bool
		want      bool
	}{
		// 自带那个崩过：端口看着通，连着崩，必须换
		{"崩溃过就换", vncFacts{Session: "x11", GrdCrash: 2}, true, true},
		// 正常在听（x11vnc / TigerVNC）：不探测也不打扰
		{"正常在听不动", vncFacts{Session: "x11"}, true, false},
		// 一个服务都没有：顺手装好，别让人对着「连不上」发呆
		{"没人听就准备", vncFacts{Session: "x11"}, false, true},
		// Wayland 下 x11vnc 抓不到整屏，装了也白装
		{"Wayland 不碰", vncFacts{Session: "wayland", GrdCrash: 2}, false, false},
	}
	for _, c := range cases {
		if got := c.f.wantsX11VNC(5900, c.listening); got != c.want {
			t.Errorf("%s：wantsX11VNC = %v，期望 %v", c.name, got, c.want)
		}
	}
}

func TestHasAnyVNCIncludesTigerVNC(t *testing.T) {
	// 麒麟/欧拉源里没有 x11vnc，但 tigervnc 的 x0vncserver 一样能抓 X11 画面，
	// 探测时必须认它是「有 VNC」，否则会误判成「一个都没装」。
	for _, bin := range []string{"x0vncserver", "tigervncserver", "vncserver"} {
		f := vncFacts{Session: "x11", Bins: []string{bin}}
		if !f.hasAnyVNC() {
			t.Errorf("%s 应该被认作可用的 VNC 服务端", bin)
		}
	}
}
