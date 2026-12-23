package main

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"
	"golang.org/x/crypto/scrypt"

	"emterm/internal/store"
)

// 配置备份文件（换电脑迁移用）：
//
//	魔数 "EMTERMCFG\x01" | salt(16B) | nonce(12B) | AES-256-GCM 密文
//
// 密钥由用户输入的口令经 scrypt 派生（不依赖 Windows DPAPI，换电脑 / 换 Windows 用户都能导入）。
// 明文 JSON 里包含：全部会话（密码等为明文，解密后重新用本机 DPAPI 加密写回 config.bin）、
// 系统设置（含 AI 配置）、窗口尺寸、WebView 本地数据（AI 历史、命令历史、高亮规则、布局等）和 known_hosts。
const (
	configBackupMagic       = "EMTERMCFG\x01"
	configBackupFormat      = "emterm-config"
	configBackupVersion     = 1
	configBackupSaltLen     = 16
	configBackupNonceLen    = 12
	configBackupMinPassword = 6
	configBackupExt         = ".emcfg"
)

type configBackupPayload struct {
	Format       string            `json:"format"`
	Version      int               `json:"version"`
	ExportedAt   int64             `json:"exportedAt"`
	AppVersion   string            `json:"appVersion,omitempty"`
	Hostname     string            `json:"hostname,omitempty"`
	Sessions     []store.Session   `json:"sessions"`
	Settings     store.Settings    `json:"settings"`
	Window       store.WindowState `json:"window"`
	LocalStorage map[string]string `json:"localStorage,omitempty"`
	KnownHosts   string            `json:"knownHosts,omitempty"`
}

// ConfigExportResult 是导出配置的结果。
type ConfigExportResult struct {
	Path      string   `json:"path"`
	Canceled  bool     `json:"canceled"`
	Sessions  int      `json:"sessions"`
	LocalKeys int      `json:"localKeys"`
	Size      int64    `json:"size"`
	Warnings  []string `json:"warnings,omitempty"`
}

// ConfigImportResult 是导入配置的结果；LocalData 是解密出来的 WebView 本地数据（键 → 文本），
// 由前端写回 localStorage 后刷新界面。
type ConfigImportResult struct {
	Path      string            `json:"path"`
	Canceled  bool              `json:"canceled"`
	Sessions  int               `json:"sessions"`
	LocalData map[string]string `json:"localData,omitempty"`
	Warnings  []string          `json:"warnings,omitempty"`
}

func newConfigBackupAEAD(password string, salt []byte) (cipher.AEAD, error) {
	key, err := scrypt.Key([]byte(password), salt, 1<<15, 8, 1, 32)
	if err != nil {
		return nil, fmt.Errorf("派生加密密钥失败：%w", err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("初始化加密算法失败：%w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("初始化加密模式失败：%w", err)
	}
	return gcm, nil
}

func normalizeBackupPassword(password string) string {
	return strings.TrimSpace(password)
}

func encryptConfigBackup(plain []byte, password string) ([]byte, error) {
	password = normalizeBackupPassword(password)
	if password == "" {
		return nil, errors.New("备份密码不能为空")
	}
	salt := make([]byte, configBackupSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return nil, fmt.Errorf("生成随机盐失败：%w", err)
	}
	aead, err := newConfigBackupAEAD(password, salt)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("生成随机数失败：%w", err)
	}
	header := make([]byte, 0, len(configBackupMagic)+len(salt)+len(nonce))
	header = append(header, configBackupMagic...)
	header = append(header, salt...)
	header = append(header, nonce...)
	sealed := aead.Seal(nil, nonce, plain, header)
	out := make([]byte, 0, len(header)+len(sealed))
	out = append(out, header...)
	out = append(out, sealed...)
	return out, nil
}

func decryptConfigBackup(file []byte, password string) ([]byte, error) {
	headerLen := len(configBackupMagic) + configBackupSaltLen + configBackupNonceLen
	if len(file) < headerLen || !bytes.HasPrefix(file, []byte(configBackupMagic)) {
		return nil, errors.New("这不是 EmTerm 的配置备份文件，或文件已损坏")
	}
	password = normalizeBackupPassword(password)
	if password == "" {
		return nil, errors.New("请输入备份密码")
	}
	salt := file[len(configBackupMagic) : len(configBackupMagic)+configBackupSaltLen]
	nonce := file[len(configBackupMagic)+configBackupSaltLen : headerLen]
	header := file[:headerLen]
	aead, err := newConfigBackupAEAD(password, salt)
	if err != nil {
		return nil, err
	}
	if len(nonce) != aead.NonceSize() {
		return nil, errors.New("这不是 EmTerm 的配置备份文件，或文件已损坏")
	}
	plain, err := aead.Open(nil, nonce, file[headerLen:], header)
	if err != nil {
		return nil, errors.New("密码错误，或备份文件已损坏")
	}
	return plain, nil
}

// readKnownHostsForBackup 读取 known_hosts 的文本内容（没有就返回空）。
func readKnownHostsForBackup() string {
	p, err := store.KnownHostsPath()
	if err != nil {
		return ""
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return string(raw)
}

// mergeKnownHosts 把备份里的主机指纹合并进本机 known_hosts（按行去重，保留本机已有条目）。
func mergeKnownHosts(text string) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	p, err := store.KnownHostsPath()
	if err != nil {
		return err
	}
	existing, _ := os.ReadFile(p)
	seen := map[string]bool{}
	lines := make([]string, 0)
	add := func(s string) {
		s = strings.ReplaceAll(s, "\r\n", "\n")
		for _, ln := range strings.Split(s, "\n") {
			t := strings.TrimSpace(ln)
			if t == "" || seen[t] {
				continue
			}
			seen[t] = true
			lines = append(lines, t)
		}
	}
	add(string(existing))
	add(text)
	return os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600)
}

// ExportConfig 弹出保存对话框，把当前设备的全部配置（会话、密码、系统设置、AI 配置、
// WebView 本地数据等）打包成一个口令加密的 .emcfg 文件。
// localData 由前端传入（所有 localStorage 键值）。
func (a *App) ExportConfig(password string, localData map[string]string) (ConfigExportResult, error) {
	password = normalizeBackupPassword(password)
	if a.store == nil {
		return ConfigExportResult{}, errors.New("配置未加载")
	}
	if a.ctx == nil {
		return ConfigExportResult{}, errors.New("窗口尚未就绪，无法打开保存对话框")
	}
	if len([]rune(password)) < configBackupMinPassword {
		return ConfigExportResult{}, fmt.Errorf("导出密码至少需要 %d 个字符", configBackupMinPassword)
	}
	path, err := runtime.SaveFileDialog(a.ctx, runtime.SaveDialogOptions{
		Title:                "导出 EmTerm 配置",
		DefaultFilename:      "EmTerm配置备份-" + time.Now().Format("20060102-150405") + configBackupExt,
		CanCreateDirectories: true,
		Filters: []runtime.FileFilter{
			{DisplayName: "EmTerm 配置备份 (*.emcfg)", Pattern: "*.emcfg"},
		},
	})
	if err != nil {
		return ConfigExportResult{}, fmt.Errorf("打开保存对话框失败：%w", err)
	}
	path = strings.TrimSpace(path)
	if path == "" {
		return ConfigExportResult{Canceled: true}, nil
	}
	if filepath.Ext(path) == "" {
		path += configBackupExt
	}
	return a.writeConfigBackup(path, password, localData)
}

// writeConfigBackup 是导出配置的实际实现（不弹对话框，便于测试）。
func (a *App) writeConfigBackup(path, password string, localData map[string]string) (ConfigExportResult, error) {
	password = normalizeBackupPassword(password)
	if a.store == nil {
		return ConfigExportResult{}, errors.New("配置未加载")
	}
	if len([]rune(password)) < configBackupMinPassword {
		return ConfigExportResult{}, fmt.Errorf("导出密码至少需要 %d 个字符", configBackupMinPassword)
	}
	if strings.TrimSpace(path) == "" {
		return ConfigExportResult{}, errors.New("备份文件路径不能为空")
	}

	backup, warnings, err := a.store.ExportBackup()
	if err != nil {
		return ConfigExportResult{}, fmt.Errorf("读取本机配置失败：%w", err)
	}
	local := make(map[string]string, len(localData))
	for k, v := range localData {
		if k := strings.TrimSpace(k); k != "" {
			local[k] = v
		}
	}
	hostname, _ := os.Hostname()
	payload := configBackupPayload{
		Format:     configBackupFormat,
		Version:    configBackupVersion,
		ExportedAt: time.Now().Unix(),
		AppVersion: appVersion,
		Hostname:   hostname,
		Sessions:   backup.Sessions,
		Settings:   backup.Settings,
		Window:     backup.Window,
		KnownHosts: readKnownHostsForBackup(),
	}
	if len(local) > 0 {
		payload.LocalStorage = local
	}
	plain, err := json.Marshal(payload)
	if err != nil {
		return ConfigExportResult{}, fmt.Errorf("打包配置失败：%w", err)
	}
	sealed, err := encryptConfigBackup(plain, password)
	if err != nil {
		return ConfigExportResult{}, err
	}
	if err := os.WriteFile(path, sealed, 0o600); err != nil {
		return ConfigExportResult{}, fmt.Errorf("写入备份文件失败：%w", err)
	}
	return ConfigExportResult{
		Path:      path,
		Sessions:  len(backup.Sessions),
		LocalKeys: len(local),
		Size:      int64(len(sealed)),
		Warnings:  warnings,
	}, nil
}

// ImportConfig 弹出打开对话框，用备份密码解密 .emcfg 并替换本机配置。
func (a *App) ImportConfig(password string) (ConfigImportResult, error) {
	password = normalizeBackupPassword(password)
	if a.store == nil {
		return ConfigImportResult{}, errors.New("配置未加载")
	}
	if a.ctx == nil {
		return ConfigImportResult{}, errors.New("窗口尚未就绪，无法打开文件对话框")
	}
	if password == "" {
		return ConfigImportResult{}, errors.New("请输入备份密码")
	}
	path, err := runtime.OpenFileDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "选择 EmTerm 配置备份",
		Filters: []runtime.FileFilter{
			{DisplayName: "EmTerm 配置备份 (*.emcfg)", Pattern: "*.emcfg"},
			{DisplayName: "所有文件 (*.*)", Pattern: "*.*"},
		},
	})
	if err != nil {
		return ConfigImportResult{}, fmt.Errorf("打开文件对话框失败：%w", err)
	}
	path = strings.TrimSpace(path)
	if path == "" {
		return ConfigImportResult{Canceled: true}, nil
	}
	return a.importConfigFile(path, password)
}

// importConfigFile 是导入配置的实际实现（不弹对话框，便于测试）。
func (a *App) importConfigFile(path, password string) (ConfigImportResult, error) {
	if a.store == nil {
		return ConfigImportResult{}, errors.New("配置未加载")
	}
	password = normalizeBackupPassword(password)
	if password == "" {
		return ConfigImportResult{}, errors.New("请输入备份密码")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return ConfigImportResult{}, fmt.Errorf("读取备份文件失败：%w", err)
	}
	plain, err := decryptConfigBackup(raw, password)
	if err != nil {
		return ConfigImportResult{}, err
	}
	var payload configBackupPayload
	if err := json.Unmarshal(plain, &payload); err != nil {
		return ConfigImportResult{}, errors.New("备份内容损坏或不兼容，无法导入")
	}
	if payload.Format != configBackupFormat {
		return ConfigImportResult{}, errors.New("不是 EmTerm 的配置备份内容")
	}
	if payload.Version > configBackupVersion {
		return ConfigImportResult{}, fmt.Errorf("备份文件来自更高版本的 EmTerm（格式 v%d），请先升级 EmTerm 再导入", payload.Version)
	}

	if err := a.store.ImportBackup(store.Backup{
		Sessions: payload.Sessions,
		Settings: payload.Settings,
		Window:   payload.Window,
	}); err != nil {
		return ConfigImportResult{}, fmt.Errorf("写入配置失败：%w", err)
	}

	warnings := make([]string, 0)
	if err := mergeKnownHosts(payload.KnownHosts); err != nil {
		warnings = append(warnings, "known_hosts 合并失败："+err.Error())
	}
	local := make(map[string]string, len(payload.LocalStorage))
	for k, v := range payload.LocalStorage {
		if k := strings.TrimSpace(k); k != "" {
			local[k] = v
		}
	}
	return ConfigImportResult{
		Path:      path,
		Sessions:  len(a.store.SessionsRaw()),
		LocalData: local,
		Warnings:  warnings,
	}, nil
}
