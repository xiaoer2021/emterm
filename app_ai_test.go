package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"emterm/internal/store"
)

func aiTestStore(t *testing.T, endpoint string) *store.Store {
	t.Helper()
	t.Setenv("APPDATA", t.TempDir())
	st, err := store.Open()
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	s := st.Settings()
	s.AIEndpoint = endpoint
	s.AIModel = "test-model"
	s.AIKey = "secret"
	if err := st.SaveSettings(s); err != nil {
		t.Fatalf("save settings: %v", err)
	}
	return st
}

// aiFakeServer 起一个会按顺序返回固定内容的 chat completions 服务，并记录每次请求。
func aiFakeServer(t *testing.T, replies []string, seen *[]aiChatRequest, headers *[]http.Header) *httptest.Server {
	t.Helper()
	var n int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/v1/models") {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{
				map[string]string{"id": "test-model"},
				map[string]string{"id": "other-model"},
			}})
			return
		}
		if !strings.HasSuffix(r.URL.Path, "/v1/chat/completions") {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		var req aiChatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if seen != nil {
			*seen = append(*seen, req)
		}
		if headers != nil {
			*headers = append(*headers, r.Header.Clone())
		}
		content := "done"
		if n < len(replies) {
			content = replies[n]
		}
		n++
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{
			"message": map[string]string{"role": "assistant", "content": content},
		}}})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestAiChatWithOpenAICompatibleServer(t *testing.T) {
	var seen []aiChatRequest
	var headers []http.Header
	srv := aiFakeServer(t, []string{"```bash\ndf -h\n```"}, &seen, &headers)
	st := aiTestStore(t, srv.URL+"/v1")

	app := &App{store: st}
	reply, err := app.AiChat("term-1", "看下磁盘", "远程当前目录：/opt", "auto", nil)
	if err != nil {
		t.Fatalf("AiChat: %v", err)
	}
	if !strings.Contains(reply.Content, "df -h") {
		t.Fatalf("unexpected reply: %q", reply.Content)
	}
	if len(reply.Execs) != 0 {
		t.Fatalf("allowExec=false 不应执行任何命令: %+v", reply.Execs)
	}
	if len(seen) != 1 {
		t.Fatalf("expect 1 request, got %d", len(seen))
	}
	if got := headers[0].Get("Authorization"); got != "Bearer secret" {
		t.Fatalf("unexpected Authorization: %q", got)
	}
	if seen[0].Model != "test-model" {
		t.Fatalf("unexpected model: %q", seen[0].Model)
	}
	if len(seen[0].Messages) != 2 {
		t.Fatalf("unexpected messages: %+v", seen[0].Messages)
	}
	user := seen[0].Messages[1].Content
	if !strings.Contains(user, "远程当前目录：/opt") || !strings.Contains(user, "看下磁盘") {
		t.Fatalf("context/prompt missing: %q", user)
	}

	if _, err := app.AiTest(); err != nil {
		t.Fatalf("AiTest: %v", err)
	}
	models, err := app.AiModels(srv.URL+"/v1", "secret")
	if err != nil {
		t.Fatalf("AiModels: %v", err)
	}
	if len(models) != 2 || models[0] != "test-model" {
		t.Fatalf("unexpected models: %v", models)
	}
}

// 两轮：模型先请求执行只读命令，后端把真实输出喂回去，模型再给结论。
func TestAiChatExecutesReadOnlyAndFeedsBack(t *testing.T) {
	var seen []aiChatRequest
	srv := aiFakeServer(t, []string{
		"我先看一下证书。\n[[exec: openssl x509 -enddate -noout -in /etc/nginx/ssl/a.crt]]",
		"证书 2026-03-01 到期，还剩 76 天。",
	}, &seen, nil)
	st := aiTestStore(t, srv.URL+"/v1")

	var ran []string
	run := func(cmd string, d time.Duration) (string, error) {
		ran = append(ran, cmd)
		return "notAfter=Mar  1 00:00:00 2026 GMT\n", nil
	}
	app := &App{store: st}
	reply, err := app.aiChatRun("term-1", chatEndpoint(srv.URL+"/v1"), "test-model", "secret", run, "auto", "看下证书是否到期", "", nil)
	if err != nil {
		t.Fatalf("aiChatRun: %v", err)
	}

	if len(ran) != 1 || !strings.Contains(ran[0], "openssl x509") {
		t.Fatalf("命令没有被执行: %v", ran)
	}
	if len(reply.Execs) != 1 {
		t.Fatalf("unexpected execs: %+v", reply.Execs)
	}
	if e := reply.Execs[0]; e.Denied != "" || !strings.Contains(e.Output, "notAfter=") {
		t.Fatalf("unexpected exec record: %+v", e)
	}
	if !strings.Contains(reply.Content, "2026-03-01") && !strings.Contains(reply.Content, "76 天") {
		t.Fatalf("结论丢失: %q", reply.Content)
	}
	if strings.Contains(reply.Content, "[[exec:") {
		t.Fatalf("标记应被清掉: %q", reply.Content)
	}

	// 第二轮请求必须带上真实输出
	if len(seen) != 2 {
		t.Fatalf("expect 2 requests, got %d", len(seen))
	}
	var fed string
	for _, m := range seen[1].Messages {
		if strings.Contains(m.Content, "notAfter=") {
			fed = m.Content
		}
	}
	if fed == "" {
		t.Fatalf("真实输出没有回灌给模型: %+v", seen[1].Messages)
	}
	if !strings.Contains(fed, "openssl x509") {
		t.Fatalf("回灌内容缺少命令: %q", fed)
	}
	if !strings.Contains(seen[0].Messages[0].Content, "[[exec: 命令]]") {
		t.Fatalf("开启执行时应提示可用标记: %q", seen[0].Messages[0].Content)
	}
}

// 总轮数不设上限：模型连续请求超过原来的 8 轮操作也全部执行，不会被中途以「轮数已用尽」掐断。
func TestAiChatHasNoTotalRoundLimit(t *testing.T) {
	const rounds = 12
	replies := make([]string, 0, rounds+1)
	for i := 0; i < rounds; i++ {
		replies = append(replies, fmt.Sprintf("[[exec: echo step-%d]]", i))
	}
	replies = append(replies, "全部采集完成，结论如下。")
	var seen []aiChatRequest
	srv := aiFakeServer(t, replies, &seen, nil)
	st := aiTestStore(t, srv.URL+"/v1")

	var ran []string
	run := func(cmd string, d time.Duration) (string, error) {
		ran = append(ran, cmd)
		return "ok-" + cmd, nil
	}
	app := &App{store: st}
	reply, err := app.aiChatRun("term-1", chatEndpoint(srv.URL+"/v1"), "test-model", "secret", run, "auto", "做完整采集", "", nil)
	if err != nil {
		t.Fatalf("aiChatRun: %v", err)
	}
	if len(ran) != rounds {
		t.Fatalf("应执行全部 %d 轮操作，实际 %d: %v", rounds, len(ran), ran)
	}
	if len(reply.Execs) != rounds {
		t.Fatalf("execs = %+v", reply.Execs)
	}
	for _, e := range reply.Execs {
		if e.Denied != "" {
			t.Fatalf("不应有操作因轮数被拒绝: %+v", e)
		}
	}
	for i, cmd := range ran {
		want := fmt.Sprintf("echo step-%d", i)
		if cmd != want {
			t.Fatalf("第 %d 轮命令 = %q, want %q", i, cmd, want)
		}
	}
	if !strings.Contains(reply.Content, "全部采集完成") {
		t.Fatalf("最终结论丢失: %q", reply.Content)
	}
	if strings.Contains(reply.Content, "轮数") || strings.Contains(reply.Content, "已用尽") {
		t.Fatalf("不应再出现轮数限制文案: %q", reply.Content)
	}
	if len(seen) != rounds+1 {
		t.Fatalf("请求次数 = %d, want %d", len(seen), rounds+1)
	}
}

// 写操作必须经过授权：没有界面可确认时一律不执行。
func TestAiChatWriteNeedsApproval(t *testing.T) {
	srv := aiFakeServer(t, []string{
		"[[exec: systemctl restart nginx]]",
		"好的，请你手动执行 systemctl restart nginx。",
	}, nil, nil)
	st := aiTestStore(t, srv.URL+"/v1")

	var ran []string
	run := func(cmd string, d time.Duration) (string, error) {
		ran = append(ran, cmd)
		return "", nil
	}
	app := &App{store: st}
	reply, err := app.aiChatRun("term-1", chatEndpoint(srv.URL+"/v1"), "test-model", "secret", run, "auto", "重启 nginx", "", nil)
	if err != nil {
		t.Fatalf("aiChatRun: %v", err)
	}
	if len(ran) != 0 {
		t.Fatalf("写操作被真的执行了: %v", ran)
	}
	if len(reply.Execs) != 1 || reply.Execs[0].Denied == "" {
		t.Fatalf("写操作应记为拒绝: %+v", reply.Execs)
	}
}

// 用户在授权框里点了同意，写操作就真的执行，输出回灌给模型。
func TestAiChatApprovedWriteExecutes(t *testing.T) {
	var seen []aiChatRequest
	srv := aiFakeServer(t, []string{
		"[[exec: touch /opt/test.txt]]",
		"已经创建好 /opt/test.txt 了。",
	}, &seen, nil)
	st := aiTestStore(t, srv.URL+"/v1")

	var ran, asked []string
	run := func(cmd string, d time.Duration) (string, error) {
		ran = append(ran, cmd)
		return "", nil
	}
	aiAskExecHook = func(a *App, termID, title, summary string, cmds []string) (bool, string) {
		asked = append(asked, cmds...)
		return true, ""
	}
	defer func() { aiAskExecHook = nil }()

	app := &App{store: st}
	reply, err := app.aiChatRun("term-1", chatEndpoint(srv.URL+"/v1"), "test-model", "secret", run, "ask", "帮我建个测试文件", "", nil)
	if err != nil {
		t.Fatalf("aiChatRun: %v", err)
	}
	if len(asked) != 1 || asked[0] != "touch /opt/test.txt" {
		t.Fatalf("授权框里的命令不对: %v", asked)
	}
	if len(ran) != 1 || ran[0] != "touch /opt/test.txt" {
		t.Fatalf("授权后没有执行: %v", ran)
	}
	if len(reply.Execs) != 1 || reply.Execs[0].Denied != "" {
		t.Fatalf("应记一条执行成功: %+v", reply.Execs)
	}
	if len(seen) != 2 {
		t.Fatalf("expect 2 requests, got %d", len(seen))
	}
	// 第二轮请求里要带上「已执行」的结果，模型才能据此给结论
	var fed string
	for _, m := range seen[1].Messages {
		if strings.Contains(m.Content, "touch /opt/test.txt") {
			fed = m.Content
		}
	}
	if fed == "" || strings.Contains(fed, "[未执行]") {
		t.Fatalf("执行结果没有正确回灌: %q", fed)
	}
}

// 用户拒绝时写操作不执行，并告诉模型原因。
func TestAiChatDeniedWriteSkips(t *testing.T) {
	srv := aiFakeServer(t, []string{
		"[[exec: rm -f /opt/test.txt]]",
		"好，那先留着。",
	}, nil, nil)
	st := aiTestStore(t, srv.URL+"/v1")

	var ran []string
	run := func(cmd string, d time.Duration) (string, error) {
		ran = append(ran, cmd)
		return "", nil
	}
	aiAskExecHook = func(a *App, termID, title, summary string, cmds []string) (bool, string) {
		return false, "你拒绝了这条操作"
	}
	defer func() { aiAskExecHook = nil }()

	app := &App{store: st}
	reply, err := app.aiChatRun("term-1", chatEndpoint(srv.URL+"/v1"), "test-model", "secret", run, "auto", "删掉测试文件", "", nil)
	if err != nil {
		t.Fatalf("aiChatRun: %v", err)
	}
	if len(ran) != 0 {
		t.Fatalf("拒绝后仍然执行了: %v", ran)
	}
	if len(reply.Execs) != 1 || !strings.Contains(reply.Execs[0].Denied, "拒绝") {
		t.Fatalf("拒绝原因不对: %+v", reply.Execs)
	}
}

func TestAiConfirmResolvesPending(t *testing.T) {
	id, ch := aiConfirmNew()
	defer aiConfirmForget(id)
	if err := (&App{}).AiConfirm(id, true); err != nil {
		t.Fatalf("AiConfirm: %v", err)
	}
	select {
	case allow := <-ch:
		if !allow {
			t.Fatal("应收到允许")
		}
	case <-time.After(time.Second):
		t.Fatal("等待授权结果超时")
	}
	if err := (&App{}).AiConfirm(id, true); err == nil {
		t.Fatal("重复确认应当报错")
	}
}

func TestCheckReadOnly(t *testing.T) {
	allow := []string{
		"openssl x509 -enddate -noout -in /etc/nginx/ssl/a.crt",
		"systemctl status nginx",
		"systemctl is-active docker",
		"ss -ltnp",
		"df -h",
		"docker ps -a",
		"docker compose ps",
		"journalctl -u nginx -n 50",
		"nginx -t",
		"certbot certificates",
		"cat /etc/os-release",
		"ps aux | grep nginx",
		"ls -l /etc/nginx/conf.d && df -h",
		"ip addr show",
		"crontab -l",
	}
	for _, c := range allow {
		if reason := checkReadOnly(c); reason != "" {
			t.Errorf("应放行 %q，却被拒: %s", c, reason)
		}
	}

	deny := []string{
		"",
		"rm -rf /",
		"sudo cat /etc/passwd",
		"systemctl restart nginx",
		"systemctl stop docker",
		"echo x > /etc/y",
		"cat /etc/shadow",
		"cat ~/.ssh/id_rsa",
		"curl -X POST http://a/b",
		"curl -o /tmp/a http://a/b",
		"wget http://a/b",
		"find / -delete",
		"find / -exec rm {} ;",
		"docker rm -f web",
		"bash -c 'rm -rf /'",
		"cat a | sh",
		"ls & rm -rf /",
		"cat $(rm -rf /)",
		"cat `rm -rf /`",
		"rm -rf / # `x`",
		"journalctl --vacuum-time=1d",
		"openssl x509 -out /tmp/x.pem",
		"vim /etc/nginx/nginx.conf",
		"kill -9 1",
		"chmod 777 /",
		"apt install nginx",
		"cat /root/.env",
	}
	for _, c := range deny {
		if reason := checkReadOnly(c); reason == "" {
			t.Errorf("应拒绝 %q，却放行了", c)
		}
	}
}

func TestExecMarkerParsing(t *testing.T) {
	s := "先看下：\n[[exec: df -h]]\n再看\n[[exec: systemctl status nginx]]\n完成"
	cmds := parseExecMarkers(s)
	if len(cmds) != 2 || cmds[0] != "df -h" || cmds[1] != "systemctl status nginx" {
		t.Fatalf("unexpected cmds: %v", cmds)
	}
	if got := stripExecMarkers(s); strings.Contains(got, "[[exec:") {
		t.Fatalf("标记未清除: %q", got)
	}
	if got := parseExecMarkers("没有任何标记"); len(got) != 0 {
		t.Fatalf("unexpected cmds: %v", got)
	}
}

// 命令里带正则字符类（[0-9a-fA-F]）时，里面的单个 ] 不能把标记提前截断；
// 之前就是这里失配，导致 [[exec: …]] 原样显示在回复里。
func TestExecMarkerWithRegexBrackets(t *testing.T) {
	cmd := `journalctl -u sshd --since "2 days ago" --no-pager | grep "Failed password" | sed -E 's/.*from ([0-9a-fA-F.]+) port\1/\1/' | sort | uniq -c | sort -rn | head -15`
	s := "下面统计失败来源：\n\n[[exec: " + cmd + "]]\n"
	cmds := parseExecMarkers(s)
	if len(cmds) != 1 || cmds[0] != cmd {
		t.Fatalf("cmd 解析错误: %#v", cmds)
	}
	if got := stripExecMarkers(s); strings.Contains(got, "[[exec:") || strings.Contains(got, "journalctl") {
		t.Fatalf("标记未清除: %q", got)
	}
	// 写坏的标记（没有结尾 ]]）也别把命令留在正文里
	broken := "结论如下\n[[exec: rm -rf /tmp/x\n后面没有标记了"
	if got := stripExecMarkers(broken); strings.Contains(got, "[[exec:") || strings.Contains(got, "rm -rf") {
		t.Fatalf("坏标记未清除: %q", got)
	}
}

func TestTrimExecOutput(t *testing.T) {
	if got := trimExecOutput("a\r\nb\x00c"); got != "a\nbc" {
		t.Fatalf("unexpected trim: %q", got)
	}
	big := strings.Repeat("x", 20<<10)
	got := trimExecOutput(big)
	if len(got) >= len(big) {
		t.Fatalf("超长输出没有被截断: %d", len(got))
	}
	if !strings.Contains(got, "省略") {
		t.Fatalf("缺少省略提示: %q", got[:80])
	}
}

func TestChatEndpointNormalization(t *testing.T) {
	cases := map[string]string{
		"":                           "",
		"http://127.0.0.1:11434":     "http://127.0.0.1:11434/v1/chat/completions",
		"https://api.example.com/v1": "https://api.example.com/v1/chat/completions",
		"https://api.example.com/v1/chat/completions": "https://api.example.com/v1/chat/completions",
	}
	for in, want := range cases {
		if got := chatEndpoint(in); got != want {
			t.Errorf("chatEndpoint(%q) = %q, want %q", in, got, want)
		}
	}
	modelCases := map[string]string{
		"http://127.0.0.1:11434":                      "http://127.0.0.1:11434/v1/models",
		"https://api.example.com/v1":                  "https://api.example.com/v1/models",
		"https://api.example.com/v1/chat/completions": "https://api.example.com/v1/models",
	}
	for in, want := range modelCases {
		if got := modelsEndpoint(in); got != want {
			t.Errorf("modelsEndpoint(%q) = %q, want %q", in, got, want)
		}
	}
}

// 同一段会话里的追问要把之前的问答带给模型，否则「具体的日志呢」这种问题接不上
func TestAiChatSendsHistory(t *testing.T) {
	var seen []aiChatRequest
	srv := aiFakeServer(t, []string{"密码登录 4 次，全部来自 192.168.60.200。"}, &seen, nil)
	st := aiTestStore(t, srv.URL+"/v1")
	app := &App{store: st}
	history := []AIHistoryTurn{
		{Role: "user", Content: "分析最近2天ssh日志"},
		{Role: "assistant", Content: "失败登录 TOP 如下"},
	}
	if _, err := app.AiChat("term-1", "具体的登录和失败日志呢？", "", "auto", history); err != nil {
		t.Fatalf("AiChat: %v", err)
	}
	msgs := seen[0].Messages
	if len(msgs) != 4 {
		t.Fatalf("expect system + 2 history + user, got %d: %+v", len(msgs), msgs)
	}
	if msgs[1].Role != "user" || msgs[1].Content != "分析最近2天ssh日志" {
		t.Errorf("history[0] = %+v", msgs[1])
	}
	if msgs[2].Role != "assistant" || msgs[2].Content != "失败登录 TOP 如下" {
		t.Errorf("history[1] = %+v", msgs[2])
	}
	if !strings.Contains(msgs[3].Content, "具体的登录和失败日志呢？") {
		t.Errorf("user prompt missing: %q", msgs[3].Content)
	}
}

func TestNormalizePermission(t *testing.T) {
	cases := map[string]string{
		"ask":       permAsk,
		"每次询问":      permAsk,
		"auto":      permAuto,
		"":          permAuto,
		"编辑":        permAuto,
		"plan":      permPlan,
		"计划模式":      permPlan,
		"full":      permFull,
		"完全访问":      permFull,
		"something": permAuto,
	}
	for in, want := range cases {
		if got := normalizePermission(in); got != want {
			t.Errorf("normalizePermission(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestClassifyCommandTiers(t *testing.T) {
	read := []string{
		"df -h", "cat /etc/os-release", "systemctl status nginx",
		"journalctl -u nginx -n 50", "ls -l /etc/nginx && ps aux | grep nginx",
	}
	for _, c := range read {
		if cl := classifyCommand(c); cl.kind != "read" {
			t.Errorf("应归类为 read: %q -> %+v", c, cl)
		}
	}
	edit := []string{
		"touch /opt/test.txt", "mkdir -p /opt/app", "sed -i 's/a/b/' /etc/nginx/nginx.conf",
		"echo hello > /tmp/a.txt", "cp /tmp/a /tmp/b",
	}
	for _, c := range edit {
		if cl := classifyCommand(c); cl.kind != "edit" {
			t.Errorf("应归类为 edit: %q -> %+v", c, cl)
		}
	}
	risk := []string{
		"rm -f /opt/test.txt", "systemctl restart nginx", "apt install nginx",
		"cat /etc/shadow", "echo x > /etc/shadow", "bash -c 'rm -rf /'",
		"cat a | sh", "ls & rm -rf /", "curl -X POST http://a/b", "chmod 777 /",
	}
	for _, c := range risk {
		if cl := classifyCommand(c); cl.kind != "risk" {
			t.Errorf("应归类为 risk: %q -> %+v", c, cl)
		}
	}
}

// 风险命令表与伪风险重定向：可控命令和 2>&1 / 2>/dev/null 等不申请授权，
// 真正风险的操作仍然归为 risk，默认 auto 模式下会弹授权框。
func TestCommandRiskTablesAndPseudoRiskRedirects(t *testing.T) {
	read := []string{
		"java -version 2>&1",
		`java -version 2>&1; echo "---"; which java 2>&1`,
		"which java 2>&1",
		"systemctl status nginx 2>/dev/null",
		"nginx -t 2>&1",
		"cat /etc/os-release 2>/dev/null",
		"ls -l /etc/nginx >/dev/null 2>&1",
		"ls -l /etc/nginx 2>&1 | grep conf",
		"python3 --version",
		"python -V",
		"node -v",
		"bash --version",
		"mvn -version",
		"npm --version",
		"dpkg -l",
		"rpm -qa",
		"go version",
		"dotnet --info",
		"git status",
		"git log --oneline -5",
		"git config --get user.name",
		"git branch -a",
		"git remote -v",
		"kubectl get pods -A",
		"firewall-cmd --list-all",
		"iptables -nvL",
		"apt list --installed",
		"sort -u /etc/hosts",
		"uniq -c",
		"hostname",
		"hostname -f",
		"command -v sar >/dev/null && sar -q @image 2>&1",
		`echo "sysstat/sar 未安装"`,
		"sar -q",
		"sar -r 1 1",
		"docker stats --no-stream",
		"docker inspect $(docker ps -q) 2>/dev/null",
		"docker stats --no-stream $(docker ps -q)",
		"docker system df -v 2>&1 | head -60",
		"docker system info",
		"echo $(date)",
	}
	for _, c := range read {
		if cl := classifyCommand(c); cl.kind != "read" {
			t.Errorf("应归类为 read: %q -> %+v", c, cl)
		}
	}
	edit := []string{
		"echo hi > /tmp/a.txt 2>&1",
		"mkdir -p /opt/app 2>&1",
		"cp /tmp/a /tmp/b 2>/dev/null",
	}
	for _, c := range edit {
		if cl := classifyCommand(c); cl.kind != "edit" {
			t.Errorf("应归类为 edit: %q -> %+v", c, cl)
		}
	}
	risk := []string{
		"java -jar app.jar",
		"python3 -c 'print(1)'",
		"python -v",
		"node -e '1'",
		"rm -f /tmp/a 2>&1",
		"systemctl restart nginx 2>&1",
		"apt install nginx",
		"curl -X POST http://a/b",
		"cat /etc/shadow 2>/dev/null",
		"chmod 777 /",
		"docker rm -f web",
		"git push",
		"git commit -m x",
		"kubectl delete pod x",
		"firewall-cmd --reload",
		"iptables -F",
		"sort -o /etc/x /tmp/y",
		"uniq /tmp/a /etc/y",
		"hostname newname",
		"sudo --version",
		"sar -o /tmp/a 1 1",
		"command",
		"command -v sar && rm -rf /",
		"command sh -c id",
		"cat $(rm -rf /)",
		"cat `rm -rf /`",
		"docker inspect $(docker rm -f web)",
		"echo $(echo hi > /tmp/a)",
		"echo $(rm -rf /)",
		"echo `rm -rf /`",
		"docker system prune -f",
	}
	for _, c := range risk {
		if cl := classifyCommand(c); cl.kind != "risk" {
			t.Errorf("应归类为 risk: %q -> %+v", c, cl)
		}
	}
}

// 点「停止」时 AiStop 要立刻取消正在等待的模型请求，并返回已停止提示。
func TestAiStopCancelsInFlightChat(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-started:
		default:
			close(started)
		}
		<-release
	}))
	defer srv.Close()

	app := &App{}
	ctx, finish := app.beginAIRun("term-1")
	defer finish()

	type result struct {
		reply AIReply
		err   error
	}
	done := make(chan result, 1)
	go func() {
		reply, err := app.aiChatRunCtx(ctx, "term-1", chatEndpoint(srv.URL+"/v1"), "test-model", "secret",
			nil, "auto", "帮我看下磁盘", "", nil)
		done <- result{reply, err}
	}()

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("请求没有发到模型服务")
	}
	if err := app.AiStop("term-1"); err != nil {
		t.Fatalf("AiStop: %v", err)
	}
	select {
	case got := <-done:
		close(release)
		if got.err != nil {
			t.Fatalf("停止后不应报错: %v", got.err)
		}
		if !strings.Contains(got.reply.Content, "已停止当前处理") {
			t.Fatalf("unexpected reply: %+v", got.reply)
		}
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("AiStop 没有取消请求")
	}
}

// 写文件走 base64 直写，绝不把 EOF / heredoc 标记写进文件。
func TestWriteFileCommandUsesBase64(t *testing.T) {
	body := "server {\n  listen 80;\n}\n>>EOF\nEOF\n"
	cmd, err := writeFileCommand("/etc/nginx/conf.d/a.conf", body, false)
	if err != nil {
		t.Fatalf("writeFileCommand: %v", err)
	}
	if strings.Contains(cmd, "<<") || strings.Contains(cmd, "EOF") {
		t.Fatalf("不应再拼 heredoc: %s", cmd)
	}
	if !strings.HasPrefix(cmd, "printf '%s' '") || !strings.Contains(cmd, "' | base64 -d > '/etc/nginx/conf.d/a.conf'") {
		t.Fatalf("unexpected command: %s", cmd)
	}
	fields := strings.Split(cmd, "'")
	if len(fields) < 4 {
		t.Fatalf("unexpected command: %s", cmd)
	}
	dec, err := base64.StdEncoding.DecodeString(fields[3])
	if err != nil {
		t.Fatalf("base64: %v", err)
	}
	if string(dec) != body {
		t.Fatalf("decoded = %q, want %q", string(dec), body)
	}
	appCmd, err := writeFileCommand("/tmp/a", "x\n", true)
	if err != nil {
		t.Fatalf("append: %v", err)
	}
	if !strings.Contains(appCmd, ">> '/tmp/a'") {
		t.Fatalf("append 应使用 >>: %s", appCmd)
	}
	for _, bad := range []string{"", "a.conf", "/tmp/a\nb", "/tmp/it's"} {
		if _, err := writeFileCommand(bad, "x", false); err == nil {
			t.Errorf("应拒绝路径 %q", bad)
		}
	}
}

func TestHeredocWriteConvertedToBase64(t *testing.T) {
	cmd := "cat > /opt/a.conf <<'EOF'\nline1\nline2 >>EOF\nEOF"
	path, body, appendMode, ok := parseHeredocWrite(cmd)
	if !ok || path != "/opt/a.conf" || appendMode {
		t.Fatalf("parseHeredocWrite = %q %q %v %v", path, body, appendMode, ok)
	}
	if body != "line1\nline2 >>EOF\n" {
		t.Fatalf("body = %q", body)
	}
	p := prepareAIAction(aiAction{kind: "exec", cmd: cmd})
	if p.kind != "edit" || !p.isWrite || p.denied != "" {
		t.Fatalf("planned = %+v", p)
	}
	if strings.Contains(p.execCmd, "<<") || strings.Contains(p.execCmd, "EOF") {
		t.Fatalf("转换后不应包含 heredoc: %s", p.execCmd)
	}
	if p.label != "写入文件 /opt/a.conf" {
		t.Fatalf("label = %q", p.label)
	}
	if _, _, app, ok := parseHeredocWrite("cat >> /opt/a.conf <<EOF\nmore\nEOF"); !ok || !app {
		t.Fatalf("append heredoc 识别失败")
	}
	if _, _, _, ok := parseHeredocWrite("cat <<EOF > /opt/a.conf\nbody\nEOF"); !ok {
		t.Fatalf("cat <<EOF > file 识别失败")
	}
	if _, _, _, ok := parseHeredocWrite("tee -a /opt/a.conf <<EOF\nmore\nEOF"); !ok {
		t.Fatalf("tee heredoc 识别失败")
	}
}

func TestParseAIActionsWriteMarker(t *testing.T) {
	raw := "写入配置：\n[[write: /etc/nginx/conf.d/a.conf]]\n```nginx\nserver {\n  listen 80;\n}\n```\n完成"
	clean, actions := parseAIActions(raw)
	if strings.Contains(clean, "[[write:") || strings.Contains(clean, "```") {
		t.Fatalf("标记或代码块未清理: %q", clean)
	}
	if !strings.Contains(clean, "写入配置") || !strings.Contains(clean, "完成") {
		t.Fatalf("正文丢失: %q", clean)
	}
	if len(actions) != 1 || actions[0].kind != "write" || actions[0].path != "/etc/nginx/conf.d/a.conf" ||
		actions[0].body != "server {\n  listen 80;\n}" {
		t.Fatalf("actions = %+v", actions)
	}
	p := prepareAIAction(actions[0])
	if p.kind != "edit" || !p.isWrite || p.denied != "" {
		t.Fatalf("planned = %+v", p)
	}
	// 缺代码块的 write 标记应标记为 invalid
	_, bad := parseAIActions("[[write: /opt/a.txt]]\n没有代码块")
	if len(bad) != 1 || prepareAIAction(bad[0]).kind != "invalid" {
		t.Fatalf("bad actions = %+v", bad)
	}
}

func TestTodoMarkers(t *testing.T) {
	raw := "开始\n[[todo: done| 检查系统版本]]\n[[todo: doing| 安装 nginx]]\n[[todo: pending| 配置并启动]]"
	todos := parseTodoMarkers(raw)
	if len(todos) != 3 || todos[0].Status != "done" || todos[1].Status != "doing" || todos[2].Status != "pending" {
		t.Fatalf("todos = %+v", todos)
	}
	if todos[1].Text != "安装 nginx" {
		t.Fatalf("text = %q", todos[1].Text)
	}
	clean, _ := parseAIActions(raw)
	if strings.Contains(clean, "[[todo:") || strings.Contains(clean, "安装 nginx") {
		t.Fatalf("todo 标记应从正文清掉: %q", clean)
	}
	if sig := todoSignature(todos); sig == todoSignature(todos[:2]) {
		t.Fatal("signature 应随列表变化")
	}
}

func TestAiChatFullExecutesRiskWithoutAsk(t *testing.T) {
	srv := aiFakeServer(t, []string{
		"[[exec: rm -f /opt/test.txt]]",
		"已删除。\n[[todo: done| 删除测试文件]]",
	}, nil, nil)
	st := aiTestStore(t, srv.URL+"/v1")
	var ran []string
	run := func(cmd string, d time.Duration) (string, error) {
		ran = append(ran, cmd)
		return "", nil
	}
	aiAskExecHook = func(a *App, termID, title, summary string, cmds []string) (bool, string) {
		t.Fatalf("完全访问不应弹授权: %v", cmds)
		return true, ""
	}
	defer func() { aiAskExecHook = nil }()
	app := &App{store: st}
	reply, err := app.aiChatRun("term-1", chatEndpoint(srv.URL+"/v1"), "test-model", "secret", run, "full", "删掉测试文件", "", nil)
	if err != nil {
		t.Fatalf("aiChatRun: %v", err)
	}
	if len(ran) != 1 || ran[0] != "rm -f /opt/test.txt" {
		t.Fatalf("未直接执行: %v", ran)
	}
	if len(reply.Execs) != 1 || reply.Execs[0].Denied != "" || reply.Execs[0].Kind != "risk" {
		t.Fatalf("execs = %+v", reply.Execs)
	}
	if len(reply.Todos) != 1 || reply.Todos[0].Status != "done" {
		t.Fatalf("todos = %+v", reply.Todos)
	}
}

func TestAiChatAutoExecutesEditWithoutAsk(t *testing.T) {
	var seen []aiChatRequest
	srv := aiFakeServer(t, []string{
		"[[write: /opt/a.conf]]\n```\nhello\n```",
		"已写入 /opt/a.conf。",
	}, &seen, nil)
	st := aiTestStore(t, srv.URL+"/v1")
	var ran []string
	run := func(cmd string, d time.Duration) (string, error) {
		ran = append(ran, cmd)
		return "", nil
	}
	aiAskExecHook = func(a *App, termID, title, summary string, cmds []string) (bool, string) {
		t.Fatalf("自动接收编辑下编辑操作不应弹授权: %v", cmds)
		return true, ""
	}
	defer func() { aiAskExecHook = nil }()
	app := &App{store: st}
	reply, err := app.aiChatRun("term-1", chatEndpoint(srv.URL+"/v1"), "test-model", "secret", run, "auto", "写配置文件", "", nil)
	if err != nil {
		t.Fatalf("aiChatRun: %v", err)
	}
	if len(ran) != 1 || !strings.Contains(ran[0], "base64 -d > '/opt/a.conf'") {
		t.Fatalf("写入命令未执行: %v", ran)
	}
	if strings.Contains(ran[0], "EOF") || strings.Contains(ran[0], "<<") {
		t.Fatalf("不应使用 heredoc: %s", ran[0])
	}
	if len(reply.Execs) != 1 || reply.Execs[0].Kind != "write" || !strings.Contains(reply.Execs[0].Output, "已写入") {
		t.Fatalf("execs = %+v", reply.Execs)
	}
}

func TestAiChatPlanNeverExecutes(t *testing.T) {
	var seen []aiChatRequest
	srv := aiFakeServer(t, []string{
		"[[exec: rm -f /opt/test.txt]]",
		"计划：先确认文件用途，再删除。",
	}, &seen, nil)
	st := aiTestStore(t, srv.URL+"/v1")
	run := func(cmd string, d time.Duration) (string, error) {
		t.Fatalf("计划模式不应执行命令: %s", cmd)
		return "", nil
	}
	app := &App{store: st}
	reply, err := app.aiChatRun("term-1", chatEndpoint(srv.URL+"/v1"), "test-model", "secret", run, "plan", "删掉测试文件", "", nil)
	if err != nil {
		t.Fatalf("aiChatRun: %v", err)
	}
	if len(reply.Execs) != 1 || !strings.Contains(reply.Execs[0].Denied, "计划模式") {
		t.Fatalf("计划模式应记为未执行: %+v", reply.Execs)
	}
	if !strings.Contains(seen[0].Messages[0].Content, "计划模式") {
		t.Fatalf("系统提示未包含计划模式: %q", seen[0].Messages[0].Content)
	}
}

func TestAiChatAskAsksReadCommand(t *testing.T) {
	srv := aiFakeServer(t, []string{
		"[[exec: df -h]]",
		"磁盘使用正常。",
	}, nil, nil)
	st := aiTestStore(t, srv.URL+"/v1")
	var asked, ran []string
	run := func(cmd string, d time.Duration) (string, error) {
		ran = append(ran, cmd)
		return "ok", nil
	}
	aiAskExecHook = func(a *App, termID, title, summary string, cmds []string) (bool, string) {
		asked = append(asked, cmds...)
		return true, ""
	}
	defer func() { aiAskExecHook = nil }()
	app := &App{store: st}
	reply, err := app.aiChatRun("term-1", chatEndpoint(srv.URL+"/v1"), "test-model", "secret", run, "ask", "看下磁盘", "", nil)
	if err != nil {
		t.Fatalf("aiChatRun: %v", err)
	}
	if len(asked) != 1 || asked[0] != "df -h" {
		t.Fatalf("每次询问应把所有命令都拿来授权: %v", asked)
	}
	if len(ran) != 1 || reply.Execs[0].Kind != "read" {
		t.Fatalf("ran=%v execs=%+v", ran, reply.Execs)
	}
}

// AI 处理结束后，Todo 里不能残留「进行中」（否则前端一直转圈）。
func TestFinishAITodo(t *testing.T) {
	app := &App{}
	mk := func(statuses ...string) []AITodo {
		out := make([]AITodo, len(statuses))
		for i, s := range statuses {
			out[i] = AITodo{Status: s, Text: "步骤" + strconv.Itoa(i+1)}
		}
		return out
	}
	ok := AIExec{Cmd: "a", Kind: "read"}
	bad := AIExec{Cmd: "b", Err: "exit status 1"}

	// 没执行任何操作（等用户确认 / 被拒绝 / 被停止）：doing 回到 pending
	got := app.finishAITodo("t", mk("done", "doing", "doing", "pending"), []AIExec{{Cmd: "x", Denied: "用户拒绝"}})
	if got[1].Status != "pending" || got[2].Status != "pending" || got[0].Status != "done" {
		t.Fatalf("没执行操作时应回到 pending: %+v", got)
	}

	// 执行过且都成功：进行中的全部完成
	got = app.finishAITodo("t", mk("done", "doing", "doing", "pending"), []AIExec{ok, ok})
	if got[1].Status != "done" || got[2].Status != "done" || got[3].Status != "pending" {
		t.Fatalf("全部成功时应标 done: %+v", got)
	}

	// 最后一条操作失败：最后一个 doing 标 failed，它前面的标 done，后面的不动
	got = app.finishAITodo("t", mk("done", "doing", "doing", "pending"), []AIExec{ok, bad})
	if got[1].Status != "done" || got[2].Status != "failed" || got[3].Status != "pending" {
		t.Fatalf("最后一步失败时应标 failed: %+v", got)
	}

	// 模型自己标好的状态不动
	got = app.finishAITodo("t", mk("done", "failed", "pending"), []AIExec{ok})
	if got[1].Status != "failed" || got[2].Status != "pending" {
		t.Fatalf("模型已标定的状态不应被改: %+v", got)
	}

	// 没有 Todo 时原样返回
	if got := app.finishAITodo("t", nil, []AIExec{ok}); got != nil {
		t.Fatalf("空列表应原样返回: %+v", got)
	}
}

// 一次完整的 AI 处理：模型最后一轮不带 Todo 标记就结束，残留的 doing 必须被落实。
func TestAiChatSettlesTodoOnFinish(t *testing.T) {
	srv := aiFakeServer(t, []string{
		"先看一下。\n[[todo: done| 检查环境]]\n[[todo: doing| 安装 Docker]]\n[[todo: pending| 启动服务]]\n[[exec: cat /etc/os-release]]",
		"系统信息拿到了，接下来安装 Docker 需要你确认。", // 没带 Todo 标记就结束了
	}, nil, nil)
	st := aiTestStore(t, srv.URL+"/v1")
	run := func(cmd string, d time.Duration) (string, error) {
		return "PRETTY_NAME=\"Ubuntu 24.04.1 LTS\"", nil
	}
	app := &App{store: st}
	reply, err := app.aiChatRun("term-1", chatEndpoint(srv.URL+"/v1"), "test-model", "secret", run, "auto", "装 Docker", "", nil)
	if err != nil {
		t.Fatalf("aiChatRun: %v", err)
	}
	if len(reply.Todos) != 3 {
		t.Fatalf("todos = %+v", reply.Todos)
	}
	// 执行过的只读命令成功了：进行中的「安装 Docker」应标 done，没轮到的「启动服务」保持 pending
	if reply.Todos[0].Status != "done" || reply.Todos[1].Status != "done" || reply.Todos[2].Status != "pending" {
		t.Fatalf("处理结束后不应残留 doing: %+v", reply.Todos)
	}
}

// 模型只回计划/进度、没请求操作但 Todo 还没完成时，后端应自动催它继续，而不是停下来等用户。
func TestAiChatAutoContinuesInsteadOfWaiting(t *testing.T) {
	var seen []aiChatRequest
	srv := aiFakeServer(t, []string{
		"先看下镜像。\n[[todo: doing| 拉取镜像]]\n[[exec: docker images]]",
		"镜像未拉取完成，容器也未创建。先判断是网络慢还是被墙，再决定是否配置镜像加速。",
		"[[exec: curl -sI --max-time 5 https://registry-1.docker.io/v2/]]",
		"已完成：镜像拉取失败是网络问题。\n[[todo: done| 拉取镜像]]",
	}, &seen, nil)
	st := aiTestStore(t, srv.URL+"/v1")

	var ran []string
	run := func(cmd string, d time.Duration) (string, error) {
		ran = append(ran, cmd)
		return "ok", nil
	}
	app := &App{store: st}
	reply, err := app.aiChatRun("term-1", chatEndpoint(srv.URL+"/v1"), "test-model", "secret", run, "auto", "部署 nginx-proxy-manager", "", nil)
	if err != nil {
		t.Fatalf("aiChatRun: %v", err)
	}
	if len(seen) != 4 {
		t.Fatalf("期望自动继续一次，共 4 次请求，实际 %d 次", len(seen))
	}
	last := seen[2].Messages[len(seen[2].Messages)-1]
	if last.Role != "user" || !strings.Contains(last.Content, "还有未完成的步骤") {
		t.Fatalf("继续请求里没有自动继续提示: %+v", last)
	}
	if len(ran) != 2 || !strings.Contains(ran[1], "curl -sI") {
		t.Fatalf("自动继续后应执行后续命令: %v", ran)
	}
	if !strings.Contains(reply.Content, "已完成") || strings.Contains(reply.Content, "先判断是网络慢") {
		t.Fatalf("最终结论应来自继续后的回复: %q", reply.Content)
	}
	if len(reply.Todos) != 1 || reply.Todos[0].Status != "done" {
		t.Fatalf("todos = %+v", reply.Todos)
	}
}

// 模型是在向用户提问 / 要用户提供信息时，不能自动继续，应原样停下。
func TestAiChatStopsWhenModelAsksUser(t *testing.T) {
	var seen []aiChatRequest
	srv := aiFakeServer(t, []string{
		"先看配置。\n[[todo: doing| 配置镜像加速]]\n[[exec: cat /etc/docker/daemon.json]]",
		"请告诉我你的镜像加速地址？\n[[todo: doing| 配置镜像加速]]",
	}, &seen, nil)
	st := aiTestStore(t, srv.URL+"/v1")

	run := func(cmd string, d time.Duration) (string, error) { return "{}", nil }
	app := &App{store: st}
	reply, err := app.aiChatRun("term-1", chatEndpoint(srv.URL+"/v1"), "test-model", "secret", run, "auto", "配镜像加速", "", nil)
	if err != nil {
		t.Fatalf("aiChatRun: %v", err)
	}
	if len(seen) != 2 {
		t.Fatalf("向用户提问时不该自动继续，实际请求 %d 次", len(seen))
	}
	if !strings.Contains(reply.Content, "请告诉我你的镜像加速地址") {
		t.Fatalf("提问内容丢了: %q", reply.Content)
	}
}

// 模型一直停在计划上时，自动继续有次数上限，不会无限请求。
func TestAiChatAutoContinueIsBounded(t *testing.T) {
	var seen []aiChatRequest
	srv := aiFakeServer(t, []string{
		"[[todo: doing| 检查环境]]\n[[exec: cat /etc/os-release]]",
		"先继续检查一下。",
		"还是先继续检查一下。",
		"我先说明一下下一步。",
		"我再说明一下最后一步。",
		"再补充一下最后一步。",
		"最后确认一下下一步。",
	}, &seen, nil)
	st := aiTestStore(t, srv.URL+"/v1")

	run := func(cmd string, d time.Duration) (string, error) { return "Linux", nil }
	app := &App{store: st}
	reply, err := app.aiChatRun("term-1", chatEndpoint(srv.URL+"/v1"), "test-model", "secret", run, "auto", "检查环境", "", nil)
	if err != nil {
		t.Fatalf("aiChatRun: %v", err)
	}
	if len(seen) != 7 {
		t.Fatalf("继续次数应封顶，实际请求 %d 次", len(seen))
	}
	if !strings.Contains(reply.Content, "最后确认一下下一步") {
		t.Fatalf("达到上限后应返回最后一次回复: %q", reply.Content)
	}
}

// 模型请求操作时没带文字，后端不能把「（继续执行）」写回上下文；
// 模型照抄占位文字时也不能把它当最终回答返回，而应继续催它给出真实操作。
func TestAiChatContinuePlaceholderIsNotFedBack(t *testing.T) {
	var seen []aiChatRequest
	srv := aiFakeServer(t, []string{
		"[[todo: doing| 检查环境]]\n[[exec: cat /etc/os-release]]",
		"（继续执行）",
		"[[exec: uname -r]]",
		"已确认系统信息。\n[[todo: done| 检查环境]]",
	}, &seen, nil)
	st := aiTestStore(t, srv.URL+"/v1")

	var ran []string
	run := func(cmd string, d time.Duration) (string, error) {
		ran = append(ran, cmd)
		return "ok", nil
	}
	app := &App{store: st}
	reply, err := app.aiChatRun("term-1", chatEndpoint(srv.URL+"/v1"), "test-model", "secret", run, "auto", "检查环境", "", nil)
	if err != nil {
		t.Fatalf("aiChatRun: %v", err)
	}
	if len(ran) != 2 || !strings.Contains(ran[1], "uname -r") {
		t.Fatalf("自动继续后应执行后续命令: %v", ran)
	}
	if !strings.Contains(reply.Content, "已确认系统信息") || strings.Contains(reply.Content, "继续执行") {
		t.Fatalf("最终回答不应是占位文字: %q", reply.Content)
	}
	if len(seen) < 2 {
		t.Fatalf("请求次数不足: %d", len(seen))
	}
	for _, m := range seen[1].Messages {
		if m.Role == "assistant" && strings.Contains(m.Content, "继续执行") {
			t.Fatalf("不应把占位文字写回模型上下文: %+v", seen[1].Messages)
		}
	}
}

// 模型连续只回占位文字、不产出操作时，自动继续有上限，并且给用户明确原因而不是只显示「（继续执行）」。
func TestAiChatTrivialPlaceholderPausesWithReason(t *testing.T) {
	var seen []aiChatRequest
	srv := aiFakeServer(t, []string{
		"[[todo: pending| 检查环境]]\n[[exec: cat /etc/os-release]]",
		"（继续执行）",
		"（继续执行）",
		"（继续执行）",
		"（继续执行）",
		"（继续执行）",
		"（继续执行）",
	}, &seen, nil)
	st := aiTestStore(t, srv.URL+"/v1")

	run := func(cmd string, d time.Duration) (string, error) { return "Linux", nil }
	app := &App{store: st}
	reply, err := app.aiChatRun("term-1", chatEndpoint(srv.URL+"/v1"), "test-model", "secret", run, "auto", "检查环境", "", nil)
	if err != nil {
		t.Fatalf("aiChatRun: %v", err)
	}
	if len(seen) != 7 {
		t.Fatalf("自动继续应封顶，实际请求 %d 次", len(seen))
	}
	if strings.Contains(reply.Content, "继续执行") || !strings.Contains(reply.Content, "自动继续已暂停") {
		t.Fatalf("应给出明确的暂停原因: %q", reply.Content)
	}
	if len(reply.Todos) != 1 || reply.Todos[0].Status != "pending" {
		t.Fatalf("未完成的步骤应保持 pending: %+v", reply.Todos)
	}
}

func TestAiShouldAutoContinue(t *testing.T) {
	doing := []AITodo{{Status: "doing", Text: "装镜像"}}
	pending := []AITodo{{Status: "pending", Text: "拉镜像"}}
	done := []AITodo{{Status: "done", Text: "装镜像"}}
	cases := []struct {
		name    string
		content string
		todos   []AITodo
		canExec bool
		want    bool
	}{
		{"计划说明且任务未完成", "镜像未拉取完成，容器也未创建。先判断是网络慢还是被墙，再决定是否配置镜像加速。", doing, true, true},
		{"只有 pending 也算未完成", "接下来继续处理。", pending, true, true},
		{"向用户提问", "请告诉我你的加速地址？", doing, true, false},
		{"请用户确认", "接下来安装 Docker 需要你确认。", doing, true, false},
		{"被拒绝后给手动步骤", "好的，请你手动执行 systemctl restart nginx。", doing, true, false},
		{"已说明被拒绝", "这条操作被拒绝了，我先给手动步骤。", doing, true, false},
		{"全部完成", "全部完成，没有问题。", done, true, false},
		{"没有 Todo", "看完了，结果正常。", nil, true, false},
		{"不能执行时", "我先看下情况，接下来再处理。", doing, false, false},
	}
	for _, c := range cases {
		if got := aiShouldAutoContinue(c.content, c.todos, c.canExec); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

/* ---------------- 本机产出 [[save]] 与文件卡片 ---------------- */

func TestParseAIActionsSaveMarker(t *testing.T) {
	raw := "报告写好了：\n[[save: 巡检报告.md | 服务器巡检结果]]\n```markdown\n# 巡检\n正常\n```\n请查收。"
	clean, actions := parseAIActions(raw)
	if strings.Contains(clean, "[[save:") || strings.Contains(clean, "```") {
		t.Fatalf("标记或代码块未清理: %q", clean)
	}
	if !strings.Contains(clean, "报告写好了") || !strings.Contains(clean, "请查收") {
		t.Fatalf("正文丢失: %q", clean)
	}
	if len(actions) != 1 || actions[0].kind != "save" || actions[0].path != "巡检报告.md" ||
		actions[0].desc != "服务器巡检结果" || actions[0].body != "# 巡检\n正常" {
		t.Fatalf("actions = %+v", actions)
	}
	p := prepareAIAction(actions[0])
	if p.kind != "edit" || !p.isLocal || p.saveName != "巡检报告.md" || p.desc != "服务器巡检结果" || p.denied != "" {
		t.Fatalf("planned = %+v", p)
	}
	if p.label != "生成本机文件 巡检报告.md" {
		t.Fatalf("label = %q", p.label)
	}

	// 全角竖线分隔同样能拆出用途描述
	rawWrite := "[[write: /opt/a.conf | nginx 站点配置]]\n```\nserver {}\n```"
	_, ws := parseAIActions(rawWrite)
	if len(ws) != 1 || ws[0].kind != "write" || ws[0].path != "/opt/a.conf" || ws[0].desc != "nginx 站点配置" {
		t.Fatalf("write actions = %+v", ws)
	}
	wp := prepareAIAction(ws[0])
	if wp.kind != "edit" || !wp.isWrite || wp.desc != "nginx 站点配置" {
		t.Fatalf("write planned = %+v", wp)
	}

	// 缺代码块的 save 标记应标记为 invalid
	_, bad := parseAIActions("[[save: 报告.md | 报告]]\n没有代码块")
	if len(bad) != 1 || prepareAIAction(bad[0]).kind != "invalid" {
		t.Fatalf("bad actions = %+v", bad)
	}

	// 文件名带路径分隔符 / .. / 保留名 / 非法字符都不能保存
	for _, name := range []string{"../evil.txt", `a\b.txt`, "a/b.txt", "CON.txt", "a:b.txt", "a*b.txt", "", "只写..两个点"} {
		got := prepareAIAction(aiAction{kind: "save", path: name, body: "x"})
		if got.kind != "invalid" || got.denied == "" {
			t.Errorf("应拒绝本机文件名 %q: %+v", name, got)
		}
	}
}

func TestNormalizeLocalArtifactName(t *testing.T) {
	// 合法的纯文件名会去掉首尾空白、引号和尾随点/空格
	cases := map[string]string{
		"report.md":         "report.md",
		`  "报告 2026.csv"  `: "报告 2026.csv",
		"a.txt. ":           "a.txt",
		"中文名（终版）.xlsx":      "中文名（终版）.xlsx",
	}
	for in, want := range cases {
		got, err := normalizeLocalArtifactName(in)
		if err != nil || got != want {
			t.Errorf("normalizeLocalArtifactName(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "   ", ".", "..", "../a.txt", `dir\a.txt`, "a/b.txt", "a:b", "a*b", "a?b", "a\nb", "CON", "nul.txt", "COM1.log", strings.Repeat("长", 121)} {
		if got, err := normalizeLocalArtifactName(bad); err == nil {
			t.Errorf("应拒绝 %q，却得到 %q", bad, got)
		}
	}
}

func TestSaveLocalArtifactAndRename(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "EmTerm")
	aiLocalDirHook = func() (string, error) { return dir, nil }
	defer func() { aiLocalDirHook = nil }()
	fixed := time.Date(2026, 12, 23, 11, 59, 59, 0, time.Local)
	aiLocalNowHook = func() time.Time { return fixed }
	defer func() { aiLocalNowHook = nil }()

	art, err := saveLocalArtifact("report.md", "  月度报告  ", "hello 世界\n", "192.168.30.83")
	if err != nil {
		t.Fatalf("saveLocalArtifact: %v", err)
	}
	wantName := "report_192.168.30.83_20261223-115959.md"
	if art.Remote || art.Name != wantName || art.Path != filepath.Join(dir, wantName) || art.Desc != "月度报告" || art.Size != int64(len("hello 世界\n")) {
		t.Fatalf("artifact = %+v", art)
	}
	data, err := os.ReadFile(art.Path)
	if err != nil || string(data) != "hello 世界\n" {
		t.Fatalf("文件内容不对: %q err=%v", string(data), err)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".emterm-ai-") {
			t.Fatalf("不应残留临时文件: %s", e.Name())
		}
	}

	// 同一秒重名自动编号，不覆盖已有文件
	art2, err := saveLocalArtifact("report.md", "第二份", "second", "192.168.30.83")
	if err != nil {
		t.Fatalf("second save: %v", err)
	}
	want2 := "report_192.168.30.83_20261223-115959 (1).md"
	if art2.Name != want2 || art2.Path != filepath.Join(dir, want2) {
		t.Fatalf("重名应加序号: %+v", art2)
	}
	if art3, err := saveLocalArtifact("report.md", "", "third", "192.168.30.83"); err != nil || art3.Name != "report_192.168.30.83_20261223-115959 (2).md" {
		t.Fatalf("第三次保存 = %+v, err=%v", art3, err)
	}
	if data, _ := os.ReadFile(art.Path); string(data) != "hello 世界\n" {
		t.Fatalf("原文件被覆盖了: %q", string(data))
	}

	// 主机未知时省略主机段；IPv6 等带非法字符的主机要净化后放进文件名
	art4, err := saveLocalArtifact("报告.html", "", "<h1>hi</h1>", "")
	if err != nil {
		t.Fatalf("无主机保存: %v", err)
	}
	if art4.Name != "报告_20261223-115959.html" {
		t.Fatalf("无主机命名 = %q", art4.Name)
	}
	art5, err := saveLocalArtifact("报告.html", "", "<h1>hi</h1>", "fe80::1")
	if err != nil {
		t.Fatalf("IPv6 主机保存: %v", err)
	}
	if art5.Name != "报告_fe80-1_20261223-115959.html" {
		t.Fatalf("IPv6 主机命名 = %q", art5.Name)
	}
}

func TestAiTargetHostAndLocalName(t *testing.T) {
	if got := parseHostFromContext("会话名称：生产入口\n连接地址：root@192.168.30.83:22022\n远程当前目录：/root"); got != "192.168.30.83" {
		t.Fatalf("parseHostFromContext = %q", got)
	}
	if got := parseHostFromContext("连接地址: deploy@[2001:db8::1]:22"); got != "2001:db8::1" {
		t.Fatalf("IPv6 上下文解析 = %q", got)
	}
	if got := parseHostFromContext("连接地址：prod.example.com"); got != "prod.example.com" {
		t.Fatalf("无端口上下文解析 = %q", got)
	}
	if got := parseHostFromContext("远程当前目录：/root"); got != "" {
		t.Fatalf("无连接地址应为空: %q", got)
	}
	if got := sanitizeArtifactHost(" [fe80::1] "); got != "fe80-1" {
		t.Fatalf("sanitizeArtifactHost = %q", got)
	}

	fixed := time.Date(2026, 12, 23, 11, 59, 59, 0, time.Local)
	if got := buildLocalArtifactName("安全报告.html", "192.168.30.83", fixed); got != "安全报告_192.168.30.83_20261223-115959.html" {
		t.Fatalf("buildLocalArtifactName = %q", got)
	}
	// 标题里的版本号点号不是扩展名；重名编号要加在时间戳后而不是点号后
	if got := buildLocalArtifactName("安全报告 v1.2", "10.0.0.5", fixed); got != "安全报告 v1.2_10.0.0.5_20261223-115959" {
		t.Fatalf("带点号无扩展名标题 = %q", got)
	}
	dir := t.TempDir()
	base := "安全报告 v1.2_10.0.0.5_20261223-115959"
	if err := os.WriteFile(filepath.Join(dir, base), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := uniqueLocalArtifactPath(dir, base); got != filepath.Join(dir, base+" (1)") {
		t.Fatalf("带点号无扩展名重名编号 = %q", got)
	}

	// 当前终端关联的会话 Host 优先于上下文解析
	st := aiTestStore(t, "http://127.0.0.1:1/v1")
	v, err := st.Save(store.SessionInput{Name: "prod", Host: "10.0.0.5", Port: 22, User: "root"})
	if err != nil {
		t.Fatalf("save session: %v", err)
	}
	app := &App{store: st, terms: map[string]*termEntry{
		"term-1": {ID: "term-1", SessionID: v.ID},
	}}
	if got := app.aiTargetHost("term-1", "连接地址：root@192.168.30.83:22"); got != "10.0.0.5" {
		t.Fatalf("应优先使用会话 Host: %q", got)
	}
	if got := app.aiTargetHost("term-missing", "连接地址：root@192.168.30.83:22"); got != "192.168.30.83" {
		t.Fatalf("无会话记录时应从上下文解析: %q", got)
	}
}

// 本机文件卡片点「打开」：校验路径后交给系统默认程序，文件不存在或传了文件夹要明确报错。
func TestOpenAIArtifactLocal(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "巡检报告.md")
	if err := os.WriteFile(file, []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	var opened []string
	openLocalFileHook = func(p string) error {
		opened = append(opened, p)
		return nil
	}
	defer func() { openLocalFileHook = nil }()

	app := &App{}
	if err := app.OpenAIArtifact(file); err != nil {
		t.Fatalf("OpenAIArtifact: %v", err)
	}
	if len(opened) != 1 || opened[0] != file {
		t.Fatalf("应该用默认程序打开本机文件，opened=%v", opened)
	}
	if err := app.OpenAIArtifact("   "); err == nil {
		t.Fatal("空路径应该报错")
	}
	if err := app.OpenAIArtifact(filepath.Join(dir, "missing.md")); err == nil {
		t.Fatal("不存在的文件应该报错")
	}
	if err := app.OpenAIArtifact(dir); err == nil {
		t.Fatal("文件夹不能当文件打开")
	}
	openLocalFileHook = func(string) error { return fmt.Errorf("系统没有可用的默认程序来打开该文件") }
	if err := app.OpenAIArtifact(file); err == nil || !strings.Contains(err.Error(), "默认程序") {
		t.Fatalf("默认程序打开失败应返回原因: %v", err)
	}
}

// AI 用 [[save]] 保存本机文件：默认 auto 直接落到本机目录，并在回复里带文件卡片数据，不要求 SSH 连接。
func TestAiChatSaveLocalArtifact(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "EmTerm")
	aiLocalDirHook = func() (string, error) { return dir, nil }
	defer func() { aiLocalDirHook = nil }()
	aiLocalNowHook = func() time.Time { return time.Date(2026, 12, 23, 11, 59, 59, 0, time.Local) }
	defer func() { aiLocalNowHook = nil }()
	aiAskExecHook = func(a *App, termID, title, summary string, cmds []string) (bool, string) {
		t.Fatalf("自动接收编辑下本机保存不应弹授权: %v", cmds)
		return true, ""
	}
	defer func() { aiAskExecHook = nil }()

	var seen []aiChatRequest
	srv := aiFakeServer(t, []string{
		"帮你写个报告：\n[[save: 巡检报告.md | 服务器巡检结果]]\n```markdown\n# 巡检\n正常\n```",
		"已保存到文档\\EmTerm 的 巡检报告_192.168.30.83_20261223-115959.md，可在文件卡片打开。",
	}, &seen, nil)
	st := aiTestStore(t, srv.URL+"/v1")
	app := &App{store: st}
	reply, err := app.aiChatRun("term-1", chatEndpoint(srv.URL+"/v1"), "test-model", "secret", nil, "auto", "生成巡检报告", "连接地址：root@192.168.30.83:22\n远程当前目录：/root", nil)
	if err != nil {
		t.Fatalf("aiChatRun: %v", err)
	}
	if len(reply.Execs) != 1 || reply.Execs[0].Kind != "save" || reply.Execs[0].Err != "" || !strings.Contains(reply.Execs[0].Output, "已保存到本机") {
		t.Fatalf("execs = %+v", reply.Execs)
	}
	if len(reply.Artifacts) != 1 {
		t.Fatalf("artifacts = %+v", reply.Artifacts)
	}
	art := reply.Artifacts[0]
	wantName := "巡检报告_192.168.30.83_20261223-115959.md"
	if art.Remote || art.Name != wantName || art.Path != filepath.Join(dir, wantName) ||
		art.Desc != "服务器巡检结果" || art.Size != int64(len("# 巡检\n正常")) {
		t.Fatalf("artifact = %+v", art)
	}
	data, err := os.ReadFile(art.Path)
	if err != nil || string(data) != "# 巡检\n正常" {
		t.Fatalf("文件内容不对: %q err=%v", string(data), err)
	}
	if strings.Contains(reply.Content, "[[save:") {
		t.Fatalf("标记应被清掉: %q", reply.Content)
	}
	// 第二轮请求要把保存结果喂回模型
	var fed string
	for _, m := range seen[1].Messages {
		if strings.Contains(m.Content, "已保存到本机") {
			fed = m.Content
		}
	}
	if fed == "" {
		t.Fatalf("保存结果没有回灌给模型: %+v", seen[1].Messages)
	}
}

// 每次询问档位：本机保存也要先弹授权框；拒绝就不落盘、不产生文件卡片。
func TestAiChatSaveLocalNeedsApprovalInAskMode(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "EmTerm")
	aiLocalDirHook = func() (string, error) { return dir, nil }
	defer func() { aiLocalDirHook = nil }()
	aiLocalNowHook = func() time.Time { return time.Date(2026, 12, 23, 11, 59, 59, 0, time.Local) }
	defer func() { aiLocalNowHook = nil }()

	var asked []string
	aiAskExecHook = func(a *App, termID, title, summary string, cmds []string) (bool, string) {
		asked = append(asked, cmds...)
		return false, "你拒绝了这条操作"
	}
	defer func() { aiAskExecHook = nil }()

	srv := aiFakeServer(t, []string{
		"[[save: secret.txt | 测试文件]]\n```\nsecret\n```",
		"好的，不保存了。",
	}, nil, nil)
	st := aiTestStore(t, srv.URL+"/v1")
	app := &App{store: st}
	reply, err := app.aiChatRun("term-1", chatEndpoint(srv.URL+"/v1"), "test-model", "secret", nil, "ask", "写个文件", "", nil)
	if err != nil {
		t.Fatalf("aiChatRun: %v", err)
	}
	if len(asked) != 1 || asked[0] != "生成本机文件 secret.txt" {
		t.Fatalf("授权框里的事项不对: %v", asked)
	}
	if len(reply.Artifacts) != 0 {
		t.Fatalf("被拒绝后不应有文件: %+v", reply.Artifacts)
	}
	if len(reply.Execs) != 1 || !strings.Contains(reply.Execs[0].Denied, "拒绝") {
		t.Fatalf("execs = %+v", reply.Execs)
	}
	if entries, err := os.ReadDir(dir); err == nil {
		for _, e := range entries {
			t.Fatalf("被拒绝后文件仍然落盘了: %s", e.Name())
		}
	}
}

// 每次询问档位下允许后，本机文件会保存并进入文件卡片。
func TestAiChatSaveLocalAllowedInAskMode(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "EmTerm")
	aiLocalDirHook = func() (string, error) { return dir, nil }
	defer func() { aiLocalDirHook = nil }()
	aiLocalNowHook = func() time.Time { return time.Date(2026, 12, 23, 11, 59, 59, 0, time.Local) }
	defer func() { aiLocalNowHook = nil }()
	aiAskExecHook = func(a *App, termID, title, summary string, cmds []string) (bool, string) {
		return true, ""
	}
	defer func() { aiAskExecHook = nil }()

	srv := aiFakeServer(t, []string{
		"[[save: ok.txt | 允许后保存]]\n```\nok\n```",
		"已保存。",
	}, nil, nil)
	st := aiTestStore(t, srv.URL+"/v1")
	app := &App{store: st}
	reply, err := app.aiChatRun("term-1", chatEndpoint(srv.URL+"/v1"), "test-model", "secret", nil, "ask", "写个文件", "", nil)
	if err != nil {
		t.Fatalf("aiChatRun: %v", err)
	}
	wantName := "ok_20261223-115959.txt"
	if len(reply.Artifacts) != 1 || reply.Artifacts[0].Name != wantName || reply.Artifacts[0].Desc != "允许后保存" {
		t.Fatalf("artifacts = %+v", reply.Artifacts)
	}
	if data, err := os.ReadFile(filepath.Join(dir, wantName)); err != nil || string(data) != "ok" {
		t.Fatalf("文件未保存: %q err=%v", string(data), err)
	}
}

func TestAiChatRemoteWriteArtifact(t *testing.T) {
	srv := aiFakeServer(t, []string{
		"[[write: /opt/a.conf | nginx 站点配置]]\n```\nserver {\n  listen 80;\n}\n```",
		"已写入 /opt/a.conf。",
	}, nil, nil)
	st := aiTestStore(t, srv.URL+"/v1")
	var ran []string
	run := func(cmd string, d time.Duration) (string, error) {
		ran = append(ran, cmd)
		return "", nil
	}
	app := &App{store: st}
	reply, err := app.aiChatRun("term-1", chatEndpoint(srv.URL+"/v1"), "test-model", "secret", run, "auto", "写配置", "", nil)
	if err != nil {
		t.Fatalf("aiChatRun: %v", err)
	}
	if len(ran) != 1 {
		t.Fatalf("写入命令未执行: %v", ran)
	}
	if len(reply.Artifacts) != 1 {
		t.Fatalf("artifacts = %+v", reply.Artifacts)
	}
	art := reply.Artifacts[0]
	if !art.Remote || art.Name != "a.conf" || art.Path != "/opt/a.conf" || art.Desc != "nginx 站点配置" || art.Size != int64(len("server {\n  listen 80;\n}")) {
		t.Fatalf("artifact = %+v", art)
	}
}

func TestAiSystemPromptFileMode(t *testing.T) {
	auto := aiSystemPrompt("auto", true)
	if strings.Contains(auto, "当前文件生成位置设置") {
		t.Fatalf("auto 模式不应带固定位置提示: %q", auto)
	}
	if !strings.Contains(auto, "[[save: 文件名 | 用途描述]]") || !strings.Contains(auto, "文档\\EmTerm") {
		t.Fatalf("auto 模式应说明本机保存与 [[write]] 的分工: %q", auto)
	}

	local := aiSystemPrompt("auto", true, "local")
	if !strings.Contains(local, "当前文件生成位置设置：总是本机") {
		t.Fatalf("local 模式提示缺失: %q", local)
	}
	remote := aiSystemPrompt("auto", true, "remote")
	if !strings.Contains(remote, "当前文件生成位置设置：总是服务器") {
		t.Fatalf("remote 模式提示缺失: %q", remote)
	}

	noConnAuto := aiSystemPrompt("auto", false, "auto")
	if !strings.Contains(noConnAuto, "[[save: 文件名 | 用途描述]]") {
		t.Fatalf("无连接且非 remote 时应允许 [[save]]: %q", noConnAuto)
	}
	noConnRemote := aiSystemPrompt("auto", false, "remote")
	if strings.Contains(noConnRemote, "可以直接用 [[save:") {
		t.Fatalf("remote 模式下无连接不应提示 [[save]]: %q", noConnRemote)
	}
	plan := aiSystemPrompt("plan", true, "local")
	if !strings.Contains(plan, "计划模式") || !strings.Contains(plan, "不要输出 [[exec: ...]]、[[write: ...]] 或 [[save: ...]]") {
		t.Fatalf("计划模式提示不对: %q", plan)
	}
}

func TestRemoteArtifactName(t *testing.T) {
	cases := map[string]string{
		"/etc/nginx/conf.d/a.conf": "a.conf",
		"~/report.md":              "report.md",
		"/tmp/":                    "tmp",
		"":                         "文件",
		"/":                        "文件",
	}
	for in, want := range cases {
		if got := remoteArtifactName(in); got != want {
			t.Errorf("remoteArtifactName(%q) = %q, want %q", in, got, want)
		}
	}
}
