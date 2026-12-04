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

// LogInsight 一条"人话结论"：主题 + 影响 + 建议。
type LogInsight struct {
	Key     string   `json:"key"`
	Level   string   `json:"level"` // bad | warn | info | ok
	Kind    string   `json:"kind"`  // 故障 | 告警 | 提示 | 正常
	Cat     string   `json:"cat"`
	Title   string   `json:"title"`
	Meaning string   `json:"meaning"`
	Impact  string   `json:"impact"`
	Advice  string   `json:"advice"`
	Count   int      `json:"count"`
	Sample  string   `json:"sample"`
	Time    string   `json:"time"`
	Unit    string   `json:"unit"`
	Span    string   `json:"span"`
	Context []string `json:"context"`
}

// LogIssue 一条"具体报错"：原文 + 次数 + 来源 + 原因 + 建议。
type LogIssue struct {
	Key      string `json:"key"`
	Level    string `json:"level"` // err | warn
	Category string `json:"category"`
	Message  string `json:"message"`
	Sample   string `json:"sample"`
	Count    int    `json:"count"`
	First    string `json:"first"`
	Last     string `json:"last"`
	Unit     string `json:"unit"`
	Cause    string `json:"cause"`
	Advice   string `json:"advice"`
}

type LogResult struct {
	Source   string         `json:"source"`
	Hours    int            `json:"hours"`
	Scanned  int            `json:"scanned"`
	Entries  []LogEntry     `json:"entries"`
	Groups   []LogGroup     `json:"groups"`
	Issues   []LogIssue     `json:"issues"`
	Summary  []string       `json:"summary"`
	Insights []LogInsight   `json:"insights"`
	Counts   map[string]int `json:"counts"`
	Total    int            `json:"total"`
	Message  string         `json:"message"`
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
	res.Insights = buildInsights(res)
	res.Issues = buildIssues(res)
	if res.Scanned == 0 {
		res.Message = "这段时间 journal 里没有读数（可能没启 journald）"
	}
	return res, nil
}

// buildInsights 把日志归纳成"主题 + 是否要紧 + 怎么办"，让人一眼看懂。
func buildInsights(res LogResult) []LogInsight {
	var out []LogInsight
	c := res.Counts
	add := func(i LogInsight) { out = append(out, i) }

	firstOf := func(cat string) (LogGroup, bool) {
		for _, g := range res.Groups {
			if g.Category == cat {
				return g, true
			}
		}
		return LogGroup{}, false
	}
	countPhrase := func(re *regexp.Regexp) (int, string, string) {
		n := 0
		sample, last := "", ""
		for _, e := range res.Entries {
			msg := e.Message + " " + e.Raw
			if re.MatchString(msg) {
				n++
				if sample == "" {
					sample = trimMsg(e.Message, 60)
					last = e.Time
				}
			}
		}
		return n, sample, last
	}

	// 1) 内存
	if n := c["oom"]; n > 0 {
		g, _ := firstOf("oom")
		add(LogInsight{Key: "oom", Cat: "oom", Level: "bad", Title: "内存被打满，内核杀过进程", Count: n, Sample: trimMsg(g.Sample, 60), Time: g.Last,
			Meaning: "系统内存不够用，内核直接 kill 了占内存最多的进程（常见于 Java/容器没限制堆大小）。",
			Advice:  "查这几个进程的 -Xmx / 容器 mem_limit，或者加 swap、加内存。"})
	}

	// 2) 磁盘
	if n := c["disk"]; n > 0 {
		g, _ := firstOf("disk")
		add(LogInsight{Key: "disk", Cat: "disk", Level: "bad", Title: "磁盘空间/文件系统出问题", Count: n, Sample: trimMsg(g.Sample, 60), Time: g.Last,
			Meaning: "出现「No space left」或只读文件系统，写入会失败、服务可能起不来。",
			Advice:  "df -h 看哪个分区满了，清理日志（journalctl --vacuum-size=500M）或扩容。"})
	}

	// 3) 登录失败 / 爆破
	failN, failSample, failTime := countPhrase(regexp.MustCompile(`(?i)failed password|invalid user|authentication failure`))
	if failN > 0 {
		lvl, title, meaning, advice := "warn", "有登录失败记录", "有人用错密码或脚本配错账号登录过。", "确认是不是你自己/自动化脚本；不是就改密码。"
		if failN >= 30 {
			lvl, title = "bad", "疑似有人在猜 SSH 密码（爆破）"
			meaning = "短时间内大量 Failed password / Invalid user，来自外部 IP 的暴力破解。"
			advice = "装 fail2ban，或改 SSH 端口、禁止 root 密码登录（PasswordAuthentication no）。"
		}
		add(LogInsight{Key: "auth-fail", Cat: "auth", Level: lvl, Title: title, Count: failN, Sample: failSample, Time: failTime, Meaning: meaning, Advice: advice})
	}

	// 4) 会话/登录正常事件
	sessN, _, _ := countPhrase(regexp.MustCompile(`(?i)Started Session .* of User|session opened for user|new session`))
	if sessN >= 50 && failN == 0 {
		add(LogInsight{Key: "session", Cat: "auth", Level: "info", Title: "会话开启很频繁（一般是你自己或脚本）", Count: sessN,
			Meaning: "systemd-logind 记录到大量 session 开启，SSH 登录、cron、CI 拉起的 shell 都会产生这种记录，本身不是故障。",
			Advice:  "如果不是你在操作，查一下定时任务（crontab -l）和监控探活。"})
	}

	// 5) 服务启动失败 / 反复重启
	started := map[string]int{}
	failedN := 0
	failedSample, failedTime := "", ""
	reStarted := regexp.MustCompile(`(?i)Started (.+?)\.?$`)
	for _, e := range res.Entries {
		if e.Category != "service" {
			continue
		}
		if m := reStarted.FindStringSubmatch(strings.TrimSpace(e.Message)); m != nil {
			started[strings.TrimSpace(m[1])]++
		}
		if regexp.MustCompile(`(?i)failed to start|main process exited|entered failed state|Failed with result`).MatchString(e.Message) {
			failedN++
			if failedSample == "" {
				failedSample, failedTime = trimMsg(e.Message, 60), e.Time
			}
		}
	}
	if failedN > 0 {
		add(LogInsight{Key: "svc-failed", Cat: "service", Level: "bad", Title: "有服务启动失败", Count: failedN, Sample: failedSample, Time: failedTime,
			Meaning: "systemd 报了 failed to start / main process exited，说明服务起不来或起来就挂。",
			Advice:  "journalctl -u <服务名> -n 100 看具体原因（端口占用、配置错误、权限）。"})
	}
	for unit, n := range started {
		if n >= 15 {
			add(LogInsight{Key: "svc-loop-" + unit, Cat: "service", Level: "warn", Title: fmt.Sprintf("「%s」在反复启动 %d 次", unit, n), Count: n,
				Meaning: "同一个服务在这段时间被启动了非常多次，通常是崩溃后被自动拉起（重启循环）。",
				Advice:  "systemctl status " + unit + "，再 journalctl -u " + unit + " -n 200 看崩溃原因。"})
		}
	}

	// 6) 外部 HTTPS 访问失败（curl SSL）
	sslN, sslSample, sslTime := countPhrase(regexp.MustCompile(`(?i)SSL connect error|curl error \(35\)|certificate verify failed|unable to get local issuer|certificate has expired`))
	if sslN > 0 {
		add(LogInsight{Key: "ssl", Cat: "app", Level: "warn", Title: "程序访问外部 HTTPS 失败（证书/代理）", Count: sslN, Sample: sslSample, Time: sslTime,
			Meaning: "curl 报 SSL connect error 常见于：机器时间不对、走代理没被信任、对端证书过期、或防火墙拦截了 443。",
			Advice:  "date 看时间，确认有没配 https_proxy；必要时用 curl -v 复现。"})
	}

	// 7) 连接被拒 / 网络
	refusedN, refusedSample, refusedTime := countPhrase(regexp.MustCompile(`(?i)connection refused`))
	if refusedN > 0 {
		add(LogInsight{Key: "refused", Cat: "net", Level: "info", Title: "有连接被拒（目标端口没在监听）", Count: refusedN, Sample: refusedSample, Time: refusedTime,
			Meaning: "程序去连某个端口，但那边没有服务在监听（服务没起、端口写错、或者只听 127.0.0.1）。",
			Advice:  "ss -lntp 看端口；确认服务已启动、监听地址不是只绑本机。"})
	}
	linkN, linkSample, linkTime := countPhrase(regexp.MustCompile(`(?i)link is down|carrier lost|network is unreachable|no route to host`))
	if linkN > 0 {
		add(LogInsight{Key: "link", Cat: "net", Level: "warn", Title: "网卡掉线 / 路由不可达", Count: linkN, Sample: linkSample, Time: linkTime,
			Meaning: "网卡状态变化或被断网，网络层面有中断。",
			Advice:  "dmesg | grep -i eth 看网卡；云主机还要看安全组/网络 ACL。"})
	}

	// 8) 重启
	if n := c["reboot"]; n > 0 {
		g, _ := firstOf("reboot")
		add(LogInsight{Key: "reboot", Cat: "reboot", Level: "info", Title: fmt.Sprintf("系统重启过 %d 次", n), Count: n, Sample: "", Time: g.Last,
			Meaning: "journal 里出现启动/关机流程记录，说明这段时间机器重启或关机过。", Advice: "如果是意外重启，查 last reboot 和内核日志。"})
	}

	// 9) 内核异常
	if n := c["kernel"]; n > 0 {
		g, _ := firstOf("kernel")
		add(LogInsight{Key: "kernel", Cat: "kernel", Level: "bad", Title: "内核报错（panic/segfault/硬件）", Count: n, Sample: trimMsg(g.Sample, 60), Time: g.Last,
			Meaning: "内核层面出现段错误、硬件错误或 call trace，属于比较严重的信号。",
			Advice:  "dmesg -T | tail -50 看全貌；频繁出现要换硬件或升级内核。"})
	}

	// 10) 防火墙变动
	if n := c["firewall"]; n > 0 {
		g, _ := firstOf("firewall")
		add(LogInsight{Key: "fw", Cat: "firewall", Level: "info", Title: "防火墙规则有变动", Count: n, Sample: trimMsg(g.Sample, 60), Time: g.Last,
			Meaning: "有人（或脚本）改了 firewalld/iptables 规则。", Advice: "确认是不是你自己加的放行，避免规则被误改。"})
	}

	// 11) 装包
	if n := c["pkg"]; n > 0 {
		g, _ := firstOf("pkg")
		add(LogInsight{Key: "pkg", Cat: "pkg", Level: "info", Title: "装包/升级过软件", Count: n, Sample: trimMsg(g.Sample, 60), Time: g.Last,
			Meaning: "系统上执行过安装或升级。", Advice: "升级后如果服务异常，先看是不是依赖版本变了。"})
	}

	// 12) 其他报错
	if n := c["app"]; n > 0 {
		g, _ := firstOf("app")
		add(LogInsight{Key: "app", Cat: "app", Level: "warn", Title: "应用报错（最多的一类）", Count: n, Sample: trimMsg(g.Sample, 60), Time: g.Last,
			Meaning: "日志里出现 error/failed/exception，数量最多的是下面这条。", Advice: "点开下面「按问题归纳」看同一条报错的次数和跨度。"})
	}

	if len(out) == 0 {
		out = append(out, LogInsight{Key: "ok", Cat: "", Level: "ok", Title: "这段时间没有发现异常", Meaning: "没有内存不足、磁盘满、服务失败、爆破等记录。"})
	}

	rank := map[string]int{"bad": 0, "warn": 1, "info": 2, "ok": 3}
	sort.SliceStable(out, func(i, j int) bool { return rank[out[i].Level] < rank[out[j].Level] })

	// 每条结论附上附近几条原始日志 + 来源服务 + 时间跨度
	kindText := map[string]string{"bad": "故障", "warn": "告警", "info": "提示", "ok": "正常"}
	for i := range out {
		it := &out[i]
		it.Kind = kindText[it.Level]
		it.Impact = impactOf(it.Key)
		cat := it.Cat
		seen := map[string]bool{}
		units := map[string]int{}
		var ctx []string
		first, last := "", ""
		for _, e := range res.Entries {
			if e.Category != cat {
				continue
			}
			if e.Unit != "" {
				units[e.Unit]++
			}
			if first == "" {
				first = e.Time
			}
			last = e.Time
			raw := strings.TrimSpace(e.Raw)
			if raw == "" || seen[raw] {
				continue
			}
			seen[raw] = true
			if len(ctx) < 3 {
				ctx = append(ctx, raw)
			}
		}
		it.Context = ctx
		if first != "" && last != "" && first != last {
			it.Span = first + " → " + last
		} else if first != "" {
			it.Span = first
		}
		best, bestN := "", 0
		for u, n := range units {
			if n > bestN {
				best, bestN = u, n
			}
		}
		it.Unit = best
	}
	return out
}

// impactOf 说明这个问题会带来什么后果，帮助判断要不要处理。
func impactOf(key string) string {
	switch {
	case key == "oom":
		return "被杀的进程会突然消失，正在处理的请求直接失败"
	case key == "disk":
		return "写日志/写数据会失败，服务和数据库可能直接退出"
	case key == "auth-fail":
		return "有人在尝试登录这台机器；密码弱的话可能被入侵"
	case key == "session":
		return "没有直接故障，只说明登录/定时任务/探活很频繁"
	case key == "svc-failed":
		return "对应服务没起来，依赖它的功能全部不可用"
	case strings.HasPrefix(key, "svc-loop-"):
		return "服务反复崩溃重启，期间请求会间歇性失败"
	case key == "ssl":
		return "程序调用外部 HTTPS 接口失败，相关业务报错或数据不更新"
	case key == "refused":
		return "程序连不上目标端口，相关功能直接报错"
	case key == "link":
		return "网络中断或网卡掉线，外部访问会失败"
	case key == "reboot":
		return "重启期间所有服务中断，未持久化的状态会丢失"
	case key == "kernel":
		return "可能引发机器崩溃、卡死或硬件故障"
	case key == "fw":
		return "规则变化会让端口突然不通，或者意外对外开放"
	case key == "pkg":
		return "升级可能带来依赖/配置变化，服务行为可能改变"
	case key == "app":
		return "相关接口会报错，用户可能看到 5xx 或功能不可用"
	}
	return ""
}

// buildIssues 把"具体报错"逐条列出来：原文、次数、来源、原因、建议。
func buildIssues(res LogResult) []LogIssue {
	reErr := regexp.MustCompile(`(?i)\b(error|err|fatal|panic|exception|traceback|fail(ed|ure)?|critical|crit|denied|refused|timeout|timed out|no space|out of memory|oom|segfault|corrupt)\b`)
	reWarn := regexp.MustCompile(`(?i)\b(warn|warning|deprecated|retry|slow|degraded|exhausted|too many open files)\b`)

	var out []LogIssue
	// 来源：每个 unit 出现的次数（取该组里最常见的一个）
	unitOf := func(cat string) string {
		units := map[string]int{}
		for _, e := range res.Entries {
			if e.Category == cat && e.Unit != "" {
				units[e.Unit]++
			}
		}
		best, n := "", 0
		for u, c := range units {
			if c > n {
				best, n = u, c
			}
		}
		return best
	}

	for _, g := range res.Groups {
		msg := strings.TrimSpace(g.Sample)
		if msg == "" {
			continue
		}
		level := ""
		switch {
		case g.Level == "err" || reErr.MatchString(msg):
			level = "err"
		case g.Level == "warn" || reWarn.MatchString(msg):
			level = "warn"
		}
		// 只把错误/告警类列出来；服务正常启停这种不进"具体报错"
		if level == "" {
			continue
		}
		if g.Category == "service" && !reErr.MatchString(msg) {
			continue
		}
		if g.Category == "reboot" || g.Category == "pkg" {
			continue
		}
		cause, advice := explainMessage(msg)
		out = append(out, LogIssue{
			Key:      g.Category + "|" + msg,
			Level:    level,
			Category: g.Category,
			Message:  msg,
			Sample:   strings.TrimSpace(g.Raw),
			Count:    g.Count,
			First:    g.First,
			Last:     g.Last,
			Unit:     unitOf(g.Category),
			Cause:    cause,
			Advice:   advice,
		})
	}

	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Level != out[j].Level {
			return out[i].Level == "err"
		}
		return out[i].Count > out[j].Count
	})
	if len(out) > 30 {
		out = out[:30]
	}
	return out
}

// explainMessage 按常见错误模式给出「是什么 / 谁引起的 / 怎么办」。
func explainMessage(msg string) (cause, advice string) {
	m := strings.ToLower(msg)
	switch {
	case strings.Contains(m, "connection refused"):
		return "目标端口上没有程序在监听：服务没启动、端口写错，或者只监听在 127.0.0.1 而对方从别的地址连。",
			"ss -lntp | grep <端口> 看谁在听；systemctl status <服务> 确认是否启动、bind 地址是否正确。"
	case strings.Contains(m, "upstream timed out"):
		return "反向代理等后端响应超时：后端处理太慢、线程池打满，或 SQL/外部接口卡住。",
			"看后端服务的 CPU/线程数和慢查询；必要时调大 proxy_read_timeout，但先定位慢在哪。"
	case strings.Contains(m, "no space left"):
		return "磁盘分区写满了，进程无法再写文件（日志/数据/临时文件）。",
			"df -h 找满的分区；journalctl --vacuum-size=500M 清日志，或清理 /tmp、旧备份后扩容。"
	case strings.Contains(m, "read-only file system"):
		return "文件系统变成只读（磁盘故障、挂载错误、或内核为保护数据切只读）。",
			"dmesg -T | tail -50 看磁盘报错；检查 mount 状态，必要时重新挂载/换盘。"
	case strings.Contains(m, "permission denied"):
		return "权限不足：运行用户对该文件/目录/端口没有权限，或 SELinux 拦截。",
			"ls -l 看属主与权限；确认服务运行用户；SELinux 用 ausearch -m avc -ts recent 查拒绝。"
	case strings.Contains(m, "no such file or directory"):
		return "路径不存在：配置里写的文件/目录不对，或工作目录与预期不同。",
			"确认配置中的绝对路径存在；用 systemctl cat <服务> 看 WorkingDirectory。"
	case strings.Contains(m, "address already in use"):
		return "端口被占用：同一端口已有别的进程在监听（常见于重复启动、旧进程没退干净）。",
			"ss -lntp | grep <端口> 找 PID；先优雅停止旧进程，再启动新服务。"
	case strings.Contains(m, "too many open files"):
		return "文件描述符耗尽：连接/文件没释放造成泄漏，或 ulimit 太小。",
			"ulimit -n 看限制；lsof -p <PID> | wc -l 看占用；修泄漏或调大 LimitNOFILE。"
	case strings.Contains(m, "ssl") || strings.Contains(m, "certificate"):
		return "TLS/证书问题：证书过期或不受信、系统时间不对、代理拦截了 443。",
			"date 看时间；openssl s_client -connect host:443 看证书链；确认代理是否信任该证书。"
	case strings.Contains(m, "out of memory") || strings.Contains(m, "oom"):
		return "内存不够：进程申请不到内存被内核杀（Java 堆过大、容器没限制、内存泄漏）。",
			"查 -Xmx / 容器 mem_limit；dmesg | grep -i oom 看被杀进程；必要时加内存或换 swap。"
	case strings.Contains(m, "segfault") || strings.Contains(m, "panic") || strings.Contains(m, "general protection"):
		return "程序崩溃：段错误/内核 panic，通常是内存越界、硬件问题或驱动 bug。",
			"看 coredump（coredumpctl list）与 dmesg -T；升级相关组件，或换机器排除硬件。"
	case strings.Contains(m, "502") || strings.Contains(m, "bad gateway"):
		return "网关拿到后端的错误响应：后端进程挂了或返回非法响应。",
			"看后端服务健康状态和它自己的 error 日志；确认 upstream 地址/端口正确。"
	case strings.Contains(m, "504") || strings.Contains(m, "gateway timeout"):
		return "网关等后端超时：后端处理时间超过了网关超时设置。",
			"先看后端慢在哪（DB/外部接口）；再评估是否调整超时或加缓存。"
	case strings.Contains(m, "401") || strings.Contains(m, "unauthorized"):
		return "鉴权失败：token/密钥过期或缺失，请求头没带对。",
			"检查 token 有效期与请求头；确认调用方用的是正确的环境配置。"
	case strings.Contains(m, "403") || strings.Contains(m, "forbidden"):
		return "没有访问权限：账号权限不足，或被 WAF/防火墙规则拦截。",
			"确认账号角色与资源授权；查 WAF/防火墙日志是否有拦截记录。"
	case strings.Contains(m, "timeout") || strings.Contains(m, "timed out"):
		return "请求超时：链路中某一跳响应太慢（网络、数据库、外部接口）。",
			"按耗时定位：先看这条日志前后有没有更具体的慢查询/外部接口错误；必要时临时调大超时。"
	case strings.Contains(m, "disk") || strings.Contains(m, "i/o error"):
		return "磁盘 I/O 出错：坏道、云盘掉线或文件系统损坏。",
			"dmesg -T 看内核 I/O 报错；smartctl -a <盘> 检查健康；必要时换盘/迁移。"
	case strings.Contains(m, "deadlock"):
		return "死锁：并发事务互相等待锁，被数据库或运行时终止。",
			"看数据库锁等待视图（如 SHOW ENGINE INNODB STATUS）；统一加锁顺序、缩短事务。"
	case strings.Contains(m, "exhausted") || strings.Contains(m, "pool"):
		return "连接池/资源池打满：并发过高或连接没归还。",
			"看池的最大连接数与当前使用；排查未关闭的连接，必要时扩容。"
	case strings.Contains(m, "denied") || strings.Contains(m, "refused"):
		return "访问被拒绝：权限、认证或被安全策略拦截。",
			"确认来源 IP 是否被防火墙/安全组拦截；再看认证信息是否正确。"
	}
	return "这条错误没有匹配到内置的常见模式，需要结合这条日志上下的上下文判断。",
		"点开「附近日志」看前后几行；对照第一次出现的时间点，回想那前后改了什么配置/发了什么版本。"
}

// buildSummary 兼容旧版：把 insights 压成几行人话。
func buildSummary(res LogResult) []string {
	var out []string
	for _, i := range res.Insights {
		line := i.Title
		if i.Count > 0 {
			line = fmt.Sprintf("%s（%d 条）", line, i.Count)
		}
		out = append(out, line)
		if len(out) >= 5 {
			break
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
