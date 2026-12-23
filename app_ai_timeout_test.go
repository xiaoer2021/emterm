package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// 对话请求不能带整体超时：EmTerm 不再用 120 秒硬时限掐断正在等模型响应的请求。
func TestAiHTTPClientHasNoOverallTimeout(t *testing.T) {
	if aiHTTPClient.Timeout != 0 {
		t.Fatalf("aiHTTPClient.Timeout = %v, 应为 0（不限制整体等待时间）", aiHTTPClient.Timeout)
	}
	tr, ok := aiHTTPClient.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("unexpected transport type %T", aiHTTPClient.Transport)
	}
	if tr.ResponseHeaderTimeout != 0 {
		t.Fatalf("ResponseHeaderTimeout = %v, 不应限制等待响应头", tr.ResponseHeaderTimeout)
	}
	if tr.DialContext == nil {
		t.Fatal("应保留建连超时，连不上时尽快报错")
	}
}

// 慢一点的模型（响应头晚到）也应正常返回，而不是被客户端提前切断。
func TestAiCompleteWaitsForSlowResponseHeaders(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(400 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{
				"message": map[string]string{"role": "assistant", "content": "慢响应完成"},
			}},
		})
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	reply, err := aiComplete(ctx, chatEndpoint(srv.URL+"/v1"), "test-model", "secret", []aiMessage{{Role: "user", Content: "hi"}})
	if err != nil {
		t.Fatalf("慢响应不应失败: %v", err)
	}
	if reply != "慢响应完成" {
		t.Fatalf("reply = %q", reply)
	}
}

// 代理/服务返回 5xx 时，错误要明确指出是服务端返回，而不是 EmTerm 超时。
func TestAiCompleteReportsServiceError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": map[string]string{"message": "upstream model timeout"},
		})
	}))
	defer srv.Close()
	_, err := aiComplete(context.Background(), chatEndpoint(srv.URL+"/v1"), "m", "k", []aiMessage{{Role: "user", Content: "hi"}})
	if err == nil || !strings.Contains(err.Error(), "AI 服务返回 502") || !strings.Contains(err.Error(), "upstream model timeout") {
		t.Fatalf("502 错误信息不对: %v", err)
	}
}

// 地址/代理端口没开时，错误要翻译成「连接被拒绝」之类的排查方向。
func TestAiCompleteConnectionRefusedIsExplained(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	_, err = aiComplete(context.Background(), "http://"+addr+"/v1/chat/completions", "m", "k", []aiMessage{{Role: "user", Content: "hi"}})
	if err == nil {
		t.Fatal("连接已关闭的端口应失败")
	}
	if !strings.Contains(err.Error(), "请求 AI 服务失败") {
		t.Fatalf("错误信息不对: %v", err)
	}
	// Windows 与 Unix 的报错文本不同，只要给出了分类提示即可
	if !strings.Contains(err.Error(), "连接被拒绝") && !strings.Contains(err.Error(), "请检查地址") {
		t.Fatalf("应给出可排查的归类说明，实际: %v", err)
	}
}

func TestExplainAIRequestError(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{errors.New("dial tcp 127.0.0.1:9999: connectex: No connection could be made because the target machine actively refused it."), "连接被拒绝"},
		{errors.New("dial tcp: lookup bad.invalid: no such host"), "域名解析失败"},
		{errors.New("dial tcp 192.168.60.200:17766: i/o timeout"), "连接超时"},
		{errors.New("Post \"http://x\": EOF"), "提前断开"},
		{errors.New("tls: failed to verify certificate: x509: certificate signed by unknown authority"), "TLS"},
	}
	for _, c := range cases {
		if got := explainAIRequestError(c.err); !strings.Contains(got, c.want) {
			t.Errorf("explainAIRequestError(%v) = %q, want contains %q", c.err, got, c.want)
		}
	}
}
