package main

import (
	"errors"
	"path"

	"github.com/pkg/sftp"

	"emterm/internal/sshx"
)

func (a *App) sftpFor(termID string) (*sftp.Client, error) {
	e := a.entry(termID)
	if e == nil {
		return nil, errors.New("会话已断开：这个标签对应的连接已经关闭，重新连接后再试")
	}
	sc, err := e.Client.Sftp()
	if err != nil {
		return nil, sshx.Explain(err)
	}
	return sc, nil
}

func (a *App) SftpHome(termID string) (string, error) {
	sc, err := a.sftpFor(termID)
	if err != nil {
		return "", err
	}
	return sshx.Home(sc)
}

func (a *App) SftpList(termID, dir string) ([]sshx.FileEntry, error) {
	sc, err := a.sftpFor(termID)
	if err != nil {
		return nil, err
	}
	if dir == "" {
		if dir, err = sshx.Home(sc); err != nil {
			return nil, sshx.Explain(err)
		}
	}
	list, err := sshx.ListDir(sc, dir)
	if err != nil {
		return nil, sshx.Explain(err)
	}
	return list, nil
}

func (a *App) SftpMkdir(termID, remotePath string) error {
	sc, err := a.sftpFor(termID)
	if err != nil {
		return err
	}
	if remotePath == "" {
		return errors.New("目录名为空")
	}
	if err := sshx.Mkdir(sc, remotePath); err != nil {
		return sshx.Explain(err)
	}
	return nil
}

func (a *App) SftpRemove(termID, remotePath string, isDir bool) error {
	sc, err := a.sftpFor(termID)
	if err != nil {
		return err
	}
	if err := sshx.Remove(sc, remotePath, isDir); err != nil {
		return sshx.Explain(err)
	}
	return nil
}

func (a *App) SftpRename(termID, oldPath, newPath string) error {
	sc, err := a.sftpFor(termID)
	if err != nil {
		return err
	}
	if newPath == "" || path.Base(newPath) == "." {
		return errors.New("新名称为空")
	}
	if err := sshx.Rename(sc, oldPath, newPath); err != nil {
		return sshx.Explain(err)
	}
	return nil
}
