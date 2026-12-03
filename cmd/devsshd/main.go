// 开发用本地 SSH 服务器：用于端到端验证 EmTerm 的终端、SFTP、转发。
// 用法：go run ./cmd/devsshd -addr 127.0.0.1:2222 -user test -pass secret -root .
package main

import (
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:2222", "监听地址")
	user := flag.String("user", "test", "用户名")
	pass := flag.String("pass", "secret", "密码")
	root := flag.String("root", ".", "SFTP 根目录")
	authorized := flag.String("authorized", "", "authorized_keys 文件（公钥认证）")
	knownHostsOut := flag.String("knownhosts", "", "把主机密钥写入该 known_hosts 文件")
	flag.Parse()

	if err := os.MkdirAll(*root, 0o755); err != nil {
		log.Fatal(err)
	}

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		log.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		log.Fatal(err)
	}

	cfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, p []byte) (*ssh.Permissions, error) {
			if c.User() == *user && string(p) == *pass {
				return nil, nil
			}
			return nil, fmt.Errorf("认证失败")
		},
	}
	if *authorized != "" {
		raw, err := os.ReadFile(*authorized)
		if err != nil {
			log.Fatal(err)
		}
		allowed := map[string]bool{}
		for len(raw) > 0 {
			pub, _, _, rest, err := ssh.ParseAuthorizedKey(raw)
			if err != nil {
				break
			}
			allowed[string(pub.Marshal())] = true
			raw = rest
		}
		cfg.PublicKeyCallback = func(c ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if allowed[string(key.Marshal())] {
				return nil, nil
			}
			return nil, fmt.Errorf("未知公钥")
		}
	}
	cfg.AddHostKey(signer)

	if *knownHostsOut != "" {
		if err := os.MkdirAll(filepath.Dir(*knownHostsOut), 0o700); err != nil {
			log.Fatal(err)
		}
		line := knownhosts.Line([]string{*addr}, signer.PublicKey())
		if err := os.WriteFile(*knownHostsOut, []byte(line+"\n"), 0o600); err != nil {
			log.Fatal(err)
		}
	}

	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("devsshd listening on %s (user=%s) fp=%s", ln.Addr(), *user, ssh.FingerprintSHA256(signer.PublicKey()))
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go serveConn(conn, cfg, *root)
	}
}

func serveConn(conn net.Conn, cfg *ssh.ServerConfig, root string) {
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
			go serveSession(ch, requests, root)
		case "direct-tcpip":
			go serveDirect(newCh)
		default:
			newCh.Reject(ssh.UnknownChannelType, "unsupported")
		}
	}
}

func serveDirect(newCh ssh.NewChannel) {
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
	out, err := net.Dial("tcp", net.JoinHostPort(payload.DestAddr, fmt.Sprint(payload.DestPort)))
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

func serveSession(ch ssh.Channel, requests <-chan *ssh.Request, root string) {
	defer ch.Close()
	for req := range requests {
		switch req.Type {
		case "pty-req", "window-change", "env":
			req.Reply(true, nil)
		case "shell":
			req.Reply(true, nil)
			go startShell(ch)
		case "subsystem":
			var payload struct{ Name string }
			if err := ssh.Unmarshal(req.Payload, &payload); err != nil || payload.Name != "sftp" {
				req.Reply(false, nil)
				continue
			}
			req.Reply(true, nil)
			srv, err := sftp.NewServer(ch, sftp.WithServerWorkingDirectory(root))
			if err != nil {
				return
			}
			if err := srv.Serve(); err != nil && !errors.Is(err, io.EOF) {
				_ = err
			}
			srv.Close()
			return
		default:
			req.Reply(false, nil)
		}
	}
}

// 一个够用的假 shell：回显输入，并支持几行固定输出，便于肉眼确认渲染。
func startShell(ch ssh.Channel) {
	io.WriteString(ch, "\x1b[32mEmTerm dev server\x1b[0m\r\n")
	io.WriteString(ch, "中文、emoji 😀、颜色 \x1b[31mred\x1b[0m \x1b[1;34mbold blue\x1b[0m\r\n")
	io.WriteString(ch, "demo@dev:~$ ")
	buf := make([]byte, 1024)
	for {
		n, err := ch.Read(buf)
		if n > 0 {
			io.WriteString(ch, string(buf[:n])+fmt.Sprint(""))
		}
		if err != nil {
			return
		}
	}
}
