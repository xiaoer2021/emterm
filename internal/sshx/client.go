package sshx

import (
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/pkg/sftp"

	"emterm/internal/store"
)

type UntrustedHostError struct {
	Host string
	Key  ssh.PublicKey
}

func (e *UntrustedHostError) Error() string {
	return fmt.Sprintf("首次连接 %s，主机指纹 %s，尚未信任", e.Host, ssh.FingerprintSHA256(e.Key))
}

type Options struct {
	Host      string
	Port      int
	User      string
	Auth      string
	Password  string
	KeyPath   string
	KeyPass   string
	Timeout   time.Duration
	KeepAlive time.Duration
}

type Manager struct {
	mu        sync.Mutex
	knownPath string
	pending   map[string]ssh.PublicKey
}

func NewManager() (*Manager, error) {
	p, err := store.KnownHostsPath()
	if err != nil {
		return nil, err
	}
	return &Manager{knownPath: p, pending: map[string]ssh.PublicKey{}}, nil
}

func (m *Manager) hostKeyCallback() ssh.HostKeyCallback {
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		kh, err := knownhosts.New(m.knownPath)
		if err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("读取 known_hosts 失败: %w", err)
		}
		if kh != nil {
			if err := kh(hostname, remote, key); err == nil {
				return nil
			} else {
				var keyErr *knownhosts.KeyError
				if !errors.As(err, &keyErr) {
					return err
				}
				if len(keyErr.Want) == 0 {
					m.mu.Lock()
					m.pending[hostname] = key
					m.mu.Unlock()
					return &UntrustedHostError{Host: hostname, Key: key}
				}
				return fmt.Errorf("主机密钥不匹配：%s 的密钥与 known_hosts 记录不一致，可能存在中间人攻击。当前指纹 %s",
					hostname, ssh.FingerprintSHA256(key))
			}
		}
		m.mu.Lock()
		m.pending[hostname] = key
		m.mu.Unlock()
		return &UntrustedHostError{Host: hostname, Key: key}
	}
}

func (m *Manager) TrustPending(host string) error {
	m.mu.Lock()
	key, ok := m.pending[host]
	m.mu.Unlock()
	if !ok {
		return fmt.Errorf("没有待确认的主机密钥: %s", host)
	}
	f, err := os.OpenFile(m.knownPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	line := knownhosts.Line([]string{host}, key)
	if _, err := f.WriteString(line + "\n"); err != nil {
		return err
	}
	m.mu.Lock()
	delete(m.pending, host)
	m.mu.Unlock()
	return nil
}

func PendingFingerprint(err error) (host, fp string, ok bool) {
	var ue *UntrustedHostError
	if errors.As(err, &ue) {
		return ue.Host, ssh.FingerprintSHA256(ue.Key), true
	}
	return "", "", false
}

type Client struct {
	Addr string

	conn *ssh.Client
	stop chan struct{}

	sftpMu sync.Mutex
	sftpc  *sftp.Client

	fwdOnce sync.Once
	forward *Forwarder
}

func (m *Manager) Dial(opts Options) (*Client, error) {
	if opts.Port <= 0 {
		opts.Port = 22
	}
	auths, err := authMethods(opts)
	if err != nil {
		return nil, err
	}
	addr := net.JoinHostPort(opts.Host, strconv.Itoa(opts.Port))
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	cfg := &ssh.ClientConfig{
		User:            opts.User,
		Auth:            auths,
		HostKeyCallback: m.hostKeyCallback(),
		Timeout:         timeout,
	}
	conn, err := ssh.Dial("tcp", addr, cfg)
	if err != nil {
		return nil, err
	}
	c := &Client{Addr: addr, conn: conn, stop: make(chan struct{})}
	if opts.KeepAlive > 0 {
		go c.keepAlive(opts.KeepAlive)
	}
	return c, nil
}

func (c *Client) keepAlive(interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-c.stop:
			return
		case <-t.C:
			_, _, _ = c.conn.SendRequest("keepalive@openssh.com", false, nil)
		}
	}
}

func authMethods(opts Options) ([]ssh.AuthMethod, error) {
	var methods []ssh.AuthMethod

	if opts.Auth == store.AuthKey {
		if opts.KeyPath == "" {
			return nil, errors.New("请选择私钥文件")
		}
		raw, err := os.ReadFile(opts.KeyPath)
		if err != nil {
			return nil, fmt.Errorf("读取私钥失败: %w", err)
		}
		var signer ssh.Signer
		if opts.KeyPass != "" {
			signer, err = ssh.ParsePrivateKeyWithPassphrase(raw, []byte(opts.KeyPass))
		} else {
			signer, err = ssh.ParsePrivateKey(raw)
			var missing *ssh.PassphraseMissingError
			if errors.As(err, &missing) {
				return nil, errors.New("该私钥已加密，请填写私钥口令")
			}
		}
		if err != nil {
			return nil, fmt.Errorf("解析私钥失败: %w", err)
		}
		methods = append(methods, ssh.PublicKeys(signer))
	}

	if opts.Password != "" {
		pw := opts.Password
		methods = append(methods,
			ssh.Password(pw),
			ssh.KeyboardInteractive(func(name, instruction string, questions []string, echos []bool) ([]string, error) {
				answers := make([]string, len(questions))
				for i := range answers {
					answers[i] = pw
				}
				return answers, nil
			}),
		)
	}

	if len(methods) == 0 {
		return nil, errors.New("没有可用的认证方式：请填写密码或选择私钥")
	}
	return methods, nil
}

func (c *Client) Raw() *ssh.Client { return c.conn }

// Exec 执行一条命令并返回合并后的输出，用于工具面板这类一次性查询。
func (c *Client) Exec(cmd string) (string, error) {
	sess, err := c.conn.NewSession()
	if err != nil {
		return "", err
	}
	defer sess.Close()
	out, err := sess.CombinedOutput(cmd)
	return string(out), err
}

// ExecTimeout 和 Exec 一样，但最多等 d，超时就把这条会话掐掉，避免界面卡死。
func (c *Client) ExecTimeout(cmd string, d time.Duration) (string, error) {
	sess, err := c.conn.NewSession()
	if err != nil {
		return "", err
	}
	defer sess.Close()

	type result struct {
		out []byte
		err error
	}
	ch := make(chan result, 1)
	go func() {
		out, err := sess.CombinedOutput(cmd)
		ch <- result{out, err}
	}()
	if d <= 0 {
		d = 60 * time.Second
	}
	select {
	case r := <-ch:
		return string(r.out), r.err
	case <-time.After(d):
		_ = sess.Close()
		return "", fmt.Errorf("远程命令执行超时（%s）", d)
	}
}

func (c *Client) Sftp() (*sftp.Client, error) {
	c.sftpMu.Lock()
	defer c.sftpMu.Unlock()
	if c.sftpc != nil {
		return c.sftpc, nil
	}
	sc, err := sftp.NewClient(c.conn)
	if err != nil {
		return nil, fmt.Errorf("启动 SFTP 子系统失败: %w", err)
	}
	c.sftpc = sc
	return sc, nil
}

func (c *Client) Forward() *Forwarder {
	c.fwdOnce.Do(func() {
		c.forward = NewForwarder(c.conn)
	})
	return c.forward
}

// DialTCP 通过这条 SSH 连接去连远程地址（相当于 ssh -L 的效果但不占本地端口），
// 图形桌面就是用它把 VNC 拉到本机回环的 WebSocket 上。
func (c *Client) DialTCP(addr string, timeout time.Duration) (net.Conn, error) {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	type result struct {
		conn net.Conn
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		conn, err := c.conn.Dial("tcp", addr)
		ch <- result{conn, err}
	}()
	select {
	case r := <-ch:
		return r.conn, r.err
	case <-time.After(timeout):
		// 别把迟到的连接漏掉
		go func() {
			if r := <-ch; r.conn != nil {
				_ = r.conn.Close()
			}
		}()
		return nil, fmt.Errorf("连接远程 %s 超时", addr)
	}
}

func (c *Client) Close() error {
	select {
	case <-c.stop:
	default:
		close(c.stop)
	}
	if c.forward != nil {
		c.forward.Close()
	}
	c.sftpMu.Lock()
	if c.sftpc != nil {
		_ = c.sftpc.Close()
		c.sftpc = nil
	}
	c.sftpMu.Unlock()
	return c.conn.Close()
}
