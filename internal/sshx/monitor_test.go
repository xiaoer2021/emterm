package sshx

import (
	"math"
	"testing"
	"time"
)

const sampleMonitorOutput = `@@HOST
demo-host
5.14.0-437.el9.x86_64
@@CPUCOUNT
8
@@UPTIME
8123456.78 12345.67
@@LOAD
1.20 0.80 0.60 1/1234 5678
@@STAT1
cpu  100 0 50 1000 20 0 0 0 0 0
@@NET1
Inter-|   Receive                                                |  Transmit
 face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed
    lo:  1000 10 0 0 0 0 0 0 1000 10 0 0 0 0 0 0
 ens192: 5000 50 0 0 0 0 0 0 3000 30 0 0 0 0 0 0
@@MEM
MemTotal:       24910810 kB
MemAvailable:   10000000 kB
MemFree:         5000000 kB
Buffers:          100000 kB
Cached:          3000000 kB
SwapTotal:       2097152 kB
SwapFree:        1048576 kB
@@DF
Filesystem     1024-blocks     Used Available Capacity Mounted on
/dev/mapper/rl-root  85899345 72155450 13743895      84% /
/dev/sda1           1063256  254000    808000      24% /boot
tmpfs                1638400       0   1638400       0% /dev/shm
@@ADDR
2: ens192    inet 192.0.2.10/24 brd 192.0.2.255 scope global noprefixroute ens192
@@ROUTE
default via 192.0.2.1 dev ens192 proto static metric 100
192.0.2.0/24 dev ens192 proto kernel scope link src 192.0.2.10
@@STAT2
cpu  120 0 60 1200 24 0 0 0 0 0
@@NET2
Inter-|   Receive                                                |  Transmit
 face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed
    lo:  1000 10 0 0 0 0 0 0 1000 10 0 0 0 0 0 0
 ens192: 6200 60 0 0 0 0 0 0 3800 38 0 0 0 0 0 0
`

func TestParseMonitorOutput(t *testing.T) {
	info, err := parseMonitorOutput([]byte(sampleMonitorOutput))
	if err != nil {
		t.Fatal(err)
	}
	if !info.Supported {
		t.Fatal("expected supported")
	}
	if info.Hostname != "demo-host" {
		t.Errorf("hostname = %q", info.Hostname)
	}
	if info.Kernel != "5.14.0-437.el9.x86_64" {
		t.Errorf("kernel = %q", info.Kernel)
	}
	if info.Cores != 8 {
		t.Errorf("cores = %d", info.Cores)
	}
	if info.UptimeSec != 8123456 {
		t.Errorf("uptime = %d", info.UptimeSec)
	}
	if info.Load1 != 1.2 || info.Load5 != 0.8 || info.Load15 != 0.6 {
		t.Errorf("load = %v %v %v", info.Load1, info.Load5, info.Load15)
	}
	// dTotal = 20+10+200+4 = 234, idle = 200+4 = 204 → busy ≈ 12.8%
	if math.Abs(info.CPUPercent-12.8) > 0.2 {
		t.Errorf("cpu = %v", info.CPUPercent)
	}
	if info.MemTotal != 24910810*1024 || info.MemUsed != (24910810-10000000)*1024 {
		t.Errorf("mem total=%d used=%d", info.MemTotal, info.MemUsed)
	}
	if info.SwapUsed != 1048576*1024 {
		t.Errorf("swap used = %d", info.SwapUsed)
	}
	if info.IP != "192.0.2.10" || info.Gateway != "192.0.2.1" {
		t.Errorf("ip=%q gw=%q", info.IP, info.Gateway)
	}
	if len(info.Parts) != 2 {
		t.Fatalf("parts = %+v", info.Parts)
	}
	if info.Parts[0].Mount != "/" || math.Abs(info.Parts[0].Percent-84) > 0.1 {
		t.Errorf("root part = %+v", info.Parts[0])
	}
	if info.DiskTotal != 85899345*1024 || info.DiskUsed != 72155450*1024 {
		t.Errorf("disk = %d/%d", info.DiskUsed, info.DiskTotal)
	}
	if math.Abs(info.RxRate-1200) > 0.1 || math.Abs(info.TxRate-800) > 0.1 {
		t.Errorf("rates = %v/%v", info.RxRate, info.TxRate)
	}
	if len(info.Net) != 1 || info.Net[0].Name != "ens192" || info.Net[0].IP != "192.0.2.10" {
		t.Errorf("net = %+v", info.Net)
	}
}

func TestParseMonitorUnsupported(t *testing.T) {
	_, err := parseMonitorOutput([]byte("sh: /proc/stat: not found"))
	if err == nil {
		t.Fatal("expected unsupported error")
	}
	if _, ok := err.(*monitorUnsupported); !ok {
		t.Fatalf("got %T", err)
	}
	if monitorMessage(err) == "" {
		t.Fatal("empty message")
	}
}

// 走真实 SSH 通道：NewSession → exec → 解析 → 回调
func TestMonitorOverSSH(t *testing.T) {
	t.Setenv("AppData", t.TempDir())
	srv := startTestServer(t)
	c := dialTest(t, srv.addr, "secret")

	mon := c.NewMonitor()
	defer mon.Stop()

	got := make(chan SysInfo, 4)
	go mon.Run(2*time.Second, func(info SysInfo) { got <- info })

	select {
	case info := <-got:
		if !info.Supported {
			t.Fatalf("not supported: %s", info.Message)
		}
		if info.Hostname != "demo-host" || info.Cores != 8 {
			t.Fatalf("unexpected info: %+v", info)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("monitor timed out")
	}
}
