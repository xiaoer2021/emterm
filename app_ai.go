package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// AI 助手只依赖 OpenAI 兼容的 /v1/chat/completions，方便接官方接口、本地
// Ollama / vLLM 或任意中转。配置放在 DPAPI 加密的 config.bin 里（见 store.Settings）。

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

const aiSystemPrompt = `你是 EmTerm 的 Linux 运维助手，正在帮用户通过 SSH 终端排查和处理问题。
规则：
1. 用中文回答，默认按 Markdown 格式输出。
2. 所有 shell 命令、配置片段、脚本和代码都必须放进带语言标记的三反引号代码块（例如 ` + "```bash" + `），不要只在正文里写命令。
3. 给出命令时顺带说明它做什么、有什么风险；删除文件、覆盖配置、重启服务等操作要先提醒影响。
4. 优先根据下面提供的终端上下文判断发行版、登录用户、当前目录和已有报错；信息不足时给通用做法并说明假设。
5. 不要编造命令输出，不要输出 API Key、密码等敏感信息。`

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

// AiChat 调用兼容 OpenAI 的 chat completions，返回模型原文（Markdown）。
func (a *App) AiChat(prompt, context string) (string, error) {
	endpoint, model, key, err := a.aiSettings()
	if err != nil {
		return "", err
	}
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return "", fmt.Errorf("请先输入要让 AI 处理的事项")
	}

	userText := "用户事项：\n" + prompt
	if strings.TrimSpace(context) != "" {
		userText = "终端上下文：\n" + strings.TrimSpace(context) + "\n\n" + userText
	} else {
		userText = "（没有拿到终端上下文）\n\n" + userText
	}

	payload, err := json.Marshal(aiChatRequest{
		Model: model,
		Messages: []aiMessage{
			{Role: "system", Content: aiSystemPrompt},
			{Role: "user", Content: userText},
		},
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

	client := &http.Client{Timeout: 120 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("请求 AI 服务失败：%w（请检查地址、网络与代理）", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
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

// AiTest 用一句最短的问答验证地址、模型和 Key 是否填对。
func (a *App) AiTest() (string, error) {
	reply, err := a.AiChat("只回复 OK 两个字母，不要其他内容。", "")
	if err != nil {
		return "", err
	}
	return "连接成功，模型回复：" + reply, nil
}
