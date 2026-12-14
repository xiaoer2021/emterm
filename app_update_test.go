package main

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSemverNewer(t *testing.T) {
	cases := []struct {
		latest, current string
		want            bool
	}{
		{"1.0.1", "1.0.0", true},
		{"1.1.0", "1.0.9", true},
		{"2.0.0", "1.9.9", true},
		{"1.0.0", "1.0.0", false},
		{"0.9.9", "1.0.0", false},
		{"v0.2.0", "v0.1.0", true},
		{"1.0", "1.0.0", false},
		{"1.0.0-beta", "1.0.0", false},
		{"", "0.1.0", false},
		// Release 标题被误当成版本号时（atom 兜底），别把 7 解析成 0
		{"0.4.7 · AI 写操作先授权再执行", "0.4.6", true},
		{"v0.4.7 · AI 写操作先授权再执行", "0.4.7", false},
		{"0.4.6 · 旧版说明", "0.4.7", false},
	}
	for _, c := range cases {
		if got := semverNewer(c.latest, c.current); got != c.want {
			t.Errorf("semverNewer(%q, %q) = %v, want %v", c.latest, c.current, got, c.want)
		}
	}
}

func TestInfoFromTag(t *testing.T) {
	info := infoFromTag("owner/repo", "v9.9.9")
	if info.Latest != "9.9.9" {
		t.Fatalf("latest = %q", info.Latest)
	}
	if info.PageURL != "https://github.com/owner/repo/releases/tag/v9.9.9" {
		t.Errorf("page url = %q", info.PageURL)
	}
	if info.AssetURL != "https://github.com/owner/repo/releases/download/v9.9.9/emterm.exe" {
		t.Errorf("asset url = %q", info.AssetURL)
	}
	if !info.HasUpdate {
		t.Error("9.9.9 应该比当前版本新")
	}
	if infoFromTag("owner/repo", "v0.0.0").HasUpdate {
		t.Error("0.0.0 不该被判为有更新")
	}
}

func TestParseVer(t *testing.T) {
	got := parseVer("v1.2.3")
	if len(got) != 3 || got[0] != 1 || got[1] != 2 || got[2] != 3 {
		t.Fatalf("parseVer = %v", got)
	}
	// 带说明文字的版本号只认数字部分
	if got := parseVer("0.4.7 · AI 写操作先授权再执行"); len(got) != 3 || got[2] != 7 {
		t.Errorf("parseVer(带说明) = %v, want [0 4 7]", got)
	}
	if got := parseVer("V0.5.0"); len(got) != 3 || got[0] != 0 || got[1] != 5 || got[2] != 0 {
		t.Errorf("parseVer(V0.5.0) = %v", got)
	}
	if got := parseVer(""); len(got) != 0 {
		t.Errorf("parseVer(空) = %v, want empty", got)
	}
}

func TestBeforeCloseWithoutPendingUpdate(t *testing.T) {
	a := &App{}
	if a.beforeClose() {
		t.Error("没有待应用的更新时不该拦住关闭窗口")
	}
}

// 换不动（文件没了）也要放行关闭，同时保留状态方便面板里再试一次
func TestBeforeCloseKeepsStateWhenApplyFails(t *testing.T) {
	a := &App{}
	a.markPendingUpdate(filepath.Join(t.TempDir(), "not-here.exe"))
	if a.beforeClose() {
		t.Error("更新文件不存在时不该拦住关闭窗口")
	}
	a.updMu.Lock()
	defer a.updMu.Unlock()
	if a.updPath == "" {
		t.Error("替换失败后应保留待应用路径")
	}
	if a.updBusy {
		t.Error("替换失败后应复位 busy，别卡成永远不升级")
	}
}

func TestTagFromReleaseLink(t *testing.T) {
	cases := map[string]string{
		"https://github.com/o/r/releases/tag/v0.4.7":       "v0.4.7",
		"https://github.com/o/r/releases/tag/v0.4.7?x=1":   "v0.4.7",
		"https://github.com/o/r/releases/tag/v1.0.0#notes": "v1.0.0",
		"https://github.com/o/r/releases":                  "",
		"":                                                 "",
	}
	for href, want := range cases {
		if got := tagFromReleaseLink(href); got != want {
			t.Errorf("tagFromReleaseLink(%q) = %q, want %q", href, got, want)
		}
	}
}

// 需要联网，默认跳过：EMTERM_LIVE_UPDATE=1 go test -run TestCheckUpdateLive ./...
func TestCheckUpdateLive(t *testing.T) {
	if os.Getenv("EMTERM_LIVE_UPDATE") != "1" {
		t.Skip("设置 EMTERM_LIVE_UPDATE=1 才跑真实检查")
	}
	app := &App{}
	info := app.CheckUpdate()
	if info.Error != "" {
		t.Fatalf("检查失败：%s", info.Error)
	}
	t.Logf("current=%s latest=%s hasUpdate=%v asset=%s", info.Current, info.Latest, info.HasUpdate, info.AssetName)
}

// atom 兜底路径：不消耗 API 配额，但要拿到版本号、说明和 exe 地址
func TestFetchReleaseFallbackLive(t *testing.T) {
	if os.Getenv("EMTERM_LIVE_UPDATE") != "1" {
		t.Skip("设置 EMTERM_LIVE_UPDATE=1 才跑真实请求")
	}
	info, err := fetchReleaseFallback(updateRepo, nil)
	if err != nil {
		t.Fatalf("atom 兜底失败：%v", err)
	}
	if info.Latest == "" {
		t.Fatal("没拿到版本号")
	}
	if info.Notes == "" || info.Notes == "（暂时拿不到这一版的详细说明）" {
		t.Fatalf("没拿到更新说明：%q", info.Notes)
	}
	if info.AssetURL == "" {
		t.Fatal("没拿到 exe 下载地址")
	}
	t.Logf("latest=%s asset=%s\n%s", info.Latest, info.AssetName, info.Notes[:min(120, len(info.Notes))])
}

func TestHTMLToText(t *testing.T) {
	got := htmlToText("<h2>界面</h2>\n<ul>\n<li>第一项</li>\n<li>A &amp; B</li>\n</ul>")
	want := "## 界面\n- 第一项\n- A & B"
	if got != want {
		t.Fatalf("htmlToText =\n%q\nwant\n%q", got, want)
	}
}

func TestParseProxyServer(t *testing.T) {
	cases := []struct{ raw, want string }{
		{"127.0.0.1:7890", "http://127.0.0.1:7890"},
		{"http://127.0.0.1:3128", "http://127.0.0.1:3128"},
		{"http=127.0.0.1:7890;https=127.0.0.1:7891", "http://127.0.0.1:7891"},
		{"https=proxy.corp:8080;http=other:1", "http://proxy.corp:8080"},
		{"ftp=x:1;http=127.0.0.1:9", "http://127.0.0.1:9"},
		{"socks=127.0.0.1:1080", "socks5://127.0.0.1:1080"},
		{"  ", ""},
		{"", ""},
	}
	for _, c := range cases {
		got := parseProxyServer(c.raw)
		if c.want == "" {
			if got != nil {
				t.Errorf("parseProxyServer(%q) = %v, want nil", c.raw, got)
			}
			continue
		}
		if got == nil || got.String() != c.want {
			t.Errorf("parseProxyServer(%q) = %v, want %s", c.raw, got, c.want)
		}
	}
}

// parseRangeHeader 解析 "bytes=start-end"，end 缺省表示到文件末尾。
func parseRangeHeader(header string, size int64) (int64, int64, bool) {
	if !strings.HasPrefix(header, "bytes=") {
		return 0, 0, false
	}
	spec := strings.TrimPrefix(header, "bytes=")
	parts := strings.SplitN(spec, "-", 2)
	if len(parts) != 2 {
		return 0, 0, false
	}
	start, err := strconv.ParseInt(strings.TrimSpace(parts[0]), 10, 64)
	if err != nil || start < 0 || start >= size {
		return 0, 0, false
	}
	end := size - 1
	if v, err := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64); err == nil && v < end {
		end = v
	}
	if end < start {
		return 0, 0, false
	}
	return start, end, true
}

func rangePayload(n int64) []byte {
	buf := make([]byte, n)
	for i := range buf {
		buf[i] = byte(i % 251)
	}
	return buf
}

func TestDownloadParallelMergesSegments(t *testing.T) {
	payload := rangePayload(8 << 20) // 8MB → 2 段

	var mu sync.Mutex
	var ranges []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		ranges = append(ranges, r.Header.Get("Range"))
		mu.Unlock()
		w.Header().Set("Accept-Ranges", "bytes")
		http.ServeContent(w, r, "update-test.exe", time.Time{}, bytes.NewReader(payload))
	}))
	defer srv.Close()

	dir := t.TempDir()
	part := filepath.Join(dir, "emterm.exe.part")
	app := &App{}
	if err := app.downloadParallel(nil, srv.URL, part, int64(len(payload)), 4); err != nil {
		t.Fatalf("downloadParallel: %v", err)
	}

	got, err := os.ReadFile(part)
	if err != nil {
		t.Fatalf("读回下载文件: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("分段合并后内容不一致：got %d 字节, want %d", len(got), len(payload))
	}
	if len(ranges) < 2 {
		t.Fatalf("只发了 %d 个 Range 请求，没有分段", len(ranges))
	}
	for _, rg := range ranges {
		if !strings.HasPrefix(rg, "bytes=") {
			t.Fatalf("请求没带 Range：%q", rg)
		}
	}
}

func TestDownloadParallelNoRangeFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 故意无视 Range，回 200 全量
		w.Header().Set("Content-Length", "4096")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(make([]byte, 4096))
	}))
	defer srv.Close()

	part := filepath.Join(t.TempDir(), "x.part")
	app := &App{}
	err := app.downloadParallel(nil, srv.URL, part, 8<<20, 4)
	if !errors.Is(err, errRangeUnsupported) {
		t.Fatalf("downloadParallel = %v, want errRangeUnsupported", err)
	}
}

func TestDownloadParallelResumesDroppedSegment(t *testing.T) {
	payload := rangePayload(8 << 20)

	var firstRequest atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start, end, ok := parseRangeHeader(r.Header.Get("Range"), int64(len(payload)))
		if !ok {
			http.Error(w, "range required", http.StatusRequestedRangeNotSatisfiable)
			return
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
		w.Header().Set("Content-Length", strconv.FormatInt(end-start+1, 10))
		w.WriteHeader(http.StatusPartialContent)
		if firstRequest.CompareAndSwap(false, true) {
			// 第一次：只给一半就硬断，模拟 GitHub/代理中途断流
			_, _ = w.Write(payload[start : start+(end-start)/2])
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			panic(http.ErrAbortHandler)
		}
		_, _ = w.Write(payload[start : end+1])
	}))
	defer srv.Close()

	part := filepath.Join(t.TempDir(), "resume.part")
	app := &App{}
	if err := app.downloadParallel(nil, srv.URL, part, int64(len(payload)), 4); err != nil {
		t.Fatalf("downloadParallel: %v", err)
	}
	got, err := os.ReadFile(part)
	if err != nil {
		t.Fatalf("读回下载文件: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("断点续传后内容不一致：got %d 字节", len(got))
	}
}

// 不管环境里配了什么代理，最后一条路必须是直连：
// 否则「代理软件关了、IE 代理设置还留着」时更新就彻底不可用。
func TestUpdateProxiesEndsWithDirect(t *testing.T) {
	paths := updateProxies()
	if len(paths) == 0 {
		t.Fatal("至少要有一条路径")
	}
	if paths[len(paths)-1] != nil {
		t.Fatal("最后一条路径必须是直连（nil）")
	}
}

// 面板里已经拿到资源地址时，下载不该再去查一遍 Release：
// 网络抖动时那一查最容易超时，用户看到的就是「下载失败」。
func TestDownloadUpdateUsesGivenAsset(t *testing.T) {
	payload := bytes.Repeat([]byte{0x5a}, 2500<<10) // 超过分段阈值
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Accept-Ranges", "bytes")
		http.ServeContent(w, r, "update-test.exe", time.Time{}, bytes.NewReader(payload))
	}))
	defer srv.Close()

	old := updateRepo
	updateRepo = "" // 置空后一旦再去 CheckUpdate 就会失败，正好证明没去查
	defer func() { updateRepo = old }()

	app := &App{}
	// 用不冲突的文件名：tmp\emterm-update\emterm.exe 可能正被运行中的旧版本占着
	path, err := app.DownloadUpdate(srv.URL+"/download/update-test.exe", int64(len(payload)))
	if err != nil {
		t.Fatalf("DownloadUpdate: %v", err)
	}
	defer os.Remove(path)

	if base := filepath.Base(path); base != "update-test.exe" {
		t.Fatalf("保存文件名 = %q", base)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读回下载文件: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("下载内容不一致：got %d 字节，want %d", len(got), len(payload))
	}
}

// 代理连不通时必须自动改用直连，不能整个下载失败。
func TestDownloadFallsBackToDirect(t *testing.T) {
	payload := bytes.Repeat([]byte{0x33}, 1500<<10)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Accept-Ranges", "bytes")
		http.ServeContent(w, r, "asset.exe", time.Time{}, bytes.NewReader(payload))
	}))
	defer srv.Close()

	deadProxy, err := url.Parse("http://127.0.0.1:1") // 没有任何东西在监听
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	part, dest := filepath.Join(dir, "a.part"), filepath.Join(dir, "a.exe")
	app := &App{}
	got, err := app.downloadAlong(srv.URL, part, dest, int64(len(payload)),
		[]proxyFunc{http.ProxyURL(deadProxy), nil})
	if err != nil {
		t.Fatalf("代理挂了应该回退直连：%v", err)
	}
	if got != dest {
		t.Fatalf("返回路径 = %q", got)
	}
	data, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("读回文件: %v", err)
	}
	if !bytes.Equal(data, payload) {
		t.Fatalf("内容不一致：got %d 字节，want %d", len(data), len(payload))
	}
	if _, err := os.Stat(part); !os.IsNotExist(err) {
		t.Fatal("成功后续传文件应该已被 rename 掉")
	}
}

// 更新收尾：把自己（这里的测试二进制）写到 target，覆盖旧文件。
func TestReplaceSelfOverwritesTarget(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "emterm.exe")
	if err := os.WriteFile(target, []byte("old-version"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := replaceSelf(target); err != nil {
		t.Fatalf("replaceSelf: %v", err)
	}

	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("读回被替换的文件: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("覆盖后内容不对：got %d 字节，want %d", len(got), len(want))
	}
	if _, err := os.Stat(target + ".new"); !os.IsNotExist(err) {
		t.Fatal("临时 .new 文件应该已经 rename 掉")
	}
}

// 程序所在目录写不进去时要给出明确错误，而不是静默失败。
func TestReplaceSelfReportsUnwritableTarget(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows 专属路径行为")
	}
	dir := t.TempDir()
	missing := filepath.Join(dir, "no-such-dir", "emterm.exe")
	if err := replaceSelf(missing); err == nil {
		t.Fatal("目录不存在时应该报错")
	}
}
