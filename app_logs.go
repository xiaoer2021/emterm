package main

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

/*
日志：把最近一段时间的系统日志按「是什么事」分好类，重点突出。

起因：出问题时要的不是几千行 tail，而是"最近三天有哪些变动"——
服务启停、认证失败、OOM、磁盘满、网络异常、防火墙变动、应用报错。
*/

type LogEntry struct {
	Time     string `json:"time"`
	Unit     string `json:"unit"`
	Level    string `json:"level"`    // err / warn / info
	Category string `json:"category"` // service / auth / oom / disk / net / firewall / pkg / kernel / app / other
	Message  string `json:"message"`
	Raw      string `json:"raw"`
}

type LogResult struct {
	Source  string         `json:"source"` // journalctl / file
	Entries []LogEntry     `json:"entries"`
	Counts  map[string]int `json:"counts"`
	Total   int            `json:"total"`
	Message string         `json:"message"`
}

var logRules = []struct {
	cat  string
	re   *regexp.Regexp
	note string
}{
	{"oom", regexp.MustCompile(`(?i)out of memory|oom-kill|killed process|oom_reaper`), "内存不足被内核杀进程"},
	{"disk", regexp.MustCompile(`(?i)no space left|disk quota|read-only file system|filesystem.*full`), "磁盘空间/只读文件系统"},
	{"auth", regexp.MustCompile(`(?i)failed password|invalid user|authentication failure|access denied|too many authentication failures|pam_unix\(sshd:auth\)|accepted password|sudo:.*(COMMAND|user)`), "登录/认证事件"},
	{"firewall", regexp.MustCompile(`(?i)firewalld|firewall-cmd|iptables|nftables|nft .*(add|delete)|rule .*(added|removed)`), "防火墙规则变动"},
	{"net", regexp.MustCompile(`(?i)link is (down|up)|carrier (lost|acquired)|connection refused|connection reset|network is unreachable|no route to host|timed out`), "网络连接/网卡状态"},
	{"service", regexp.MustCompile(`(?i)systemd\[[0-9]+\]: (started|stopped|starting|stopping|failed|deactivated|reloaded)|Failed to start|Succeeded|Main process exited|unit .* entered failed state`), "服务启停/失败"},
	{"pkg", regexp.MustCompile(`(?i)(dnf|yum|apt|dpkg|rpm)[\[\] :].*(install|upgrade|remove|update|transaction)`), "软件包安装/升级"},
	{"kernel", regexp.MustCompile(`(?i)kernel:.*(bug:|panic|segfault|general protection|call trace|hardware error|mce)`), "内核异常"},
	{"app", regexp.MustCompile(`(?i)\b(fatal|critical|crit|emerg|alert|exception|traceback|panic|error)\b`), "应用/系统报错"},
}

var reErrLevel = regexp.MustCompile(`(?i)\b(error|err|failed|failure|fatal|critical|crit|panic|emerg|alert)\b`)
var reWarnLevel = regexp.MustCompile(`(?i)\b(warn|warning|deprecated)\b`)

// LogQuery 取最近 hours 小时的日志（默认 72 小时），按类别打标。
func (a *App) LogQuery(termID string, hours int) (LogResult, error) {
	e := a.entry(termID)
	if e == nil {
		return LogResult{}, errors.New("会话已断开：重新连接后再看日志")
	}
	if hours <= 0 || hours > 720 {
		hours = 72
	}
	script := fmt.Sprintf(`sh -c '
if command -v journalctl >/dev/null 2>&1; then
  echo __SRC__journalctl
  journalctl --since "-%dh" -p warning --no-pager -o short-iso -n 1500 2>/dev/null \
    || journalctl --since "-%dh" --no-pager -o short-iso -n 1500 2>/dev/null \
    || true
else
  echo __SRC__file
  for f in /var/log/messages /var/log/syslog /var/log/secure /var/log/auth.log /var/log/kern.log; do
    [ -f "$f" ] && { echo "=== $f"; tail -n 600 "$f" 2>/dev/null; }
  done
fi
'`, hours, hours)

	out, err := e.Client.Exec(script)
	if err != nil && strings.TrimSpace(out) == "" {
		return LogResult{}, fmt.Errorf("读取日志失败：%v", err)
	}

	res := LogResult{Counts: map[string]int{}, Entries: []LogEntry{}}
	lines := strings.Split(out, "\n")
	for _, line := range lines {
		if strings.HasPrefix(line, "__SRC__") {
			res.Source = strings.TrimPrefix(line, "__SRC__")
			continue
		}
	}

	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "__SRC__") || strings.HasPrefix(line, "===") {
			continue
		}
		entry, ok := parseLogLine(line)
		if !ok {
			continue
		}
		res.Entries = append(res.Entries, entry)
		res.Counts[entry.Category]++
	}
	res.Total = len(res.Entries)
	// 新的在前
	for i, j := 0, len(res.Entries)-1; i < j; i, j = i+1, j-1 {
		res.Entries[i], res.Entries[j] = res.Entries[j], res.Entries[i]
	}
	if res.Total == 0 {
		res.Message = "这段时间没有 warning 及以上的日志"
	}
	return res, nil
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
	// 时间显示成 12-04 09:47 这种好读的形式
	short := ts
	if len(ts) >= 16 && strings.Contains(ts, "T") {
		short = ts[5:16]
		short = strings.Replace(short, "T", " ", 1)
	}
	entry := LogEntry{Time: short, Raw: line}
	// unit 太长就截成 service 名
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
	// 只允许读 /var/log 下的文件或服务名，避免任意命令执行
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
