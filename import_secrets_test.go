package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/blowfish"

	"emterm/internal/store"
)

/* ---------------- 测试用加密辅助 ---------------- */

func xshellTestKey(version string) []byte {
	if version == "5.0" {
		k := md5.Sum([]byte("!X@s#h$e%l^l&"))
		return k[:]
	}
	users, sids := currentWindowsUserCandidates()
	user, sid := "", ""
	if len(users) > 0 {
		user = users[0]
	}
	if len(sids) > 0 {
		sid = sids[0]
	}
	var src string
	switch version {
	case "5.1", "5.2":
		src = sid
	case "7.1":
		src = reverseString(sid) + user
	default:
		src = user + sid
	}
	sum := sha256.Sum256([]byte(src))
	return sum[:]
}

func testXshellEncrypt(version, pt string) string {
	ct, err := rc4XOR(xshellTestKey(version), []byte(pt))
	if err != nil {
		panic(err)
	}
	sum := sha256.Sum256([]byte(pt))
	ct = append(ct, sum[:]...)
	return base64.StdEncoding.EncodeToString(ct)
}

func testMobaCFB8Encrypt(block cipher.Block, iv, pt []byte) []byte {
	reg := make([]byte, aes.BlockSize)
	copy(reg, iv)
	ks := make([]byte, aes.BlockSize)
	out := make([]byte, len(pt))
	for i, p := range pt {
		block.Encrypt(ks, reg)
		out[i] = p ^ ks[0]
		copy(reg, reg[1:])
		reg[aes.BlockSize-1] = out[i]
	}
	return out
}

func testSecureCRTV1Encrypt(t *testing.T, plain string) string {
	t.Helper()
	var p []byte
	for _, r := range plain {
		p = binary.LittleEndian.AppendUint16(p, uint16(r))
	}
	p = append(p, 0, 0)
	padLen := 8 - len(p)%8
	p = append(p, make([]byte, padLen)...)

	b1, err := blowfish.NewCipher(secureCRTV1Key1)
	if err != nil {
		t.Fatal(err)
	}
	b2, err := blowfish.NewCipher(secureCRTV1Key2)
	if err != nil {
		t.Fatal(err)
	}
	iv := make([]byte, 8)
	inner := make([]byte, len(p))
	cipher.NewCBCEncrypter(b2, iv).CryptBlocks(inner, p)
	body := append(make([]byte, 4), inner...)
	body = append(body, make([]byte, 4)...)
	outer := make([]byte, len(body))
	cipher.NewCBCEncrypter(b1, iv).CryptBlocks(outer, body)
	return hex.EncodeToString(outer)
}

func testSecureCRTV2Encrypt(t *testing.T, plain, passphrase, prefix string) string {
	t.Helper()
	var lvc []byte
	lvc = binary.LittleEndian.AppendUint32(lvc, uint32(len(plain)))
	lvc = append(lvc, []byte(plain)...)
	sum := sha256.Sum256([]byte(plain))
	lvc = append(lvc, sum[:]...)
	padLen := aes.BlockSize - len(lvc)%aes.BlockSize
	if padLen < aes.BlockSize/2 {
		padLen += aes.BlockSize
	}
	lvc = append(lvc, make([]byte, padLen)...)

	var key, iv []byte
	var out []byte
	switch prefix {
	case "02":
		k := sha256.Sum256([]byte(passphrase))
		key, iv = k[:], make([]byte, aes.BlockSize)
	case "03":
		salt := []byte("0123456789abcdef")
		kdf, err := secureCRTBcryptPBKDF2([]byte(passphrase), salt, secureCRTV2Rounds, secureCRTV2PBKDFKeyLen)
		if err != nil {
			t.Fatal(err)
		}
		key, iv = kdf[:32], kdf[32:]
		out = append(out, salt...)
	default:
		t.Fatalf("未知前缀 %q", prefix)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	ct := make([]byte, len(lvc))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(ct, lvc)
	out = append(out, ct...)
	return hex.EncodeToString(out)
}

func writeImportTestFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

/* ---------------- SecureCRT ---------------- */

func TestSecureCRTOfficialVectors(t *testing.T) {
	// README 里的旧版（< 7.3.3）样例，ini 中写成 S:"Password"=u<hex>
	if got, err := decryptSecureCRTPassword("uc71bd1c86f3b804e42432f53247c50d9287f410c7e59166969acab69daa6eaadbe15c0c54c0e076e945a6d82f9e13df2", ""); err != nil || got != "DoubleLabyrinth" {
		t.Fatalf("V1 官方向量失败: %q err=%v", got, err)
	}
	// README 里的 Password V2 03: 样例（未设置配置口令，即空口令）
	if got, err := decryptSecureCRTPassword("", "03:7f59810d05b03f8e49b96e091dad49cb474c2e8435a5dbe53fc5d1e7aa228a8df8938cb01a7dd0c72cc361595ef5c2b675d8b2a64663776b95b065fec9b0fc36f168ffe3ae6fdedc3e1897389609536f"); err != nil || got != "Hypersine" {
		t.Fatalf("V2 03: 官方向量失败: %q err=%v", got, err)
	}
	if _, err := decryptSecureCRTV2("03:7f59810d05b03f8e49b96e091dad49cb474c2e8435a5dbe53fc5d1e7aa228a8df8938cb01a7dd0c72cc361595ef5c2b675d8b2a64663776b95b065fec9b0fc36f168ffe3ae6fdedc3e1897389609536f", "wrong-passphrase"); err == nil {
		t.Fatal("错误配置口令应解密失败")
	}
}

func TestSecureCRTRoundTripAndParse(t *testing.T) {
	plain := "p@ssw0rd-中文"
	v1 := testSecureCRTV1Encrypt(t, plain)
	if got, err := decryptSecureCRTV1("u" + v1); err != nil || got != plain {
		t.Fatalf("V1 往返失败: %q err=%v", got, err)
	}
	if got, err := decryptSecureCRTV1(v1); err != nil || got != plain {
		t.Fatalf("V1 无 u 前缀往返失败: %q err=%v", got, err)
	}
	if got, err := decryptSecureCRTV1(testSecureCRTV1Encrypt(t, "")); err != nil || got != "" {
		t.Fatalf("V1 空密码往返失败: %q err=%v", got, err)
	}

	v2 := testSecureCRTV2Encrypt(t, plain, "", "02")
	if got, err := decryptSecureCRTPassword("", "02:"+v2); err != nil || got != plain {
		t.Fatalf("V2 02: 往返失败: %q err=%v", got, err)
	}
	v3 := testSecureCRTV2Encrypt(t, plain, "config-pass", "03")
	if got, err := decryptSecureCRTV2("03:"+v3, "config-pass"); err != nil || got != plain {
		t.Fatalf("V2 03: 带口令往返失败: %q err=%v", got, err)
	}
	if _, err := decryptSecureCRTV2("03:"+v3, ""); err == nil {
		t.Fatal("03: 空口令解带口令的密文应失败")
	}

	v3Empty := testSecureCRTV2Encrypt(t, plain, "", "03")
	ini := "S:\"Protocol Name\"=SSH2\nS:\"Hostname\"=10.0.0.51\nS:\"Username\"=ops\nD:\"Port\"=00000016\n" +
		"S:\"Password\"=" + "u" + v1 + "\nS:\"Password V2\"=03:" + v3Empty + "\n"
	entries := parseSecureCRTIni("C:\\Sessions\\核心库.ini", []byte(ini))
	if len(entries) != 1 {
		t.Fatalf("应解析出 1 条，得到 %d", len(entries))
	}
	if entries[0].Password != plain || entries[0].Note != "" {
		t.Fatalf("SecureCRT 密码未解密带入: %+v", entries[0])
	}
	bad := parseSecureCRTIni("bad.ini", []byte("S:\"Protocol Name\"=SSH2\nS:\"Hostname\"=10.0.0.53\nS:\"Password V2\"=03:deadbeef\n"))
	if len(bad) != 1 || bad[0].Password != "" || !strings.Contains(bad[0].Note, "无法读取") {
		t.Fatalf("坏的 Password V2 应只给提示不带密码: %+v", bad)
	}
}

/* ---------------- MobaXterm ---------------- */

func TestMobaObfuscationOfficialVectors(t *testing.T) {
	cred := "bSj4VWbHezNH3tTY9Nil2RzJX57p7/S6KqMw8VsiT/WH+I8p03pqnInAu"
	var got string
	for _, four := range []bool{true, false} {
		if pt := mobaObfDecrypt(cred, mobaObfKeySessionP("165821882556840", four)); len(pt) > 0 && secretTextScore(pt) > 0 {
			got = string(pt)
			break
		}
	}
	if got != "HyperSine" {
		t.Fatalf("SessionP 官方样例解密不对: %q", got)
	}

	ct := "F0+wuBvbe9qPW6ypiOeYHTHhKdShRc/nXaM1Ky1jeTfw46TzQoSesX9buGm0WW36yP4lhH70ZCHZpEo4wLJhIl1"
	key := mobaObfKeyHostUser("DoubleSine", "ShadowSurface", "root", "45.32.110.171")
	if pt := mobaObfDecrypt(ct, key); string(pt) != "Lw3+cZ2s.w@U@f]U" {
		t.Fatalf("主机用户混淆官方样例解密不对: %q", pt)
	}

	// 未设主密码时，parseMobaIniWithSecrets 应把 [Passwords] 匹配到书签并带入密码。
	ini := strings.Join([]string{
		"[Misc]",
		"SessionP=165821882556840",
		"[Bookmarks]",
		"生产=#109#0%45.32.110.171%22%root%%-1",
		"[Passwords]",
		"ssh22:root@45.32.110.171=" + cred,
	}, "\n")
	entries := parseMobaIniWithSecrets([]byte(ini))
	if len(entries) != 1 || entries[0].Password != "HyperSine" || entries[0].Note != "" {
		t.Fatalf("Moba ini 密码未带入: %+v", entries)
	}
	// 键里只有 user@host（没有协议前缀）也能匹配
	if stored, ok := mobaLookupStoredPassword(map[string]string{"mobauser@mobaserver": "abc"}, "mobauser", "MOBASERVER"); !ok || stored != "abc" {
		t.Fatalf("user@host 匹配失败: %q %v", stored, ok)
	}
	if stored, ok := mobaLookupStoredPassword(map[string]string{"ssh22:root@h": "abc"}, "", "h"); !ok || stored != "abc" {
		t.Fatalf("空用户名应按 root 匹配: %q %v", stored, ok)
	}
	if _, ok := mobaLookupStoredPassword(map[string]string{"ssh22:root@h": "abc"}, "alice", "h"); ok {
		t.Fatal("不同用户不应匹配")
	}
}

func TestMobaMasterPasswordAES(t *testing.T) {
	key := mobaAESKeyFromPassword("MasterPass123")
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}

	// 旧格式：IV = AES-ECB(key, 0)，AES-256-CFB8，base64。
	ivOld := make([]byte, aes.BlockSize)
	block.Encrypt(ivOld, make([]byte, aes.BlockSize))
	plain := "s3cret-pass"
	oldStored := base64.StdEncoding.EncodeToString(testMobaCFB8Encrypt(block, ivOld, []byte(plain)))
	ctx := &mobaSecretContext{masterBlobs: []string{"dummy"}, masterKey: key, masterTried: true}
	if got, ok := mobaDecryptStored(ctx, oldStored, "root", "example.com"); !ok || got != plain {
		t.Fatalf("AES 旧格式解密失败: %q %v", got, ok)
	}

	// v25+ "_@" 格式：_@ + 16 字符 ASCII IV + 自定义 base64（@→+、_→/）。
	ivNew := []byte("ABCDEFGHIJKLMNOP")
	ctNew := testMobaCFB8Encrypt(block, ivNew, []byte(plain))
	custom := strings.NewReplacer("+", "@", "/", "_").Replace(base64.StdEncoding.EncodeToString(ctNew))
	stored := "_@" + string(ivNew) + custom
	if got, ok := mobaDecryptStored(ctx, stored, "root", "example.com"); !ok || got != plain {
		t.Fatalf("AES _@ 新格式解密失败: %q %v", got, ok)
	}

	// 主密码模式下，错误 key 不应偷偷走混淆回退。
	wrong := sha512.Sum512([]byte("wrong"))
	bad := &mobaSecretContext{sessionP: "165821882556840", masterBlobs: []string{"dummy"}, masterKey: wrong[:32], masterTried: true}
	cred := "bSj4VWbHezNH3tTY9Nil2RzJX57p7/S6KqMw8VsiT/WH+I8p03pqnInAu"
	if got, ok := mobaDecryptStored(bad, cred, "root", "example.com"); ok {
		t.Fatalf("主密码错误时不应输出结果: %q", got)
	}
}

/* ---------------- Xshell ---------------- */

func TestXshellDecryptVersions(t *testing.T) {
	plain := "This is a test"
	// < 5.1：固定 RC4 key，无校验和。
	{
		ct, err := rc4XOR(xshellLegacyKey[:], []byte(plain))
		if err != nil {
			t.Fatal(err)
		}
		enc := base64.StdEncoding.EncodeToString(ct)
		if got, err := decryptXshellPassword(enc, "5.0"); err != nil || got != plain {
			t.Fatalf("Xshell 5.0 解密失败: %q err=%v", got, err)
		}
		if got, err := decryptXshellPassword(enc, ""); err != nil || got != plain {
			t.Fatalf("Xshell 无版本号兼容解密失败: %q err=%v", got, err)
		}
	}
	users, sids := currentWindowsUserCandidates()
	if len(users) == 0 || len(sids) == 0 {
		t.Skip("当前 Windows 账户信息不足，跳过 Xshell 5.1+ 向量")
	}
	for _, ver := range []string{"5.1", "5.2", "5.3", "6.0", "7.0", "7.1"} {
		enc := testXshellEncrypt(ver, plain)
		got, err := decryptXshellPassword(enc, ver)
		if err != nil || got != plain {
			t.Fatalf("Xshell %s 解密失败: %q err=%v", ver, got, err)
		}
		if got, err := decryptXshellPassword("  "+enc+"\n", ver); err != nil || got != plain {
			t.Fatalf("Xshell %s 带空白密文解密失败: %q err=%v", ver, got, err)
		}
	}
	// 密文被篡改不应解密成功
	raw, _ := base64.StdEncoding.DecodeString(testXshellEncrypt("7.1", plain))
	raw[0] ^= 0xff
	if _, err := decryptXshellPassword(base64.StdEncoding.EncodeToString(raw), "7.1"); err == nil {
		t.Fatal("篡改的密文不应解密成功")
	}
	if _, err := decryptXshellPassword("not-base64!!!", "7.1"); err == nil {
		t.Fatal("非法 base64 应报错")
	}

	// parseXshellContent 带版本时自动带入密码
	enc53 := testXshellEncrypt("5.3", plain)
	xsh := "[CONNECTION]\r\nProtocol=SSH\r\nHost=10.0.0.11\r\nPort=22\r\nUserName=alice\r\n" +
		"[AUTHENTICATION]\r\nPassword=" + enc53 + "\r\n[SessionInfo]\r\nVersion=5.3\r\n"
	entries := parseXshellContent("C:\\Sessions\\生产.xsh", encodeUTF16LE(xsh))
	if len(entries) != 1 || entries[0].Password != plain || entries[0].Note != "" {
		t.Fatalf("Xshell 密码未解密带入: %+v", entries)
	}
	// 不支持的密文只给提示，不带出密文
	bad := parseXshellContent("bad.xsh", []byte("[CONNECTION]\nProtocol=SSH\nHost=10.0.0.12\nPassword=AAAA\n[SessionInfo]\nVersion=7.1\n"))
	if len(bad) != 1 || bad[0].Password != "" || !strings.Contains(bad[0].Note, "无法读取") || strings.Contains(bad[0].Note, "AAAA") {
		t.Fatalf("坏的 Xshell 密码应只给提示: %+v", bad)
	}
}

/* ---------------- 端到端导入 ---------------- */

func TestImportSecretsEndToEnd(t *testing.T) {
	app := newImportTestApp(t)
	root := t.TempDir()

	// Xshell 5.0（固定 key）会话，带真实密文
	xsDir := filepath.Join(root, "Xshell", "Sessions")
	xsPlain := "xshell-pass-1"
	{
		ct, err := rc4XOR(xshellLegacyKey[:], []byte(xsPlain))
		if err != nil {
			t.Fatal(err)
		}
		enc := base64.StdEncoding.EncodeToString(ct)
		xsh := "[CONNECTION]\r\nProtocol=SSH\r\nHost=10.1.1.1\r\nPort=22\r\nUserName=root\r\n" +
			"[AUTHENTICATION]\r\nPassword=" + enc + "\r\n[SessionInfo]\r\nVersion=5.0\r\n"
		writeImportTestFile(t, filepath.Join(xsDir, "xs.xsh"), encodeUTF16LE(xsh))
	}

	// MobaXterm.ini：SessionP 混淆密码
	mobaPlain := "HyperSine"
	{
		ini := strings.Join([]string{
			"[Misc]",
			"SessionP=165821882556840",
			"[Bookmarks]",
			"Moba机=#109#0%10.2.2.2%22%root%%-1",
			"[Passwords]",
			"ssh22:root@10.2.2.2=bSj4VWbHezNH3tTY9Nil2RzJX57p7/S6KqMw8VsiT/WH+I8p03pqnInAu",
		}, "\r\n")
		writeImportTestFile(t, filepath.Join(root, "MobaXterm.ini"), encodeUTF16LE(ini))
	}

	// SecureCRT 03: 密文（空配置口令）
	scPlain := "sc-pass-3"
	{
		hexBody := testSecureCRTV2Encrypt(t, scPlain, "", "03")
		ini := "S:\"Protocol Name\"=SSH2\r\nS:\"Hostname\"=10.3.3.3\r\nS:\"Username\"=ops\r\nD:\"Port\"=00000016\r\n" +
			"S:\"Password V2\"=03:" + hexBody + "\r\n"
		writeImportTestFile(t, filepath.Join(root, "VanDyke", "Config", "Sessions", "sc.ini"), []byte(ini))
	}

	res, err := app.ScanImports(ImportScanOptions{Auto: false, Paths: []string{root}})
	if err != nil {
		t.Fatalf("扫描失败: %v", err)
	}
	newOnes := make([]ImportCandidate, 0, len(res.Candidates))
	for _, c := range res.Candidates {
		if c.Status == importStatusNew {
			newOnes = append(newOnes, c)
		}
		if c.Source == importSourceXshell || c.Source == importSourceMoba || c.Source == importSourceSecureCRT {
			if c.Note != "" {
				t.Logf("candidate %s/%s note=%s", c.Source, c.Name, c.Note)
			}
		}
	}
	if len(newOnes) != 3 {
		for _, c := range res.Candidates {
			t.Logf("candidate: %+v", c)
		}
		t.Fatalf("应有 3 条可导入，得到 %d", len(newOnes))
	}
	out, err := app.ImportSessions(newOnes)
	if err != nil || out.Imported != 3 || len(out.Errors) != 0 {
		t.Fatalf("导入失败: %+v %v", out, err)
	}
	want := map[string]string{"xs": xsPlain, "Moba机": mobaPlain, "sc": scPlain}
	for _, s := range app.store.Sessions() {
		plain, ok := want[s.Name]
		if !ok {
			t.Fatalf("出现意外会话: %+v", s)
		}
		if !s.HasPassword {
			t.Fatalf("会话 %s 应带入密码: %+v", s.Name, s)
		}
		delete(want, s.Name)
		_ = plain
	}
	if len(want) != 0 {
		t.Fatalf("缺少会话: %v", want)
	}

	// 再导入同一批全部跳过
	out2, err := app.ImportSessions(newOnes)
	if err != nil || out2.Imported != 0 || out2.Skipped != 3 {
		t.Fatalf("重复导入应全部跳过: %+v %v", out2, err)
	}
}

func TestImportFillsExistingSessionPassword(t *testing.T) {
	app := newImportTestApp(t)
	// EmTerm 里已有相同会话，但当时没有密码
	existing, err := app.store.Save(store.SessionInput{
		Kind: store.KindSSH, Name: "已有生产", Host: "10.4.4.4", Port: 22, User: "root",
	})
	if err != nil {
		t.Fatalf("save existing: %v", err)
	}
	plain := "fill-me-123"
	ct, err := rc4XOR(xshellLegacyKey[:], []byte(plain))
	if err != nil {
		t.Fatal(err)
	}
	enc := base64.StdEncoding.EncodeToString(ct)
	root := t.TempDir()
	xsh := "[CONNECTION]\r\nProtocol=SSH\r\nHost=10.4.4.4\r\nPort=22\r\nUserName=root\r\n" +
		"[AUTHENTICATION]\r\nPassword=" + enc + "\r\n[SessionInfo]\r\nVersion=5.0\r\n"
	writeImportTestFile(t, filepath.Join(root, "Xshell", "Sessions", "fill.xsh"), encodeUTF16LE(xsh))

	res, err := app.ScanImports(ImportScanOptions{Auto: false, Paths: []string{root}})
	if err != nil {
		t.Fatalf("扫描失败: %v", err)
	}
	var cand *ImportCandidate
	for i := range res.Candidates {
		if res.Candidates[i].Host == "10.4.4.4" {
			cand = &res.Candidates[i]
		}
	}
	if cand == nil || cand.Status != importStatusNew || !strings.Contains(cand.Note, "补全") {
		t.Fatalf("已有会话缺密码时应标为可补全: %+v", res.Candidates)
	}
	out, err := app.ImportSessions([]ImportCandidate{*cand})
	if err != nil || out.Imported != 1 {
		t.Fatalf("补全导入失败: %+v %v", out, err)
	}
	if len(app.store.Sessions()) != 1 {
		t.Fatalf("补全不应新建重复会话: %d", len(app.store.Sessions()))
	}
	for _, s := range app.store.Sessions() {
		if s.ID != existing.ID || !s.HasPassword || s.Name != "已有生产" {
			t.Fatalf("补全后的会话不对: %+v", s)
		}
	}
}
