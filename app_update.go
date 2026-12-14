package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
	"golang.org/x/sys/windows/registry"
)

// updateRepo 是发布版本的 GitHub 仓库（owner/name）。
// 发布时可以用 -ldflags "-X main.updateRepo=someone/emterm" 覆盖。
var updateRepo = "xiaoer2021/emterm"

// ---------- 网络：代理选择 ----------

// hasEnvProxy 判断有没有标准的代理环境变量。
func hasEnvProxy() bool {
	for _, k := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy"} {
		if strings.TrimSpace(os.Getenv(k)) != "" {
			return true
		}
	}
	return false
}

// parseProxyServer 把系统代理字符串解析成 URL。
// 支持两种写法："127.0.0.1:7890" 和 "http=127.0.0.1:7890;https=127.0.0.1:7890;socks=..."。
func parseProxyServer(raw string) *url.URL {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	pick := raw
	if strings.Contains(raw, "=") {
		byScheme := map[string]string{}
		for _, seg := range strings.Split(raw, ";") {
			k, v, ok := strings.Cut(seg, "=")
			if !ok {
				continue
			}
			byScheme[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
		}
		pick = byScheme["https"]
		if pick == "" {
			pick = byScheme["http"]
		}
		if pick == "" {
			pick = byScheme["socks"]
			if pick != "" && !strings.Contains(pick, "://") {
				pick = "socks5://" + pick
			}
		}
	}
	if pick == "" {
		return nil
	}
	if !strings.Contains(pick, "://") {
		pick = "http://" + pick
	}
	u, err := url.Parse(pick)
	if err != nil || u.Host == "" {
		return nil
	}
	return u
}

// systemProxyURL 读 Windows「Internet 选项」里的手动代理。
// 只认 ProxyEnable=1 + ProxyServer；只配了 PAC（AutoConfigURL）时不解析，按直连处理。
func systemProxyURL() *url.URL {
	key, err := registry.OpenKey(registry.CURRENT_USER,
		`Software\Microsoft\Windows\CurrentVersion\Internet Settings`, registry.QUERY_VALUE)
	if err != nil {
		return nil
	}
	defer key.Close()
	enable, _, err := key.GetIntegerValue("ProxyEnable")
	if err != nil || enable == 0 {
		return nil
	}
	server, _, err := key.GetStringValue("ProxyServer")
	if err != nil {
		return nil
	}
	return parseProxyServer(server)
}

// proxyFunc 是 http.Transport.Proxy 的类型；nil 表示直连。
type proxyFunc = func(*http.Request) (*url.URL, error)

// updateProxies 返回更新请求依次尝试的网络路径：环境变量代理 → 系统代理 → 直连。
// 桌面双击启动的 exe 没有 *_PROXY 环境变量，所以系统代理这一档很关键；
// 但「代理软件关了、IE 代理设置还留着」也很常见，最后一定要留直连兜底，
// 否则一次换网就能把更新卡死在代理上。
func updateProxies() []proxyFunc {
	var out []proxyFunc
	if hasEnvProxy() {
		out = append(out, http.ProxyFromEnvironment)
	} else if u := systemProxyURL(); u != nil {
		out = append(out, http.ProxyURL(u))
	}
	return append(out, nil)
}

// updateTransport 是检查/下载请求用的 Transport；px 为 nil 时直连。
func updateTransport(px proxyFunc, forceH1 bool) *http.Transport {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = px
	tr.TLSHandshakeTimeout = 15 * time.Second
	tr.IdleConnTimeout = 30 * time.Second
	tr.MaxIdleConns = 8
	tr.MaxIdleConnsPerHost = 8
	if forceH1 {
		// 关掉 h2 自动升级：有些代理会把大文件的 h2 流截断
		tr.ForceAttemptHTTP2 = false
		tr.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{}
	}
	return tr
}

// UpdateInfo 是检查更新的结果。
type UpdateInfo struct {
	Current     string `json:"current"`
	Latest      string `json:"latest"`
	HasUpdate   bool   `json:"hasUpdate"`
	Notes       string `json:"notes"`
	PublishedAt string `json:"publishedAt"`
	PageURL     string `json:"pageUrl"`
	AssetURL    string `json:"assetUrl"`
	AssetName   string `json:"assetName"`
	Size        int64  `json:"size"`
	Error       string `json:"error"`
}

// UpdateProgress 是下载进度事件。
type UpdateProgress struct {
	Done  int64 `json:"done"`
	Total int64 `json:"total"`
}

type ghRelease struct {
	TagName     string    `json:"tag_name"`
	Name        string    `json:"name"`
	Body        string    `json:"body"`
	PublishedAt time.Time `json:"published_at"`
	HTMLURL     string    `json:"html_url"`
	Assets      []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
		Size               int64  `json:"size"`
	} `json:"assets"`
}

// Version 返回当前程序版本。
func (a *App) Version() string { return appVersion }

// CheckUpdate 查询 GitHub 上最新的 Release，和当前版本比较。
// 代理这条走不通就自动改直连再试一次：只认一条路时，一次网络变化
// （代理软件关了、IE 代理设置还留着）就会让更新彻底不可用。
func (a *App) CheckUpdate() UpdateInfo {
	info := UpdateInfo{Current: appVersion}

	repo := strings.TrimSpace(updateRepo)
	if repo == "" || strings.HasPrefix(repo, "YOUR") {
		info.Error = "还没有配置更新源（updateRepo）"
		return info
	}

	paths := updateProxies()
	var lastErr string
	for i, px := range paths {
		res, err := checkLatest(repo, px, i == len(paths)-1)
		if err == nil {
			return res
		}
		lastErr = err.Error()
	}
	if lastErr == "" {
		lastErr = "检查更新失败"
	}
	if len(paths) > 1 {
		lastErr += "（代理和直连都试过了）"
	}
	info.Error = lastErr
	return info
}

// checkLatest 用一条网络路径查最新版本；px 为 nil 表示直连。
// allowFallback 表示后面没有别的路可试了：这时才用 atom / 302 兜底，
// 否则连接层失败直接返回，让调用方尽快换路（代理挂了时要立刻改直连）。
func checkLatest(repo string, px proxyFunc, allowFallback bool) (UpdateInfo, error) {
	info := UpdateInfo{Current: appVersion}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	url := fmt.Sprintf("https://api.github.com/repos/%s/releases/latest", repo)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return info, errors.New("检查更新失败：" + err.Error())
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "EmTerm/"+appVersion)

	resp, err := (&http.Client{Transport: updateTransport(px, false), Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		if !allowFallback {
			return info, errors.New("连不上 GitHub（网络或代理问题）：" + err.Error())
		}
		// 网络问题先别放弃：releases.atom 和 releases/latest 跳转都不需要 API 配额
		if fb, ferr := fetchReleaseFallback(repo, px); ferr == nil {
			return fb, nil
		}
		if tag, rerr := latestTagByRedirect(repo, px); rerr == nil {
			return infoFromTag(repo, tag), nil
		}
		return info, errors.New("连不上 GitHub（网络或代理问题）：" + err.Error())
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return info, errors.New("仓库里还没有发布过版本")
	default:
		// 403 / 429 多半是未登录请求被限流（每小时 60 次）：改走不需要配额的两条路
		if fb, ferr := fetchReleaseFallback(repo, px); ferr == nil {
			return fb, nil
		}
		if tag, rerr := latestTagByRedirect(repo, px); rerr == nil {
			return infoFromTag(repo, tag), nil
		}
		return info, fmt.Errorf("GitHub 返回 %d", resp.StatusCode)
	}

	var rel ghRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&rel); err != nil {
		return info, errors.New("解析更新信息失败：" + err.Error())
	}

	info.Latest = strings.TrimPrefix(rel.TagName, "v")
	info.Notes = strings.TrimSpace(rel.Body)
	info.PageURL = rel.HTMLURL
	if !rel.PublishedAt.IsZero() {
		info.PublishedAt = rel.PublishedAt.Local().Format("2006-01-02 15:04")
	}

	// 优先挑 Windows 的 exe 资源
	for _, as := range rel.Assets {
		name := strings.ToLower(as.Name)
		if !strings.HasSuffix(name, ".exe") {
			continue
		}
		if info.AssetURL == "" || strings.Contains(name, "windows") || strings.Contains(name, "emterm") {
			info.AssetURL = as.BrowserDownloadURL
			info.AssetName = as.Name
			info.Size = as.Size
			if strings.Contains(name, "windows") || strings.Contains(name, "emterm") {
				break
			}
		}
	}

	info.HasUpdate = semverNewer(info.Latest, appVersion) && info.AssetURL != ""
	return info, nil
}

// atomFeed 是 releases.atom 的最小结构：只取最新一条的标题、时间、正文。
type atomFeed struct {
	Entries []struct {
		Title   string `xml:"title"`
		Updated string `xml:"updated"`
		Content string `xml:"content"`
		Link    struct {
			Href string `xml:"href,attr"`
		} `xml:"link"`
	} `xml:"entry"`
}

var (
	reOpenH  = regexp.MustCompile(`(?i)<h[1-6][^>]*>`)
	reCloseH = regexp.MustCompile(`(?i)</h[1-6]>`)
	reLi     = regexp.MustCompile(`(?i)<li[^>]*>`)
	rePOpen  = regexp.MustCompile(`(?i)<(p|div|ul|ol|tr|br)[^>]*>`)
	reAnyTag = regexp.MustCompile(`(?s)<[^>]+>`)
	reBlank  = regexp.MustCompile(`\n[ \t]*\n`)
	reSpaces = regexp.MustCompile(`[ \t]+\n`)
)

// htmlToText 把 Release 正文的 HTML 转成和 GitHub 上一样的 Markdown 片段。
func htmlToText(src string) string {
	s := strings.ReplaceAll(src, "\r\n", "\n")
	s = reOpenH.ReplaceAllString(s, "\n## ")
	s = reCloseH.ReplaceAllString(s, "\n")
	s = reLi.ReplaceAllString(s, "\n- ")
	s = rePOpen.ReplaceAllString(s, "\n")
	s = reAnyTag.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	s = strings.ReplaceAll(s, "\u00a0", " ")
	s = reSpaces.ReplaceAllString(s, "\n")
	// GitHub 的 HTML 是一行一个标签，去掉标签后会留下空行，压成单行换行
	for i := 0; i < 4 && reBlank.MatchString(s); i++ {
		s = reBlank.ReplaceAllString(s, "\n")
	}
	return strings.TrimSpace(s)
}

// findAssetURL 从发布页的资源列表里找 exe 下载地址（不需要 API 配额）。
func findAssetURL(repo, tag string, px proxyFunc) string {
	url := fmt.Sprintf("https://github.com/%s/releases/expanded_assets/%s", repo, tag)
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return ""
	}
	req.Header.Set("User-Agent", "EmTerm/"+appVersion)
	resp, err := (&http.Client{Transport: updateTransport(px, false), Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return ""
	}
	re := regexp.MustCompile(`href="(/[^"]*/releases/download/[^"]+?\.exe)"`)
	m := re.FindSubmatch(body)
	if len(m) < 2 {
		return ""
	}
	return "https://github.com" + string(m[1])
}

// fetchReleaseFallback 走 releases.atom：这条路径不消耗 API 配额，
// 既能拿到最新版本号，也能拿到完整更新说明。
func fetchReleaseFallback(repo string, px proxyFunc) (UpdateInfo, error) {
	info := UpdateInfo{Current: appVersion}

	req, err := http.NewRequest(http.MethodGet, "https://github.com/"+repo+"/releases.atom", nil)
	if err != nil {
		return info, err
	}
	req.Header.Set("User-Agent", "EmTerm/"+appVersion)
	resp, err := (&http.Client{Transport: updateTransport(px, false), Timeout: 12 * time.Second}).Do(req)
	if err != nil {
		return info, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return info, fmt.Errorf("atom 返回 %d", resp.StatusCode)
	}

	var feed atomFeed
	if err := xml.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&feed); err != nil {
		return info, err
	}
	if len(feed.Entries) == 0 {
		return info, errors.New("atom 里没有发布记录")
	}

	e := feed.Entries[0]
	// atom 条目的 title 是 Release 名称（可能写成「v0.4.7 · 一句话说明」），
	// 真正的 tag 在 link 里；只信 title 会把说明文字当成版本号。
	tag := tagFromReleaseLink(e.Link.Href)
	if tag == "" {
		tag = strings.TrimSpace(e.Title)
	}
	if tag == "" {
		return info, errors.New("atom 条目没有标题")
	}
	info.Latest = strings.TrimPrefix(strings.TrimPrefix(tag, "v"), "V")
	info.Notes = htmlToText(e.Content)
	info.PageURL = e.Link.Href
	if t, perr := time.Parse(time.RFC3339, strings.TrimSpace(e.Updated)); perr == nil {
		info.PublishedAt = t.Local().Format("2006-01-02 15:04")
	}
	if u := findAssetURL(repo, tag, px); u != "" {
		info.AssetURL = u
		info.AssetName = filepath.Base(strings.SplitN(u, "?", 2)[0])
	}
	info.HasUpdate = semverNewer(info.Latest, appVersion) && info.AssetURL != ""
	return info, nil
}

// latestTagByRedirect 用 releases/latest 的 302 跳转拿最新 tag。
// 这条路径不消耗 API 配额，用来兜住「未登录请求被限流」的情况。
func latestTagByRedirect(repo string, px proxyFunc) (string, error) {
	client := &http.Client{
		Transport: updateTransport(px, false),
		Timeout:   12 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse // 只看第一跳的 Location
		},
	}
	req, err := http.NewRequest(http.MethodGet, "https://github.com/"+repo+"/releases/latest", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "EmTerm/"+appVersion)
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	loc := resp.Header.Get("Location")
	if loc == "" {
		return "", fmt.Errorf("没有跳转信息（HTTP %d）", resp.StatusCode)
	}
	const marker = "/releases/tag/"
	i := strings.LastIndex(loc, marker)
	if i < 0 {
		return "", fmt.Errorf("跳转地址里没有 tag: %s", loc)
	}
	tag := loc[i+len(marker):]
	if j := strings.IndexAny(tag, "?#"); j >= 0 {
		tag = tag[:j]
	}
	if strings.TrimSpace(tag) == "" {
		return "", errors.New("跳转地址里的 tag 是空的")
	}
	return tag, nil
}

// infoFromTag 在拿不到 Release 详情时，用 tag 拼出可用信息。
// 资产名固定为 emterm.exe（发布流程里约定的名字）。
func infoFromTag(repo, tag string) UpdateInfo {
	info := UpdateInfo{Current: appVersion}
	info.Latest = strings.TrimPrefix(strings.TrimPrefix(tag, "v"), "V")
	info.PageURL = "https://github.com/" + repo + "/releases/tag/" + tag
	info.AssetURL = fmt.Sprintf("https://github.com/%s/releases/download/%s/emterm.exe", repo, tag)
	info.AssetName = "emterm.exe"
	info.Notes = "（暂时拿不到这一版的详细说明）"
	info.HasUpdate = semverNewer(info.Latest, appVersion)
	return info
}

// tagFromReleaseLink 从 atom 条目的链接里取 tag：
// https://github.com/o/r/releases/tag/v0.4.7 -> v0.4.7。
func tagFromReleaseLink(href string) string {
	const marker = "/releases/tag/"
	i := strings.LastIndex(href, marker)
	if i < 0 {
		return ""
	}
	tag := href[i+len(marker):]
	if j := strings.IndexAny(tag, "?#"); j >= 0 {
		tag = tag[:j]
	}
	return strings.TrimSpace(tag)
}

// semverNewer 判断 latest 是否比 current 新。都按 v1.2.3 这种数字段比较。
func semverNewer(latest, current string) bool {
	a, b := parseVer(latest), parseVer(current)
	for i := 0; i < len(a) || i < len(b); i++ {
		var x, y int
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		if x != y {
			return x > y
		}
	}
	return false
}

// parseVer 取出 v1.2.3 的数字段。每段只认开头的数字：
// 「0.4.7 · 一句话说明」这种带标题的写法也能解析成 [0,4,7]，
// 否则 Atoi 失败会被静默当成 0，新版就会被判成「已是最新」。
func parseVer(v string) []int {
	v = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(v, "v"), "V"))
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	var out []int
	for _, seg := range strings.Split(v, ".") {
		seg = strings.TrimSpace(seg)
		n := 0
		for n < len(seg) && seg[n] >= '0' && seg[n] <= '9' {
			n++
		}
		if n == 0 {
			break
		}
		x, err := strconv.Atoi(seg[:n])
		if err != nil {
			break
		}
		out = append(out, x)
		if n < len(seg) {
			break // 「7 · 说明」这种，说明文字不再参与比较
		}
	}
	return out
}

// DownloadUpdate 把最新版 exe 下到临时目录，过程中发 update:progress 事件。
//
// assetURL/size 由调用方传入（面板里已经检查过一次），这样网络抖动时
// 不必重新查一遍 Release 才能下载；传空则自己再检查一次。
//
// GitHub 的 release 资产是一串带签名的长 URL，走代理/公司网络时经常中途 EOF，
// 而且单个连接常被限到几十 KB/s。所以这里做四件事：可能的话分段并发下载、
// 断点续传（Range）、失败重试、必要时退回 HTTP/1.1。
func (a *App) DownloadUpdate(assetURL string, size int64) (string, error) {
	var name string
	if assetURL = strings.TrimSpace(assetURL); assetURL == "" {
		info := a.CheckUpdate()
		if info.Error != "" {
			return "", errors.New(info.Error)
		}
		if !info.HasUpdate || info.AssetURL == "" {
			return "", errors.New("已经是最新版本")
		}
		assetURL, size, name = info.AssetURL, info.Size, info.AssetName
	}
	if size < 0 {
		size = 0 // 0 表示长度未知：不分段、也不校验大小
	}
	if name == "" {
		name = filepath.Base(strings.SplitN(assetURL, "?", 2)[0])
	}
	if name == "" || strings.ContainsAny(name, `/\:`) {
		name = "emterm.exe"
	}

	dir := filepath.Join(os.TempDir(), "emterm-update")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("无法创建临时目录: %w", err)
	}
	dest := filepath.Join(dir, name)
	part := dest + ".part"

	saved, err := a.downloadAlong(assetURL, part, dest, size, updateProxies())
	if err != nil {
		return "", err
	}
	// 记下来：用户不想点「立即重启」，直接关窗口也能升级
	a.markPendingUpdate(saved)
	return saved, nil
}

// markPendingUpdate 记住已下好的更新文件（空串表示没有）。
func (a *App) markPendingUpdate(path string) {
	a.updMu.Lock()
	a.updPath = path
	a.updMu.Unlock()
}

// beforeClose 在用户点窗口关闭时由 Wails 调用。
//
// 已经下好更新就直接替换并重启（返回 true 拦下这次关闭），
// 没有更新或正在替换就放行，用户照常关窗口；替换失败也不拦，
// 保留待应用状态，面板里的「立即重启」还能再试。
func (a *App) beforeClose() bool {
	a.updMu.Lock()
	path, busy := a.updPath, a.updBusy
	a.updMu.Unlock()
	if path == "" || busy {
		return false
	}
	a.updMu.Lock()
	a.updBusy = true
	a.updMu.Unlock()

	// ApplyUpdate 成功后会自己退出并重启，不需要放行这次关闭
	if err := a.ApplyUpdate(path); err != nil {
		a.updMu.Lock()
		a.updBusy = false
		a.updMu.Unlock()
		return false
	}
	return true
}

// downloadAlong 按给定顺序尝试网络路径（代理先，直连兜底），成功就落到 dest。
// 代理软件关了但 IE 代理设置还在时，只走代理会一直超时，用户看到的就是「下载失败」。
func (a *App) downloadAlong(rawURL, part, dest string, size int64, paths []proxyFunc) (string, error) {
	var lastErr error
	for i, px := range paths {
		_ = os.Remove(part)
		err := a.downloadVia(px, rawURL, part, size, i < len(paths)-1)
		if err == nil {
			if size > 0 {
				if st, serr := os.Stat(part); serr != nil || st.Size() != size {
					_ = os.Remove(part)
					return "", errors.New("下载文件大小不符，请重试")
				}
			}
			// Windows 上 rename 不会覆盖已有文件：上次下过就先删掉
			_ = os.Remove(dest)
			if rerr := os.Rename(part, dest); rerr != nil {
				return "", fmt.Errorf("保存更新文件失败: %w", rerr)
			}
			return dest, nil
		}
		_ = os.Remove(part)
		lastErr = err
		if !isTransient(err) {
			break
		}
	}
	if lastErr == nil {
		lastErr = errors.New("下载失败")
	}
	return "", lastErr
}

// downloadVia 在一条网络路径上把文件拉全：先按 segPlan 分段并发降档，
// 再退回单连接重试。segments 留下的补零文件不能当续传起点，失败时会删掉。
// hasOtherPath 为真时，连一个字节都没拿到的失败不再原地重试——换条路更划算。
func (a *App) downloadVia(px proxyFunc, rawURL, part string, total int64, hasOtherPath bool) error {
	if total >= segMinSize*2 {
		for _, want := range segPlan {
			err := a.downloadParallel(px, rawURL, part, total, want)
			if err == nil {
				return nil
			}
			_ = os.Remove(part)
			if errors.Is(err, errRangeUnsupported) {
				break // 服务器不支持 Range，直接走单连接
			}
			if !isTransient(err) {
				return err
			}
		}
	}

	var lastErr error
	for attempt := 1; attempt <= 4; attempt++ {
		// 前两次用默认（可能 HTTP/2），后两次强制 HTTP/1.1——有些代理会把 h2 大文件截断
		forceH1 := attempt >= 3
		err := a.downloadOnce(px, rawURL, part, total, forceH1)
		if err == nil {
			return nil
		}
		lastErr = err
		if !isTransient(err) {
			break
		}
		if hasOtherPath {
			if st, serr := os.Stat(part); serr != nil || st.Size() == 0 {
				break // 一个字节都没落盘：这条路多半根本连不上，让调用方换路
			}
		}
		time.Sleep(time.Duration(attempt) * time.Second)
	}
	return lastErr
}

// isTransient 判断是不是"网络抖动/被截断"这类值得重试的错误。
// 502/503/504/429 也算：代理扛不住并发时会回这些，降档或重试就能过。
func isTransient(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, k := range []string{"eof", "reset", "timeout", "deadline", "connection", "refused", "unreachable",
		"no route", "broken pipe", "incomplete", "不完整", "中断", "502", "503", "504", "429",
		"bad gateway", "too many", "handshake"} {
		if strings.Contains(msg, k) {
			return true
		}
	}
	return false
}

// 分段下载参数。实测同一条链路上并发越多越快（限速按连接算）：
// 4 段约 271 KB/s、5 段约 301 KB/s、8 段约 355 KB/s、12 段有过 840 KB/s。
// 但 12 段经常被代理挡掉（CONNECT 502 / 中途 EOF），所以最高只从 8 段起试。
const (
	segMinSize int64 = 1 << 20
	segBufSize       = 128 << 10
)

// segPlan 是并发档位：从高到低试。有些代理限制并发隧道数，
// 高并发失败就降档，最差退回单连接，不会因为贪快而彻底下不动。
var segPlan = []int{8, 4, 2}

var errRangeUnsupported = errors.New("服务器不支持分段下载")

// emitUpdateProgress 发下载进度；ctx 为空（例如单元测试里）就跳过。
func (a *App) emitUpdateProgress(done, total int64) {
	if a.ctx == nil {
		return
	}
	wailsRuntime.EventsEmit(a.ctx, "update:progress", UpdateProgress{Done: done, Total: total})
}

// downloadParallel 用 Range 把文件切成几段并发拉，各段直接 WriteAt 到同一个 part 文件。
// 任一段出错就取消其他段并返回错误；服务器忽略 Range（回 200）时返回 errRangeUnsupported，
// 由调用方退回单连接下载。
func (a *App) downloadParallel(px proxyFunc, rawURL, part string, total int64, maxParts int) error {
	if maxParts < 1 {
		maxParts = 1
	}
	parts := int(total / segMinSize)
	if parts < 2 {
		parts = 2
	}
	if parts > maxParts {
		parts = maxParts
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	f, err := os.OpenFile(part, os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("无法写入临时文件: %w", err)
	}
	defer f.Close()
	if err := f.Truncate(total); err != nil {
		return fmt.Errorf("无法写入临时文件: %w", err)
	}

	// 每段一个独立 Transport：共用 Transport 时 h2 会把各段复用到同一条 TCP 连接，
	// 而限速是按连接算的，复用等于没分段。各用一套连接池才能真正并行。
	var done atomic.Int64
	var mu sync.Mutex
	var failure error
	fail := func(err error) {
		mu.Lock()
		if failure == nil {
			failure = err
		}
		mu.Unlock()
		cancel()
	}

	// 进度节流上报：多段并发时不至于每读一块就发一次事件
	var tickWG sync.WaitGroup
	stop := make(chan struct{})
	tickWG.Add(1)
	go func() {
		defer tickWG.Done()
		t := time.NewTicker(120 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				a.emitUpdateProgress(done.Load(), total)
			}
		}
	}()

	chunk := (total + int64(parts) - 1) / int64(parts)
	var wg sync.WaitGroup
	for i := 0; i < parts; i++ {
		start := int64(i) * chunk
		if start >= total {
			break
		}
		end := start + chunk - 1
		if end >= total {
			end = total - 1
		}
		wg.Add(1)
		go func(start, end int64) {
			defer wg.Done()
			tr := updateTransport(px, false)
			defer tr.CloseIdleConnections()
			if err := a.fetchSegment(ctx, &http.Client{Transport: tr}, rawURL, f, start, end, &done); err != nil {
				fail(err)
			}
		}(start, end)
	}
	wg.Wait()
	close(stop)
	tickWG.Wait()

	if failure != nil {
		return failure
	}
	a.emitUpdateProgress(total, total)
	return nil
}

// fetchSegment 拉 [start,end] 这一段；中途断了就从断点续传，最多试 4 次。
// 一个字节都没拿到就失败时不重试：这通常是并发隧道被代理挡了，
// 重开同一条路只是白等，直接返回让调用方降档更快。
func (a *App) fetchSegment(ctx context.Context, client *http.Client, rawURL string, f *os.File, start, end int64, done *atomic.Int64) error {
	cur := start
	var lastErr error
	for try := 0; try < 4; try++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		before := cur
		err := func() error {
			req, rerr := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
			if rerr != nil {
				return rerr
			}
			req.Header.Set("User-Agent", "EmTerm/"+appVersion)
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", cur, end))

			resp, rerr := client.Do(req)
			if rerr != nil {
				return fmt.Errorf("下载失败（网络或代理问题）：%w", rerr)
			}
			defer resp.Body.Close()

			switch resp.StatusCode {
			case http.StatusPartialContent:
			case http.StatusOK:
				// 服务器无视 Range 直接回全量：分段没法用
				return errRangeUnsupported
			case http.StatusRequestedRangeNotSatisfiable:
				if cur > end {
					return nil
				}
				return fmt.Errorf("下载失败：HTTP %d", resp.StatusCode)
			default:
				return fmt.Errorf("下载失败：HTTP %d", resp.StatusCode)
			}

			buf := make([]byte, segBufSize)
			for cur <= end {
				want := end - cur + 1
				if int64(len(buf)) > want {
					buf = buf[:want]
				}
				n, rerr := resp.Body.Read(buf)
				if n > 0 {
					if _, werr := f.WriteAt(buf[:n], cur); werr != nil {
						return fmt.Errorf("写入失败: %w", werr)
					}
					cur += int64(n)
					done.Add(int64(n))
				}
				if rerr == io.EOF {
					break
				}
				if rerr != nil {
					return fmt.Errorf("下载中断: %w", rerr)
				}
			}
			if cur <= end {
				return fmt.Errorf("下载不完整：还差 %d 字节", end-cur+1)
			}
			return nil
		}()
		if err == nil {
			return nil
		}
		if errors.Is(err, errRangeUnsupported) {
			return err
		}
		lastErr = err
		if cur == before {
			return err
		}
		if !isTransient(err) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(try+1) * 500 * time.Millisecond):
		}
	}
	return lastErr
}

// downloadOnce 下一次（或续传一次）到 part 文件。
func (a *App) downloadOnce(px proxyFunc, url, part string, wantSize int64, forceH1 bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	// 代理选择等都在 updateTransport 里：环境变量 → Windows 系统代理 → 直连
	tr := updateTransport(px, forceH1)
	client := &http.Client{Transport: tr, Timeout: 10 * time.Minute}

	var have int64
	if st, err := os.Stat(part); err == nil {
		have = st.Size()
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "EmTerm/"+appVersion)
	if have > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", have))
	}

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("下载失败（网络或代理问题）：%w", err)
	}
	defer resp.Body.Close()

	appendMode := false
	switch resp.StatusCode {
	case http.StatusOK:
		have = 0
	case http.StatusPartialContent:
		appendMode = have > 0
	case http.StatusRequestedRangeNotSatisfiable:
		// 已经有完整文件了
		if wantSize > 0 && have >= wantSize {
			return nil
		}
		return fmt.Errorf("下载失败：HTTP %d", resp.StatusCode)
	default:
		return fmt.Errorf("下载失败：HTTP %d", resp.StatusCode)
	}

	total := resp.ContentLength + have
	if total <= 0 {
		total = wantSize
	}
	if wantSize > 0 {
		total = wantSize
	}

	flags := os.O_CREATE | os.O_WRONLY
	if appendMode {
		flags |= os.O_APPEND
	} else {
		flags |= os.O_TRUNC
		have = 0
	}
	f, err := os.OpenFile(part, flags, 0o644)
	if err != nil {
		return fmt.Errorf("无法写入临时文件: %w", err)
	}
	defer f.Close()

	done := have
	buf := make([]byte, 256*1024)
	lastEmit := time.Now()
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				return fmt.Errorf("写入失败: %w", werr)
			}
			done += int64(n)
			if time.Since(lastEmit) > 120*time.Millisecond {
				lastEmit = time.Now()
				a.emitUpdateProgress(done, total)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return fmt.Errorf("下载中断: %w", rerr)
		}
	}
	a.emitUpdateProgress(done, total)

	if wantSize > 0 && done < wantSize {
		return fmt.Errorf("下载不完整：收到 %d / %d 字节", done, wantSize)
	}
	return nil
}

// ApplyUpdate 用刚下载的 exe 替换当前程序并重启。
//
// Windows 上运行中的 exe 不能被覆盖，所以让「新下载的 exe」自己被唤起来收尾：
// 它等旧进程退出 → 把自己写到目标路径 → 启动目标程序。
// 之前用批处理做这件事，中文路径在 cmd 的 GBK 代码页下会被读成乱码，
// move 永远失败、程序关了也不回来，所以改成 exe 自己干。
func (a *App) ApplyUpdate(newPath string) error {
	if strings.TrimSpace(newPath) == "" {
		return errors.New("没有可用的更新文件，请重新下载")
	}
	st, err := os.Stat(newPath)
	if err != nil || st.IsDir() {
		return errors.New("更新文件不存在（可能已被清理），请重新下载")
	}
	if st.Size() < 1<<20 {
		return errors.New("更新文件不完整，请重新下载")
	}

	cur, err := os.Executable()
	if err != nil {
		return fmt.Errorf("找不到当前程序路径: %w", err)
	}
	if strings.EqualFold(filepath.Clean(cur), filepath.Clean(newPath)) {
		return errors.New("更新文件和当前程序是同一个文件")
	}

	// 直接从 %TEMP% 执行刚下好的 exe 很容易被安全软件拦掉（拦了就是「点了没反应」），
	// 先复制到程序同目录再启动；那边不可写（比如装在 Program Files）就退回原路径。
	staged := cur + ".new.exe"
	_ = os.Remove(staged)
	if cerr := copyFile(newPath, staged); cerr != nil {
		staged = newPath
	}

	cmd := exec.Command(staged, "--apply-update", cur, strconv.Itoa(os.Getpid()))
	cmd.Dir = filepath.Dir(cur)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x00000008} // DETACHED_PROCESS
	if err := cmd.Start(); err != nil {
		if staged != newPath {
			_ = os.Remove(staged)
		}
		return fmt.Errorf("无法启动更新程序（可能被安全软件拦截）: %w", err)
	}
	_ = cmd.Process.Release()
	// 已经交给收尾进程了，别让关闭流程再替换一次
	a.markPendingUpdate("")

	// 让窗口先消失，再退出，给新进程留出等我们的时间
	go func() {
		time.Sleep(400 * time.Millisecond)
		wailsRuntime.Quit(a.ctx)
	}()
	return nil
}

// runSelfUpdate 是更新收尾进程的入口（由 ApplyUpdate 以 --apply-update 唤起）。
// 它没有窗口，失败只能弹系统消息框——否则就是「点了没反应」。
func runSelfUpdate(target, pidStr string) {
	pid, _ := strconv.Atoi(strings.TrimSpace(pidStr))
	waitProcessExit(pid, 40*time.Second)

	if err := replaceSelf(target); err != nil {
		self, _ := os.Executable()
		nativeAlert("更新失败：" + err.Error() + "\n可以手动把下载好的程序复制过去覆盖：" + self)
		// 至少把旧版本拉起来，别让用户以为软件没了
		relaunch := exec.Command(target)
		relaunch.Dir = filepath.Dir(target)
		_ = relaunch.Start()
		return
	}

	relaunch := exec.Command(target)
	relaunch.Dir = filepath.Dir(target)
	if err := relaunch.Start(); err != nil {
		nativeAlert("新版本已经替换好了，但自动启动失败：" + err.Error() + "\n双击程序即可。")
	}
}

// replaceSelf 把自己（新下载的 exe）写到 target，覆盖旧程序。
// 旧进程可能还没完全放开文件句柄，所以失败要重试。
func replaceSelf(target string) error {
	self, err := os.Executable()
	if err != nil {
		return errors.New("找不到更新程序自己的路径")
	}
	data, err := os.ReadFile(self)
	if err != nil {
		return errors.New("读不到刚下载的程序文件（可能被安全软件拦了），请重新下载")
	}
	tmp := target + ".new"
	if werr := os.WriteFile(tmp, data, 0o755); werr != nil {
		return fmt.Errorf("写不进程序所在目录（%v）", werr)
	}
	var last error
	for i := 0; i < 80; i++ {
		if rerr := os.Rename(tmp, target); rerr == nil {
			return nil
		} else {
			last = rerr
		}
		time.Sleep(400 * time.Millisecond)
	}
	_ = os.Remove(tmp)
	if last == nil {
		last = errors.New("覆盖失败")
	}
	return fmt.Errorf("旧程序文件一直被占用（%v）", last)
}

var procMessageBoxW = wvUser32.NewProc("MessageBoxW")

// nativeAlert 弹一个系统消息框：更新收尾进程没有界面，出错只能这样告诉用户。
func nativeAlert(msg string) {
	const mbIconWarning = 0x30
	title, _ := syscall.UTF16PtrFromString("EmTerm 更新")
	text, _ := syscall.UTF16PtrFromString(msg)
	_, _, _ = procMessageBoxW.Call(0, uintptr(unsafe.Pointer(text)), uintptr(unsafe.Pointer(title)), mbIconWarning)
}

// waitProcessExit 等给定 pid 退出，最多等 timeout。
func waitProcessExit(pid int, timeout time.Duration) {
	if pid <= 0 {
		return
	}
	h, err := syscall.OpenProcess(syscall.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		time.Sleep(800 * time.Millisecond)
		return
	}
	defer syscall.CloseHandle(h)
	_, _ = syscall.WaitForSingleObject(h, uint32(timeout/time.Millisecond))
}

// cleanupUpdateLeftovers 启动时清掉上一次更新留下的临时文件。
func cleanupUpdateLeftovers() {
	cur, err := os.Executable()
	if err != nil {
		return
	}
	dir := filepath.Dir(cur)
	_ = os.Remove(cur + ".old")
	_ = os.Remove(cur + ".new")
	// 更新时复制到程序目录的新版：可能正被更新进程占着，删不掉就算了，下次再删
	_ = os.Remove(cur + ".new.exe")
	_ = os.Remove(filepath.Join(dir, "emterm-update.bat"))
	_ = os.RemoveAll(filepath.Join(os.TempDir(), "emterm-update"))
}

// copyFile 复制文件（保留可执行权限）。
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return err
	}
	return out.Close()
}
