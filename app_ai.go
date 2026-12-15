package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"emterm/internal/sshx"
)

// AI 助手只依赖 OpenAI 兼容的 /v1/chat/completions，方便接官方接口、本地
// Ollama / vLLM 或任意中转。配置放在 DPAPI 加密的 config.bin 里（见 store.Settings）。
//
// 除了给命令，AI 还可以请求执行「只读命令」来看真实状态（证书到期、端口是否在听、
// 磁盘占用……），后端在对应 SSH 会话里跑完把输出喂回去，再由它给结论。
// 修改/删除/重启/安装这类写操作永远不会自动执行，只列给用户手动确认。

type aiMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type aiChatRequest struct {
	Model       string      `json:"model"`
	Messages    []aiMessage `json:"messages"`
	Temperature float64     `json:"temperature"`
	Stream      bool        `json:"stream"`
}

type aiChatResponse struct {
	Choices []struct {
		Message aiMessage `json:"message"`
		Text    string    `json:"text"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// AIHistoryTurn 是同一段会话里之前的一问一答，让 AI 能接住上下文（「具体日志呢」这类追问）。
type AIHistoryTurn struct {
	Role    string `json:"role"` // user / assistant
	Content string `json:"content"`
}

// AIExec 是 AI 请求执行过的一条命令及其结果。
type AIExec struct {
	Cmd    string `json:"cmd"`
	Output string `json:"output"`
	Err    string `json:"err"`
	// Denied 非空表示没有执行：要么是写操作，要么命令不在只读白名单里。
	Denied string `json:"denied"`
}

// AIReply 是最终回答 + 它实际执行过的命令，前端用来展示「它到底看了什么」。
type AIReply struct {
	Content string   `json:"content"`
	Execs   []AIExec `json:"execs"`
}

const execMarkerHint = `[[exec: 命令]]`

// aiSystemPrompt 根据是否允许只读执行，拼出不同的规则。
func aiSystemPrompt(allowExec bool) string {
	base := `你是 EmTerm 的 Linux 运维助手，正在帮用户通过 SSH 终端排查和处理问题。
规则：
1. 用中文回答，默认按 Markdown 格式输出。
2. 所有 shell 命令、配置片段、脚本和代码都必须放进带语言标记的三反引号代码块（例如 ` + "```bash" + `），不要只在正文里写命令。
3. 给出命令时顺带说明它做什么、有什么风险；删除文件、覆盖配置、重启服务等操作要先提醒影响。
4. 优先根据下面提供的终端上下文判断发行版、登录用户、当前目录和已有报错；信息不足时给通用做法并说明假设。
5. 不要编造命令输出，不要输出 API Key、密码等敏感信息。`
	if !allowExec {
		return base + `
6. 你无法执行命令。不要假设任何命令的输出，也不要声称自己检查过；结论不确定时要说明「需要执行 xxx 才能确认」。`
	}
	return base + `
6. 需要看服务器真实状态，或者需要直接动手改（新建/写入文件、改配置、安装软件、启停服务、删除文件……）时，
   不要只把命令丢给用户，而是单独写一行标记请求执行：
   ` + execMarkerHint + `
   一次最多两条。查看类命令（cat/ls/df/ss/systemctl status/journalctl/openssl x509/docker ps 等）会直接执行；
   写操作会弹授权框让用户确认，用户同意后自动执行，拒绝就不执行——所以直接请求即可，不用写「请你手动执行」。
7. 拿到输出后给出明确结论或确认结果，例如「已写入 /opt/test.txt，内容 ABC」；失败就说明真实报错。
   如果命令被用户拒绝或超时未执行，再给手动步骤。`
}

// chatEndpoint 容错处理各种写法：完整 chat/completions 地址、/v1 结尾或裸域名。
func chatEndpoint(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.HasSuffix(s, "/chat/completions") {
		return s
	}
	if strings.HasSuffix(s, "/v1") {
		return s + "/chat/completions"
	}
	return strings.TrimRight(s, "/") + "/v1/chat/completions"
}

// modelsEndpoint 从 chat 地址推出 OpenAI 兼容的 /v1/models 地址。
func modelsEndpoint(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.HasSuffix(s, "/chat/completions") {
		s = strings.TrimSuffix(s, "/chat/completions")
		return strings.TrimRight(s, "/") + "/models"
	}
	if strings.HasSuffix(s, "/v1") {
		return s + "/models"
	}
	return strings.TrimRight(s, "/") + "/v1/models"
}

type aiModelsResponse struct {
	Data []struct {
		ID string `json:"id"`
	} `json:"data"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// AiModels 拉取接口提供的模型列表，供配置弹窗「自动识别」使用。
func (a *App) AiModels(endpointRaw, key string) ([]string, error) {
	endpoint := modelsEndpoint(endpointRaw)
	if endpoint == "" {
		return nil, fmt.Errorf("请先填写模型地址")
	}
	req, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("模型列表地址不正确：%w", err)
	}
	if key = strings.TrimSpace(key); key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	client := &http.Client{Timeout: 20 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("读取模型列表失败：%w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, fmt.Errorf("读取模型列表失败：%w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var e aiModelsResponse
		if json.Unmarshal(body, &e) == nil && e.Error != nil && e.Error.Message != "" {
			return nil, fmt.Errorf("模型列表接口返回 %d：%s", resp.StatusCode, e.Error.Message)
		}
		return nil, fmt.Errorf("模型列表接口返回 %d", resp.StatusCode)
	}
	var out aiModelsResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("解析模型列表失败：%w", err)
	}
	if len(out.Data) == 0 {
		return nil, fmt.Errorf("接口没有返回任何模型")
	}
	models := make([]string, 0, len(out.Data))
	for _, m := range out.Data {
		if id := strings.TrimSpace(m.ID); id != "" {
			models = append(models, id)
		}
	}
	if len(models) == 0 {
		return nil, fmt.Errorf("接口没有返回任何模型")
	}
	return models, nil
}

func (a *App) aiSettings() (endpoint, model, key string, err error) {
	if a.store == nil {
		return "", "", "", fmt.Errorf("配置未加载，无法使用 AI 助手")
	}
	s := a.store.Settings()
	endpoint = chatEndpoint(s.AIEndpoint)
	if endpoint == "" {
		return "", "", "", fmt.Errorf("请先打开 AI 面板的「模型配置」，填写模型地址")
	}
	model = strings.TrimSpace(s.AIModel)
	if model == "" {
		model = "gpt-4o-mini"
	}
	return endpoint, model, strings.TrimSpace(s.AIKey), nil
}

// aiComplete 发一次 chat completions，返回模型原文。
func aiComplete(endpoint, model, key string, msgs []aiMessage, timeout time.Duration) (string, error) {
	payload, err := json.Marshal(aiChatRequest{
		Model:       model,
		Messages:    msgs,
		Temperature: 0.3,
		Stream:      false,
	})
	if err != nil {
		return "", fmt.Errorf("构造 AI 请求失败：%w", err)
	}

	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return "", fmt.Errorf("模型地址不正确：%w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}

	client := &http.Client{Timeout: timeout}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("请求 AI 服务失败：%w（请检查地址、网络与代理）", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return "", fmt.Errorf("读取 AI 响应失败：%w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var e aiChatResponse
		if json.Unmarshal(body, &e) == nil && e.Error != nil && e.Error.Message != "" {
			return "", fmt.Errorf("AI 服务返回 %d：%s", resp.StatusCode, e.Error.Message)
		}
		msg := strings.TrimSpace(string(body))
		if len(msg) > 300 {
			msg = msg[:300] + "…"
		}
		return "", fmt.Errorf("AI 服务返回 %d：%s", resp.StatusCode, msg)
	}

	var out aiChatResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return "", fmt.Errorf("解析 AI 响应失败：%w", err)
	}
	if out.Error != nil && out.Error.Message != "" {
		return "", fmt.Errorf("AI 服务报错：%s", out.Error.Message)
	}
	if len(out.Choices) == 0 {
		return "", fmt.Errorf("AI 服务没有返回任何结果")
	}
	content := strings.TrimSpace(out.Choices[0].Message.Content)
	if content == "" {
		content = strings.TrimSpace(out.Choices[0].Text)
	}
	if content == "" {
		return "", fmt.Errorf("模型返回了空内容")
	}
	return content, nil
}

// aiExecFunc 执行一条只读命令，返回合并输出。抽成函数便于测试替换成假执行器。
type aiExecFunc func(cmd string, timeout time.Duration) (string, error)

// AiChat 和模型对话；allowExec 为真时，模型可以用 [[exec: 命令]] 请求执行只读命令，
// 后端在 termID 对应的 SSH 会话里跑，把真实输出喂回去，最多 4 轮。
// history 是同一段会话里之前的问答（最近的若干轮），让追问能接上上文。
func (a *App) AiChat(termID, prompt, context string, allowExec bool, history []AIHistoryTurn) (AIReply, error) {
	endpoint, model, key, err := a.aiSettings()
	if err != nil {
		return AIReply{}, err
	}

	var run aiExecFunc
	if allowExec {
		// 拿不到连接就直接按「不能执行」处理，别把整次问答判死
		if client, _ := a.aiClient(termID); client != nil {
			run = client.ExecTimeout
		}
	}
	return a.aiChatRun(termID, endpoint, model, key, run, prompt, context, history)
}

// aiChatRun 是 AiChat 的主体：run 为 nil 表示本次不允许执行任何命令。
func (a *App) aiChatRun(termID, endpoint, model, key string, run aiExecFunc, prompt, context string, history []AIHistoryTurn) (AIReply, error) {
	allowExec := run != nil
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return AIReply{}, fmt.Errorf("请先输入要让 AI 处理的事项")
	}

	userText := "用户事项：\n" + prompt
	if strings.TrimSpace(context) != "" {
		userText = "终端上下文：\n" + strings.TrimSpace(context) + "\n\n" + userText
	} else {
		userText = "（没有拿到终端上下文）\n\n" + userText
	}

	msgs := []aiMessage{{Role: "system", Content: aiSystemPrompt(allowExec)}}
	// 同一段会话的最近几轮，太长就裁掉最旧的、单条太长也截断，别把请求撑爆
	const maxHistoryTurns, maxHistoryChars = 12, 6000
	if len(history) > maxHistoryTurns {
		history = history[len(history)-maxHistoryTurns:]
	}
	for _, h := range history {
		content := strings.TrimSpace(h.Content)
		if content == "" {
			continue
		}
		role := "user"
		if strings.EqualFold(strings.TrimSpace(h.Role), "assistant") {
			role = "assistant"
		}
		if r := []rune(content); len(r) > maxHistoryChars {
			content = string(r[:maxHistoryChars]) + "…"
		}
		msgs = append(msgs, aiMessage{Role: role, Content: content})
	}
	msgs = append(msgs, aiMessage{Role: "user", Content: userText})
	var execs []AIExec
	const maxRounds = 4

	for round := 0; round < maxRounds; round++ {
		reply, err := aiComplete(endpoint, model, key, msgs, 120*time.Second)
		if err != nil {
			return AIReply{}, err
		}
		cmds := parseExecMarkers(reply)
		if len(cmds) == 0 {
			return AIReply{Content: stripExecMarkers(reply), Execs: execs}, nil
		}
		if len(cmds) > 2 {
			cmds = cmds[:2]
		}

		// 最后一轮不再允许执行，逼它给结论
		last := round == maxRounds-1
		msgs = append(msgs, aiMessage{Role: "assistant", Content: stripExecMarkers(reply)})
		if last {
			msgs = append(msgs, aiMessage{Role: "user",
				Content: "检查次数已用完。不要再请求执行命令，直接根据上面的真实输出给出明确结论；" +
					"确实还缺信息就说明需要用户手动执行什么。"})
			continue
		}

		// 写操作（删除/新建/改配置/装包/启停服务）先弹授权框，用户同意才执行
		var writes []string
		for _, cmd := range cmds {
			if checkReadOnly(cmd) != "" {
				writes = append(writes, cmd)
			}
		}
		allowWrite, denyReason := false, ""
		switch {
		case len(writes) == 0:
			// 全是只读命令，直接跑
		case run == nil:
			denyReason = "未开启「允许 AI 执行命令」"
		default:
			allowWrite, denyReason = a.askAIExec(termID, aiTitle(prompt), stripExecMarkers(reply), writes)
		}

		var results []string
		for _, cmd := range cmds {
			if run == nil {
				execs = append(execs, AIExec{Cmd: cmd, Denied: "未开启「允许 AI 执行命令」"})
				results = append(results, fmt.Sprintf("$ %s\n[未执行] 未开启命令执行", cmd))
				continue
			}
			if checkReadOnly(cmd) != "" && !allowWrite {
				reason := denyReason
				if reason == "" {
					reason = "你拒绝了这条操作"
				}
				execs = append(execs, AIExec{Cmd: cmd, Denied: reason})
				results = append(results, fmt.Sprintf("$ %s\n[未执行] %s", cmd, reason))
				continue
			}
			a.emitAIExec(cmd)
			out, xerr := run(cmd, 25*time.Second)
			out = trimExecOutput(out)
			e := AIExec{Cmd: cmd, Output: out}
			if xerr != nil {
				e.Err = xerr.Error()
			}
			execs = append(execs, e)
			results = append(results, fmt.Sprintf("$ %s\n%s%s", cmd, out, errNote(xerr)))
		}

		msgs = append(msgs, aiMessage{Role: "user",
			Content: "这些命令的执行结果如下（没执行的原因也写在里面）：\n\n" +
				strings.Join(results, "\n\n") +
				"\n\n请根据真实结果给出结论；还缺信息时最多再请求 2 条命令，写操作会再由用户确认。"})
	}

	// 理论上到不了这里（最后一轮一定会返回），兜底再要一次结论
	msgs = append(msgs, aiMessage{Role: "user", Content: "不要再请求执行命令，直接给出结论。"})
	reply, err := aiComplete(endpoint, model, key, msgs, 120*time.Second)
	if err != nil {
		return AIReply{}, err
	}
	return AIReply{Content: stripExecMarkers(reply), Execs: execs}, nil
}

// AiTest 用一句最短的问答验证地址、模型和 Key 是否填对。
func (a *App) AiTest() (string, error) {
	endpoint, model, key, err := a.aiSettings()
	if err != nil {
		return "", err
	}
	reply, err := aiComplete(endpoint, model, key, []aiMessage{
		{Role: "user", Content: "只回复 OK 两个字母，不要其他内容。"},
	}, 60*time.Second)
	if err != nil {
		return "", err
	}
	return "连接成功，模型回复：" + reply, nil
}

/* ---------------- 只读命令执行 ---------------- */

// execPattern 提取模型请求执行的命令：[[exec: 命令]]
// 命令里经常自带正则字符类（如 sed 's/.*from ([0-9a-fA-F.]+)/…'），
// 里面会有单个 ]；所以不能用 [^\]] 排除右括号，只能非贪婪地找结尾的 ]]。
var execPattern = regexp.MustCompile(`(?s)\[\[exec:\s*(.+?)\]\]`)

func parseExecMarkers(s string) []string {
	var out []string
	for _, m := range execPattern.FindAllStringSubmatch(s, -1) {
		if cmd := strings.TrimSpace(m[1]); cmd != "" {
			out = append(out, cmd)
		}
	}
	return out
}

func stripExecMarkers(s string) string {
	s = execPattern.ReplaceAllString(s, "")
	// 模型偶尔把标记写坏（少了结尾的 ]]）：含标记的行只保留标记前的正文，别把命令糊进回复
	lines := strings.Split(s, "\n")
	kept := make([]string, 0, len(lines))
	for _, ln := range lines {
		if i := strings.Index(ln, "[[exec:"); i >= 0 {
			ln = strings.TrimRight(ln[:i], " \t")
			if strings.TrimSpace(ln) == "" {
				continue
			}
		}
		kept = append(kept, ln)
	}
	s = strings.Join(kept, "\n")
	// 标记单独占一行时会留下空行，压一下
	for strings.Contains(s, "\n\n\n") {
		s = strings.ReplaceAll(s, "\n\n\n", "\n\n")
	}
	return strings.TrimSpace(s)
}

// errNote 把执行错误整理成给模型看的一行，成功时为空。
func errNote(err error) string {
	if err == nil {
		return ""
	}
	msg := strings.TrimSpace(err.Error())
	if msg == "" {
		return ""
	}
	return "\n[命令返回非零或执行出错] " + msg
}

// trimExecOutput 限制单条输出体积：头部 6KB + 尾部 2KB，中间省略。
func trimExecOutput(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\x00", "")
	const head, tail = 6 << 10, 2 << 10
	if len(s) <= head+tail {
		return s
	}
	omitted := len(s) - head - tail
	return s[:head] + fmt.Sprintf("\n…（省略 %d 字节）…\n", omitted) + s[len(s)-tail:]
}

// 只读命令白名单。写操作一律拒绝——AI 可以看，不许动。
var readOnlyHeads = map[string]bool{
	"cat": true, "head": true, "tail": true, "less": true, "more": true, "ls": true,
	"stat": true, "file": true, "du": true, "df": true, "free": true, "uptime": true,
	"uname": true, "hostname": true, "hostnamectl": true, "id": true, "whoami": true,
	"who": true, "w": true, "last": true, "lastb": true, "date": true, "cal": true,
	"ps": true, "ss": true, "netstat": true, "nproc": true, "lscpu": true, "lspci": true,
	"lsusb": true, "lsblk": true, "blkid": true, "mount": true, "lsmod": true, "dmesg": true,
	"grep": true, "egrep": true, "wc": true, "sort": true, "uniq": true, "cut": true,
	"paste": true, "column": true, "rev": true, "tr": true, "basename": true, "dirname": true,
	"realpath": true, "readlink": true, "md5sum": true, "sha256sum": true, "base64": true,
	"getent": true, "dig": true, "nslookup": true, "ping": true, "traceroute": true,
	"systemd-analyze": true, "crontab": true, "lsattr": true, "getfacl": true,
}

// 敏感文件不允许读：私钥、密码文件、本程序的加密配置。
var sensitiveParts = []string{
	"shadow", "id_rsa", "id_ed25519", "id_ecdsa", ".ssh/", ".pem", ".key", ".pfx",
	"netrc", "pgpass", "kubeconfig", "credentials", "config.bin", ".env",
}

func inList(v string, list ...string) bool {
	for _, x := range list {
		if v == x {
			return true
		}
	}
	return false
}

// checkReadOnly 判定一条命令是否纯只读；返回空串表示允许执行，否则是拒绝原因。
func checkReadOnly(cmd string) string {
	c := strings.TrimSpace(cmd)
	if c == "" {
		return "空命令"
	}
	if len(c) > 400 {
		return "命令太长"
	}
	// 先把 && / || / | 都当成命令分隔符，再看还有没有别的危险符号
	norm := strings.ReplaceAll(c, "&&", ";")
	norm = strings.ReplaceAll(norm, "||", ";")
	norm = strings.ReplaceAll(norm, "|", ";")
	norm = strings.ReplaceAll(norm, "\n", ";")
	for _, bad := range []string{">", "<", "`", "$", "&", "\\"} {
		if strings.Contains(norm, bad) {
			return "只能执行纯查询命令（不允许重定向、命令替换、后台执行）"
		}
	}
	for _, seg := range strings.Split(norm, ";") {
		if reason := readOnlySegment(seg); reason != "" {
			return reason
		}
	}
	return ""
}

// readOnlySegment 判定分隔符之间的一段。
func readOnlySegment(seg string) string {
	toks := strings.Fields(seg)
	if len(toks) == 0 {
		return ""
	}
	head, args := toks[0], toks[1:]

	// sudo 会提权，一律拒绝；写操作类命令也靠白名单兜住
	if inList(head, "sudo", "su", "doas", "pkexec", "sh", "bash", "zsh", "dash",
		"env", "printenv", "xargs", "eval", "exec", "nohup", "watch") {
		return "只能执行查看类命令"
	}

	switch head {
	case "systemctl":
		if len(args) == 0 {
			return "systemctl 需要子命令"
		}
		if !inList(args[0], "status", "is-active", "is-enabled", "is-failed", "show",
			"list-units", "list-unit-files", "list-timers", "list-sockets", "cat", "help") {
			return "systemctl 只允许查看状态（重启/停止/启用等请手动执行）"
		}
	case "journalctl":
		for _, a := range args {
			if strings.HasPrefix(a, "--vacuum") || strings.HasPrefix(a, "--rotate") ||
				strings.HasPrefix(a, "--flush") || strings.HasPrefix(a, "--sync") {
				return "journalctl 只允许查看日志"
			}
		}
	case "docker", "podman":
		if len(args) == 0 {
			return head + " 需要子命令"
		}
		sub := args[0]
		if inList(sub, "container", "image", "volume", "network", "compose") {
			if len(args) < 2 {
				return head + " 需要子命令"
			}
			sub = args[1]
		}
		if !inList(sub, "ps", "ls", "list", "images", "logs", "inspect", "version",
			"info", "top", "port", "df", "du", "events", "diff", "history") {
			return head + " 只允许查看"
		}
	case "nginx":
		if len(args) == 0 {
			return "nginx 只允许 -t/-T/-v"
		}
		for _, a := range args {
			if !inList(a, "-t", "-T", "-v", "-V") {
				return "nginx 只允许 -t/-T/-v/-V 检查配置"
			}
		}
	case "openssl":
		if len(args) == 0 || !inList(args[0], "x509", "version", "s_client", "ciphers", "verify", "list") {
			return "openssl 只允许查看证书/版本"
		}
		for _, a := range args {
			if inList(a, "-out", "-keyout", "-signkey", "-CAcreateserial", "-extfile") {
				return "openssl 不允许写文件"
			}
		}
	case "curl":
		for _, a := range args {
			if inList(a, "-X", "--request", "-d", "--data", "--data-raw", "--data-binary",
				"-o", "--output", "-T", "--upload-file", "-F", "--form", "-c", "--cookie-jar",
				"-K", "--config", "--write-out") {
				return "curl 只允许查看响应（不允许发数据/写文件）"
			}
		}
	case "wget":
		return "wget 会写文件，不允许执行"
	case "find":
		for _, a := range args {
			if inList(a, "-delete", "-exec", "-execdir", "-ok", "-okdir", "-fprint", "-fprintf", "-fls") {
				return "find 只允许查找，不允许 -delete/-exec"
			}
		}
	case "certbot":
		if len(args) == 0 || !inList(args[0], "certificates") {
			return "certbot 只允许查看 certificates"
		}
	case "ip":
		if len(args) == 0 || !inList(args[0], "addr", "address", "a", "route", "r", "neigh",
			"link", "l", "-s", "maddr", "mroute", "tunnel", "rule") {
			return "ip 只允许查看地址/路由"
		}
	case "timedatectl":
		if len(args) > 0 && !inList(args[0], "status", "show", "list-timezones") {
			return "timedatectl 只允许查看时间状态"
		}
	case "crontab":
		if len(args) == 0 || !inList(args[0], "-l") {
			return "crontab 只允许 -l"
		}
	case "getfacl":
		for _, a := range args {
			if inList(a, "-m", "--modify", "-x", "--remove") {
				return "getfacl 只允许查看"
			}
		}
	default:
		if !readOnlyHeads[head] {
			return "「" + head + "」不在只读白名单里，请让用户手动执行"
		}
	}

	for _, tok := range toks {
		low := strings.ToLower(tok)
		for _, bad := range sensitiveParts {
			if strings.Contains(low, bad) {
				return "不允许读取敏感文件（" + bad + "）"
			}
		}
	}
	return ""
}

// aiClient 返回某个终端对应的 SSH 客户端；没有活动连接时返回错误。
func (a *App) aiClient(termID string) (*sshx.Client, error) {
	a.mu.Lock()
	e := a.terms[strings.TrimSpace(termID)]
	a.mu.Unlock()
	if e == nil || e.Client == nil {
		return nil, fmt.Errorf("当前终端没有活动连接，无法执行命令")
	}
	return e.Client, nil
}

// emitAIExec 让前端知道 AI 正在执行哪条命令（ai:exec 事件）。
func (a *App) emitAIExec(cmd string) {
	if a.ctx == nil {
		return
	}
	runtime.EventsEmit(a.ctx, "ai:exec", cmd)
}

/* ---------------- 写操作授权 ---------------- */

// aiConfirmRequest 是发给前端的授权请求：AI 想执行写操作时，前端弹框让用户点头。
type aiConfirmRequest struct {
	ID      string   `json:"id"`
	TermID  string   `json:"termId"`
	Title   string   `json:"title"`
	Summary string   `json:"summary"`
	Cmds    []string `json:"cmds"`
}

var (
	aiConfirmMu      sync.Mutex
	aiConfirmSeq     int
	aiConfirmWaiters = map[string]chan bool{}
)

const aiConfirmTimeout = 3 * time.Minute

func aiConfirmNew() (string, chan bool) {
	aiConfirmMu.Lock()
	defer aiConfirmMu.Unlock()
	aiConfirmSeq++
	id := fmt.Sprintf("ai-confirm-%d-%d", time.Now().UnixNano(), aiConfirmSeq)
	ch := make(chan bool, 1)
	aiConfirmWaiters[id] = ch
	return id, ch
}

func aiConfirmForget(id string) {
	aiConfirmMu.Lock()
	delete(aiConfirmWaiters, id)
	aiConfirmMu.Unlock()
}

// AiConfirm 前端在授权框里点了「允许运行 / 取消」后回调这里。
func (a *App) AiConfirm(id string, allow bool) error {
	aiConfirmMu.Lock()
	ch := aiConfirmWaiters[id]
	delete(aiConfirmWaiters, id)
	aiConfirmMu.Unlock()
	if ch == nil {
		return fmt.Errorf("这条授权请求已经失效")
	}
	ch <- allow
	return nil
}

// aiAskExecHook 只给测试用：替换掉「弹框等用户点同意」这一步。
var aiAskExecHook func(a *App, termID, title, summary string, cmds []string) (bool, string)

// askAIExec 弹前端授权框并等用户决定；没有界面、超时都按拒绝处理。
func (a *App) askAIExec(termID, title, summary string, cmds []string) (bool, string) {
	if aiAskExecHook != nil {
		return aiAskExecHook(a, termID, title, summary, cmds)
	}
	if a.ctx == nil {
		return false, "没有可用的界面来确认这条写操作"
	}
	id, ch := aiConfirmNew()
	defer aiConfirmForget(id)
	runtime.EventsEmit(a.ctx, "ai:confirm", aiConfirmRequest{
		ID:      id,
		TermID:  termID,
		Title:   title,
		Summary: summary,
		Cmds:    cmds,
	})
	select {
	case allow := <-ch:
		if allow {
			return true, ""
		}
		return false, "你拒绝了这条操作"
	case <-time.After(aiConfirmTimeout):
		return false, "等你确认超时了，命令没有执行"
	}
}

// aiTitle 取用户事项的第一行当授权框标题。
func aiTitle(prompt string) string {
	line := strings.TrimSpace(strings.SplitN(prompt, "\n", 2)[0])
	r := []rune(line)
	if len(r) > 40 {
		return string(r[:40]) + "…"
	}
	return line
}
