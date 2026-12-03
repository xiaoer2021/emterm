package main

import (
	"errors"
	"fmt"

	"emterm/internal/sshx"
	"emterm/internal/store"
)

func (a *App) StartForward(termID string, rule store.Forward) (sshx.ForwardInfo, error) {
	e := a.entry(termID)
	if e == nil {
		return sshx.ForwardInfo{}, errors.New("会话已断开：这个标签对应的连接已经关闭，重新连接后再试")
	}
	if err := validateForward(rule); err != nil {
		return sshx.ForwardInfo{}, err
	}
	info, err := e.Client.Forward().Start(rule)
	if err != nil {
		return sshx.ForwardInfo{}, fmt.Errorf("端口转发启动失败。常见原因：监听端口已被其他程序占用、没有权限绑定该端口，或服务器禁止端口转发。\n技术细节：%v", err)
	}
	return info, nil
}

func (a *App) StopForward(termID, key string) error {
	e := a.entry(termID)
	if e == nil {
		return errors.New("会话已断开：这个标签对应的连接已经关闭")
	}
	if err := e.Client.Forward().Stop(key); err != nil {
		return fmt.Errorf("停止端口转发失败：%v", err)
	}
	return nil
}

func (a *App) RunningForwards(termID string) []sshx.ForwardInfo {
	e := a.entry(termID)
	if e == nil {
		return nil
	}
	stored := []store.Forward{}
	if s, err := a.store.Session(e.SessionID); err == nil {
		stored = s.Forwards
	}
	out := make([]sshx.ForwardInfo, 0, len(stored))
	for _, r := range stored {
		key := sshx.RuleKey(r)
		if at, ok := e.Client.Forward().Serve(key); ok {
			out = append(out, sshx.ForwardInfo{Key: key, Rule: r, ListenAt: at})
		}
	}
	return out
}

func validateForward(r store.Forward) error {
	switch r.Type {
	case store.ForwardLocal, store.ForwardRemote, store.ForwardSocks:
	default:
		return fmt.Errorf("转发类型无法识别：%q（只支持本地/远程/SOCKS5）", r.Type)
	}
	if r.ListenPort <= 0 || r.ListenPort > 65535 {
		return fmt.Errorf("监听端口无效：%d（应在 1-65535 之间）", r.ListenPort)
	}
	if r.Type != store.ForwardSocks {
		if r.DestHost == "" {
			return errors.New("还没有填写目标地址")
		}
		if r.DestPort <= 0 || r.DestPort > 65535 {
			return fmt.Errorf("目标端口无效：%d（应在 1-65535 之间）", r.DestPort)
		}
	}
	return nil
}
