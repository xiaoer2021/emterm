//go:build windows

package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/crypto/pbkdf2"
	"golang.org/x/sys/windows"
)

// iShellPro（3.x）本机凭据解密：
//   - 主密钥在数据目录的 credential.key：6 字节头（"ISK1" + 版本/标志，第 6 字节须为 1），
//     其后是当前 Windows 用户经 DPAPI 保护的 32 字节密钥；
//   - hosts.password 等字段是 "$ENC$1$<base64 salt>$<base64 nonce>$<base64 密文+tag>"，
//     算法为 PBKDF2-HMAC-SHA256(密码 = 主密钥 ‖ salt, 盐 = salt, 迭代 1000, 输出 32 字节)
//     派生 AES-256-GCM 密钥，nonce 12 字节，无 AAD；
//   - 只在本机同一 Windows 用户下能解开；换电脑/换用户时 DPAPI 失败，调用方退回“不带密码导入”。
// 只读 credential.key，不修改 iShellPro 的任何文件。

const (
	ishellProKeyFile    = "credential.key"
	ishellProKeyMagic   = "ISK1"
	ishellProKeyLen     = 32
	ishellProEncPrefix  = "$ENC$"
	ishellProEncVersion = "1"
	ishellProPBKIter    = 1000
	ishellProNonceLen   = 12
)

// loadIShellProMasterKeys 读取数据库同目录下的 credential.key 并解出主密钥。
// 拿不到密钥（文件不存在、格式不符、DPAPI 解密失败）时返回空切片，不报错。
func loadIShellProMasterKeys(dbPath string) [][]byte {
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(dbPath), ishellProKeyFile))
	if err != nil || len(raw) < 6 {
		return nil
	}
	if string(raw[:4]) != ishellProKeyMagic || raw[5] != 1 {
		return nil
	}
	key, err := dpapiUnprotect(raw[6:])
	if err != nil || len(key) != ishellProKeyLen {
		return nil
	}
	return [][]byte{key}
}

func dpapiUnprotect(sealed []byte) ([]byte, error) {
	return dpapiUnprotectWithEntropy(sealed, nil)
}

// dpapiUnprotectWithEntropy 调用当前 Windows 用户的 DPAPI 解密；entropy 非空时作为可选熵
// （MobaXterm 用 SessionP 作为熵）。flag 0x1 表示禁止弹出 UI。
func dpapiUnprotectWithEntropy(sealed, entropy []byte) ([]byte, error) {
	if len(sealed) == 0 {
		return nil, errors.New("DPAPI 密文为空")
	}
	in := windows.DataBlob{Size: uint32(len(sealed)), Data: &sealed[0]}
	var ent *windows.DataBlob
	if len(entropy) > 0 {
		ent = &windows.DataBlob{Size: uint32(len(entropy)), Data: &entropy[0]}
	}
	var out windows.DataBlob
	if err := windows.CryptUnprotectData(&in, nil, ent, 0, nil, 0x1, &out); err != nil {
		return nil, fmt.Errorf("CryptUnprotectData 失败: %w", err)
	}
	defer func() {
		_, _ = windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	}()
	return append([]byte(nil), unsafe.Slice(out.Data, out.Size)...), nil
}

// decryptIShellProPassphrase 处理私钥口令：$ENC$ 走解密，其它非空值按原文使用；解不开返回空串。
func decryptIShellProPassphrase(raw string, keys [][]byte) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, ishellProEncPrefix) {
		if plain, err := decryptIShellProSecret(raw, keys); err == nil {
			return plain
		}
		return ""
	}
	return raw
}

// decryptIShellProSecret 解密 iShellPro 的 $ENC$ 字段；按候选主密钥依次尝试，全部失败返回错误。
func decryptIShellProSecret(enc string, keys [][]byte) (string, error) {
	enc = strings.TrimSpace(enc)
	if !strings.HasPrefix(enc, ishellProEncPrefix) {
		return "", errors.New("不是 $ENC$ 加密格式")
	}
	parts := strings.Split(enc[len(ishellProEncPrefix):], "$")
	if len(parts) != 4 {
		return "", errors.New("加密数据格式无效")
	}
	if strings.TrimSpace(parts[0]) != ishellProEncVersion {
		return "", fmt.Errorf("不支持的加密版本: %s", parts[0])
	}
	salt, err := base64.StdEncoding.DecodeString(parts[1])
	if err != nil || len(salt) == 0 {
		return "", errors.New("Salt 解码失败")
	}
	nonce, err := base64.StdEncoding.DecodeString(parts[2])
	if err != nil || len(nonce) != ishellProNonceLen {
		return "", errors.New("Nonce 解码失败")
	}
	ct, err := base64.StdEncoding.DecodeString(parts[3])
	if err != nil || len(ct) == 0 {
		return "", errors.New("密文解码失败")
	}
	if len(keys) == 0 {
		return "", errors.New("未找到可用的主密钥")
	}
	pwd := make([]byte, ishellProKeyLen+len(salt))
	for _, key := range keys {
		if len(key) != ishellProKeyLen {
			continue
		}
		copy(pwd, key)
		copy(pwd[ishellProKeyLen:], salt)
		dk := pbkdf2.Key(pwd, salt, ishellProPBKIter, ishellProKeyLen, sha256.New)
		block, berr := aes.NewCipher(dk)
		if berr == nil {
			if gcm, gerr := cipher.NewGCM(block); gerr == nil {
				if pt, oerr := gcm.Open(nil, nonce, ct, nil); oerr == nil {
					clear(dk)
					return string(pt), nil
				}
			}
		}
		clear(dk)
	}
	return "", errors.New("解密失败：密钥不匹配或数据已损坏")
}
