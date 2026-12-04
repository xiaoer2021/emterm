package main

import (
	"encoding/base64"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

// Nginx 面板：服务状态 + 配置清单（点开看内容）+ 监听端口 + 错误日志
//
// 配置文件不按 "只认 /etc/nginx" 来：先看 nginx -T 真正 include 了哪些文件，
// 再用 nginx -V 里的 --conf-path / --prefix 兜底，这样装在 /usr/local、/data 下也能列出来。

type NginxInfo struct {
	Installed bool     `json:"installed"`
	Active    bool     `json:"active"`
	Enabled   bool     `json:"enabled"`
	Version   string   `json:"version"`
	TestOK    bool     `json:"testOk"`
	TestMsg   string   `json:"testMsg"`
	Configs   []string `json:"configs"`
	ConfPath  string   `json:"confPath"`
	Prefix    string   `json:"prefix"`
	Listening []string `json:"listening"`
	ErrorTail string   `json:"errorTail"`
	SiteCount int      `json:"siteCount"`
	Message   string   `json:"message"`
}

const nginxScript = `sh -c '
echo __BIN__
command -v nginx 2>/dev/null || true
echo __VER__
nginx -v 2>&1 || true
echo __V__
nginx -V 2>&1 || true
echo __ACTIVE__
systemctl is-active nginx 2>/dev/null || true
echo __ENABLED__
systemctl is-enabled nginx 2>/dev/null || true
echo __TEST__
nginx -t 2>&1 | head -n 6 || true
echo __TLIST__
nginx -T 2>/dev/null | grep "^# configuration file " | sed "s/^# configuration file //; s/:$//" | head -n 300 || true
echo __PROC__
ps -eo args 2>/dev/null | grep "[n]ginx: master" | head -n 1 || true
echo __LISTEN__
(ss -lntp 2>/dev/null || netstat -lntp 2>/dev/null) | grep -i nginx || true
echo __ERR__
for f in /var/log/nginx/error.log /var/log/nginx/error_log /usr/local/nginx/logs/error.log /data/nginx/logs/error.log; do
  [ -f "$f" ] && { echo "## $f"; tail -n 25 "$f"; break; }
done
'`

func (a *App) NginxInfo(termID string) (NginxInfo, error) {
	e := a.entry(termID)
	if e == nil {
		return NginxInfo{}, errors.New("会话已断开：重新连接后再看")
	}
	out, err := e.Client.Exec(nginxScript)
	if err != nil && strings.TrimSpace(out) == "" {
		return NginxInfo{}, fmt.Errorf("读取 nginx 信息失败：%v", err)
	}
	sec := splitSections(out)
	info := NginxInfo{Configs: []string{}, Listening: []string{}}
	info.Installed = strings.TrimSpace(sec["BIN"]) != ""
	info.Version = strings.TrimSpace(sec["VER"])
	info.Active = strings.TrimSpace(sec["ACTIVE"]) == "active"
	info.Enabled = strings.TrimSpace(sec["ENABLED"]) == "enabled"

	// nginx -V 里有编译时的真实路径
	vOut := sec["V"]
	if m := regexp.MustCompile(`--conf-path=(\S+)`).FindStringSubmatch(vOut); m != nil {
		info.ConfPath = m[1]
	}
	if m := regexp.MustCompile(`--prefix=(\S+)`).FindStringSubmatch(vOut); m != nil {
		info.Prefix = m[1]
	}

	testOut := strings.TrimSpace(sec["TEST"])
	info.TestMsg = testOut
	info.TestOK = strings.Contains(testOut, "syntax is ok") && strings.Contains(testOut, "test is successful")

	// 1) nginx -T：真正被 include 的文件，跟目录无关
	for _, line := range strings.Split(sec["TLIST"], "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "nginx:") {
			continue
		}
		info.Configs = appendUnique(info.Configs, line)
	}

	// 2) 兜底：conf-path / prefix / 进程 -c / 常见 conf 目录
	if len(info.Configs) == 0 {
		var cand []string
		if info.ConfPath != "" {
			cand = append(cand, info.ConfPath)
		}
		if info.Prefix != "" {
			cand = append(cand, info.Prefix+"/conf/nginx.conf", info.Prefix+"/nginx.conf")
		}
		if m := regexp.MustCompile(`-c\s+(\S+)`).FindStringSubmatch(sec["PROC"]); m != nil {
			cand = append(cand, m[1])
		}
		cand = append(cand, "/etc/nginx/nginx.conf")

		dirs := []string{"/etc/nginx/conf.d", "/etc/nginx/sites-enabled", "/etc/nginx/vhosts"}
		if info.Prefix != "" {
			dirs = append([]string{info.Prefix + "/conf", info.Prefix + "/conf/conf.d"}, dirs...)
		}
		quoted := make([]string, 0, len(cand))
		for _, c := range cand {
			quoted = append(quoted, shellQuote(c))
		}
		script := "sh -c 'for f in " + strings.Join(quoted, " ") + "; do [ -f \"$f\" ] && echo \"$f\"; done; "
		for _, d := range dirs {
			script += "ls -1 " + shellQuote(d) + "/*.conf 2>/dev/null | head -n 50; "
		}
		script += "'"
		listOut, _ := e.Client.Exec(script)
		for _, line := range strings.Split(listOut, "\n") {
			line = strings.TrimSpace(line)
			if line != "" {
				info.Configs = appendUnique(info.Configs, line)
			}
		}
	}

	for _, line := range strings.Split(sec["LISTEN"], "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		f := strings.Fields(line)
		if len(f) >= 4 {
			info.Listening = append(info.Listening, f[3])
		} else {
			info.Listening = append(info.Listening, line)
		}
	}
	info.SiteCount = len(info.Configs)
	info.ErrorTail = strings.TrimSpace(sec["ERR"])
	if !info.Installed {
		info.Message = "这台机器上没有 nginx"
	} else if !info.Active {
		info.Message = "nginx 已安装但当前没运行"
	}
	return info, nil
}

func appendUnique(list []string, v string) []string {
	for _, x := range list {
		if x == v {
			return list
		}
	}
	return append(list, v)
}

var reConfPath = regexp.MustCompile(`^/[A-Za-z0-9._/@\-]+$`)

// NginxAction 启动/停止/重启/重载 nginx（systemctl，失败退回 nginx -s）。
func (a *App) NginxAction(termID, action string) (string, error) {
	e := a.entry(termID)
	if e == nil {
		return "", errors.New("会话已断开：重新连接后再试")
	}
	var cmd string
	switch action {
	case "start", "stop", "restart":
		cmd = "systemctl " + action + " nginx 2>&1 || nginx -s " + action + " 2>&1"
	case "reload":
		cmd = "systemctl reload nginx 2>&1 || nginx -s reload 2>&1"
	case "enable", "disable":
		cmd = "systemctl " + action + " nginx 2>&1"
	default:
		return "", errors.New("不支持的操作")
	}
	out, err := e.Client.Exec("sh -c " + shellQuote(cmd))
	if err != nil && strings.TrimSpace(out) == "" {
		return "", fmt.Errorf("执行失败：%v", err)
	}
	return strings.TrimSpace(out), nil
}

// NginxBackup 在编辑前备份配置文件，统一放到 ~/.emterm-backups/nginx/，
// 不往配置目录里丢文件；同一文件内容没变就不再生成新备份，每个文件最多留 20 份。
func (a *App) NginxBackup(termID, path string) (string, error) {
	e := a.entry(termID)
	if e == nil {
		return "", errors.New("会话已断开：重新连接后再试")
	}
	path = strings.TrimSpace(path)
	if !strings.HasPrefix(path, "/") || strings.Contains(path, "..") || !reConfPath.MatchString(path) {
		return "", errors.New("路径不合法")
	}
	dir := filepath.Dir(path)

	// 顺手清掉旧版本散落在配置目录里的 .emterm-backup
	cleanCmd := "rm -rf " + shellQuote(dir+"/.emterm-backup")

	script := fmt.Sprintf(`%s
ROOT="$HOME/.emterm-backups/nginx"
mkdir -p "$ROOT" 2>/dev/null || ROOT="/tmp/emterm-backups/nginx"
mkdir -p "$ROOT"
BASE=$(echo %s | sed 's#^/##; s#/#__#g')
SRC=%s
CUR=$(md5sum "$SRC" 2>/dev/null | awk '{print $1}')
LAST=$(ls -1t "$ROOT/$BASE".* 2>/dev/null | head -n 1)
if [ -n "$LAST" ] && [ -n "$CUR" ] && [ "$(md5sum "$LAST" | awk '{print $1}')" = "$CUR" ]; then
  echo "SAME $LAST"
  exit 0
fi
DEST="$ROOT/$BASE.$(date +%%Y%%m%%d-%%H%%M%%S)"
if cp -p "$SRC" "$DEST" 2>/dev/null; then
  ls -1t "$ROOT/$BASE".* 2>/dev/null | tail -n +21 | xargs -r rm -f 2>/dev/null
  echo "NEW $DEST"
else
  echo "FAIL"
fi`,
		cleanCmd, shellQuote(path), shellQuote(path))

	out, _ := e.Client.Exec("sh -c " + shellQuote(script))
	res := strings.TrimSpace(out)
	if strings.HasPrefix(res, "SAME ") {
		return strings.TrimPrefix(res, "SAME "), nil
	}
	if strings.HasPrefix(res, "NEW ") {
		return strings.TrimPrefix(res, "NEW "), nil
	}
	return "", fmt.Errorf("备份失败：%s", res)
}

// NginxDirs 列出这台机器上「可以放 nginx 配置」的目录（从实际配置路径推断）。
func (a *App) NginxDirs(termID string) ([]string, error) {
	e := a.entry(termID)
	if e == nil {
		return nil, errors.New("会话已断开：重新连接后再试")
	}
	info, err := a.NginxInfo(termID)
	if err != nil {
		return nil, err
	}
	var dirs []string
	add := func(d string) {
		d = strings.TrimSpace(d)
		if d == "" || !strings.HasPrefix(d, "/") || strings.Contains(d, "..") {
			return
		}
		dirs = appendUnique(dirs, d)
	}
	// 现有配置文件所在目录（最靠谱）
	for _, c := range info.Configs {
		add(filepath.Dir(c))
	}
	if info.Prefix != "" {
		add(info.Prefix + "/conf")
		add(info.Prefix + "/conf/conf.d")
	}
	add("/etc/nginx")
	add("/etc/nginx/conf.d")
	add("/etc/nginx/sites-enabled")
	add("/etc/nginx/sites-available")
	add("/etc/nginx/vhosts")

	// 只留真实存在且可写的目录
	quoted := make([]string, 0, len(dirs))
	for _, d := range dirs {
		quoted = append(quoted, shellQuote(d))
	}
	out, _ := e.Client.Exec("sh -c " + shellQuote("for d in "+strings.Join(quoted, " ")+`; do [ -d "$d" ] && [ -w "$d" ] && echo "$d"; done`))
	var writable []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			appendUniqueTo(&writable, line)
		}
	}
	return writable, nil
}

func appendUniqueTo(list *[]string, v string) {
	for _, x := range *list {
		if x == v {
			return
		}
	}
	*list = append(*list, v)
}

// NginxCreateConfig 在指定目录新建配置文件，然后走 nginx -t / reload；失败就删掉新文件。
func (a *App) NginxCreateConfig(termID, dir, name, content string) (NginxSaveResult, error) {
	e := a.entry(termID)
	if e == nil {
		return NginxSaveResult{}, errors.New("会话已断开：重新连接后再试")
	}
	dir = strings.TrimSpace(dir)
	name = strings.TrimSpace(name)
	if !strings.HasPrefix(dir, "/") || strings.Contains(dir, "..") {
		return NginxSaveResult{}, errors.New("目录不合法")
	}
	if !regexp.MustCompile(`^[A-Za-z0-9._-]+\.conf$`).MatchString(name) {
		return NginxSaveResult{}, errors.New("文件名要以 .conf 结尾，只能包含字母数字 . _ -")
	}
	path := strings.TrimSuffix(dir, "/") + "/" + name
	if out, _ := e.Client.Exec("sh -c " + shellQuote("[ -f "+shellQuote(path)+" ] && echo EXISTS")); strings.Contains(out, "EXISTS") {
		return NginxSaveResult{}, errors.New("同名文件已存在，换个名字或直接编辑它")
	}

	res := NginxSaveResult{}
	b64 := base64.StdEncoding.EncodeToString([]byte(content))
	script := fmt.Sprintf(`echo %s | base64 -d > %s 2>/tmp/emterm-nginx-write.err || { cat /tmp/emterm-nginx-write.err; echo __WRITE_FAIL__; exit 0; }
OUT=$(nginx -t 2>&1)
echo "$OUT"
echo __TEST_SPLIT__
if echo "$OUT" | grep -q "test is successful"; then
  echo __TEST_OK__
  (systemctl reload nginx 2>&1 || nginx -s reload 2>&1) | tail -n 6
  echo __RELOADED__
else
  rm -f %s
  echo __TEST_FAIL__
fi`, b64, shellQuote(path), shellQuote(path))
	out, _ := e.Client.Exec("sh -c " + shellQuote(script))
	if i := strings.Index(out, "__TEST_SPLIT__"); i >= 0 {
		res.TestMsg = strings.TrimSpace(out[:i])
		rest := out[i+len("__TEST_SPLIT__"):]
		if strings.Contains(rest, "__RELOADED__") {
			res.TestOK = true
			res.ReloadMsg = strings.TrimSpace(strings.ReplaceAll(rest, "__RELOADED__", ""))
		}
	} else if strings.Contains(out, "__WRITE_FAIL__") {
		return res, fmt.Errorf("创建失败：%s", strings.TrimSpace(strings.ReplaceAll(out, "__WRITE_FAIL__", "")))
	}
	return res, nil
}

// NginxSaveResult 保存配置后的检查结果。
type NginxSaveResult struct {
	TestOK    bool   `json:"testOk"`
	TestMsg   string `json:"testMsg"`
	ReloadMsg string `json:"reloadMsg"`
	Backup    string `json:"backup"`
}

// NginxSaveConfig 写回配置文件：先备份，再 nginx -t，通过才 reload；不通过自动还原。
func (a *App) NginxSaveConfig(termID, path, content string) (NginxSaveResult, error) {
	e := a.entry(termID)
	if e == nil {
		return NginxSaveResult{}, errors.New("会话已断开：重新连接后再试")
	}
	path = strings.TrimSpace(path)
	if !strings.HasPrefix(path, "/") || strings.Contains(path, "..") || !reConfPath.MatchString(path) {
		return NginxSaveResult{}, errors.New("路径不合法")
	}
	lower := strings.ToLower(path)
	if !strings.HasSuffix(lower, ".conf") && !strings.Contains(lower, "nginx") {
		return NginxSaveResult{}, errors.New("只支持写 nginx 配置文件")
	}
	if len(content) > 1<<20 {
		return NginxSaveResult{}, errors.New("文件太大（超过 1 MB）")
	}

	res := NginxSaveResult{Backup: path + ".emterm.bak"}
	b64 := base64.StdEncoding.EncodeToString([]byte(content))
	script := fmt.Sprintf(`cp -p %s %s 2>/dev/null
echo %s | base64 -d > %s 2>/tmp/emterm-nginx-write.err || { cat /tmp/emterm-nginx-write.err; echo __WRITE_FAIL__; exit 0; }
OUT=$(nginx -t 2>&1)
echo "$OUT"
echo __TEST_SPLIT__
if echo "$OUT" | grep -q "test is successful"; then
  echo __TEST_OK__
  (systemctl reload nginx 2>&1 || nginx -s reload 2>&1) | tail -n 6
  echo __RELOADED__
else
  cp -p %s %s 2>/dev/null
  echo __TEST_FAIL__
fi`,
		shellQuote(path), shellQuote(res.Backup),
		b64, shellQuote(path),
		shellQuote(res.Backup), shellQuote(path),
	)
	out, err := e.Client.Exec("sh -c " + shellQuote(script))
	if err != nil && strings.TrimSpace(out) == "" {
		return res, fmt.Errorf("保存失败：%v", err)
	}
	text := out
	if i := strings.Index(text, "__TEST_SPLIT__"); i >= 0 {
		res.TestMsg = strings.TrimSpace(text[:i])
		rest := text[i+len("__TEST_SPLIT__"):]
		switch {
		case strings.Contains(rest, "__RELOADED__"):
			res.TestOK = true
			res.ReloadMsg = strings.TrimSpace(strings.ReplaceAll(rest, "__RELOADED__", ""))
		case strings.Contains(rest, "__TEST_FAIL__"):
			res.TestOK = false
		}
	} else if strings.Contains(text, "__WRITE_FAIL__") {
		return res, fmt.Errorf("写入失败：%s", strings.TrimSpace(strings.ReplaceAll(text, "__WRITE_FAIL__", "")))
	}
	if !res.TestOK {
		return res, nil // 由调用方展示 nginx -t 的报错
	}
	return res, nil
}

func (a *App) NginxConfig(termID, path string) (string, error) {
	e := a.entry(termID)
	if e == nil {
		return "", errors.New("会话已断开：重新连接后再看")
	}
	path = strings.TrimSpace(path)
	if !strings.HasPrefix(path, "/") || strings.Contains(path, "..") || !reConfPath.MatchString(path) {
		return "", errors.New("路径不合法")
	}
	lower := strings.ToLower(path)
	if !strings.HasSuffix(lower, ".conf") && !strings.Contains(lower, "nginx") {
		return "", errors.New("只支持查看 nginx 配置文件（.conf / nginx*）")
	}
	out, err := e.Client.Exec("sh -c 'sed -n \"1,400p\" " + shellQuote(path) + " 2>&1'")
	if err != nil && strings.TrimSpace(out) == "" {
		return "", fmt.Errorf("读取失败：%v", err)
	}
	return out, nil
}
