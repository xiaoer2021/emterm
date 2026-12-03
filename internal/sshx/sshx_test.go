package sshx

import (
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"golang.org/x/net/proxy"

	"emterm/internal/store"
)

type testServer struct {
	addr string
	dir  string
	ln   net.Listener
}

func startTestServer(t *testing.T) *testServer {
	t.Helper()

	dir := t.TempDir()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}

	cfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if c.User() == "test" && string(pass) == "secret" {
				return nil, nil
			}
			return nil, fmt.Errorf("密码错误")
		},
	}
	cfg.AddHostKey(signer)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &testServer{addr: ln.Addr().String(), dir: dir, ln: ln}

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go serveConn(conn, cfg, dir)
		}
	}()
	t.Cleanup(func() { ln.Close() })
	return s
}

func serveConn(conn net.Conn, cfg *ssh.ServerConfig, dir string) {
	_, chans, reqs, err := ssh.NewServerConn(conn, cfg)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)

	for newCh := range chans {
		switch newCh.ChannelType() {
		case "session":
			ch, requests, err := newCh.Accept()
			if err != nil {
				continue
			}
			go serveSession(ch, requests, dir)
		case "direct-tcpip":
			go serveDirectTcpip(newCh)
		default:
			newCh.Reject(ssh.UnknownChannelType, "unsupported")
		}
	}
}

func serveDirectTcpip(newCh ssh.NewChannel) {
	var payload struct {
		DestAddr string
		DestPort uint32
		OrigAddr string
		OrigPort uint32
	}
	if err := ssh.Unmarshal(newCh.ExtraData(), &payload); err != nil {
		newCh.Reject(ssh.ConnectionFailed, "bad payload")
		return
	}
	target := net.JoinHostPort(payload.DestAddr, fmt.Sprint(payload.DestPort))
	out, err := net.Dial("tcp", target)
	if err != nil {
		newCh.Reject(ssh.ConnectionFailed, err.Error())
		return
	}
	ch, reqs, err := newCh.Accept()
	if err != nil {
		out.Close()
		return
	}
	go ssh.DiscardRequests(reqs)
	go io.Copy(out, ch)
	io.Copy(ch, out)
	out.Close()
	ch.Close()
}

func serveSession(ch ssh.Channel, requests <-chan *ssh.Request, dir string) {
	defer ch.Close()
	for req := range requests {
		switch req.Type {
		case "pty-req", "window-change", "env":
			req.Reply(true, nil)
		case "subsystem":
			var payload struct{ Name string }
			if err := ssh.Unmarshal(req.Payload, &payload); err != nil || payload.Name != "sftp" {
				req.Reply(false, nil)
				continue
			}
			req.Reply(true, nil)
			srv, err := sftp.NewServer(ch, sftp.WithServerWorkingDirectory(dir))
			if err != nil {
				return
			}
			if err := srv.Serve(); err != nil && !errors.Is(err, io.EOF) {
				// ignore
			}
			srv.Close()
			return
		case "shell":
			req.Reply(true, nil)
			go func() {
				io.WriteString(ch, "ready\r\n")
				buf := make([]byte, 1024)
				for {
					n, err := ch.Read(buf)
					if n > 0 {
						io.WriteString(ch, "echo:"+string(buf[:n]))
					}
					if err != nil {
						return
					}
				}
			}()
		case "exec":
			req.Reply(true, nil)
			io.WriteString(ch, sampleMonitorOutput)
			ch.Close()
			return
		default:
			req.Reply(false, nil)
		}
	}
}

func dialTest(t *testing.T, addr, password string) *Client {
	t.Helper()
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	port := 0
	fmt.Sscanf(portStr, "%d", &port)

	m, err := NewManager()
	if err != nil {
		t.Fatal(err)
	}
	c, err := m.Dial(Options{Host: host, Port: port, User: "test", Auth: store.AuthPassword, Password: password})
	if err != nil {
		var ue *UntrustedHostError
		if errors.As(err, &ue) {
			if err := m.TrustPending(addr); err != nil {
				t.Fatal(err)
			}
			c, err = m.Dial(Options{Host: host, Port: port, User: "test", Auth: store.AuthPassword, Password: password})
		}
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func TestUntrustedHostThenTrust(t *testing.T) {
	t.Setenv("AppData", t.TempDir())
	srv := startTestServer(t)

	m, err := NewManager()
	if err != nil {
		t.Fatal(err)
	}
	host, portStr, _ := net.SplitHostPort(srv.addr)
	port := 0
	fmt.Sscanf(portStr, "%d", &port)

	_, err = m.Dial(Options{Host: host, Port: port, User: "test", Auth: store.AuthPassword, Password: "secret"})
	var ue *UntrustedHostError
	if !errors.As(err, &ue) {
		t.Fatalf("expected UntrustedHostError, got %v", err)
	}
	if ue.Host != srv.addr {
		t.Fatalf("host = %q want %q", ue.Host, srv.addr)
	}

	if err := m.TrustPending(srv.addr); err != nil {
		t.Fatal(err)
	}
	c, err := m.Dial(Options{Host: host, Port: port, User: "test", Auth: store.AuthPassword, Password: "secret"})
	if err != nil {
		t.Fatalf("dial after trust: %v", err)
	}
	c.Close()

	if _, err := m.Dial(Options{Host: host, Port: port, User: "test", Auth: store.AuthPassword, Password: "wrong"}); err == nil {
		t.Fatal("expected auth failure")
	}
}

func TestTerminalEcho(t *testing.T) {
	t.Setenv("AppData", t.TempDir())
	srv := startTestServer(t)
	c := dialTest(t, srv.addr, "secret")

	got := make(chan string, 32)
	term, err := c.StartTerminal("t1", 80, 24, func(b []byte) {
		got <- string(b)
	}, func(string, bool) {})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()

	if err := term.Resize(120, 40); err != nil {
		t.Fatal(err)
	}
	if _, err := term.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}

	deadline := time.After(3 * time.Second)
	var acc string
	for {
		select {
		case chunk := <-got:
			acc += chunk
			if strings.Contains(acc, "echo:hello") {
				return
			}
		case <-deadline:
			t.Fatalf("timeout, got %q", acc)
		}
	}
}

func TestSftpRoundTrip(t *testing.T) {
	t.Setenv("AppData", t.TempDir())
	srv := startTestServer(t)
	c := dialTest(t, srv.addr, "secret")

	sc, err := c.Sftp()
	if err != nil {
		t.Fatal(err)
	}
	home, err := Home(sc)
	if err != nil {
		t.Fatal(err)
	}
	if home == "" {
		t.Fatal("empty home")
	}

	local := filepath.Join(t.TempDir(), "up.txt")
	if err := os.WriteFile(local, []byte("payload-123"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Upload(sc, local, home, nil); err != nil {
		t.Fatalf("upload: %v", err)
	}

	list, err := ListDir(sc, home)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range list {
		if f.Name == "up.txt" {
			found = true
			if f.Size != int64(len("payload-123")) {
				t.Fatalf("size = %d", f.Size)
			}
		}
	}
	if !found {
		t.Fatalf("uploaded file not listed: %+v", list)
	}

	back := filepath.Join(t.TempDir(), "down.txt")
	if err := Download(sc, home+"/up.txt", back, nil); err != nil {
		t.Fatalf("download: %v", err)
	}
	data, err := os.ReadFile(back)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "payload-123" {
		t.Fatalf("roundtrip = %q", data)
	}

	if err := Mkdir(sc, home+"/newdir"); err != nil {
		t.Fatal(err)
	}
	if err := Rename(sc, home+"/up.txt", home+"/renamed.txt"); err != nil {
		t.Fatal(err)
	}
	if err := Remove(sc, home+"/renamed.txt", false); err != nil {
		t.Fatal(err)
	}
}

func TestLocalForwardAndSocks(t *testing.T) {
	t.Setenv("AppData", t.TempDir())
	srv := startTestServer(t)
	c := dialTest(t, srv.addr, "secret")

	// echo target reachable only from the "server" side in real life; here it's local,
	// but the tunnel still has to work end to end.
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echoLn.Close()
	go func() {
		for {
			conn, err := echoLn.Accept()
			if err != nil {
				return
			}
			go func(cn net.Conn) {
				defer cn.Close()
				io.Copy(cn, cn)
			}(conn)
		}
	}()
	echoHost, echoPortStr, _ := net.SplitHostPort(echoLn.Addr().String())
	echoPort := 0
	fmt.Sscanf(echoPortStr, "%d", &echoPort)

	rule := store.Forward{
		Type: store.ForwardLocal, ListenHost: "127.0.0.1", ListenPort: 0,
		DestHost: echoHost, DestPort: echoPort,
	}
	info, err := c.Forward().Start(rule)
	if err != nil {
		t.Fatalf("start local forward: %v", err)
	}
	if _, ok := c.Forward().Serve(RuleKey(rule)); !ok {
		t.Fatal("forward not registered")
	}

	tunnel, err := net.Dial("tcp", info.ListenAt)
	if err != nil {
		t.Fatalf("dial tunnel: %v", err)
	}
	tunnel.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := tunnel.Write([]byte("hey")); err != nil {
		t.Fatal(err)
	}
	back := make([]byte, 3)
	if _, err := io.ReadFull(tunnel, back); err != nil {
		t.Fatalf("read tunnel: %v", err)
	}
	if string(back) != "hey" {
		t.Fatalf("tunnel echo = %q", back)
	}
	tunnel.Close()

	if err := c.Forward().Stop(RuleKey(rule)); err != nil {
		t.Fatal(err)
	}

	socks, err := c.Forward().Start(store.Forward{Type: store.ForwardSocks, ListenHost: "127.0.0.1", ListenPort: 0})
	if err != nil {
		t.Fatalf("start socks: %v", err)
	}
	d, err := proxy.SOCKS5("tcp", socks.ListenAt, nil, proxy.Direct)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := d.Dial("tcp", net.JoinHostPort(echoHost, fmt.Sprint(echoPort)))
	if err != nil {
		t.Fatalf("socks dial: %v", err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("socks read: %v", err)
	}
	if string(buf) != "ping" {
		t.Fatalf("echo = %q", buf)
	}
}
