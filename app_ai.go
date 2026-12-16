package main

import (
	"bytes"
	"encoding/base64"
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
// 除了给命令，AI 还可以用 [[exec: 命令]] 请求执行命令、用 [[write: 路径]] 写文件，
// 并用 [[todo: 状态| 步骤]] 把任务拆成 Todo。后端按四档权限决定直接执行还是先弹授权框：
// ask 每次询问 / auto 自动接收编辑（默认）/ plan 计划模式 / full 完全访问。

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

// AITodo 是 AI 归纳出来的一条任务步骤。
type AITodo struct {
	Status string `json:"status"` // pending / doing / done / failed
	Text   string `json:"text"`
}

// AITodoEvent 通过 ai:todo 事件推给前端，实时更新右侧 Todo 面板。
type AITodoEvent struct {
	TermID string   `json:"termId"`
	Todos  []AITodo `json:"todos"`
}

// AIExec 是 AI 请求执行/写入过的一条操作及其结果。
type AIExec struct {
	Cmd    string `json:"cmd"`
	Output string `json:"output"`
	Err    string `json:"err"`
	// Denied 非空表示没有执行（被拒绝、计划模式、没有连接、超出轮数等）。
	Denied string `json:"denied"`
	// Kind 是操作类型：read / edit / risk / write。
	Kind string `json:"kind,omitempty"`
}

// AIReply 是最终回答 + 实际执行过的操作 + 归纳的 Todo。
type AIReply struct {
	Content string   `json:"content"`
	Execs   []AIExec `json:"execs"`
	Todos   []AITodo `json:"todos"`
}

const execMarkerHint = `[[exec: 命令]]`

const (
	permAsk  = "ask"
	permAuto = "auto"
	permPlan = "plan"
	permFull = "full"
)

// normalizePermission 把前端/测试传来的权限字符串统一成四档之一，默认自动接收编辑。
func normalizePermission(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case permAsk, "每次询问", "询问", "confirm":
		return permAsk
	case permPlan, "计划", "计划模式":
		return permPlan
	case permFull, "完全访问", "完全", "all", "yolo":
		return permFull
	case permAuto, "自动", "自动接收编辑", "编辑":
		return permAuto
	default:
		return permAuto
	}
}

// aiSystemPrompt 根据权限模式和能否执行，拼出不同的规则。
func aiSystemPrompt(permission string, canExec bool) string {
	perm := normalizePermission(permission)
	base := `你是 EmTerm 的 Linux 运维助手，正在帮用户通过 SSH 终端排查和处理问题。
规则：
1. 用中文回答，默认按 Markdown 格式输出。
2. 需要让用户手动执行的命令、配置片段、脚本和代码要放进带语言标记的三反引号代码块（例如 ` + "```bash" + `）；已经用 [[exec: 命令]] 或 [[write: 路径]] 请求后端执行的内容，不要再重复写成代码块，以免用户重复点击运行。
3. 给出命令时顺带说明它做什么、有什么风险；删除文件、覆盖配置、重启服务等操作要先提醒影响。
4. 优先根据下面提供的终端上下文判断发行版、登录用户、当前目录和已有报错；信息不足时给通用做法并说明假设。
5. 不要编造命令输出，不要输出 API Key、密码等敏感信息。
6. 每次回答都要归纳 Todo：用单独一行一个标记列出当前任务的全部步骤（最多 8 条）：
   [[todo: pending| 步骤内容]]
   状态只能是 pending / doing / done / failed。状态变化时重新输出更新后的完整列表；正文里不要再重复 Todo 列表。
7. 需要写入或覆盖远程文件时，绝对不要使用 heredoc、cat <<EOF、echo/printf > 文件 等方式，必须单独写一行：
   [[write: /绝对路径]]
   紧跟着一个代码块，代码块里只放文件正文（不要放 EOF 之类的标记）。后端会直接把正文写入文件。
8. 只有真正拿到命令输出或写入结果后才能说成功；没执行就明确说明没有执行，绝不谎称成功，也不要说「请手动检查文件是否存在」这种含糊的话。`
	if perm == permPlan {
		return base + `
当前模式：计划模式。只输出方案和 Todo（全部为 pending），不要输出 [[exec: ...]] 或 [[write: ...]]，不要假设任何执行结果，也不要在设备上执行或修改任何东西。`
	}
	if !canExec {
		return base + `
当前没有可用的 SSH 连接，无法执行操作。不要输出 [[exec: ...]] 或 [[write: ...]]；只给出需要用户手动执行的步骤和 Todo。`
	}
	execHint := `9. 需要查看服务器真实状态或直接动手操作时，单独写一行标记请求执行（一次最多 4 个操作）：
   ` + execMarkerHint + `
   拿到真实输出后再下结论，失败就说明真实报错。`
	switch perm {
	case permAsk:
		return base + execHint + `
当前模式：每次询问。任何 [[exec: ...]] 和 [[write: ...]] 都会弹授权框，用户点允许后才执行；直接请求即可，不用写「请你手动执行」。`
	case permFull:
		return base + execHint + `
当前模式：完全访问。查看、编辑、删除、安装软件、启停服务都会直接执行，不需要等待授权；但仍要先判断影响，执行后如实汇报。`
	default:
		return base + execHint + `
当前模式：自动接收编辑。查看类命令和编辑类操作（新建/写入/复制文件、mkdir/touch/tee、输出重定向等）会直接执行；
删除、清空、卸载/安装软件、启停服务、改权限/属主/防火墙/用户/磁盘等风险操作会弹授权框，用户同意后才执行；直接请求即可，不用写「请你手动执行」。
如果操作被拒绝或没有执行，再给出手动步骤。`
	}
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

// aiExecFunc 执行一条命令，返回合并输出。抽成函数便于测试替换成假执行器。
type aiExecFunc func(cmd string, timeout time.Duration) (string, error)

// AiChat 和模型对话；permission 是四档权限之一（ask / auto / plan / full）。
// 模型可以用 [[exec: 命令]] 请求执行命令、用 [[write: 路径]] 写文件，
// 后端在 termID 对应的 SSH 会话里执行并把真实结果喂回去，最多 8 轮。
// history 是同一段会话里之前的问答（最近的若干轮），让追问能接上上文。
func (a *App) AiChat(termID, prompt, context, permission string, history []AIHistoryTurn) (AIReply, error) {
	endpoint, model, key, err := a.aiSettings()
	if err != nil {
		return AIReply{}, err
	}

	perm := normalizePermission(permission)
	var run aiExecFunc
	if perm != permPlan {
		// 拿不到连接就按「不能执行」处理，别把整次问答判死
		if client, _ := a.aiClient(termID); client != nil {
			run = client.ExecTimeout
		}
	}
	return a.aiChatRun(termID, endpoint, model, key, run, perm, prompt, context, history)
}

const (
	aiMaxRounds          = 8
	aiMaxActionsPerRound = 4
	// 安装软件、拉镜像等命令可能要几分钟，别再 25 秒就掐断
	aiExecTimeout = 300 * time.Second
)

// aiChatRun 是 AiChat 的主体：run 为 nil 表示本次不允许执行任何操作。
func (a *App) aiChatRun(termID, endpoint, model, key string, run aiExecFunc, permission, prompt, context string, history []AIHistoryTurn) (AIReply, error) {
	perm := normalizePermission(permission)
	canExec := run != nil && perm != permPlan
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

	msgs := []aiMessage{{Role: "system", Content: aiSystemPrompt(perm, canExec)}}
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
	var todos []AITodo
	lastTodoSig := ""

	applyTodos := func(reply string) {
		parsed := parseTodoMarkers(reply)
		if len(parsed) == 0 {
			return
		}
		sig := todoSignature(parsed)
		if sig == lastTodoSig {
			return
		}
		todos = parsed
		lastTodoSig = sig
		a.emitAITodo(termID, todos)
	}

	for round := 0; round < aiMaxRounds; round++ {
		reply, err := aiComplete(endpoint, model, key, msgs, 120*time.Second)
		if err != nil {
			if round > 0 && len(execs) > 0 {
				// 已经有真实执行结果时，别把整段工作丢掉：保留已有结果并说明后续失败
				return AIReply{
					Content: fmt.Sprintf("前面的操作已经执行，但继续请求模型失败：%s\n\n已执行的操作见下方记录。", err.Error()),
					Execs:   execs,
					Todos:   todos,
				}, nil
			}
			return AIReply{}, err
		}
		applyTodos(reply)
		clean, actions := parseAIActions(reply)
		if len(actions) == 0 {
			if strings.TrimSpace(clean) == "" && len(todos) > 0 {
				clean = "已更新任务清单。"
			}
			return AIReply{Content: clean, Execs: execs, Todos: todos}, nil
		}

		assistantContent := clean
		if strings.TrimSpace(assistantContent) == "" {
			assistantContent = "（继续执行）"
		}
		msgs = append(msgs, aiMessage{Role: "assistant", Content: assistantContent})

		// 最后一轮不再执行任何操作，逼它给结论
		if round == aiMaxRounds-1 {
			var notes []string
			for _, act := range actions {
				label := actionLabel(act)
				reason := "操作轮数已用完，未执行"
				execs = append(execs, AIExec{Cmd: label, Denied: reason})
				notes = append(notes, fmt.Sprintf("$ %s\n[未执行] %s", label, reason))
			}
			msgs = append(msgs, aiMessage{Role: "user",
				Content: "操作轮数已用完，上面的操作都没有执行：\n\n" + strings.Join(notes, "\n\n") +
					"\n\n不要再请求执行操作，直接根据上面的真实输出给出明确结论，并更新 Todo。"})
			continue
		}

		plans := make([]aiPlanned, 0, len(actions))
		for i, act := range actions {
			if i >= aiMaxActionsPerRound {
				plans = append(plans, aiPlanned{
					kind:   "invalid",
					label:  actionLabel(act),
					denied: fmt.Sprintf("一次最多执行 %d 个操作，这条没有执行", aiMaxActionsPerRound),
				})
				continue
			}
			plans = append(plans, prepareAIAction(act))
		}

		// 按四档权限决定哪些操作需要用户授权
		var needIdx []int
		for i := range plans {
			p := &plans[i]
			if p.denied != "" || p.kind == "invalid" {
				continue
			}
			if perm == permPlan {
				p.denied = "计划模式不会执行操作，只输出方案"
				continue
			}
			if run == nil {
				p.denied = "当前会话没有活动连接，无法执行操作"
				continue
			}
			switch perm {
			case permFull:
				// 全部直接执行
			case permAsk:
				needIdx = append(needIdx, i)
			default: // auto：查看和编辑直接执行，风险操作需要授权
				if p.kind != "read" && p.kind != "edit" {
					needIdx = append(needIdx, i)
				}
			}
		}
		if len(needIdx) > 0 {
			labels := make([]string, 0, len(needIdx))
			for _, i := range needIdx {
				labels = append(labels, plans[i].label)
			}
			allow, denyReason := a.askAIExec(termID, aiTitle(prompt), clean, labels)
			if !allow {
				if denyReason == "" {
					denyReason = "你拒绝了这条操作"
				}
				for _, i := range needIdx {
					plans[i].denied = denyReason
				}
			}
		}

		var results []string
		for i := range plans {
			p := &plans[i]
			if p.denied != "" {
				reason := p.denied
				execs = append(execs, AIExec{Cmd: p.label, Denied: reason, Kind: p.kind})
				results = append(results, fmt.Sprintf("$ %s\n[未执行] %s", p.label, reason))
				continue
			}
			if run == nil {
				reason := "当前会话没有活动连接，无法执行操作"
				execs = append(execs, AIExec{Cmd: p.label, Denied: reason, Kind: p.kind})
				results = append(results, fmt.Sprintf("$ %s\n[未执行] %s", p.label, reason))
				continue
			}
			if p.isWrite {
				a.emitAIExec(p.label)
				out, xerr := run(p.execCmd, aiExecTimeout)
				out = trimExecOutput(out)
				e := AIExec{Cmd: p.label, Kind: "write", Output: out}
				if xerr != nil {
					e.Err = xerr.Error()
					results = append(results, fmt.Sprintf("$ %s\n%s%s", p.label, out, errNote(xerr)))
				} else {
					verb := "已写入"
					if p.appendMode {
						verb = "已追加写入"
					}
					msg := fmt.Sprintf("%s %s（%d 字节）", verb, p.writePath, len(p.writeBody))
					e.Output = strings.TrimSpace(msg + "\n" + out)
					results = append(results, fmt.Sprintf("$ %s\n%s", p.label, msg))
				}
				execs = append(execs, e)
				continue
			}
			a.emitAIExec(p.label)
			out, xerr := run(p.execCmd, aiExecTimeout)
			out = trimExecOutput(out)
			e := AIExec{Cmd: p.label, Output: out, Kind: p.kind}
			if xerr != nil {
				e.Err = xerr.Error()
			}
			execs = append(execs, e)
			results = append(results, fmt.Sprintf("$ %s\n%s%s", p.label, out, errNote(xerr)))
		}

		msgs = append(msgs, aiMessage{Role: "user",
			Content: "这些操作的真实结果如下（没执行的原因也写在里面）：\n\n" +
				strings.Join(results, "\n\n") +
				"\n\n请严格根据真实结果继续：还缺信息或需要操作时继续输出标记（一次最多 " +
				fmt.Sprint(aiMaxActionsPerRound) + " 个）；完成后更新 Todo 并给出明确结论。没有执行的操作绝不能声称成功。"})
	}

	// 理论上到不了这里（最后一轮一定会返回），兜底再要一次结论
	msgs = append(msgs, aiMessage{Role: "user", Content: "不要再请求执行操作，直接根据已有真实结果给出结论，并更新 Todo。"})
	reply, err := aiComplete(endpoint, model, key, msgs, 120*time.Second)
	if err != nil {
		return AIReply{}, err
	}
	applyTodos(reply)
	clean, _ := parseAIActions(reply)
	if strings.TrimSpace(clean) == "" && len(todos) > 0 {
		clean = "已更新任务清单。"
	}
	return AIReply{Content: clean, Execs: execs, Todos: todos}, nil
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

/* ---------------- 标记解析：exec / write / todo ---------------- */

// execPattern 提取模型请求执行的命令：[[exec: 命令]]
// 命令里经常自带正则字符类（如 sed 's/.*from ([0-9a-fA-F.]+)/…'），
// 里面会有单个 ]；所以不能用 [^\]] 排除右括号，只能非贪婪地找结尾的 ]]。
var (
	execPattern        = regexp.MustCompile(`(?s)\[\[exec:\s*(.+?)\]\]`)
	writeMarkerPattern = regexp.MustCompile(`(?s)\[\[write:\s*(.+?)\]\]`)
	aiActionPattern    = regexp.MustCompile(`(?s)\[\[(exec|write):\s*(.+?)\]\]`)
	todoMarkerPattern  = regexp.MustCompile(`(?i)\[\[todo:\s*([a-zA-Z_\x{4e00}-\x{9fa5}-]+)\s*\|\s*(.+?)\]\]`)
)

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
	return cleanMarkerResidue(s)
}

// cleanMarkerResidue 清掉正文里残留的 exec/write/todo 标记（含写坏的标记）。
func cleanMarkerResidue(s string) string {
	s = execPattern.ReplaceAllString(s, "")
	s = writeMarkerPattern.ReplaceAllString(s, "")
	s = todoMarkerPattern.ReplaceAllString(s, "")
	lines := strings.Split(s, "\n")
	kept := make([]string, 0, len(lines))
	for _, ln := range lines {
		hadMarker := false
		for _, mk := range []string{"[[exec:", "[[write:", "[[todo:"} {
			if i := strings.Index(ln, mk); i >= 0 {
				ln = strings.TrimRight(ln[:i], " \t")
				hadMarker = true
			}
		}
		if hadMarker && strings.TrimSpace(ln) == "" {
			continue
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

// aiAction 是模型在回复里请求的一项操作。
type aiAction struct {
	kind    string // exec / write
	cmd     string
	path    string
	body    string
	invalid string
}

// aiPlanned 是分类、校验之后、准备执行的操作。
type aiPlanned struct {
	kind       string // read / edit / risk / invalid
	label      string
	execCmd    string
	isWrite    bool
	writePath  string
	writeBody  string
	appendMode bool
	denied     string
}

func actionLabel(act aiAction) string {
	if act.kind == "write" {
		p := strings.TrimSpace(act.path)
		if p == "" {
			p = "（未指定路径）"
		}
		return "写入文件 " + p
	}
	if cmd := strings.TrimSpace(act.cmd); cmd != "" {
		return cmd
	}
	return "未知操作"
}

// parseFenceAt 从 raw[j:] 解析一个 Markdown 代码围栏（``` 或 ~~~），返回内容与结束位置。
func parseFenceAt(raw string, j int) (string, int, bool) {
	if j < 0 || j >= len(raw) {
		return "", 0, false
	}
	delim := ""
	if strings.HasPrefix(raw[j:], "```") {
		delim = "```"
	} else if strings.HasPrefix(raw[j:], "~~~") {
		delim = "~~~"
	} else {
		return "", 0, false
	}
	nl := strings.IndexByte(raw[j:], '\n')
	if nl < 0 {
		return "", 0, false
	}
	lineStart := j + nl + 1
	pos := lineStart
	for pos <= len(raw) {
		lineEnd := len(raw)
		if i := strings.IndexByte(raw[pos:], '\n'); i >= 0 {
			lineEnd = pos + i
		}
		line := raw[pos:lineEnd]
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, delim) {
			rest := strings.TrimSpace(strings.TrimPrefix(trimmed, delim))
			if rest == "" {
				body := raw[lineStart:pos]
				body = strings.TrimSuffix(body, "\n")
				end := lineEnd
				if end < len(raw) && raw[end] == '\n' {
					end++
				}
				return body, end, true
			}
		}
		if lineEnd >= len(raw) {
			break
		}
		pos = lineEnd + 1
	}
	return "", 0, false
}

// parseAIActions 从模型回复里解析 [[exec: 命令]] 和 [[write: 路径]]+代码块，
// 返回清理掉标记后的正文与按出现顺序排列的操作列表。
func parseAIActions(raw string) (string, []aiAction) {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	var out strings.Builder
	var actions []aiAction
	pos := 0
	for pos < len(raw) {
		loc := aiActionPattern.FindStringSubmatchIndex(raw[pos:])
		if loc == nil {
			out.WriteString(raw[pos:])
			break
		}
		start, end := pos+loc[0], pos+loc[1]
		kind := raw[pos+loc[2] : pos+loc[3]]
		arg := strings.TrimSpace(raw[pos+loc[4] : pos+loc[5]])
		out.WriteString(raw[pos:start])
		pos = end
		if kind == "exec" {
			if arg != "" {
				actions = append(actions, aiAction{kind: "exec", cmd: arg})
			}
			continue
		}
		// write：跳过标记后面的空白/换行，紧跟一个代码块
		j := pos
		for j < len(raw) && (raw[j] == ' ' || raw[j] == '\t' || raw[j] == '\n') {
			j++
		}
		body, blockEnd, ok := parseFenceAt(raw, j)
		if ok {
			actions = append(actions, aiAction{kind: "write", path: arg, body: body})
			pos = blockEnd
		} else {
			actions = append(actions, aiAction{kind: "write", path: arg, invalid: "写入标记后面缺少完整的代码块"})
		}
	}
	return cleanMarkerResidue(out.String()), actions
}

func normalizeTodoStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "done", "complete", "completed", "success", "ok", "完成", "已完成", "成功":
		return "done"
	case "doing", "in_progress", "in-progress", "running", "进行中", "处理中", "正在执行":
		return "doing"
	case "failed", "fail", "error", "blocked", "失败", "出错", "阻塞":
		return "failed"
	default:
		return "pending"
	}
}

func parseTodoMarkers(s string) []AITodo {
	matches := todoMarkerPattern.FindAllStringSubmatch(s, -1)
	if len(matches) == 0 {
		return nil
	}
	var out []AITodo
	idxByText := map[string]int{}
	for _, m := range matches {
		status := normalizeTodoStatus(m[1])
		text := strings.Join(strings.Fields(m[2]), " ")
		if text == "" {
			continue
		}
		if i, ok := idxByText[text]; ok {
			out[i].Status = status
			continue
		}
		idxByText[text] = len(out)
		out = append(out, AITodo{Status: status, Text: text})
		if len(out) >= 16 {
			break
		}
	}
	return out
}

func todoSignature(todos []AITodo) string {
	parts := make([]string, 0, len(todos))
	for _, t := range todos {
		parts = append(parts, t.Status+"\x00"+t.Text)
	}
	return strings.Join(parts, "\x01")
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

/* ---------------- 写文件：base64 直写，不再拼 heredoc ---------------- */

func normalizeWritePath(raw string) string {
	p := strings.TrimSpace(raw)
	if len(p) >= 2 {
		if (p[0] == '"' && p[len(p)-1] == '"') || (p[0] == '\'' && p[len(p)-1] == '\'') {
			p = p[1 : len(p)-1]
		}
	}
	return strings.TrimSpace(p)
}

func writePathRisk(raw string) bool {
	p := strings.ToLower(strings.TrimSpace(raw))
	risky := []string{
		"/etc/shadow", "/etc/gshadow", "/etc/sudoers", "/etc/passwd", "/etc/group",
		"authorized_keys", "/id_rsa", "/id_ed25519", "/id_ecdsa",
		"/etc/ssh/sshd_config", "/etc/fstab", "/etc/rc.local", "/etc/profile",
		"/root/.bashrc", "/root/.bash_profile", "/root/.ssh/",
	}
	for _, r := range risky {
		if strings.Contains(p, r) {
			return true
		}
	}
	return false
}

// writeFileCommand 生成一条不依赖终端输入的写入命令：把内容 base64 解码后重定向到目标文件。
// 这样不会出现 heredoc / EOF 标记被写进文件的问题。
func writeFileCommand(rawPath, body string, appendMode bool) (string, error) {
	path := normalizeWritePath(rawPath)
	if path == "" {
		return "", fmt.Errorf("写入路径为空")
	}
	if strings.ContainsAny(path, "\n\r\x00") {
		return "", fmt.Errorf("写入路径不能包含换行或空字符")
	}
	if !strings.HasPrefix(path, "/") && !strings.HasPrefix(path, "~/") && !strings.HasPrefix(path, "$HOME/") {
		return "", fmt.Errorf("写入路径必须是绝对路径（收到的路径：%s）", path)
	}
	if strings.Contains(path, "'") {
		return "", fmt.Errorf("写入路径不能包含单引号：%s", path)
	}
	enc := base64.StdEncoding.EncodeToString([]byte(body))
	redir := ">"
	if appendMode {
		redir = ">>"
	}
	return fmt.Sprintf("printf '%%s' '%s' | base64 -d %s '%s'", enc, redir, path), nil
}

var (
	heredocCatAfter  = regexp.MustCompile(`^\s*cat\s+(>>?)\s+(\S+)\s+<<-?\s*['"]?([A-Za-z_][A-Za-z0-9_-]*)['"]?\s*$`)
	heredocCatBefore = regexp.MustCompile(`^\s*cat\s+<<-?\s*['"]?([A-Za-z_][A-Za-z0-9_-]*)['"]?\s+(>>?)\s+(\S+)\s*$`)
	heredocTee       = regexp.MustCompile(`^\s*tee\s+(-a\s+)?(\S+)\s+<<-?\s*['"]?([A-Za-z_][A-Za-z0-9_-]*)['"]?\s*$`)
	heredocIntro     = regexp.MustCompile(`<<-?\s*['"]?([A-Za-z_][A-Za-z0-9_-]*)['"]?`)
)

// parseHeredocWrite 识别老式 heredoc 写文件（cat > 文件 <<'EOF' / tee 文件 <<EOF），
// 成功时返回路径和正文，后面会改走 base64 写入，避免 EOF 标记进文件。
func parseHeredocWrite(cmd string) (path, body string, appendMode, ok bool) {
	cmd = strings.ReplaceAll(cmd, "\r\n", "\n")
	lines := strings.Split(cmd, "\n")
	if len(lines) < 2 {
		return "", "", false, false
	}
	first := lines[0]
	var delim string
	if m := heredocCatAfter.FindStringSubmatch(first); m != nil {
		appendMode = m[1] == ">>"
		path = strings.Trim(m[2], `"'`)
		delim = m[3]
	} else if m := heredocCatBefore.FindStringSubmatch(first); m != nil {
		delim = m[1]
		appendMode = m[2] == ">>"
		path = strings.Trim(m[3], `"'`)
	} else if m := heredocTee.FindStringSubmatch(first); m != nil {
		appendMode = strings.TrimSpace(m[1]) == "-a"
		path = strings.Trim(m[2], `"'`)
		delim = m[3]
	} else {
		return "", "", false, false
	}
	closeIdx := -1
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == delim {
			closeIdx = i
			break
		}
	}
	if closeIdx < 0 {
		return "", "", false, false
	}
	for i := closeIdx + 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) != "" {
			return "", "", false, false
		}
	}
	body = strings.Join(lines[1:closeIdx], "\n")
	if body != "" {
		body += "\n"
	}
	return path, body, appendMode, true
}

func prepareAIAction(act aiAction) aiPlanned {
	if act.kind == "write" {
		path := strings.TrimSpace(act.path)
		label := "写入文件 " + path
		if path == "" {
			label = "写入文件（未指定路径）"
		}
		p := aiPlanned{kind: "edit", label: label, isWrite: true, writePath: path, writeBody: act.body}
		if act.invalid != "" {
			p.kind = "invalid"
			p.denied = act.invalid
			return p
		}
		cmd, err := writeFileCommand(path, act.body, false)
		if err != nil {
			p.kind = "invalid"
			p.denied = err.Error()
			return p
		}
		p.execCmd = cmd
		if writePathRisk(path) {
			p.kind = "risk"
		}
		return p
	}
	cmd := strings.TrimSpace(act.cmd)
	// 模型仍给出 heredoc 写文件时，转成 base64 直写，避免把 EOF 标记写进文件
	if hp, hb, appendMode, ok := parseHeredocWrite(cmd); ok {
		label := "写入文件 " + hp
		if appendMode {
			label = "追加写入文件 " + hp
		}
		p := aiPlanned{kind: "edit", label: label, isWrite: true, writePath: hp, writeBody: hb, appendMode: appendMode}
		wcmd, err := writeFileCommand(hp, hb, appendMode)
		if err != nil {
			p.kind = "invalid"
			p.denied = err.Error()
			return p
		}
		p.execCmd = wcmd
		if writePathRisk(hp) {
			p.kind = "risk"
		}
		return p
	}
	cl := classifyCommand(cmd)
	return aiPlanned{kind: cl.kind, label: cmd, execCmd: cmd}
}

/* ---------------- 命令分类：read / edit / risk ---------------- */

type aiCmdClass struct {
	kind   string // read / edit / risk
	reason string
}

type shellTok struct {
	kind byte // 'w' word, 'o' redirect op, 's' separator
	text string
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func isDigitsOrDash(s string) bool {
	return s == "-" || allDigits(s)
}

func isShellAssignment(word string) bool {
	i := strings.IndexByte(word, '=')
	if i <= 0 {
		return false
	}
	for j := 0; j < i; j++ {
		c := word[j]
		if j == 0 && !(c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
			return false
		}
		if !(c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')) {
			return false
		}
	}
	return true
}

// tokenizeShell 按 shell 习惯拆词/操作符/分隔符，并识别命令替换、后台执行。
func tokenizeShell(s string) (toks []shellTok, subst bool, background bool) {
	var cur strings.Builder
	curStarted := false
	flush := func() {
		if curStarted {
			toks = append(toks, shellTok{kind: 'w', text: cur.String()})
			cur.Reset()
			curStarted = false
		}
	}
	i := 0
	for i < len(s) {
		c := s[i]
		switch c {
		case ' ', '\t', '\r':
			flush()
			i++
		case '\n':
			flush()
			toks = append(toks, shellTok{kind: 's', text: ";"})
			i++
		case '\'':
			curStarted = true
			i++
			for i < len(s) && s[i] != '\'' {
				cur.WriteByte(s[i])
				i++
			}
			if i < len(s) {
				i++
			}
		case '"':
			curStarted = true
			i++
			for i < len(s) && s[i] != '"' {
				if s[i] == '\\' && i+1 < len(s) {
					n := s[i+1]
					if n == '"' || n == '\\' || n == '$' || n == '`' {
						cur.WriteByte(n)
						i += 2
						continue
					}
				}
				if s[i] == '`' || (s[i] == '$' && i+1 < len(s) && s[i+1] == '(') {
					subst = true
				}
				cur.WriteByte(s[i])
				i++
			}
			if i < len(s) {
				i++
			}
		case '\\':
			i++
			if i < len(s) {
				curStarted = true
				cur.WriteByte(s[i])
				i++
			}
		case '`':
			subst = true
			curStarted = true
			cur.WriteByte(c)
			i++
		case '$':
			if i+1 < len(s) && s[i+1] == '(' {
				subst = true
			}
			curStarted = true
			cur.WriteByte(c)
			i++
		case ';', '|':
			flush()
			if i+1 < len(s) && s[i+1] == c {
				i += 2
			} else {
				i++
			}
			toks = append(toks, shellTok{kind: 's', text: ";"})
		case '&':
			flush()
			if i+1 < len(s) && s[i+1] == '&' {
				i += 2
				toks = append(toks, shellTok{kind: 's', text: ";"})
				continue
			}
			if i+1 < len(s) && s[i+1] == '>' {
				i += 2
				toks = append(toks, shellTok{kind: 'o', text: ">&"})
				continue
			}
			background = true
			i++
			toks = append(toks, shellTok{kind: 's', text: ";"})
		case '>', '<':
			if c == '>' && i+1 < len(s) && s[i+1] == '(' {
				subst = true
				i += 2
				continue
			}
			if c == '<' && i+1 < len(s) && s[i+1] == '(' {
				subst = true
				i += 2
				continue
			}
			fd := ""
			if curStarted {
				t := cur.String()
				if allDigits(t) {
					fd = t
					cur.Reset()
					curStarted = false
				} else {
					flush()
				}
			}
			op := fd
			if c == '>' {
				op += ">"
				if i+1 < len(s) && s[i+1] == '>' {
					op += ">"
					i += 2
				} else {
					i++
				}
				if i < len(s) && s[i] == '&' {
					op += "&"
					i++
				}
			} else {
				op += "<"
				if i+1 < len(s) && s[i+1] == '<' {
					op += "<"
					i += 2
				} else {
					i++
				}
			}
			toks = append(toks, shellTok{kind: 'o', text: op})
		default:
			curStarted = true
			cur.WriteByte(c)
			i++
		}
	}
	flush()
	return
}

// stripHeredocs 去掉 heredoc 正文和结束行，只留命令行本身参与分类。
func stripHeredocs(cmd string) string {
	lines := strings.Split(strings.ReplaceAll(cmd, "\r\n", "\n"), "\n")
	if len(lines) <= 1 {
		return cmd
	}
	var out []string
	i := 0
	for i < len(lines) {
		line := lines[i]
		out = append(out, line)
		delim := ""
		if m := heredocIntro.FindStringSubmatch(line); m != nil {
			delim = m[1]
		}
		if delim == "" {
			i++
			continue
		}
		j := i + 1
		for j < len(lines) {
			if strings.TrimSpace(lines[j]) == delim {
				j++
				break
			}
			j++
		}
		i = j
	}
	return strings.Join(out, "\n")
}

func sensitiveTokenReason(tokens []string) string {
	for _, tok := range tokens {
		low := strings.ToLower(tok)
		for _, bad := range sensitiveParts {
			if strings.Contains(low, bad) {
				return "涉及敏感文件（" + bad + "），需要确认"
			}
		}
	}
	return ""
}

func editTokenRisk(words []string) string {
	for _, w := range words {
		if writePathRisk(w) {
			return "会修改系统关键文件，需要确认"
		}
	}
	return ""
}

func hasInPlace(args []string) bool {
	for _, a := range args {
		if a == "-i" || strings.HasPrefix(a, "-i") || a == "--in-place" || strings.HasPrefix(a, "--in-place=") {
			return true
		}
	}
	return false
}

func isDangerousDevice(path string) bool {
	return strings.HasPrefix(path, "/dev/sd") || strings.HasPrefix(path, "/dev/nvme") ||
		strings.HasPrefix(path, "/dev/vd") || strings.HasPrefix(path, "/dev/hd") ||
		strings.HasPrefix(path, "/dev/xvd") || strings.HasPrefix(path, "/dev/mmcblk") ||
		strings.HasPrefix(path, "/dev/disk/") || strings.HasPrefix(path, "/dev/md")
}

func classifySegment(seg []shellTok) aiCmdClass {
	var words []string
	hasOutputRedirect := false
	for i := 0; i < len(seg); i++ {
		t := seg[i]
		if t.kind != 'o' {
			words = append(words, t.text)
			continue
		}
		op := t.text
		target := ""
		hasTarget := i+1 < len(seg) && seg[i+1].kind == 'w'
		if hasTarget {
			target = seg[i+1].text
		}
		if strings.Contains(op, ">") {
			// >&1 / >&- 只是复制/关闭描述符，不算写文件
			if strings.HasSuffix(op, "&") || strings.HasPrefix(op, "&") {
				if !hasTarget || isDigitsOrDash(target) {
					if hasTarget {
						i++
					}
					continue
				}
			}
			switch target {
			case "", "/dev/null", "/dev/stdout", "/dev/stderr", "/dev/tty", "/proc/self/fd/1", "/proc/self/fd/2":
				if hasTarget {
					i++
				}
				continue
			}
			if isDangerousDevice(target) {
				return aiCmdClass{kind: "risk", reason: "会直接写入磁盘设备"}
			}
			if r := sensitiveTokenReason([]string{target}); r != "" {
				return aiCmdClass{kind: "risk", reason: r}
			}
			if editTokenRisk([]string{target}) != "" {
				return aiCmdClass{kind: "risk", reason: "会修改系统关键文件，需要确认"}
			}
			hasOutputRedirect = true
		} else if op == "<<" || op == "<<<" {
			return aiCmdClass{kind: "risk", reason: "不支持的输入重定向"}
		}
		if hasTarget {
			i++
		}
	}
	for len(words) > 0 && isShellAssignment(words[0]) {
		words = words[1:]
	}
	if len(words) == 0 {
		if hasOutputRedirect {
			return aiCmdClass{kind: "edit"}
		}
		return aiCmdClass{kind: "read"}
	}
	head := words[0]
	args := words[1:]

	// 编辑类：新建/写入/复制文件、sed -i 等，默认自动接收编辑
	switch head {
	case "mkdir", "touch", "cp", "ln", "tee", "install":
		if r := sensitiveTokenReason(words); r != "" {
			return aiCmdClass{kind: "risk", reason: r}
		}
		if r := editTokenRisk(words); r != "" {
			return aiCmdClass{kind: "risk", reason: r}
		}
		return aiCmdClass{kind: "edit"}
	case "sed":
		if hasInPlace(args) {
			if r := sensitiveTokenReason(words); r != "" {
				return aiCmdClass{kind: "risk", reason: r}
			}
			if r := editTokenRisk(words); r != "" {
				return aiCmdClass{kind: "risk", reason: r}
			}
			return aiCmdClass{kind: "edit"}
		}
	}
	if hasOutputRedirect {
		if r := sensitiveTokenReason(words); r != "" {
			return aiCmdClass{kind: "risk", reason: r}
		}
		if r := editTokenRisk(words); r != "" {
			return aiCmdClass{kind: "risk", reason: r}
		}
		return aiCmdClass{kind: "edit"}
	}

	// 解释器/提权/包装类命令一律需要确认
	if inList(head, "sudo", "su", "doas", "pkexec", "sh", "bash", "zsh", "dash", "ksh",
		"fish", "csh", "tcsh", "python", "python2", "python3", "perl", "ruby", "node",
		"nodejs", "php", "lua", "env", "xargs", "eval", "exec", "nohup", "watch",
		"timeout", "setsid", "script") || strings.HasPrefix(head, "python3.") {
		return aiCmdClass{kind: "risk", reason: "会执行任意代码或提权，需要确认"}
	}

	if reason := readOnlyWords(words); reason != "" {
		return aiCmdClass{kind: "risk", reason: reason}
	}
	return aiCmdClass{kind: "read"}
}

// classifyCommand 把命令分成 read（查看）/ edit（编辑）/ risk（删除或修改类风险操作）。
func classifyCommand(cmd string) aiCmdClass {
	c := strings.TrimSpace(cmd)
	if c == "" {
		return aiCmdClass{kind: "invalid", reason: "空命令"}
	}
	if len(c) > 8000 {
		return aiCmdClass{kind: "risk", reason: "命令太长"}
	}
	scan := stripHeredocs(c)
	toks, subst, background := tokenizeShell(scan)
	if subst {
		return aiCmdClass{kind: "risk", reason: "包含命令替换或进程替换"}
	}
	if background {
		return aiCmdClass{kind: "risk", reason: "包含后台执行（&）"}
	}
	var segs [][]shellTok
	var cur []shellTok
	for _, t := range toks {
		if t.kind == 's' {
			if len(cur) > 0 {
				segs = append(segs, cur)
				cur = nil
			}
			continue
		}
		cur = append(cur, t)
	}
	if len(cur) > 0 {
		segs = append(segs, cur)
	}
	if len(segs) == 0 {
		return aiCmdClass{kind: "edit"}
	}
	overall := "read"
	for _, seg := range segs {
		cl := classifySegment(seg)
		if cl.kind == "risk" || cl.kind == "invalid" {
			return cl
		}
		if cl.kind == "edit" {
			overall = "edit"
		}
	}
	return aiCmdClass{kind: overall}
}

// 只读命令白名单。写操作一律拒绝——checkReadOnly 只用于纯查看判断。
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
	"cd": true, "pwd": true, "echo": true, "printf": true, "true": true, "false": true,
	"test": true, "[": true, "sleep": true, "sed": true, "awk": true, "gawk": true,
	"mawk": true, "which": true, "type": true, "whereis": true, "find": true,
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
	return readOnlyWords(strings.Fields(seg))
}

func firstNonFlag(args []string) string {
	for _, a := range args {
		if !strings.HasPrefix(a, "-") {
			return a
		}
	}
	return ""
}

// readOnlyWords 判定一段命令是否允许只读执行；返回空串表示允许。
func readOnlyWords(toks []string) string {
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
	case "service":
		if len(args) < 2 || args[1] != "status" {
			return "service 只允许查看 status"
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
				"--data-urlencode", "--json", "-o", "--output", "-O", "--remote-name",
				"--remote-name-all", "-J", "--remote-header-name", "-T", "--upload-file",
				"-F", "--form", "-c", "--cookie-jar", "-K", "--config") {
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
		sub := firstNonFlag(args)
		if !inList(sub, "addr", "address", "a", "route", "r", "neigh", "n", "link", "l",
			"maddr", "mroute", "tunnel", "rule", "mrule", "mq") {
			return "ip 只允许查看地址/路由"
		}
		for _, a := range args {
			if inList(a, "add", "del", "delete", "set", "change", "replace", "flush",
				"append", "prepend", "save", "restore", "up", "down") {
				return "ip 只允许查看地址/路由，不允许修改"
			}
		}
	case "hostnamectl":
		if len(args) > 0 && !inList(args[0], "status", "show") {
			return "hostnamectl 只允许查看状态"
		}
	case "timedatectl":
		if len(args) > 0 && !inList(args[0], "status", "show", "list-timezones") {
			return "timedatectl 只允许查看时间状态"
		}
	case "date":
		for _, a := range args {
			if a == "-s" || strings.HasPrefix(a, "--set") {
				return "date 只允许查看时间，不允许修改"
			}
		}
	case "mount":
		for _, a := range args {
			if a == "-a" || a == "--all" || strings.Contains(a, "remount") || strings.HasPrefix(a, "/") {
				return "mount 只允许查看挂载表"
			}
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
	case "sed":
		for _, a := range args {
			if a == "-i" || strings.HasPrefix(a, "-i") || a == "--in-place" || strings.HasPrefix(a, "--in-place=") {
				return "sed 只允许查看，不允许 -i 原地修改"
			}
		}
	case "awk", "gawk", "mawk":
		for _, a := range args {
			if strings.Contains(a, "system(") || strings.Contains(a, "|") || strings.Contains(a, "getline") {
				return "awk 只允许简单文本处理"
			}
		}
	case "apt", "apt-get", "yum", "dnf", "apk", "zypper", "pacman", "pip", "pip3", "npm", "yarn", "pnpm", "gem", "composer", "snap", "flatpak":
		sub := firstNonFlag(args)
		if !inList(sub, "list", "search", "show", "policy", "info", "depends", "rdepends",
			"madison", "version", "help", "query") {
			return "包管理命令只允许查看（安装/卸载/升级请先确认）"
		}
	case "apt-cache":
		// apt-cache 都是查询
	case "dpkg":
		sub := firstNonFlag(args)
		if !inList(sub, "-l", "--list", "-s", "--status", "-L", "-S", "--get-selections") {
			return "dpkg 只允许查询"
		}
	case "rpm":
		sub := firstNonFlag(args)
		if !inList(sub, "-qa", "-q", "-qi", "-ql", "-qf", "-qR", "--query", "-V", "--verify") {
			return "rpm 只允许查询"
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

// emitAITodo 把最新的 Todo 列表推给前端（ai:todo 事件）。
func (a *App) emitAITodo(termID string, todos []AITodo) {
	if a.ctx == nil {
		return
	}
	runtime.EventsEmit(a.ctx, "ai:todo", AITodoEvent{TermID: termID, Todos: todos})
}

/* ---------------- 授权 ---------------- */

// aiConfirmRequest 是发给前端的授权请求：AI 想执行需要确认的操作时，前端弹框让用户点头。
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

const aiConfirmTimeout = 5 * time.Minute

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
		return false, "没有可用的界面来确认这条操作"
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
