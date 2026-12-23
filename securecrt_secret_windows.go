//go:build windows

package main

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"strings"
	"unicode/utf16"

	"golang.org/x/crypto/blowfish"
)

// SecureCRT 会话文件（%APPDATA%\VanDyke\Config\Sessions\*.ini）里的密码解密：
//   - 旧版（< 7.3.3）字段 S:"Password"=u<hex>：双层 Blowfish-CBC（全零 IV），明文为
//     UTF-16LE + 字符串终止符，写法见 HyperSine 的 how-does-SecureCRT-encrypt-password；
//   - 7.3.3+ 字段 S:"Password V2"=02:<hex> 或 03:<hex>：
//     - 02: AES-256-CBC，key = SHA256(配置口令)，IV = 全零；
//     - 03: 密文前 16 字节为 salt，key||IV = bcrypt_pbkdf2(配置口令, salt, 48, 16)；
//     解密后是 "<4 字节小端明文长度><明文><SHA256(明文)><随机填充>"，需要校验长度/填充/校验和；
//   - 配置口令默认为空串（未设置 SecureCRT 配置口令时即可直接解）；设置了口令时无法在无交互的
//     导入流程里自动解密，调用方退回“不带密码导入”。
// 只读取会话 ini，不修改 SecureCRT 的任何文件。

var (
	secureCRTV1Key1 = []byte{
		0x24, 0xA6, 0x3D, 0xDE, 0x5B, 0xD3, 0xB3, 0x82,
		0x9C, 0x7E, 0x06, 0xF4, 0x08, 0x16, 0xAA, 0x07,
	}
	secureCRTV1Key2 = []byte{
		0x5F, 0xB0, 0x45, 0xA2, 0x94, 0x17, 0xD9, 0x16,
		0xC6, 0xC6, 0xA2, 0xFF, 0x06, 0x41, 0x82, 0xB7,
	}
	secureCRTMagic = []byte("OxychromaticBlowfishSwatDynamite")
)

const (
	secureCRTV2Rounds      = 16
	secureCRTV2PBKDFKeyLen = 32 + aes.BlockSize
)

// decryptSecureCRTPassword 解密 SecureCRT 字段：password 是 S:"Password" 的值（u<hex>），
// passwordV2 是 S:"Password V2" 的值（02:<hex> / 03:<hex>）；优先使用 passwordV2。
func decryptSecureCRTPassword(password, passwordV2 string) (string, error) {
	if v2 := strings.TrimSpace(passwordV2); v2 != "" {
		return decryptSecureCRTV2(v2, "")
	}
	if v1 := strings.TrimSpace(password); v1 != "" {
		return decryptSecureCRTV1(v1)
	}
	return "", nil
}

// decryptSecureCRTV1 解密旧版 u<hex> 格式。
func decryptSecureCRTV1(enc string) (string, error) {
	s := strings.TrimSpace(enc)
	if len(s) > 0 && (s[0] == 'u' || s[0] == 'U') {
		s = strings.TrimSpace(s[1:])
	}
	raw, err := hex.DecodeString(s)
	if err != nil || len(raw) < 2*blowfish.BlockSize {
		return "", errors.New("密文格式无效")
	}
	d1, err := secureCRTBlowfishCBCDecrypt(secureCRTV1Key1, raw)
	if err != nil {
		return "", err
	}
	if len(d1) < 2*blowfish.BlockSize {
		return "", errors.New("密文长度无效")
	}
	d2, err := secureCRTBlowfishCBCDecrypt(secureCRTV1Key2, d1[4:len(d1)-4])
	if err != nil {
		return "", err
	}
	term := -1
	for i := 0; i+1 < len(d2); i += 2 {
		if d2[i] == 0 && d2[i+1] == 0 {
			term = i
			break
		}
	}
	if term < 0 {
		return "", errors.New("未找到字符串终止符")
	}
	paddingLen := len(d2) - (term + 2)
	expected := blowfish.BlockSize - (term+2)%blowfish.BlockSize
	if paddingLen != expected {
		return "", errors.New("填充长度不正确")
	}
	if term == 0 {
		return "", nil
	}
	u := make([]uint16, term/2)
	for i := range u {
		u[i] = binary.LittleEndian.Uint16(d2[i*2:])
	}
	plain := string(utf16.Decode(u))
	if secretTextScore([]byte(plain)) == 0 {
		return "", errors.New("解密结果不是有效文本")
	}
	return plain, nil
}

func secureCRTBlowfishCBCDecrypt(key, data []byte) ([]byte, error) {
	if len(data) == 0 || len(data)%blowfish.BlockSize != 0 {
		return nil, errors.New("密文长度不符合 Blowfish 分组")
	}
	block, err := blowfish.NewCipher(key)
	if err != nil {
		return nil, err
	}
	out := make([]byte, len(data))
	cipher.NewCBCDecrypter(block, make([]byte, blowfish.BlockSize)).CryptBlocks(out, data)
	return out, nil
}

// decryptSecureCRTV2 解密 S:"Password V2" 的 02:<hex> / 03:<hex> 格式；configPassphrase 传空串
// 表示未设置 SecureCRT 配置口令。
func decryptSecureCRTV2(enc, configPassphrase string) (string, error) {
	s := strings.TrimSpace(enc)
	lower := strings.ToLower(s)
	prefix := ""
	var bodyHex string
	switch {
	case strings.HasPrefix(lower, "02:"):
		prefix = "02"
		bodyHex = strings.TrimSpace(s[3:])
	case strings.HasPrefix(lower, "03:"):
		prefix = "03"
		bodyHex = strings.TrimSpace(s[3:])
	default:
		return "", errors.New("不支持的 Password V2 前缀")
	}
	body, err := hex.DecodeString(bodyHex)
	if err != nil || len(body) < aes.BlockSize {
		return "", errors.New("密文格式无效")
	}

	var (
		block cipher.Block
		iv    []byte
	)
	switch prefix {
	case "02":
		key := sha256.Sum256([]byte(configPassphrase))
		block, err = aes.NewCipher(key[:])
		iv = make([]byte, aes.BlockSize)
	case "03":
		if len(body) < aes.BlockSize*2 {
			return "", errors.New("密文长度无效")
		}
		salt := body[:aes.BlockSize]
		body = body[aes.BlockSize:]
		if len(body)%aes.BlockSize != 0 {
			return "", errors.New("密文长度不符合 AES 分组")
		}
		kdf, kerr := secureCRTBcryptPBKDF2([]byte(configPassphrase), salt, secureCRTV2Rounds, secureCRTV2PBKDFKeyLen)
		if kerr != nil {
			return "", kerr
		}
		block, err = aes.NewCipher(kdf[:32])
		iv = kdf[32:]
	}
	if err != nil {
		return "", err
	}
	if len(body)%aes.BlockSize != 0 {
		return "", errors.New("密文长度不符合 AES 分组")
	}

	padded := make([]byte, len(body))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(padded, body)
	if len(padded) < 4+sha256.Size {
		return "", errors.New("密文长度无效")
	}
	plainLen := int(binary.LittleEndian.Uint32(padded[:4]))
	if plainLen < 0 || plainLen > len(padded)-4-sha256.Size {
		return "", errors.New("明文长度无效")
	}
	plain := padded[4 : 4+plainLen]
	checksum := padded[4+plainLen : 4+plainLen+sha256.Size]
	padding := padded[4+plainLen+sha256.Size:]
	expectedPadding := aes.BlockSize - (4+plainLen+sha256.Size)%aes.BlockSize
	if expectedPadding < aes.BlockSize/2 {
		expectedPadding += aes.BlockSize
	}
	if len(padding) != expectedPadding {
		return "", errors.New("填充长度不正确")
	}
	sum := sha256.Sum256(plain)
	if !bytes.Equal(sum[:], checksum) {
		return "", errors.New("校验和不匹配")
	}
	if plainLen == 0 {
		return "", nil
	}
	// 密文内部带 SHA256 校验和，校验通过即说明明文正确；仅拒绝含控制字符的结果。
	if secretTextScore(plain) == 0 {
		return "", errors.New("解密结果不是有效文本")
	}
	return string(plain), nil
}

// secureCRTBcryptPBKDF2 是 OpenBSD bcrypt_pbkdf（SecureCRT 03: 用 rounds=16，keyLen=48），
// 与 golang.org/x/crypto/ssh/internal/bcrypt_pbkdf 的算法一致。
func secureCRTBcryptPBKDF2(password, salt []byte, rounds, keyLen int) ([]byte, error) {
	if rounds < 1 || len(salt) == 0 || keyLen <= 0 || keyLen > 1024 {
		return nil, errors.New("bcrypt_pbkdf2 参数无效")
	}
	const blockSize = 32
	numBlocks := (keyLen + blockSize - 1) / blockSize
	key := make([]byte, numBlocks*blockSize)
	h := sha512.New()
	h.Write(password)
	shapass := h.Sum(nil)
	shasalt := make([]byte, 0, sha512.Size)
	cnt := make([]byte, 4)
	tmp := make([]byte, blockSize)
	for block := 1; block <= numBlocks; block++ {
		h.Reset()
		h.Write(salt)
		cnt[0] = byte(block >> 24)
		cnt[1] = byte(block >> 16)
		cnt[2] = byte(block >> 8)
		cnt[3] = byte(block)
		h.Write(cnt)
		shasalt = h.Sum(shasalt[:0])
		secureCRTBcryptHash(tmp, shapass, shasalt)
		out := make([]byte, blockSize)
		copy(out, tmp)
		for i := 2; i <= rounds; i++ {
			h.Reset()
			h.Write(tmp)
			shasalt = h.Sum(shasalt[:0])
			secureCRTBcryptHash(tmp, shapass, shasalt)
			for j := 0; j < len(out); j++ {
				out[j] ^= tmp[j]
			}
		}
		for i, v := range out {
			key[i*numBlocks+(block-1)] = v
		}
	}
	return key[:keyLen], nil
}

func secureCRTBcryptHash(out, shapass, shasalt []byte) {
	c, err := blowfish.NewSaltedCipher(shapass, shasalt)
	if err != nil {
		panic(err)
	}
	for i := 0; i < 64; i++ {
		blowfish.ExpandKey(shasalt, c)
		blowfish.ExpandKey(shapass, c)
	}
	copy(out, secureCRTMagic)
	for i := 0; i < 32; i += 8 {
		for j := 0; j < 64; j++ {
			c.Encrypt(out[i:i+8], out[i:i+8])
		}
	}
	for i := 0; i < 32; i += 4 {
		out[i+3], out[i+2], out[i+1], out[i] = out[i], out[i+1], out[i+2], out[i+3]
	}
}
