package store

import (
	"encoding/json"
	"os"
	"testing"
)

func TestBackupRoundTripAcrossMachines(t *testing.T) {
	t.Setenv("AppData", t.TempDir())
	src, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	v, err := src.Save(SessionInput{
		Kind:     KindDesktop,
		Name:     "生产机",
		Group:    "核心",
		Host:     "10.0.0.8",
		Port:     2222,
		User:     "deploy",
		Auth:     AuthKey,
		Password: "pw-secret",
		KeyPath:  "C:\\keys\\prod",
		KeyPass:  "key-pass-secret",
		Color:    "#e06c75",
		Forwards: []Forward{{Type: ForwardLocal, ListenHost: "127.0.0.1", ListenPort: 8080, DestHost: "127.0.0.1", DestPort: 80, Enabled: true}},
		VncHost:  "127.0.0.1",
		VncPort:  5901,
		VncPass:  "vnc-secret",
		VncAuto:  "x11vnc -display :1",
	})
	if err != nil {
		t.Fatal(err)
	}
	settings := src.Settings()
	settings.Theme = "Custom Theme"
	settings.FontSize = 18
	settings.AIEndpoint = "http://192.168.60.200:17766/v1"
	settings.AIModel = "my-model"
	settings.AIKey = "sk-ai-secret"
	settings.AIFileMode = "remote"
	if err := src.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	src.SaveWindow(1280, 820)

	backup, warnings, err := src.ExportBackup()
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", warnings)
	}
	if len(backup.Sessions) != 1 {
		t.Fatalf("sessions = %d", len(backup.Sessions))
	}
	got := backup.Sessions[0]
	if got.Password != "pw-secret" || got.KeyPass != "key-pass-secret" || got.VncPass != "vnc-secret" {
		t.Fatalf("导出应解密凭据: %+v", got)
	}
	if backup.Settings.AIKey != "sk-ai-secret" || backup.Settings.Theme != "Custom Theme" {
		t.Fatalf("settings not exported: %+v", backup.Settings)
	}
	if backup.Window.W != 1280 || backup.Window.H != 820 {
		t.Fatalf("window = %+v", backup.Window)
	}

	// 模拟另一台电脑：全新的配置目录与全新的 Store
	t.Setenv("AppData", t.TempDir())
	dst, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	if err := dst.ImportBackup(backup); err != nil {
		t.Fatal(err)
	}
	views := dst.Sessions()
	if len(views) != 1 {
		t.Fatalf("导入后会话数 = %d", len(views))
	}
	iv := views[0]
	if iv.ID != v.ID || iv.Name != "生产机" || iv.Group != "核心" || iv.Kind != KindDesktop ||
		iv.Host != "10.0.0.8" || iv.Port != 2222 || iv.User != "deploy" || iv.Auth != AuthKey ||
		iv.KeyPath != "C:\\keys\\prod" || iv.Color != "#e06c75" ||
		iv.VncHost != "127.0.0.1" || iv.VncPort != 5901 || iv.VncAuto != "x11vnc -display :1" ||
		!iv.HasPassword || !iv.HasKeyPass || !iv.HasVncPass ||
		len(iv.Forwards) != 1 || iv.Forwards[0].ListenPort != 8080 ||
		iv.CreatedAt != v.CreatedAt {
		t.Fatalf("导入后会话字段不一致: %+v", iv)
	}
	if pw, err := dst.Password(iv.ID); err != nil || pw != "pw-secret" {
		t.Fatalf("导入后密码 = %q, %v", pw, err)
	}
	if kp, err := dst.KeyPassphrase(iv.ID); err != nil || kp != "key-pass-secret" {
		t.Fatalf("导入后私钥口令 = %q, %v", kp, err)
	}
	if vp, err := dst.VncPassword(iv.ID); err != nil || vp != "vnc-secret" {
		t.Fatalf("导入后 VNC 密码 = %q, %v", vp, err)
	}
	ds := dst.Settings()
	if ds.Theme != "Custom Theme" || ds.FontSize != 18 || ds.AIEndpoint != "http://192.168.60.200:17766/v1" ||
		ds.AIModel != "my-model" || ds.AIKey != "sk-ai-secret" || ds.AIFileMode != "remote" {
		t.Fatalf("导入后设置不一致: %+v", ds)
	}
	if w := dst.Window(); w.W != 1280 || w.H != 820 {
		t.Fatalf("导入后窗口 = %+v", w)
	}
	raw, err := os.ReadFile(dst.Path())
	if err != nil {
		t.Fatal(err)
	}
	if json.Valid(raw) {
		t.Fatal("导入后配置文件仍应为 DPAPI 加密文件")
	}
	plain, err := unprotect(raw)
	if err != nil {
		t.Fatalf("unprotect imported config: %v", err)
	}
	if json.Valid(plain) && len(plain) > 0 {
		t.Logf("decrypted config ok")
	}
}

func TestExportBackupWarnsOnUndecryptableSecret(t *testing.T) {
	t.Setenv("AppData", t.TempDir())
	s, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	v, err := s.Save(SessionInput{Name: "broken", Host: "example.com", Port: 22, User: "root", Password: "ok"})
	if err != nil {
		t.Fatal(err)
	}
	// 模拟其他 Windows 账户保存的、本机解不开的凭据密文
	s.mu.Lock()
	for i := range s.cfg.Sessions {
		if s.cfg.Sessions[i].ID == v.ID {
			s.cfg.Sessions[i].Password = "bm90LWEtdmFsaWQtc2VhbA=="
		}
	}
	s.mu.Unlock()

	backup, warnings, err := s.ExportBackup()
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) == 0 {
		t.Fatal("expected warning for undecryptable secret")
	}
	if len(backup.Sessions) != 1 || backup.Sessions[0].Password != "" {
		t.Fatalf("解不开的凭据应按空导出: %+v", backup.Sessions)
	}
}

func TestImportBackupSanitizesAndReplaces(t *testing.T) {
	t.Setenv("AppData", t.TempDir())
	s, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Save(SessionInput{Name: "old", Host: "old.example.com", Port: 22, User: "root"}); err != nil {
		t.Fatal(err)
	}
	if err := s.ImportBackup(Backup{Sessions: []Session{
		{ID: "same", Host: "a.example.com"},
		{ID: "same", Host: "b.example.com", Port: 70000, Auth: "weird", Password: "p2"},
		{ID: "nohost"},
	}}); err != nil {
		t.Fatal(err)
	}
	views := s.Sessions()
	if len(views) != 2 {
		t.Fatalf("空主机应跳过，重复 ID 应重新生成，实际 %d 条: %+v", len(views), views)
	}
	if views[0].ID == views[1].ID {
		t.Fatal("重复 ID 未重新生成")
	}
	for _, v := range views {
		if v.Port != 22 || v.User != "root" || v.Auth != AuthPassword {
			t.Fatalf("字段未归一化: %+v", v)
		}
	}
}
