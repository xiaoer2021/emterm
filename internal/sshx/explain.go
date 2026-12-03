package sshx

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"golang.org/x/crypto/ssh/knownhosts"
)

// Explain 把底层英文错误翻译成「原因 + 该怎么办」的中文提示，并保留技术细节。
func Explain(err error) error {
	if err == nil {
		return nil
	}
	if hasCJK(err.Error()) {
		return err
	}

	if details := explainKnown(err); details != "" {
		var ue *UntrustedHostError
		if errors.As(err, &ue) {
			return err
		}
		return fmt.Errorf("%s\n技术细节：%v", details, err)
	}
	return fmt.Errorf("操作失败，原因未识别。\n技术细节：%v", err)
}

func hasCJK(s string) bool {
	for _, r := range s {
		if r >= 0x4E00 && r <= 0x9FFF {
			return true
		}
	}
	return false
}

func explainKnown(err error) string {
	msg := strings.ToLower(err.Error())

	// 主机密钥
	var keyErr *knownhosts.KeyError
	if errors.As(err, &keyErr) && len(keyErr.Want) > 0 {
		return "主机密钥不匹配：这次连到的服务器密钥和以前记录的不一样。可能是服务器重装了系统，也可能是有人在中间人攻击。确认无误后，删除 known_hosts 里对应的旧记录再连。"
	}

	// 本地文件
	if errors.Is(err, fs.ErrNotExist) {
		return "本地文件或目录不存在。"
	}
	if errors.Is(err, fs.ErrPermission) || strings.Contains(msg, "access is denied") {
		return "没有权限：当前 Windows 账户无权访问这个本地路径。"
	}

	switch {
	// 认证
	case strings.Contains(msg, "unable to authenticate"),
		strings.Contains(msg, "no supported methods remain"),
		strings.Contains(msg, "no supported methods"):
		return "认证失败：服务器拒绝了登录凭据。请依次检查：① 密码是否输错或已过期；② 这个账号是否只允许密钥登录；③ 服务器是否限制了登录的 IP。"
	case strings.Contains(msg, "too many authentication failures"):
		return "认证次数过多：服务器拒绝了太多次尝试，通常要等几分钟或换网络再来。"

	// 网络
	case strings.Contains(msg, "connection refused"), strings.Contains(msg, "actively refused"),
		strings.Contains(msg, "no connection could be made"):
		return "连接被拒绝：目标端口没有服务在监听。多半是 sshd 没启动、端口填错了，或者被防火墙挡住。"
	case strings.Contains(msg, "i/o timeout"), strings.Contains(msg, "timeout"):
		return "连接超时：15 秒内服务器没有响应。检查 IP/端口是否正确、机器是否在线、防火墙是否放行。"
	case strings.Contains(msg, "no such host"), strings.Contains(msg, "no address associated"):
		return "域名解析失败：找不到这个主机名。检查拼写，或改用 IP 直连。"
	case strings.Contains(msg, "network is unreachable"), strings.Contains(msg, "no route to host"):
		return "网络不可达：本机到目标之间没有路由，检查网络/VPN 是否连上。"
	case strings.Contains(msg, "connection reset by peer"), strings.Contains(msg, "broken pipe"):
		return "连接被对方重置：服务器主动断开了，可能是连接数限制、风控，或者网络中间设备干预。"
	case strings.Contains(msg, "connection closed"), strings.Contains(msg, "eof"):
		return "连接已断开：服务器关闭了会话。"

	// 私钥
	case strings.Contains(msg, "passphrase"):
		return "私钥需要口令：请在会话里填写私钥口令。"
	case strings.Contains(msg, "no key found"), strings.Contains(msg, "ssh: parse"),
		strings.Contains(msg, "not a valid key"):
		return "私钥文件无法解析：格式不对，或不是 OpenSSH/PEM 格式的私钥。"

	// SFTP
	case strings.Contains(msg, "subsystem request failed"), strings.Contains(msg, "subsystem"):
		return "服务器没有启用 SFTP：需要在 sshd_config 里配置 Subsystem sftp。"
	case strings.Contains(msg, "file does not exist"), strings.Contains(msg, "no such file"):
		return "远程路径不存在：检查路径是否被删除或改名。"
	case strings.Contains(msg, "permission denied"):
		return "远程权限不足：当前用户对目标路径没有读/写权限，检查文件属主和权限位。"
	case strings.Contains(msg, "no space left"):
		return "空间不足：目标磁盘已写满。"
	case strings.Contains(msg, "file already exists"):
		return "目标已存在同名文件。"
	case strings.Contains(msg, "not a directory"):
		return "路径不是目录。"
	case strings.Contains(msg, "is a directory"):
		return "这是一个目录，不能按文件处理。"
	}

	return ""
}

// ExplainLocal 用于本地文件操作，附带路径信息。
func ExplainLocal(err error, p string) error {
	if err == nil {
		return nil
	}
	reason := explainKnown(err)
	if reason == "" {
		reason = "本地操作失败。"
	}
	return fmt.Errorf("%s\n路径：%s\n技术细节：%v", reason, p, err)
}
