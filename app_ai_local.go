package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unsafe"

	"github.com/wailsapp/wails/v2/pkg/runtime"
	"golang.org/x/sys/windows/registry"

	"emterm/internal/sshx"
)

const aiLocalOutputSubdir = "EmTerm"

// normalizeAIFileMode 统一 AI 生成文件位置设置：auto 智能判断 / local 总是本机 / remote 总是服务器。
func normalizeAIFileMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "local", "remote", "auto":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return "auto"
	}
}

// documentsDir 取 Windows 的「文档」目录（优先读用户 Shell Folders，兼容 OneDrive 重定向）。
func documentsDir() string {
	home, _ := os.UserHomeDir()
	docs := ""
	if k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Explorer\User Shell Folders`, registry.QUERY_VALUE); err == nil {
		defer k.Close()
		if v, _, err := k.GetStringValue("Personal"); err == nil && strings.TrimSpace(v) != "" {
			v = strings.TrimSpace(v)
			if expanded, xerr := registry.ExpandString(v); xerr == nil && expanded != "" {
				v = expanded
			}
			if filepath.IsAbs(v) {
				docs = v
			}
		}
	}
	if strings.TrimSpace(docs) == "" {
		if home != "" {
			docs = filepath.Join(home, "Documents")
		}
	}
	return docs
}

// defaultAILocalOutputDir 返回 AI 生成文件的本机默认目录：文档\EmTerm。
func defaultAILocalOutputDir() (string, error) {
	docs := documentsDir()
	if strings.TrimSpace(docs) == "" {
		return "", errors.New("找不到本机「文档」目录，无法保存 AI 生成的文件")
	}
	return filepath.Join(docs, aiLocalOutputSubdir), nil
}

// aiLocalDirHook 只给测试用：替换本机默认输出目录。
var aiLocalDirHook func() (string, error)

// aiLocalNowHook 只给测试用：替换文件名时间戳使用的当前时间。
var aiLocalNowHook func() time.Time

func aiLocalNow() time.Time {
	if aiLocalNowHook != nil {
		return aiLocalNowHook()
	}
	return time.Now()
}

func aiLocalOutputDir() (string, error) {
	if aiLocalDirHook != nil {
		return aiLocalDirHook()
	}
	return defaultAILocalOutputDir()
}

// aiTargetHost 取本次导出文件对应的目标主机：优先当前终端会话的 Host，
// 没有常驻连接（例如只在本机生成文件或测试）时从终端上下文的「连接地址：user@host:port」兜底解析。
func (a *App) aiTargetHost(termID, contextText string) string {
	if e := a.entry(strings.TrimSpace(termID)); e != nil && e.SessionID != "" && a.store != nil {
		if s, err := a.store.Session(e.SessionID); err == nil {
			if h := strings.TrimSpace(s.Host); h != "" {
				return h
			}
		}
	}
	return parseHostFromContext(contextText)
}

// parseHostFromContext 从「连接地址：user@host:port」这类上下文行里取主机名/IP。
func parseHostFromContext(contextText string) string {
	for _, line := range strings.Split(contextText, "\n") {
		line = strings.TrimSpace(line)
		var v string
		switch {
		case strings.HasPrefix(line, "连接地址："):
			v = strings.TrimSpace(strings.TrimPrefix(line, "连接地址："))
		case strings.HasPrefix(line, "连接地址:"):
			v = strings.TrimSpace(strings.TrimPrefix(line, "连接地址:"))
		default:
			continue
		}
		if v == "" {
			continue
		}
		if i := strings.LastIndex(v, "@"); i >= 0 {
			v = v[i+1:]
		}
		v = strings.TrimSpace(v)
		if strings.HasPrefix(v, "[") {
			if j := strings.Index(v, "]"); j > 1 {
				return strings.TrimSpace(v[1:j])
			}
		}
		if i := strings.LastIndex(v, ":"); i > 0 && strings.Count(v, ":") == 1 {
			v = v[:i]
		}
		if h := strings.TrimSpace(v); h != "" {
			return h
		}
	}
	return ""
}

// sanitizeArtifactHost 把主机名/IP 净化成可以放进 Windows 文件名的片段：
// IPv6 的冒号、空格和其他非法字符统一替换成「-」。
func sanitizeArtifactHost(host string) string {
	h := strings.TrimSpace(host)
	h = strings.Trim(h, "[]")
	if h == "" {
		return ""
	}
	var b strings.Builder
	lastDash := false
	for _, r := range h {
		bad := r < 0x20 || r == 0x7f || r == ' ' || strings.ContainsRune(`<>:"/\|?*`, r) || r == '_'
		if bad {
			if !lastDash {
				b.WriteRune('-')
				lastDash = true
			}
			continue
		}
		b.WriteRune(r)
		lastDash = false
	}
	out := strings.Trim(b.String(), ".- ")
	if r := []rune(out); len(r) > 48 {
		out = strings.TrimRight(string(r[:48]), ".- ")
	}
	if out == "" {
		return ""
	}
	return out
}

// splitArtifactExt 拆出扩展名，只把「.字母数字」这种像扩展名的尾巴当扩展名，
// 避免把「报告 v1.2」里的 .2 误当成扩展名。
func splitArtifactExt(name string) (stem, ext string) {
	ext = filepath.Ext(name)
	if ext == "" || len(ext) > 12 {
		return name, ""
	}
	body := strings.TrimPrefix(ext, ".")
	if body == "" {
		return name, ""
	}
	hasLetter := false
	for _, r := range body {
		if unicode.IsLetter(r) {
			hasLetter = true
			continue
		}
		if !unicode.IsDigit(r) {
			return name, ""
		}
	}
	if !hasLetter {
		return name, ""
	}
	return strings.TrimSuffix(name, ext), ext
}

// buildLocalArtifactName 组装本机文件名：标题_主机IP_YYYYMMDD-HHMMSS.扩展名。
// 主机未知时省略主机段；标题已由 normalizeLocalArtifactName 校验过。
func buildLocalArtifactName(clean, host string, now time.Time) string {
	stem, ext := splitArtifactExt(clean)
	if r := []rune(stem); len(r) > 90 {
		stem = string(r[:90])
	}
	parts := []string{strings.TrimRight(stem, ". ")}
	if h := sanitizeArtifactHost(host); h != "" {
		parts = append(parts, h)
	}
	parts = append(parts, now.Format("20060102-150405"))
	return strings.Join(parts, "_") + ext
}

var winReservedNames = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true, "COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true, "LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

// normalizeLocalArtifactName 校验 [[save: 文件名]] 的文件名：只允许纯文件名，
// 不能带路径分隔符、Windows 非法字符、保留名，也不允许 .. 跳目录。
func normalizeLocalArtifactName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if len(name) >= 2 {
		if (name[0] == '"' && name[len(name)-1] == '"') || (name[0] == '\'' && name[len(name)-1] == '\'') {
			name = name[1 : len(name)-1]
		}
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return "", fmt.Errorf("本机文件名不能为空")
	}
	if strings.ContainsAny(name, "\n\r\x00") {
		return "", fmt.Errorf("本机文件名不能包含换行或空字符")
	}
	if strings.ContainsAny(name, `/\`) {
		return "", fmt.Errorf("本机文件名只写文件名，不能包含路径分隔符：%s", name)
	}
	if name == "." || name == ".." || strings.Contains(name, "..") {
		return "", fmt.Errorf("本机文件名不能包含 ..：%s", name)
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f || strings.ContainsRune(`<>:"|?*`, r) {
			return "", fmt.Errorf("本机文件名包含 Windows 不允许的字符：%s", name)
		}
	}
	name = strings.TrimRight(name, ". ")
	if name == "" {
		return "", fmt.Errorf("本机文件名不能只有点或空格")
	}
	base := name
	if i := strings.LastIndex(name, "."); i > 0 {
		base = name[:i]
	}
	if winReservedNames[strings.ToUpper(strings.TrimSpace(base))] {
		return "", fmt.Errorf("本机文件名不能使用 Windows 保留名：%s", name)
	}
	if r := []rune(name); len(r) > 120 {
		return "", fmt.Errorf("本机文件名太长（最多 120 个字符）")
	}
	return name, nil
}

func uniqueLocalArtifactPath(dir, name string) string {
	target := filepath.Join(dir, name)
	if _, err := os.Stat(target); errors.Is(err, os.ErrNotExist) {
		return target
	}
	stem, ext := splitArtifactExt(name)
	for i := 1; i < 10000; i++ {
		cand := filepath.Join(dir, fmt.Sprintf("%s (%d)%s", stem, i, ext))
		if _, err := os.Stat(cand); errors.Is(err, os.ErrNotExist) {
			return cand
		}
	}
	return filepath.Join(dir, fmt.Sprintf("%s (%d)%s", stem, time.Now().UnixNano(), ext))
}

// saveLocalArtifact 把 AI 生成的文件正文直接保存到本机「文档\EmTerm」。
// 文件名按「标题_主机IP_日期-时间戳.扩展名」生成，避免多次生成的同名文件互相混淆；
// 同一秒重名时自动加序号不覆盖，先写临时文件再改名，失败不会留下半截文件。
func saveLocalArtifact(name, desc, body, host string) (AIArtifact, error) {
	clean, err := normalizeLocalArtifactName(name)
	if err != nil {
		return AIArtifact{}, err
	}
	dir, err := aiLocalOutputDir()
	if err != nil {
		return AIArtifact{}, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return AIArtifact{}, fmt.Errorf("创建本机目录失败：%s（%v）", dir, err)
	}
	target := uniqueLocalArtifactPath(dir, buildLocalArtifactName(clean, host, aiLocalNow()))
	tmp, err := os.CreateTemp(dir, ".emterm-ai-*.tmp")
	if err != nil {
		return AIArtifact{}, fmt.Errorf("创建临时文件失败：%v", err)
	}
	tmpName := tmp.Name()
	fail := func(e error) (AIArtifact, error) {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return AIArtifact{}, e
	}
	if _, err := io.WriteString(tmp, body); err != nil {
		return fail(fmt.Errorf("写入本机文件失败：%v", err))
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return AIArtifact{}, fmt.Errorf("关闭临时文件失败：%v", err)
	}
	_ = os.Chmod(tmpName, 0o644)
	if err := os.Rename(tmpName, target); err != nil {
		_ = os.Remove(tmpName)
		return AIArtifact{}, fmt.Errorf("保存到本机失败：%s（%v）", target, err)
	}
	return AIArtifact{
		Name:   filepath.Base(target),
		Path:   target,
		Desc:   strings.TrimSpace(desc),
		Size:   int64(len(body)),
		Remote: false,
	}, nil
}

// remoteArtifactName 取远程写入文件的显示名（路径可能是 ~/xxx 或 $HOME/xxx）。
func remoteArtifactName(p string) string {
	s := strings.TrimRight(strings.TrimSpace(p), "/")
	if s == "" {
		return "文件"
	}
	if i := strings.LastIndex(s, "/"); i >= 0 && i+1 < len(s) {
		s = s[i+1:]
	}
	if strings.TrimSpace(s) == "" {
		return "文件"
	}
	return s
}

/* ---------------- 文件卡片上的「打开」与「下载」 ---------------- */

var (
	aiShell32           = syscall.NewLazyDLL("shell32.dll")
	aiShellExecuteW     = aiShell32.NewProc("ShellExecuteW")
	openLocalFileHook   func(string) error
	revealLocalFileHook func(string) error
)

// openLocalFile 用 Windows 默认关联程序打开本机文件（相当于在资源管理器里双击）。
func openLocalFile(path string) error {
	if openLocalFileHook != nil {
		return openLocalFileHook(path)
	}
	verb, err := syscall.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	file, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	ret, _, _ := aiShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(file)),
		0,
		0,
		uintptr(1), // SW_SHOWNORMAL
	)
	if ret <= 32 {
		return fmt.Errorf("系统没有可用的默认程序来打开该文件（错误码 %d）：%s", ret, path)
	}
	return nil
}

// revealLocalFile 打开资源管理器并选中指定文件；打不开时退回只打开所在文件夹。
func revealLocalFile(path string) {
	if revealLocalFileHook != nil {
		_ = revealLocalFileHook(path)
		return
	}
	abs, err := filepath.Abs(path)
	if err == nil {
		path = abs
	}
	path = filepath.Clean(path)
	if err := exec.Command("explorer.exe", "/select,"+path).Start(); err == nil {
		return
	}
	_ = exec.Command("explorer.exe", filepath.Dir(path)).Start()
}

// OpenAIArtifact 直接打开本机文件（系统默认程序）；本机产出的文件本来就在这台电脑上，
// 不需要再「下载」一份。文件不存在时给出明确错误。
func (a *App) OpenAIArtifact(path string) error {
	p := strings.TrimSpace(path)
	if p == "" {
		return errors.New("文件路径为空，无法打开")
	}
	p = filepath.Clean(p)
	fi, err := os.Stat(p)
	if err != nil {
		return sshx.ExplainLocal(err, p)
	}
	if fi.IsDir() {
		return fmt.Errorf("目标是文件夹，无法作为文件打开：%s", p)
	}
	return openLocalFile(p)
}

/* ---------------- 服务器文件卡片上的「下载」= 系统另存为 ---------------- */

// SaveAIArtifact 弹出系统「另存为」对话框，由用户选择把文件卡片上的文件存到本机哪里：
// 本机文件（文档\EmTerm 里）复制过去；服务器文件通过 SFTP 下载过去。取消时返回空字符串。
func (a *App) SaveAIArtifact(termID string, remote bool, path, name string) (string, error) {
	if a.ctx == nil {
		return "", errors.New("没有可用的界面来保存文件")
	}
	remotePath := strings.TrimSpace(path)
	if remotePath == "" {
		return "", errors.New("文件路径为空，无法保存")
	}
	defaultDir, derr := aiLocalOutputDir()
	if derr == nil {
		_ = os.MkdirAll(defaultDir, 0o755)
	}
	dialogName := strings.TrimSpace(name)
	if clean, err := normalizeLocalArtifactName(dialogName); err == nil {
		dialogName = clean
	} else {
		dialogName = ""
	}
	if !remote {
		if dialogName == "" {
			dialogName = filepath.Base(remotePath)
		}
		if d := filepath.Dir(remotePath); d != "" && d != "." {
			defaultDir = d
		}
	}
	if dialogName == "" {
		dialogName = "ai-file.txt"
	}
	dest, err := runtime.SaveFileDialog(a.ctx, runtime.SaveDialogOptions{
		Title:                "另存为",
		DefaultDirectory:     defaultDir,
		DefaultFilename:      dialogName,
		CanCreateDirectories: true,
	})
	if err != nil {
		return "", err
	}
	dest = strings.TrimSpace(dest)
	if dest == "" {
		return "", nil // 用户取消
	}
	if remote {
		if err := a.downloadArtifactRemote(termID, remotePath, dest); err != nil {
			return "", err
		}
		revealLocalFile(dest)
		return dest, nil
	}
	if err := copyLocalArtifact(remotePath, dest); err != nil {
		return "", err
	}
	revealLocalFile(dest)
	return dest, nil
}

func sameLocalPath(a, b string) bool {
	aa, errA := filepath.Abs(a)
	bb, errB := filepath.Abs(b)
	if errA != nil || errB != nil {
		return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
	}
	return strings.EqualFold(filepath.Clean(aa), filepath.Clean(bb))
}

func copyLocalArtifact(src, dst string) error {
	if sameLocalPath(src, dst) {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return sshx.ExplainLocal(err, src)
	}
	defer in.Close()
	if fi, err := in.Stat(); err != nil {
		return sshx.ExplainLocal(err, src)
	} else if fi.IsDir() {
		return fmt.Errorf("本机目标是目录，无法另存为单个文件：%s", src)
	}
	if dir := filepath.Dir(dst); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return sshx.ExplainLocal(err, dir)
		}
	}
	out, err := os.Create(dst)
	if err != nil {
		return sshx.ExplainLocal(err, dst)
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		return fmt.Errorf("复制文件失败：%v", copyErr)
	}
	if closeErr != nil {
		return fmt.Errorf("写入目标文件失败：%v", closeErr)
	}
	return nil
}

func (a *App) downloadArtifactRemote(termID, remotePath, dest string) error {
	sc, err := a.sftpFor(termID)
	if err != nil {
		return err
	}
	fi, err := sc.Stat(remotePath)
	if err != nil {
		return sshx.Explain(err)
	}
	if fi.IsDir() {
		return fmt.Errorf("远程目标是目录，无法下载为单个文件：%s", remotePath)
	}
	if dir := filepath.Dir(dest); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return sshx.ExplainLocal(err, dir)
		}
	}
	name := filepath.Base(dest)
	id := "artifact|" + remotePath
	total := fi.Size()
	runtime.EventsEmit(a.ctx, "xfer:queue", []XferItem{{
		ID: id, Name: name, Direction: "down", Total: total, Status: "queued",
	}})
	if err := sshx.Download(sc, remotePath, dest, a.progressAdapter(id, name, "down", total)); err != nil {
		msg := sshx.Explain(err).Error()
		a.emitXfer(XferItem{ID: id, Name: name, Direction: "down", Status: "error", Error: msg})
		return errors.New(msg)
	}
	a.emitXfer(XferItem{ID: id, Name: name, Direction: "down", Done: total, Total: total, Status: "done"})
	runtime.EventsEmit(a.ctx, "xfer:finished", map[string]string{"direction": "down"})
	return nil
}
