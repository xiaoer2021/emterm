package main

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"emterm/internal/sshx"
)

type XferItem struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Direction string `json:"direction"`
	Done      int64  `json:"done"`
	Total     int64  `json:"total"`
	Status    string `json:"status"`
	Error     string `json:"error"`
}

/* ---------- 本地文件浏览 ---------- */

func (a *App) LocalHome() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", sshx.ExplainLocal(err, "")
	}
	return home, nil
}

// LocalDownloads 返回本机下载目录，传输窗口默认打开这里。
func (a *App) LocalDownloads() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", sshx.ExplainLocal(err, "")
	}
	dir := filepath.Join(home, "Downloads")
	if st, err := os.Stat(dir); err == nil && st.IsDir() {
		return dir, nil
	}
	return home, nil
}

func (a *App) LocalRoots() []sshx.FileEntry {
	out := []sshx.FileEntry{}
	for _, d := range "CDEFGHIJKLMNOPQRSTUVWXYZ" {
		p := string(d) + ":\\"
		if st, err := os.Stat(p); err == nil && st.IsDir() {
			out = append(out, sshx.FileEntry{Name: string(d) + ":", Path: p, IsDir: true})
		}
	}
	return out
}

func (a *App) LocalList(dir string) ([]sshx.FileEntry, error) {
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, sshx.ExplainLocal(err, dir)
		}
		dir = home
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, sshx.ExplainLocal(err, dir)
	}
	out := make([]sshx.FileEntry, 0, len(entries))
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, sshx.FileEntry{
			Name:    e.Name(),
			Path:    filepath.Join(dir, e.Name()),
			Size:    info.Size(),
			Mode:    info.Mode().String(),
			IsDir:   e.IsDir(),
			IsLink:  info.Mode()&os.ModeSymlink != 0,
			ModTime: info.ModTime().Unix(),
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].IsDir != out[j].IsDir {
			return out[i].IsDir
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, nil
}

func (a *App) LocalMkdir(p string) error {
	if p == "" {
		return errors.New("目录名为空")
	}
	if err := os.MkdirAll(p, 0o755); err != nil {
		return sshx.ExplainLocal(err, p)
	}
	return nil
}

func (a *App) LocalRemove(p string, isDir bool) error {
	var err error
	if isDir {
		err = os.Remove(p)
	} else {
		err = os.Remove(p)
	}
	if err != nil {
		return sshx.ExplainLocal(err, p)
	}
	return nil
}

func (a *App) LocalRename(oldPath, newPath string) error {
	if err := os.Rename(oldPath, newPath); err != nil {
		return sshx.ExplainLocal(err, oldPath)
	}
	return nil
}

/* ---------- 传输 ---------- */

func (a *App) emitXfer(it XferItem) {
	runtime.EventsEmit(a.ctx, "xfer:item", it)
}

func localSize(p string) int64 {
	fi, err := os.Stat(p)
	if err != nil {
		return 0
	}
	if !fi.IsDir() {
		return fi.Size()
	}
	var total int64
	_ = filepath.Walk(p, func(_ string, info os.FileInfo, err error) error {
		if err == nil && info != nil && !info.IsDir() {
			total += info.Size()
		}
		return nil
	})
	return total
}

// progressAdapter 把「每个文件内部进度」换算成「整个队列项」的累计进度。
func (a *App) progressAdapter(id, name, direction string, total int64) sshx.ProgressFunc {
	var (
		lastName string
		offset   int64
		prevSize int64
	)
	return func(file string, done, fileTotal int64) {
		if file != lastName {
			if lastName != "" {
				offset += prevSize
			}
			lastName = file
			prevSize = fileTotal
		}
		if total <= 0 {
			total = fileTotal
		}
		a.emitXfer(XferItem{
			ID:        id,
			Name:      name,
			Direction: direction,
			Done:      offset + done,
			Total:     total,
			Status:    "running",
		})
	}
}

func (a *App) UploadPaths(termID string, locals []string, remoteDir string) error {
	sc, err := a.sftpFor(termID)
	if err != nil {
		return err
	}
	if len(locals) == 0 {
		return errors.New("没有选中任何文件")
	}

	queue := make([]XferItem, 0, len(locals))
	for _, p := range locals {
		queue = append(queue, XferItem{
			ID:        "up|" + p,
			Name:      filepath.Base(p),
			Direction: "up",
			Total:     localSize(p),
			Status:    "queued",
		})
	}
	runtime.EventsEmit(a.ctx, "xfer:queue", queue)

	go func() {
		for _, p := range locals {
			id := "up|" + p
			name := filepath.Base(p)
			total := localSize(p)
			err := sshx.Upload(sc, p, remoteDir, a.progressAdapter(id, name, "up", total))
			if err != nil {
				a.emitXfer(XferItem{ID: id, Name: name, Direction: "up", Status: "error", Error: sshx.Explain(err).Error()})
				continue
			}
			a.emitXfer(XferItem{ID: id, Name: name, Direction: "up", Done: 1, Total: 1, Status: "done"})
		}
		runtime.EventsEmit(a.ctx, "xfer:finished", map[string]string{"direction": "up"})
	}()
	return nil
}

func (a *App) DownloadPaths(termID string, remotes []string, localDir string) error {
	sc, err := a.sftpFor(termID)
	if err != nil {
		return err
	}
	if len(remotes) == 0 {
		return errors.New("没有选中任何文件")
	}

	queue := make([]XferItem, 0, len(remotes))
	for _, p := range remotes {
		name := p
		if i := strings.LastIndex(p, "/"); i >= 0 && i+1 < len(p) {
			name = p[i+1:]
		}
		var total int64
		if fi, err := sc.Stat(p); err == nil {
			total = fi.Size()
		}
		queue = append(queue, XferItem{
			ID:        "down|" + p,
			Name:      name,
			Direction: "down",
			Total:     total,
			Status:    "queued",
		})
	}
	runtime.EventsEmit(a.ctx, "xfer:queue", queue)

	go func() {
		for _, p := range remotes {
			id := "down|" + p
			name := p
			if i := strings.LastIndex(p, "/"); i >= 0 && i+1 < len(p) {
				name = p[i+1:]
			}
			var total int64
			if fi, err := sc.Stat(p); err == nil {
				total = fi.Size()
			}
			target := filepath.Join(localDir, filepath.Base(p))
			err := sshx.Download(sc, p, target, a.progressAdapter(id, name, "down", total))
			if err != nil {
				a.emitXfer(XferItem{ID: id, Name: name, Direction: "down", Status: "error", Error: sshx.Explain(err).Error()})
				continue
			}
			a.emitXfer(XferItem{ID: id, Name: name, Direction: "down", Done: 1, Total: 1, Status: "done"})
		}
		runtime.EventsEmit(a.ctx, "xfer:finished", map[string]string{"direction": "down"})
	}()
	return nil
}
