package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/crypto/pbkdf2"
	"golang.org/x/sys/windows"

	"emterm/internal/store"
)

func encryptIShellTestSecret(t *testing.T, key, plain string) string {
	t.Helper()
	salt := []byte("0123456789abcdef")
	nonce := []byte("0123456789ab")
	pwd := append(append([]byte{}, key...), salt...)
	dk := pbkdf2.Key(pwd, salt, ishellProPBKIter, ishellProKeyLen, sha256.New)
	block, err := aes.NewCipher(dk)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	ct := gcm.Seal(nil, nonce, []byte(plain), nil)
	return ishellProEncPrefix + ishellProEncVersion + "$" +
		base64.StdEncoding.EncodeToString(salt) + "$" +
		base64.StdEncoding.EncodeToString(nonce) + "$" +
		base64.StdEncoding.EncodeToString(ct)
}

func testDPAPIProtect(t *testing.T, plain []byte) []byte {
	t.Helper()
	in := windows.DataBlob{Size: uint32(len(plain)), Data: &plain[0]}
	var out windows.DataBlob
	if err := windows.CryptProtectData(&in, nil, nil, 0, nil, 0x1, &out); err != nil {
		t.Fatalf("CryptProtectData: %v", err)
	}
	defer func() { _, _ = windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data))) }()
	return append([]byte(nil), unsafe.Slice(out.Data, out.Size)...)
}

func TestIShellProSecretDecrypt(t *testing.T) {
	key := strings.Repeat("k", ishellProKeyLen)
	enc := encryptIShellTestSecret(t, key, "Llmy123456@2025")
	got, err := decryptIShellProSecret(enc, [][]byte{[]byte(key)})
	if err != nil || got != "Llmy123456@2025" {
		t.Fatalf("解密失败: %q %v", got, err)
	}
	// 错误密钥应失败
	if _, err := decryptIShellProSecret(enc, [][]byte{[]byte(strings.Repeat("x", ishellProKeyLen))}); err == nil {
		t.Fatal("错误密钥不应解密成功")
	}
	// 多种异常输入都返回错误而不是 panic
	for _, bad := range []string{
		"",
		"plain",
		"$ENC$",
		"$ENC$1$no-salt",
		"$ENC$2$" + strings.Split(enc, "$")[3] + "$" + strings.Split(enc, "$")[4] + "$" + strings.Split(enc, "$")[5],
		"$ENC$1$***$" + strings.Split(enc, "$")[4] + "$" + strings.Split(enc, "$")[5],
		"$ENC$1$" + strings.Split(enc, "$")[3] + "$***$" + strings.Split(enc, "$")[5],
		"$ENC$1$" + strings.Split(enc, "$")[3] + "$" + strings.Split(enc, "$")[4] + "$***",
	} {
		if _, err := decryptIShellProSecret(bad, [][]byte{[]byte(key)}); err == nil {
			t.Fatalf("异常输入应报错: %q", bad)
		}
	}
	// 没有主密钥时失败
	if _, err := decryptIShellProSecret(enc, nil); err == nil {
		t.Fatal("无密钥不应解密成功")
	}
}

func TestParseIShellProDBDecryptsPasswordAndImport(t *testing.T) {
	app := newImportTestApp(t)
	src := t.TempDir()
	key := strings.Repeat("s", ishellProKeyLen)
	if err := os.WriteFile(filepath.Join(src, "credential.key"), append([]byte("ISK1\x01\x01"), testDPAPIProtect(t, []byte(key))...), 0o600); err != nil {
		t.Fatal(err)
	}
	keyFile := filepath.Join(src, "id_ed25519")
	if err := os.WriteFile(keyFile, []byte("PRIVATE KEY"), 0o600); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(src, "ishellpro.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE hosts (
		id TEXT PRIMARY KEY, name TEXT, protocol TEXT, ip TEXT, port INTEGER, username TEXT,
		auth_method TEXT, password TEXT, private_key TEXT, passphrase TEXT
	)`); err != nil {
		t.Fatal(err)
	}
	pwEnc := encryptIShellTestSecret(t, key, "p@ss-1")
	ppEnc := encryptIShellTestSecret(t, key, "key-pass-2")
	if _, err := db.Exec(`INSERT INTO hosts (id, name, protocol, ip, port, username, auth_method, password, private_key, passphrase) VALUES
		('h1', '预发布', 'SSH', '10.0.0.52', 22, 'root', 'PASSWORD', ?, NULL, NULL),
		('h2', '密钥机', 'SSH', '10.0.0.53', 2200, 'ops', 'KEY', NULL, ?, ?),
		('h3', '坏密码', 'SSH', '10.0.0.54', 22, 'root', 'PASSWORD', '$ENC$1$bad$bad$bad', NULL, NULL)`,
		pwEnc, keyFile, ppEnc); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	entries, err := parseIShellProDB(dbPath)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(entries) != 3 {
		t.Fatalf("应解析出 3 条，得到 %d: %+v", len(entries), entries)
	}
	if entries[0].Password != "p@ss-1" || entries[0].Note != "" {
		t.Fatalf("第一条密码未解出: %+v", entries[0])
	}
	if entries[1].KeyPath != keyFile || entries[1].KeyPass != "key-pass-2" || entries[1].Note != "" {
		t.Fatalf("第二条私钥/口令未解出: %+v", entries[1])
	}
	if entries[2].Password != "" || !strings.Contains(entries[2].Note, "无法读取") {
		t.Fatalf("坏密文应退回不带密码并给提示: %+v", entries[2])
	}
	for _, e := range entries {
		if strings.Contains(e.Note, "$ENC$") {
			t.Fatalf("提示里不应带出密文: %+v", e)
		}
	}

	// 模拟之前已经从 iShellPro 导入过（没有密码）的旧会话：重新扫描/导入时应只补全密码，
	// 保留原来的名称、分组和颜色，不重复建会话。
	old, err := app.store.Save(store.SessionInput{
		Kind: store.KindSSH, Name: "旧导入预发布", Group: "生产",
		Host: "10.0.0.52", Port: 22, User: "root", Auth: store.AuthPassword, Color: "#123456",
	})
	if err != nil {
		t.Fatalf("保存旧会话失败: %v", err)
	}

	res, err := app.ScanImports(ImportScanOptions{Paths: []string{dbPath}})
	if err != nil {
		t.Fatalf("扫描失败: %v", err)
	}
	if len(res.Candidates) != 3 {
		t.Fatalf("应有 3 条候选: %+v", res.Candidates)
	}
	for _, c := range res.Candidates {
		if c.Status != importStatusNew {
			t.Fatalf("候选应为可导入: %+v", c)
		}
		if strings.Contains(c.Note, "p@ss-1") || strings.Contains(c.Note, "key-pass-2") || strings.Contains(c.Note, "$ENC$") {
			t.Fatalf("候选/提示里不应出现明文或密文: %+v", c)
		}
	}
	candByName := map[string]ImportCandidate{}
	for _, c := range res.Candidates {
		candByName[c.Name] = c
	}
	if c := candByName["预发布"]; !strings.Contains(c.Note, "补全") {
		t.Fatalf("已有会话应提示补全凭据: %+v", c)
	}
	if c := candByName["密钥机"]; !strings.Contains(c.Note, "私钥") || c.Auth != store.AuthKey || c.KeyPath != keyFile {
		t.Fatalf("带私钥的新候选应有提示: %+v", c)
	}
	if c := candByName["坏密码"]; !strings.Contains(c.Note, "无法读取") {
		t.Fatalf("坏密文候选应保留失败提示: %+v", c)
	}
	out, err := app.ImportSessions(res.Candidates)
	if err != nil {
		t.Fatalf("导入失败: %v", err)
	}
	if out.Imported != 3 || len(out.Errors) != 0 {
		t.Fatalf("导入结果不对: %+v", out)
	}
	sessions := app.store.Sessions()
	if len(sessions) != 3 {
		t.Fatalf("补全凭据不应重复建会话，期望 3 条，实际 %d: %+v", len(sessions), sessions)
	}
	byName := map[string]store.SessionView{}
	for _, s := range sessions {
		byName[s.Name] = s
	}
	s1, ok := byName["旧导入预发布"]
	if !ok || s1.ID != old.ID || s1.Auth != store.AuthPassword || !s1.HasPassword || s1.Group != "生产" || s1.Color != "#123456" {
		t.Fatalf("旧会话应保留原信息并补全密码: %+v", s1)
	}
	if pw, err := app.store.Password(s1.ID); err != nil || pw != "p@ss-1" {
		t.Fatalf("预发布密码不对: %q %v", pw, err)
	}
	// 再导入同一批：密码已补齐，全部跳过
	out2, err := app.ImportSessions(res.Candidates)
	if err != nil || out2.Imported != 0 || out2.Skipped != 3 {
		t.Fatalf("凭据已补齐后再次导入应全部跳过: %+v %v", out2, err)
	}
	s2, ok := byName["密钥机"]
	if !ok || s2.Auth != store.AuthKey || s2.KeyPath != keyFile || !s2.HasKeyPass {
		t.Fatalf("密钥机应带私钥和口令导入: %+v", s2)
	}
	if pp, err := app.store.KeyPassphrase(s2.ID); err != nil || pp != "key-pass-2" {
		t.Fatalf("密钥机口令不对: %q %v", pp, err)
	}
	if s3, ok := byName["坏密码"]; !ok || s3.HasPassword || s3.Auth != store.AuthPassword {
		t.Fatalf("坏密码会话不应带密码: %+v", s3)
	}
}
