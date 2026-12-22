package main

import (
	"bytes"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/wailsapp/wails/v2/pkg/runtime"
	"golang.org/x/sys/windows/registry"
	_ "modernc.org/sqlite"

	"emterm/internal/store"
)

// 从其它 SSH 客户端只读导入会话：
//   - iShellPro：%APPDATA%\cc.ishell.pro*\ishellpro.db（SQLite），先复制到临时目录再查询，
//     不直接打开源库，避免 SQLite 在源目录创建/修改 -wal、-shm 或 checkpoint；
//   - Xshell：Sessions 目录下的 .xsh（UTF-16LE / UTF-8 的 INI 文本）；
//   - MobaXterm：MobaXterm.ini 或导出的 .mxtsessions，以及注册表里的书签；
//   - OpenSSH：~/.ssh/config；
//   - SecureCRT：%APPDATA%\VanDyke\Config\Sessions 下的 .ini。
// 所有来源都只读取，不修改源文件，也不解密/导入源客户端保存的密码；
// 导入后的会话统一放到「未分组」，同一 user@host:port 已存在或是重复项时跳过。

const (
	importSourceIShellPro = "ishellpro"
	importSourceXshell    = "xshell"
	importSourceMoba      = "mobaxterm"
	importSourceOpenSSH   = "openssh"
	importSourceSecureCRT = "securecrt"
)

const (
	importStatusNew         = "new"
	importStatusExists      = "exists"
	importStatusDuplicate   = "duplicate"
	importStatusUnsupported = "unsupported"
)

var importSourceLabels = map[string]string{
	importSourceIShellPro: "iShellPro",
	importSourceXshell:    "Xshell",
	importSourceMoba:      "MobaXterm",
	importSourceOpenSSH:   "OpenSSH",
	importSourceSecureCRT: "SecureCRT",
}

// importSourceRank 让候选列表固定按来源排序（iShellPro → Xshell → MobaXterm → OpenSSH → SecureCRT），
// 这样同一条会话被多个客户端保存时，哪条算“本次重复”也是确定的。
func importSourceRank(source string) int {
	switch source {
	case importSourceIShellPro:
		return 0
	case importSourceXshell:
		return 1
	case importSourceMoba:
		return 2
	case importSourceOpenSSH:
		return 3
	case importSourceSecureCRT:
		return 4
	default:
		return 99
	}
}

// ImportCandidate 是扫描出来的一条待导入会话。
type ImportCandidate struct {
	Key         string `json:"key"`
	Source      string `json:"source"`
	SourceLabel string `json:"sourceLabel"`
	SourcePath  string `json:"sourcePath"`
	Name        string `json:"name"`
	Host        string `json:"host"`
	Port        int    `json:"port"`
	User        string `json:"user"`
	Auth        string `json:"auth"`
	KeyPath     string `json:"keyPath"`
	// Status：new 可导入 / exists 已有相同会话 / duplicate 本次扫描内重复 / unsupported 非 SSH 或字段不完整
	Status string `json:"status"`
	Note   string `json:"note"`
}

// ImportScanOptions 控制扫描范围：Auto 自动扫描本机已知客户端；Paths 是手动指定的文件或文件夹。
type ImportScanOptions struct {
	Auto  bool     `json:"auto"`
	Paths []string `json:"paths"`
}

type ImportScanResult struct {
	Candidates []ImportCandidate `json:"candidates"`
	Scanned    []string          `json:"scanned"`
	Warnings   []string          `json:"warnings"`
}

type ImportResult struct {
	Imported int      `json:"imported"`
	Skipped  int      `json:"skipped"`
	Errors   []string `json:"errors"`
}

type importEntry struct {
	Name    string
	Host    string
	Port    int
	User    string
	Proto   string
	KeyPath string
	Note    string
}

type rawImport struct {
	Source string
	Path   string
	Entry  importEntry
}

type importCollector struct {
	raw      []rawImport
	scanned  []string
	warnings []string
	seen     map[string]bool
	warned   map[string]bool
}

func (c *importCollector) markScanned(source, path string) {
	label := importSourceLabels[source]
	if label == "" {
		label = source
	}
	line := label + "：" + path
	for _, s := range c.scanned {
		if s == line {
			return
		}
	}
	c.scanned = append(c.scanned, line)
}

func (c *importCollector) add(source, path string, entries ...importEntry) {
	key := strings.ToLower(source + "|" + filepath.Clean(path))
	if c.seen == nil {
		c.seen = map[string]bool{}
	}
	if c.seen[key] {
		return
	}
	c.seen[key] = true
	c.markScanned(source, path)
	for _, e := range entries {
		c.raw = append(c.raw, rawImport{Source: source, Path: path, Entry: e})
	}
}

func (c *importCollector) warnf(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	if c.warned == nil {
		c.warned = map[string]bool{}
	}
	if c.warned[msg] {
		return
	}
	c.warned[msg] = true
	c.warnings = append(c.warnings, msg)
}

/* ---------------- App 接口 ---------------- */

// ScanImports 扫描可导入的会话（只读）。
func (a *App) ScanImports(opts ImportScanOptions) (ImportScanResult, error) {
	col := &importCollector{}
	if opts.Auto {
		scanAutoImportSources(col)
	}
	for _, p := range opts.Paths {
		if err := scanImportPathInto(col, p); err != nil {
			return ImportScanResult{}, err
		}
	}
	var existing []store.SessionView
	if a.store != nil {
		existing = a.store.Sessions()
	}
	return finalizeImportScan(col.raw, existing, col.scanned, col.warnings), nil
}

// ChooseImportFile / ChooseImportDir 打开系统选择框，供手动指定要扫描的会话文件或目录。
func (a *App) ChooseImportFile() (string, error) {
	if a.ctx == nil {
		return "", errors.New("窗口尚未就绪")
	}
	home, _ := os.UserHomeDir()
	return runtime.OpenFileDialog(a.ctx, runtime.OpenDialogOptions{
		Title:            "选择要扫描的会话文件（ishellpro.db / .xsh / MobaXterm.ini / .mxtsessions / .ssh/config / .ini）",
		DefaultDirectory: home,
	})
}

func (a *App) ChooseImportDir() (string, error) {
	if a.ctx == nil {
		return "", errors.New("窗口尚未就绪")
	}
	home, _ := os.UserHomeDir()
	return runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{
		Title:            "选择要扫描的文件夹（例如 Xshell 的 Sessions 目录）",
		DefaultDirectory: home,
	})
}

// ImportSessions 把选中的候选会话保存到 EmTerm。后端会重新校验并去重，默认放到未分组。
func (a *App) ImportSessions(items []ImportCandidate) (ImportResult, error) {
	res := ImportResult{Errors: []string{}}
	if a.store == nil {
		return res, errors.New("配置未加载")
	}
	if len(items) == 0 {
		return res, nil
	}

	existing := a.store.Sessions()
	seen := map[string]bool{}
	usedColors := make([]string, 0, len(existing))
	for _, s := range existing {
		if s.Kind != store.KindDesktop {
			seen[importDedupKey(s.Host, s.Port, s.User)] = true
		}
		usedColors = append(usedColors, s.Color)
	}
	autoColor := !a.store.Settings().DisableAutoColor

	for _, it := range items {
		host := strings.TrimSpace(it.Host)
		display := sanitizeImportName(it.Name, host)
		if host == "" || len(host) > 255 || strings.ContainsAny(host, " \t\r\n/\\\"'") {
			res.Errors = append(res.Errors, fmt.Sprintf("%s：主机地址无效，已跳过", display))
			continue
		}
		user := strings.TrimSpace(it.User)
		if user == "" {
			user = "root"
		}
		if len(user) > 128 || strings.ContainsAny(user, " \t\r\n") {
			res.Errors = append(res.Errors, fmt.Sprintf("%s：用户名无效，已跳过", display))
			continue
		}
		port := it.Port
		if port <= 0 || port > 65535 {
			port = 22
		}

		dk := importDedupKey(host, port, user)
		if seen[dk] {
			res.Skipped++
			continue
		}

		auth := store.AuthPassword
		keyPath := ""
		if kp := resolveImportKeyPath(it.KeyPath); kp != "" {
			auth = store.AuthKey
			keyPath = kp
		}

		color := ""
		if autoColor {
			color = importPickColor(usedColors)
		}
		_, err := a.store.Save(store.SessionInput{
			Kind:    store.KindSSH,
			Name:    display,
			Group:   "",
			Host:    host,
			Port:    port,
			User:    user,
			Auth:    auth,
			KeyPath: keyPath,
			Color:   color,
		})
		if err != nil {
			res.Errors = append(res.Errors, fmt.Sprintf("%s：%v", display, err))
			continue
		}
		seen[dk] = true
		usedColors = append(usedColors, color)
		res.Imported++
	}
	return res, nil
}

var importColors = []string{"#5b9dff", "#c792ea", "#5fd7d7", "#f78fb3", "#8b93a7", "#94a3ff"}

// importPickColor 挑一个当前用得最少的标记颜色（与新建会话的自动配色保持一致）。
func importPickColor(used []string) string {
	best := importColors[0]
	bestN := -1
	for _, c := range importColors {
		n := 0
		for _, u := range used {
			if strings.EqualFold(strings.TrimSpace(u), c) {
				n++
			}
		}
		if bestN < 0 || n < bestN {
			bestN = n
			best = c
		}
	}
	return best
}

// importDedupKey 判断“同一个会话”的键：同一个用户 + 主机 + 端口。
func importDedupKey(host string, port int, user string) string {
	u := strings.ToLower(strings.TrimSpace(user))
	if u == "" {
		u = "root"
	}
	h := strings.ToLower(strings.TrimSpace(host))
	if port <= 0 || port > 65535 {
		port = 22
	}
	return u + "@" + h + ":" + strconv.Itoa(port)
}

func sanitizeImportName(name, host string) string {
	s := strings.TrimSpace(name)
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
	if s == "" {
		s = strings.TrimSpace(host)
	}
	if utf8.RuneCountInString(s) > 80 {
		s = string([]rune(s)[:80])
	}
	if s == "" {
		s = "未命名会话"
	}
	return s
}

func appendImportNote(note, extra string) string {
	extra = strings.TrimSpace(extra)
	if extra == "" {
		return note
	}
	if note == "" {
		return extra
	}
	return note + "；" + extra
}

// finalizeImportScan 统一做字段清理、去重标记：与 EmTerm 已有会话相同 → exists；
// 与本次扫描里前面出现过的相同 → duplicate。候选按客户端来源固定顺序排列，结果可复现。
func finalizeImportScan(raw []rawImport, existing []store.SessionView, scanned, warnings []string) ImportScanResult {
	res := ImportScanResult{
		Candidates: []ImportCandidate{},
		Scanned:    scanned,
		Warnings:   warnings,
	}
	if len(raw) > 1 {
		sorted := append([]rawImport(nil), raw...)
		sort.SliceStable(sorted, func(i, j int) bool {
			ri, rj := importSourceRank(sorted[i].Source), importSourceRank(sorted[j].Source)
			if ri != rj {
				return ri < rj
			}
			pi, pj := strings.ToLower(filepath.Clean(sorted[i].Path)), strings.ToLower(filepath.Clean(sorted[j].Path))
			return pi < pj
		})
		raw = sorted
	}
	if res.Scanned == nil {
		res.Scanned = []string{}
	}
	if res.Warnings == nil {
		res.Warnings = []string{}
	}
	existingKeys := map[string]bool{}
	for _, s := range existing {
		if s.Kind == store.KindDesktop {
			continue
		}
		existingKeys[importDedupKey(s.Host, s.Port, s.User)] = true
	}
	seen := map[string]bool{}
	for i, rw := range raw {
		e := rw.Entry
		host := strings.TrimSpace(e.Host)
		user := strings.TrimSpace(e.User)
		if user == "" {
			user = "root"
		}
		port := e.Port
		if port <= 0 || port > 65535 {
			port = 22
		}
		keyPath := resolveImportKeyPath(e.KeyPath)
		auth := store.AuthPassword
		if keyPath != "" {
			auth = store.AuthKey
		}
		label := importSourceLabels[rw.Source]
		if label == "" {
			label = rw.Source
		}
		c := ImportCandidate{
			Key:         fmt.Sprintf("%s-%d-%s", rw.Source, i, rw.Path),
			Source:      rw.Source,
			SourceLabel: label,
			SourcePath:  rw.Path,
			Name:        sanitizeImportName(e.Name, host),
			Host:        host,
			Port:        port,
			User:        user,
			Auth:        auth,
			KeyPath:     keyPath,
			Status:      importStatusNew,
			Note:        strings.TrimSpace(e.Note),
		}
		proto := strings.ToUpper(strings.TrimSpace(e.Proto))
		if host == "" || (proto != "" && !strings.HasPrefix(proto, "SSH")) {
			c.Status = importStatusUnsupported
			if c.Note == "" {
				if host == "" {
					c.Note = "缺少主机地址，未导入"
				} else {
					c.Note = "不是 SSH 协议（" + proto + "），未导入"
				}
			}
		} else {
			dk := importDedupKey(host, port, user)
			switch {
			case existingKeys[dk]:
				c.Status = importStatusExists
			case seen[dk]:
				c.Status = importStatusDuplicate
			default:
				seen[dk] = true
			}
			if c.Note == "" && c.Status == importStatusExists {
				c.Note = "EmTerm 里已有相同会话（同一用户/主机/端口），跳过"
			}
			if c.Note == "" && c.Status == importStatusDuplicate {
				c.Note = "与本次扫描到的另一条会话重复（同一用户/主机/端口），跳过"
			}
		}
		res.Candidates = append(res.Candidates, c)
	}
	return res
}

/* ---------------- 自动扫描本机客户端 ---------------- */

func importFileExists(p string) bool {
	p = strings.TrimSpace(p)
	if p == "" {
		return false
	}
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func importDirExists(p string) bool {
	p = strings.TrimSpace(p)
	if p == "" {
		return false
	}
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func existingImportDirs(dirs []string) []string {
	out := make([]string, 0, len(dirs))
	seen := map[string]bool{}
	for _, d := range dirs {
		if strings.TrimSpace(d) == "" || !importDirExists(d) {
			continue
		}
		k := strings.ToLower(filepath.Clean(d))
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, d)
	}
	return out
}

func scanAutoImportSources(col *importCollector) {
	appData := strings.TrimSpace(os.Getenv("APPDATA"))
	localAppData := strings.TrimSpace(os.Getenv("LOCALAPPDATA"))
	home, _ := os.UserHomeDir()
	docs := strings.TrimSpace(documentsDir())

	// iShellPro：%APPDATA%\cc.ishell.pro*（含 beta 目录），只找其中的 ishellpro.db，不扫备份文件
	if appData != "" {
		if ents, err := os.ReadDir(appData); err == nil {
			for _, ent := range ents {
				if !ent.IsDir() || !strings.HasPrefix(strings.ToLower(ent.Name()), "cc.ishell.pro") {
					continue
				}
				db := filepath.Join(appData, ent.Name(), "ishellpro.db")
				if importFileExists(db) {
					scanIShellProDBFile(col, db)
				}
			}
		}
	}

	// Xshell：%APPDATA%\NetSarang 与 文档\NetSarang Computer\<版本>\Xshell\Sessions
	xshellRoots := []string{}
	if appData != "" {
		xshellRoots = append(xshellRoots, filepath.Join(appData, "NetSarang"))
	}
	if docs != "" {
		xshellRoots = append(xshellRoots, filepath.Join(docs, "NetSarang Computer"))
	}
	if home != "" {
		xshellRoots = append(xshellRoots, filepath.Join(home, "Documents", "NetSarang Computer"))
	}
	for _, root := range existingImportDirs(xshellRoots) {
		_, _ = scanImportDir(col, root)
	}

	// MobaXterm：MobaXterm.ini（%APPDATA% / 文档 / %LOCALAPPDATA%）+ 注册表
	mobaFiles := []string{}
	if appData != "" {
		mobaFiles = append(mobaFiles, filepath.Join(appData, "MobaXterm", "MobaXterm.ini"))
	}
	if docs != "" {
		mobaFiles = append(mobaFiles, filepath.Join(docs, "MobaXterm", "MobaXterm.ini"))
	}
	if home != "" {
		mobaFiles = append(mobaFiles, filepath.Join(home, "Documents", "MobaXterm", "MobaXterm.ini"))
	}
	if localAppData != "" {
		mobaFiles = append(mobaFiles, filepath.Join(localAppData, "MobaXterm", "MobaXterm.ini"))
	}
	seenFile := map[string]bool{}
	for _, f := range mobaFiles {
		k := strings.ToLower(filepath.Clean(f))
		if seenFile[k] {
			continue
		}
		seenFile[k] = true
		if importFileExists(f) {
			scanMobaXtermFile(col, f)
		}
	}
	scanMobaXtermRegistry(col)

	// OpenSSH：~/.ssh/config
	if home != "" {
		cfg := filepath.Join(home, ".ssh", "config")
		if importFileExists(cfg) {
			data, err := readImportTextFile(cfg)
			if err != nil {
				col.warnf("读取 OpenSSH 配置失败（%s）：%v", cfg, err)
			} else {
				col.add(importSourceOpenSSH, cfg, parseOpenSSHConfig(data)...)
			}
		}
	}

	// SecureCRT：%APPDATA%\VanDyke\Config\Sessions（及文档下同名目录）
	for _, dir := range existingImportDirs([]string{
		filepath.Join(appData, "VanDyke", "Config", "Sessions"),
		filepath.Join(docs, "VanDyke", "Config", "Sessions"),
	}) {
		_, _ = scanImportDir(col, dir)
	}
}

/* ---------------- 手动指定路径 ---------------- */

func scanImportPathInto(col *importCollector, rawPath string) error {
	p := strings.TrimSpace(rawPath)
	p = strings.Trim(p, `"'`)
	if p == "" {
		return errors.New("请填写要扫描的文件或文件夹路径")
	}
	p = os.ExpandEnv(p)
	if strings.HasPrefix(p, "~") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			p = filepath.Join(home, strings.TrimLeft(p[1:], `\/`))
		}
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	st, err := os.Stat(p)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("路径不存在：%s", p)
		}
		return fmt.Errorf("无法访问路径 %s：%v", p, err)
	}
	if st.IsDir() {
		before := len(col.warnings)
		n, err := scanImportDir(col, p)
		if err != nil {
			return err
		}
		if n == 0 && len(col.warnings) == before {
			col.warnf("在 %s 中没有找到可导入的会话文件", p)
		}
		return nil
	}
	if err := scanImportFile(col, p); err != nil {
		return err
	}
	return nil
}

// scanImportDir 遍历目录里的会话文件（有深度和文件数上限，避免误选大目录时卡住）。
func scanImportDir(col *importCollector, root string) (int, error) {
	const maxDepth = 8
	const maxFiles = 5000
	root = filepath.Clean(root)
	matched := 0
	visited := 0
	var walkErr error
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if walkErr == nil {
				walkErr = err
			}
			if d != nil && d.IsDir() && path != root {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			name := strings.ToLower(d.Name())
			if path != root && (name == ".git" || name == "node_modules" || name == "plugins" || name == "backup" || name == "backups") {
				return fs.SkipDir
			}
			rel, rerr := filepath.Rel(root, path)
			if rerr == nil && rel != "." && strings.Count(rel, string(os.PathSeparator))+1 > maxDepth {
				return fs.SkipDir
			}
			return nil
		}
		visited++
		if visited > maxFiles {
			return fs.SkipAll
		}
		if handleImportCandidateFile(col, path) {
			matched++
		}
		return nil
	})
	if err != nil {
		return matched, err
	}
	if walkErr != nil && matched == 0 && visited == 0 {
		return matched, walkErr
	}
	return matched, nil
}

// handleImportCandidateFile 按文件名/扩展名识别目录中的一个文件并解析；返回是否当成会话文件处理。
func handleImportCandidateFile(col *importCollector, path string) bool {
	base := strings.ToLower(filepath.Base(path))
	ext := strings.ToLower(filepath.Ext(path))
	switch {
	case base == "ishellpro.db":
		scanIShellProDBFile(col, path)
		return true
	case ext == ".xsh":
		scanXshellFile(col, path)
		return true
	case ext == ".mxtsessions" || base == "mobaxterm.ini":
		scanMobaXtermFile(col, path)
		return true
	case base == "config" && strings.EqualFold(filepath.Base(filepath.Dir(path)), ".ssh"):
		data, err := readImportTextFile(path)
		if err != nil {
			col.warnf("读取 OpenSSH 配置失败（%s）：%v", path, err)
			return true
		}
		col.add(importSourceOpenSSH, path, parseOpenSSHConfig(data)...)
		return true
	case ext == ".ini":
		data, err := readImportTextFile(path)
		if err != nil {
			return false
		}
		if looksLikeSecureCRTIni(decodeImportText(data)) {
			col.add(importSourceSecureCRT, path, parseSecureCRTIni(path, data)...)
			return true
		}
	}
	return false
}

// scanImportFile 解析手动指定的单个文件：按文件名、扩展名和内容嗅探来源。
func scanImportFile(col *importCollector, path string) error {
	base := strings.ToLower(filepath.Base(path))
	ext := strings.ToLower(filepath.Ext(path))

	if base == "ishellpro.db" || ext == ".db" || ext == ".sqlite" || ext == ".sqlite3" {
		if isSQLiteFile(path) {
			entries, err := parseIShellProDB(path)
			if err != nil {
				return fmt.Errorf("读取 iShellPro 数据库失败：%v", err)
			}
			col.add(importSourceIShellPro, path, entries...)
			return nil
		}
	}
	if ext == ".xsh" {
		scanXshellFile(col, path)
		return nil
	}
	if ext == ".mxtsessions" || base == "mobaxterm.ini" {
		scanMobaXtermFile(col, path)
		return nil
	}

	data, err := readImportTextFile(path)
	if err != nil {
		return fmt.Errorf("读取文件失败：%v", err)
	}
	text := decodeImportText(data)
	lower := strings.ToLower(text)

	if strings.Contains(lower, "[bookmarks]") || strings.Contains(lower, "[bookmarks_") || strings.Contains(lower, "#109#0%") {
		entries := parseMobaIni(data)
		if len(entries) == 0 {
			entries = parseMobaLoose(text)
		}
		col.add(importSourceMoba, path, entries...)
		return nil
	}
	if looksLikeSecureCRTIni(text) {
		col.add(importSourceSecureCRT, path, parseSecureCRTIni(path, data)...)
		return nil
	}
	if base == "config" || strings.HasPrefix(lower, "host ") || strings.Contains(lower, "\nhost ") || strings.Contains(lower, "\nignoreunknown ") {
		entries := parseOpenSSHConfig(data)
		if len(entries) > 0 {
			col.add(importSourceOpenSSH, path, entries...)
			return nil
		}
	}
	if strings.Contains(lower, "[connection]") && strings.Contains(lower, "host=") {
		col.add(importSourceXshell, path, parseXshellContent(path, data)...)
		return nil
	}
	return errors.New("无法识别这个文件的格式（支持 ishellpro.db、Xshell .xsh、MobaXterm.ini / .mxtsessions、OpenSSH config、SecureCRT .ini）")
}

func readImportTextFile(path string) ([]byte, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if st.IsDir() {
		return nil, errors.New("这是一个文件夹")
	}
	if st.Size() > 8<<20 {
		return nil, errors.New("文件过大（超过 8 MB），不是会话配置文件")
	}
	return os.ReadFile(path)
}

func isSQLiteFile(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, 16)
	if _, err := io.ReadFull(f, head); err != nil {
		return false
	}
	return bytes.Equal(head, []byte("SQLite format 3\x00"))
}

/* ---------------- iShellPro（SQLite，只读副本） ---------------- */

func scanIShellProDBFile(col *importCollector, path string) {
	entries, err := parseIShellProDB(path)
	if err != nil {
		col.warnf("读取 iShellPro 数据库失败（%s）：%v", path, err)
		return
	}
	col.add(importSourceIShellPro, path, entries...)
}

// parseIShellProDB 把数据库（连同 -wal / -shm）复制到临时目录再查询，完全不打开源文件。
func parseIShellProDB(dbPath string) ([]importEntry, error) {
	tmp, err := os.MkdirTemp("", "emterm-import-db-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)

	dst := filepath.Join(tmp, "ishellpro.db")
	if err := copyImportFile(dbPath, dst); err != nil {
		return nil, fmt.Errorf("复制数据库失败: %w", err)
	}
	// 只复制 -wal（让 SQLite 在临时副本上自行重建索引）；不复制 -shm，避免带上源进程的共享内存/锁状态。
	if st, serr := os.Stat(dbPath + "-wal"); serr == nil && !st.IsDir() {
		if cerr := copyImportFile(dbPath+"-wal", dst+"-wal"); cerr != nil {
			return nil, fmt.Errorf("复制 -wal 失败: %w", cerr)
		}
	}

	db, err := sql.Open("sqlite", dst)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	var hasHosts int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'hosts'`).Scan(&hasHosts); err != nil {
		return nil, fmt.Errorf("不是有效的 iShellPro 数据库: %w", err)
	}
	if hasHosts == 0 {
		return nil, errors.New("数据库中没有 hosts 表，不是 iShellPro 会话库")
	}

	cols, err := sqliteTableColumns(db, "hosts")
	if err != nil {
		return nil, err
	}
	if !cols["ip"] || !cols["name"] {
		return nil, errors.New("hosts 表缺少必要字段")
	}
	want := []string{"name", "protocol", "ip", "port", "username", "auth_method"}
	sel := make([]string, 0, len(want))
	quoted := make([]string, 0, len(want))
	index := map[string]int{}
	for _, w := range want {
		if !cols[w] {
			continue
		}
		index[w] = len(sel)
		sel = append(sel, w)
		quoted = append(quoted, `"`+w+`"`)
	}
	rows, err := db.Query(`SELECT ` + strings.Join(quoted, ", ") + ` FROM hosts`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []importEntry
	for rows.Next() {
		vals := make([]any, len(sel))
		ptrs := make([]any, len(sel))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		get := func(name string) string {
			i, ok := index[name]
			if !ok {
				return ""
			}
			return dbValueString(vals[i])
		}
		host := strings.TrimSpace(get("ip"))
		if host == "" {
			continue
		}
		proto := strings.ToUpper(strings.TrimSpace(get("protocol")))
		if proto == "" {
			proto = "SSH"
		}
		port, _ := strconv.Atoi(strings.TrimSpace(get("port")))
		e := importEntry{
			Name:  get("name"),
			Host:  host,
			Port:  port,
			User:  get("username"),
			Proto: proto,
		}
		if strings.EqualFold(strings.TrimSpace(get("auth_method")), "KEY") {
			e.Note = "源会话使用密钥认证，密钥未导入；导入后请编辑会话指定私钥或用密码登录"
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func sqliteTableColumns(db *sql.DB, table string) (map[string]bool, error) {
	rows, err := db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols := map[string]bool{}
	for rows.Next() {
		var cid, notnull, pk int
		var name, ctype string
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return nil, err
		}
		cols[strings.ToLower(name)] = true
	}
	return cols, rows.Err()
}

func dbValueString(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case []byte:
		return string(t)
	case int64:
		return strconv.FormatInt(t, 10)
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case bool:
		if t {
			return "1"
		}
		return "0"
	default:
		return fmt.Sprint(t)
	}
}

func copyImportFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

/* ---------------- 文本解码（UTF-8 / UTF-16LE / UTF-16BE） ---------------- */

func decodeImportText(data []byte) string {
	if len(data) >= 2 {
		if data[0] == 0xFF && data[1] == 0xFE {
			return decodeImportUTF16(data[2:], binary.LittleEndian)
		}
		if data[0] == 0xFE && data[1] == 0xFF {
			return decodeImportUTF16(data[2:], binary.BigEndian)
		}
	}
	if len(data) >= 3 && data[0] == 0xEF && data[1] == 0xBB && data[2] == 0xBF {
		data = data[3:]
	}
	// 没有 BOM 的 UTF-16LE：ASCII 字符后面跟着 0 字节
	if len(data) >= 4 && data[0] != 0 && data[1] == 0 && bytes.IndexByte(data, 0) >= 0 {
		return decodeImportUTF16(data, binary.LittleEndian)
	}
	return string(data)
}

func decodeImportUTF16(b []byte, order binary.ByteOrder) string {
	if len(b)%2 == 1 {
		b = b[:len(b)-1]
	}
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = order.Uint16(b[i*2:])
	}
	return string(utf16.Decode(u))
}

/* ---------------- Xshell .xsh ---------------- */

func scanXshellFile(col *importCollector, path string) {
	data, err := readImportTextFile(path)
	if err != nil {
		col.warnf("读取 Xshell 会话失败（%s）：%v", path, err)
		return
	}
	col.add(importSourceXshell, path, parseXshellContent(path, data)...)
}

var importSkipKeys = map[string]bool{
	"subrep": true, "imgnum": true, "imgqnum": true,
}

// parseXshellContent 解析 Xshell 的 .xsh：本质是 INI 风格文本（常为 UTF-16LE）。
// 会话名取文件名；密码/口令是 ENC 加密值，不导入。
func parseXshellContent(path string, data []byte) []importEntry {
	text := decodeImportText(data)
	name := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	e := importEntry{Name: name, Proto: "SSH"}
	protoSet := false
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" || strings.HasPrefix(line, "[") || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		eq := strings.Index(line, "=")
		if eq <= 0 {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(line[:eq]))
		v := strings.TrimSpace(line[eq+1:])
		switch k {
		case "host":
			if e.Host == "" {
				e.Host = strings.Trim(v, `"'`)
			}
		case "port":
			if e.Port == 0 {
				e.Port, _ = strconv.Atoi(strings.Trim(v, `"'`))
			}
		case "protocol":
			if v != "" && !protoSet {
				e.Proto = v
				protoSet = true
			}
		case "username", "user":
			if e.User == "" {
				e.User = v
			}
		case "publickeyfile":
			if e.KeyPath == "" && v != "" {
				e.KeyPath = v
			}
		case "proxyenabled":
			if strings.EqualFold(v, "1") || strings.EqualFold(v, "true") {
				e.Note = appendImportNote(e.Note, "源会话使用了代理/跳板，代理配置未导入")
			}
		}
	}
	if strings.TrimSpace(e.Host) == "" {
		return nil
	}
	if strings.TrimSpace(e.Proto) == "" {
		e.Proto = "SSH"
	}
	return []importEntry{e}
}

/* ---------------- MobaXterm ---------------- */

func scanMobaXtermFile(col *importCollector, path string) {
	data, err := readImportTextFile(path)
	if err != nil {
		col.warnf("读取 MobaXterm 会话失败（%s）：%v", path, err)
		return
	}
	col.add(importSourceMoba, path, parseMobaIni(data)...)
}

// parseMobaIni 解析 [Bookmarks] / [Bookmarks_N] 里的书签：
// 名称=#109#0%host%port%user%...；SubRep 是源客户端的分组，按需求忽略（导入后放未分组）。
func parseMobaIni(data []byte) []importEntry {
	text := decodeImportText(data)
	var out []importEntry
	inBookmarks := false
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" || strings.HasPrefix(line, ";") || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			sec := strings.ToLower(strings.TrimSpace(line[1 : len(line)-1]))
			inBookmarks = sec == "bookmarks" || strings.HasPrefix(sec, "bookmarks_")
			continue
		}
		if !inBookmarks {
			continue
		}
		eq := strings.Index(line, "=")
		if eq <= 0 {
			continue
		}
		name := strings.TrimSpace(line[:eq])
		if importSkipKeys[strings.ToLower(name)] {
			continue
		}
		if e, ok := parseMobaBookmark(name, line[eq+1:]); ok {
			out = append(out, e)
		}
	}
	return out
}

// parseMobaLoose 解析没有节头的书签文本（如注册表值里按行存的 name=#109#0%...）。
func parseMobaLoose(text string) []importEntry {
	var out []importEntry
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" || strings.HasPrefix(line, "[") || !strings.Contains(line, "#109#0%") {
			continue
		}
		eq := strings.Index(line, "=")
		if eq <= 0 {
			continue
		}
		name := strings.TrimSpace(line[:eq])
		if importSkipKeys[strings.ToLower(name)] {
			continue
		}
		if e, ok := parseMobaBookmark(name, line[eq+1:]); ok {
			out = append(out, e)
		}
	}
	return out
}

func parseMobaBookmark(name, val string) (importEntry, bool) {
	v := strings.TrimSpace(val)
	const prefix = "#109#0%"
	if !strings.HasPrefix(v, prefix) {
		return importEntry{}, false
	}
	// 格式：#109#0%host%port%user%...
	rest := strings.TrimPrefix(v, prefix)
	parts := strings.Split(rest, "%")
	if len(parts) < 3 {
		return importEntry{}, false
	}
	host := strings.TrimSpace(parts[0])
	if host == "" {
		return importEntry{}, false
	}
	port, _ := strconv.Atoi(strings.TrimSpace(parts[1]))
	user := strings.TrimSpace(parts[2])
	return importEntry{Name: strings.TrimSpace(name), Host: host, Port: port, User: user, Proto: "SSH"}, true
}

// scanMobaXtermRegistry：安装版 MobaXterm 在没有 MobaXterm.ini 时把书签存在注册表里。
func scanMobaXtermRegistry(col *importCollector) {
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Mobatek\MobaXterm`, registry.READ)
	if err != nil {
		return
	}
	defer k.Close()
	names, err := k.ReadValueNames(0)
	if err != nil || len(names) == 0 {
		return
	}
	sort.Strings(names)
	for _, name := range names {
		v, _, gerr := k.GetStringValue(name)
		if gerr != nil || strings.TrimSpace(v) == "" {
			continue
		}
		if !strings.Contains(v, "#109#0%") && !strings.Contains(strings.ToLower(v), "[bookmarks") {
			continue
		}
		data := []byte(v)
		entries := parseMobaIni(data)
		if len(entries) == 0 {
			entries = parseMobaLoose(v)
		}
		if len(entries) > 0 {
			col.add(importSourceMoba, "HKCU\\Software\\Mobatek\\MobaXterm\\"+name, entries...)
		}
	}
}

/* ---------------- OpenSSH ~/.ssh/config ---------------- */

func splitImportTokens(line string) []string {
	var out []string
	var cur strings.Builder
	inQuote := false
	has := false
	for _, r := range line {
		switch {
		case r == '"':
			inQuote = !inQuote
			has = true
		case (r == ' ' || r == '\t') && !inQuote:
			if has {
				out = append(out, cur.String())
				cur.Reset()
				has = false
			}
		default:
			cur.WriteRune(r)
			has = true
		}
	}
	if has {
		out = append(out, cur.String())
	}
	return out
}

func parseOpenSSHConfig(data []byte) []importEntry {
	text := decodeImportText(data)
	var out []importEntry
	var cur *importEntry
	var alias string

	flush := func() {
		if cur == nil {
			return
		}
		if alias == "" {
			cur = nil
			return
		}
		cur.Name = alias
		if strings.TrimSpace(cur.Host) == "" {
			cur.Host = alias
		}
		if cur.Port <= 0 {
			cur.Port = 22
		}
		cur.Proto = "SSH"
		out = append(out, *cur)
		cur = nil
		alias = ""
	}

	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		toks := splitImportTokens(line)
		if len(toks) == 0 {
			continue
		}
		key := strings.ToLower(toks[0])
		vals := toks[1:]
		if k, v, ok := strings.Cut(toks[0], "="); ok {
			key = strings.ToLower(k)
			vals = append([]string{v}, vals...)
		}
		switch key {
		case "host":
			flush()
			alias = ""
			for _, v := range vals {
				if v != "" && !strings.ContainsAny(v, "*?[]!%") {
					alias = v
					break
				}
			}
			if alias != "" {
				cur = &importEntry{Proto: "SSH"}
			} else {
				cur = nil
			}
		case "match":
			flush()
		case "hostname":
			if cur != nil && cur.Host == "" && len(vals) > 0 {
				cur.Host = vals[0]
			}
		case "port":
			if cur != nil && len(vals) > 0 {
				if n, err := strconv.Atoi(vals[0]); err == nil {
					cur.Port = n
				}
			}
		case "user":
			if cur != nil && cur.User == "" && len(vals) > 0 {
				cur.User = vals[0]
			}
		case "identityfile":
			if cur != nil && cur.KeyPath == "" && len(vals) > 0 {
				cur.KeyPath = vals[0]
			}
		}
	}
	flush()
	return out
}

/* ---------------- SecureCRT ---------------- */

func looksLikeSecureCRTIni(text string) bool {
	l := strings.ToLower(text)
	if strings.Contains(l, `s:"hostname"`) {
		return true
	}
	return strings.Contains(l, "protocol name") && strings.Contains(l, "hostname")
}

func cleanSecureCRTKey(raw string) string {
	k := strings.TrimSpace(raw)
	if len(k) >= 2 && k[1] == ':' {
		k = strings.TrimSpace(k[2:])
	}
	k = strings.Trim(strings.TrimSpace(k), `"`)
	return strings.TrimSpace(k)
}

func parseSecureCRTPort(raw string) int {
	v := strings.Trim(strings.TrimSpace(raw), `"`)
	if v == "" {
		return 22
	}
	base := 10
	if strings.ContainsAny(v, "abcdefABCDEF") || (len(v) >= 5 && strings.TrimLeft(v, "0") != v) {
		base = 16
	}
	n, err := strconv.ParseInt(v, base, 32)
	if err != nil || n <= 0 || n > 65535 {
		return 22
	}
	return int(n)
}

func parseSecureCRTIni(path string, data []byte) []importEntry {
	text := decodeImportText(data)
	var proto, host, user, portRaw, keyRaw string
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") || strings.HasPrefix(line, "[") {
			continue
		}
		eq := strings.Index(line, "=")
		if eq <= 0 {
			continue
		}
		key := cleanSecureCRTKey(line[:eq])
		val := strings.Trim(strings.TrimSpace(line[eq+1:]), `"`)
		switch strings.ToLower(key) {
		case "protocol name":
			proto = val
		case "hostname":
			if host == "" {
				host = strings.TrimSpace(val)
			}
		case "username":
			if user == "" {
				user = strings.TrimSpace(val)
			}
		case "port":
			if portRaw == "" {
				portRaw = val
			}
		case "identity filename", "identity filename v2":
			if keyRaw == "" && val != "" {
				keyRaw = val
			}
		}
	}
	if strings.TrimSpace(host) == "" {
		return nil
	}
	e := importEntry{
		Name:    strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)),
		Host:    strings.TrimSpace(host),
		Port:    parseSecureCRTPort(portRaw),
		User:    strings.TrimSpace(user),
		Proto:   "SSH",
		KeyPath: strings.TrimSpace(keyRaw),
	}
	if p := strings.ToUpper(strings.TrimSpace(proto)); p != "" && !strings.HasPrefix(p, "SSH") {
		e.Proto = p
	}
	return []importEntry{e}
}

/* ---------------- 私钥路径 / 校验 ---------------- */

// resolveImportKeyPath 清理源客户端里的私钥路径（~、%USERPROFILE%、环境变量等），
// 只有本机确实存在该文件时才沿用；否则不导入路径（需要用户之后自己指定）。
func resolveImportKeyPath(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.Trim(s, `"'`)
	if s == "" {
		return ""
	}
	home, _ := os.UserHomeDir()
	if home != "" {
		s = strings.ReplaceAll(s, "%USERPROFILE%", home)
		s = strings.ReplaceAll(s, "%userprofile%", home)
	}
	s = os.ExpandEnv(s)
	if strings.HasPrefix(s, "~") {
		if home != "" {
			s = filepath.Join(home, strings.TrimLeft(s[1:], `\/`))
		}
	}
	if s == "" {
		return ""
	}
	if !filepath.IsAbs(s) {
		return ""
	}
	s = filepath.Clean(s)
	if !importFileExists(s) {
		return ""
	}
	return s
}
