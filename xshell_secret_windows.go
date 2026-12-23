//go:build windows

package main

import (
	"bytes"
	"crypto/md5"
	"crypto/rc4"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"os"
	"os/user"
	"strconv"
	"strings"

	"golang.org/x/sys/windows"
)

// Xshell（NetSarang Xmanager 系列）本机会话密码解密：
//   - .xsh 里的 Password 字段是 base64(RC4(password) [‖ SHA256(password) 32 字节校验和])；
//   - 版本 < 5.1：RC4 密钥 = MD5("!X@s#h$e%l^l&")，无校验和；
//   - 5.1/5.2：SHA256(当前 Windows 用户 SID)；
//   - 5.3 ~ 7.0：SHA256(当前 Windows 用户名 + SID)；
//   - 7.1+：SHA256(reverse(SID) + 当前 Windows 用户名)；
//   - 设置了 Xshell 主密码时密钥 = SHA256(主密码)，无法自动解密，调用方退回“不带密码导入”。
// 只读取 .xsh，不修改 Xshell 的任何文件。

var xshellLegacyKey = md5.Sum([]byte("!X@s#h$e%l^l&"))

// decryptXshellPassword 解密 .xsh 里的 Password；version 为 [SessionInfo] Version 原始字符串。
func decryptXshellPassword(enc, version string) (string, error) {
	enc = strings.TrimSpace(enc)
	if enc == "" {
		return "", nil
	}
	data, err := decodeXshellBase64(enc)
	if err != nil || len(data) == 0 {
		return "", errors.New("密文不是有效的 Base64")
	}
	ver, _ := strconv.ParseFloat(strings.TrimSpace(version), 64)

	if ver > 0 && ver < 5.1 {
		pt, derr := rc4XOR(xshellLegacyKey[:], data)
		if derr != nil {
			return "", derr
		}
		return xshellSecretText(pt)
	}

	if len(data) > sha256.Size {
		ct, checksum := data[:len(data)-sha256.Size], data[len(data)-sha256.Size:]
		users, sids := currentWindowsUserCandidates()
		for _, key := range xshellCandidateKeys(ver, users, sids) {
			pt, derr := rc4XOR(key, ct)
			if derr != nil {
				continue
			}
			sum := sha256.Sum256(pt)
			if !bytes.Equal(sum[:], checksum) {
				continue
			}
			return xshellSecretText(pt)
		}
	}

	// 版本号缺失或异常时，兼容旧版无校验和格式。
	if ver == 0 {
		if pt, derr := rc4XOR(xshellLegacyKey[:], data); derr == nil {
			if s, serr := xshellSecretText(pt); serr == nil {
				return s, nil
			}
		}
	}
	return "", errors.New("解密失败（可能设置了 Xshell 主密码或当前 Windows 用户不匹配）")
}

func decodeXshellBase64(s string) ([]byte, error) {
	if out, err := base64.StdEncoding.DecodeString(s); err == nil {
		return out, nil
	}
	s = strings.Map(func(r rune) rune {
		if r == ' ' || r == '\t' || r == '\r' || r == '\n' {
			return -1
		}
		return r
	}, s)
	s = strings.TrimRight(s, "=")
	if m := len(s) % 4; m != 0 {
		s += strings.Repeat("=", 4-m)
	}
	return base64.StdEncoding.DecodeString(s)
}

func rc4XOR(key, data []byte) ([]byte, error) {
	if len(key) == 0 {
		return nil, errors.New("RC4 密钥为空")
	}
	c, err := rc4.NewCipher(key)
	if err != nil {
		return nil, err
	}
	out := make([]byte, len(data))
	c.XORKeyStream(out, data)
	return out, nil
}

func xshellSecretText(pt []byte) (string, error) {
	if secretTextScore(pt) == 0 {
		return "", errors.New("解密结果不是有效文本")
	}
	return string(pt), nil
}

// xshellCandidateKeys 按版本号生成候选 RC4 密钥；多条候选会在解密后用 SHA256 校验和验证，
// 这样版本号写法有差异（如 7.0 / 7.1）时也能试出正确的派生方式。
func xshellCandidateKeys(ver float64, users, sids []string) [][]byte {
	var out [][]byte
	seen := map[string]bool{}
	add := func(key []byte) {
		k := string(key)
		if seen[k] {
			return
		}
		seen[k] = true
		out = append(out, key)
	}
	addSID := func() {
		for _, sid := range sids {
			sum := sha256.Sum256([]byte(sid))
			add(sum[:])
		}
	}
	addUserSID := func(reverseSIDFirst bool) {
		for _, u := range users {
			for _, sid := range sids {
				var forms []string
				if reverseSIDFirst {
					forms = []string{
						reverseString(sid) + u,
						u + sid,
						reverseString(u + sid),
						reverseString(sid + u),
						u + reverseString(sid),
						sid + u,
					}
				} else {
					forms = []string{
						u + sid,
						reverseString(sid) + u,
						reverseString(u + sid),
						reverseString(sid + u),
						u + reverseString(sid),
						sid + u,
					}
				}
				for _, s := range forms {
					sum := sha256.Sum256([]byte(s))
					add(sum[:])
				}
			}
		}
	}

	switch {
	case ver >= 7.1:
		addUserSID(true)  // reverse(SID) + username
		addUserSID(false) // username + SID
		addSID()
	case ver > 5.2:
		addUserSID(false) // username + SID
		addUserSID(true)
		addSID()
	default:
		addSID()
		addUserSID(false)
		addUserSID(true)
	}
	return out
}

func reverseString(s string) string {
	r := []rune(s)
	for i, j := 0, len(r)-1; i < j; i, j = i+1, j-1 {
		r[i], r[j] = r[j], r[i]
	}
	return string(r)
}

// currentWindowsUserCandidates 返回当前 Windows 账户名与 SID 的若干常见写法，供 Xshell 派生密钥。
func currentWindowsUserCandidates() (users, sids []string) {
	addUser := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" {
			return
		}
		add := func(v string) {
			if v == "" {
				return
			}
			for _, old := range users {
				if old == v {
					return
				}
			}
			users = append(users, v)
		}
		add(s)
		if i := strings.LastIndexAny(s, `\/`); i >= 0 && i+1 < len(s) {
			add(s[i+1:])
		}
		if i := strings.Index(s, "@"); i > 0 {
			add(s[:i])
		}
	}

	tok := windows.GetCurrentProcessToken()
	if tok != 0 {
		if tu, err := tok.GetTokenUser(); err == nil && tu.User.Sid != nil {
			if sid := tu.User.Sid.String(); sid != "" {
				sids = append(sids, sid)
			}
			if acct, domain, _, lerr := tu.User.Sid.LookupAccount(""); lerr == nil {
				addUser(acct)
				if domain != "" {
					addUser(domain + `\` + acct)
				}
				if host, herr := os.Hostname(); herr == nil && host != "" && !strings.EqualFold(host, domain) {
					addUser(host + `\` + acct)
				}
			}
		}
	}
	if env := os.Getenv("USERNAME"); env != "" {
		addUser(env)
	}
	if u, err := user.Current(); err == nil {
		addUser(u.Username)
	}
	return users, sids
}
