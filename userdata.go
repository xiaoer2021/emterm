package main

import (
	"os"
	"path/filepath"
)

// 固定的 WebView2 用户数据目录名（放在 config.bin 所在的 %APPDATA%\EmTerm 下）。
const webviewDirName = "WebView"

// webviewDataDir 返回固定的 WebView2 用户数据目录，以后无论 exe 叫什么名字都不变。
//
// Wails 默认用 %APPDATA%\<exe 文件名>：换个文件名（带版本号的发布包、手动改名、
// 以后更新换了名字）就是一份全新的空数据，AI 历史、命令历史、界面布局全丢。
func webviewDataDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, "EmTerm", webviewDirName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return dir, nil
}

// appDataDir 取 %APPDATA%（roaming）目录，也就是 Wails 默认放 WebView2 数据的地方。
func appDataDir() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return dir
}

// isUUID 判断是不是 36 位的小写/大写十六进制 UUID（8-4-4-4-12）。
func isUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
			continue
		}
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}
