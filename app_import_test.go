package main

import (
	"database/sql"
	"encoding/binary"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"unicode/utf16"

	"emterm/internal/store"
)

func encodeUTF16LE(s string) []byte {
	u := utf16.Encode([]rune(s))
	out := make([]byte, 2+len(u)*2)
	out[0], out[1] = 0xFF, 0xFE
	for i, c := range u {
		binary.LittleEndian.PutUint16(out[2+i*2:], c)
	}
	return out
}

func TestParseXshellContent(t *testing.T) {
	text := strings.Join([]string{
		"[CONNECTION]",
		"Protocol=SSH",
		"Host=10.0.0.11",
		"Port=2222",
		"UserName=alice",
		"PublicKeyFile=C:\\Users\\demo\\.ssh\\id_ed25519",
		"",
		"[AUTHENTICATION]",
		"Password=ENC123456",
		"UseKeyAuth=1",
		"",
	}, "\r\n")
	entries := parseXshellContent("C:\\Sessions\\生产 Web.xsh", encodeUTF16LE(text))
	if len(entries) != 1 {
		t.Fatalf("想解析出 1 条，得到 %d 条", len(entries))
	}
	e := entries[0]
	if e.Name != "生产 Web" || e.Host != "10.0.0.11" || e.Port != 2222 || e.User != "alice" {
		t.Fatalf("解析结果不对: %+v", e)
	}
	if !strings.HasPrefix(strings.ToUpper(e.Proto), "SSH") {
		t.Fatalf("协议应为 SSH: %q", e.Proto)
	}
	if e.KeyPath != `C:\Users\demo\.ssh\id_ed25519` {
		t.Fatalf("公钥路径没解析出来: %q", e.KeyPath)
	}
	// 密码 ENC 不能出现在任何导入字段里
	if strings.Contains(e.Name+e.Host+e.User+e.Note, "ENC123456") {
		t.Fatalf("加密密码不应被带出: %+v", e)
	}

	telnet := parseXshellContent("old.xsh", []byte("[CONNECTION]\nProtocol=TELNET\nHost=10.0.0.12\nPort=23\n"))
	if len(telnet) != 1 || !strings.EqualFold(telnet[0].Proto, "TELNET") {
		t.Fatalf("TELNET 会话应保留协议标记为不支持: %+v", telnet)
	}
	if got := parseXshellContent("empty.xsh", []byte("[CONNECTION]\nProtocol=SSH\n")); len(got) != 0 {
		t.Fatalf("没有 Host 不应产生候选: %+v", got)
	}
	// 非 BOM 的 UTF-16LE 也能识别
	plain := encodeUTF16LE("[CONNECTION]\nHost=10.0.0.13\nPort=22\nUserName=root\n")[2:]
	if got := parseXshellContent("nobom.xsh", plain); len(got) != 1 || got[0].Host != "10.0.0.13" {
		t.Fatalf("无 BOM UTF-16LE 解析失败: %+v", got)
	}
}

func TestParseMobaIni(t *testing.T) {
	ini := strings.Join([]string{
		"[Bookmarks]",
		"SubRep=",
		"ImgNum=42",
		"生产 Web (root)=#109#0%10.0.0.21%22%root%%-1%-1%%%22%%0%0%0%%%-1%0%0%0%%1080%%0%0%1#MobaFont%10%0%0%-1%15%236,236,236%30,30,30%",
		"DB (dba)=#109#0%10.0.0.22%2222%dba%%-1",
		"旧 Telnet=#98#1%10.0.0.23%23%%",
		"",
		"[Bookmarks_1]",
		"SubRep=Ops/内网",
		"跳板=#109#0%10.0.0.24%2200%ops%%-1",
		"",
		"[Other]",
		"不是书签=#109#0%10.0.0.25%22%root%%-1",
	}, "\r\n")
	entries := parseMobaIni([]byte(ini))
	if len(entries) != 3 {
		t.Fatalf("想解析出 3 条 SSH 书签，得到 %d 条: %+v", len(entries), entries)
	}
	if entries[0].Name != "生产 Web (root)" || entries[0].Host != "10.0.0.21" || entries[0].Port != 22 || entries[0].User != "root" {
		t.Fatalf("第一条不对: %+v", entries[0])
	}
	if entries[1].Host != "10.0.0.22" || entries[1].Port != 2222 || entries[1].User != "dba" {
		t.Fatalf("第二条不对: %+v", entries[1])
	}
	if entries[2].Name != "跳板" || entries[2].Host != "10.0.0.24" || entries[2].Port != 2200 || entries[2].User != "ops" {
		t.Fatalf("第三条不对: %+v", entries[2])
	}
	// UTF-16LE 的导出文件同样能读
	if got := parseMobaIni(encodeUTF16LE(ini)); len(got) != 3 {
		t.Fatalf("UTF-16LE Moba 文件解析失败: %d", len(got))
	}
	// 没有节头的行（注册表值 / .mxtsessions 片段）
	loose := parseMobaLoose("A=#109#0%10.0.0.30%22%root%%-1\r\nB=#109#0%10.0.0.31%2022%ops%%-1\r\n")
	if len(loose) != 2 || loose[0].Host != "10.0.0.30" || loose[1].Port != 2022 {
		t.Fatalf("loose 解析不对: %+v", loose)
	}
}

func TestParseOpenSSHConfig(t *testing.T) {
	key := filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(key, []byte("dummy"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := strings.Join([]string{
		"# comment",
		"Host prod",
		"  HostName 10.0.0.41",
		"  Port 2200",
		"  User deploy",
		"  IdentityFile \"" + key + "\"",
		"",
		"Host alias-only",
		"  User root",
		"",
		"Host *.example.com !bad",
		"  User nobody",
		"",
		"Host *",
		"  ServerAliveInterval 30",
		"",
		"Match host foo",
		"  User matched",
		"",
	}, "\n")
	entries := parseOpenSSHConfig([]byte(cfg))
	if len(entries) != 2 {
		t.Fatalf("想解析出 2 条，得到 %d 条: %+v", len(entries), entries)
	}
	p := entries[0]
	if p.Name != "prod" || p.Host != "10.0.0.41" || p.Port != 2200 || p.User != "deploy" || p.KeyPath != key {
		t.Fatalf("prod 解析不对: %+v", p)
	}
	a := entries[1]
	if a.Name != "alias-only" || a.Host != "alias-only" || a.Port != 22 || a.User != "root" {
		t.Fatalf("alias-only 解析不对: %+v", a)
	}
}

func TestParseSecureCRTIni(t *testing.T) {
	key := filepath.Join(t.TempDir(), "ops.pem")
	if err := os.WriteFile(key, []byte("dummy"), 0o600); err != nil {
		t.Fatal(err)
	}
	ini := strings.Join([]string{
		`S:"Protocol Name"=SSH2`,
		`S:"Hostname"=10.0.0.51`,
		`S:"Username"=ops`,
		`D:"Port"=000008AE`,
		`S:"Identity Filename V2"=` + key,
		`S:"Password"=encrypted-blob`,
	}, "\r\n")
	entries := parseSecureCRTIni("C:\\Sessions\\核心库.ini", []byte(ini))
	if len(entries) != 1 {
		t.Fatalf("想解析出 1 条，得到 %d 条", len(entries))
	}
	e := entries[0]
	if e.Name != "核心库" || e.Host != "10.0.0.51" || e.Port != 2222 || e.User != "ops" || e.KeyPath != key {
		t.Fatalf("SecureCRT 解析不对: %+v", e)
	}
	if !looksLikeSecureCRTIni(ini) {
		t.Fatal("应识别为 SecureCRT 会话 ini")
	}
	if parseSecureCRTPort("22") != 22 || parseSecureCRTPort("") != 22 || parseSecureCRTPort("00000016") != 22 {
		t.Fatal("端口解析不对")
	}
	rdp := parseSecureCRTIni("rdp.ini", []byte("S:\"Protocol Name\"=RDP\nS:\"Hostname\"=10.0.0.52\n"))
	if len(rdp) != 1 || rdp[0].Proto != "RDP" {
		t.Fatalf("RDP 应保留协议标记: %+v", rdp)
	}
}

func writeIShellProFixture(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "ishellpro.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open fixture db: %v", err)
	}
	var mode string
	if err := db.QueryRow(`PRAGMA journal_mode=WAL`).Scan(&mode); err != nil {
		t.Fatalf("set WAL: %v", err)
	}
	_, err = db.Exec(`CREATE TABLE hosts (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		protocol TEXT NOT NULL DEFAULT 'SSH',
		ip TEXT NOT NULL DEFAULT '',
		port INTEGER NOT NULL DEFAULT 22,
		username TEXT NOT NULL DEFAULT '',
		auth_method TEXT NOT NULL DEFAULT 'PASSWORD',
		password TEXT,
		private_key TEXT,
		group_path TEXT DEFAULT '',
		credential_id TEXT,
		last_connect_timestamp INTEGER,
		updated_at INTEGER
	)`)
	if err != nil {
		t.Fatalf("create hosts: %v", err)
	}
	_, err = db.Exec(`INSERT INTO hosts (id, name, protocol, ip, port, username, auth_method, password, private_key, group_path) VALUES
		('h1', '玲琅预发布', 'SSH', '192.168.20.52', 22, 'root', 'PASSWORD', '$ENC$1$abc$def', NULL, '玲琅'),
		('h2', '证书机', 'SSH', '192.168.20.53', 2222, 'ops', 'KEY', NULL, '-----BEGIN OPENSSH PRIVATE KEY-----', ''),
		('h3', 'Windows 跳板', 'RDP', '192.168.20.54', 3389, 'administrator', 'PASSWORD', '$ENC$1$xyz', NULL, ''),
		('h4', '串口设备', 'SERIAL', '', 0, '', 'PASSWORD', NULL, NULL, '')`)
	if err != nil {
		t.Fatalf("insert hosts: %v", err)
	}
	// 故意不关闭连接，让数据留在 -wal 里，验证导入能从 WAL 读到最新会话
	t.Cleanup(func() { _ = db.Close() })
	return path
}

func dirSnapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	for _, e := range ents {
		if e.IsDir() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatalf("read %s: %v", e.Name(), err)
		}
		out[e.Name()] = string(b)
	}
	return out
}

func TestParseIShellProDBReadonly(t *testing.T) {
	dir := t.TempDir()
	dbPath := writeIShellProFixture(t, dir)
	before := dirSnapshot(t, dir)
	if len(before["ishellpro.db-wal"]) == 0 {
		t.Fatalf("fixture 应该有 WAL 数据，实际文件: %v", keysOf(before))
	}

	entries, err := parseIShellProDB(dbPath)
	if err != nil {
		t.Fatalf("解析 iShellPro 数据库失败: %v", err)
	}
	if len(entries) != 3 {
		t.Fatalf("想解析出 3 条（空主机的串口跳过），得到 %d 条: %+v", len(entries), entries)
	}
	if entries[0].Name != "玲琅预发布" || entries[0].Host != "192.168.20.52" || entries[0].Port != 22 || entries[0].User != "root" || entries[0].Proto != "SSH" {
		t.Fatalf("第一条不对: %+v", entries[0])
	}
	if entries[1].Host != "192.168.20.53" || entries[1].Port != 2222 || entries[1].User != "ops" || entries[1].Proto != "SSH" {
		t.Fatalf("第二条不对: %+v", entries[1])
	}
	if entries[1].Note == "" || !strings.Contains(entries[1].Note, "密钥") {
		t.Fatalf("KEY 认证应有提示: %+v", entries[1])
	}
	if entries[2].Proto != "RDP" {
		t.Fatalf("第三条协议应为 RDP: %+v", entries[2])
	}
	if strings.Contains(entries[0].Note+entries[1].Note, "$ENC$") {
		t.Fatalf("加密密码不应被带出: %+v", entries)
	}

	// 只读：源目录文件内容和文件清单都不应变化
	after := dirSnapshot(t, dir)
	if len(before) != len(after) {
		t.Fatalf("源目录文件数变化: before=%v after=%v", keysOf(before), keysOf(after))
	}
	for k, v := range before {
		if after[k] != v {
			t.Fatalf("源文件被修改了: %s", k)
		}
	}

	// 不是 iShellPro 数据库时应给出明确错误，而不是当成空结果
	other := filepath.Join(t.TempDir(), "other.db")
	odb, err := sql.Open("sqlite", other)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := odb.Exec(`CREATE TABLE x (a INTEGER)`); err != nil {
		t.Fatal(err)
	}
	_ = odb.Close()
	if _, err := parseIShellProDB(other); err == nil {
		t.Fatal("无关的 sqlite 数据库应报错")
	}
}

func keysOf(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func newImportTestApp(t *testing.T) *App {
	t.Helper()
	t.Setenv("APPDATA", t.TempDir())
	st, err := store.Open()
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	return &App{store: st}
}

func TestScanImportsPathDedupeAndImport(t *testing.T) {
	app := newImportTestApp(t)
	// EmTerm 已有的会话：与 Xshell 里的 prod 相同（同一 user@host:port）
	existing, err := app.store.Save(store.SessionInput{
		Kind: store.KindSSH, Name: "已有生产", Host: "10.0.0.11", Port: 2222, User: "alice",
	})
	if err != nil {
		t.Fatalf("save existing: %v", err)
	}

	root := t.TempDir()
	xshellDir := filepath.Join(root, "NetSarang Computer", "8", "Xshell", "Sessions")
	if err := os.MkdirAll(xshellDir, 0o755); err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(root, "newkey")
	if err := os.WriteFile(key, []byte("key"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(xshellDir, "prod.xsh"), encodeUTF16LE("[CONNECTION]\r\nProtocol=SSH\r\nHost=10.0.0.11\r\nPort=2222\r\nUserName=alice\r\nPassword=ENCxxx\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(xshellDir, "db.xsh"), []byte("[CONNECTION]\r\nProtocol=SSH\r\nHost=10.0.0.22\r\nPort=5432\r\nUserName=dba\r\nPublicKeyFile="+key+"\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(xshellDir, "telnet.xsh"), []byte("[CONNECTION]\r\nProtocol=TELNET\r\nHost=10.0.0.23\r\nPort=23\r\nUserName=root\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// MobaXterm：有一条与 Xshell db 重复（同一 user@host:port，不同来源），一条新的
	moba := "[Bookmarks]\r\nSubRep=\r\n" +
		"DB 重复项 (dba)=#109#0%10.0.0.22%5432%dba%%-1\r\n" +
		"日志机 (root)=#109#0%10.0.0.31%22%root%%-1\r\n" +
		"[Bookmarks_1]\r\nSubRep=Prod\r\n" +
		"旧设备=#98#1%10.0.0.32%23%%\r\n"
	if err := os.WriteFile(filepath.Join(root, "MobaXterm.ini"), encodeUTF16LE(moba), 0o600); err != nil {
		t.Fatal(err)
	}

	// OpenSSH config：一条新会话 + 一条与 Moba 日志机重复
	sshDir := filepath.Join(root, ".ssh")
	if err := os.MkdirAll(sshDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := "Host logs\n  HostName 10.0.0.31\n  User root\n\nHost jump\n  HostName 10.0.0.41\n  Port 2200\n  User ops\n"
	if err := os.WriteFile(filepath.Join(sshDir, "config"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}

	// SecureCRT
	scDir := filepath.Join(root, "VanDyke", "Config", "Sessions")
	if err := os.MkdirAll(scDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scDir, "核心库.ini"), []byte("S:\"Protocol Name\"=SSH2\nS:\"Hostname\"=10.0.0.51\nS:\"Username\"=ops\nD:\"Port\"=00000016\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// iShellPro（模拟 %APPDATA%\cc.ishell.pro，但这里通过手动路径扫描）
	ishellDir := filepath.Join(root, "cc.ishell.pro")
	if err := os.MkdirAll(ishellDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeIShellProFixture(t, ishellDir)

	before := map[string]string{}
	_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			b, _ := os.ReadFile(p)
			before[p] = string(b)
		}
		return nil
	})

	res, err := app.ScanImports(ImportScanOptions{Auto: false, Paths: []string{root}})
	if err != nil {
		t.Fatalf("扫描目录失败: %v", err)
	}
	if len(res.Warnings) != 0 {
		t.Fatalf("不应有警告: %v", res.Warnings)
	}
	if len(res.Scanned) < 5 {
		t.Fatalf("应扫描到 5 个来源，得到: %v", res.Scanned)
	}
	if len(res.Candidates) != 11 {
		for i, c := range res.Candidates {
			t.Logf("%d: %s/%s %s@%s:%d status=%s note=%s", i, c.Source, c.Name, c.User, c.Host, c.Port, c.Status, c.Note)
		}
		t.Fatalf("期望 11 条候选，得到 %d 条", len(res.Candidates))
	}

	byName := map[string]ImportCandidate{}
	for _, c := range res.Candidates {
		byName[c.Source+"/"+c.Name] = c
	}
	find := func(source, name string) ImportCandidate {
		t.Helper()
		for _, c := range res.Candidates {
			if c.Source == source && c.Name == name {
				return c
			}
		}
		t.Fatalf("没找到候选 %s/%s", source, name)
		return ImportCandidate{}
	}

	if c := find(importSourceXshell, "prod"); c.Status != importStatusExists || c.Name != "prod" || c.Port != 2222 || c.User != "alice" {
		t.Fatalf("已有会话应标为 exists: %+v", c)
	}
	// Xshell db 是本次第一条 db 主机 → new；Moba 的同主机项 → duplicate
	if c := find(importSourceXshell, "db"); c.Status != importStatusNew || c.Auth != store.AuthKey || c.KeyPath != key {
		t.Fatalf("Xshell db 应为 new 且沿用存在的私钥: %+v", c)
	}
	if c := find(importSourceMoba, "DB 重复项 (dba)"); c.Status != importStatusDuplicate {
		t.Fatalf("Moba 重复项应标为 duplicate: %+v", c)
	}
	if c := find(importSourceMoba, "日志机 (root)"); c.Status != importStatusNew {
		t.Fatalf("Moba 日志机应为 new: %+v", c)
	}
	if c := find(importSourceOpenSSH, "logs"); c.Status != importStatusDuplicate {
		t.Fatalf("OpenSSH logs 与 Moba 日志机重复，应标为 duplicate: %+v", c)
	}
	if c := find(importSourceOpenSSH, "jump"); c.Status != importStatusNew || c.Port != 2200 || c.User != "ops" {
		t.Fatalf("OpenSSH jump 应为 new: %+v", c)
	}
	if c := find(importSourceSecureCRT, "核心库"); c.Status != importStatusNew || c.Port != 22 || c.User != "ops" {
		t.Fatalf("SecureCRT 核心库解析不对: %+v", c)
	}
	if c := find(importSourceXshell, "telnet"); c.Status != importStatusUnsupported || c.Note == "" {
		t.Fatalf("TELNET 应标为 unsupported: %+v", c)
	}
	// iShellPro
	if c := find(importSourceIShellPro, "玲琅预发布"); c.Status != importStatusNew || c.Host != "192.168.20.52" || c.Port != 22 || c.User != "root" {
		t.Fatalf("iShellPro 玲琅预发布不对: %+v", c)
	}
	if c := find(importSourceIShellPro, "证书机"); c.Status != importStatusNew || c.Port != 2222 || !strings.Contains(c.Note, "密钥") {
		t.Fatalf("iShellPro 证书机不对: %+v", c)
	}
	if c := find(importSourceIShellPro, "Windows 跳板"); c.Status != importStatusUnsupported {
		t.Fatalf("iShellPro RDP 应标为 unsupported: %+v", c)
	}

	// 扫描期间所有源文件（含 WAL）都不应变化
	after := map[string]string{}
	_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			b, _ := os.ReadFile(p)
			after[p] = string(b)
		}
		return nil
	})
	if len(before) != len(after) {
		t.Fatalf("源目录文件数变化: before=%d after=%d", len(before), len(after))
	}
	for p, v := range before {
		if after[p] != v {
			t.Fatalf("源文件在扫描后发生了变化: %s", p)
		}
	}

	// 模拟前端：只提交 status=new 的候选
	selected := make([]ImportCandidate, 0, len(res.Candidates))
	for _, c := range res.Candidates {
		if c.Status == importStatusNew {
			selected = append(selected, c)
		}
	}
	if len(selected) != 6 {
		t.Fatalf("应有 6 条可导入，得到 %d: %+v", len(selected), selected)
	}
	out, err := app.ImportSessions(selected)
	if err != nil {
		t.Fatalf("导入失败: %v", err)
	}
	if out.Imported != 6 || out.Skipped != 0 || len(out.Errors) != 0 {
		t.Fatalf("导入结果不对: %+v", out)
	}
	sessions := app.store.Sessions()
	if len(sessions) != 1+6 {
		t.Fatalf("会话总数应为 7，实际 %d", len(sessions))
	}
	importedNames := map[string]store.SessionView{}
	for _, s := range sessions {
		if s.ID == existing.ID {
			continue
		}
		if s.Group != "" {
			t.Errorf("导入的会话应放到未分组，实际分组=%q (%s)", s.Group, s.Name)
		}
		if s.HasPassword || s.HasKeyPass {
			t.Errorf("不应带入源客户端的密码/口令: %s", s.Name)
		}
		if s.Color == "" {
			t.Errorf("应自动分配颜色: %s", s.Name)
		}
		importedNames[s.Name] = s
	}
	dbs, ok := importedNames["db"]
	if !ok || dbs.Host != "10.0.0.22" || dbs.Port != 5432 || dbs.User != "dba" || dbs.Auth != store.AuthKey || dbs.KeyPath != key {
		t.Fatalf("db 会话不对: %+v", dbs)
	}
	if _, ok := importedNames["jump"]; !ok {
		t.Fatalf("缺 jump 会话: %v", importedNames)
	}
	if _, ok := importedNames["证书机"]; !ok {
		t.Fatalf("缺 iShellPro 证书机会话: %v", importedNames)
	}

	// 再导入同一批：全部被去重跳过
	out2, err := app.ImportSessions(selected)
	if err != nil {
		t.Fatalf("重复导入失败: %v", err)
	}
	if out2.Imported != 0 || out2.Skipped != 6 {
		t.Fatalf("重复导入应全部跳过: %+v", out2)
	}

	// 再次扫描：这回这 5 条都应是 exists
	res2, err := app.ScanImports(ImportScanOptions{Auto: false, Paths: []string{root}})
	if err != nil {
		t.Fatalf("二次扫描失败: %v", err)
	}
	for _, c := range res2.Candidates {
		if c.Status == importStatusNew {
			t.Fatalf("再次扫描不应还有可导入项: %+v", c)
		}
	}

	// 非法输入：批量里混入无效主机只影响那一条
	out3, err := app.ImportSessions([]ImportCandidate{
		{Name: "坏主机", Host: "bad host", Port: 22, User: "root"},
		{Name: "正常", Host: "10.9.9.9", Port: 22, User: "root"},
	})
	if err != nil {
		t.Fatalf("批量导入失败: %v", err)
	}
	if out3.Imported != 1 || len(out3.Errors) != 1 {
		t.Fatalf("非法主机应单独报错: %+v", out3)
	}
}

func TestScanImportPathErrorsAndEmptyDir(t *testing.T) {
	col := &importCollector{}
	if err := scanImportPathInto(col, ""); err == nil {
		t.Fatal("空路径应报错")
	}
	if err := scanImportPathInto(col, filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("不存在的路径应报错")
	}
	random := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(random, []byte("hello world"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := scanImportPathInto(col, random); err == nil {
		t.Fatal("无法识别的文件应报错")
	}

	empty := t.TempDir()
	col2 := &importCollector{}
	if err := scanImportPathInto(col2, empty); err != nil {
		t.Fatalf("空目录不应报错: %v", err)
	}
	if len(col2.raw) != 0 || len(col2.warnings) != 1 {
		t.Fatalf("空目录应有检查提示: raw=%d warnings=%v", len(col2.raw), col2.warnings)
	}
}

func TestScanImportsManualFileAutoFalse(t *testing.T) {
	app := newImportTestApp(t)
	dir := t.TempDir()
	// 手动指定 .mxtsessions 单个文件
	path := filepath.Join(dir, "MobaXterm Sessions.mxtsessions")
	if err := os.WriteFile(path, []byte("[Bookmarks]\r\nSubRep=\r\n直接连=#109#0%10.0.0.61%22%root%%-1\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := app.ScanImports(ImportScanOptions{Auto: false, Paths: []string{path}})
	if err != nil {
		t.Fatalf("扫描 .mxtsessions 失败: %v", err)
	}
	if len(res.Candidates) != 1 || res.Candidates[0].Status != importStatusNew || res.Candidates[0].Host != "10.0.0.61" {
		t.Fatalf("mxtsessions 解析不对: %+v", res.Candidates)
	}
	// 同一路径重复指定不应产生重复候选
	res, err = app.ScanImports(ImportScanOptions{Auto: false, Paths: []string{path, path}})
	if err != nil {
		t.Fatalf("重复路径扫描失败: %v", err)
	}
	if len(res.Candidates) != 1 {
		t.Fatalf("同一文件扫描两次应只出现一次: %+v", res.Candidates)
	}
	// 不存在的手动路径返回 error，前端能提示
	if _, err := app.ScanImports(ImportScanOptions{Auto: false, Paths: []string{filepath.Join(dir, "nope.xsh")}}); err == nil {
		t.Fatal("手动指定的不存在路径应返回错误")
	}
	// 空选项：不扫描、无候选
	empty, err := app.ScanImports(ImportScanOptions{})
	if err != nil || len(empty.Candidates) != 0 {
		t.Fatalf("空扫描选项应返回空结果: %+v %v", empty, err)
	}
	// 默认导入未分组且密码为空
	res2, err := app.ImportSessions(res.Candidates)
	if err != nil || res2.Imported != 1 {
		t.Fatalf("导入失败: %+v %v", res2, err)
	}
	got := app.store.Sessions()
	if len(got) != 1 || got[0].Group != "" || got[0].HasPassword || got[0].HasKeyPass {
		t.Fatalf("导入后的会话不对: %+v", got)
	}
}

func TestSanitizeImportName(t *testing.T) {
	if got := sanitizeImportName("  \n坏\x00名字\t ", "10.0.0.1"); got != "坏名字" {
		t.Fatalf("名字清理不对: %q", got)
	}
	if got := sanitizeImportName("", "10.0.0.2"); got != "10.0.0.2" {
		t.Fatalf("空名字应回退主机: %q", got)
	}
	if got := sanitizeImportName("", ""); got != "未命名会话" {
		t.Fatalf("都为空应有兜底名: %q", got)
	}
	long := strings.Repeat("长", 100)
	if got := sanitizeImportName(long, "h"); len([]rune(got)) != 80 {
		t.Fatalf("超长名字应截断到 80 字: %d", len([]rune(got)))
	}
}
