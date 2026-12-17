package main

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/wailsapp/wails/v2/pkg/runtime"

	"emterm/internal/sshx"
	"emterm/internal/store"
)

const appVersion = "0.4.16"

// 连接后发给 shell 的提示符设置：bash 用 PS1，zsh 用 PROMPT。
// 后面两段是同一个目的的两种写法：每次出提示符时用 OSC 7 把当前目录报给前端，
// 这样把文件拖进终端时就知道该传到哪个远程目录（bash 走 PROMPT_COMMAND，zsh 走 precmd。
// 两个 shell 语法互不冲突，不认识的写法只会被当成没被调用的函数/普通变量）。
const promptSetup = `PS1='\[\033[1;32m\]\u@\h\[\033[0m\]:\[\033[1;34m\]\w\[\033[0m\]\$ '; ` +
	`PROMPT='%F{green}%B%n@%m%b%f%F{blue}:%~%f$ '; ` +
	`PROMPT_COMMAND='printf "\033]7;file://%s%s\033\\" "$HOSTNAME" "$PWD"'; ` +
	`precmd_functions+=(emterm_cwd); emterm_cwd(){ printf '\033]7;file://%s%s\033\\' "$HOST" "$PWD"; }`

// applyPrompt 等 shell 起来后一行搞定：设置提示符 + 清屏，
// 这样既不会留下命令回显，也不会出现中间的旧提示符。
func applyPrompt(term *sshx.Terminal) {
	go func() {
		time.Sleep(250 * time.Millisecond)
		_, _ = term.Write([]byte(promptSetup + "; clear\r"))
	}()
}

type App struct {
	ctx context.Context

	store *store.Store
	ssh   *sshx.Manager
	boot  string

	// 这次启动把旧版本（按 exe 文件名命名）的 WebView2 数据搬到了固定目录：记下来源，界面上提示一次
	migratedFrom string

	autoConnect string

	// 下好但还没应用的更新：记下路径，用户直接关窗口也能升级
	updMu   sync.Mutex
	updPath string
	updBusy bool

	mu       sync.Mutex
	terms    map[string]*termEntry
	monitors map[string]*sshx.Monitor

	// AI 请求取消：同一终端只保留最近一次进行中的请求
	aiMu   sync.Mutex
	aiRuns map[string]*aiRun

	// 图形桌面（VNC over SSH）
	deskMu   sync.Mutex
	desktops map[string]*deskEntry
	deskSrv  *deskServer
	// 「自动准备」选定的端口。远程可能同时有好几个 VNC 在听（最典型的是 5900 上
	// 那个连上就崩的 GNOME 自带共享），准备完之后打开桌面必须还连这一个，
	// 不能再按监听表从头猜一遍，否则又连回那个坏的上。
	prepared map[string]int
	// 已经自动修过一次的会话。修不好（比如装包失败）就不再每次打开都重跑一遍
	// 几百毫秒的探测 + 几十秒的包管理器，否则点一下卡半天。
	autoTried map[string]bool
}

type termEntry struct {
	ID        string
	SessionID string
	Client    *sshx.Client
	Term      *sshx.Terminal
}

type TermData struct {
	TermID string `json:"termId"`
	Data   []byte `json:"data"`
}

type TermExit struct {
	TermID string `json:"termId"`
	Reason string `json:"reason"`
	Normal bool   `json:"normal"`
}

type ConnectResult struct {
	OK          bool   `json:"ok"`
	TermID      string `json:"termId"`
	NeedTrust   bool   `json:"needTrust"`
	Host        string `json:"host"`
	Fingerprint string `json:"fingerprint"`
	Message     string `json:"message"`
}

type AppInfo struct {
	Version        string `json:"version"`
	ConfigPath     string `json:"configPath"`
	KnownHostsPath string `json:"knownHostsPath"`
	BootError      string `json:"bootError"`
	// 非空表示这次启动把旧版本的数据目录搬到了固定目录（界面提示一次，让用户知道旧数据已找回）
	MigratedFrom string `json:"migratedFrom,omitempty"`
	// WebView2 本地数据（AI 历史、命令历史、界面布局）所在的目录
	DataPath string `json:"dataPath"`
}

func NewApp() *App {
	a := &App{
		terms:    map[string]*termEntry{},
		monitors: map[string]*sshx.Monitor{},
		desktops: map[string]*deskEntry{},
	}
	st, err := store.Open()
	if err != nil {
		a.boot = err.Error()
	} else {
		a.store = st
	}
	m, err := sshx.NewManager()
	if err != nil {
		if a.boot != "" {
			a.boot += "; "
		}
		a.boot += err.Error()
	} else {
		a.ssh = m
	}
	return a
}

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
}

func (a *App) TakeAutoConnect() string {
	a.mu.Lock()
	arg := a.autoConnect
	a.autoConnect = ""
	a.mu.Unlock()
	if arg == "" || a.store == nil {
		return ""
	}
	if _, err := a.store.Session(arg); err == nil {
		return arg
	}
	for _, s := range a.store.SessionsRaw() {
		if s.Name == arg {
			return s.ID
		}
	}
	return ""
}

func (a *App) shutdown(ctx context.Context) {
	a.closeAllDesktops()

	a.mu.Lock()
	entries := make([]*termEntry, 0, len(a.terms))
	for _, e := range a.terms {
		entries = append(entries, e)
	}
	a.terms = map[string]*termEntry{}
	mons := make([]*sshx.Monitor, 0, len(a.monitors))
	for _, m := range a.monitors {
		mons = append(mons, m)
	}
	a.monitors = map[string]*sshx.Monitor{}
	a.mu.Unlock()
	for _, m := range mons {
		m.Stop()
	}
	for _, e := range entries {
		_ = e.Term.Close()
		_ = e.Client.Close()
	}
}

func (a *App) Info() AppInfo {
	info := AppInfo{Version: appVersion, BootError: a.boot, MigratedFrom: a.migratedFrom}
	if a.store != nil {
		info.ConfigPath = a.store.Path()
		if w := a.store.Warn(); w != "" {
			if info.BootError != "" {
				info.BootError += "；"
			}
			info.BootError += w
		}
	}
	if dir, err := webviewDataDir(); err == nil {
		info.DataPath = dir
	}
	if a.ssh != nil {
		if p, err := store.KnownHostsPath(); err == nil {
			info.KnownHostsPath = p
		}
	}
	return info
}

func (a *App) OpenConfigDir() error {
	if a.store == nil {
		return errors.New("配置未加载")
	}
	dir, err := store.Dir()
	if err != nil {
		return err
	}
	return exec.Command("explorer", dir).Start()
}

func (a *App) PickFile(title string) (string, error) {
	return runtime.OpenFileDialog(a.ctx, runtime.OpenDialogOptions{Title: title})
}

type WindowHint struct {
	W int `json:"w"`
	H int `json:"h"`
}

type WindowBounds struct {
	X int `json:"x"`
	Y int `json:"y"`
	W int `json:"w"`
	H int `json:"h"`
}

func (a *App) WindowHint() WindowHint {
	if a.store == nil {
		return WindowHint{}
	}
	win := a.store.Window()
	return WindowHint{W: win.W, H: win.H}
}

// SetWindowSize 使用逻辑像素（DIP），由前端按屏幕分辨率算好。
func (a *App) SetWindowSize(w, h int) {
	if a.ctx == nil || w < 400 || h < 300 {
		return
	}
	runtime.WindowSetSize(a.ctx, w, h)
	runtime.WindowCenter(a.ctx)
}

// WindowBounds 返回窗口位置与大小（逻辑像素）。
func (a *App) WindowBounds() WindowBounds {
	if a.ctx == nil {
		return WindowBounds{}
	}
	x, y := runtime.WindowGetPosition(a.ctx)
	w, h := runtime.WindowGetSize(a.ctx)
	return WindowBounds{X: x, Y: y, W: w, H: h}
}

// SetWindowBounds 同时设置位置与大小。
func (a *App) SetWindowBounds(x, y, w, h int) {
	if a.ctx == nil || w < 600 || h < 400 {
		return
	}
	runtime.WindowSetSize(a.ctx, w, h)
	runtime.WindowSetPosition(a.ctx, x, y)
}

func (a *App) SaveWindowSize() {
	if a.ctx == nil || a.store == nil {
		return
	}
	// 最大化/全屏时的尺寸不能当成普通窗口尺寸存下来，
	// 否则下次启动会开成一个占满屏幕却不能通过拖动标题栏缩小的普通窗口。
	if runtime.WindowIsMaximised(a.ctx) || runtime.WindowIsFullscreen(a.ctx) {
		return
	}
	w, h := runtime.WindowGetSize(a.ctx)
	a.store.SaveWindow(w, h)
}

/* ---------- sessions ---------- */

func (a *App) ListSessions() ([]store.SessionView, error) {
	if a.store == nil {
		return nil, errors.New("配置未加载")
	}
	return a.store.Sessions(), nil
}

func (a *App) SaveSession(in store.SessionInput) (store.SessionView, error) {
	if a.store == nil {
		return store.SessionView{}, errors.New("配置未加载")
	}
	return a.store.Save(in)
}

// AddForward 给会话追加一条端口转发规则（端口转发面板里「添加并启动」用）。
func (a *App) AddForward(id string, f store.Forward) (store.SessionView, error) {
	if a.store == nil {
		return store.SessionView{}, errors.New("配置未加载")
	}
	var cur store.SessionView
	found := false
	for _, s := range a.store.Sessions() {
		if s.ID == id {
			cur = s
			found = true
			break
		}
	}
	if !found {
		return store.SessionView{}, errors.New("会话不存在")
	}

	f.ListenHost = strings.TrimSpace(f.ListenHost)
	if f.ListenHost == "" {
		f.ListenHost = "127.0.0.1"
	}
	if f.ListenPort <= 0 || f.ListenPort > 65535 {
		return store.SessionView{}, errors.New("本机端口要在 1-65535 之间")
	}
	switch f.Type {
	case "local", "remote", "socks":
	default:
		return store.SessionView{}, errors.New("未知的转发类型")
	}
	if f.Type != "socks" {
		f.DestHost = strings.TrimSpace(f.DestHost)
		if f.DestHost == "" {
			f.DestHost = "127.0.0.1"
		}
		if f.DestPort <= 0 || f.DestPort > 65535 {
			return store.SessionView{}, errors.New("目标端口要在 1-65535 之间")
		}
	}

	rules := append([]store.Forward{}, cur.Forwards...)
	for _, r := range rules {
		if r.Type == f.Type && r.ListenHost == f.ListenHost && r.ListenPort == f.ListenPort {
			return store.SessionView{}, fmt.Errorf("%s:%d 已经有转发规则了", f.ListenHost, f.ListenPort)
		}
	}
	rules = append(rules, f)

	return a.store.Save(store.SessionInput{
		ID:       cur.ID,
		Kind:     cur.Kind,
		Name:     cur.Name,
		Group:    cur.Group,
		Host:     cur.Host,
		Port:     cur.Port,
		User:     cur.User,
		Auth:     cur.Auth,
		KeyPath:  cur.KeyPath,
		Color:    cur.Color,
		Forwards: rules,
		VncHost:  cur.VncHost,
		VncPort:  cur.VncPort,
		VncAuto:  cur.VncAuto,
	})
}

// DuplicateSession 另存为一个副本会话：配置和已保存凭据原样带过去，名字加「副本」。
func (a *App) DuplicateSession(id string) (store.SessionView, error) {
	if a.store == nil {
		return store.SessionView{}, errors.New("配置未加载")
	}
	return a.store.Duplicate(id)
}

func (a *App) DeleteSession(id string) error {
	if a.store == nil {
		return errors.New("配置未加载")
	}
	return a.store.Delete(id)
}

func (a *App) GetSecret(id string, field string) (string, error) {
	if a.store == nil {
		return "", errors.New("配置未加载")
	}
	switch field {
	case "password":
		return a.store.Password(id)
	case "keyPass":
		return a.store.KeyPassphrase(id)
	case "vncPass":
		return a.store.VncPassword(id)
	}
	return "", fmt.Errorf("未知字段: %s", field)
}

func (a *App) ClearSecret(id string, field string) error {
	if a.store == nil {
		return errors.New("配置未加载")
	}
	return a.store.ClearSecret(id, field)
}

func (a *App) GetSettings() (store.Settings, error) {
	if a.store == nil {
		return store.DefaultSettings(), errors.New("配置未加载")
	}
	return a.store.Settings(), nil
}

func (a *App) SaveSettings(s store.Settings) error {
	if a.store == nil {
		return errors.New("配置未加载")
	}
	return a.store.SaveSettings(s)
}

/* ---------- terminal ---------- */

func (a *App) Connect(sessionID string, cols, rows int) ConnectResult {
	if a.store == nil || a.ssh == nil {
		return ConnectResult{Message: "配置未加载: " + a.boot}
	}
	s, err := a.store.Session(sessionID)
	if err != nil {
		return ConnectResult{Message: err.Error()}
	}
	pw, err := a.store.Password(sessionID)
	if err != nil {
		return ConnectResult{Message: err.Error()}
	}
	kp, err := a.store.KeyPassphrase(sessionID)
	if err != nil {
		return ConnectResult{Message: err.Error()}
	}
	if cols <= 0 {
		cols = 80
	}
	if rows <= 0 {
		rows = 24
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
			return ConnectResult{
				NeedTrust:   true,
				Host:        host,
				Fingerprint: fp,
				Message:     fmt.Sprintf("首次连接 %s，请确认主机指纹：\n%s", host, fp),
			}
		}
		return ConnectResult{Message: sshx.Explain(err).Error()}
	}

	termID := uuid.NewString()
	term, err := client.StartTerminal(termID, cols, rows,
		func(b []byte) {
			runtime.EventsEmit(a.ctx, "term:data", TermData{TermID: termID, Data: b})
		},
		func(reason string, normal bool) {
			a.removeTerm(termID)
			runtime.EventsEmit(a.ctx, "term:exit", TermExit{TermID: termID, Reason: reason, Normal: normal})
		},
	)
	if err != nil {
		_ = client.Close()
		return ConnectResult{Message: "打开终端失败: " + err.Error()}
	}

	a.mu.Lock()
	a.terms[termID] = &termEntry{ID: termID, SessionID: sessionID, Client: client, Term: term}
	a.mu.Unlock()

	applyPrompt(term)

	for _, rule := range s.Forwards {
		if !rule.Enabled {
			continue
		}
		r := rule
		go func() {
			if _, err := client.Forward().Start(r); err != nil {
				runtime.EventsEmit(a.ctx, "fwd:error", map[string]string{
					"session": s.Name,
					"rule":    sshx.RuleKey(r),
					"error":   err.Error(),
				})
			}
		}()
	}

	return ConnectResult{OK: true, TermID: termID}
}

func (a *App) TrustHost(host string) error {
	if a.ssh == nil {
		return errors.New("SSH 模块未初始化")
	}
	return a.ssh.TrustPending(host)
}

func (a *App) Write(termID string, data string) error {
	e := a.entry(termID)
	if e == nil {
		return errors.New("终端已关闭")
	}
	_, err := e.Term.Write([]byte(data))
	return err
}

func (a *App) Resize(termID string, cols, rows int) error {
	e := a.entry(termID)
	if e == nil {
		return nil
	}
	return e.Term.Resize(cols, rows)
}

func (a *App) Disconnect(termID string) error {
	a.mu.Lock()
	e := a.terms[termID]
	delete(a.terms, termID)
	mon := a.monitors[termID]
	delete(a.monitors, termID)
	a.mu.Unlock()
	if mon != nil {
		mon.Stop()
	}
	if e == nil {
		return nil
	}
	_ = e.Term.Close()
	return e.Client.Close()
}

func (a *App) entry(termID string) *termEntry {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.terms[termID]
}

func (a *App) removeTerm(termID string) {
	a.mu.Lock()
	e := a.terms[termID]
	delete(a.terms, termID)
	mon := a.monitors[termID]
	delete(a.monitors, termID)
	a.mu.Unlock()
	if mon != nil {
		mon.Stop()
	}
	if e != nil {
		go e.Client.Close()
	}
}
