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
	HasFirewalld bool      `json:"hasFirewalld"`
	Active       bool      `json:"active"`
	Enabled      bool      `json:"enabled"`
	Version      string    `json:"version"`
	Zone         string    `json:"zone"`
	Target       string    `json:"target"`
	Interfaces   []string  `json:"interfaces"`
	Sources      []string  `json:"sources"`
	Services     []string  `json:"services"`
	Ports        []string  `json:"ports"`
	RichRules    []string  `json:"richRules"`
	HasUfw       bool      `json:"hasUfw"`
	UfwStatus    string    `json:"ufwStatus"`
	Iptables     string    `json:"iptables"`
	Rules        []IptRule `json:"rules"`
	Nft          string    `json:"nft"`
	Message      string    `json:"message"`
}

// IptRule 是解析后的一条 iptables 规则（-S 输出里的一行）。
type IptRule struct {
	Chain  string `json:"chain"`
	Target string `json:"target"`
	Proto  string `json:"proto"`
	Src    string `json:"src"`
	Dst    string `json:"dst"`
	Dport  string `json:"dport"`
	Sport  string `json:"sport"`
	InIf   string `json:"inIf"`
	OutIf  string `json:"outIf"`
	State  string `json:"state"`
	Note   string `json:"note"`
	Raw    string `json:"raw"`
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
	info.Rules = parseIptables(sections["IPT"])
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

// parseIptables 把 `iptables -S` 的每行拆成结构化规则，并给出一句中文说明。
func parseIptables(text string) []IptRule {
	rules := make([]IptRule, 0, 64)
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if !strings.HasPrefix(line, "-A ") {
			continue
		}
		f := strings.Fields(line)
		r := IptRule{Raw: line}
		for i := 0; i+1 < len(f); i++ {
			val := f[i+1]
			switch f[i] {
			case "-A":
				r.Chain = val
			case "-p":
				r.Proto = val
			case "--dport":
				r.Dport = val
			case "--sport":
				r.Sport = val
			case "-s":
				r.Src = val
			case "-d":
				r.Dst = val
			case "-i":
				r.InIf = val
			case "-o":
				r.OutIf = val
			case "-j":
				r.Target = val
			case "--ctstate":
				r.State = val
			}
		}
		r.Note = iptNote(r)
		rules = append(rules, r)
	}
	return rules
}

func iptNote(r IptRule) string {
	var b strings.Builder
	switch strings.ToUpper(r.Target) {
	case "ACCEPT":
		b.WriteString("允许")
	case "DROP":
		b.WriteString("丢弃（不回任何包）")
	case "REJECT":
		b.WriteString("拒绝（回一个拒绝包）")
	case "MASQUERADE":
		b.WriteString("出网做源地址转换（NAT）")
	case "SNAT":
		b.WriteString("改写源地址")
	case "DNAT":
		b.WriteString("改写目标地址（端口映射）")
	case "RETURN":
		b.WriteString("返回上级链继续判断")
	case "LOG":
		b.WriteString("只记日志，不拦")
	default:
		if r.Target != "" {
			b.WriteString("跳到 " + r.Target + " 链")
		} else {
			b.WriteString("（无动作）")
		}
	}

	var cond []string
	if r.State != "" {
		cond = append(cond, "连接状态 "+strings.ToUpper(r.State))
	}
	if r.Proto != "" && r.Proto != "all" {
		p := strings.ToUpper(r.Proto)
		if r.Dport != "" {
			p += " 端口 " + r.Dport
		} else if r.Sport != "" {
			p += " 源端口 " + r.Sport
		}
		cond = append(cond, p)
	}
	if r.Src != "" && r.Src != "0.0.0.0/0" && r.Src != "::/0" {
		cond = append(cond, "来源 "+r.Src)
	}
	if r.Dst != "" && r.Dst != "0.0.0.0/0" && r.Dst != "::/0" {
		cond = append(cond, "去往 "+r.Dst)
	}
	if r.InIf != "" {
		cond = append(cond, "从 "+r.InIf+" 进来")
	}
	if r.OutIf != "" {
		cond = append(cond, "从 "+r.OutIf+" 出去")
	}
	if len(cond) > 0 {
		b.WriteString("：")
		b.WriteString(strings.Join(cond, "、"))
	}
	return b.String()
}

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
	case "add-ports":
		// 批量放行：8080/tcp,3306/tcp，最后统一 reload
		cmd = batchPortsCmd(arg, "--add-port=")
		if cmd == "" {
			return "", errors.New("先填端口，多个用逗号或空格分隔，例如：8080/tcp 3306/tcp")
		}
	case "remove-ports":
		cmd = batchPortsCmd(arg, "--remove-port=")
		if cmd == "" {
			return "", errors.New("先填端口，多个用逗号或空格分隔")
		}
	case "add-service", "remove-service":
		name := strings.TrimSpace(arg)
		if !reServiceName.MatchString(name) {
			return "", errors.New("服务名不合法，例如 http、https、mysql")
		}
		flag := "--add-service="
		if action == "remove-service" {
			flag = "--remove-service="
		}
		cmd = "firewall-cmd --permanent " + flag + name + " && firewall-cmd --reload"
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

// batchPortsCmd 把 "8080/tcp, 3306/tcp" 拼成一串 firewall-cmd 命令。
func batchPortsCmd(arg, verb string) string {
	parts := strings.FieldsFunc(arg, func(r rune) bool {
		return r == ',' || r == '，' || r == ' ' || r == '\t' || r == '\n' || r == ';' || r == '、'
	})
	var b strings.Builder
	n := 0
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" || !rePort.MatchString(p) {
			continue
		}
		b.WriteString("firewall-cmd --permanent " + verb + p + " 2>&1; ")
		n++
	}
	if n == 0 {
		return ""
	}
	b.WriteString("firewall-cmd --reload")
	return b.String()
}
