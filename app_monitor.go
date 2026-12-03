package main

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"emterm/internal/sshx"
)

// LargeFile 是大文件扫描结果
type LargeFile struct {
	Size int64  `json:"size"`
	Path string `json:"path"`
}

type MonitorEvent struct {
	TermID string       `json:"termId"`
	Info   sshx.SysInfo `json:"info"`
}

func (a *App) StartMonitor(termID string) error {
	e := a.entry(termID)
	if e == nil {
		return errors.New("会话已断开：重新连接后再打开工具面板")
	}

	a.mu.Lock()
	if _, ok := a.monitors[termID]; ok {
		a.mu.Unlock()
		return nil
	}
	mon := e.Client.NewMonitor()
	a.monitors[termID] = mon
	a.mu.Unlock()

	go mon.Run(2*time.Second, func(info sshx.SysInfo) {
		runtime.EventsEmit(a.ctx, "monitor:data", MonitorEvent{TermID: termID, Info: info})
	})
	return nil
}

func (a *App) StopMonitor(termID string) error {
	a.mu.Lock()
	mon := a.monitors[termID]
	delete(a.monitors, termID)
	a.mu.Unlock()
	if mon != nil {
		mon.Stop()
	}
	return nil
}

// Container 是一个 Docker 容器的运行状态
type Container struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	Image    string  `json:"image"`
	State    string  `json:"state"`
	Status   string  `json:"status"`
	Ports    string  `json:"ports"`
	CPU      float64 `json:"cpu"`
	MemUsed  int64   `json:"memUsed"`
	MemLimit int64   `json:"memLimit"`
	MemPct   float64 `json:"memPct"`
}

// DockerContainers 列出主机上的容器及其实时占用。
func (a *App) DockerContainers(termID string) ([]Container, error) {
	e := a.entry(termID)
	if e == nil {
		return nil, errors.New("会话已断开：重新连接后再查看容器")
	}

	list, err := e.Client.Exec(
		`docker ps -a --format '{{.ID}}|{{.Names}}|{{.Image}}|{{.State}}|{{.Status}}|{{.Ports}}' 2>&1`,
	)
	if err != nil && strings.TrimSpace(list) == "" {
		return nil, errors.New("执行 docker 命令失败：可能是权限不足或 Docker 未启动")
	}
	if strings.Contains(list, "command not found") || strings.Contains(list, "not found") ||
		strings.Contains(list, "permission denied") {
		return nil, errors.New("这台主机没有安装 Docker，或当前用户没有执行权限（可尝试 sudo 或加入 docker 组）")
	}

	containers := []Container{}
	for _, line := range strings.Split(strings.TrimSpace(list), "\n") {
		f := strings.Split(line, "|")
		if len(f) < 6 || f[0] == "CONTAINER ID" {
			continue
		}
		containers = append(containers, Container{
			ID:     f[0],
			Name:   f[1],
			Image:  f[2],
			State:  f[3],
			Status: f[4],
			Ports:  f[5],
		})
	}
	if len(containers) == 0 {
		return containers, nil
	}

	stats, err := e.Client.Exec(
		`docker stats --no-stream --format '{{.Name}}|{{.CPUPerc}}|{{.MemUsage}}|{{.MemPerc}}' 2>/dev/null`,
	)
	if err == nil {
		byName := map[string]struct {
			cpu      float64
			memUsed  int64
			memLimit int64
			memPct   float64
		}{}
		for _, line := range strings.Split(strings.TrimSpace(stats), "\n") {
			f := strings.Split(line, "|")
			if len(f) < 4 {
				continue
			}
			cpu, _ := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(f[1]), "%"), 64)
			memPct, _ := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(f[3]), "%"), 64)
			used, limit := int64(0), int64(0)
			parts := strings.Split(f[2], "/")
			if len(parts) == 2 {
				used = parseDockerSize(strings.TrimSpace(parts[0]))
				limit = parseDockerSize(strings.TrimSpace(parts[1]))
			}
			byName[f[0]] = struct {
				cpu      float64
				memUsed  int64
				memLimit int64
				memPct   float64
			}{cpu, used, limit, memPct}
		}
		for i := range containers {
			if s, ok := byName[containers[i].Name]; ok {
				containers[i].CPU = s.cpu
				containers[i].MemUsed = s.memUsed
				containers[i].MemLimit = s.memLimit
				containers[i].MemPct = s.memPct
			}
		}
	}

	sort.SliceStable(containers, func(i, j int) bool {
		if containers[i].State != containers[j].State {
			return containers[i].State == "running"
		}
		return containers[i].Name < containers[j].Name
	})
	return containers, nil
}

func parseDockerSize(s string) int64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	units := []struct {
		suffix string
		mult   float64
	}{
		{"GiB", 1024 * 1024 * 1024}, {"MiB", 1024 * 1024}, {"KiB", 1024}, {"B", 1},
		{"GB", 1000 * 1000 * 1000}, {"MB", 1000 * 1000}, {"kB", 1000}, {"TB", 1000 * 1000 * 1000 * 1000},
	}
	for _, u := range units {
		if strings.HasSuffix(s, u.suffix) {
			v, err := strconv.ParseFloat(strings.TrimSuffix(s, u.suffix), 64)
			if err != nil {
				return 0
			}
			return int64(v * u.mult)
		}
	}
	v, _ := strconv.ParseFloat(s, 64)
	return int64(v)
}

// ServiceStatus 是常用服务（nginx/mysql 等）的状态
type ServiceStatus struct {
	Name    string `json:"name"`
	State   string `json:"state"`
	Version string `json:"version"`
}

// K8sNode / K8sPod 是集群概况
type K8sNode struct {
	Name    string `json:"name"`
	Status  string `json:"status"`
	Roles   string `json:"roles"`
	Version string `json:"version"`
	IP      string `json:"ip"`
}

type K8sPod struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
	Ready     string `json:"ready"`
	Status    string `json:"status"`
	Restarts  string `json:"restarts"`
	Age       string `json:"age"`
	Node      string `json:"node"`
}

type K8sInfo struct {
	Available bool      `json:"available"`
	Command   string    `json:"command"`
	Message   string    `json:"message"`
	Nodes     []K8sNode `json:"nodes"`
	Pods      []K8sPod  `json:"pods"`
}

// HostServices 读取一批常用服务的运行状态。
func (a *App) HostServices(termID string) ([]ServiceStatus, error) {
	e := a.entry(termID)
	if e == nil {
		return nil, errors.New("会话已断开：重新连接后再查看服务")
	}
	names := []string{"nginx", "httpd", "mysql", "mysqld", "redis", "redis-server",
		"postgresql", "docker", "containerd", "sshd", "crond", "kubelet", "k3s", "nacos", "jenkins"}
	script := "for s in " + strings.Join(names, " ") +
		"; do st=$(systemctl is-active $s 2>/dev/null); if [ -n \"$st\" ] && [ \"$st\" != inactive ] && [ \"$st\" != unknown ]; then echo \"$s|$st\"; fi; done"
	out, _ := e.Client.Exec(script)
	out = strings.ReplaceAll(out, "\r", "")

	// k3s 用 k3s 命令，容器里常见 nginx 版本取自 nginx -v
	versions := map[string]string{}
	if v, err := e.Client.Exec("nginx -v 2>&1"); err == nil && strings.Contains(v, "nginx/") {
		versions["nginx"] = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(v), "nginx version:"))
	}
	if v, err := e.Client.Exec("mysql --version 2>/dev/null"); err == nil && strings.Contains(v, "Ver") {
		versions["mysql"] = firstField(strings.TrimSpace(v), 3)
	}

	list := []ServiceStatus{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(strings.TrimSpace(line), "|")
		if len(f) != 2 || f[0] == "" {
			continue
		}
		list = append(list, ServiceStatus{Name: f[0], State: f[1], Version: versions[f[0]]})
	}
	return list, nil
}

func firstField(s string, n int) string {
	f := strings.Fields(s)
	if len(f) >= n {
		return f[n-1]
	}
	return s
}

// K8sOverview 读取 Kubernetes / K3s 的节点和 Pod 概况。
func (a *App) K8sOverview(termID string) (K8sInfo, error) {
	info := K8sInfo{Nodes: []K8sNode{}, Pods: []K8sPod{}}
	e := a.entry(termID)
	if e == nil {
		return info, errors.New("会话已断开：重新连接后再查看集群")
	}

	probe, _ := e.Client.Exec("command -v kubectl >/dev/null 2>&1 && echo kubectl || (command -v k3s >/dev/null 2>&1 && echo k3s || echo none)")
	probe = strings.TrimSpace(probe)
	switch probe {
	case "kubectl":
		info.Command = "kubectl"
	case "k3s":
		info.Command = "k3s kubectl"
	default:
		info.Message = "这台主机上没有 kubectl / k3s，看不了集群（客户端本地集群也不会显示）"
		return info, nil
	}

	info.Available = true
	prefix := info.Command + " "

	nodes, _ := e.Client.Exec(prefix + "get nodes --no-headers 2>&1")
	for _, line := range strings.Split(strings.ReplaceAll(nodes, "\r", ""), "\n") {
		f := strings.Fields(line)
		if len(f) < 5 || strings.Contains(line, "command not found") || strings.Contains(line, "error:") {
			continue
		}
		ip := ""
		if len(f) >= 6 {
			ip = f[5]
		}
		info.Nodes = append(info.Nodes, K8sNode{Name: f[0], Status: f[1], Roles: f[2], Version: f[4], IP: ip})
	}

	pods, _ := e.Client.Exec(prefix + "get pods -A --no-headers 2>&1")
	for _, line := range strings.Split(strings.ReplaceAll(pods, "\r", ""), "\n") {
		f := strings.Fields(line)
		if len(f) < 6 || strings.Contains(line, "error:") {
			continue
		}
		node := ""
		if len(f) >= 8 {
			node = f[7]
		}
		info.Pods = append(info.Pods, K8sPod{
			Namespace: f[0],
			Name:      f[1],
			Ready:     f[2],
			Status:    f[3],
			Restarts:  f[4],
			Age:       f[5],
			Node:      node,
		})
		if len(info.Pods) >= 200 {
			break
		}
	}
	if len(info.Nodes) == 0 && len(info.Pods) == 0 {
		info.Message = "没读到集群信息：kubeconfig 可能没配好，或当前用户没有权限"
	}
	return info, nil
}

// ScanLargeFiles 在指定目录里按大小找出最大的文件，用于快速定位磁盘占用。
func (a *App) ScanLargeFiles(termID, paths string, minMB, top int) ([]LargeFile, error) {
	e := a.entry(termID)
	if e == nil {
		return nil, errors.New("会话已断开：重新连接后再扫描")
	}
	if minMB <= 0 {
		minMB = 100
	}
	if top <= 0 || top > 200 {
		top = 20
	}

	dirs := make([]string, 0, 4)
	for _, p := range strings.Fields(paths) {
		if !strings.HasPrefix(p, "/") || strings.ContainsAny(p, "'\"$`;&|<>\\") {
			continue
		}
		dirs = append(dirs, "'"+p+"'")
	}
	if len(dirs) == 0 {
		dirs = []string{"/"}
	}

	cmd := fmt.Sprintf(
		"find %s -xdev -type f -size +%dM -printf '%%s\\t%%p\\n' 2>/dev/null | sort -rn | head -n %d",
		strings.Join(dirs, " "), minMB, top,
	)

	out, err := e.Client.Exec(cmd)
	if err != nil && strings.TrimSpace(out) == "" {
		return nil, errors.New("扫描失败：命令无法执行，可能是权限不足或磁盘只读")
	}

	files := []LargeFile{}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 2)
		if len(parts) != 2 {
			continue
		}
		size, err := strconv.ParseInt(strings.TrimSpace(parts[0]), 10, 64)
		if err != nil {
			continue
		}
		files = append(files, LargeFile{Size: size, Path: strings.TrimSpace(parts[1])})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Size > files[j].Size })
	if len(files) > top {
		files = files[:top]
	}
	return files, nil
}
