package sshx

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"sync"

	"golang.org/x/crypto/ssh"

	"emterm/internal/store"
)

type Forwarder struct {
	client *ssh.Client

	mu      sync.Mutex
	listens map[string]net.Listener
	closed  bool
}

func NewForwarder(c *ssh.Client) *Forwarder {
	return &Forwarder{client: c, listens: map[string]net.Listener{}}
}

func RuleKey(r store.Forward) string {
	return fmt.Sprintf("%s:%s:%d", r.Type, r.ListenHost, r.ListenPort)
}

type ForwardInfo struct {
	Key      string        `json:"key"`
	Rule     store.Forward `json:"rule"`
	ListenAt string        `json:"listenAt"`
}

func (f *Forwarder) Start(r store.Forward) (ForwardInfo, error) {
	key := RuleKey(r)
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		return ForwardInfo{}, errors.New("连接已关闭")
	}
	if _, ok := f.listens[key]; ok {
		f.mu.Unlock()
		return ForwardInfo{}, fmt.Errorf("转发 %s 已在运行", key)
	}
	f.mu.Unlock()

	info := ForwardInfo{Key: key, Rule: r}

	switch r.Type {
	case store.ForwardLocal:
		addr := fmt.Sprintf("%s:%d", defaultHost(r.ListenHost), r.ListenPort)
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			return info, err
		}
		info.ListenAt = ln.Addr().String()
		if err := f.track(key, ln); err != nil {
			ln.Close()
			return info, err
		}
		go f.serveLocal(ln, r.DestHost, r.DestPort)

	case store.ForwardRemote:
		addr := fmt.Sprintf("%s:%d", defaultHost(r.ListenHost), r.ListenPort)
		ln, err := f.client.Listen("tcp", addr)
		if err != nil {
			return info, err
		}
		info.ListenAt = addr
		if err := f.track(key, ln); err != nil {
			ln.Close()
			return info, err
		}
		go f.serveRemote(ln, r.DestHost, r.DestPort)

	case store.ForwardSocks:
		addr := fmt.Sprintf("%s:%d", defaultHost(r.ListenHost), r.ListenPort)
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			return info, err
		}
		info.ListenAt = ln.Addr().String()
		if err := f.track(key, ln); err != nil {
			ln.Close()
			return info, err
		}
		go f.serveSocks(ln)

	default:
		return info, fmt.Errorf("未知的转发类型: %s", r.Type)
	}

	return info, nil
}

func (f *Forwarder) track(key string, ln net.Listener) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return errors.New("连接已关闭")
	}
	f.listens[key] = ln
	return nil
}

func (f *Forwarder) Serve(key string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ln, ok := f.listens[key]
	if !ok {
		return "", false
	}
	return ln.Addr().String(), true
}

func (f *Forwarder) Stop(key string) error {
	f.mu.Lock()
	ln, ok := f.listens[key]
	delete(f.listens, key)
	f.mu.Unlock()
	if !ok {
		return fmt.Errorf("转发 %s 未在运行", key)
	}
	return ln.Close()
}

func (f *Forwarder) Close() {
	f.mu.Lock()
	f.closed = true
	lns := make([]net.Listener, 0, len(f.listens))
	for _, ln := range f.listens {
		lns = append(lns, ln)
	}
	f.listens = map[string]net.Listener{}
	f.mu.Unlock()
	for _, ln := range lns {
		_ = ln.Close()
	}
}

func (f *Forwarder) serveLocal(ln net.Listener, destHost string, destPort int) {
	dest := net.JoinHostPort(destHost, strconv.Itoa(destPort))
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go func(c net.Conn) {
			remote, err := f.client.Dial("tcp", dest)
			if err != nil {
				c.Close()
				return
			}
			pipeBoth(c, remote)
		}(conn)
	}
}

func (f *Forwarder) serveRemote(ln net.Listener, destHost string, destPort int) {
	dest := net.JoinHostPort(destHost, strconv.Itoa(destPort))
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go func(c net.Conn) {
			local, err := net.Dial("tcp", dest)
			if err != nil {
				c.Close()
				return
			}
			pipeBoth(c, local)
		}(conn)
	}
}

func (f *Forwarder) serveSocks(ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go f.handleSocks(conn)
	}
}

func (f *Forwarder) handleSocks(c net.Conn) {
	defer c.Close()

	hdr := make([]byte, 2)
	if _, err := io.ReadFull(c, hdr); err != nil || hdr[0] != 5 {
		return
	}
	methods := make([]byte, int(hdr[1]))
	if _, err := io.ReadFull(c, methods); err != nil {
		return
	}
	if _, err := c.Write([]byte{5, 0}); err != nil {
		return
	}

	req := make([]byte, 4)
	if _, err := io.ReadFull(c, req); err != nil || req[0] != 5 || req[1] != 1 {
		return
	}

	var host string
	switch req[3] {
	case 1:
		b := make([]byte, 4)
		if _, err := io.ReadFull(c, b); err != nil {
			return
		}
		host = net.IP(b).String()
	case 3:
		lb := make([]byte, 1)
		if _, err := io.ReadFull(c, lb); err != nil {
			return
		}
		name := make([]byte, int(lb[0]))
		if _, err := io.ReadFull(c, name); err != nil {
			return
		}
		host = string(name)
	case 4:
		b := make([]byte, 16)
		if _, err := io.ReadFull(c, b); err != nil {
			return
		}
		host = net.IP(b).String()
	default:
		return
	}

	pb := make([]byte, 2)
	if _, err := io.ReadFull(c, pb); err != nil {
		return
	}
	port := binary.BigEndian.Uint16(pb)

	remote, err := f.client.Dial("tcp", net.JoinHostPort(host, strconv.Itoa(int(port))))
	if err != nil {
		c.Write([]byte{5, 4, 0, 1, 0, 0, 0, 0, 0, 0})
		return
	}
	if _, err := c.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0}); err != nil {
		remote.Close()
		return
	}
	pipeBoth(c, remote)
}

func pipeBoth(a, b net.Conn) {
	done := make(chan struct{}, 2)
	cp := func(dst, src net.Conn) {
		_, _ = io.Copy(dst, src)
		done <- struct{}{}
	}
	go cp(a, b)
	go cp(b, a)
	<-done
	_ = a.Close()
	_ = b.Close()
	<-done
}

func defaultHost(h string) string {
	if h == "" {
		return "127.0.0.1"
	}
	return h
}
