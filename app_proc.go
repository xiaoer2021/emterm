package main

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// 进程管理：列出进程（识别 java/python/node 等真实业务名）、安全结束、启动任务

// ProcInfo 一条进程信息。
type ProcInfo struct {
	PID   int     `json:"pid"`
	PPID  int     `json:"ppid"`
	User  string  `json:"user"`
	CPU   float64 `json:"cpu"`
	Mem   float64 `json:"mem"`
	RSS   int64   `json:"rss"`
	State string  `json:"state"`
	Times int64   `json:"etimes"`
	Kind  string  `json:"kind"`
	Name  string  `json:"name"`
	Cmd   string  `json:"cmd"`
	Exe   string  `json:"exe"`
}

var procKinds = []string{"java", "python", "node", "nginx", "mysql", "redis", "postgres", "mongodb", "php", "tomcat", "elastic"}

// ProcResult 进程列表 + 当前权限。
type ProcResult struct {
	Root  bool       `json:"root"`
	Items []ProcInfo `json:"items"`
	Note  string     `json:"note"`
}

// ProcList 读取进程列表，并按启动命令识别业务类型和真实名称。
func (a *App) ProcList(termID string) (ProcResult, error) {
	e := a.entry(termID)
	if e == nil {
		return ProcResult{}, errors.New("会话已断开：重新连接后再试")
	}
	script := `id -u
ps -eo pid=,ppid=,user=,pcpu=,pmem=,rss=,stat=,etimes=,comm=,args= 2>/dev/null | while read pid ppid user cpu mem rss stat etimes comm args; do
  exe=$(readlink /proc/$pid/exe 2>/dev/null)
  printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n' "$pid" "$ppid" "$user" "$cpu" "$mem" "$rss" "$stat" "$etimes" "$comm" "$exe" "$args"
done`
	out, err := e.Client.Exec("sh -c " + shellQuote(script))
	if err != nil && strings.TrimSpace(out) == "" {
		return ProcResult{}, fmt.Errorf("读取进程失败：%v", err)
	}
	res := ProcResult{Items: []ProcInfo{}}
	var list []ProcInfo
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "0" && res.Note == "" && len(list) == 0 {
			res.Root = true
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) < 11 {
			continue
		}
		pid, err1 := strconv.Atoi(strings.TrimSpace(f[0]))
		if err1 != nil || pid == 0 {
			continue
		}
		ppid, _ := strconv.Atoi(strings.TrimSpace(f[1]))
		cpu, _ := strconv.ParseFloat(strings.TrimSpace(f[3]), 64)
		mem, _ := strconv.ParseFloat(strings.TrimSpace(f[4]), 64)
		rss, _ := strconv.ParseInt(strings.TrimSpace(f[5]), 10, 64)
		etimes, _ := strconv.ParseInt(strings.TrimSpace(f[7]), 10, 64)
		cmd := f[10]
		kind, name := classifyProc(f[8], cmd)
		list = append(list, ProcInfo{
			PID: pid, PPID: ppid, User: f[2], CPU: cpu, Mem: mem, RSS: rss * 1024,
			State: f[6], Times: etimes, Kind: kind, Name: name, Cmd: cmd, Exe: f[9],
		})
	}
	if !res.Root {
		res.Note = "当前不是 root：别的用户的进程只能看到名字，看不到完整命令和路径；也只能结束自己的进程"
	}
	res.Items = list
	return res, nil
}

// classifyProc 从命令里看出这是什么服务、叫什么名字。
func classifyProc(comm, cmd string) (kind, name string) {
	lc := strings.ToLower(comm + " " + cmd)
	for _, k := range procKinds {
		if strings.Contains(lc, k) {
			kind = k
			break
		}
	}

	fields := strings.Fields(cmd)
	pick := func(pred func(s string) bool) string {
		for _, fld := range fields {
			if pred(fld) {
				return fld
			}
		}
		return ""
	}
	base := func(p string) string {
		p = strings.Trim(p, `"'`)
		if i := strings.LastIndex(p, "/"); i >= 0 {
			p = p[i+1:]
		}
		return p
	}

	switch kind {
	case "java":
		if jar := pick(func(s string) bool { return strings.HasSuffix(s, ".jar") }); jar != "" {
			name = base(jar)
		} else if cl := pick(func(s string) bool { return strings.Contains(s, "spring") || strings.Contains(s, "Application") }); cl != "" {
			name = cl
		}
	case "python":
		if py := pick(func(s string) bool { return strings.HasSuffix(s, ".py") && !strings.HasPrefix(s, "-") }); py != "" {
			name = base(py)
		}
	case "node":
		if js := pick(func(s string) bool {
			return (strings.HasSuffix(s, ".js") || strings.HasSuffix(s, ".mjs")) && !strings.HasPrefix(s, "-")
		}); js != "" {
			name = base(js)
		}
	case "tomcat":
		name = "tomcat"
	case "php":
		if p := pick(func(s string) bool { return strings.HasSuffix(s, ".php") }); p != "" {
			name = base(p)
		}
	case "nginx":
		name = "nginx"
	case "mysql", "redis", "postgres", "mongodb", "elastic":
		name = kind
	}
	if name == "" {
		name = comm
	}
	if kind == "" {
		kind = "进程"
	}
	return kind, name
}

// ProcLogs 看某个进程的日志：优先 systemd 单元，其次 journal 里该 PID 的记录，最后是它自己重定向的输出文件。
func (a *App) ProcLogs(termID, pid string, lines int) (string, error) {
	e := a.entry(termID)
	if e == nil {
		return "", errors.New("会话已断开：重新连接后再试")
	}
	n, err := strconv.Atoi(strings.TrimSpace(pid))
	if err != nil || n <= 0 {
		return "", errors.New("PID 不合法")
	}
	if lines <= 0 || lines > 2000 {
		lines = 100
	}
	script := fmt.Sprintf(`PID=%d
LINES=%d
UNIT=$(cat /proc/$PID/cgroup 2>/dev/null | sed -n 's#.*/\([^/]*\.service\).*#\1#p' | head -n 1)
if [ -n "$UNIT" ] && command -v journalctl >/dev/null 2>&1; then
  echo "__SRC__systemd 单元 $UNIT（journalctl -u）"
  journalctl -u "$UNIT" -n $LINES --no-pager -o short-iso 2>&1
  exit 0
fi
if command -v journalctl >/dev/null 2>&1; then
  OUT=$(journalctl _PID=$PID -n $LINES --no-pager -o short-iso 2>&1)
  if [ -n "$OUT" ]; then
    echo "__SRC__journal 里这个 PID 的记录"
    echo "$OUT"
    exit 0
  fi
fi
F=$(readlink /proc/$PID/fd/1 2>/dev/null)
case "$F" in
  /*)
    if [ -f "$F" ]; then
      echo "__SRC__进程输出文件 $F"
      tail -n $LINES "$F" 2>&1
      exit 0
    fi
    ;;
esac
F2=$(readlink /proc/$PID/fd/2 2>/dev/null)
case "$F2" in
  /*)
    if [ -f "$F2" ]; then
      echo "__SRC__进程错误输出 $F2"
      tail -n $LINES "$F2" 2>&1
      exit 0
    fi
    ;;
esac
echo "__SRC__none"
echo "没有找到这个进程的日志：它既不属于 systemd 服务，journal 里也没有它的记录，输出大概率去了一个已关闭的终端。"
echo "建议：应用侧把日志写到文件，或用 nohup 启动（emterm 启动任务就是写到 /tmp/emterm-task.log）。"`, n, lines)
	out, err := e.Client.Exec("sh -c " + shellQuote(script))
	if err != nil && strings.TrimSpace(out) == "" {
		return "", fmt.Errorf("读取日志失败：%v", err)
	}
	return out, nil
}

// ProcKill 结束进程：默认 TERM 让程序自己收尾，仍存活则报告给前端由用户决定是否强杀。
func (a *App) ProcKill(termID, pid string, force bool) (string, error) {
	e := a.entry(termID)
	if e == nil {
		return "", errors.New("会话已断开：重新连接后再试")
	}
	n, err := strconv.Atoi(strings.TrimSpace(pid))
	if err != nil || n <= 1 {
		return "", errors.New("PID 不合法")
	}
	if n == 1 {
		return "", errors.New("不能结束 init")
	}
	sig := "-TERM"
	if force {
		sig = "-KILL"
	}
	out, _ := e.Client.Exec("sh -c " + shellQuote("kill "+sig+" "+strconv.Itoa(n)+" 2>&1"))
	out = strings.TrimSpace(out)
	if strings.Contains(out, "Operation not permitted") || strings.Contains(out, "not permitted") {
		return "", errors.New("没有权限结束这个进程（需要 root）")
	}
	if force {
		return "已强制结束（SIGKILL）", nil
	}
	// 等最多 6 秒看它有没有自己退出
	check, _ := e.Client.Exec("sh -c " + shellQuote(
		"for i in 1 2 3 4 5 6; do kill -0 "+strconv.Itoa(n)+" 2>/dev/null || { echo GONE; exit 0; }; sleep 1; done; echo ALIVE"))
	if strings.Contains(check, "GONE") {
		return "已安全退出（SIGTERM）", nil
	}
	return "ALIVE", nil
}

// ProcStart 在后台启动一条命令（日志写到 /tmp/emterm-task-<pid>.log）。
func (a *App) ProcStart(termID, cmd string) (string, error) {
	e := a.entry(termID)
	if e == nil {
		return "", errors.New("会话已断开：重新连接后再试")
	}
	cmd = strings.TrimSpace(cmd)
	if cmd == "" {
		return "", errors.New("命令不能为空")
	}
	script := "nohup sh -c " + shellQuote(cmd) + " >/tmp/emterm-task.log 2>&1 & echo $!"
	out, err := e.Client.Exec("sh -c " + shellQuote(script))
	if err != nil && strings.TrimSpace(out) == "" {
		return "", fmt.Errorf("启动失败：%v", err)
	}
	pid := strings.TrimSpace(strings.Split(out, "\n")[0])
	return "已在后台启动，PID " + pid + "，输出写到 /tmp/emterm-task.log", nil
}
