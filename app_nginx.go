package main

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Nginx 面板：服务状态 + 配置清单（点开看内容）+ 监听端口 + 错误日志

type NginxInfo struct {
	Installed bool     `json:"installed"`
	Active    bool     `json:"active"`
	Enabled   bool     `json:"enabled"`
	Version   string   `json:"version"`
	TestOK    bool     `json:"testOk"`
	TestMsg   string   `json:"testMsg"`
	Configs   []string `json:"configs"`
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
echo __ACTIVE__
systemctl is-active nginx 2>/dev/null || true
echo __ENABLED__
systemctl is-enabled nginx 2>/dev/null || true
echo __TEST__
nginx -t 2>&1 | head -n 6 || true
echo __CONF__
{ echo /etc/nginx/nginx.conf;
  ls -1 /etc/nginx/conf.d/*.conf 2>/dev/null;
  ls -1 /etc/nginx/sites-enabled/* 2>/dev/null;
  ls -1 /etc/nginx/vhosts/*.conf 2>/dev/null;
} | awk "!seen[\$0]++" | head -n 200
echo __T__
nginx -T 2>/dev/null | grep -c "^# configuration file" || true
echo __LISTEN__
(ss -lntp 2>/dev/null || netstat -lntp 2>/dev/null) | grep -i nginx || true
echo __ERR__
for f in /var/log/nginx/error.log /var/log/nginx/error_log; do
  [ -f "$f" ] && { tail -n 25 "$f"; break; }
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
	testOut := strings.TrimSpace(sec["TEST"])
	info.TestMsg = testOut
	info.TestOK = strings.Contains(testOut, "syntax is ok") && strings.Contains(testOut, "test is successful")
	for _, line := range strings.Split(sec["CONF"], "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		info.Configs = append(info.Configs, line)
	}
	for _, line := range strings.Split(sec["LISTEN"], "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		// 只留 "地址:端口 进程" 这段有用信息
		fields := strings.Fields(line)
		if len(fields) >= 4 {
			info.Listening = append(info.Listening, fields[3])
		} else {
			info.Listening = append(info.Listening, line)
		}
	}
	if n, err := strconv.Atoi(strings.TrimSpace(sec["T"])); err == nil {
		info.SiteCount = n
	}
	info.ErrorTail = strings.TrimSpace(sec["ERR"])
	if !info.Installed {
		info.Message = "这台机器上没有 nginx"
	} else if !info.Active {
		info.Message = "nginx 已安装但当前没运行"
	}
	return info, nil
}

// NginxConfig 读一个 nginx 配置文件的内容（只允许 /etc/nginx 下）。
func (a *App) NginxConfig(termID, path string) (string, error) {
	e := a.entry(termID)
	if e == nil {
		return "", errors.New("会话已断开：重新连接后再看")
	}
	path = strings.TrimSpace(path)
	if !strings.HasPrefix(path, "/etc/nginx/") || strings.Contains(path, "..") {
		return "", errors.New("只支持读取 /etc/nginx 下的配置文件")
	}
	if !regexp.MustCompile(`^/etc/nginx/[A-Za-z0-9._/@\-\[\]]+$`).MatchString(path) {
		return "", errors.New("路径不合法")
	}
	out, err := e.Client.Exec("sh -c 'wc -c < " + shellQuote(path) + " 2>/dev/null; echo __C__; sed -n \"1,400p\" " + shellQuote(path) + " 2>&1'")
	if err != nil && strings.TrimSpace(out) == "" {
		return "", fmt.Errorf("读取失败：%v", err)
	}
	return out, nil
}
