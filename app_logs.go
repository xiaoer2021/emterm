package main

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

/*
日志：不只是把 tail 出来，而是"读得懂"。

做法：
  1. 抓最近 N 小时的 journal（含 info，否则看不到 "Started xxx"），或者退回 /var/log 文件；
  2. 按规则分类（服务启停 / 登录认证 / OOM / 磁盘 / 网络 / 防火墙 / 装包 / 内核 / 报错）；
  3. 把"长得一样"的行归并成一组（IP、端口、数字、ID 归一化），给出次数和最近时间；
  4. 生成几句人话摘要，直接告诉用户这几天发生了什么。
*/

type LogEntry struct {
	Time     string `json:"time"`
	Unit     string `json:"unit"`
	Level    string `json:"level"`
	Category string `json:"category"`
	Message  string `json:"message"`
	Raw      string `json:"raw"`
}

type LogGroup struct {
	Category string `json:"category"`
	Level    string `json:"level"`
	Sample   string `json:"sample"`
	Count    int    `json:"count"`
	First    string `json:"first"`
	Last     string `json:"last"`
	Raw      string `json:"raw"`
}

type LogResult struct {
	Source  string         `json:"source"`
	Hours   int            `json:"hours"`
	Scanned int            `json:"scanned"`
	Entries []LogEntry     `json:"entries"`
	Groups  []LogGroup     `json:"groups"`
	Summary []string       `json:"summary"`
	Counts  map[string]int `json:"counts"`
	Total   int            `json:"total"`
	Message string         `json:"message"`
}

var logRules = []struct {
	cat string
	re  *regexp.Regexp
}{
	{"oom", regexp.MustCompile(`(?i)out of memory|oom-kill|killed process|oom_reaper`)},
	{"disk", regexp.MustCompile(`(?i)no space left|disk quota|read-only file system|filesystem.*full|i/o error`)},
	{"reboot", regexp.MustCompile(`(?i)Linux version|Startup finished in|reached target (Reboot|Shutdown)|systemd-shutdown|Journal started`)},
	{"firewall", regexp.MustCompile(`(?i)firewalld|firewall-cmd|iptables|nftables|rule .*(added|removed)|RELOADING|zone .*(changed|added)`)},
	{"auth", regexp.MustCompile(`(?i)failed password|invalid user|authentication failure|access denied|too many authentication failures|pam_unix\(sshd:auth\)|accepted (password|publickey)|session opened for user`)},
	{"service", regexp.MustCompile(`(?i)(started|stopped|starting|stopping|reloading|reloaded|deactivated|failed to start|failed|main process exited|service .* (entered|left) failed state|succeeded)`)},
	{"pkg", regexp.MustCompile(`(?i)(dnf|yum|apt|dpkg|rpm).*(install|upgrade|remove|update|transaction|reloading)`)},
	{"kernel", regexp.MustCompile(`(?i)kernel:.*(bug:|panic|segfault|general protection|call trace|hardware error|mce)`)},
	{"net", regexp.MustCompile(`(?i)link is (down|up)|carrier (lost|acquired)|connection refused|connection reset|network is unreachable|no route to host|timed out|broken pipe`)},
	{"app", regexp.MustCompile(`(?i)\b(fatal|critical|crit|emerg|alert|exception|traceback|panic|error|failed|denied)\b`)},
}

// 时间线里只放"值得看"的类别
var timelineCats = map[string]bool{
	"service": true, "auth": true, "oom": true, "disk": true, "firewall": true,
	"pkg": true, "kernel": true, "reboot": true, "net": true, "app": true,
}

var reErrLevel = regexp.MustCompile(`(?i)\b(error|err|failed|failure|fatal|critical|crit|panic|emerg|alert)\b`)
var reWarnLevel = regexp.MustCompile(`(?i)\b(warn|warning|deprecated)\b`)

func (a *App) LogQuery(termID string, hours int) (LogResult, error) {
	e := a.entry(termID)
	if e == nil {
		return LogResult{}, errors.New("会话已断开：重新连接后再看日志")
	}
	if hours <= 0 || hours > 720 {
		hours = 72
	}
	// 注意：不加 -p 过滤，否则看不到 info 级别的 "Started xxx.service"
	script := fmt.Sprintf(`sh -c '
if command -v journalctl >/dev/null 2>&1; then
  echo __SRC__journalctl
  journalctl --since "-%dh" --no-pager -o short-iso -n 8000 2>/dev/null || true
else
  echo __SRC__file
  for f in /var/log/messages /var/log/syslog /var/log/secure /var/log/auth.log /var/log/kern.log; do
    [ -f "$f" ] && { echo "=== $f"; tail -n 1500 "$f" 2>/dev/null; }
  done
fi
'`, hours)

	out, err := e.Client.Exec(script)
	if err != nil && strings.TrimSpace(out) == "" {
		return LogResult{}, fmt.Errorf("读取日志失败：%v", err)
	}

	res := LogResult{Counts: map[string]int{}, Entries: []LogEntry{}, Groups: []LogGroup{}, Hours: hours}
	lines := strings.Split(out, "\n")
	type bucket struct {
		group LogGroup
		raw   string
	}
	groups := map[string]*bucket{}
	var order []string
	ipRe := regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}\b`)
	numRe := regexp.MustCompile(`\b\d+\b`)
	hexRe := regexp.MustCompile(`\b[0-9a-f]{8,}\b`)

	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "__SRC__") {
			res.Source = strings.TrimPrefix(line, "__SRC__")
			continue
		}
		if strings.HasPrefix(line, "===") {
			continue
		}
		entry, ok := parseLogLine(line)
		if !ok {
			continue
		}
		res.Scanned++
		if entry.Category == "other" {
			continue
		}
		if entry.Category == "app" && entry.Level == "info" {
			continue // 普通 info 里的 error 字样噪声太多
		}
		res.Entries = append(res.Entries, entry)
		res.Counts[entry.Category]++

		sig := entry.Message
		sig = ipRe.ReplaceAllString(sig, "<ip>")
		sig = hexRe.ReplaceAllString(sig, "<id>")
		sig = numRe.ReplaceAllString(sig, "<n>")
		if len(sig) > 140 {
			sig = sig[:140]
		}
		key := entry.Category + "|" + sig
		g, ok2 := groups[key]
		if !ok2 {
			groups[key] = &bucket{group: LogGroup{
				Category: entry.Category,
				Level:    entry.Level,
				Sample:   entry.Message,
				First:    entry.Time,
				Last:     entry.Time,
				Raw:      entry.Raw,
				Count:    1,
			}}
			order = append(order, key)
			continue
		}
		g.group.Count++
		g.group.Last = entry.Time
		g.group.Raw = entry.Raw
		if entry.Level == "err" {
			g.group.Level = "err"
		}
	}

	for _, k := range order {
		res.Groups = append(res.Groups, groups[k].group)
	}
	sort.SliceStable(res.Groups, func(i, j int) bool {
		if res.Groups[i].Count != res.Groups[j].Count {
			return res.Groups[i].Count > res.Groups[j].Count
		}
		return res.Groups[i].Last > res.Groups[j].Last
	})
	if len(res.Groups) > 80 {
		res.Groups = res.Groups[:80]
	}

	// 时间线：新的在前，只留重要类别
	tl := make([]LogEntry, 0, len(res.Entries))
	for _, en := range res.Entries {
		if timelineCats[en.Category] {
			tl = append(tl, en)
		}
	}
	for i, j := 0, len(tl)-1; i < j; i, j = i+1, j-1 {
		tl[i], tl[j] = tl[j], tl[i]
	}
	if len(tl) > 600 {
		tl = tl[:600]
	}
	res.Entries = tl
	res.Total = len(tl)

	res.Summary = buildSummary(res)
	if res.Scanned == 0 {
		res.Message = "这段时间 journal 里没有读数（可能没启 journald）"
	}
	return res, nil
}

// buildSummary 把分类计数变成几句人话。
func buildSummary(res LogResult) []string {
	var out []string
	c := res.Counts
	pick := func(cat string) (LogGroup, bool) {
		for _, g := range res.Groups {
			if g.Category == cat {
				return g, true
			}
		}
		return LogGroup{}, false
	}

	if g, ok := pick("reboot"); ok {
		out = append(out, fmt.Sprintf("系统重启过 %d 次（最近 %s）", g.Count, g.Last))
	}
	if n := c["service"]; n > 0 {
		if g, ok := pick("service"); ok {
			out = append(out, fmt.Sprintf("服务有 %d 条启停/失败记录，最频繁的是「%s」× %d（最近 %s）", n, trimMsg(g.Sample, 46), g.Count, g.Last))
		}
	}
	if n := c["auth"]; n > 0 {
		fails := 0
		ips := map[string]bool{}
		for _, e := range res.Entries {
			if e.Category != "auth" {
				continue
			}
			if strings.Contains(strings.ToLower(e.Message), "failed") || strings.Contains(strings.ToLower(e.Message), "invalid") {
				fails++
				if m := regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}\b`).FindString(e.Message); m != "" {
					ips[m] = true
				}
			}
		}
		if fails > 0 {
			out = append(out, fmt.Sprintf("登录失败 %d 次%s", fails, ipHint(ips)))
		} else {
			out = append(out, fmt.Sprintf("登录/会话事件 %d 条", n))
		}
	}
	if n := c["oom"]; n > 0 {
		out = append(out, fmt.Sprintf("内存不足：内核杀进程 %d 次（最先看这几条）", n))
	}
	if n := c["disk"]; n > 0 {
		out = append(out, fmt.Sprintf("磁盘/文件系统异常 %d 条（空间不足或只读）", n))
	}
	if n := c["firewall"]; n > 0 {
		out = append(out, fmt.Sprintf("防火墙规则变动 %d 条（firewalld/iptables）", n))
	}
	if n := c["pkg"]; n > 0 {
		if g, ok := pick("pkg"); ok {
			out = append(out, fmt.Sprintf("装包/升级 %d 条，最近：%s", n, trimMsg(g.Sample, 50)))
		}
	}
	if n := c["kernel"]; n > 0 {
		out = append(out, fmt.Sprintf("内核异常 %d 条（panic/segfault 之类）", n))
	}
	if n := c["net"]; n > 0 {
		out = append(out, fmt.Sprintf("网络异常 %d 条（网卡状态/连接被拒）", n))
	}
	if n := c["app"]; n > 0 {
		if g, ok := pick("app"); ok {
			out = append(out, fmt.Sprintf("报错 %d 条，最多的是「%s」× %d（最近 %s）", n, trimMsg(g.Sample, 46), g.Count, g.Last))
		}
	}
	if len(out) == 0 {
		out = append(out, "这段时间没有发现异常事件")
	}
	return out
}

func ipHint(ips map[string]bool) string {
	if len(ips) == 0 {
		return ""
	}
	list := make([]string, 0, len(ips))
	for ip := range ips {
		list = append(list, ip)
	}
	sort.Strings(list)
	if len(list) > 3 {
		return fmt.Sprintf("（主要来自 %s 等 %d 个 IP）", strings.Join(list[:3], "、"), len(list))
	}
	return "（来自 " + strings.Join(list, "、") + "）"
}

func trimMsg(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

var reJournal = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2}T[\d:]+[+-]\d{4}|\w{3}\s+\d+\s+[\d:]+)\s+(\S+)\s+([^:\[]+)(?:\[(\d+)\])?:\s*(.*)$`)

func parseLogLine(line string) (LogEntry, bool) {
	m := reJournal.FindStringSubmatch(line)
	if m == nil {
		return LogEntry{}, false
	}
	ts := m[1]
	unit := strings.TrimSpace(m[3])
	msg := strings.TrimSpace(m[5])
	if msg == "" {
		return LogEntry{}, false
	}
	short := ts
	if len(ts) >= 16 && strings.Contains(ts, "T") {
		short = ts[5:16]
		short = strings.Replace(short, "T", " ", 1)
	}
	entry := LogEntry{Time: short, Raw: line}
	if i := strings.Index(unit, ".service"); i > 0 {
		unit = unit[:i]
	}
	entry.Unit = unit
	entry.Message = msg
	entry.Level = "info"
	if reErrLevel.MatchString(msg) {
		entry.Level = "err"
	} else if reWarnLevel.MatchString(msg) {
		entry.Level = "warn"
	}

	cat := "other"
	for _, r := range logRules {
		if r.re.MatchString(msg) {
			cat = r.cat
			break
		}
	}
	entry.Category = cat
	return entry, true
}

// LogTail 读一个指定文件（或 journalctl -u 服务）的尾部，用于"看原文"。
func (a *App) LogTail(termID, target string, lines int) (string, error) {
	e := a.entry(termID)
	if e == nil {
		return "", errors.New("会话已断开：重新连接后再看日志")
	}
	if lines <= 0 || lines > 2000 {
		lines = 200
	}
	target = strings.TrimSpace(target)
	if target == "" {
		return "", errors.New("没有指定文件")
	}
	var cmd string
	if strings.HasPrefix(target, "/") {
		if !strings.HasPrefix(target, "/var/log/") {
			return "", errors.New("只支持读取 /var/log 下的文件")
		}
		cmd = "tail -n " + strconv.Itoa(lines) + " " + shellQuote(target) + " 2>&1"
	} else if regexp.MustCompile(`^[A-Za-z0-9@._-]+$`).MatchString(target) {
		cmd = "journalctl -u " + target + " -n " + strconv.Itoa(lines) + " --no-pager -o short-iso 2>&1"
	} else {
		return "", errors.New("路径或服务名不合法")
	}
	out, err := e.Client.Exec("sh -c " + shellQuote(cmd))
	if err != nil && strings.TrimSpace(out) == "" {
		return "", fmt.Errorf("读取失败：%v", err)
	}
	return out, nil
}
