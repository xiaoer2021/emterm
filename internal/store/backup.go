package store

import (
	"encoding/base64"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Backup 是可迁移的完整配置快照。
// 会话里的 Password / KeyPass / VncPass 在 Backup 中是明文，只用于交给应用层打包加密；
// 写入本机 config.bin 前会重新用当前 Windows 用户的 DPAPI 加密。
type Backup struct {
	Sessions []Session   `json:"sessions"`
	Settings Settings    `json:"settings"`
	Window   WindowState `json:"window"`
}

// ExportBackup 返回完整配置，并把密码 / 私钥口令 / VNC 密码从 DPAPI 密文解成明文。
// 个别凭据解不开（例如换过 Windows 账户保存的）不会阻断导出：该字段按未设置导出，并在 warnings 里说明。
func (s *Store) ExportBackup() (Backup, []string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	out := Backup{
		Settings: s.cfg.Settings,
		Window:   s.cfg.Window,
		Sessions: make([]Session, 0, len(s.cfg.Sessions)),
	}
	var warnings []string
	for _, v := range s.cfg.Sessions {
		cp := v
		if len(v.Forwards) > 0 {
			cp.Forwards = append([]Forward(nil), v.Forwards...)
		}
		fields := []struct {
			label string
			raw   string
			dst   *string
		}{
			{"登录密码", v.Password, &cp.Password},
			{"私钥口令", v.KeyPass, &cp.KeyPass},
			{"VNC 密码", v.VncPass, &cp.VncPass},
		}
		for _, f := range fields {
			if f.raw == "" {
				*f.dst = ""
				continue
			}
			plain, err := openSecret(f.raw)
			if err != nil {
				warnings = append(warnings, fmt.Sprintf("会话「%s」的%s无法解密，已按未设置导出", v.Name, f.label))
				*f.dst = ""
			} else {
				*f.dst = plain
			}
		}
		out.Sessions = append(out.Sessions, cp)
	}
	return out, warnings, nil
}

// ImportBackup 用备份替换全部会话、系统设置和窗口状态。
// 会话里的明文凭据立刻用本机 DPAPI 重新加密，所以换电脑 / 换 Windows 用户导入后可以直接连接。
func (s *Store) ImportBackup(b Backup) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	sessions := make([]Session, 0, len(b.Sessions))
	seenID := map[string]bool{}
	for _, v := range b.Sessions {
		rec := v
		rec.Name = strings.TrimSpace(rec.Name)
		rec.Group = strings.TrimSpace(rec.Group)
		rec.Host = strings.TrimSpace(rec.Host)
		rec.User = strings.TrimSpace(rec.User)
		rec.KeyPath = strings.TrimSpace(rec.KeyPath)
		rec.VncHost = strings.TrimSpace(rec.VncHost)
		rec.VncAuto = strings.TrimSpace(rec.VncAuto)
		if rec.Host == "" {
			continue
		}
		if rec.Kind != KindDesktop {
			rec.Kind = KindSSH
		}
		if rec.Auth != AuthKey {
			rec.Auth = AuthPassword
		}
		if rec.Port <= 0 || rec.Port > 65535 {
			rec.Port = 22
		}
		if rec.User == "" {
			rec.User = "root"
		}
		if rec.Name == "" {
			rec.Name = rec.User + "@" + rec.Host
		}
		if rec.VncPort < 0 || rec.VncPort > 65535 {
			rec.VncPort = 0
		}
		rec.ID = strings.TrimSpace(rec.ID)
		if rec.ID == "" || seenID[rec.ID] {
			rec.ID = uuid.NewString()
		}
		seenID[rec.ID] = true
		now := time.Now().Unix()
		if rec.CreatedAt <= 0 {
			rec.CreatedAt = now
		}
		if rec.UpdatedAt <= 0 {
			rec.UpdatedAt = rec.CreatedAt
		}
		var err error
		if rec.Password, err = sealSecret(rec.Password); err != nil {
			return err
		}
		if rec.KeyPass, err = sealSecret(rec.KeyPass); err != nil {
			return err
		}
		if rec.VncPass, err = sealSecret(rec.VncPass); err != nil {
			return err
		}
		sessions = append(sessions, rec)
	}

	s.cfg.Sessions = sessions
	s.cfg.Settings = mergeSettings(DefaultSettings(), b.Settings)
	if b.Window.W >= 400 && b.Window.H >= 300 {
		s.cfg.Window = b.Window
	}
	return s.saveLocked()
}

func sealSecret(plain string) (string, error) {
	if plain == "" {
		return "", nil
	}
	sealed, err := protect([]byte(plain))
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(sealed), nil
}
