package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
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
// 除了给命令，AI 还可以用 [[exec: 命令]] 请求执行命令、用 [[write: 路径 | 用途]] 写服务器文件、
// 用 [[save: 文件名 | 用途]] 生成本机文件（保存在「文档\EmTerm」），并用 [[todo: 状态| 步骤]] 把任务拆成 Todo。
// 后端按四档权限决定直接执行还是先弹授权框：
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

// AITodoEvent 通过 ai:todo 事件推给前端，实时更新 AI 输入框上方的悬浮 Todo 列表。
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
	// Kind 是操作类型：read / edit / risk / write / save。
	Kind string `json:"kind,omitempty"`
}

// AIArtifact 是 AI 生成或写入的一个文件，展示在回复底部的文件卡片里。
// Remote=false 表示已经保存到用户本机（文档\EmTerm），Remote=true 表示文件在服务器上。
type AIArtifact struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	Desc   string `json:"desc"`
	Size   int64  `json:"size"`
	Remote bool   `json:"remote"`
}

// AIReply 是最终回答 + 实际执行过的操作 + 归纳的 Todo + 生成的文件卡片。
type AIReply struct {
	Content   string       `json:"content"`
	Execs     []AIExec     `json:"execs"`
	Todos     []AITodo     `json:"todos"`
	Artifacts []AIArtifact `json:"artifacts,omitempty"`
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

// aiSystemPrompt 根据权限模式、能否执行和文件生成位置，拼出不同的规则。
func aiSystemPrompt(permission string, canExec bool, fileModes ...string) string {
	perm := normalizePermission(permission)
	fileMode := "auto"
	if len(fileModes) > 0 {
		fileMode = normalizeAIFileMode(fileModes[0])
	}
	fileNotice := ""
	switch fileMode {
	case "local":
		fileNotice = `
当前文件生成位置设置：总是本机。给用户的文件（脚本、报告、文档、配置示例等）一律用 [[save: 文件名 | 用途描述]] 保存到本机；只有用户明确要求写到服务器上，或者文件必须在服务器上才能生效/运行时，才用 [[write: /绝对路径 | 用途描述]]。`
	case "remote":
		fileNotice = `
当前文件生成位置设置：总是服务器。生成文件一律用 [[write: /绝对路径 | 用途描述]] 写到服务器（选择用户目录或 /tmp 等合适位置，并告诉用户路径），由用户在文件卡片上点下载另存到本机；不要使用 [[save: ...]]。`
	}
	base := `你是 EmTerm 的 Linux 运维助手，正在帮用户通过 SSH 终端排查和处理问题。
规则：
1. 用中文回答，默认按 Markdown 格式输出。
2. 需要让用户手动执行的命令、配置片段、脚本和代码要放进带语言标记的三反引号代码块（例如 ` + "```bash" + `）；已经用 [[exec: 命令]]、[[write: 路径]] 或 [[save: 文件名]] 请求后端执行的内容，不要再重复写成代码块，以免用户重复点击运行。
3. 给出命令时顺带说明它做什么、有什么风险；删除文件、覆盖配置、重启服务等操作要先提醒影响。
4. 优先根据下面提供的终端上下文判断发行版、登录用户、当前目录和已有报错；信息不足时给通用做法并说明假设。
5. 不要编造命令输出，不要输出 API Key、密码等敏感信息。
6. 每次回答都要归纳 Todo：用单独一行一个标记列出当前任务的全部步骤（最多 8 条）：
   [[todo: pending| 步骤内容]]
   状态只能是 pending / doing / done / failed。状态变化时重新输出更新后的完整列表；正文里不要再重复 Todo 列表。
7. 写文件绝对不要使用 heredoc、cat <<EOF、echo/printf > 文件 等方式，必须单独写一行标记，紧跟着一个代码块（代码块里只放文件正文，不要放 EOF 之类的标记），按文件用途区分放到哪里：
   - 需要放到服务器上运行、加载或生效的文件（配置、systemd unit、部署脚本、网站文件等）：
     [[write: /绝对路径 | 用途描述]]
     后端会直接把正文写到远程服务器。需要在服务器执行的脚本写完后，继续用 [[exec: chmod +x ...]] / [[exec: 执行]] 运行。
   - 交付给用户保存的产出物（报告、文档、CSV/Excel、压缩包、图片、Windows 脚本、代码示例、不需要在服务器上运行的脚本等）：
     [[save: 文件名 | 用途描述]]
     后端会直接保存到用户本机「文档\EmTerm」目录；文件名只写文件名，不能带路径分隔符。如果用户指定了本机保存目录，也只能写文件名，并告诉用户默认存在「文档\EmTerm」。
   - 两边都需要（例如服务器要运行、用户也要留一份）就两个标记都输出。用途描述用一句简短中文说明文件是做什么的，会显示在文件卡片上。
8. 只有真正拿到命令输出或写入结果后才能说成功；没执行就明确说明没有执行，绝不谎称成功，也不要说「请手动检查文件是否存在」这种含糊的话。`
	if perm == permPlan {
		return base + fileNotice + `
当前模式：计划模式。只输出方案和 Todo（全部为 pending），不要输出 [[exec: ...]]、[[write: ...]] 或 [[save: ...]]，不要假设任何执行结果，也不要在设备上执行或修改任何东西。`
	}
	if !canExec {
		saveHint := ""
		if fileMode != "remote" {
			saveHint = `需要交付给用户的文件可以直接用 [[save: 文件名 | 用途描述]] 保存到本机（不需要连接服务器）。`
		}
		return base + fileNotice + `
当前没有可用的 SSH 连接，无法在服务器上执行操作。不要输出 [[exec: ...]] 或 [[write: ...]]；只给出需要用户手动执行的步骤和 Todo。` + saveHint
	}
	execHint := `9. 需要查看服务器真实状态或直接动手操作时，单独写一行标记请求执行（一次最多 4 个操作）：
   ` + execMarkerHint + `
   拿到真实输出后再下结论，失败就说明真实报错。
10. 不要在正文里写「接下来我会…」「先判断…再决定…」这类计划或进度说明就停下来等用户回复；任务还没完成时，直接输出 [[exec: ...]] / [[write: ...]] / [[save: ...]] 标记继续做（风险操作后端会自动弹授权框，直接请求即可）。只有全部完成，或确实缺少只能由用户提供的信息（密码、外部地址、账号等）时，才结束并明确提问需要用户提供什么。`
	switch perm {
	case permAsk:
		return base + fileNotice + execHint + `
当前模式：每次询问。任何 [[exec: ...]]、[[write: ...]] 和 [[save: ...]] 都会弹授权框，用户点允许后才执行；直接请求即可，不用写「请你手动执行」。`
	case permFull:
		return base + fileNotice + execHint + `
当前模式：完全访问。查看、编辑、删除、安装软件、启停服务都会直接执行，不需要等待授权；但仍要先判断影响，执行后如实汇报。`
	default:
		return base + fileNotice + execHint + `
当前模式：自动接收编辑。查看类命令和编辑类操作（新建/写入/复制文件、生成本机文件、mkdir/touch/tee、输出重定向等）会直接执行；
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
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("读取模型列表失败：%w（%s）", err, explainAIRequestError(err))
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

// aiHTTPClient 用于对话请求：不设整体超时（http.Client.Timeout / ResponseHeaderTimeout 都为 0），
// 只限制建连与 TLS 握手的耗时。模型生成慢、AI 代理排队时请求会一直等下去，需要中断时由 ctx
// （点「停止」）取消；原先 120 秒硬超时会在等响应头时直接报
// context deadline exceeded (Client.Timeout exceeded while awaiting headers)，把慢模型误判成失败。
// 注意：连不上地址、代理没启动、代理/模型返回 5xx 等仍会立刻报错并给出对应说明，不会傻等。
var aiHTTPClient = &http.Client{
	Transport: &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 20 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout:   20 * time.Second,
		ExpectContinueTimeout: 5 * time.Second,
		IdleConnTimeout:       90 * time.Second,
		MaxIdleConns:          10,
		ForceAttemptHTTP2:     true,
	},
}

// explainAIRequestError 把底层网络错误翻译成用户能看懂的排查方向：
// 用来区分「本机连不上地址/代理」和「模型或代理那边返回了错误」。
func explainAIRequestError(err error) string {
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "connection refused") || strings.Contains(msg, "actively refused"):
		return "连接被拒绝：AI 地址或代理端口没有在运行"
	case strings.Contains(msg, "no such host") || strings.Contains(msg, "unknown host"):
		return "域名解析失败：模型地址写错或 DNS/网络不通"
	case strings.Contains(msg, "certificate") || strings.Contains(msg, "tls"):
		return "TLS 证书或握手失败"
	case strings.Contains(msg, "i/o timeout") || strings.Contains(msg, "timeout") || strings.Contains(msg, "deadline exceeded"):
		return "连接超时：网络或代理不通"
	case strings.Contains(msg, "eof") || strings.Contains(msg, "reset") || strings.Contains(msg, "closed"):
		return "AI 服务或代理提前断开了连接"
	default:
		return "请检查地址、网络与代理"
	}
}

// aiComplete 发一次 chat completions，返回模型原文；ctx 取消时立刻中断。
// 等待模型响应不设硬超时，慢模型/代理排队不会被 EmTerm 提前掐断。
func aiComplete(ctx context.Context, endpoint, model, key string, msgs []aiMessage) (string, error) {
	payload, err := json.Marshal(aiChatRequest{
		Model:       model,
		Messages:    msgs,
		Temperature: 0.3,
		Stream:      false,
	})
	if err != nil {
		return "", fmt.Errorf("构造 AI 请求失败：%w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return "", fmt.Errorf("模型地址不正确：%w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}

	resp, err := aiHTTPClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("请求 AI 服务失败：%w（%s）", err, explainAIRequestError(err))
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("读取 AI 响应失败：%w（连接被 AI 服务或代理中断）", err)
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
		return "", fmt.Errorf("解析 AI 响应失败：%w（返回内容不是标准的 OpenAI 响应，可能是代理/网关的错误页）", err)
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
	ctx, finish := a.beginAIRun(termID)
	defer finish()
	return a.aiChatRunCtx(ctx, termID, endpoint, model, key, run, perm, prompt, context, history)
}

// aiRun 记录某个终端当前正在进行的 AI 请求，供 AiStop 取消。
type aiRun struct {
	cancel context.CancelFunc
}

// beginAIRun 为一次 AI 请求注册可取消的上下文；同一终端只保留最新一次请求。
func (a *App) beginAIRun(termID string) (context.Context, func()) {
	termID = strings.TrimSpace(termID)
	ctx, cancel := context.WithCancel(context.Background())
	run := &aiRun{cancel: cancel}
	a.aiMu.Lock()
	if a.aiRuns == nil {
		a.aiRuns = map[string]*aiRun{}
	}
	prev := a.aiRuns[termID]
	a.aiRuns[termID] = run
	a.aiMu.Unlock()
	if prev != nil {
		prev.cancel()
	}
	finish := func() {
		cancel()
		a.aiMu.Lock()
		if a.aiRuns[termID] == run {
			delete(a.aiRuns, termID)
		}
		a.aiMu.Unlock()
	}
	return ctx, finish
}

// AiStop 立刻停止指定终端正在进行的 AI 请求（前端点停止按钮时调用）。
func (a *App) AiStop(termID string) error {
	termID = strings.TrimSpace(termID)
	a.aiMu.Lock()
	run := a.aiRuns[termID]
	a.aiMu.Unlock()
	if run != nil {
		run.cancel()
	}
	return nil
}

const (
	aiMaxRounds          = 8
	aiMaxActionsPerRound = 4
	// 安装软件、拉镜像等命令可能要几分钟，别再 25 秒就掐断
	aiExecTimeout = 300 * time.Second
	// 模型只回计划/进度就停下等用户时，自动催它继续的次数上限（避免死循环）
	aiMaxContinueNudges = 5
)

// aiContinuePrompt 用于模型只回计划/进度就停下的场景：催它直接继续，而不是等用户回复。
const aiContinuePrompt = "你刚才停在计划或进度说明上，但任务清单里还有未完成的步骤。请现在直接继续执行：需要查看或操作就输出 [[exec: ...]] / [[write: ...]] / [[save: ...]] 标记（风险操作后端会自动弹授权框），完成后更新 Todo 并给出最终结论。不要为了确认是否继续而等待用户回复；只有确实缺少只能由用户提供的信息时，才用一句明确的问题结束。不要只回复「继续执行」这类占位文字而没有实际操作或结论。"

// aiContinueStrongPrompt 在模型连续几轮没给出操作（或只回占位文字）时用，要求它要么直接操作要么说明卡点。
const aiContinueStrongPrompt = "你上一条回复只是占位文字，或者没有给出任何操作，任务还没有完成。请不要只回复「继续执行」「好的」「准备继续」这类空话：需要查看或操作就立即输出 [[exec: ...]] / [[write: ...]] / [[save: ...]] 标记（风险操作后端会自动弹授权框）；如果确实无法继续，请明确说明具体缺少什么信息、卡在哪一步，并停止自动继续。"

// aiHasOpenTodo 任务清单里是否还有未完成的步骤。
func aiHasOpenTodo(todos []AITodo) bool {
	for _, t := range todos {
		if t.Status == "doing" || t.Status == "pending" {
			return true
		}
	}
	return false
}

// aiIsTrivialReply 判断回复是不是空白/占位文字（例如模型把「（继续执行）」原样吐回来）。
func aiIsTrivialReply(content string) bool {
	s := strings.TrimSpace(content)
	if s == "" {
		return true
	}
	s = strings.Trim(s, "（）()【】[]<>「」『』。.!！… \t\r\n")
	switch strings.ToLower(s) {
	case "继续执行", "准备继续执行", "继续", "继续处理", "开始执行", "下一步", "好的", "好", "ok", "okay":
		return true
	}
	return false
}

// aiShouldAutoContinue 判断模型只回了计划/进度、没请求操作时，是否应该自动催它继续。
func aiShouldAutoContinue(content string, todos []AITodo, canExec bool) bool {
	if !canExec {
		return false
	}
	if !aiHasOpenTodo(todos) {
		return false
	}
	return !aiWaitingForUser(content)
}

// aiWaitingForUser 判断正文是不是在提问 / 等用户提供信息或确认，或者已经说明被拒绝、只能手动。
func aiWaitingForUser(content string) bool {
	s := strings.ToLower(strings.TrimSpace(content))
	if s == "" {
		return false
	}
	if strings.ContainsAny(s, "?？") {
		return true
	}
	for _, kw := range []string{
		"请提供", "请告诉我", "请把你的", "请给我", "请确认", "请回复", "请选择", "请你手动",
		"需要你", "需要用户", "等你确认", "等你回复", "等待用户", "你希望",
		"手动执行", "已拒绝", "被拒绝", "没有执行", "未执行", "已停止",
	} {
		if strings.Contains(s, kw) {
			return true
		}
	}
	return false
}

// aiChatRun 是 AiChat 的主体（不可取消的包装，测试使用）。
func (a *App) aiChatRun(termID, endpoint, model, key string, run aiExecFunc, permission, prompt, contextText string, history []AIHistoryTurn, fileModes ...string) (AIReply, error) {
	return a.aiChatRunCtx(context.Background(), termID, endpoint, model, key, run, permission, prompt, contextText, history, fileModes...)
}

// aiChatRunCtx 与 aiChatRun 相同，但支持通过 ctx 停止当前处理。
func (a *App) aiChatRunCtx(ctx context.Context, termID, endpoint, model, key string, run aiExecFunc, permission, prompt, contextText string, history []AIHistoryTurn, fileModes ...string) (AIReply, error) {
	perm := normalizePermission(permission)
	canExec := run != nil && perm != permPlan
	fileMode := ""
	if len(fileModes) > 0 {
		fileMode = fileModes[0]
	} else if a.store != nil {
		fileMode = a.store.Settings().AIFileMode
	}
	fileMode = normalizeAIFileMode(fileMode)
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return AIReply{}, fmt.Errorf("请先输入要让 AI 处理的事项")
	}

	userText := "用户事项：\n" + prompt
	if strings.TrimSpace(contextText) != "" {
		userText = "终端上下文：\n" + strings.TrimSpace(contextText) + "\n\n" + userText
	} else {
		userText = "（没有拿到终端上下文）\n\n" + userText
	}

	msgs := []aiMessage{{Role: "system", Content: aiSystemPrompt(perm, canExec, fileMode)}}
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
	var artifacts []AIArtifact
	var todos []AITodo
	lastTodoSig := ""

	stopped := func() (AIReply, error) {
		return AIReply{Content: "已停止当前处理。", Execs: execs, Todos: a.finishAITodo(termID, todos, execs), Artifacts: artifacts}, nil
	}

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
		if ctx.Err() != nil {
			return stopped()
		}
		reply, err := aiComplete(ctx, endpoint, model, key, msgs)
		if err != nil {
			if ctx.Err() != nil {
				return stopped()
			}
			if round > 0 && len(execs) > 0 {
				// 已经有真实执行结果时，别把整段工作丢掉：保留已有结果并说明后续失败
				return AIReply{
					Content:   fmt.Sprintf("前面的操作已经执行，但继续请求模型失败：%s\n\n已执行的操作见下方记录。", err.Error()),
					Execs:     execs,
					Todos:     a.finishAITodo(termID, todos, execs),
					Artifacts: artifacts,
				}, nil
			}
			return AIReply{}, err
		}
		applyTodos(reply)
		clean, actions := parseAIActions(reply)
		if len(actions) == 0 {
			// 模型有时只回一句计划/进度就停下等用户回复，其实任务还没做完。
			// 只要还有没完成的 Todo 且不是在提问/等用户提供信息，就自动催它继续执行。
			for nudge := 0; nudge < aiMaxContinueNudges && aiShouldAutoContinue(clean, todos, canExec); nudge++ {
				if ctx.Err() != nil {
					return stopped()
				}
				trivial := aiIsTrivialReply(clean)
				if !trivial {
					msgs = append(msgs, aiMessage{Role: "assistant", Content: strings.TrimSpace(clean)})
				}
				// 模型只回占位文字时不要把占位文字写回上下文（否则它会继续照抄）；直接催它给真实操作。
				nudgePrompt := aiContinuePrompt
				if trivial || nudge > 0 {
					nudgePrompt = aiContinueStrongPrompt
				}
				msgs = append(msgs, aiMessage{Role: "user", Content: nudgePrompt})
				next, nerr := aiComplete(ctx, endpoint, model, key, msgs)
				if nerr != nil {
					if ctx.Err() != nil {
						return stopped()
					}
					if round > 0 && len(execs) > 0 {
						return AIReply{
							Content:   fmt.Sprintf("前面的操作已经执行，但继续请求模型失败：%s\n\n已执行的操作见下方记录。", nerr.Error()),
							Execs:     execs,
							Todos:     a.finishAITodo(termID, todos, execs),
							Artifacts: artifacts,
						}, nil
					}
					return AIReply{}, nerr
				}
				reply = next
				applyTodos(reply)
				clean, actions = parseAIActions(reply)
				if len(actions) > 0 {
					break
				}
			}
			if len(actions) == 0 {
				if aiIsTrivialReply(clean) {
					switch {
					case canExec && aiHasOpenTodo(todos):
						clean = "AI 连续几次只回复了占位文字，没有给出下一步操作，自动继续已暂停。任务清单里还有未完成的步骤，请再发一条消息让它继续或重试。"
					case strings.TrimSpace(clean) == "" && len(todos) > 0:
						clean = "已更新任务清单。"
					case canExec:
						clean = "AI 没有给出明确结论，请再发一条消息重试。"
					default:
						clean = "AI 没有返回可执行的步骤或结论，请再试一次。"
					}
				}
				return AIReply{Content: clean, Execs: execs, Todos: a.finishAITodo(termID, todos, execs), Artifacts: artifacts}, nil
			}
		}

		assistantContent := clean
		if strings.TrimSpace(assistantContent) == "" {
			labels := make([]string, 0, aiMaxActionsPerRound)
			for _, act := range actions {
				if len(labels) >= aiMaxActionsPerRound {
					break
				}
				labels = append(labels, actionLabel(act))
			}
			assistantContent = "接下来执行这些操作，等待真实结果：" + strings.Join(labels, "；")
			if r := []rune(assistantContent); len(r) > 400 {
				assistantContent = string(r[:400]) + "…"
			}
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
			if run == nil && !p.isLocal {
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
			allow, denyReason := a.askAIExec(ctx, termID, aiTitle(prompt), clean, labels)
			if ctx.Err() != nil {
				return stopped()
			}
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
			if ctx.Err() != nil {
				return stopped()
			}
			p := &plans[i]
			if p.denied != "" {
				reason := p.denied
				execs = append(execs, AIExec{Cmd: p.label, Denied: reason, Kind: p.kind})
				results = append(results, fmt.Sprintf("$ %s\n[未执行] %s", p.label, reason))
				continue
			}
			if p.isLocal {
				a.emitAIExec(p.label)
				art, serr := saveLocalArtifact(p.saveName, p.desc, p.writeBody)
				e := AIExec{Cmd: p.label, Kind: "save"}
				if serr != nil {
					e.Err = serr.Error()
					execs = append(execs, e)
					results = append(results, fmt.Sprintf("$ %s\n[保存失败] %s", p.label, serr.Error()))
				} else {
					artifacts = append(artifacts, art)
					msg := fmt.Sprintf("已保存到本机 %s（%d 字节）", art.Path, art.Size)
					e.Output = msg
					execs = append(execs, e)
					results = append(results, fmt.Sprintf("$ %s\n%s", p.label, msg))
				}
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
					artifacts = append(artifacts, AIArtifact{
						Name:   remoteArtifactName(p.writePath),
						Path:   normalizeWritePath(p.writePath),
						Desc:   p.desc,
						Size:   int64(len(p.writeBody)),
						Remote: true,
					})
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
	reply, err := aiComplete(ctx, endpoint, model, key, msgs)
	if err != nil {
		if ctx.Err() != nil {
			return stopped()
		}
		return AIReply{}, err
	}
	applyTodos(reply)
	clean, _ := parseAIActions(reply)
	if strings.TrimSpace(clean) == "" && len(todos) > 0 {
		clean = "已更新任务清单。"
	}
	if aiIsTrivialReply(clean) {
		switch {
		case aiHasOpenTodo(todos):
			clean = "AI 没有给出最终结论，自动继续已暂停。任务清单里还有未完成的步骤，请再发一条消息让它继续或重试。"
		case canExec:
			clean = "AI 没有给出明确结论，请再发一条消息重试。"
		default:
			clean = "AI 没有返回有效内容，请再试一次。"
		}
	}
	return AIReply{Content: clean, Execs: execs, Todos: a.finishAITodo(termID, todos, execs), Artifacts: artifacts}, nil
}

// finishAITodo 在一次 AI 处理结束时落实 Todo 状态：AI 已经不在处理了，
// 列表里就不能再有「进行中」（否则前端会一直转圈）。
//
// 模型自己已经标成 done / failed / pending 的步骤不动，只处理残留的 doing。
// 残留的 doing 按「这次处理里真实执行过的操作」推算：
//   - 一条操作都没执行（只是给方案、等用户确认、被拒绝、被停止）→ 全部回到 pending
//   - 执行过且有失败的 → 最后一个 doing 对应失败的那条，标 failed；它前面的 doing 标 done
//   - 执行过且都成功   → 最后一个 doing 拿到最后一条操作的结果（done）；前面的 doing 标 done
//
// AI 是按列表顺序往下走的，所以「最后一个进行中」就是刚执行到的那一步，
// 它前面的进行中步骤都已经走过。failed 之后的步骤保持原状。
// 有变化时把最终列表推给前端；无论如何都发 ai:todo-done，让界面知道处理已结束。
func (a *App) finishAITodo(termID string, todos []AITodo, execs []AIExec) []AITodo {
	if len(todos) == 0 {
		return todos
	}
	// 这次处理里真正跑过的操作（被拒绝/没执行的不算）
	ran, failed := 0, 0
	for _, e := range execs {
		if e.Denied != "" {
			continue
		}
		ran++
		if e.Err != "" {
			failed++
		}
	}

	out := make([]AITodo, len(todos))
	copy(out, todos)
	changed := false
	last := -1
	for i := range out {
		if normalizeTodoStatus(out[i].Status) == "doing" {
			last = i
		}
	}
	if last >= 0 && ran > 0 {
		for i := 0; i <= last; i++ {
			if normalizeTodoStatus(out[i].Status) != "doing" {
				continue
			}
			st := "done"
			if i == last && failed > 0 {
				st = "failed"
			}
			out[i].Status = st
			changed = true
		}
	} else if last >= 0 {
		// 没执行任何操作：这些步骤其实还没开始，回到待处理
		for i := range out {
			if normalizeTodoStatus(out[i].Status) != "doing" {
				continue
			}
			out[i].Status = "pending"
			changed = true
		}
	}
	if changed {
		a.emitAITodo(termID, out)
	}
	a.emitAITodoDone(termID)
	return out
}

// emitAITodoDone 告诉前端这次 AI 处理已经结束：界面上的转圈应该停下来，
// 即使 Todo 列表本身没有变化。
func (a *App) emitAITodoDone(termID string) {
	if a.ctx == nil {
		return
	}
	runtime.EventsEmit(a.ctx, "ai:todo-done", AITodoEvent{TermID: termID})
}

// AiTest 用一句最短的问答验证地址、模型和 Key 是否填对。
// 测试连接不无限等：120 秒还没有响应就提示是模型/代理太慢，而不是笼统的请求失败。
func (a *App) AiTest() (string, error) {
	endpoint, model, key, err := a.aiSettings()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	reply, err := aiComplete(ctx, endpoint, model, key, []aiMessage{
		{Role: "user", Content: "只回复 OK 两个字母，不要其他内容。"},
	})
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return "", fmt.Errorf("测试连接超时：120 秒内 AI 服务没有返回（模型或代理响应太慢，请检查 AI 代理状态）")
		}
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
	saveMarkerPattern  = regexp.MustCompile(`(?s)\[\[save:\s*(.+?)\]\]`)
	aiActionPattern    = regexp.MustCompile(`(?s)\[\[(exec|write|save):\s*(.+?)\]\]`)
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

// cleanMarkerResidue 清掉正文里残留的 exec/write/save/todo 标记（含写坏的标记）。
func cleanMarkerResidue(s string) string {
	s = execPattern.ReplaceAllString(s, "")
	s = writeMarkerPattern.ReplaceAllString(s, "")
	s = saveMarkerPattern.ReplaceAllString(s, "")
	s = todoMarkerPattern.ReplaceAllString(s, "")
	lines := strings.Split(s, "\n")
	kept := make([]string, 0, len(lines))
	for _, ln := range lines {
		hadMarker := false
		for _, mk := range []string{"[[exec:", "[[write:", "[[save:", "[[todo:"} {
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
	kind    string // exec / write / save
	cmd     string
	path    string
	desc    string
	body    string
	invalid string
}

// aiPlanned 是分类、校验之后、准备执行的操作。
type aiPlanned struct {
	kind       string // read / edit / risk / invalid
	label      string
	execCmd    string
	isWrite    bool
	isLocal    bool
	writePath  string
	writeBody  string
	saveName   string
	desc       string
	appendMode bool
	denied     string
}

func actionLabel(act aiAction) string {
	if act.kind == "save" {
		name := strings.TrimSpace(act.path)
		if name == "" {
			name = "（未指定文件名）"
		}
		return "生成本机文件 " + name
	}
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

// splitActionArg 把「目标 | 用途描述」拆开；没有竖线时只有目标，描述为空。
func splitActionArg(raw string) (target, desc string) {
	s := strings.TrimSpace(raw)
	if i := strings.IndexAny(s, "|｜"); i >= 0 {
		sepLen := 1
		if strings.HasPrefix(s[i:], "｜") {
			sepLen = len("｜")
		}
		return strings.TrimSpace(s[:i]), strings.TrimSpace(s[i+sepLen:])
	}
	return s, ""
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
		// write / save：跳过标记后面的空白/换行，紧跟一个代码块
		target, desc := splitActionArg(arg)
		j := pos
		for j < len(raw) && (raw[j] == ' ' || raw[j] == '\t' || raw[j] == '\n') {
			j++
		}
		body, blockEnd, ok := parseFenceAt(raw, j)
		if ok {
			actions = append(actions, aiAction{kind: kind, path: target, desc: desc, body: body})
			pos = blockEnd
		} else {
			actions = append(actions, aiAction{kind: kind, path: target, desc: desc, invalid: "写入标记后面缺少完整的代码块"})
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
	if act.kind == "save" {
		rawName := strings.TrimSpace(act.path)
		name, nerr := normalizeLocalArtifactName(rawName)
		label := "生成本机文件 " + name
		if name == "" {
			label = "生成本机文件（未指定文件名）"
		}
		p := aiPlanned{kind: "edit", label: label, isLocal: true, saveName: name, writeBody: act.body, desc: strings.TrimSpace(act.desc)}
		if act.invalid != "" {
			p.kind = "invalid"
			p.denied = act.invalid
			return p
		}
		if nerr != nil {
			p.kind = "invalid"
			p.denied = nerr.Error()
			return p
		}
		return p
	}
	if act.kind == "write" {
		path := strings.TrimSpace(act.path)
		label := "写入文件 " + path
		if path == "" {
			label = "写入文件（未指定路径）"
		}
		p := aiPlanned{kind: "edit", label: label, isWrite: true, writePath: path, writeBody: act.body, desc: strings.TrimSpace(act.desc)}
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

	// 编辑类：新建/写入/复制文件、sed -i 等，默认自动接收编辑；
	// 只有涉及敏感文件或系统关键路径时才升级为 risk
	if editHeads[head] || (head == "sed" && hasInPlace(args)) {
		if r := sensitiveTokenReason(words); r != "" {
			return aiCmdClass{kind: "risk", reason: r}
		}
		if r := editTokenRisk(words); r != "" {
			return aiCmdClass{kind: "risk", reason: r}
		}
		return aiCmdClass{kind: "edit"}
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

	if reason := readOnlyWords(words); reason != "" {
		return aiCmdClass{kind: "risk", reason: reason}
	}
	return aiCmdClass{kind: "read"}
}

// readDollarSubst 从 s[i] == '$'、s[i+1] == '(' 开始读取 $(...) 内部命令。
func readDollarSubst(s string, i int) (string, int, bool) {
	start := i + 2
	depth := 1
	j := start
	for j < len(s) {
		c := s[j]
		switch c {
		case '\\':
			j += 2
		case '\'':
			j++
			for j < len(s) && s[j] != '\'' {
				j++
			}
			if j < len(s) {
				j++
			}
		case '"':
			j++
			for j < len(s) && s[j] != '"' {
				if s[j] == '\\' && j+1 < len(s) {
					j += 2
					continue
				}
				j++
			}
			if j < len(s) {
				j++
			}
		case '(':
			depth++
			j++
		case ')':
			depth--
			j++
			if depth == 0 {
				return s[start : j-1], j, true
			}
		default:
			j++
		}
	}
	return "", len(s), false
}

// readBacktickSubst 从 s[i] == '`' 开始读取 `...` 内部命令。
func readBacktickSubst(s string, i int) (string, int, bool) {
	start := i + 1
	j := start
	for j < len(s) {
		if s[j] == '\\' && j+1 < len(s) {
			j += 2
			continue
		}
		if s[j] == '`' {
			return s[start:j], j + 1, true
		}
		j++
	}
	return "", len(s), false
}

// splitCommandSubstitutions 把 $(...) 和 `...` 命令替换换成占位词并收集内部命令，
// 以便递归校验；进程替换 <(...) / >(...) 仍直接按风险处理。
func splitCommandSubstitutions(s string) (string, []string, string) {
	var out strings.Builder
	var subs []string
	i := 0
	n := len(s)
	for i < n {
		c := s[i]
		switch c {
		case '\\':
			out.WriteByte(c)
			i++
			if i < n {
				out.WriteByte(s[i])
				i++
			}
		case '\'':
			out.WriteByte(c)
			i++
			for i < n && s[i] != '\'' {
				out.WriteByte(s[i])
				i++
			}
			if i < n {
				out.WriteByte(s[i])
				i++
			}
		case '"':
			out.WriteByte(c)
			i++
			for i < n && s[i] != '"' {
				if s[i] == '\\' && i+1 < n {
					out.WriteByte(s[i])
					out.WriteByte(s[i+1])
					i += 2
					continue
				}
				if s[i] == '`' {
					inner, next, ok := readBacktickSubst(s, i)
					if !ok {
						return "", nil, "包含未闭合的命令替换"
					}
					subs = append(subs, inner)
					out.WriteString("__subst__")
					i = next
					continue
				}
				if s[i] == '$' && i+1 < n && s[i+1] == '(' {
					inner, next, ok := readDollarSubst(s, i)
					if !ok {
						return "", nil, "包含未闭合的命令替换"
					}
					subs = append(subs, inner)
					out.WriteString("__subst__")
					i = next
					continue
				}
				out.WriteByte(s[i])
				i++
			}
			if i < n {
				out.WriteByte(s[i])
				i++
			}
		case '`':
			inner, next, ok := readBacktickSubst(s, i)
			if !ok {
				return "", nil, "包含未闭合的命令替换"
			}
			subs = append(subs, inner)
			out.WriteString("__subst__")
			i = next
		case '$':
			if i+1 < n && s[i+1] == '(' {
				inner, next, ok := readDollarSubst(s, i)
				if !ok {
					return "", nil, "包含未闭合的命令替换"
				}
				subs = append(subs, inner)
				out.WriteString("__subst__")
				i = next
				continue
			}
			out.WriteByte(c)
			i++
		case '>', '<':
			if i+1 < n && s[i+1] == '(' {
				return "", nil, "包含进程替换"
			}
			out.WriteByte(c)
			i++
		default:
			out.WriteByte(c)
			i++
		}
	}
	return out.String(), subs, ""
}

// classifyCommand 把命令分成 read（查看）/ edit（编辑）/ risk（删除或修改类风险操作）。
func classifyCommand(cmd string) aiCmdClass {
	return classifyCommandDepth(cmd, 0)
}

func classifyCommandDepth(cmd string, depth int) aiCmdClass {
	c := strings.TrimSpace(cmd)
	if c == "" {
		return aiCmdClass{kind: "invalid", reason: "空命令"}
	}
	if len(c) > 8000 {
		return aiCmdClass{kind: "risk", reason: "命令太长"}
	}
	if depth > 6 {
		return aiCmdClass{kind: "risk", reason: "命令替换嵌套过深"}
	}
	scan := stripHeredocs(c)
	scan, subs, subErr := splitCommandSubstitutions(scan)
	if subErr != "" {
		return aiCmdClass{kind: "risk", reason: subErr}
	}
	for _, sub := range subs {
		if strings.TrimSpace(sub) == "" {
			return aiCmdClass{kind: "risk", reason: "命令替换内容为空"}
		}
		cl := classifyCommandDepth(sub, depth+1)
		if cl.kind != "read" {
			reason := cl.reason
			if reason == "" {
				reason = "包含写入或修改操作"
			}
			return aiCmdClass{kind: "risk", reason: "命令替换中包含需要确认的操作：" + reason}
		}
	}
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

// ============ 命令分类表（维护入口） ============
//
// 分类规则按下面的表查：
//   editHeads        只修改普通文件的命令，默认自动接收编辑（写系统关键文件/敏感文件才升级为 risk）
//   riskHeads        真正有风险的命令 -> 原因，命中即归为 risk（默认 auto 下会申请授权）
//   riskPrefixes     带前缀的风险命令（如 mkfs.ext4、python3.11）
//   versionOnlyHeads 解释器/运行环境：只有纯版本/帮助查询放行，其余按风险处理
//   readOnlyGuards   需要按子命令/参数校验的查看类命令 -> 校验函数（返回空串放行，否则是原因）
//   readOnlyHeads    参数无副作用的纯查看/版本命令，直接放行
//
// 伪风险写法（如 2>&1、>&2、>&-、2>/dev/null、&>/dev/null）在 classifySegment 里按描述符
// 复制或丢弃处理，不会升级为 edit/risk，也不需要在表里额外维护。
// 不在任何表里的命令默认按 risk 处理，宁可多问一次。

var editHeads = map[string]bool{
	"mkdir": true, "touch": true, "cp": true, "ln": true, "tee": true, "install": true,
}

// 真正有风险、必须申请授权的命令。新增危险命令时直接在这里加一行。
var riskHeads = map[string]string{
	// 提权 / 切换身份 / 进入其它环境
	"sudo": "涉及提权执行，需要确认", "su": "涉及提权或切换用户，需要确认",
	"doas": "涉及提权执行，需要确认", "pkexec": "涉及提权执行，需要确认",
	"chroot": "会切换根环境执行命令，需要确认", "nsenter": "会进入其它命名空间执行命令，需要确认",
	"unshare": "会创建新的命名空间执行命令，需要确认",
	// 解释器 / 包装执行（纯版本查询由 versionOnlyHeads 放行）
	"sh": "会执行任意代码，需要确认", "bash": "会执行任意代码，需要确认",
	"zsh": "会执行任意代码，需要确认", "dash": "会执行任意代码，需要确认",
	"ksh": "会执行任意代码，需要确认", "fish": "会执行任意代码，需要确认",
	"csh": "会执行任意代码，需要确认", "tcsh": "会执行任意代码，需要确认",
	"python": "会执行任意代码，需要确认", "python2": "会执行任意代码，需要确认",
	"python3": "会执行任意代码，需要确认", "perl": "会执行任意代码，需要确认",
	"ruby": "会执行任意代码，需要确认", "node": "会执行任意代码，需要确认",
	"nodejs": "会执行任意代码，需要确认", "php": "会执行任意代码，需要确认",
	"lua": "会执行任意代码，需要确认", "env": "会包装并执行任意命令，需要确认",
	"xargs": "会把输入当作命令执行，需要确认", "eval": "会执行拼接出来的命令，需要确认",
	"exec": "会用新命令替换当前进程，需要确认", "nohup": "会后台执行命令，需要确认",
	"watch": "会反复执行命令，需要确认", "timeout": "会包装执行命令，需要确认",
	"setsid": "会脱离会话执行命令，需要确认", "script": "会记录交互终端并执行命令，需要确认",
	"expect": "会执行交互脚本，需要确认",
	// 删除 / 覆盖 / 磁盘与文件系统
	"rm": "会删除文件，需要确认", "rmdir": "会删除目录，需要确认",
	"unlink": "会删除文件，需要确认", "mv": "会移动或覆盖文件，需要确认",
	"dd": "会底层写入数据，需要确认", "shred": "会擦除文件，需要确认",
	"truncate": "会截断文件，需要确认", "wipefs": "会清除文件系统签名，需要确认",
	"mkfs": "会格式化文件系统，需要确认", "fdisk": "会修改分区表，需要确认",
	"parted": "会修改分区表，需要确认", "sfdisk": "会修改分区表，需要确认",
	"gdisk": "会修改分区表，需要确认", "sgdisk": "会修改分区表，需要确认",
	"fsck": "会检查并可能修复文件系统，需要确认", "umount": "会卸载文件系统，需要确认",
	"swapon": "会启用交换分区，需要确认", "swapoff": "会关闭交换分区，需要确认",
	// 权限 / 属主 / 安全属性
	"chmod": "会修改文件权限，需要确认", "chown": "会修改文件属主，需要确认",
	"chgrp": "会修改文件属组，需要确认", "setfacl": "会修改访问控制列表，需要确认",
	"setcap": "会修改程序能力，需要确认", "chattr": "会修改文件属性，需要确认",
	// 进程 / 服务 / 关机重启 / 内核
	"kill": "会结束进程，需要确认", "killall": "会结束进程，需要确认",
	"pkill": "会结束进程，需要确认", "xkill": "会结束进程，需要确认",
	"shutdown": "会关机或重启，需要确认", "reboot": "会重启系统，需要确认",
	"halt": "会关闭系统，需要确认", "poweroff": "会关闭系统，需要确认",
	"init": "会切换系统运行级别，需要确认", "telinit": "会切换系统运行级别，需要确认",
	"modprobe": "会加载/卸载内核模块，需要确认", "insmod": "会加载内核模块，需要确认",
	"rmmod": "会卸载内核模块，需要确认", "sysctl": "会修改内核参数，需要确认",
	"systemd-run": "会创建并启动临时服务，需要确认",
	"update-grub": "会更新启动引导配置，需要确认", "grub-install": "会写入启动引导，需要确认",
	// 用户 / 组
	"useradd": "会新增用户，需要确认", "usermod": "会修改用户，需要确认",
	"userdel": "会删除用户，需要确认", "groupadd": "会新增用户组，需要确认",
	"groupmod": "会修改用户组，需要确认", "groupdel": "会删除用户组，需要确认",
	"passwd": "会修改密码，需要确认", "chpasswd": "会修改密码，需要确认",
	"gpasswd": "会修改用户组密码/成员，需要确认", "visudo": "会修改 sudoers，需要确认",
	// 远程 / 网络配置 / 传输
	"ssh": "会远程登录或执行命令，需要确认", "scp": "会远程传输文件，需要确认",
	"sftp": "会远程传输文件，需要确认", "rsync": "会同步或覆盖文件，需要确认",
	"nc": "会建立网络连接，需要确认", "netcat": "会建立网络连接，需要确认",
	"ncat": "会建立网络连接，需要确认", "socat": "会建立网络转发，需要确认",
	"nft": "会修改防火墙规则，需要确认", "ifconfig": "会修改网卡配置，需要确认",
	"route": "会修改路由表，需要确认",
	// 下载 / 定时 / 其它
	"wget": "wget 会下载并写文件，需要确认", "at": "会创建定时任务，需要确认",
	"batch": "会创建定时任务，需要确认",
}

// 带前缀的风险命令（如 mkfs.ext4、python3.11）。
var riskPrefixes = map[string]string{
	"mkfs.":    "会格式化文件系统，需要确认",
	"python3.": "会执行任意代码，需要确认",
	"python2.": "会执行任意代码，需要确认",
}

// 解释器/运行环境：只允许纯版本/帮助查询，其它参数（-c、脚本、-jar 等）走风险表。
var versionOnlyHeads = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true, "fish": true,
	"csh": true, "tcsh": true, "python": true, "python2": true, "python3": true,
	"perl": true, "ruby": true, "node": true, "nodejs": true, "php": true, "lua": true,
}

// 参数无副作用的纯查看/版本命令（有参数约束的命令放 readOnlyGuards）。
var readOnlyHeads = map[string]bool{
	"cat": true, "head": true, "tail": true, "less": true, "more": true, "ls": true,
	"stat": true, "du": true, "df": true, "free": true, "uptime": true,
	"uname": true, "id": true, "whoami": true, "who": true, "w": true,
	"last": true, "lastb": true, "cal": true, "ps": true, "ss": true, "netstat": true,
	"nproc": true, "lscpu": true, "lspci": true, "lsusb": true, "lsblk": true, "blkid": true,
	"lsmod": true, "dmesg": true, "grep": true, "egrep": true, "fgrep": true, "wc": true,
	"cut": true, "paste": true, "column": true, "rev": true, "tr": true,
	"basename": true, "dirname": true, "realpath": true, "readlink": true,
	"md5sum": true, "sha1sum": true, "sha256sum": true, "sha512sum": true, "cksum": true,
	"base64": true, "getent": true, "dig": true, "nslookup": true, "ping": true,
	"traceroute": true, "systemd-analyze": true, "lsattr": true,
	"cd": true, "pwd": true, "echo": true, "printf": true, "true": true, "false": true,
	"test": true, "[": true, "sleep": true, "which": true, "type": true, "whereis": true,
	"jq": true, "diff": true, "cmp": true, "comm": true, "strings": true, "od": true,
	"hexdump": true, "nl": true, "fold": true, "fmt": true, "expand": true, "unexpand": true,
	"seq": true, "lsb_release": true, "arch": true, "pidof": true, "pgrep": true,
	"pstree": true, "vmstat": true, "iostat": true, "mpstat": true, "lsns": true,
	"findmnt": true, "lslocks": true, "getenforce": true, "sestatus": true,
	"groups": true, "users": true, "logname": true, "tty": true,
}

// 需要按子命令/参数校验的查看类命令，校验函数返回空串放行，否则返回拒绝原因。
var readOnlyGuards = map[string]func(args []string) string{
	"systemctl":    guardSystemctl,
	"service":      guardService,
	"journalctl":   guardJournalctl,
	"docker":       guardContainer("docker"),
	"podman":       guardContainer("podman"),
	"nginx":        guardNginx,
	"openssl":      guardOpenssl,
	"curl":         guardCurl,
	"find":         guardFind,
	"certbot":      guardCertbot,
	"ip":           guardIP,
	"hostnamectl":  guardHostnamectl,
	"timedatectl":  guardTimedatectl,
	"hostname":     guardHostname,
	"date":         guardDate,
	"mount":        guardMount,
	"crontab":      guardCrontab,
	"getfacl":      guardGetfacl,
	"sed":          guardSed,
	"awk":          guardAwk,
	"gawk":         guardAwk,
	"mawk":         guardAwk,
	"apt":          packageGuard("apt"),
	"apt-get":      packageGuard("apt-get"),
	"yum":          packageGuard("yum"),
	"dnf":          packageGuard("dnf"),
	"apk":          packageGuard("apk"),
	"zypper":       packageGuard("zypper"),
	"pacman":       packageGuard("pacman"),
	"pip":          packageGuard("pip"),
	"pip3":         packageGuard("pip3"),
	"npm":          packageGuard("npm"),
	"yarn":         packageGuard("yarn"),
	"pnpm":         packageGuard("pnpm"),
	"gem":          packageGuard("gem"),
	"composer":     packageGuard("composer"),
	"snap":         packageGuard("snap"),
	"flatpak":      packageGuard("flatpak"),
	"dpkg":         guardDpkg,
	"rpm":          guardRpm,
	"apt-cache":    func(args []string) string { return "" },
	"firewall-cmd": guardFirewallCmd,
	"ufw":          guardUfw,
	"iptables":     guardIptables("iptables"),
	"ip6tables":    guardIptables("ip6tables"),
	"git":          guardGit,
	"kubectl":      guardKubectl,
	"java":         versionGuard("java", "-version", "--version", "-showversion", "-help", "-h", "--help"),
	"javac":        versionGuard("javac", "-version", "--version", "-help", "--help"),
	"mvn":          versionGuard("mvn", "-version", "--version", "-v"),
	"gradle":       versionGuard("gradle", "-version", "--version", "-v"),
	"go":           guardGo,
	"dotnet":       guardDotnet,
	"sar":          guardSar,
	"command":      guardCommand,
	"sort":         guardSort,
	"uniq":         guardUniq,
	"tree":         guardTree,
	"iconv":        guardIconv,
	"file":         guardFile,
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

// isVersionOnlyHead 判断命令是否属于「只允许纯版本/帮助查询」的运行环境。
func isVersionOnlyHead(head string) bool {
	if versionOnlyHeads[head] {
		return true
	}
	return strings.HasPrefix(head, "python3.") || strings.HasPrefix(head, "python2.")
}

// isVersionOnlyArgs 判断参数是否只是一次纯版本/帮助查询（java -version、python --version、node -v 等）。
func isVersionOnlyArgs(head string, args []string) bool {
	if len(args) == 0 {
		return false
	}
	for _, a := range args {
		if a == "-v" && (head == "node" || head == "nodejs") {
			continue
		}
		switch a {
		case "-version", "--version", "-V", "version", "--help", "-help", "help":
		default:
			return false
		}
	}
	return true
}

// riskCommandReason 查风险表，命中返回原因；否则返回空串。
func riskCommandReason(head string) string {
	if reason, ok := riskHeads[head]; ok {
		return reason
	}
	for prefix, reason := range riskPrefixes {
		if strings.HasPrefix(head, prefix) {
			return reason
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

	// 纯版本/帮助查询（java -version、python --version、node -v）属于可控只读
	if isVersionOnlyHead(head) && isVersionOnlyArgs(head, args) {
		return ""
	}
	if reason := riskCommandReason(head); reason != "" {
		return reason
	}
	if guard, ok := readOnlyGuards[head]; ok {
		if reason := guard(args); reason != "" {
			return reason
		}
	} else if !readOnlyHeads[head] {
		return "「" + head + "」不在可控命令表中，需要确认"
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

/* ---------------- 只读命令参数校验（readOnlyGuards 的实现） ---------------- */

func guardSystemctl(args []string) string {
	if len(args) == 0 {
		return "systemctl 需要子命令"
	}
	if !inList(args[0], "status", "is-active", "is-enabled", "is-failed", "show",
		"list-units", "list-unit-files", "list-timers", "list-sockets", "cat", "help") {
		return "systemctl 只允许查看状态（重启/停止/启用等请手动执行）"
	}
	return ""
}

func guardService(args []string) string {
	if len(args) < 2 || args[1] != "status" {
		return "service 只允许查看 status"
	}
	return ""
}

func guardJournalctl(args []string) string {
	for _, a := range args {
		if strings.HasPrefix(a, "--vacuum") || strings.HasPrefix(a, "--rotate") ||
			strings.HasPrefix(a, "--flush") || strings.HasPrefix(a, "--sync") {
			return "journalctl 只允许查看日志"
		}
	}
	return ""
}

func guardContainer(name string) func(args []string) string {
	return func(args []string) string {
		if len(args) == 0 {
			return name + " 需要子命令"
		}
		sub := args[0]
		if inList(sub, "container", "image", "volume", "network", "compose") {
			if len(args) < 2 {
				return name + " 需要子命令"
			}
			sub = args[1]
		}
		if sub == "system" {
			if len(args) >= 2 && inList(args[1], "df", "info", "events") {
				return ""
			}
			return name + " system 只允许查看 df/info/events"
		}
		if !inList(sub, "ps", "ls", "list", "images", "logs", "inspect", "version",
			"info", "top", "port", "df", "du", "events", "diff", "history", "stats") {
			return name + " 只允许查看"
		}
		return ""
	}
}

func guardNginx(args []string) string {
	if len(args) == 0 {
		return "nginx 只允许 -t/-T/-v"
	}
	for _, a := range args {
		if !inList(a, "-t", "-T", "-v", "-V") {
			return "nginx 只允许 -t/-T/-v/-V 检查配置"
		}
	}
	return ""
}

func guardOpenssl(args []string) string {
	if len(args) == 0 || !inList(args[0], "x509", "version", "s_client", "ciphers", "verify", "list") {
		return "openssl 只允许查看证书/版本"
	}
	for _, a := range args {
		if inList(a, "-out", "-keyout", "-signkey", "-CAcreateserial", "-extfile") {
			return "openssl 不允许写文件"
		}
	}
	return ""
}

func guardCurl(args []string) string {
	for _, a := range args {
		if inList(a, "-X", "--request", "-d", "--data", "--data-raw", "--data-binary",
			"--data-urlencode", "--json", "-o", "--output", "-O", "--remote-name",
			"--remote-name-all", "-J", "--remote-header-name", "-T", "--upload-file",
			"-F", "--form", "-c", "--cookie-jar", "-K", "--config") {
			return "curl 只允许查看响应（不允许发数据/写文件）"
		}
	}
	return ""
}

func guardFind(args []string) string {
	for _, a := range args {
		if inList(a, "-delete", "-exec", "-execdir", "-ok", "-okdir", "-fprint", "-fprintf", "-fls") {
			return "find 只允许查找，不允许 -delete/-exec"
		}
	}
	return ""
}

func guardCertbot(args []string) string {
	if len(args) == 0 || !inList(args[0], "certificates") {
		return "certbot 只允许查看 certificates"
	}
	return ""
}

func guardIP(args []string) string {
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
	return ""
}

func guardHostnamectl(args []string) string {
	if len(args) > 0 && !inList(args[0], "status", "show") {
		return "hostnamectl 只允许查看状态"
	}
	return ""
}

func guardTimedatectl(args []string) string {
	if len(args) > 0 && !inList(args[0], "status", "show", "list-timezones") {
		return "timedatectl 只允许查看时间状态"
	}
	return ""
}

func guardHostname(args []string) string {
	for _, a := range args {
		switch a {
		case "-s", "--short", "-f", "--fqdn", "--long", "-i", "--ip-address",
			"-I", "--all-ip-addresses", "-d", "--domain", "-A", "--all-fqdns",
			"-y", "--yp", "--nis", "-a", "--alias":
		default:
			return "hostname 只允许查看，不允许修改主机名"
		}
	}
	return ""
}

func guardDate(args []string) string {
	for _, a := range args {
		if a == "-s" || strings.HasPrefix(a, "--set") {
			return "date 只允许查看时间，不允许修改"
		}
	}
	return ""
}

func guardMount(args []string) string {
	for _, a := range args {
		if a == "-a" || a == "--all" || strings.Contains(a, "remount") || strings.HasPrefix(a, "/") {
			return "mount 只允许查看挂载表"
		}
	}
	return ""
}

func guardCrontab(args []string) string {
	if len(args) == 0 || !inList(args[0], "-l") {
		return "crontab 只允许 -l"
	}
	return ""
}

func guardGetfacl(args []string) string {
	for _, a := range args {
		if inList(a, "-m", "--modify", "-x", "--remove") {
			return "getfacl 只允许查看"
		}
	}
	return ""
}

func guardSed(args []string) string {
	for _, a := range args {
		if a == "-i" || strings.HasPrefix(a, "-i") || a == "--in-place" || strings.HasPrefix(a, "--in-place=") {
			return "sed 只允许查看，不允许 -i 原地修改"
		}
	}
	return ""
}

func guardAwk(args []string) string {
	for _, a := range args {
		if strings.Contains(a, "system(") || strings.Contains(a, "|") || strings.Contains(a, "getline") {
			return "awk 只允许简单文本处理"
		}
	}
	return ""
}

func packageGuard(name string) func(args []string) string {
	return func(args []string) string {
		if len(args) == 0 {
			return name + " 需要子命令"
		}
		// 仅查版本（npm -v、pip --version 等）属于可控只读
		if len(args) == 1 && inList(args[0], "-v", "-V", "--version", "-version", "version") {
			return ""
		}
		sub := firstNonFlag(args)
		if !inList(sub, "list", "search", "show", "policy", "info", "depends", "rdepends",
			"madison", "version", "help", "query") {
			return "包管理命令只允许查看（安装/卸载/升级请先确认）"
		}
		return ""
	}
}

func guardDpkg(args []string) string {
	if len(args) == 0 {
		return "dpkg 只允许查询"
	}
	a := args[0]
	if inList(a, "-l", "--list", "-s", "--status", "-L", "-S", "--get-selections") ||
		strings.HasPrefix(a, "--list") || strings.HasPrefix(a, "--status") ||
		strings.HasPrefix(a, "-l") || strings.HasPrefix(a, "-s") ||
		strings.HasPrefix(a, "-L") || strings.HasPrefix(a, "-S") {
		return ""
	}
	return "dpkg 只允许查询"
}

func guardRpm(args []string) string {
	if len(args) == 0 {
		return "rpm 只允许查询"
	}
	a := args[0]
	if inList(a, "-qa", "-q", "-qi", "-ql", "-qf", "-qR", "--query", "-V", "--verify") ||
		strings.HasPrefix(a, "-q") || strings.HasPrefix(a, "--query") ||
		strings.HasPrefix(a, "--verify") || strings.HasPrefix(a, "-V") {
		return ""
	}
	return "rpm 只允许查询"
}

func guardFirewallCmd(args []string) string {
	if len(args) == 0 {
		return "firewall-cmd 只允许查询规则"
	}
	for _, a := range args {
		if strings.HasPrefix(a, "--zone=") || strings.HasPrefix(a, "--list-") ||
			strings.HasPrefix(a, "--get-") || strings.HasPrefix(a, "--query-") ||
			strings.HasPrefix(a, "--info-") || a == "--state" || a == "--permanent" {
			continue
		}
		return "firewall-cmd 只允许查看规则（新增/删除/重载请先确认）"
	}
	return ""
}

func guardUfw(args []string) string {
	if len(args) == 0 {
		return "ufw 只允许查看 status"
	}
	if inList(args[0], "status", "version", "--version") {
		return ""
	}
	return "ufw 只允许查看状态（启用/放行/删除规则请先确认）"
}

func guardIptables(name string) func(args []string) string {
	return func(args []string) string {
		if len(args) == 0 {
			return name + " 只允许查看规则（-L/-S）"
		}
		hasList := false
		for _, a := range args {
			if inList(a, "-A", "-I", "-D", "-R", "-F", "-X", "-P", "-N", "-E", "-Z",
				"--append", "--insert", "--delete", "--flush", "--policy",
				"--new-chain", "--delete-chain", "--zero") ||
				strings.HasPrefix(a, "--append") || strings.HasPrefix(a, "--insert") ||
				strings.HasPrefix(a, "--delete") || strings.HasPrefix(a, "--flush") ||
				strings.HasPrefix(a, "--new-chain") || strings.HasPrefix(a, "--policy") ||
				strings.HasPrefix(a, "--zero") {
				return name + " 只允许查看规则（不允许修改/清空）"
			}
			if inList(a, "-L", "--list", "-S", "--list-rules") ||
				(strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.ContainsAny(a[1:], "LS")) {
				hasList = true
			}
		}
		if !hasList {
			return name + " 只允许查看规则（-L/-S）"
		}
		return ""
	}
}

func guardGo(args []string) string {
	if len(args) == 0 {
		return "go 只允许查看（version/env/doc/list），构建/运行需要确认"
	}
	switch args[0] {
	case "version", "help", "doc":
		return ""
	case "env":
		for _, a := range args[1:] {
			if a == "-w" || a == "-u" {
				return "go env 不允许 -w/-u 修改配置"
			}
		}
		return ""
	case "list":
		for _, a := range args[1:] {
			if strings.HasPrefix(a, "-") && !inList(a, "-m", "-f", "-json", "-deps", "-e", "-u", "-versions") {
				return "go list 只允许查看"
			}
		}
		return ""
	default:
		return "go 只允许查看（version/env/doc/list），构建/运行需要确认"
	}
}

// guardSar：sar 只允许查看系统活动；-o/--output 会把数据写文件，按风险处理。
func guardSar(args []string) string {
	if len(args) == 0 {
		return "sar 只允许查看（如 sar -q）"
	}
	for _, a := range args {
		if a == "--output" || strings.HasPrefix(a, "--output=") ||
			(a == "-o" || (strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.ContainsRune(a[1:], 'o'))) {
			return "sar 只允许查看，不允许 -o 写文件"
		}
	}
	return ""
}

// guardCommand：command -v/-V 只查询命令路径；其它形式会执行后续命令，按风险处理。
func guardCommand(args []string) string {
	if len(args) == 0 {
		return "command 需要参数"
	}
	if inList(args[0], "-v", "-V") {
		return ""
	}
	return "command 会执行后续命令，需要确认"
}

func guardDotnet(args []string) string {
	if len(args) == 0 {
		return "dotnet 只允许查看版本/信息，运行/构建需要确认"
	}
	for _, a := range args {
		if !inList(a, "--info", "--version", "--list-sdks", "--list-runtimes", "--help", "-h") {
			return "dotnet 只允许查看版本/信息，运行/构建需要确认"
		}
	}
	return ""
}

func guardSort(args []string) string {
	for _, a := range args {
		if a == "-o" || a == "--output" || strings.HasPrefix(a, "--output=") ||
			a == "-T" || a == "--temporary-directory" || strings.HasPrefix(a, "--temporary-directory=") ||
			strings.HasPrefix(a, "--compress-program") {
			return "sort 只允许查看，不允许 -o/--output 写文件"
		}
	}
	return ""
}

func guardUniq(args []string) string {
	// uniq 的第二个位置参数是输出文件，只允许读取单个输入
	operands := 0
	for _, a := range args {
		if !strings.HasPrefix(a, "-") {
			operands++
		}
	}
	if operands > 1 {
		return "uniq 只允许查看，不允许写输出文件"
	}
	return ""
}

func guardTree(args []string) string {
	for _, a := range args {
		if a == "-o" || strings.HasPrefix(a, "--output") {
			return "tree 只允许查看，不允许 -o 写文件"
		}
	}
	return ""
}

func guardIconv(args []string) string {
	for _, a := range args {
		if a == "-o" || strings.HasPrefix(a, "--output") {
			return "iconv 只允许查看，不允许 -o 写文件"
		}
	}
	return ""
}

func guardFile(args []string) string {
	for _, a := range args {
		if a == "-C" || a == "--compile" {
			return "file 只允许查看，不允许 -C 写文件"
		}
	}
	return ""
}

func versionGuard(name string, flags ...string) func(args []string) string {
	return func(args []string) string {
		if len(args) == 0 {
			return name + " 只允许查看版本/帮助（执行或构建程序需要确认）"
		}
		for _, a := range args {
			if !inList(a, flags...) {
				return name + " 只允许查看版本/帮助（执行或构建程序需要确认）"
			}
		}
		return ""
	}
}

func guardGit(args []string) string {
	const deny = "git 只允许查看（status/log/diff/show 等），修改/提交/推送需要确认"
	i := 0
	for i < len(args) {
		a := args[i]
		switch {
		case a == "--no-pager" || a == "--no-color" || a == "-p" || a == "--paginate":
			i++
		case a == "-C" || a == "-c" || a == "--git-dir" || a == "--work-tree":
			i += 2
		case strings.HasPrefix(a, "--git-dir=") || strings.HasPrefix(a, "--work-tree=") ||
			strings.HasPrefix(a, "--namespace="):
			i++
		default:
			goto subFound
		}
	}
subFound:
	if i >= len(args) {
		return deny
	}
	sub := args[i]
	rest := args[i+1:]
	switch sub {
	case "status", "log", "diff", "show", "rev-parse", "describe", "blame",
		"ls-files", "ls-remote", "cat-file", "grep", "show-ref", "shortlog",
		"whatchanged", "name-rev", "merge-base", "rev-list", "check-ignore", "count-objects":
		return ""
	case "branch":
		for _, a := range rest {
			if inList(a, "-d", "-D", "-m", "-M", "-c", "-C", "-f", "--delete", "--move",
				"--copy", "--force", "--set-upstream-to", "-u", "--unset-upstream", "--edit-description") {
				return deny
			}
		}
		return ""
	case "remote":
		for _, a := range rest {
			if a == "-v" || a == "--verbose" || a == "show" || a == "get-url" || strings.HasPrefix(a, "-") {
				continue
			}
			return "git remote 只允许查看（-v/show/get-url）"
		}
		return ""
	case "tag":
		listed := false
		for _, a := range rest {
			if a == "-l" || a == "--list" || a == "-n" || strings.HasPrefix(a, "-n") ||
				strings.HasPrefix(a, "--sort") || strings.HasPrefix(a, "--contains") ||
				strings.HasPrefix(a, "--points-at") || strings.HasPrefix(a, "--merged") ||
				strings.HasPrefix(a, "--no-merged") || strings.HasPrefix(a, "--format") ||
				strings.HasPrefix(a, "--exclude") {
				if a == "-l" || a == "--list" || a == "-n" || strings.HasPrefix(a, "-n") {
					listed = true
				}
				continue
			}
			if !listed {
				return "git tag 只允许查看（-l/--list）"
			}
		}
		if len(rest) == 0 || !listed {
			return "git tag 只允许查看（-l/--list）"
		}
		return ""
	case "config":
		readFlag := false
		keys := 0
		for _, a := range rest {
			if a == "-l" || a == "--list" || a == "--get" || a == "--get-all" || a == "--get-regexp" {
				readFlag = true
				continue
			}
			if inList(a, "--show-origin", "--show-scope", "--null", "-z", "--global", "--system", "--local", "--worktree") {
				continue
			}
			if strings.HasPrefix(a, "--unset") || strings.HasPrefix(a, "--add") ||
				strings.HasPrefix(a, "--replace-all") || strings.HasPrefix(a, "--remove-section") ||
				strings.HasPrefix(a, "--rename-section") || a == "-e" || a == "--edit" {
				return deny
			}
			if strings.HasPrefix(a, "-") {
				return deny
			}
			keys++
		}
		if !readFlag || keys > 1 {
			return deny
		}
		return ""
	case "reflog":
		if len(rest) == 0 || rest[0] == "show" {
			return ""
		}
		return deny
	case "stash":
		if len(rest) > 0 && inList(rest[0], "list", "show") {
			return ""
		}
		return deny
	default:
		return deny
	}
}

func kubectlSubcommand(args []string) (string, []string) {
	valueFlags := map[string]bool{
		"-n": true, "--namespace": true, "--context": true, "--kubeconfig": true,
		"--cluster": true, "--user": true, "-l": true, "--selector": true,
		"-o": true, "--output": true, "-c": true, "--container": true,
		"--since": true, "--tail": true, "-f": true, "--filename": true,
		"--field-selector": true,
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") {
			if valueFlags[a] {
				i++
			}
			continue
		}
		return a, args[i+1:]
	}
	return "", nil
}

func guardKubectl(args []string) string {
	sub, rest := kubectlSubcommand(args)
	deny := "kubectl 只允许查看（get/describe/logs/top 等），修改集群资源需要确认"
	switch sub {
	case "get", "describe", "logs", "version", "cluster-info", "top", "explain",
		"api-resources", "api-versions", "diff":
		return ""
	case "auth":
		if len(rest) > 0 && rest[0] == "can-i" {
			return ""
		}
		return deny
	case "config":
		if len(rest) > 0 && inList(rest[0], "view", "get-contexts", "current-context",
			"get-clusters", "get-users", "get-namespaces") {
			return ""
		}
		return deny
	default:
		return deny
	}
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
func (a *App) askAIExec(ctx context.Context, termID, title, summary string, cmds []string) (bool, string) {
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
	case <-ctx.Done():
		return false, "已停止当前 AI 处理"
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
