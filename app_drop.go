package main

import (
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/pkg/sftp"

	"emterm/internal/sshx"
)

// DropResult 是「把文件拖进终端」之后回给前端的结果，用来提示传到了哪里。
type DropResult struct {
	Dir   string   `json:"dir"`
	Count int      `json:"count"`
	Names []string `json:"names"`
	Total int64    `json:"total"`
	Note  string   `json:"note"`
}

// DropUpload 把资源管理器里拖进终端的文件/目录直接传到远程目录。
// remoteDir 来自 shell 通过 OSC 7 上报的当前目录；为空（还没上报过）或已经不存在时，
// 退回这个会话的 SFTP 主目录，并在 Note 里说明，避免拖了半天不知道传哪去了。
func (a *App) DropUpload(termID string, locals []string, remoteDir string) (DropResult, error) {
	if a.entry(termID) == nil {
		return DropResult{}, errors.New("会话已断开：这个标签对应的连接已经关闭，重新连接后再试")
	}

	// 过滤掉空路径、重复项和拖到一半就被删掉的条目
	paths := make([]string, 0, len(locals))
	seen := make(map[string]bool, len(locals))
	for _, p := range locals {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			continue
		}
		if _, err := os.Stat(p); err != nil {
			continue
		}
		seen[p] = true
		paths = append(paths, p)
	}
	if len(paths) == 0 {
		return DropResult{}, errors.New("没有找到能上传的文件：可能已经被移动或删除")
	}

	sc, err := a.sftpFor(termID)
	if err != nil {
		return DropResult{}, err
	}

	res := DropResult{}
	dir := strings.TrimSpace(remoteDir)
	if dir != "" {
		dir = path.Clean(dir)
	}
	if dir == "" || !remoteDirUsable(sc, dir) {
		home, err := sshx.Home(sc)
		if err != nil || home == "" {
			return DropResult{}, errors.New("读不到远程主目录，暂时没法确定上传位置")
		}
		if dir != "" {
			res.Note = "远程目录 " + dir + " 打不开，这次传到主目录 " + home
		}
		dir = home
	}

	for _, p := range paths {
		res.Names = append(res.Names, filepath.Base(p))
		res.Total += localSize(p)
	}
	res.Dir = dir
	res.Count = len(paths)

	// 队列和进度事件沿用文件传输窗口那一套：状态栏、传输窗口都能看到
	if err := a.UploadPaths(termID, paths, dir); err != nil {
		return DropResult{}, err
	}
	return res, nil
}

func remoteDirUsable(sc *sftp.Client, dir string) bool {
	fi, err := sc.Stat(dir)
	return err == nil && fi.IsDir()
}
