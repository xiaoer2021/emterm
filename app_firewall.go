package main

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

/*
防火墙工具：查看 firewalld / ufw / iptables 现状，并做几种最小必要的操作。

背景：有些桌面环境（含 GNOME 的「共享」）会在登录图形界面后把 firewalld 拉起来，
默认规则只放行 ssh，于是生产端口直接被挡。这里让用户能一眼看到、并及时停掉。
*/

type FirewallInfo struct {
	HasFirewalld bool     `json:"hasFirewalld"`
	Active       bool     `json:"active"`
	Enabled      bool     `json:"enabled"`
	Version      string   `json:"version"`
	Zone         string   `json:"zone"`
	Target       string   `json:"target"`
	Interfaces   []string `json:"interfaces"`
	Sources      []string `json:"sources"`
	Services     []string `json:"services"`
	Ports        []string `json:"ports"`
	RichRules    []string `json:"richRules"`
	HasUfw       bool     `json:"hasUfw"`
	UfwStatus    string   `json:"ufwStatus"`
	Iptables     string   `json:"iptables"`
	Nft          string   `json:"nft"`
	Message      string   `json:"message"`
}

const fwScript = `sh -c '
echo __ACTIVE__
systemctl is-active firewalld 2>/dev/null || echo unknown
echo __ENABLED__
systemctl is-enabled firewalld 2>/dev/null || echo unknown
echo __HASFWD__
command -v firewall-cmd >/dev/null 2>&1 && echo yes || echo no
echo __VERSION__
firewall-cmd --version 2>/dev/null || true
echo __ZONE__
firewall-cmd --get-default-zone 2>/dev/null || true
echo __ALL__
firewall-cmd --list-all 2>/dev/null || true
echo __UFW__
command -v ufw >/dev/null 2>&1 && { ufw status verbose 2>/dev/null | head -n 20; } || true
echo __IPT__
iptables -S 2>/dev/null | head -n 80 || true
echo __NFT__
nft list ruleset 2>/dev/null | head -n 60 || true
echo __END__
'`

// FirewallInfo 读取远端防火墙现状。
func (a *App) FirewallInfo(termID string) (FirewallInfo, error) {
	e := a.entry(termID)
	if e == nil {
		return FirewallInfo{}, errors.New("会话已断开：重新连接后再看")
	}
	out, err := e.Client.Exec(fwScript)
	if err != nil && strings.TrimSpace(out) == "" {
		return FirewallInfo{}, fmt.Errorf("读取防火墙状态失败：%v", err)
	}

	info := FirewallInfo{Interfaces: []string{}, Sources: []string{}, Services: []string{}, Ports: []string{}, RichRules: []string{}}
	sections := splitSections(out)
	if v := strings.TrimSpace(sections["ACTIVE"]); v != "" {
		info.Active = v == "active"
	}
	if v := strings.TrimSpace(sections["ENABLED"]); v != "" {
		info.Enabled = v == "enabled"
	}
	info.HasFirewalld = strings.TrimSpace(sections["HASFWD"]) == "yes"
	info.Version = strings.TrimSpace(sections["VERSION"])
	info.Zone = strings.TrimSpace(sections["ZONE"])
	info.UfwStatus = strings.TrimSpace(sections["UFW"])
	info.HasUfw = info.UfwStatus != ""
	info.Iptables = strings.TrimSpace(sections["IPT"])
	info.Nft = strings.TrimSpace(sections["NFT"])

	for _, line := range strings.Split(sections["ALL"], "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		switch strings.TrimSpace(k) {
		case "target":
			info.Target = v
		case "interfaces":
			info.Interfaces = fields(v)
		case "sources":
			info.Sources = fields(v)
		case "services":
			info.Services = fields(v)
		case "ports":
			info.Ports = fields(v)
		case "rich rules":
			if v != "" {
				info.RichRules = append(info.RichRules, v)
			}
		}
	}

	switch {
	case !info.HasFirewalld && !info.HasUfw:
		info.Message = "没装 firewalld / ufw（可能只用 iptables 或 nftables 直管）"
	case info.HasFirewalld && !info.Active:
		info.Message = "firewalld 已安装但当前没运行"
	case info.HasFirewalld && info.Active:
		info.Message = ""
	}
	return info, nil
}

func fields(s string) []string {
	if strings.TrimSpace(s) == "" {
		return []string{}
	}
	return strings.Fields(s)
}

// splitSections 把 "__KEY__" 分段脚本的输出拆成 map（去掉首尾空白）。
func splitSections(out string) map[string]string {
	res := map[string]string{}
	cur := ""
	var buf strings.Builder
	flush := func() {
		if cur != "" {
			res[cur] = buf.String()
		}
		buf.Reset()
	}
	for _, line := range strings.Split(out, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "__") && strings.HasSuffix(t, "__") && len(t) > 4 {
			flush()
			cur = strings.Trim(t, "_")
			continue
		}
		buf.WriteString(line)
		buf.WriteString("\n")
	}
	flush()
	return res
}

var rePort = regexp.MustCompile(`^\d{1,5}(-\d{1,5})?(/(tcp|udp))?$`)

// FirewallAction 执行最小集操作：停止 / 停止并禁用自启 / 启动 / 重载 / 放行端口 / 撤销放行。
func (a *App) FirewallAction(termID, action, arg string) (string, error) {
	e := a.entry(termID)
	if e == nil {
		return "", errors.New("会话已断开：重新连接后再试")
	}

	var cmd string
	switch action {
	case "stop":
		cmd = "systemctl stop firewalld"
	case "stop-disable":
		cmd = "systemctl stop firewalld; systemctl disable firewalld"
	case "start":
		cmd = "systemctl start firewalld"
	case "enable":
		cmd = "systemctl enable --now firewalld"
	case "reload":
		cmd = "firewall-cmd --reload"
	case "add-port":
		arg = strings.TrimSpace(arg)
		if !rePort.MatchString(arg) {
			return "", errors.New("端口格式不对，示例：8080/tcp 或 3306-3310/tcp")
		}
		cmd = "firewall-cmd --permanent --add-port=" + arg + " && firewall-cmd --reload"
	case "remove-port":
		arg = strings.TrimSpace(arg)
		if !rePort.MatchString(arg) {
			return "", errors.New("端口格式不对，示例：8080/tcp")
		}
		cmd = "firewall-cmd --permanent --remove-port=" + arg + " && firewall-cmd --reload"
	default:
		return "", errors.New("不支持的操作")
	}

	out, err := e.Client.Exec("sh -c '" + cmd + " 2>&1 | tail -n 30'")
	trimmed := strings.TrimSpace(out)
	if err != nil && trimmed == "" {
		return "", fmt.Errorf("执行失败：%v", err)
	}
	return trimmed, nil
}
