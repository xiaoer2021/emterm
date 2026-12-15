package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
	reply, err := app.AiChat("term-1", "看下磁盘", "远程当前目录：/opt", false, nil)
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
	reply, err := app.aiChatRun("term-1", chatEndpoint(srv.URL+"/v1"), "test-model", "secret", run, "看下证书是否到期", "", nil)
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
	reply, err := app.aiChatRun("term-1", chatEndpoint(srv.URL+"/v1"), "test-model", "secret", run, "重启 nginx", "", nil)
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
	reply, err := app.aiChatRun("term-1", chatEndpoint(srv.URL+"/v1"), "test-model", "secret", run, "帮我建个测试文件", "", nil)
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
	reply, err := app.aiChatRun("term-1", chatEndpoint(srv.URL+"/v1"), "test-model", "secret", run, "删掉测试文件", "", nil)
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
	if _, err := app.AiChat("term-1", "具体的登录和失败日志呢？", "", false, history); err != nil {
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
