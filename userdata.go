package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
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

// hasWebViewData 判断一个用户数据目录里是否真的有本地数据（localStorage 的 leveldb）。
func hasWebViewData(dir string) bool {
	if dir == "" {
		return false
	}
	ents, err := os.ReadDir(filepath.Join(dir, "EBWebView", "Default", "Local Storage", "leveldb"))
	if err != nil {
		return false
	}
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".log") || strings.HasSuffix(e.Name(), ".ldb") {
			return true
		}
	}
	return false
}

// legacyWebViewDirs 列出旧版本留下的 WebView2 数据目录（按 exe 文件名生成的那种），
// 按「里面 AI 会话历史的多少」从多到少排（一样多再按最近修改时间）。
//
// 不能单纯按修改时间选：用户可能同时留着好几个版本的 exe，碰巧最后打开的是个
// 几乎没用过的旧版本，它的目录最新但里面没东西。真正有价值的目录是 AI 历史最多的那个。
// 只认本程序历史上用过的名字，别的软件的数据不碰。
func legacyWebViewDirs(appData string) []string {
	ents, err := os.ReadDir(appData)
	if err != nil {
		return nil
	}
	type cand struct {
		path  string
		mod   time.Time
		score int
	}
	var out []cand
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		name := strings.ToLower(e.Name())
		if !isLegacyWebViewName(name) {
			continue
		}
		dir := filepath.Join(appData, e.Name())
		if !hasWebViewData(dir) {
			continue
		}
		lv := filepath.Join(dir, "EBWebView", "Default", "Local Storage", "leveldb")
		mod := time.Time{}
		if st, err := os.Stat(lv); err == nil {
			mod = st.ModTime()
		}
		out = append(out, cand{path: dir, mod: mod, score: countAIHistoryKeys(lv)})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].score != out[j].score {
			return out[i].score > out[j].score
		}
		return out[i].mod.After(out[j].mod)
	})
	dirs := make([]string, 0, len(out))
	for _, c := range out {
		dirs = append(dirs, c.path)
	}
	return dirs
}

// countAIHistoryKeys 数一个 WebView2 数据目录的 localStorage 里有多少个 AI 会话历史的键
// （emterm.ai.history.<会话ID>）。WebView2 把 localStorage 存在 leveldb 里（.log 未压缩的
// 写前日志 + .ldb 已压实的表），键以 "_http://wails.localhost" 开头。
//
// 这里不去完整解析 leveldb（格式细节多、.ldb 还可能整块压缩），只在文件字节里数
// 不重复的键名：用来比较「哪个旧目录里的 AI 历史更多」足够了，精确解析交给 WebView2 自己。
// 读取失败按 0 算。
func countAIHistoryKeys(leveldbDir string) int {
	const prefix = "emterm.ai.history."
	ents, err := os.ReadDir(leveldbDir)
	if err != nil {
		return 0
	}
	seen := map[string]bool{}
	for _, e := range ents {
		n := strings.ToLower(e.Name())
		if !strings.HasSuffix(n, ".log") && !strings.HasSuffix(n, ".ldb") && !strings.HasSuffix(n, ".sst") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(leveldbDir, e.Name()))
		if err != nil {
			continue
		}
		for i := 0; i+len(prefix) < len(data); {
			j := bytes.Index(data[i:], []byte(prefix))
			if j < 0 {
				break
			}
			k := i + j
			// 键名后面必须正好跟一个会话 ID（36 位 UUID：8-4-4-4-12 个十六进制字符）。
			// 压实表里可能有被截断的残片，不能当成一个键。
			if end := k + len(prefix) + 36; end <= len(data) && isUUID(string(data[k+len(prefix):end])) {
				seen[string(data[k:end])] = true
			}
			i = k + len(prefix)
		}
	}
	return len(seen)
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

// isLegacyWebViewName 判断目录名是不是本程序旧版本的 WebView2 数据目录。
// Wails 生成的是「exe 文件名.exe」，所以统一按去掉 .exe 之后比较。
//
// 注意 "EmTerm" 是存 config.bin / known_hosts 的配置目录，绝不能当成 WebView 数据目录；
// 固定的 WebView 目录是它下面的 "WebView" 子目录。
func isLegacyWebViewName(name string) bool {
	n := strings.ToLower(name)
	base := strings.TrimSuffix(n, ".exe")
	switch {
	case n == "emterm.exe":
		// Wails 默认目录：exe 文件名就叫 emterm.exe 时生成
		return true
	case base == "lightterm" || base == "sshterm":
		// 程序早期叫过这两个名字
		return true
	}
	// 带版本号/后缀的 exe（emterm-v0.4.14-windows-amd64.exe、emterm-0.3.0-test-gui.exe）：
	// 前缀后面必须真有内容，只有前缀的不算
	rest := strings.TrimPrefix(strings.TrimPrefix(base, "emterm-v"), "emterm-")
	return strings.HasPrefix(base, "emterm-") && rest != ""
}

// migrateWebViewData 把旧版本（按 exe 文件名命名）的 WebView2 数据搬到固定目录。
// 固定目录已经有数据时什么都不做；旧目录原样保留（只复制不删除），出问题还能找回。
// 返回迁移来源，没有可迁移的返回空串。
func migrateWebViewData(appData string) (string, error) {
	target := filepath.Join(appData, "EmTerm", webviewDirName)
	if hasWebViewData(target) {
		return "", nil
	}
	for _, src := range legacyWebViewDirs(appData) {
		// 优先搬最像「最后一次在用」的那个：localStorage 里有 AI 历史或命令历史
		if !hasWebViewData(src) {
			continue
		}
		if err := os.MkdirAll(target, 0o700); err != nil {
			return "", err
		}
		if err := copyDir(filepath.Join(src, "EBWebView"), filepath.Join(target, "EBWebView")); err != nil {
			// 搬一半失败：把残留清掉，下次启动再试别的旧目录（或者就此用空数据）
			_ = os.RemoveAll(filepath.Join(target, "EBWebView"))
			return "", fmt.Errorf("迁移旧数据失败: %w", err)
		}
		return src, nil
	}
	return "", nil
}

// copyDir 递归复制整个目录（不跟随符号链接）。
func copyDir(src, dst string) error {
	st, err := os.Stat(src)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return fmt.Errorf("%s 不是目录", src)
	}
	if err := os.MkdirAll(dst, st.Mode().Perm()); err != nil {
		return err
	}
	ents, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, e := range ents {
		s, d := filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())
		info, err := os.Stat(s)
		if err != nil {
			// 被占用/没权限的单个文件跳过，别让整个迁移失败
			continue
		}
		if info.IsDir() {
			if err := copyDir(s, d); err != nil {
				return err
			}
			continue
		}
		// LOCK 这类 SQLite/leveldb 的锁文件复制过去没有意义，跳过
		if strings.EqualFold(e.Name(), "lock") {
			continue
		}
		if err := copyFile(s, d); err != nil {
			return err
		}
		if err := os.Chtimes(d, info.ModTime(), info.ModTime()); err != nil {
			return err
		}
	}
	return nil
}
