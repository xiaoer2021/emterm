package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"emterm/internal/store"
)

func TestConfigBackupEncryptRoundTrip(t *testing.T) {
	plain := []byte(`{"format":"emterm-config","secret":"p@ssw0rd"}`)
	sealed, err := encryptConfigBackup(plain, " pass123 ")
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	if !bytes.HasPrefix(sealed, []byte(configBackupMagic)) {
		t.Fatal("密文缺少魔数")
	}
	if bytes.Contains(sealed, []byte("p@ssw0rd")) {
		t.Fatal("密文里不应出现明文")
	}
	// 密码前后空白应统一处理
	got, err := decryptConfigBackup(sealed, "pass123")
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	if string(got) != string(plain) {
		t.Fatalf("round trip mismatch: %q", got)
	}

	if _, err := decryptConfigBackup(sealed, "wrong-pass"); err == nil || !strings.Contains(err.Error(), "密码错误") {
		t.Fatalf("错误密码应提示密码错误，实际: %v", err)
	}
	if _, err := decryptConfigBackup([]byte("not a backup file at all"), "pass123"); err == nil || !strings.Contains(err.Error(), "不是 EmTerm") {
		t.Fatalf("非备份文件应明确提示，实际: %v", err)
	}
	tampered := append([]byte(nil), sealed...)
	tampered[len(tampered)-1] ^= 0xff
	if _, err := decryptConfigBackup(tampered, "pass123"); err == nil {
		t.Fatal("篡改密文应解密失败")
	}

	// 每次导出随机 salt/nonce，相同内容两次加密结果应不同
	sealed2, err := encryptConfigBackup(plain, "pass123")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(sealed, sealed2) {
		t.Fatal("两次加密结果不应相同")
	}
	if got2, err := decryptConfigBackup(sealed2, "pass123"); err != nil || string(got2) != string(plain) {
		t.Fatalf("第二次解密失败: %v", err)
	}
}

func TestConfigBackupExportImportFiles(t *testing.T) {
	dir1 := t.TempDir()
	t.Setenv("APPDATA", dir1)
	st1, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	v, err := st1.Save(store.SessionInput{
		Name:     "迁移测试",
		Group:    "生产",
		Host:     "192.168.1.20",
		Port:     22,
		User:     "ops",
		Auth:     store.AuthPassword,
		Password: "pw-secret-1",
		KeyPath:  "/home/ops/.ssh/id_ed25519",
		KeyPass:  "key-pass-1",
		Forwards: []store.Forward{{Type: store.ForwardLocal, ListenHost: "127.0.0.1", ListenPort: 18080, DestHost: "10.0.0.2", DestPort: 80, Enabled: true}},
		Color:    "#61afef",
	})
	if err != nil {
		t.Fatal(err)
	}
	settings := st1.Settings()
	settings.AIEndpoint = "http://192.168.60.200:17766/v1"
	settings.AIModel = "llama3"
	settings.AIKey = "sk-ai-secret-1"
	settings.Theme = "One Dark"
	if err := st1.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	st1.SaveWindow(1440, 900)
	khPath, err := store.KnownHostsPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(khPath, []byte("host1 ssh-ed25519 AAAAkey1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	app1 := &App{store: st1}
	localData := map[string]string{
		"emterm.ai.v2.ops@192.168.1.20:22.chat-1": `{"id":"chat-1","messages":[]}`,
		"emterm.history":     `["df -h","uptime"]`,
		"emterm.hl.rules.v1": `[{"pattern":"error","color":"#f00"}]`,
		"emterm.tools.w":     "360",
	}
	backupPath := filepath.Join(t.TempDir(), "EmTerm-backup.emcfg")
	res, err := app1.writeConfigBackup(backupPath, "pass1234", localData)
	if err != nil {
		t.Fatalf("writeConfigBackup: %v", err)
	}
	if res.Canceled || res.Sessions != 1 || res.LocalKeys != len(localData) || res.Size <= 0 || len(res.Warnings) != 0 {
		t.Fatalf("unexpected export result: %+v", res)
	}
	raw, err := os.ReadFile(backupPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"pw-secret-1", "key-pass-1", "sk-ai-secret-1", "emterm.ai.v2"} {
		if bytes.Contains(raw, []byte(secret)) {
			t.Fatalf("备份文件不应含明文 %q", secret)
		}
	}
	if _, err := app1.writeConfigBackup(filepath.Join(t.TempDir(), "short.emcfg"), "123", nil); err == nil {
		t.Fatal("过短的密码应被拒绝")
	}

	// 模拟新电脑
	dir2 := t.TempDir()
	t.Setenv("APPDATA", dir2)
	st2, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st2.Save(store.SessionInput{Name: "本机原有", Host: "old.example.com", Port: 22, User: "root", Password: "old-pass"}); err != nil {
		t.Fatal(err)
	}
	kh2Path, err := store.KnownHostsPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(kh2Path, []byte("host2 ssh-ed25519 AAAAkey2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	app2 := &App{store: st2}

	// 错误密码不能破坏现有配置
	if _, err := app2.importConfigFile(backupPath, "bad-password"); err == nil || !strings.Contains(err.Error(), "密码错误") {
		t.Fatalf("错误密码导入应失败，实际: %v", err)
	}
	if got := st2.Sessions(); len(got) != 1 || got[0].Name != "本机原有" {
		t.Fatalf("错误密码导入后现有配置不应变化: %+v", got)
	}

	res2, err := app2.importConfigFile(backupPath, "pass1234")
	if err != nil {
		t.Fatalf("importConfigFile: %v", err)
	}
	if res2.Sessions != 1 || len(res2.LocalData) != len(localData) || res2.LocalData["emterm.tools.w"] != "360" {
		t.Fatalf("unexpected import result: %+v", res2)
	}
	for k, want := range localData {
		if got := res2.LocalData[k]; got != want {
			t.Fatalf("localData[%s] = %q, want %q", k, got, want)
		}
	}
	views := st2.Sessions()
	if len(views) != 1 || views[0].ID != v.ID || views[0].Name != "迁移测试" || !views[0].HasPassword || !views[0].HasKeyPass {
		t.Fatalf("导入后会话不对: %+v", views)
	}
	if pw, err := st2.Password(v.ID); err != nil || pw != "pw-secret-1" {
		t.Fatalf("新电脑密码解密 = %q, %v", pw, err)
	}
	if kp, err := st2.KeyPassphrase(v.ID); err != nil || kp != "key-pass-1" {
		t.Fatalf("新电脑私钥口令 = %q, %v", kp, err)
	}
	s2 := st2.Settings()
	if s2.AIEndpoint != "http://192.168.60.200:17766/v1" || s2.AIModel != "llama3" || s2.AIKey != "sk-ai-secret-1" || s2.Theme != "One Dark" {
		t.Fatalf("导入后设置不对: %+v", s2)
	}
	if w := st2.Window(); w.W != 1440 || w.H != 900 {
		t.Fatalf("导入后窗口 = %+v", w)
	}
	kh2, err := os.ReadFile(kh2Path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(kh2), "AAAAkey2") || !strings.Contains(string(kh2), "AAAAkey1") {
		t.Fatalf("known_hosts 应合并两边条目: %q", kh2)
	}

	// 重新打开磁盘上的配置，确认导入已经持久化
	reopened, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	if len(reopened.Sessions()) != 1 || reopened.Settings().AIKey != "sk-ai-secret-1" {
		t.Fatalf("导入结果没有持久化: %+v", reopened.Sessions())
	}

	// 非备份文件 / 更高版本格式
	badFile := filepath.Join(t.TempDir(), "bad.emcfg")
	if err := os.WriteFile(badFile, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := app2.importConfigFile(badFile, "pass1234"); err == nil || !strings.Contains(err.Error(), "不是 EmTerm") {
		t.Fatalf("非备份文件应报错，实际: %v", err)
	}
	futurePlain := []byte(`{"format":"emterm-config","version":99}`)
	futureSealed, err := encryptConfigBackup(futurePlain, "pass1234")
	if err != nil {
		t.Fatal(err)
	}
	futureFile := filepath.Join(t.TempDir(), "future.emcfg")
	if err := os.WriteFile(futureFile, futureSealed, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := app2.importConfigFile(futureFile, "pass1234"); err == nil || !strings.Contains(err.Error(), "更高版本") {
		t.Fatalf("高版本备份应提示升级，实际: %v", err)
	}
}
