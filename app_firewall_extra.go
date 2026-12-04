package main

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// PortCheck 查一个端口到底通不通：有没有进程监听、firewalld 放没放行、iptables 有没有拦。
type PortCheck struct {
	Port      int      `json:"port"`
	Listening bool     `json:"listening"`
	Process   string   `json:"process"`
	Firewalld []string `json:"firewalld"` // 已放行的协议
	Services  []string `json:"services"`
	BlockedBy []string `json:"blockedBy"` // 命中的 DROP/REJECT 规则
	AllowedBy []string `json:"allowedBy"` // 命中的 ACCEPT 规则
	Note      string   `json:"note"`
}

// CheckPort 体检单个端口。
func (a *App) CheckPort(termID string, port int) (PortCheck, error) {
	e := a.entry(termID)
	if e == nil {
		return PortCheck{}, errors.New("会话已断开：重新连接后再试")
	}
	if port <= 0 || port > 65535 {
		return PortCheck{}, errors.New("端口要在 1-65535 之间")
	}
	p := strconv.Itoa(port)
	script := fmt.Sprintf(`sh -c '
echo __LISTEN__
(ss -lntp 2>/dev/null || netstat -lntp 2>/dev/null) | grep -E "[:.]%s[[:space:]]" | head -n 5 || true
echo __FWT__
firewall-cmd --query-port=%s/tcp 2>/dev/null || echo no
echo __FWU__
firewall-cmd --query-port=%s/udp 2>/dev/null || echo no
echo __SVC__
firewall-cmd --list-services 2>/dev/null || true
echo __IPT__
iptables -S 2>/dev/null | grep -E "dport %s([^0-9]|$)" | head -n 20 || true
'`, p, p, p, p)

	out, err := e.Client.Exec(script)
	if err != nil && strings.TrimSpace(out) == "" {
		return PortCheck{}, fmt.Errorf("检查失败：%v", err)
	}
	sec := splitSections(out)
	chk := PortCheck{Port: port, Firewalld: []string{}, Services: []string{}, BlockedBy: []string{}, AllowedBy: []string{}}

	for _, line := range strings.Split(sec["LISTEN"], "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		chk.Listening = true
		f := strings.Fields(line)
		if len(f) >= 6 {
			chk.Process = f[len(f)-1]
		} else if len(f) >= 4 {
			chk.Process = f[len(f)-1]
		}
	}
	if strings.TrimSpace(sec["FWT"]) == "yes" {
		chk.Firewalld = append(chk.Firewalld, "tcp")
	}
	if strings.TrimSpace(sec["FWU"]) == "yes" {
		chk.Firewalld = append(chk.Firewalld, "udp")
	}
	chk.Services = strings.Fields(sec["SVC"])

	for _, line := range strings.Split(sec["IPT"], "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		up := strings.ToUpper(line)
		if strings.Contains(up, "-J DROP") || strings.Contains(up, "-J REJECT") {
			chk.BlockedBy = append(chk.BlockedBy, line)
		} else if strings.Contains(up, "-J ACCEPT") {
			chk.AllowedBy = append(chk.AllowedBy, line)
		}
	}

	switch {
	case !chk.Listening:
		chk.Note = "没有进程在监听这个端口——先确认服务起没起来，放行也不会通"
	case len(chk.BlockedBy) > 0:
		chk.Note = "有 DROP/REJECT 规则命中这个端口，需要先处理对应规则"
	case len(chk.Firewalld) == 0:
		chk.Note = "服务在听，但 firewalld 没放行这个端口（或者防火墙没运行）"
	default:
		chk.Note = "看起来是通的：有进程在听，防火墙也放行了"
	}
	return chk, nil
}

var reServiceName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,40}$`)

// AllowService 放行/撤销 firewalld 的一个服务（http、https、mysql…）。
func (a *App) AllowService(termID, name string, remove bool) (string, error) {
	name = strings.TrimSpace(name)
	if !reServiceName.MatchString(name) {
		return "", errors.New("服务名不合法，例如 http、https、mysql")
	}
	action := "add-service"
	if remove {
		action = "remove-service"
	}
	return a.FirewallAction(termID, action, name)
}
