package main

import (
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// 路由表 / 路由策略：查看、新建、删除，并判断重启后是否还在

type RouteEntry struct {
	Table string `json:"table"`
	Dst   string `json:"dst"`
	Via   string `json:"via"`
	Dev   string `json:"dev"`
	Src   string `json:"src"`
	Proto string `json:"proto"`
	Scope string `json:"scope"`
	Kind  string `json:"kind"` // default | connected | static | system | policy
}

type RouteRule struct {
	Prio  string `json:"prio"`
	From  string `json:"from"`
	To    string `json:"to"`
	Table string `json:"table"`
	Mark  string `json:"mark"`
	Raw   string `json:"raw"`
}

type RouteTable struct {
	Name   string       `json:"name"`
	ID     string       `json:"id"`
	Routes []RouteEntry `json:"routes"`
	Kind   string       `json:"kind"` // main | policy | system
}

type RouteInfo struct {
	Tables    []RouteTable `json:"tables"`
	Rules     []RouteRule  `json:"rules"`
	Persisted bool         `json:"persisted"`
	Hints     []string     `json:"hints"`
	Message   string       `json:"message"`
}

var reSafeArg = regexp.MustCompile(`^[0-9a-zA-Z.:/_\-\[\]]+$`)

// RouteInfo 读取路由表与路由策略，并检测是否有开机持久化配置。
func (a *App) RouteInfo(termID string) (RouteInfo, error) {
	e := a.entry(termID)
	if e == nil {
		return RouteInfo{}, errors.New("会话已断开：重新连接后再试")
	}
	info := RouteInfo{Tables: []RouteTable{}, Rules: []RouteRule{}}

	out, _ := e.Client.Exec("sh -c 'ip route show table all 2>/dev/null'")
	order := []string{}
	byTable := map[string]*RouteTable{}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || !strings.Contains(line, " ") {
			continue
		}
		entry := RouteEntry{Table: "main"}
		fields := strings.Fields(line)
		for i := 0; i < len(fields); i++ {
			switch fields[i] {
			case "table":
				if i+1 < len(fields) {
					entry.Table = fields[i+1]
					i++
				}
			case "via":
				if i+1 < len(fields) {
					entry.Via = fields[i+1]
					i++
				}
			case "dev":
				if i+1 < len(fields) {
					entry.Dev = fields[i+1]
					i++
				}
			case "src":
				if i+1 < len(fields) {
					entry.Src = fields[i+1]
					i++
				}
			case "proto":
				if i+1 < len(fields) {
					entry.Proto = fields[i+1]
					i++
				}
			case "scope":
				if i+1 < len(fields) {
					entry.Scope = fields[i+1]
					i++
				}
			}
			_ = i
		}
		if fields[0] == "default" || strings.HasPrefix(fields[0], "default") {
			entry.Dst = "default"
			if strings.Contains(fields[0], "via") && entry.Via == "" {
				for i, f := range fields {
					if f == "via" && i+1 < len(fields) {
						entry.Via = fields[i+1]
					}
				}
			}
		} else {
			entry.Dst = fields[0]
		}
		if entry.Dst == "" {
			continue
		}
		t := byTable[entry.Table]
		if t == nil {
			t = &RouteTable{Name: entry.Table, ID: entry.Table}
			byTable[entry.Table] = t
			order = append(order, entry.Table)
		}
		t.Routes = append(t.Routes, entry)
	}
	for _, name := range order {
		info.Tables = append(info.Tables, *byTable[name])
	}

	out2, _ := e.Client.Exec("sh -c 'ip rule show 2>/dev/null'")
	for _, line := range strings.Split(out2, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		rule := RouteRule{Raw: line}
		fields := strings.Fields(line)
		if len(fields) > 0 {
			rule.Prio = strings.TrimSuffix(fields[0], ":")
		}
		for i := 0; i < len(fields); i++ {
			switch fields[i] {
			case "from":
				if i+1 < len(fields) {
					rule.From = fields[i+1]
					i++
				}
			case "to":
				if i+1 < len(fields) {
					rule.To = fields[i+1]
					i++
				}
			case "lookup":
				if i+1 < len(fields) {
					rule.Table = fields[i+1]
					i++
				}
			case "fwmark":
				if i+1 < len(fields) {
					rule.Mark = fields[i+1]
					i++
				}
			}
		}
		info.Rules = append(info.Rules, rule)
	}

	// 标记：哪些表是策略表、哪些是系统表；哪些路由是"真正在用"的
	ruleTables := map[string]bool{}
	for _, r := range info.Rules {
		if r.Table != "" && r.Table != "local" && r.Table != "main" && r.Table != "default" {
			ruleTables[r.Table] = true
		}
	}
	for ti := range info.Tables {
		t := &info.Tables[ti]
		switch {
		case t.Name == "main" || t.Name == "254":
			t.Kind = "main"
		case ruleTables[t.Name]:
			t.Kind = "policy"
		default:
			t.Kind = "system"
		}
		for ei := range t.Routes {
			r := &t.Routes[ei]
			switch {
			case r.Dst == "default":
				r.Kind = "default"
			case t.Kind == "policy":
				r.Kind = "policy"
			case t.Kind == "system":
				r.Kind = "system"
			case strings.Contains(r.Dst, "multicast") || strings.Contains(r.Dst, "broadcast") ||
				strings.HasPrefix(r.Dst, "224.") || strings.HasPrefix(r.Dst, "239.") ||
				strings.HasPrefix(r.Dst, "ff") || strings.HasPrefix(r.Dst, "fe80") ||
				strings.HasPrefix(r.Dst, "127.") || strings.HasPrefix(r.Dst, "169.254"):
				r.Kind = "system"
			case r.Dev != "" && (strings.HasPrefix(r.Dev, "docker") || strings.HasPrefix(r.Dev, "br-") ||
				strings.HasPrefix(r.Dev, "veth") || strings.HasPrefix(r.Dev, "cni") ||
				strings.HasPrefix(r.Dev, "flannel") || strings.HasPrefix(r.Dev, "cali") ||
				strings.HasPrefix(r.Dev, "virbr")):
				r.Kind = "system"
			case r.Proto == "kernel" && (r.Scope == "link" || r.Scope == "host"):
				r.Kind = "connected"
			default:
				r.Kind = "static"
			}
		}
	}

	// 持久化检测：rc.local / netplan / network-scripts / systemd-networkd
	check := `H=""
[ -f /etc/rc.local ] && grep -q "ip route\|ip rule" /etc/rc.local 2>/dev/null && H="$H/etc/rc.local;"
ls /etc/netplan/*.yaml >/dev/null 2>&1 && grep -q "routes:" /etc/netplan/*.yaml 2>/dev/null && H="$H/etc/netplan;"
ls /etc/sysconfig/network-scripts/route-* >/dev/null 2>&1 && H="$H/etc/sysconfig/network-scripts;"
ls /etc/systemd/network/*.network >/dev/null 2>&1 && grep -q "\[Route\]" /etc/systemd/network/*.network 2>/dev/null && H="$H/etc/systemd/network;"
grep -rqs "ip route add" /etc/network/if-up.d /etc/NetworkManager/dispatcher.d 2>/dev/null && H="$H/NetworkManager-dispatcher;"
echo "$H"`
	pout, _ := e.Client.Exec("sh -c " + shellQuote(check))
	pout = strings.TrimSpace(pout)
	if pout != "" {
		info.Persisted = true
		for _, h := range strings.Split(strings.Trim(pout, ";"), ";") {
			if h != "" {
				info.Hints = append(info.Hints, h+" 里有路由配置，重启会恢复这部分")
			}
		}
	} else {
		info.Hints = append(info.Hints, "没找到开机持久化配置：现在这些路由/策略是运行时的，重启后会丢失")
	}
	return info, nil
}

// RouteAdd 新建一条路由；persist=true 时同时写进 /etc/rc.local，重启后自动恢复。
func (a *App) RouteAdd(termID, dst, via, dev, table string, persist bool) (string, error) {
	e := a.entry(termID)
	if e == nil {
		return "", errors.New("会话已断开：重新连接后再试")
	}
	dst = strings.TrimSpace(dst)
	if dst == "" || !reSafeArg.MatchString(dst) {
		return "", errors.New("目标网段写法不对，例如 10.0.0.0/24 或 default")
	}
	args := []string{"ip", "route", "add", dst}
	if v := strings.TrimSpace(via); v != "" {
		if !reSafeArg.MatchString(v) {
			return "", errors.New("网关写法不对")
		}
		args = append(args, "via", v)
	}
	if d := strings.TrimSpace(dev); d != "" {
		args = append(args, "dev", d)
	}
	if t := strings.TrimSpace(table); t != "" && t != "main" {
		args = append(args, "table", t)
	}
	cmdline := strings.Join(args, " ")
	out, _ := e.Client.Exec("sh -c " + shellQuote(cmdline+" 2>&1"))
	res := strings.TrimSpace(out)
	if res != "" && (strings.Contains(res, "Error") || strings.Contains(res, "RTNETLINK") || strings.Contains(res, "exists")) {
		return res, errors.New(res)
	}
	msg := "已添加：" + dst
	if persist {
		if note, err := persistRoute(e, cmdline); err != nil {
			return msg, fmt.Errorf("路由已加，但写开机自启失败：%v", err)
		} else {
			msg += "；" + note
		}
	}
	return msg, nil
}

// persistRoute 把一条 ip route 命令写进 /etc/rc.local，保证重启后自动执行。
func persistRoute(e *termEntry, cmdline string) (string, error) {
	b64 := base64.StdEncoding.EncodeToString([]byte(cmdline))
	script := fmt.Sprintf(`LINE=$(echo %s | base64 -d)
if [ "$(id -u)" != "0" ]; then echo "FAIL 需要 root 才能写 /etc/rc.local"; exit 0; fi
if [ ! -f /etc/rc.local ]; then
  printf '#!/bin/bash\n# added by emterm\n\nexit 0\n' > /etc/rc.local
  chmod +x /etc/rc.local
fi
if grep -qF "$LINE" /etc/rc.local 2>/dev/null; then echo "OK 已在 /etc/rc.local 里"; exit 0; fi
if grep -q '^exit 0' /etc/rc.local; then
  sed -i "0,/^exit 0/s//$LINE\nexit 0/" /etc/rc.local
else
  printf '%%s\n' "$LINE" >> /etc/rc.local
fi
if grep -qF "$LINE" /etc/rc.local; then echo "OK 已写入 /etc/rc.local（重启自动执行）"; else echo "FAIL 写入失败"; fi`, shellQuote(b64))
	out, _ := e.Client.Exec("sh -c " + shellQuote(script))
	if strings.Contains(out, "FAIL") {
		return "", fmt.Errorf("%s", strings.TrimSpace(strings.Replace(out, "FAIL", "", 1)))
	}
	return "已写入 /etc/rc.local（重启自动执行）", nil
}

// RouteDel 删除一条路由。
func (a *App) RouteDel(termID, dst, via, dev, table string) (string, error) {
	e := a.entry(termID)
	if e == nil {
		return "", errors.New("会话已断开：重新连接后再试")
	}
	dst = strings.TrimSpace(dst)
	if dst == "" || !reSafeArg.MatchString(dst) {
		return "", errors.New("目标网段写法不对")
	}
	args := []string{"ip", "route", "del", dst}
	if v := strings.TrimSpace(via); v != "" && reSafeArg.MatchString(v) {
		args = append(args, "via", v)
	}
	if d := strings.TrimSpace(dev); d != "" {
		args = append(args, "dev", d)
	}
	if t := strings.TrimSpace(table); t != "" && t != "main" {
		args = append(args, "table", t)
	}
	out, _ := e.Client.Exec("sh -c " + shellQuote(strings.Join(args, " ")+" 2>&1"))
	if strings.Contains(out, "No such process") || strings.Contains(out, "Cannot find") {
		return "没找到这条路由，可能已经被删了", nil
	}
	return "已删除：" + dst, nil
}

// RuleAdd 新建一条路由策略。
func (a *App) RuleAdd(termID, from, table, prio string) (string, error) {
	e := a.entry(termID)
	if e == nil {
		return "", errors.New("会话已断开：重新连接后再试")
	}
	table = strings.TrimSpace(table)
	if table == "" || !reSafeArg.MatchString(table) {
		return "", errors.New("路由表不能为空（可以是表名，也可以是数字）")
	}
	args := []string{"ip", "rule", "add"}
	if f := strings.TrimSpace(from); f != "" {
		if !reSafeArg.MatchString(f) {
			return "", errors.New("来源地址写法不对")
		}
		args = append(args, "from", f)
	}
	if p := strings.TrimSpace(prio); p != "" {
		if !reSafeArg.MatchString(p) {
			return "", errors.New("优先级必须是数字")
		}
		args = append(args, "pref", p)
	}
	args = append(args, "lookup", table)
	out, _ := e.Client.Exec("sh -c " + shellQuote(strings.Join(args, " ")+" 2>&1"))
	res := strings.TrimSpace(out)
	if strings.Contains(res, "Error") || strings.Contains(res, "RTNETLINK") {
		return res, errors.New(res)
	}
	return fmt.Sprintf("已添加策略：from %s → 表 %s", emptyDash(from), table), nil
}

// RuleDel 删除一条路由策略。
func (a *App) RuleDel(termID, from, table, prio string) (string, error) {
	e := a.entry(termID)
	if e == nil {
		return "", errors.New("会话已断开：重新连接后再试")
	}
	args := []string{"ip", "rule", "del"}
	if f := strings.TrimSpace(from); f != "" && reSafeArg.MatchString(f) {
		args = append(args, "from", f)
	}
	if p := strings.TrimSpace(prio); p != "" && reSafeArg.MatchString(p) {
		args = append(args, "pref", p)
	}
	if t := strings.TrimSpace(table); t != "" && reSafeArg.MatchString(t) {
		args = append(args, "table", t)
	}
	if len(args) == 3 {
		return "", errors.New("至少给出来源、优先级或路由表之一")
	}
	out, _ := e.Client.Exec("sh -c " + shellQuote(strings.Join(args, " ")+" 2>&1"))
	if strings.Contains(out, "No such") {
		return "没找到这条策略", nil
	}
	return "已删除策略", nil
}

func emptyDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "default"
	}
	return s
}
