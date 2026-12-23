package main

import (
	"unicode"
	"unicode/utf8"
)

// secretTextScore 评估解密出来的字节像不像真实密码文本，用于在一组候选解密结果里挑出
// 最可信的一个（MobaXterm 旧版按主机/用户派生 vs 新版按 SessionP 派生）。
//
//	3 = 纯 ASCII 可打印（0x20-0x7E）
//	2 = 合法 UTF-8 且所有字符可打印
//	1 = 不是合法 UTF-8，但每个字节都是可打印字节（如 GBK/ANSI 编码的中文密码）
//	0 = 不像文本（空串、含控制字符或非法字节）
func secretTextScore(b []byte) int {
	if len(b) == 0 {
		return 0
	}
	for _, c := range b {
		if c == 0 || c == '\r' || c == '\n' || c == '\t' {
			return 0
		}
	}
	if utf8.Valid(b) {
		allASCII := true
		for _, r := range string(b) {
			if r > 0x7e || r < 0x20 {
				allASCII = false
			}
			if !unicode.IsPrint(r) {
				return 0
			}
		}
		if allASCII {
			return 3
		}
		return 2
	}
	for _, c := range b {
		if c < 0x20 || c == 0x7f {
			return 0
		}
	}
	return 1
}
