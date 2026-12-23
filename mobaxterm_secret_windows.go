//go:build windows

package main

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha512"
	"encoding/base64"
	"os"
	"os/user"
	"strings"
)

// MobaXterm 保存密码解密：
//   - 现代版本（v20+ / v24，且设置了主密码）：注册表 HKCU\Software\Mobatek\MobaXterm\M 或
//     ini [Sesspass] 里是当前 Windows 用户 DPAPI 保护的“主密码哈希”（去掉 20 字节 DPAPI 头，
//     可选熵为 SessionP）。解出后是 base64，解码取前 32 字节作为 AES-256 key；
//     IV = AES-ECB(key, 16 字节 0)。密码用 AES-256-CFB8（segment_size=8）加密后 base64。
//   - v25+（CVE-2025-0714 修复）：密文以 "_@" + 16 字符 ASCII IV 开头，其余是
//     自定义 base64（@→+、_→/）的 CFB8 密文，前面 15 字节是旧格式占位。
//   - 未设置主密码：早期版本用“主机名+用户名”或 SessionP 做自定义混淆（固定字符表）。
// 所有结果都会按“像不像可打印文本”打分挑选，避免选错候选。
// 只读取，不修改 MobaXterm 的任何文件或注册表。

const (
	mobaObfBaseKey     = "0d5e9n1348/U2+67"
	mobaValidB64Chars  = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz+/"
	mobaDPAPIMasterLen = 32
)

var mobaDPAPIHeader = []byte{
	0x01, 0x00, 0x00, 0x00, 0xd0, 0x8c, 0x9d, 0xdf,
	0x01, 0x15, 0xd1, 0x11, 0x8c, 0x7a, 0x00, 0xc0,
	0x4f, 0xc2, 0x97, 0xeb,
}

type mobaSecretContext struct {
	sessionP    string
	sysUser     string
	sysHost     string
	masterBlobs []string
	masterKey   []byte
	masterTried bool
}

func newMobaSecretContext(sessionP string, masterBlobs []string) *mobaSecretContext {
	c := &mobaSecretContext{sessionP: strings.TrimSpace(sessionP)}
	for _, b := range masterBlobs {
		b = strings.TrimSpace(b)
		if b != "" {
			c.masterBlobs = append(c.masterBlobs, b)
		}
	}
	c.sysUser = currentMobaUserName()
	c.sysHost, _ = os.Hostname()
	return c
}

func currentMobaUserName() string {
	if v := strings.TrimSpace(os.Getenv("USERNAME")); v != "" {
		return v
	}
	if u, err := user.Current(); err == nil && u.Username != "" {
		name := u.Username
		if i := strings.LastIndexAny(name, `\/`); i >= 0 {
			name = name[i+1:]
		}
		return name
	}
	return ""
}

// getMasterKey 尝试用当前 Windows 用户的 DPAPI 解出 MobaXterm 的主密码哈希，并取前 32 字节作为 AES key。
func (c *mobaSecretContext) getMasterKey() []byte {
	if c.masterTried {
		return c.masterKey
	}
	c.masterTried = true
	if len(c.masterBlobs) == 0 {
		return nil
	}
	entropy := []byte(c.sessionP)
	for _, blob := range c.masterBlobs {
		raw, err := base64.StdEncoding.DecodeString(blob)
		if err != nil || len(raw) == 0 {
			continue
		}
		full := raw
		if !bytes.HasPrefix(raw, mobaDPAPIHeader) {
			full = make([]byte, 0, len(mobaDPAPIHeader)+len(raw))
			full = append(full, mobaDPAPIHeader...)
			full = append(full, raw...)
		}
		out, err := dpapiUnprotectWithEntropy(full, entropy)
		if err != nil || len(out) == 0 {
			continue
		}
		hash := out
		if decoded, derr := base64.StdEncoding.DecodeString(strings.TrimSpace(string(out))); derr == nil && len(decoded) >= mobaDPAPIMasterLen {
			hash = decoded
		}
		if len(hash) < mobaDPAPIMasterLen {
			continue
		}
		c.masterKey = append([]byte(nil), hash[:mobaDPAPIMasterLen]...)
		return c.masterKey
	}
	return nil
}

// mobaDecryptStored 解密一个 MobaXterm 保存的密码字符串。
func mobaDecryptStored(c *mobaSecretContext, stored, connUser, connHost string) (string, bool) {
	stored = strings.TrimSpace(stored)
	if stored == "" {
		return "", false
	}
	if len(c.masterBlobs) > 0 {
		// 配置了主密码：只能用 DPAPI 解出的主密码哈希来解；失败就说明换了电脑/用户。
		if key := c.getMasterKey(); len(key) == 32 {
			if s, ok := mobaDecryptWithAES(key, stored); ok {
				return s, true
			}
		}
		return "", false
	}

	bestText := ""
	bestScore := 0
	consider := func(b []byte) {
		if sc := secretTextScore(b); sc > bestScore {
			bestScore = sc
			bestText = string(b)
		}
	}
	if c.sessionP != "" {
		// 现代版本（h0ny 版）与早期版本（HyperSine 版）的 SessionP 字符表交替方式略有差异，两种都试。
		consider(mobaObfDecrypt(stored, mobaObfKeySessionP(c.sessionP, false)))
		consider(mobaObfDecrypt(stored, mobaObfKeySessionP(c.sessionP, true)))
	}
	if c.sysUser != "" && c.sysHost != "" && connUser != "" && connHost != "" {
		consider(mobaObfDecrypt(stored, mobaObfKeyHostUser(c.sysUser, c.sysHost, connUser, connHost)))
	}
	if bestScore > 0 {
		return bestText, true
	}
	return "", false
}

func mobaPadTo20(s string) string {
	if s == "" {
		return ""
	}
	for len(s) < 20 {
		s += s
	}
	return s
}

func mobaObfKeySessionP(sessionP string, fourWay bool) []byte {
	s := mobaPadTo20(sessionP)
	if s == "" {
		return nil
	}
	up, low := strings.ToUpper(s), strings.ToLower(s)
	keySpace := [][]byte{[]byte(up), []byte(low)}
	if fourWay {
		keySpace = [][]byte{[]byte(up), []byte(up), []byte(low), []byte(low)}
	}
	return mobaObfCraftKey(keySpace)
}

func mobaObfKeyHostUser(sysUser, sysHost, connUser, connHost string) []byte {
	s1 := mobaPadTo20(sysUser + sysHost)
	s2 := mobaPadTo20(connUser + connHost)
	if s1 == "" || s2 == "" {
		return nil
	}
	keySpace := [][]byte{
		[]byte(strings.ToUpper(s1)),
		[]byte(strings.ToUpper(s2)),
		[]byte(strings.ToLower(s1)),
		[]byte(strings.ToLower(s2)),
	}
	return mobaObfCraftKey(keySpace)
}

func mobaObfCraftKey(keySpace [][]byte) []byte {
	key := []byte(mobaObfBaseKey)
	for i := 0; i < len(key); i++ {
		ks := keySpace[(i+1)%len(keySpace)]
		if i >= len(ks) {
			continue
		}
		b := ks[i]
		if bytes.IndexByte(key, b) < 0 && strings.IndexByte(mobaValidB64Chars, b) >= 0 {
			key[i] = b
		}
	}
	return key
}

func mobaObfDecrypt(ciphertext string, key []byte) []byte {
	if len(key) == 0 {
		return nil
	}
	filtered := make([]byte, 0, len(ciphertext))
	for i := 0; i < len(ciphertext); i++ {
		if bytes.IndexByte(key, ciphertext[i]) >= 0 {
			filtered = append(filtered, ciphertext[i])
		}
	}
	if len(filtered) == 0 || len(filtered)%2 != 0 {
		return nil
	}
	pt := make([]byte, 0, len(filtered)/2)
	k := append([]byte(nil), key...)
	for i := 0; i < len(filtered); i += 2 {
		l := bytes.IndexByte(k, filtered[i])
		k = mobaRotateRight(k)
		h := bytes.IndexByte(k, filtered[i+1])
		k = mobaRotateRight(k)
		if l < 0 || h < 0 {
			return nil
		}
		pt = append(pt, byte(16*h+l))
	}
	return pt
}

func mobaRotateRight(b []byte) []byte {
	if len(b) == 0 {
		return b
	}
	out := make([]byte, len(b))
	copy(out[1:], b[:len(b)-1])
	out[0] = b[len(b)-1]
	return out
}

func mobaB64Decode(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	s = strings.NewReplacer("@", "+", "_", "/").Replace(s)
	s = strings.TrimRight(s, "=")
	if m := len(s) % 4; m != 0 {
		s += strings.Repeat("=", 4-m)
	}
	return base64.StdEncoding.DecodeString(s)
}

func mobaDecryptWithAES(key []byte, stored string) (string, bool) {
	if len(key) != 32 {
		return "", false
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", false
	}
	if strings.HasPrefix(stored, "_@") {
		// v25+："_@" + 16 字节 ASCII IV + 自定义 base64 密文。
		if len(stored) < 18 {
			return "", false
		}
		iv := []byte(stored[2:18])
		if raw, derr := mobaB64Decode(stored); derr == nil && len(raw) > 15 {
			pt := mobaCFB8Decrypt(block, iv, raw[15:])
			if secretTextScore(pt) >= 2 {
				return string(pt), true
			}
		}
		if body, derr := mobaB64Decode(stored[18:]); derr == nil && len(body) > 0 {
			pt := mobaCFB8Decrypt(block, iv, body)
			if secretTextScore(pt) >= 2 {
				return string(pt), true
			}
		}
		return "", false
	}
	ct, err := mobaB64Decode(stored)
	if err != nil || len(ct) == 0 {
		return "", false
	}
	iv := make([]byte, aes.BlockSize)
	block.Encrypt(iv, make([]byte, aes.BlockSize))
	pt := mobaCFB8Decrypt(block, iv, ct)
	if secretTextScore(pt) == 0 {
		return "", false
	}
	return string(pt), true
}

// mobaCFB8Decrypt 是 CFB-8（segment_size=8）解密：每解一个字节，反馈寄存器左移一位并移入密文字节。
// Go 标准库的 cipher.NewCFBDecrypter 是整块反馈（CFB-128），与 MobaXterm 的 CFB8 不兼容。
func mobaCFB8Decrypt(block cipher.Block, iv, ct []byte) []byte {
	reg := make([]byte, aes.BlockSize)
	copy(reg, iv)
	ks := make([]byte, aes.BlockSize)
	out := make([]byte, len(ct))
	for i, c := range ct {
		block.Encrypt(ks, reg)
		out[i] = c ^ ks[0]
		copy(reg, reg[1:])
		reg[aes.BlockSize-1] = c
	}
	return out
}

// mobaAESKeyFromPassword 用于测试/参考：主密码 -> SHA512 前 32 字节。
func mobaAESKeyFromPassword(password string) []byte {
	sum := sha512.Sum512([]byte(password))
	return sum[:mobaDPAPIMasterLen]
}
