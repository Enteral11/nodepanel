// Package cli implements the single-binary NodePanel CLI (serve, preview, helper,
// info, reset-password, reset-path, set-host, set-port, repair, relay, uplink, backup, restore).
package cli

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Enteral11/nodepanel/internal/brand"
	"github.com/Enteral11/nodepanel/internal/singbox"
	"github.com/Enteral11/nodepanel/internal/store"
	"github.com/Enteral11/nodepanel/internal/sysops"
	"github.com/Enteral11/nodepanel/internal/web"
)

func Run(args []string) int {
	if len(args) == 0 {
		printUsage()
		return 0
	}
	var err error
	switch args[0] {
	case "serve":
		err = cmdServe(args[1:])
	case "preview":
		err = cmdPreview(args[1:])
	case "helper":
		err = sysops.ServeHelper(brand.DataRoot())
	case "info":
		err = cmdInfo()
	case "init-admin":
		err = cmdInitAdmin(args[1:])
	case "reset-password":
		err = cmdResetPassword(args[1:])
	case "reset-path":
		err = cmdResetPath()
	case "set-host":
		err = cmdSetHost(args[1:])
	case "set-port":
		err = cmdSetPort(args[1:])
	case "repair":
		err = cmdRepair()
	case "relay":
		err = cmdRelay(args[1:])
	case "uplink":
		err = cmdUplink(args[1:])
	case "backup":
		err = cmdBackup(args[1:])
	case "restore":
		err = cmdRestore(args[1:])
	case "version", "--version", "-v":
		fmt.Printf("%s v%s (Go single-binary)\n", brand.ProductName(), brand.Version)
		return 0
	case "help", "-h", "--help":
		printUsage()
		return 0
	default:
		fmt.Fprintf(os.Stderr, "未知命令：%s\n\n", args[0])
		printUsage()
		return 2
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "错误：%v\n", err)
		return 1
	}
	return 0
}

func printUsage() {
	fmt.Printf(`%s v%s — 自建 VPN 面板（Go 单二进制版）

用法：
  %s <命令> [参数]

运行与服务：
  serve              启动 HTTPS 面板服务（并周期采集流量统计）
  preview            启动本地演示预览服务（零依赖，自动填充演示数据）
  helper             启动最小权限 root helper（Linux systemd 专用）

日常运维：
  info               查看登录地址、账号与需放行端口
  init-admin         初始化管理员账号
  reset-password     重置管理员密码
  reset-path         更换随机登录路径
  set-host <ip>      更新服务器公网 IPv4
  set-port <port>    切换面板 HTTPS 端口
  repair             重建 sing-box 配置并重启服务
  relay              配置或关闭住宅代理落地
  uplink             配置或关闭中转落地
  backup [file]      备份面板数据库
  restore <file>     从备份文件恢复数据库
  version            显示版本信息
`, brand.ProductName(), brand.Version, brand.CLIName())
}

func cmdServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	addr := fs.String("addr", "", "监听地址（默认 :panel_port）")
	plainHTTP := fs.Bool("http", false, "以明文 HTTP 启动（仅限调试/反代）")
	if err := fs.Parse(args); err != nil {
		return err
	}
	root := brand.DataRoot()
	st, err := store.Open(root)
	if err != nil {
		return err
	}
	defer st.Close()

	srv, err := web.NewServer(root, st, brand.PreviewMode())
	if err != nil {
		return err
	}
	listenAddr := *addr
	if listenAddr == "" {
		listenAddr = fmt.Sprintf("0.0.0.0:%d", sysops.PanelPort(root))
	}

	if !brand.PreviewMode() {
		go func() {
			ticker := time.NewTicker(time.Minute)
			defer ticker.Stop()
			for range ticker.C {
				singbox.CollectStats(st)
			}
		}()
	}

	httpSrv := &http.Server{
		Addr:              listenAddr,
		Handler:           srv,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	if *plainHTTP || brand.PreviewMode() {
		fmt.Printf("NodePanel Go v%s listening on http://%s%s\n", brand.Version, listenAddr, "/"+sysops.LoginPath(root))
		return httpSrv.ListenAndServe()
	}
	cert := filepath.Join(root, "web", "panel-cert-current", "fullchain.pem")
	key := filepath.Join(root, "web", "panel-cert-current", "key.pem")
	fmt.Printf("NodePanel Go v%s listening on https://%s\n", brand.Version, listenAddr)
	return httpSrv.ListenAndServeTLS(cert, key)
}

func cmdPreview(args []string) error {
	fs := flag.NewFlagSet("preview", flag.ContinueOnError)
	addr := fs.String("addr", "127.0.0.1:18443", "预览监听地址")
	dataDir := fs.String("data-dir", "", "临时数据目录（留空自动创建）")
	if err := fs.Parse(args); err != nil {
		return err
	}
	root := *dataDir
	if root == "" {
		tmp, err := os.MkdirTemp("", "nodepanel-go-preview-*")
		if err != nil {
			return err
		}
		root = tmp
	}
	st, err := store.Open(root)
	if err != nil {
		return err
	}
	defer st.Close()

	if !st.HasAdmin() {
		if err := st.CreateAdmin("admin", "Preview1234"); err != nil {
			return err
		}
	}
	_ = st.SetSettings(map[string]string{
		"public_host":        "panel.example.com",
		"reality_sni":        "www.example-cdn.com",
		"reality_sni_ok":     "1",
		"reality_public_key": "DEMOpubKEYplaceholderDEMOpubKEYplaceholder12",
		"reality_short_id":   "a1b2c3d4",
		"protocols":          "vless-reality,hysteria2",
		"session_days":       "30",
		"guide_seen":         "1",
		"installed_release":  "v" + brand.Version,
	})
	if list, _ := st.ListClients(); len(list) == 0 {
		_, _ = st.AddClient("myphone")
		_, _ = st.AddClient("ipad_mom")
		_, _ = st.AddClient("macbook_dad")
		_ = st.SetClientEnabled("macbook_dad", false)
		_ = st.AddTraffic(map[string][2]int64{
			"myphone":     {2_400_000_000, 18_600_000_000},
			"ipad_mom":    {640_000_000, 5_100_000_000},
			"macbook_dad": {180_000_000, 1_420_000_000},
		})
	}

	srv, err := web.NewServer(root, st, true)
	if err != nil {
		return err
	}
	fmt.Printf("NodePanel Go v%s Preview Server\n", brand.Version)
	fmt.Printf("  LOGIN_URL=http://%s/login\n", *addr)
	fmt.Printf("  ACCOUNT=admin / Preview1234\n")
	httpSrv := &http.Server{
		Addr:              *addr,
		Handler:           srv,
		ReadHeaderTimeout: 10 * time.Second,
	}
	return httpSrv.ListenAndServe()
}

func cmdInfo() error {
	root := brand.DataRoot()
	st, err := store.Open(root)
	if err != nil {
		return err
	}
	defer st.Close()
	settings := st.AllSettings()
	host := singbox.PublicHost(settings)
	port := sysops.PanelPort(root)
	auth, _ := sysops.Authority(host, port)
	fmt.Printf("面板地址：https://%s/%s\n", auth, sysops.LoginPath(root))
	fmt.Printf("管理账号：%s\n", st.AdminUsername())
	fmt.Printf("放行端口：%s, %d/TCP, %d/TCP\n",
		strings.Join(singbox.FirewallRules(settings), ", "), sysops.ACMEPort, port)
	return nil
}

func cmdInitAdmin(args []string) error {
	fs := flag.NewFlagSet("init-admin", flag.ContinueOnError)
	user := fs.String("username", "admin", "管理员账号")
	pw := fs.String("password", "", "管理员密码（留空随机生成）")
	if err := fs.Parse(args); err != nil {
		return err
	}
	st, err := store.Open(brand.DataRoot())
	if err != nil {
		return err
	}
	defer st.Close()
	pass := *pw
	if pass == "" {
		b := make([]byte, 9)
		_, _ = rand.Read(b)
		pass = hex.EncodeToString(b)
	}
	if err := st.CreateAdmin(*user, pass); err != nil {
		return err
	}
	fmt.Printf("管理员已初始化：%s / %s\n", *user, pass)
	return nil
}

func cmdResetPassword(args []string) error {
	st, err := store.Open(brand.DataRoot())
	if err != nil {
		return err
	}
	defer st.Close()
	user := st.AdminUsername()
	if user == "" {
		user = "admin"
	}
	pass := ""
	if len(args) > 0 {
		pass = args[0]
	} else {
		b := make([]byte, 9)
		_, _ = rand.Read(b)
		pass = hex.EncodeToString(b)
	}
	if err := st.CreateAdmin(user, pass); err != nil {
		return err
	}
	_, _ = st.BumpSessionEpoch()
	fmt.Printf("密码已重置：%s / %s\n", user, pass)
	return nil
}

func cmdResetPath() error {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	path := "login-" + hex.EncodeToString(b)
	if _, err := sysops.SaveWebSettings(brand.DataRoot(), map[string]any{"login_path": path}); err != nil {
		return err
	}
	fmt.Printf("新的登录路径：/%s\n", path)
	return nil
}

func cmdSetHost(args []string) error {
	if len(args) != 1 {
		return errors.New("用法：nodepanel set-host <公网IPv4>")
	}
	host, err := sysops.CanonicalPublicIPv4(args[0])
	if err != nil {
		return err
	}
	st, err := store.Open(brand.DataRoot())
	if err != nil {
		return err
	}
	defer st.Close()
	if err := st.SetSetting("public_host", host); err != nil {
		return err
	}
	fmt.Printf("服务器地址已更新为：%s\n", host)
	return nil
}

func cmdSetPort(args []string) error {
	if len(args) != 1 {
		return errors.New("用法：nodepanel set-port <1024-65535>")
	}
	port, err := strconv.Atoi(args[0])
	if err != nil || port < 1024 || port > 65535 || port == sysops.ACMEPort {
		return errors.New("端口必须在 1024 到 65535 之间且不能是 80")
	}
	root := brand.DataRoot()
	oldPort := sysops.PanelPort(root)
	if err := sysops.OpenPort(port, "tcp"); err != nil {
		return err
	}
	if _, err := sysops.SaveWebSettings(root, map[string]any{"panel_port": port}); err != nil {
		return err
	}
	if oldPort != port {
		_ = sysops.ClosePort(oldPort, "tcp")
	}
	_, _, _ = sysops.RunCmd(20*time.Second, "systemctl", "restart", brand.ServiceWeb)
	fmt.Printf("面板端口已切换为：%d\n", port)
	return nil
}

func cmdRepair() error {
	root := brand.DataRoot()
	st, err := store.Open(root)
	if err != nil {
		return err
	}
	defer st.Close()
	if err := singbox.Apply(root, st, true); err != nil {
		return err
	}
	fmt.Println("sing-box 配置已重建并重启成功。")
	return nil
}

func cmdRelay(args []string) error {
	st, err := store.Open(brand.DataRoot())
	if err != nil {
		return err
	}
	defer st.Close()
	if len(args) == 1 && args[0] == "--off" {
		_ = st.SetSettings(map[string]string{
			"relay_type": "", "relay_server": "", "relay_port": "",
			"relay_username": "", "relay_password": "", "relay_udp": "0", "relay_ok": "1",
		})
		if err := singbox.Apply(brand.DataRoot(), st, true); err != nil {
			return err
		}
		fmt.Println("已关闭住宅代理落地，恢复直连。")
		return nil
	}
	if len(args) < 3 {
		return errors.New("用法：nodepanel relay <socks5|http> <server> <port> [--username U] [--password P] [--udp] | nodepanel relay --off")
	}
	vals := map[string]string{
		"relay_type":   args[0],
		"relay_server": args[1],
		"relay_port":   args[2],
		"relay_udp":    "0",
	}
	for i := 3; i < len(args); i++ {
		switch args[i] {
		case "--username":
			if i+1 < len(args) {
				vals["relay_username"] = args[i+1]
				i++
			}
		case "--password":
			if i+1 < len(args) {
				vals["relay_password"] = args[i+1]
				i++
			}
		case "--udp":
			vals["relay_udp"] = "1"
		}
	}
	if _, err := sysops.ParseRelaySettings(vals); err != nil {
		return err
	}
	_ = st.SetSettings(vals)
	return singbox.Apply(brand.DataRoot(), st, true)
}

func cmdUplink(args []string) error {
	st, err := store.Open(brand.DataRoot())
	if err != nil {
		return err
	}
	defer st.Close()
	if len(args) == 1 && args[0] == "--off" {
		_ = st.SetSettings(map[string]string{
			"uplink_type": "", "uplink_server": "", "uplink_port": "", "uplink_uuid": "",
			"uplink_password": "", "uplink_sni": "", "uplink_public_key": "",
			"uplink_short_id": "", "uplink_hy2_obfs": "", "uplink_ok": "1",
		})
		if err := singbox.Apply(brand.DataRoot(), st, true); err != nil {
			return err
		}
		fmt.Println("已关闭中转落地，恢复直连。")
		return nil
	}
	return errors.New("请使用面板「中转/落地」页配置中转落地，或运行 nodepanel uplink --off 关闭")
}

func cmdBackup(args []string) error {
	src := filepath.Join(brand.DataRoot(), "web", "panel.db")
	dst := fmt.Sprintf("nodepanel-backup-%s.db", time.Now().Format("20060102-150405"))
	if len(args) > 0 {
		dst = args[0]
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer out.Close()
	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	fmt.Printf("备份已写入：%s\n", dst)
	return nil
}

func cmdRestore(args []string) error {
	if len(args) != 1 {
		return errors.New("用法：nodepanel restore <备份文件>")
	}
	data, err := os.ReadFile(args[0])
	if err != nil {
		return err
	}
	dst := filepath.Join(brand.DataRoot(), "web", "panel.db")
	if err := sysops.WritePrivateFile(dst, data, 0o600); err != nil {
		return err
	}
	fmt.Println("数据库已恢复。请执行 nodepanel repair 重建配置并重启服务。")
	return nil
}
