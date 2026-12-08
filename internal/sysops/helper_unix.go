//go:build linux

package sysops

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/Enteral11/nodepanel/internal/brand"
	"github.com/Enteral11/nodepanel/internal/store"
)

var panelPortMu sync.Mutex

// ServeHelper runs the least-privilege root helper over a Unix socket with
// SO_PEERCRED UID verification matching the unprivileged web user.
func ServeHelper(dataRoot string) error {
	if os.Geteuid() != 0 {
		return errors.New("root helper 必须以 root 运行")
	}
	webUser := os.Getenv("IVPN_WEB_USER")
	if webUser == "" {
		webUser = brand.WebUser()
	}
	acct, err := user.Lookup(webUser)
	if err != nil {
		return fmt.Errorf("找不到面板运行用户 %s: %w", webUser, err)
	}
	uid, _ := strconv.Atoi(acct.Uid)
	gid, _ := strconv.Atoi(acct.Gid)

	sockPath := HelperSocketPath()
	if err := os.MkdirAll(filepath.Dir(sockPath), 0o755); err != nil {
		return err
	}
	if fi, err := os.Lstat(sockPath); err == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			return fmt.Errorf("helper socket 路径已被非 socket 文件占用：%s", sockPath)
		}
		_ = os.Remove(sockPath)
	}
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		return err
	}
	defer func() {
		_ = ln.Close()
		_ = os.Remove(sockPath)
	}()
	_ = os.Chown(sockPath, 0, gid)
	_ = os.Chmod(sockPath, 0o660)

	for {
		conn, err := ln.Accept()
		if err != nil {
			return err
		}
		go handleHelperConn(conn, uid, dataRoot)
	}
}

func peerUID(conn net.Conn) (int, error) {
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		return -1, errors.New("not a unix socket")
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return -1, err
	}
	var cred *syscall.Ucred
	var sockErr error
	err = raw.Control(func(fd uintptr) {
		cred, sockErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	})
	if err != nil {
		return -1, err
	}
	if sockErr != nil {
		return -1, sockErr
	}
	return int(cred.Uid), nil
}

func handleHelperConn(conn net.Conn, allowedUID int, dataRoot string) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	send := func(ok bool, res map[string]any, errMsg string) {
		b, _ := json.Marshal(map[string]any{"ok": ok, "result": res, "error": errMsg})
		_, _ = conn.Write(append(b, '\n'))
	}
	uid, err := peerUID(conn)
	if err != nil || uid != allowedUID {
		send(false, nil, "调用者身份不正确")
		return
	}
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil && len(line) == 0 {
		send(false, nil, "请求读取失败")
		return
	}
	var req map[string]any
	if err := json.Unmarshal(line, &req); err != nil {
		send(false, nil, "请求格式错误")
		return
	}
	res, err := dispatchHelper(req, dataRoot)
	if err != nil {
		send(false, nil, err.Error())
		return
	}
	send(true, res, "")
}

func allowedFirewallRules(dataRoot string) map[string]bool {
	rules := map[string]bool{
		"443/tcp": true, "443/udp": true, "8443/tcp": true,
		"2096/tcp": true, "2053/udp": true,
	}
	if st, err := store.Open(dataRoot); err == nil {
		defer st.Close()
		settings := st.AllSettings()
		for _, k := range []string{
			"listen_port_vless-reality", "listen_port_hysteria2",
			"listen_port_anytls", "listen_port_tuic",
		} {
			if p, err := strconv.Atoi(settings[k]); err == nil && p >= 1 && p <= 65535 {
				proto := "tcp"
				if k == "listen_port_hysteria2" || k == "listen_port_tuic" {
					proto = "udp"
				}
				rules[fmt.Sprintf("%d/%s", p, proto)] = true
			}
		}
	}
	return rules
}

func dispatchHelper(req map[string]any, dataRoot string) (map[string]any, error) {
	action, _ := req["action"].(string)
	switch action {
	case "restart_singbox":
		if code, out, er := RunCmd(30*time.Second, "systemctl", "restart", "sing-box"); code != 0 {
			return nil, errors.New(firstNonEmpty(er, out, "sing-box 重启失败"))
		}
		if code, _, _ := RunCmd(10*time.Second, "systemctl", "is-active", "--quiet", "sing-box"); code != 0 {
			return nil, errors.New("sing-box 未处于运行状态")
		}
		return map[string]any{"active": true}, nil
	case "firewall":
		op, _ := req["operation"].(string)
		proto, _ := req["proto"].(string)
		portF, _ := req["port"].(float64)
		port := int(portF)
		if !allowedFirewallRules(dataRoot)[fmt.Sprintf("%d/%s", port, proto)] {
			return nil, errors.New("该端口不属于受支持的 VPN 协议")
		}
		if op == "add" {
			return map[string]any{"changed": true}, OpenPort(port, proto)
		}
		if op == "remove" {
			return map[string]any{"changed": true}, ClosePort(port, proto)
		}
		return nil, errors.New("非法防火墙操作")
	case "change_panel_port":
		portF, _ := req["port"].(float64)
		port := int(portF)
		if port < 1024 || port > 65535 || port == ACMEPort {
			return nil, errors.New("面板端口必须在 1024 到 65535 之间，且不能是 80")
		}
		oldPort := PanelPort(dataRoot)
		if port == oldPort {
			return map[string]any{"scheduled": false, "old_port": oldPort, "new_port": port}, nil
		}
		if !panelPortMu.TryLock() {
			return nil, errors.New("另一次端口切换正在进行")
		}
		exe, _ := os.Executable()
		go func() {
			defer panelPortMu.Unlock()
			time.Sleep(time.Second)
			_, _, _ = RunCmd(60*time.Second, exe, "set-port", strconv.Itoa(port))
		}()
		return map[string]any{"scheduled": true, "old_port": oldPort, "new_port": port}, nil
	case "start_update":
		if code, out, er := RunCmd(15*time.Second, "systemctl", "start", "--no-block", brand.ServiceUpdate+".service"); code != 0 {
			return nil, errors.New(firstNonEmpty(er, out, "启动更新服务失败"))
		}
		return map[string]any{"started": true}, nil
	default:
		return nil, errors.New("不支持的特权操作")
	}
}
