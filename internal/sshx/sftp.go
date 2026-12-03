package sshx

import (
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/pkg/sftp"
)

type FileEntry struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Size    int64  `json:"size"`
	Mode    string `json:"mode"`
	IsDir   bool   `json:"isDir"`
	IsLink  bool   `json:"isLink"`
	ModTime int64  `json:"modTime"`
}

func ListDir(sc *sftp.Client, dir string) ([]FileEntry, error) {
	infos, err := sc.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := make([]FileEntry, 0, len(infos))
	for _, fi := range infos {
		out = append(out, FileEntry{
			Name:    fi.Name(),
			Path:    path.Join(dir, fi.Name()),
			Size:    fi.Size(),
			Mode:    fi.Mode().String(),
			IsDir:   fi.IsDir(),
			IsLink:  fi.Mode()&os.ModeSymlink != 0,
			ModTime: fi.ModTime().Unix(),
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

func Home(sc *sftp.Client) (string, error) {
	wd, err := sc.Getwd()
	if err == nil && wd != "" {
		return wd, nil
	}
	p, err := sc.RealPath(".")
	if err != nil {
		return "/", nil
	}
	return p, nil
}

type ProgressFunc func(name string, done, total int64)

type progressWriter struct {
	w        io.Writer
	name     string
	done     int64
	total    int64
	lastEmit time.Time
	fn       ProgressFunc
}

func (p *progressWriter) Write(b []byte) (int, error) {
	n, err := p.w.Write(b)
	p.done += int64(n)
	if p.fn != nil && (time.Since(p.lastEmit) > 120*time.Millisecond) {
		p.lastEmit = time.Now()
		p.fn(p.name, p.done, p.total)
	}
	return n, err
}

func copyFile(dst io.Writer, src io.Reader, name string, total int64, fn ProgressFunc) error {
	pw := &progressWriter{w: dst, name: name, total: total, fn: fn}
	if _, err := io.CopyBuffer(pw, src, make([]byte, 128*1024)); err != nil {
		return err
	}
	if fn != nil {
		fn(name, pw.done, total)
	}
	return nil
}

func Download(sc *sftp.Client, remotePath, localPath string, fn ProgressFunc) error {
	fi, err := sc.Stat(remotePath)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return downloadFile(sc, remotePath, localPath, fn)
	}

	walker := sc.Walk(remotePath)
	for walker.Step() {
		if err := walker.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(filepath.FromSlash(remotePath), filepath.FromSlash(walker.Path()))
		if err != nil {
			return err
		}
		target := filepath.Join(localPath, rel)
		info := walker.Stat()
		if info.IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if err := downloadFile(sc, walker.Path(), target, fn); err != nil {
			return fmt.Errorf("%s: %w", walker.Path(), err)
		}
	}
	return nil
}

func downloadFile(sc *sftp.Client, remotePath, localPath string, fn ProgressFunc) error {
	fi, err := sc.Stat(remotePath)
	if err != nil {
		return err
	}
	src, err := sc.Open(remotePath)
	if err != nil {
		return err
	}
	defer src.Close()

	dst, err := os.Create(localPath)
	if err != nil {
		return err
	}
	defer dst.Close()

	return copyFile(dst, src, path.Base(remotePath), fi.Size(), fn)
}

func Upload(sc *sftp.Client, localPath, remoteDir string, fn ProgressFunc) error {
	fi, err := os.Stat(localPath)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return uploadFile(sc, localPath, path.Join(remoteDir, filepath.Base(localPath)), fn)
	}

	base := filepath.Base(localPath)
	return filepath.Walk(localPath, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(localPath, p)
		if err != nil {
			return err
		}
		remoteTarget := path.Join(remoteDir, base, filepath.ToSlash(rel))
		if info.IsDir() {
			if err := sc.MkdirAll(remoteTarget); err != nil {
				return err
			}
			return nil
		}
		if err := sc.MkdirAll(path.Dir(remoteTarget)); err != nil {
			return err
		}
		return uploadFile(sc, p, remoteTarget, fn)
	})
}

func uploadFile(sc *sftp.Client, localPath, remotePath string, fn ProgressFunc) error {
	fi, err := os.Stat(localPath)
	if err != nil {
		return err
	}
	src, err := os.Open(localPath)
	if err != nil {
		return err
	}
	defer src.Close()

	dst, err := sc.Create(remotePath)
	if err != nil {
		return err
	}
	defer dst.Close()

	return copyFile(dst, src, filepath.Base(localPath), fi.Size(), fn)
}

func Remove(sc *sftp.Client, remotePath string, isDir bool) error {
	if isDir {
		return sc.RemoveDirectory(remotePath)
	}
	return sc.Remove(remotePath)
}

func Rename(sc *sftp.Client, oldPath, newPath string) error {
	return sc.Rename(oldPath, newPath)
}

func Mkdir(sc *sftp.Client, p string) error {
	return sc.MkdirAll(p)
}
