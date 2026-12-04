package main

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Docker 相关的操作：服务启停 + 单个容器启停/重启

var reContainerID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,80}$`)

// DockerService 启动 / 停止 / 重启 docker 服务本身。
func (a *App) DockerService(termID, action string) (string, error) {
	e := a.entry(termID)
	if e == nil {
		return "", errors.New("会话已断开：重新连接后再试")
	}
	switch action {
	case "start", "stop", "restart":
	default:
		return "", errors.New("不支持的操作")
	}
	out, err := e.Client.Exec("sh -c " + shellQuote("systemctl "+action+" docker 2>&1 || service docker "+action+" 2>&1"))
	if err != nil && strings.TrimSpace(out) == "" {
		return "", fmt.Errorf("执行失败：%v", err)
	}
	return strings.TrimSpace(out), nil
}

// DockerLogs 看容器日志：最近 N 行（--timestamps 方便对时间）。
func (a *App) DockerLogs(termID, id string, lines int) (string, error) {
	e := a.entry(termID)
	if e == nil {
		return "", errors.New("会话已断开：重新连接后再试")
	}
	id = strings.TrimSpace(id)
	if !reContainerID.MatchString(id) {
		return "", errors.New("容器 ID 不合法")
	}
	if lines <= 0 || lines > 2000 {
		lines = 100
	}
	out, err := e.Client.Exec("sh -c " + shellQuote(
		"docker logs --tail "+strconv.Itoa(lines)+" --timestamps "+id+" 2>&1"))
	if err != nil && strings.TrimSpace(out) == "" {
		return "", fmt.Errorf("读取日志失败：%v", err)
	}
	return out, nil
}

// DockerContainer 对单个容器执行 start / stop / restart。
func (a *App) DockerContainer(termID, id, action string) (string, error) {
	e := a.entry(termID)
	if e == nil {
		return "", errors.New("会话已断开：重新连接后再试")
	}
	id = strings.TrimSpace(id)
	if !reContainerID.MatchString(id) {
		return "", errors.New("容器 ID 不合法")
	}
	switch action {
	case "start", "stop", "restart":
	default:
		return "", errors.New("不支持的操作")
	}
	out, err := e.Client.Exec("sh -c " + shellQuote("docker "+action+" "+id+" 2>&1"))
	if err != nil && strings.TrimSpace(out) == "" {
		return "", fmt.Errorf("执行失败：%v", err)
	}
	return strings.TrimSpace(out), nil
}
