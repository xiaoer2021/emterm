package main

import (
	"encoding/base64"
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
