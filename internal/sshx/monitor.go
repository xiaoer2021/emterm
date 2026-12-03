package sshx

import (
	"errors"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// 从 ss 输出里提取 users:(("sshd",pid=1065,fd=3))
var listenProcRe = regexp.MustCompile(`\(\("([^"]+)",pid=(\d+)`)

type Partition struct {
	Mount   string  `json:"mount"`
	Device  string  `json:"device"`
	Total   int64   `json:"total"`
	Used    int64   `json:"used"`
	Avail   int64   `json:"avail"`
	Percent float64 `json:"percent"`
}

// ListenPort 是一条监听端口记录
type ListenPort struct {
	Proto string `json:"proto"`
	Addr  string `json:"addr"`
	Port  int    `json:"port"`
	Proc  string `json:"proc"`
	PID   int    `json:"pid"`
}

type NetIface struct {
	Name   string  `json:"name"`
	IP     string  `json:"ip"`
	RxRate float64 `json:"rxRate"`
	TxRate float64 `json:"txRate"`
}

// Route 是一条路由表记录（来自 ip route）
type Route struct {
	Dest    string `json:"dest"`
	Gateway string `json:"gateway"`
	Dev     string `json:"dev"`
	Src     string `json:"src"`
	Proto   string `json:"proto"`
	Scope   string `json:"scope"`
	Metric  string `json:"metric"`
}

// CoreStat 是单个 CPU 核心的使用率
type CoreStat struct {
	Index   int     `json:"index"`
	Percent float64 `json:"percent"`
}

// ProcStat 是进程 CPU 占用排行里的一条
type ProcStat struct {
	PID  int     `json:"pid"`
	User string  `json:"user"`
	CPU  float64 `json:"cpu"`
	Mem  float64 `json:"mem"`
	Name string  `json:"name"`
	Cmd  string  `json:"cmd"`
}

type SysInfo struct {
	Supported   bool           `json:"supported"`
	Ready       bool           `json:"ready"`
	Message     string         `json:"message"`
	Hostname    string         `json:"hostname"`
	IP          string         `json:"ip"`
	Kernel      string         `json:"kernel"`
	UptimeSec   int64          `json:"uptimeSec"`
	Cores       int            `json:"cores"`
	CPUPercent  float64        `json:"cpuPercent"`
	CPUUser     float64        `json:"cpuUser"`
	CPUSys      float64        `json:"cpuSys"`
	CPUIOWait   float64        `json:"cpuIoWait"`
	CPUTemp     float64        `json:"cpuTemp"`
	CoreList    []CoreStat     `json:"coreList"`
	Procs       []ProcStat     `json:"procs"`
	MemTotal    int64          `json:"memTotal"`
	MemUsed     int64          `json:"memUsed"`
	MemFree     int64          `json:"memFree"`
	MemCached   int64          `json:"memCached"`
	MemBuffers  int64          `json:"memBuffers"`
	MemAvail    int64          `json:"memAvail"`
	MemProcs    []ProcStat     `json:"memProcs"`
	SwapTotal   int64          `json:"swapTotal"`
	SwapUsed    int64          `json:"swapUsed"`
	Load1       float64        `json:"load1"`
	Load5       float64        `json:"load5"`
	Load15      float64        `json:"load15"`
	DiskTotal   int64          `json:"diskTotal"`
	DiskUsed    int64          `json:"diskUsed"`
	Parts       []Partition    `json:"parts"`
	Net         []NetIface     `json:"net"`
	Routes      []Route        `json:"routes"`
	RxRate      float64        `json:"rxRate"`
	TxRate      float64        `json:"txRate"`
	Gateway     string         `json:"gateway"`
	ListenPorts []ListenPort   `json:"listenPorts"`
	ConnStates  map[string]int `json:"connStates"`
	ConnTotal   int            `json:"connTotal"`
	FdUsed      int64          `json:"fdUsed"`
	FdMax       int64          `json:"fdMax"`
	TS          int64          `json:"ts"`
}

const monitorBody = `echo "@@HOST"; hostname 2>/dev/null; uname -r 2>/dev/null
echo "@@CPUCOUNT"; nproc 2>/dev/null || grep -c "^processor" /proc/cpuinfo 2>/dev/null
echo "@@UPTIME"; cat /proc/uptime 2>/dev/null
echo "@@LOAD"; cat /proc/loadavg 2>/dev/null
echo "@@STAT1"; grep "^cpu" /proc/stat 2>/dev/null
echo "@@NET1"; cat /proc/net/dev 2>/dev/null
echo "@@MEM"; grep -E "^(MemTotal|MemAvailable|MemFree|Buffers|Cached|SwapTotal|SwapFree):" /proc/meminfo 2>/dev/null
echo "@@DF"; df -kP 2>/dev/null
echo "@@ADDR"; ip -o -4 addr show 2>/dev/null
echo "@@ROUTE"; ip route 2>/dev/null
echo "@@TEMP"; for f in /sys/class/thermal/thermal_zone*/temp; do cat $f 2>/dev/null; done
echo "@@PS"; ps -eo pid=,user=,pcpu=,pmem=,comm=,args= --sort=-pcpu 2>/dev/null | head -n 40
echo "@@SS"; ss -tunlp 2>/dev/null | head -n 80
echo "@@SST"; ss -tan 2>/dev/null | head -n 400
echo "@@FDS"; cat /proc/sys/fs/file-nr 2>/dev/null`

// monitorCommand 生成远程采集命令。deltas=true 时多采一次 CPU/网络，用于算使用率和速率。
func monitorCommand(deltas bool) string {
	body := monitorBody
	if deltas {
		body += `
sleep 1
echo "@@STAT2"; grep "^cpu" /proc/stat 2>/dev/null
echo "@@NET2"; cat /proc/net/dev 2>/dev/null`
	}
	return "sh -c '" + body + "'"
}

type Monitor struct {
	client *ssh.Client
	stop   chan struct{}
	once   sync.Once

	prevNet  map[string][2]uint64
	finished bool
}

func (c *Client) NewMonitor() *Monitor {
	return &Monitor{client: c.conn, stop: make(chan struct{}), prevNet: map[string][2]uint64{}}
}

func (m *Monitor) Stop() {
	m.once.Do(func() { close(m.stop) })
}

func (m *Monitor) Run(interval time.Duration, onData func(SysInfo)) {
	if interval < time.Second {
		interval = 2 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	emit := func(info SysInfo) {
		if onData != nil {
			onData(info)
		}
	}

	// 桌面第一帧：不带增量的快照，几十毫秒就能返回，界面立刻有内容
	info, err := m.collect(false)
	if err != nil {
		m.finished = true
		emit(SysInfo{Supported: false, Message: monitorMessage(err), TS: time.Now().Unix()})
		return
	}
	emit(info)

	for {
		select {
		case <-m.stop:
			return
		case <-ticker.C:
		}

		info, err := m.collect(true)
		if err != nil {
			if !m.finished {
				m.finished = true
				emit(SysInfo{Supported: false, Message: monitorMessage(err), TS: time.Now().Unix()})
			}
			return
		}
		emit(info)
	}
}

func (m *Monitor) collect(deltas bool) (SysInfo, error) {
	sess, err := m.client.NewSession()
	if err != nil {
		return SysInfo{}, err
	}
	out, err := sess.CombinedOutput(monitorCommand(deltas))
	sess.Close()
	if err != nil && len(out) == 0 {
		return SysInfo{}, err
	}
	return parseMonitorOutput(out)
}

func parseMonitorOutput(out []byte) (SysInfo, error) {
	sections := map[string][]string{}
	current := ""
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.HasPrefix(line, "@@") {
			current = strings.TrimPrefix(line, "@@")
			sections[current] = []string{}
			continue
		}
		if current != "" {
			sections[current] = append(sections[current], line)
		}
	}
	if _, ok := sections["STAT1"]; !ok {
		return SysInfo{}, &monitorUnsupported{msg: "读不到 /proc，这台主机可能不是 Linux，暂时不支持监控"}
	}

	info := SysInfo{Supported: true, TS: time.Now().Unix()}
	info.Ready = len(nonEmpty(sections["STAT2"])) > 0 && len(nonEmpty(sections["NET2"])) > 0

	if h := nonEmpty(sections["HOST"]); len(h) > 0 {
		info.Hostname = strings.TrimSpace(h[0])
		if len(h) > 1 {
			info.Kernel = strings.TrimSpace(h[1])
		}
	}
	if v := nonEmpty(sections["CPUCOUNT"]); len(v) > 0 {
		info.Cores, _ = strconv.Atoi(strings.TrimSpace(v[0]))
	}
	if v := nonEmpty(sections["UPTIME"]); len(v) > 0 {
		f, _ := strconv.ParseFloat(strings.Fields(v[0])[0], 64)
		info.UptimeSec = int64(f)
	}
	if v := nonEmpty(sections["LOAD"]); len(v) > 0 {
		f := strings.Fields(v[0])
		if len(f) >= 3 {
			info.Load1, _ = strconv.ParseFloat(f[0], 64)
			info.Load5, _ = strconv.ParseFloat(f[1], 64)
			info.Load15, _ = strconv.ParseFloat(f[2], 64)
		}
	}

	// CPU
	if len(nonEmpty(sections["STAT1"])) > 0 && len(nonEmpty(sections["STAT2"])) > 0 {
		c1 := parseCPULine(sections["STAT1"][0])
		c2 := parseCPULine(sections["STAT2"][0])
		var dTotal, dIdle, dUser, dSys, dIOWait float64
		for i := 0; i < len(c1) && i < len(c2); i++ {
			d := c2[i] - c1[i]
			dTotal += d
			switch {
			case i == 3 || i == 4:
				dIdle += d
			case i == 0 || i == 1:
				dUser += d
			case i == 5:
				dIOWait += d
				dSys += d
			case i >= 2:
				dSys += d
			}
		}
		if dTotal > 0 {
			info.CPUPercent = round1((dTotal - dIdle) / dTotal * 100)
			info.CPUUser = round1(dUser / dTotal * 100)
			info.CPUSys = round1(dSys / dTotal * 100)
			info.CPUIOWait = round1(dIOWait / dTotal * 100)
		}

		// 每核使用率
		core1 := parseCoreLines(sections["STAT1"])
		core2 := parseCoreLines(sections["STAT2"])
		idxs := make([]int, 0, len(core2))
		for idx := range core2 {
			idxs = append(idxs, idx)
		}
		sort.Ints(idxs)
		for _, idx := range idxs {
			a, ok1 := core1[idx]
			b := core2[idx]
			if !ok1 {
				continue
			}
			var tot, idle float64
			for i := 0; i < len(a) && i < len(b); i++ {
				d := b[i] - a[i]
				tot += d
				if i == 3 || i == 4 {
					idle += d
				}
			}
			pct := 0.0
			if tot > 0 {
				pct = round1((tot - idle) / tot * 100)
			}
			info.CoreList = append(info.CoreList, CoreStat{Index: idx, Percent: pct})
		}
	}

	// CPU 温度（毫摄氏度）
	maxTemp := 0.0
	for _, line := range nonEmpty(sections["TEMP"]) {
		v, err := strconv.ParseFloat(strings.TrimSpace(line), 64)
		if err == nil && v > maxTemp {
			maxTemp = v
		}
	}
	if maxTemp > 1000 {
		maxTemp /= 1000
	}
	if maxTemp > 0 && maxTemp < 150 {
		info.CPUTemp = round1(maxTemp)
	}

	// 进程 CPU 排行
	for _, line := range nonEmpty(sections["PS"]) {
		f := strings.Fields(line)
		if len(f) < 5 {
			continue
		}
		pid, _ := strconv.Atoi(f[0])
		cpu, _ := strconv.ParseFloat(f[2], 64)
		mem, _ := strconv.ParseFloat(f[3], 64)
		cmd := ""
		if len(f) > 5 {
			cmd = strings.Join(f[5:], " ")
		}
		info.Procs = append(info.Procs, ProcStat{
			PID:  pid,
			User: f[1],
			CPU:  cpu,
			Mem:  mem,
			Name: f[4],
			Cmd:  cmd,
		})
	}

	// CPU / 内存两种排行
	all := info.Procs
	sort.SliceStable(all, func(i, j int) bool { return all[i].CPU > all[j].CPU })
	memSorted := make([]ProcStat, len(all))
	copy(memSorted, all)
	sort.SliceStable(memSorted, func(i, j int) bool { return memSorted[i].Mem > memSorted[j].Mem })
	if len(memSorted) > 12 {
		memSorted = memSorted[:12]
	}
	info.MemProcs = memSorted
	if len(all) > 12 {
		all = all[:12]
	}
	info.Procs = all

	// 内存
	mem := map[string]int64{}
	for _, line := range sections["MEM"] {
		f := strings.Fields(line)
		if len(f) >= 2 {
			kb, _ := strconv.ParseInt(f[1], 10, 64)
			mem[strings.TrimSuffix(f[0], ":")] = kb * 1024
		}
	}
	info.MemTotal = mem["MemTotal"]
	avail := mem["MemAvailable"]
	if avail == 0 {
		avail = mem["MemFree"] + mem["Buffers"] + mem["Cached"]
	}
	info.MemAvail = avail
	info.MemFree = mem["MemFree"]
	info.MemCached = mem["Cached"]
	info.MemBuffers = mem["Buffers"]
	info.MemUsed = info.MemTotal - avail
	info.SwapTotal = mem["SwapTotal"]
	info.SwapUsed = info.SwapTotal - mem["SwapFree"]

	// 文件句柄
	if v := nonEmpty(sections["FDS"]); len(v) > 0 {
		f := strings.Fields(v[0])
		if len(f) >= 3 {
			info.FdUsed, _ = strconv.ParseInt(f[0], 10, 64)
			info.FdMax, _ = strconv.ParseInt(f[2], 10, 64)
		}
	}

	// 连接状态统计
	info.ConnStates = map[string]int{}
	for _, line := range nonEmpty(sections["SST"]) {
		f := strings.Fields(line)
		if len(f) < 2 || f[0] == "State" || f[0] == "Netid" {
			continue
		}
		info.ConnStates[f[0]]++
		info.ConnTotal++
	}

	// 监听端口
	for _, line := range nonEmpty(sections["SS"]) {
		f := strings.Fields(line)
		if len(f) < 5 || f[0] == "Netid" {
			continue
		}
		local := f[4]
		idx := strings.LastIndex(local, ":")
		if idx < 0 {
			continue
		}
		port, err := strconv.Atoi(local[idx+1:])
		if err != nil {
			continue
		}
		lp := ListenPort{Proto: f[0], Addr: local[:idx], Port: port}
		if m := listenProcRe.FindStringSubmatch(line); m != nil {
			lp.Proc = m[1]
			lp.PID, _ = strconv.Atoi(m[2])
		}
		info.ListenPorts = append(info.ListenPorts, lp)
	}
	sort.Slice(info.ListenPorts, func(i, j int) bool { return info.ListenPorts[i].Port < info.ListenPorts[j].Port })

	// 磁盘
	info.Parts = parseDF(sections["DF"])
	for _, p := range info.Parts {
		if p.Mount == "/" {
			info.DiskTotal = p.Total
			info.DiskUsed = p.Used
			break
		}
	}
	if info.DiskTotal == 0 && len(info.Parts) > 0 {
		info.DiskTotal = info.Parts[0].Total
		info.DiskUsed = info.Parts[0].Used
	}

	// 网卡 / IP
	ips := map[string]string{}
	for _, line := range sections["ADDR"] {
		f := strings.Fields(line)
		for i := 0; i+1 < len(f); i++ {
			if f[i] == "inet" {
				ip := strings.Split(f[i+1], "/")[0]
				if ip != "127.0.0.1" && ips[f[1]] == "" {
					ips[strings.TrimSuffix(f[1], ":")] = ip
				}
			}
		}
	}
	for _, line := range sections["ROUTE"] {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		r := Route{Dest: f[0]}
		for i := 0; i+1 < len(f); i++ {
			switch f[i] {
			case "via":
				r.Gateway = f[i+1]
			case "dev":
				r.Dev = f[i+1]
			case "src":
				r.Src = f[i+1]
			case "proto":
				r.Proto = f[i+1]
			case "scope":
				r.Scope = f[i+1]
			case "metric":
				r.Metric = f[i+1]
			}
		}
		info.Routes = append(info.Routes, r)
		if r.Dest == "default" && r.Gateway != "" {
			info.Gateway = r.Gateway
			if r.Dev != "" {
				info.IP = ips[r.Dev]
			}
		}
	}
	if info.IP == "" {
		for _, ip := range ips {
			info.IP = ip
			break
		}
	}

	// 网络速率
	n1 := parseNet(sections["NET1"])
	n2 := parseNet(sections["NET2"])
	var rxTotal, txTotal float64
	names := []string{}
	for name := range n2 {
		names = append(names, name)
	}
	for _, name := range names {
		var rxRate, txRate float64
		if a, ok := n1[name]; ok {
			b := n2[name]
			rxRate = float64(b[0]-a[0]) / 1.0
			txRate = float64(b[1]-a[1]) / 1.0
		}
		rxTotal += rxRate
		txTotal += txRate
		info.Net = append(info.Net, NetIface{Name: name, IP: ips[name], RxRate: rxRate, TxRate: txRate})
	}
	sortIfaces(info.Net)
	info.RxRate = rxTotal
	info.TxRate = txTotal

	return info, nil
}

type monitorUnsupported struct{ msg string }

func (e *monitorUnsupported) Error() string { return e.msg }

func monitorMessage(err error) string {
	if err == nil {
		return ""
	}
	if ue, ok := err.(*monitorUnsupported); ok {
		return ue.msg
	}
	var ee *ssh.ExitError
	if errors.As(err, &ee) {
		return "监控命令执行失败（退出码 " + strconv.Itoa(ee.ExitStatus()) + "）：这台主机可能缺少 df / ip 等命令，或当前用户权限受限。"
	}
	if strings.Contains(err.Error(), "failed") {
		return "这台主机不允许执行监控命令：可能不是 Linux 系统，或 sshd 禁用了 exec。"
	}
	msg := err.Error()
	if len(msg) > 120 {
		msg = msg[:120] + "…"
	}
	return "监控采集失败：" + msg
}

func nonEmpty(lines []string) []string {
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		if strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	return out
}

func parseCPULine(line string) []float64 {
	f := strings.Fields(line)
	out := make([]float64, 0, 10)
	for i := 1; i < len(f); i++ {
		v, _ := strconv.ParseFloat(f[i], 64)
		out = append(out, v)
	}
	return out
}

// parseCoreLines 解析 "cpu0 ..." 这类每核统计行
func parseCoreLines(lines []string) map[int][]float64 {
	out := map[int][]float64{}
	for _, line := range lines {
		f := strings.Fields(line)
		if len(f) < 2 || !strings.HasPrefix(f[0], "cpu") || f[0] == "cpu" {
			continue
		}
		idx, err := strconv.Atoi(strings.TrimPrefix(f[0], "cpu"))
		if err != nil {
			continue
		}
		out[idx] = parseCPULine(line)
	}
	return out
}

func parseNet(lines []string) map[string][2]uint64 {
	out := map[string][2]uint64{}
	for _, line := range lines {
		idx := strings.Index(line, ":")
		if idx < 0 {
			continue
		}
		name := strings.TrimSpace(line[:idx])
		if name == "lo" || name == "" {
			continue
		}
		f := strings.Fields(line[idx+1:])
		if len(f) < 16 {
			continue
		}
		rx, _ := strconv.ParseUint(f[0], 10, 64)
		tx, _ := strconv.ParseUint(f[8], 10, 64)
		out[name] = [2]uint64{rx, tx}
	}
	return out
}

func parseDF(lines []string) []Partition {
	out := []Partition{}
	for _, line := range lines {
		f := strings.Fields(line)
		if len(f) < 6 {
			continue
		}
		fs := f[0]
		if strings.HasPrefix(fs, "tmpfs") || strings.HasPrefix(fs, "devtmpfs") ||
			strings.HasPrefix(fs, "overlay") || strings.HasPrefix(fs, "shm") ||
			strings.HasPrefix(fs, "udev") || fs == "none" || strings.Contains(fs, "docker") {
			continue
		}
		mount := strings.Join(f[5:], " ")
		if strings.HasPrefix(mount, "/proc") || strings.HasPrefix(mount, "/sys") ||
			strings.HasPrefix(mount, "/dev") || strings.HasPrefix(mount, "/run") ||
			strings.HasPrefix(mount, "/snap") || strings.HasPrefix(mount, "/boot/efi") {
			continue
		}
		totalKB, _ := strconv.ParseInt(f[1], 10, 64)
		usedKB, _ := strconv.ParseInt(f[2], 10, 64)
		availKB, _ := strconv.ParseInt(f[3], 10, 64)
		total := totalKB * 1024
		if total <= 0 {
			continue
		}
		out = append(out, Partition{
			Mount:   mount,
			Device:  fs,
			Total:   total,
			Used:    usedKB * 1024,
			Avail:   availKB * 1024,
			Percent: round1(float64(usedKB) / float64(totalKB) * 100),
		})
	}
	return out
}

func sortIfaces(list []NetIface) {
	for i := 1; i < len(list); i++ {
		for j := i; j > 0 && list[j].Name < list[j-1].Name; j-- {
			list[j], list[j-1] = list[j-1], list[j]
		}
	}
}

func round1(v float64) float64 {
	return float64(int(v*10+0.5)) / 10
}
