package store

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

const (
	AuthPassword = "password"
	AuthKey      = "key"

	ForwardLocal  = "local"
	ForwardRemote = "remote"
	ForwardSocks  = "socks"

	// 会话类型：命令行终端，还是直接看图形画面的远程桌面
	KindSSH     = "ssh"
	KindDesktop = "desktop"
)

var ErrNotFound = errors.New("会话不存在")

type Forward struct {
	Type       string `json:"type"`
	ListenHost string `json:"listenHost"`
	ListenPort int    `json:"listenPort"`
	DestHost   string `json:"destHost"`
	DestPort   int    `json:"destPort"`
	Enabled    bool   `json:"enabled"`
}

// Session 里 Kind 决定这是命令行会话还是图形桌面；图形桌面的 VNC 走 SSH 隧道，
// VncHost 是隧道在远程那头要连的地址（空 = 自动探测实际监听的地址，可能是某块网卡而不是 127.0.0.1），
// VncAuto 是端口没服务时自动执行的一行命令（空 = 不自动启动）。
type Session struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind,omitempty"`
	Name      string    `json:"name"`
	Group     string    `json:"group"`
	Host      string    `json:"host"`
	Port      int       `json:"port"`
	User      string    `json:"user"`
	Auth      string    `json:"auth"`
	Password  string    `json:"password,omitempty"`
	KeyPath   string    `json:"keyPath,omitempty"`
	KeyPass   string    `json:"keyPass,omitempty"`
	Color     string    `json:"color,omitempty"`
	Forwards  []Forward `json:"forwards,omitempty"`
	VncHost   string    `json:"vncHost,omitempty"`
	VncPort   int       `json:"vncPort,omitempty"`
	VncPass   string    `json:"vncPass,omitempty"`
	VncAuto   string    `json:"vncAuto,omitempty"`
	CreatedAt int64     `json:"createdAt"`
	UpdatedAt int64     `json:"updatedAt"`
}

type SessionView struct {
	ID          string    `json:"id"`
	Kind        string    `json:"kind"`
	Name        string    `json:"name"`
	Group       string    `json:"group"`
	Host        string    `json:"host"`
	Port        int       `json:"port"`
	User        string    `json:"user"`
	Auth        string    `json:"auth"`
	KeyPath     string    `json:"keyPath"`
	Color       string    `json:"color"`
	HasPassword bool      `json:"hasPassword"`
	HasKeyPass  bool      `json:"hasKeyPass"`
	Forwards    []Forward `json:"forwards"`
	VncHost     string    `json:"vncHost"`
	VncPort     int       `json:"vncPort"`
	HasVncPass  bool      `json:"hasVncPass"`
	VncAuto     string    `json:"vncAuto"`
	CreatedAt   int64     `json:"createdAt"`
	UpdatedAt   int64     `json:"updatedAt"`
}

type SessionInput struct {
	ID       string    `json:"id"`
	Kind     string    `json:"kind"`
	Name     string    `json:"name"`
	Group    string    `json:"group"`
	Host     string    `json:"host"`
	Port     int       `json:"port"`
	User     string    `json:"user"`
	Auth     string    `json:"auth"`
	Password string    `json:"password"`
	KeyPath  string    `json:"keyPath"`
	KeyPass  string    `json:"keyPass"`
	Color    string    `json:"color"`
	Forwards []Forward `json:"forwards"`
	VncHost  string    `json:"vncHost"`
	VncPort  int       `json:"vncPort"`
	VncPass  string    `json:"vncPass"`
	// 显式要求清掉已存的 VNC 密码：VncPass 留空在协议里表示「不改动」，
	// 光靠空字符串删不掉，所以要一个单独的开关。
	ClearVncPass bool   `json:"clearVncPass"`
	VncAuto      string `json:"vncAuto"`
}

type Settings struct {
	FontFamily       string  `json:"fontFamily"`
	FontSize         int     `json:"fontSize"`
	FontWeight       int     `json:"fontWeight"`
	LineHeight       float64 `json:"lineHeight"`
	Theme            string  `json:"theme"`
	Scrollback       int     `json:"scrollback"`
	CopyOnSelect     bool    `json:"copyOnSelect"`
	RightClickPaste  bool    `json:"rightClickPaste"`
	CursorStyle      string  `json:"cursorStyle"`
	CursorBlink      bool    `json:"cursorBlink"`
	Padding          int     `json:"padding"`
	ConfirmClose     bool    `json:"confirmClose"`
	ConnectTimeout   int     `json:"connectTimeout"`
	KeepAlive        int     `json:"keepAlive"`
	DisableHighlight bool    `json:"disableHighlight"`
	DisableEnglish   bool    `json:"disableEnglishInput"`
	DisableLineNo    bool    `json:"disableLineNumbers"`
	DisableRestore   bool    `json:"disableRestoreTabs"`
	// 关掉「打开图形桌面时自动修」。默认开着：远程那套抓屏服务连不上时，
	// 客户端会自己探清原因、必要时装一个 x11vnc 再连，用户不用点任何按钮。
	DisableAutoDesktop bool `json:"disableAutoDesktop"`
	// 关掉启动时自动检查更新。默认开着。
	DisableUpdate bool `json:"disableUpdateCheck"`
	// 关掉「新建会话自动分配标记颜色」。默认开着：新建的会话会挑一个用得最少的颜色，
	// 免得所有会话都是同一个点。
	DisableAutoColor bool `json:"disableAutoColor"`

	// AI 助手：兼容 OpenAI /v1/chat/completions 的接口地址、模型名和 API Key。
	// Key 跟会话密码一样放在 DPAPI 加密的 config.bin 里，不单独落明文文件。
	AIEndpoint     string `json:"aiEndpoint"`
	AIModel        string `json:"aiModel"`
	AIModels       string `json:"aiModels"`
	AIKey          string `json:"aiKey"`
	AIContextLines int    `json:"aiContextLines"`
	// AI 生成文件位置：auto 智能判断 / local 总是本机 / remote 总是服务器
	AIFileMode string `json:"aiFileMode"`
}

type WindowState struct {
	W int `json:"w"`
	H int `json:"h"`
}

const bundledFont = `"Cascadia Mono Local", "Cascadia Mono", Consolas, monospace`

func DefaultSettings() Settings {
	return Settings{
		FontFamily:      bundledFont,
		FontSize:        14,
		FontWeight:      500,
		LineHeight:      1.2,
		Theme:           "One Half Dark",
		Scrollback:      5000,
		CopyOnSelect:    true,
		RightClickPaste: true,
		CursorStyle:     "bar",
		CursorBlink:     true,
		Padding:         10,
		ConfirmClose:    false,
		ConnectTimeout:  15,
		KeepAlive:       45,
		DisableEnglish:  true,
		AIModel:         "gpt-4o-mini",
		AIModels:        "gpt-4o-mini,gpt-4o,deepseek-chat,qwen-plus",
		AIContextLines:  40,
		AIFileMode:      "auto",
	}
}

type config struct {
	Version  int         `json:"version"`
	Sessions []Session   `json:"sessions"`
	Settings Settings    `json:"settings"`
	Window   WindowState `json:"window"`
}

type Store struct {
	mu   sync.Mutex
	path string
	warn string
	cfg  config
}

func Dir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, "EmTerm")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return dir, nil
}

func Open() (*Store, error) {
	dir, err := Dir()
	if err != nil {
		return nil, err
	}
	s := &Store{path: filepath.Join(dir, "config.bin")}
	migrateLegacy(dir, "LightTerm")
	s.cfg = config{Version: 4, Settings: DefaultSettings()}

	raw, err := os.ReadFile(s.path)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	legacyLoaded := false
	if len(raw) == 0 {
		// 兼容早期明文 config.json，读取后立刻转成加密文件
		if legacy, lerr := os.ReadFile(filepath.Join(dir, "config.json")); lerr == nil && len(legacy) > 0 {
			if err := json.Unmarshal(legacy, &s.cfg); err != nil {
				return nil, fmt.Errorf("配置文件损坏: %w", err)
			}
			legacyLoaded = true
		}
	} else {
		plain, perr := unprotect(raw)
		if perr != nil {
			_ = os.Rename(s.path, s.path+".bak")
			s.warn = "配置文件无法解密（可能来自其他电脑或 Windows 账户），已备份为 config.bin.bak 并重新开始"
		} else if err := json.Unmarshal(plain, &s.cfg); err != nil {
			return nil, fmt.Errorf("配置文件损坏 (%s): %w", s.path, err)
		}
	}

	s.cfg.Settings = mergeSettings(DefaultSettings(), s.cfg.Settings)
	if s.cfg.Version < 2 {
		// v2: 默认字体换成机器上真实存在的 Cascadia Mono，14px 在 125% 缩放下会发虚
		if s.cfg.Settings.FontSize == 14 {
			s.cfg.Settings.FontSize = 16
		}
		if strings.HasPrefix(s.cfg.Settings.FontFamily, "JetBrains Mono") {
			s.cfg.Settings.FontFamily = "Cascadia Mono, Consolas, monospace"
		}
		s.cfg.Version = 2
		_ = s.saveLocked()
	}
	if s.cfg.Version < 3 {
		// v3: 字体随应用打包，换电脑也不会变样
		if s.cfg.Settings.FontFamily == "Cascadia Mono, Consolas, monospace" {
			s.cfg.Settings.FontFamily = bundledFont
		}
		s.cfg.Version = 3
		_ = s.saveLocked()
	}
	if s.cfg.Version < 4 {
		// v4: 14px 在常见缩放比例下观感更合适
		if s.cfg.Settings.FontSize == 16 {
			s.cfg.Settings.FontSize = 14
		}
		s.cfg.Version = 4
		_ = s.saveLocked()
	}
	if s.cfg.Version < 5 {
		// v5: 自动切英文输入法会影响到其他程序，默认关闭
		s.cfg.Settings.DisableEnglish = true
		s.cfg.Version = 5
		_ = s.saveLocked()
	}
	if s.cfg.Version < 6 {
		// v6: 行高默认 1.2，行号和标签恢复默认开启
		if s.cfg.Settings.LineHeight == 1.15 {
			s.cfg.Settings.LineHeight = 1.2
		}
		s.cfg.Settings.DisableLineNo = false
		s.cfg.Settings.DisableRestore = false
		s.cfg.Version = 6
		_ = s.saveLocked()
	}
	if legacyLoaded {
		_ = s.saveLocked()
	}
	return s, nil
}

func (s *Store) Window() WindowState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg.Window
}

func (s *Store) SaveWindow(w, h int) {
	if w < 400 || h < 300 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfg.Window = WindowState{W: w, H: h}
	_ = s.saveLocked()
}

func (s *Store) Warn() string { return s.warn }

// migrateLegacy 把改名前的配置搬过来，避免老会话丢失。
func migrateLegacy(dir, legacyName string) {
	for _, name := range []string{"config.bin", "config.json"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			return
		}
	}
	legacy := filepath.Join(filepath.Dir(dir), legacyName)
	for _, name := range []string{"config.json", "known_hosts"} {
		raw, err := os.ReadFile(filepath.Join(legacy, name))
		if err != nil {
			continue
		}
		_ = os.WriteFile(filepath.Join(dir, name), raw, 0o600)
	}
}

func mergeSettings(def, got Settings) Settings {
	if got.FontFamily == "" {
		got.FontFamily = def.FontFamily
	}
	if got.FontSize <= 0 {
		got.FontSize = def.FontSize
	}
	if got.FontWeight < 300 || got.FontWeight > 700 {
		got.FontWeight = def.FontWeight
	}
	if got.LineHeight <= 0 {
		got.LineHeight = def.LineHeight
	}
	if got.Padding < 0 || got.Padding > 60 {
		got.Padding = def.Padding
	}
	if got.ConnectTimeout < 3 || got.ConnectTimeout > 300 {
		got.ConnectTimeout = def.ConnectTimeout
	}
	if got.KeepAlive < 0 || got.KeepAlive > 3600 {
		got.KeepAlive = def.KeepAlive
	}
	if got.Theme == "" {
		got.Theme = def.Theme
	}
	if got.Scrollback < 0 {
		got.Scrollback = def.Scrollback
	}
	if got.CursorStyle == "" {
		got.CursorStyle = def.CursorStyle
	}
	if got.AIModel == "" {
		got.AIModel = def.AIModel
	}
	if got.AIModels == "" {
		got.AIModels = def.AIModels
	}
	if got.AIContextLines <= 0 {
		got.AIContextLines = def.AIContextLines
	}
	switch got.AIFileMode {
	case "auto", "local", "remote":
	default:
		got.AIFileMode = def.AIFileMode
	}
	return got
}

func (s *Store) Path() string { return s.path }

func (s *Store) saveLocked() error {
	raw, err := json.Marshal(&s.cfg)
	if err != nil {
		return err
	}
	sealed, err := protect(raw)
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, sealed, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		return err
	}
	_ = os.Remove(filepath.Join(filepath.Dir(s.path), "config.json"))
	return nil
}

func (s *Store) Settings() Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg.Settings
}

func (s *Store) SaveSettings(v Settings) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfg.Settings = mergeSettings(DefaultSettings(), v)
	return s.saveLocked()
}

func (s *Store) Sessions() []SessionView {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]SessionView, 0, len(s.cfg.Sessions))
	for _, v := range s.cfg.Sessions {
		out = append(out, v.view())
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Group != out[j].Group {
			return out[i].Group < out[j].Group
		}
		return out[i].Name < out[j].Name
	})
	return out
}

func (s *Store) SessionsRaw() []Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Session, len(s.cfg.Sessions))
	copy(out, s.cfg.Sessions)
	return out
}

func (s *Store) Session(id string) (Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, v := range s.cfg.Sessions {
		if v.ID == id {
			return v, nil
		}
	}
	return Session{}, ErrNotFound
}

func (v Session) view() SessionView {
	kind := v.Kind
	if kind != KindDesktop {
		kind = KindSSH
	}
	return SessionView{
		ID:          v.ID,
		Kind:        kind,
		Name:        v.Name,
		Group:       v.Group,
		Host:        v.Host,
		Port:        v.Port,
		User:        v.User,
		Auth:        v.Auth,
		KeyPath:     v.KeyPath,
		Color:       v.Color,
		HasPassword: v.Password != "",
		HasKeyPass:  v.KeyPass != "",
		Forwards:    v.Forwards,
		VncHost:     v.VncHost,
		VncPort:     v.VncPort,
		HasVncPass:  v.VncPass != "",
		VncAuto:     v.VncAuto,
		CreatedAt:   v.CreatedAt,
		UpdatedAt:   v.UpdatedAt,
	}
}

func (s *Store) Save(in SessionInput) (SessionView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if in.Host == "" {
		return SessionView{}, errors.New("请填写主机地址")
	}
	if in.Port <= 0 || in.Port > 65535 {
		in.Port = 22
	}
	if in.User == "" {
		in.User = "root"
	}
	if in.Auth != AuthKey {
		in.Auth = AuthPassword
	}
	if in.Name == "" {
		in.Name = in.User + "@" + in.Host
	}

	var existing *Session
	for i := range s.cfg.Sessions {
		if in.ID != "" && s.cfg.Sessions[i].ID == in.ID {
			existing = &s.cfg.Sessions[i]
			break
		}
	}

	kind := in.Kind
	if kind != KindDesktop {
		kind = KindSSH
	}
	rec := Session{
		ID:        in.ID,
		Kind:      kind,
		Name:      in.Name,
		Group:     in.Group,
		Host:      in.Host,
		Port:      in.Port,
		User:      in.User,
		Auth:      in.Auth,
		KeyPath:   in.KeyPath,
		Color:     in.Color,
		Forwards:  in.Forwards,
		VncHost:   strings.TrimSpace(in.VncHost),
		VncPort:   in.VncPort,
		VncAuto:   strings.TrimSpace(in.VncAuto),
		UpdatedAt: time.Now().Unix(),
	}
	if rec.VncPort < 0 || rec.VncPort > 65535 {
		rec.VncPort = 0
	}
	if rec.ID == "" {
		rec.ID = uuid.NewString()
		rec.CreatedAt = rec.UpdatedAt
	}

	keepSecret := func(plain string, prev string) (string, error) {
		if plain != "" {
			sealed, err := protect([]byte(plain))
			if err != nil {
				return "", err
			}
			return base64.StdEncoding.EncodeToString(sealed), nil
		}
		return prev, nil
	}

	if existing != nil {
		var err error
		if rec.Password, err = keepSecret(in.Password, existing.Password); err != nil {
			return SessionView{}, err
		}
		if rec.KeyPass, err = keepSecret(in.KeyPass, existing.KeyPass); err != nil {
			return SessionView{}, err
		}
		if in.ClearVncPass {
			rec.VncPass = ""
		} else if rec.VncPass, err = keepSecret(in.VncPass, existing.VncPass); err != nil {
			return SessionView{}, err
		}
		rec.CreatedAt = existing.CreatedAt
		*existing = rec
	} else {
		var err error
		if rec.Password, err = keepSecret(in.Password, ""); err != nil {
			return SessionView{}, err
		}
		if rec.KeyPass, err = keepSecret(in.KeyPass, ""); err != nil {
			return SessionView{}, err
		}
		if rec.VncPass, err = keepSecret(in.VncPass, ""); err != nil {
			return SessionView{}, err
		}
		s.cfg.Sessions = append(s.cfg.Sessions, rec)
	}

	if err := s.saveLocked(); err != nil {
		return SessionView{}, err
	}
	return rec.view(), nil
}

func (s *Store) ClearSecret(id, field string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.cfg.Sessions {
		if s.cfg.Sessions[i].ID != id {
			continue
		}
		switch field {
		case "password":
			s.cfg.Sessions[i].Password = ""
		case "keyPass":
			s.cfg.Sessions[i].KeyPass = ""
		case "vncPass":
			s.cfg.Sessions[i].VncPass = ""
		}
		s.cfg.Sessions[i].UpdatedAt = time.Now().Unix()
		return s.saveLocked()
	}
	return ErrNotFound
}

// Duplicate 复制一个会话：配置和已保存的凭据原样带过去，名字加「副本」。
// 凭据是 DPAPI 加密的密文，和会话 ID 无关，所以直接拷过来即可。
func (s *Store) Duplicate(id string) (SessionView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.cfg.Sessions {
		if s.cfg.Sessions[i].ID != id {
			continue
		}
		now := time.Now().Unix()
		cp := s.cfg.Sessions[i]
		cp.ID = uuid.NewString()
		cp.Name = cp.Name + " 副本"
		cp.CreatedAt = now
		cp.UpdatedAt = now
		s.cfg.Sessions = append(s.cfg.Sessions, cp)
		if err := s.saveLocked(); err != nil {
			return SessionView{}, err
		}
		return cp.view(), nil
	}
	return SessionView{}, ErrNotFound
}

func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.cfg.Sessions {
		if s.cfg.Sessions[i].ID == id {
			s.cfg.Sessions = append(s.cfg.Sessions[:i], s.cfg.Sessions[i+1:]...)
			return s.saveLocked()
		}
	}
	return ErrNotFound
}

func (s *Store) Password(id string) (string, error) {
	s.mu.Lock()
	var raw string
	for _, v := range s.cfg.Sessions {
		if v.ID == id {
			raw = v.Password
		}
	}
	s.mu.Unlock()
	return openSecret(raw)
}

func (s *Store) KeyPassphrase(id string) (string, error) {
	s.mu.Lock()
	var raw string
	for _, v := range s.cfg.Sessions {
		if v.ID == id {
			raw = v.KeyPass
		}
	}
	s.mu.Unlock()
	return openSecret(raw)
}

// VncPassword 返回图形桌面的 VNC 密码（没设就是空，通常用 -nopw + SSH 隧道即可）。
func (s *Store) VncPassword(id string) (string, error) {
	s.mu.Lock()
	var raw string
	for _, v := range s.cfg.Sessions {
		if v.ID == id {
			raw = v.VncPass
		}
	}
	s.mu.Unlock()
	return openSecret(raw)
}

func openSecret(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	sealed, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return "", fmt.Errorf("凭据格式错误: %w", err)
	}
	plain, err := unprotect(sealed)
	if err != nil {
		return "", fmt.Errorf("无法解密，可能是在其他 Windows 账户下保存的: %w", err)
	}
	return string(plain), nil
}

func KnownHostsPath() (string, error) {
	dir, err := Dir()
	if err != nil {
		return "", err
	}
	p := filepath.Join(dir, "known_hosts")
	if _, err := os.Stat(p); os.IsNotExist(err) {
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			return "", err
		}
	}
	return p, nil
}
