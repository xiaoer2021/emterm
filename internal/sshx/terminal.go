package sshx

import (
	"io"
	"sync"

	"golang.org/x/crypto/ssh"
)

type Terminal struct {
	ID string

	client *ssh.Client
	sess   *ssh.Session
	stdin  io.WriteCloser

	onData func([]byte)
	onExit func(reason string, normal bool)

	mu     sync.Mutex
	closed bool
	once   sync.Once
}

func (c *Client) StartTerminal(id string, cols, rows int, onData func([]byte), onExit func(string, bool)) (*Terminal, error) {
	sess, err := c.conn.NewSession()
	if err != nil {
		return nil, err
	}
	modes := ssh.TerminalModes{
		ssh.ECHO:          1,
		ssh.TTY_OP_ISPEED: 14400,
		ssh.TTY_OP_OSPEED: 14400,
	}
	if err := sess.RequestPty("xterm-256color", rows, cols, modes); err != nil {
		sess.Close()
		return nil, err
	}
	stdin, err := sess.StdinPipe()
	if err != nil {
		sess.Close()
		return nil, err
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		sess.Close()
		return nil, err
	}
	if err := sess.Shell(); err != nil {
		sess.Close()
		return nil, err
	}

	t := &Terminal{
		ID:     id,
		client: c.conn,
		sess:   sess,
		stdin:  stdin,
		onData: onData,
		onExit: onExit,
	}

	go t.pump(stdout)
	go func() {
		err := sess.Wait()
		reason := "连接已关闭"
		normal := err == nil
		if err != nil {
			// exit / logout 正常退出时，远端 shell 返回 ExitStatus 0
			if ee, ok := err.(*ssh.ExitError); ok && ee.ExitStatus() == 0 {
				normal = true
			} else {
				reason = err.Error()
			}
		}
		t.finish(reason, normal)
	}()

	return t, nil
}

func (t *Terminal) pump(r io.Reader) {
	buf := make([]byte, 32*1024)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			chunk := make([]byte, n)
			copy(chunk, buf[:n])
			if t.onData != nil {
				t.onData(chunk)
			}
		}
		if err != nil {
			return
		}
	}
}

func (t *Terminal) finish(reason string, normal bool) {
	t.once.Do(func() {
		t.mu.Lock()
		t.closed = true
		t.mu.Unlock()
		if t.onExit != nil {
			t.onExit(reason, normal)
		}
	})
}

func (t *Terminal) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return 0, io.ErrClosedPipe
	}
	return t.stdin.Write(p)
}

func (t *Terminal) Resize(cols, rows int) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return io.ErrClosedPipe
	}
	return t.sess.WindowChange(rows, cols)
}

func (t *Terminal) Close() error {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return nil
	}
	t.closed = true
	t.mu.Unlock()
	_ = t.sess.Close()
	return nil
}

func (t *Terminal) Alive() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return !t.closed
}
