package main

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"emterm/internal/sshx"
)

// 图形桌面：远程 Linux 上跑一个 VNC 服务（x11vnc / TigerVNC / gnome-remote-desktop 都行），
// 我们通过 SSH 隧道把它拉到本机回环，再用内嵌的 noVNC 在 WebView2 里画出来。
// 好处是不用往用户电脑上装 VNC 客户端，远程那头也不需要对公网开端口。

const (
	// 没配置端口时按这几个顺序找，5900 是 :0，5901 是 :1 …
	vncScanFrom = 5900
	vncScanTo   = 5910
	// VNC 服务多半是一启动就得等一会儿，给 12 秒
	vncStartWait = 12 * time.Second
	vncLogPath   = "/tmp/emterm-vnc.log"
)

type DesktopInfo struct {
	ID    string `json:"id"`
	URL   string `json:"url"`
	Host  string `json:"host"`
	Port  int    `json:"port"`
	Note  string `json:"note"`
	Title string `json:"title"`
	// 走 GNOME 自带远程桌面时，这是我们刚给它设上的 VNC 密码。
	// 前端拿它直接连、顺手存进会话，用户不用自己去「屏幕共享」里设。
	Pass string `json:"pass"`
}

type deskEntry struct {
	ID        string
	SessionID string
	Host      string
	Port      int
	Token     string
	Client    *sshx.Client

	mu    sync.Mutex
	conns map[*websocket.Conn]struct{}
}

type deskServer struct {
	base string
	srv  *http.Server
	ln   net.Listener
}

var vncUpgrader = websocket.Upgrader{
	ReadBufferSize:  64 * 1024,
	WriteBufferSize: 64 * 1024,
	// 只有带对 token 的请求才会走到这里；页面来自 http://wails.localhost
	CheckOrigin: func(*http.Request) bool { return true },
}

/* ---------- 对外接口 ---------- */

// OpenDesktop 为某个会话开一条 VNC 通道，返回前端要连的 ws 地址。
func (a *App) OpenDesktop(sessionID string) (DesktopInfo, error) {
	s, client, err := a.dialFor(sessionID)
	if err != nil {
		return DesktopInfo{}, err
	}

	// 先在远程本机摸清 VNC 到底绑在哪个地址：双网卡机器上 GNOME 的屏幕共享
	// 往往只绑在其中一块网卡上（不是你 SSH 进来的那块，也不是 127.0.0.1），
	// 这时隧道必须打到那个地址，否则端口看起来就是「没开」。
	entries := listenEntries(client)
	// 「自动准备」刚选定的端口优先：远程 5900 上可能还坐着那个连上就崩的 GNOME 共享，
	// 光看监听表会一头撞回去。
	port := a.preparedPort(sessionID)
	if port <= 0 {
		port = s.VncPort
	}
	host := ""
	if port <= 0 {
		// 没指定端口：先看远程实际在听哪个 59xx，再退回扫回环
		if h, p, ok := pickVNC(client, entries); ok {
			host, port = h, p
		} else {
			port = vncScanFrom
		}
	}

	note := ""

	// 打开之前先看一眼：如果远程那套抓屏服务注定连不上（最典型的是 GNOME 自带
	// 共享「客户端一连上就段错误」），直接在这里修好再连——不让你先撞一次「秒断」，
	// 也不用你去点「自动准备」。
	if a.preparedPort(sessionID) == 0 && !a.autoDesktopDisabled() {
		listening := false
		for _, e := range entries {
			if e.Port == port {
				listening = true
				break
			}
		}
		// 端口上有人在听、而且是别的服务（x11vnc / TigerVNC）：照常连，不探测也不打扰；
		// 只有「听的是 GNOME 自带那个」才值得再查一次它崩没崩。
		need := !listening
		if listening && portOwnerIsGrd(client, port) {
			if f, _, perr := probeDesktop(client); perr == nil {
				need = f.wantsX11VNC(port, true)
			}
		}
		if need && a.markAutoTried(sessionID) {
			if p, msg, ok := a.autoPrepare(client); ok {
				a.setPreparedPort(sessionID, p)
				port, host = p, ""
				note = joinNote(note, msg)
				entries = listenEntries(client)
			}
		}
	}

	if host == "" {
		host, err = resolveVNCTarget(client, entries, port, s.VncHost)
	}
	if err != nil && a.preparedPort(sessionID) > 0 {
		// 上次准备出来的端口现在不通了（x11vnc 被关掉、机器重启过）：别抱着它不放，
		// 清掉缓存、退回正常探测，免得一直连一个已经不在的端口。
		a.setPreparedPort(sessionID, 0)
		entries = listenEntries(client)
		port = s.VncPort
		host = ""
		if port <= 0 {
			if h, p, ok := pickVNC(client, entries); ok {
				host, port = h, p
			} else {
				port = vncScanFrom
			}
		}
		if host == "" {
			host, err = resolveVNCTarget(client, entries, port, s.VncHost)
		}
	}
	if err != nil {
		// 一个地址都不通：会话里配了自动启动命令就先跑它；还不行就诊断清楚再报错
		note, err = bringUpVNC(client, s.VncAuto, port)
		if err != nil {
			_ = client.Close()
			return DesktopInfo{}, err
		}
		entries = listenEntries(client)
		host, err = resolveVNCTarget(client, entries, port, s.VncHost)
		if err != nil {
			_ = client.Close()
			return DesktopInfo{}, err
		}
	}
	if host != "127.0.0.1" {
		note = strings.TrimSpace(joinNote(note,
			fmt.Sprintf("桌面在 %s 上监听，SSH 隧道已经指向它", net.JoinHostPort(host, strconv.Itoa(port)))))
	}

	base, err := a.ensureDesktopServer()
	if err != nil {
		_ = client.Close()
		return DesktopInfo{}, err
	}

	// 同一个会话重复打开时先关掉旧的，避免 SSH 连接越堆越多
	a.closeDesktopsOf(sessionID)

	id := newToken(8)
	token := newToken(16)
	e := &deskEntry{
		ID:        id,
		SessionID: sessionID,
		Host:      host,
		Port:      port,
		Token:     token,
		Client:    client,
		conns:     map[*websocket.Conn]struct{}{},
	}
	a.deskMu.Lock()
	if a.desktops == nil {
		a.desktops = map[string]*deskEntry{}
	}
	a.desktops[id] = e
	a.deskMu.Unlock()

	return DesktopInfo{
		ID:    id,
		URL:   fmt.Sprintf("%s/desktop/%s?t=%s", base, id, token),
		Host:  host,
		Port:  port,
		Note:  note,
		Title: s.Name,
	}, nil
}

// CloseDesktop 断开某个桌面通道（关标签时调用）。
func (a *App) CloseDesktop(id string) error {
	a.deskMu.Lock()
	e := a.desktops[id]
	delete(a.desktops, id)
	a.deskMu.Unlock()
	if e == nil {
		return nil
	}
	closeDeskEntry(e)
	return nil
}

func (a *App) closeDesktopsOf(sessionID string) {
	a.deskMu.Lock()
	var drop []*deskEntry
	for id, e := range a.desktops {
		if e.SessionID == sessionID {
			drop = append(drop, e)
			delete(a.desktops, id)
		}
	}
	a.deskMu.Unlock()
	for _, e := range drop {
		closeDeskEntry(e)
	}
}

// setPreparedPort 记住（或清掉，传 0）某个会话「自动准备」选定的端口。
func (a *App) setPreparedPort(sessionID string, port int) {
	if sessionID == "" {
		return
	}
	a.deskMu.Lock()
	defer a.deskMu.Unlock()
	if port <= 0 {
		delete(a.prepared, sessionID)
		return
	}
	if a.prepared == nil {
		a.prepared = map[string]int{}
	}
	a.prepared[sessionID] = port
}

func (a *App) preparedPort(sessionID string) int {
	a.deskMu.Lock()
	defer a.deskMu.Unlock()
	return a.prepared[sessionID]
}

// autoDesktopDisabled 读设置：用户可以把「打开桌面时自动修」关掉。
func (a *App) autoDesktopDisabled() bool {
	if a.store == nil {
		return true
	}
	return a.store.Settings().DisableAutoDesktop
}

// markAutoTried 返回 true 表示这是本会话第一次自动修复。
// 修不好（装包失败、远程没网）就不再每次都重跑一遍探测加装包，否则点一下卡半天。
func (a *App) markAutoTried(sessionID string) bool {
	a.deskMu.Lock()
	defer a.deskMu.Unlock()
	if a.autoTried == nil {
		a.autoTried = map[string]bool{}
	}
	if a.autoTried[sessionID] {
		return false
	}
	a.autoTried[sessionID] = true
	return true
}

// portOwnerIsGrd 看这个端口是不是 gnome-remote-desktop 在听。
// 只用一条 ss 判断，比跑整套探测便宜；看不清进程时按「不是」处理，
// 退回「照常连」——大不了失败一次，再由前端触发自动修复。
func portOwnerIsGrd(c *sshx.Client, port int) bool {
	out, err := c.Exec(fmt.Sprintf("ss -ltnp 2>/dev/null | grep -E '[:.]%d[[:space:]]'", port))
	if err != nil {
		return false
	}
	return strings.Contains(out, "gnome-remote-desk")
}

func closeDeskEntry(e *deskEntry) {
	e.mu.Lock()
	conns := make([]*websocket.Conn, 0, len(e.conns))
	for c := range e.conns {
		conns = append(conns, c)
	}
	e.conns = map[*websocket.Conn]struct{}{}
	e.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
	if e.Client != nil {
		_ = e.Client.Close()
	}
}

/* ---------- 本机回环 WebSocket 服务 ---------- */

// ensureDesktopServer 起一个只监听 127.0.0.1 的 HTTP 服务，专门给 noVNC 用。
// 端口随机、URL 带一次性 token，其它本地程序扫到端口也连不上。
func (a *App) ensureDesktopServer() (string, error) {
	a.deskMu.Lock()
	defer a.deskMu.Unlock()
	if a.deskSrv != nil {
		return a.deskSrv.base, nil
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", fmt.Errorf("无法启动本地桌面通道: %w", err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/desktop/", a.handleDesktopWS)
	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			// 服务意外退出时清掉状态，下次还能重建
			a.deskMu.Lock()
			a.deskSrv = nil
			a.deskMu.Unlock()
		}
	}()
	a.deskSrv = &deskServer{base: "ws://" + ln.Addr().String(), srv: srv, ln: ln}
	return a.deskSrv.base, nil
}

func (a *App) handleDesktopWS(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/desktop/")
	a.deskMu.Lock()
	e := a.desktops[id]
	a.deskMu.Unlock()
	if e == nil {
		http.Error(w, "桌面会话不存在", http.StatusNotFound)
		return
	}
	got := r.URL.Query().Get("t")
	if subtle.ConstantTimeCompare([]byte(got), []byte(e.Token)) != 1 {
		http.Error(w, "令牌无效", http.StatusForbidden)
		return
	}

	ws, err := vncUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	remote, err := e.Client.DialTCP(net.JoinHostPort(e.Host, strconv.Itoa(e.Port)), 10*time.Second)
	if err != nil {
		_ = ws.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(4001, "连不上远程 VNC 服务"),
			time.Now().Add(time.Second))
		_ = ws.Close()
		return
	}

	e.mu.Lock()
	if len(e.conns) >= 4 {
		e.mu.Unlock()
		_ = remote.Close()
		_ = ws.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(4002, "这个桌面已经连了太多窗口"),
			time.Now().Add(time.Second))
		_ = ws.Close()
		return
	}
	e.conns[ws] = struct{}{}
	e.mu.Unlock()

	defer func() {
		e.mu.Lock()
		delete(e.conns, ws)
		e.mu.Unlock()
	}()

	bridge(ws, remote)
}

// bridge 在 WebSocket（noVNC）和 SSH 隧道（VNC 服务）之间来回搬字节。
//
// 结束时给 WebSocket 补一个带原因的 close 帧：谁先断、为什么断得让前端看得见。
// 否则页面上永远只有一句没头没脑的「连接中断」，分不清是远程 VNC 自己关了
// （认证失败、会话被占、抓屏失败）还是隧道断了。
func bridge(ws *websocket.Conn, tcp net.Conn) {
	done := make(chan string, 2)

	go func() {
		for {
			mt, data, err := ws.ReadMessage()
			if err != nil {
				done <- ""
				return
			}
			if mt != websocket.BinaryMessage && mt != websocket.TextMessage {
				continue
			}
			if _, err := tcp.Write(data); err != nil {
				done <- ""
				return
			}
		}
	}()

	go func() {
		buf := make([]byte, 64*1024)
		for {
			n, err := tcp.Read(buf)
			if n > 0 {
				_ = ws.SetWriteDeadline(time.Now().Add(30 * time.Second))
				if werr := ws.WriteMessage(websocket.BinaryMessage, buf[:n]); werr != nil {
					done <- ""
					return
				}
			}
			if err != nil {
				// 远端 VNC 主动断开——这条信息最有诊断价值
				done <- "远程 VNC 关闭了连接（认证失败、会话被占用，或者它抓不到画面）"
				return
			}
		}
	}()

	why := <-done
	_ = tcp.Close()
	if why != "" {
		_ = ws.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(4003, why),
			time.Now().Add(time.Second))
	}
	_ = ws.Close()
}

/* ---------- VNC 探测 / 自动启动 ---------- */

/* ---------- VNC 监听地址解析 ---------- */

// listenAddr 是远程 ss 里一行「Local Address:Port」。
type listenAddr struct {
	Host string
	Port int
}

// listenEntries 读一次远程的 TCP 监听表。取第 4 列（Local Address:Port），
// 用 awk 而不是整行匹配——整行里还有 Peer Address，直接取最后一个冒号会拿到对端端口。
func listenEntries(c *sshx.Client) []listenAddr {
	out, err := c.Exec(`ss -ltn 2>/dev/null | awk 'NR>1 && NF>=4 {print $4}'`)
	if err != nil {
		return nil
	}
	return parseListenAddrs(out)
}

// parseListenAddrs 解析 `地址:端口` 列表，兼容 0.0.0.0:5900、*:5900、
// [::]:5900、:::5900、198.51.100.15:5900。
func parseListenAddrs(out string) []listenAddr {
	var res []listenAddr
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		i := strings.LastIndex(line, ":")
		if i <= 0 {
			continue
		}
		host := strings.TrimSpace(line[:i])
		p, err := strconv.Atoi(strings.TrimSpace(line[i+1:]))
		if err != nil || p <= 0 || p > 65535 {
			continue
		}
		res = append(res, listenAddr{Host: host, Port: p})
	}
	return res
}

func isWildcardHost(h string) bool {
	switch strings.Trim(strings.TrimSpace(h), "[]") {
	case "", "*", "0.0.0.0", "::":
		return true
	}
	return false
}

// vncCandidates 列出这个端口可能该连的地址，按可信度排序：
// 手填的 → ss 里真实绑定的具体网卡地址 → 回环。
// 通配地址（0.0.0.0 / ::）不单独列，它等价于回环可达。
func vncCandidates(entries []listenAddr, port int, prefer string) []string {
	var list []string
	add := func(h string) {
		h = strings.Trim(strings.TrimSpace(h), "[]")
		if isWildcardHost(h) {
			return
		}
		for _, x := range list {
			if x == h {
				return
			}
		}
		list = append(list, h)
	}
	add(prefer)
	for _, a := range entries {
		if a.Port == port {
			add(a.Host)
		}
	}
	add("127.0.0.1")
	return list
}

// resolveVNCTarget 挑出隧道实际该连的地址，并且真连一次确认。
// 双网卡机器上 VNC 只绑在其中一块网卡是常态，所以不能想当然往回环打。
func resolveVNCTarget(c *sshx.Client, entries []listenAddr, port int, prefer string) (string, error) {
	cands := vncCandidates(entries, port, prefer)
	var tried []string
	for _, h := range cands {
		if err := probeVNCHost(c, h, port); err == nil {
			return h, nil
		}
		tried = append(tried, h)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "远程 %d 端口连不上。试过这些地址：%s", port, strings.Join(tried, "、"))
	var bound []string
	for _, a := range entries {
		if a.Port == port {
			bound = append(bound, strings.Trim(a.Host, "[]"))
		}
	}
	if len(bound) > 0 {
		fmt.Fprintf(&b, "\n远程的监听表显示这个端口绑在：%s", strings.Join(bound, "、"))
		b.WriteString("\n如果它绑在别的网段，把那个地址填进会话的「桌面地址」，隧道会照着转；")
		b.WriteString("填了还不行，多半是那台机器的防火墙只放行了别的网段。")
	} else {
		b.WriteString("\n远程监听表里没有这个端口——服务可能没在跑。")
	}
	return "", errors.New(b.String())
}

// probeVNCHost 试一下远程这个地址:端口能不能连上（走 SSH 通道，不碰公网）。
func probeVNCHost(c *sshx.Client, host string, port int) error {
	conn, err := c.DialTCP(net.JoinHostPort(host, strconv.Itoa(port)), 3*time.Second)
	if err != nil {
		return err
	}
	_ = conn.Close()
	return nil
}

// probeVNC 探远程回环上的端口（服务只监听本机时用）。
func probeVNC(c *sshx.Client, port int) error {
	return probeVNCHost(c, "127.0.0.1", port)
}

// pickVNC 没指定端口时找一个在听的 VNC：优先监听表里真实存在的 59xx，
// 再退回回环扫一遍。
func pickVNC(c *sshx.Client, entries []listenAddr) (string, int, bool) {
	seen := map[int]bool{}
	for _, a := range entries {
		if a.Port < vncScanFrom || a.Port > vncScanTo || seen[a.Port] {
			continue
		}
		seen[a.Port] = true
		if h, err := resolveVNCTarget(c, entries, a.Port, ""); err == nil {
			return h, a.Port, true
		}
	}
	for p := vncScanFrom; p <= vncScanTo; p++ {
		if probeVNC(c, p) == nil {
			return "127.0.0.1", p, true
		}
	}
	return "", 0, false
}

// joinNote 把两段提示拼起来，自动跳过空的那段。
func joinNote(a, b string) string {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	if a == "" {
		return b
	}
	if b == "" {
		return a
	}
	return a + "\n" + b
}

func waitVNC(c *sshx.Client, port int, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if probeVNC(c, port) == nil {
			return true
		}
		time.Sleep(400 * time.Millisecond)
	}
	return false
}

// startVNC 把用户配的命令放到后台跑，并留一份日志好排错。
func startVNC(c *sshx.Client, cmd string, port int) error {
	line := strings.ReplaceAll(cmd, "{port}", strconv.Itoa(port))
	line = strings.ReplaceAll(line, "{display}", ":"+strconv.Itoa(port-vncScanFrom))
	wrapped := fmt.Sprintf("nohup sh -c %s >%s 2>&1 &", shellQuote(line), vncLogPath)
	if _, err := c.Exec(wrapped); err != nil {
		return err
	}
	return nil
}

func tailLog(c *sshx.Client) string {
	out, err := c.Exec("tail -n 6 " + vncLogPath + " 2>/dev/null")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// bringUpVNC 在端口不通时尝试把 VNC 拉起来：先跑会话里配的自动启动命令，
// 还不行就把远程真实情况探清楚，给一段能照着做的说明。
//
// 注意：诊断必须在关掉 SSH 连接之前完成（旧版本先 Close 再探测，才报
// "use of closed network connection"）。
func bringUpVNC(c *sshx.Client, autoCmd string, port int) (string, error) {
	autoCmd = strings.TrimSpace(autoCmd)
	var startErr error
	if autoCmd != "" {
		startErr = startVNC(c, autoCmd, port)
		if startErr == nil && waitVNC(c, port, vncStartWait) {
			return "已通过 SSH 自动启动远程 VNC 服务", nil
		}
	}

	facts, _, _ := probeDesktop(c)
	var logTail string
	if autoCmd != "" && startErr == nil {
		logTail = tailLog(c)
	}

	var b strings.Builder
	switch {
	case startErr != nil:
		fmt.Fprintf(&b, "自动启动 VNC 失败：%v\n", startErr)
	case autoCmd != "":
		fmt.Fprintf(&b, "已执行自动启动命令，但 %d 端口 %s 内没有起来。\n", port, vncStartWait)
	default:
		fmt.Fprintf(&b, "远程 %d 端口上没有 VNC 服务。\n", port)
	}
	if d := diagnoseFacts(facts, port); d != "" {
		b.WriteString("\n" + d + "\n")
	}
	if logTail != "" {
		b.WriteString("\n启动日志（" + vncLogPath + "）：\n" + logTail + "\n")
	}
	b.WriteString("\n点「自动准备远程桌面」可以让我直接处理。")
	return "", errors.New(strings.TrimRight(b.String(), "\n"))
}

func newToken(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(b)
}

// 供 shutdown 用
func (a *App) closeAllDesktops() {
	a.deskMu.Lock()
	all := make([]*deskEntry, 0, len(a.desktops))
	for _, e := range a.desktops {
		all = append(all, e)
	}
	a.desktops = map[string]*deskEntry{}
	srv := a.deskSrv
	a.deskSrv = nil
	a.deskMu.Unlock()
	for _, e := range all {
		closeDeskEntry(e)
	}
	if srv != nil {
		_ = srv.srv.Close()
	}
}
