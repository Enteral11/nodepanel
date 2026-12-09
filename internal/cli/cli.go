// Package cli implements the single-binary NodePanel CLI (serve, preview, helper,
// info, init-admin, reset-password, reset-path, set-host, set-port, repair,
// relay, uplink, nat, update, set-update-repo, backup, restore).
package cli

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Enteral11/nodepanel/internal/brand"
	"github.com/Enteral11/nodepanel/internal/notify"
	"github.com/Enteral11/nodepanel/internal/singbox"
	"github.com/Enteral11/nodepanel/internal/store"
	"github.com/Enteral11/nodepanel/internal/sysops"
	"github.com/Enteral11/nodepanel/internal/web"
)

var repoSlugRe = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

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
	case "install":
		err = cmdInstall()
	case "has-admin":
		return cmdHasAdmin()
	case "public-host":
		err = cmdPublicHost()
	case "get-setting":
		err = cmdGetSetting(args[1:])
	case "set-setting":
		err = cmdSetSetting(args[1:])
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
	case "nat":
		err = cmdNat(args[1:])
	case "update":
		err = cmdUpdate(args[1:])
	case "set-update-repo":
		err = cmdSetUpdateRepo(args[1:])
	case "backup":
		err = cmdBackup(args[1:])
	case "restore":
		err = cmdRestore(args[1:])
	case "uninstall":
		err = cmdUninstall(args[1:])
	case "version", "--version", "-v":
		fmt.Printf("%s v%s (Go single-binary %s/%s)\n", brand.ProductName(), brand.Version, runtime.GOOS, runtime.GOARCH)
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
  serve              启动 HTTPS 面板服务（并周期采集流量与执行配额检查）
  preview            启动本地演示预览服务（零依赖，自动填充演示数据）
  helper             启动最小权限 root helper（Linux systemd 专用）

日常运维：
  info               查看登录地址、账号与需放行端口
  init-admin         初始化管理员账号
  reset-password     重置管理员密码
  reset-path         更换随机登录路径
  set-host <host>    更新服务器公网 IP 或自定义域名
  set-port <port>    切换面板 HTTPS 端口
  repair             重建 sing-box 配置并重启服务
  relay              配置或关闭住宅代理落地
  uplink             配置或关闭中转落地
  nat                配置或查看 NAT VPS 端口映射
  update             从 GitHub Releases 下载并校验 SHA-256 原地更新
  set-update-repo    配置更新仓库（默认 Enteral11/nodepanel）
  backup [file]      热备份面板数据库（WAL 安全快照）
  restore <file>     校验并从备份文件恢复数据库
  uninstall          干净卸载系统服务与程序（默认保留数据，--purge 全部清除）
  version            显示版本信息
`, brand.ProductName(), brand.Version, brand.CLIName())
}

func shouldManageSingbox(flagVal bool) bool {
	if flagVal || os.Getenv("IVPN_MANAGE_SINGBOX") == "1" {
		return true
	}
	if os.Getenv("IVPN_MANAGE_SINGBOX") == "0" {
		return false
	}
	// Auto-detect Docker / non-systemd Linux containers.
	if runtime.GOOS == "linux" {
		if _, err := os.Stat("/run/systemd/system"); err != nil {
			return true
		}
	}
	return false
}

func bootstrapManagedContainer(root string, st *store.Store) error {
	// 1. Ensure web/settings.json exists with login_path, asset_path, panel_port.
	ws := sysops.ReadWebSettings(root)
	patch := map[string]any{}
	if _, ok := ws["login_path"]; !ok || fmt.Sprint(ws["login_path"]) == "" {
		lp := strings.Trim(strings.TrimSpace(os.Getenv("IVPN_LOGIN_PATH")), "/")
		if lp == "" {
			b := make([]byte, 8)
			_, _ = rand.Read(b)
			lp = "login-" + hex.EncodeToString(b)
		}
		patch["login_path"] = lp
	}
	if _, ok := ws["asset_path"]; !ok {
		b := make([]byte, 16)
		_, _ = rand.Read(b)
		patch["asset_path"] = "assets-" + hex.EncodeToString(b)
	}
	if _, ok := ws["panel_port"]; !ok {
		port := 2083
		if p, err := strconv.Atoi(strings.TrimSpace(os.Getenv("IVPN_PANEL_PORT"))); err == nil && p >= 1 && p <= 65535 {
			port = p
		}
		patch["panel_port"] = port
	}
	if len(patch) > 0 {
		if _, err := sysops.SaveWebSettings(root, patch); err != nil {
			return err
		}
	}

	// 2. Auto-init admin on first container boot.
	if !st.HasAdmin() {
		user := strings.TrimSpace(os.Getenv("IVPN_ADMIN_USER"))
		if user == "" {
			user = "admin"
		}
		pass := strings.TrimSpace(os.Getenv("IVPN_ADMIN_PASSWORD"))
		if pass == "" {
			b := make([]byte, 9)
			_, _ = rand.Read(b)
			pass = hex.EncodeToString(b)
		}
		if err := st.CreateAdmin(user, pass); err != nil {
			return err
		}
		fmt.Printf("============================================================\n")
		fmt.Printf("NodePanel Docker 首次启动初始化完成\n")
		fmt.Printf("  登录路径：/%s\n", sysops.LoginPath(root))
		fmt.Printf("  管理账号：%s\n", user)
		fmt.Printf("  管理密码：%s\n", pass)
		fmt.Printf("============================================================\n")
	}

	// 3. Configure host, REALITY keys, SNI, proxy cert & sing-box config.
	if envHost := strings.TrimSpace(os.Getenv("IVPN_PUBLIC_HOST")); envHost != "" {
		if canon, err := sysops.CanonicalPublicHost(envHost); err == nil {
			_ = st.SetSetting("public_host", canon)
		}
	}
	settings := st.AllSettings()
	host := strings.TrimSpace(settings["public_host"])
	if host == "" || host == "SERVER_IP" {
		if detected := detectPublicIPv4(); detected != "" {
			host = detected
			_ = st.SetSetting("public_host", host)
		}
	}
	if err := singbox.EnsureRealityKeys(st); err != nil {
		return err
	}
	if strings.TrimSpace(settings["reality_sni"]) == "" {
		picked, err := singbox.PickSNI(nil)
		if err != nil {
			picked = singbox.FallbackSNI
			_ = st.SetSettings(map[string]string{"reality_sni": picked, "reality_sni_ok": "0"})
		} else {
			_ = st.SetSettings(map[string]string{"reality_sni": picked, "reality_sni_ok": "1"})
		}
	}
	certHost := host
	if certHost == "" || certHost == "SERVER_IP" {
		certHost = "localhost"
	}
	if err := singbox.EnsureCert(root, certHost); err != nil {
		return err
	}
	return singbox.Apply(root, st, true)
}

func cmdServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	addr := fs.String("addr", "", "监听地址（默认 :panel_port）")
	plainHTTP := fs.Bool("http", false, "以明文 HTTP 启动（仅限调试/反代/Docker）")
	manageSB := fs.Bool("manage-singbox", false, "在进程内直接托管 sing-box（Docker / 无 systemd 环境）")
	if err := fs.Parse(args); err != nil {
		return err
	}
	root := brand.DataRoot()
	st, err := store.Open(root)
	if err != nil {
		return err
	}
	defer st.Close()

	managed := !brand.PreviewMode() && shouldManageSingbox(*manageSB)
	var sup *singbox.Supervisor
	if managed {
		sup = singbox.EnableManaged(root)
		defer singbox.DisableManaged()
		if err := bootstrapManagedContainer(root, st); err != nil {
			fmt.Fprintf(os.Stderr, "警告：内置 sing-box 初始化未完成（稍后可在面板首页点击「检查并修复」）：%v\n", err)
		} else {
			fmt.Printf("NodePanel 内置 sing-box 进程托管已启动（running=%v）\n", sup.Running())
		}
	}

	srv, err := web.NewServer(root, st, brand.PreviewMode())
	if err != nil {
		return err
	}
	listenAddr := *addr
	if listenAddr == "" {
		listenAddr = fmt.Sprintf("0.0.0.0:%d", sysops.PanelPort(root))
	}

	stopTick := make(chan struct{})
	defer close(stopTick)
	if !brand.PreviewMode() {
		go func() {
			ticker := time.NewTicker(time.Minute)
			defer ticker.Stop()
			for {
				select {
				case <-stopTick:
					return
				case <-ticker.C:
					singbox.CollectStats(st)
					resets, _ := st.ProcessMonthlyResets()
					paused, _ := st.EnforceLimits()
					if len(resets) > 0 || len(paused) > 0 {
						_ = singbox.Apply(root, st, true)
					}
					settings := st.AllSettings()
					if len(paused) > 0 {
						notify.SendAsync(settings, "quota", "用户超限/到期已自动暂停",
							"受影响用户："+strings.Join(paused, "、"))
					}
					if warned, _ := st.CheckQuotaWarnings(); len(warned) > 0 {
						names := make([]string, 0, len(warned))
						for _, c := range warned {
							names = append(names, c.Name)
						}
						notify.SendAsync(settings, "quota", "用户流量已达 80% 预警",
							"接近配额上限的用户："+strings.Join(names, "、"))
					}
					if days, notAfter, ok := web.CertDaysRemaining(root); ok && days <= 7 {
						today := time.Now().Format(store.DateLayout)
						if settings["cert_warn_day"] != today {
							_ = st.SetSetting("cert_warn_day", today)
							notify.SendAsync(settings, "cert", "HTTPS 证书即将到期",
								fmt.Sprintf("当前面板证书剩余 %d 天（到期日 %s），请检查自动续期状态。", days, notAfter))
						}
					}
				}
			}
		}()
	}

	httpSrv := &http.Server{
		Addr:              listenAddr,
		Handler:           srv,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	// Graceful shutdown on SIGINT / SIGTERM (critical for Docker containers).
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigCh
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(ctx)
		if sup != nil {
			sup.Stop()
		}
	}()

	var serveErr error
	if *plainHTTP || brand.PreviewMode() {
		fmt.Printf("NodePanel Go v%s listening on http://%s/%s\n", brand.Version, listenAddr, sysops.LoginPath(root))
		serveErr = httpSrv.ListenAndServe()
	} else {
		cert := filepath.Join(root, "web", "panel-cert-current", "fullchain.pem")
		key := filepath.Join(root, "web", "panel-cert-current", "key.pem")
		tlsCfg, err := web.NewReloadingTLSConfig(cert, key)
		if err != nil {
			return fmt.Errorf("加载 HTTPS 证书失败：%w", err)
		}
		httpSrv.TLSConfig = tlsCfg
		fmt.Printf("NodePanel Go v%s listening on https://%s (TLS hot-reload enabled)\n", brand.Version, listenAddr)
		serveErr = httpSrv.ListenAndServeTLS("", "")
	}
	if errors.Is(serveErr, http.ErrServerClosed) {
		return nil
	}
	return serveErr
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
		"update_repo":        "Enteral11/nodepanel",
		"node_prefix":        "🇯🇵 日本-1",
	})
	if list, _ := st.ListClients(); len(list) == 0 {
		expMyPhone := time.Now().AddDate(0, 3, 0).Format("2006-01-02")
		expIpad := time.Now().AddDate(0, 0, 5).Format("2006-01-02")
		_, _ = st.AddClientFull("myphone", 50*(1<<30), expMyPhone, "我的 iPhone", 1)
		_, _ = st.AddClientFull("ipad_mom", 20*(1<<30), expIpad, "老妈 iPad", 15)
		_, _ = st.AddClientFull("macbook_dad", 0, "", "老爸 MacBook", 0)
		_ = st.SetClientEnabled("macbook_dad", false)
		_ = st.AddTraffic(map[string][2]int64{
			"myphone":     {2_400_000_000, 18_600_000_000},
			"ipad_mom":    {640_000_000, 5_100_000_000},
			"macbook_dad": {180_000_000, 1_420_000_000},
		})
		// Seed realistic 7-day daily traffic trend
		now := time.Now()
		trend := [][2]int64{
			{420_000_000, 2_850_000_000},
			{310_000_000, 1_940_000_000},
			{680_000_000, 4_620_000_000},
			{510_000_000, 3_410_000_000},
			{890_000_000, 5_840_000_000},
			{560_000_000, 3_790_000_000},
			{740_000_000, 4_920_000_000},
		}
		for i, pair := range trend {
			day := now.AddDate(0, 0, -(len(trend)-1-i)).Format("2006-01-02")
			_ = st.SetDailyTraffic(day, pair[0], pair[1])
		}
		// Seed sample audit & login logs
		st.RecordLogin("admin", "203.0.113.18", true)
		st.RecordLogin("admin", "198.51.100.42", false)
		st.RecordLogin("admin", "127.0.0.1", true)
		st.LogAction("add client", "myphone", "ok", "配额 50 GB")
		st.LogAction("set limits", "ipad_mom", "ok", "配额 20 GB / 有效期 "+expIpad)
		st.LogAction("toggle client", "macbook_dad", "ok", "paused")
		st.LogAction("repair", "singbox", "ok", "配置检查通过")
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
	fmt.Printf("当前版本：v%s\n", brand.Version)
	fmt.Printf("放行端口：%s, %d/TCP, %d/TCP\n",
		strings.Join(singbox.FirewallRules(settings), ", "), sysops.ACMEPort, port)
	return nil
}

func cmdInstall() error {
	root := brand.DataRoot()
	st, err := store.Open(root)
	if err != nil {
		return err
	}
	defer st.Close()

	settings := st.AllSettings()
	host := strings.TrimSpace(settings["public_host"])
	if host == "" || host == "SERVER_IP" {
		if detected := detectPublicIPv4(); detected != "" {
			host = detected
			_ = st.SetSetting("public_host", host)
		}
	}
	if err := singbox.EnsureRealityKeys(st); err != nil {
		return err
	}
	if strings.TrimSpace(settings["reality_sni"]) == "" {
		picked, err := singbox.PickSNI(nil)
		if err != nil {
			picked = singbox.FallbackSNI
			_ = st.SetSettings(map[string]string{"reality_sni": picked, "reality_sni_ok": "0"})
		} else {
			_ = st.SetSettings(map[string]string{"reality_sni": picked, "reality_sni_ok": "1"})
		}
	}
	certHost := host
	if certHost == "" || certHost == "SERVER_IP" {
		certHost = "localhost"
	}
	if err := singbox.EnsureCert(root, certHost); err != nil {
		return err
	}
	if err := singbox.Apply(root, st, false); err != nil {
		return err
	}
	fmt.Println("sing-box 初始化配置已生成并通过校验。")
	return nil
}

func detectPublicIPv4() string {
	c := &http.Client{Timeout: 5 * time.Second}
	for _, u := range []string{"https://api4.ipify.org", "https://ipv4.icanhazip.com", "https://4.ident.me"} {
		resp, err := c.Get(u)
		if err != nil {
			continue
		}
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 128))
		_ = resp.Body.Close()
		if ip, err := sysops.CanonicalPublicIPv4(strings.TrimSpace(string(b))); err == nil {
			return ip
		}
	}
	return ""
}

func cmdHasAdmin() int {
	st, err := store.Open(brand.DataRoot())
	if err != nil {
		return 1
	}
	defer st.Close()
	if st.HasAdmin() {
		fmt.Println(st.AdminUsername())
		return 0
	}
	return 1
}

func cmdPublicHost() error {
	st, err := store.Open(brand.DataRoot())
	if err != nil {
		return err
	}
	defer st.Close()
	fmt.Println(singbox.PublicHost(st.AllSettings()))
	return nil
}

func cmdGetSetting(args []string) error {
	if len(args) != 1 {
		return errors.New("用法：nodepanel get-setting <key>")
	}
	st, err := store.Open(brand.DataRoot())
	if err != nil {
		return err
	}
	defer st.Close()
	fmt.Println(st.GetSetting(args[0], ""))
	return nil
}

func cmdSetSetting(args []string) error {
	if len(args) != 2 {
		return errors.New("用法：nodepanel set-setting <key> <value>")
	}
	st, err := store.Open(brand.DataRoot())
	if err != nil {
		return err
	}
	defer st.Close()
	return st.SetSetting(args[0], args[1])
}

func cmdInitAdmin(args []string) error {
	fs := flag.NewFlagSet("init-admin", flag.ContinueOnError)
	user := fs.String("username", "admin", "管理员账号")
	pw := fs.String("password", "", "管理员密码（留空随机生成）")
	pwStdin := fs.Bool("password-stdin", false, "从标准输入读取密码（避免出现在进程命令行）")
	if err := fs.Parse(args); err != nil {
		return err
	}
	st, err := store.Open(brand.DataRoot())
	if err != nil {
		return err
	}
	defer st.Close()
	pass := *pw
	if *pwStdin {
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && len(line) == 0 {
			return errors.New("从标准输入读取密码失败")
		}
		pass = strings.TrimRight(line, "\r\n")
	}
	if pass == "" {
		b := make([]byte, 9)
		_, _ = rand.Read(b)
		pass = hex.EncodeToString(b)
	}
	if err := st.CreateAdmin(*user, pass); err != nil {
		return err
	}
	fmt.Printf("管理员已初始化：%s\n", *user)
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
		return errors.New("用法：nodepanel set-host <公网IP或域名>")
	}
	host, err := sysops.CanonicalPublicHost(args[0])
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

func cmdNat(args []string) error {
	fs := flag.NewFlagSet("nat", flag.ContinueOnError)
	vlessListen := fs.Int("vless-listen", 0, "VLESS 本机监听端口")
	vlessPublic := fs.Int("vless-public", 0, "VLESS 公网映射端口")
	hy2Listen := fs.Int("hy2-listen", 0, "Hysteria2 本机监听端口")
	hy2Public := fs.Int("hy2-public", 0, "Hysteria2 公网映射端口")
	anytlsListen := fs.Int("anytls-listen", 0, "AnyTLS 本机监听端口")
	anytlsPublic := fs.Int("anytls-public", 0, "AnyTLS 公网映射端口")
	tuicListen := fs.Int("tuic-listen", 0, "TUIC 本机监听端口")
	tuicPublic := fs.Int("tuic-public", 0, "TUIC 公网映射端口")
	off := fs.Bool("off", false, "清除全部 NAT 端口映射并恢复默认端口")
	if err := fs.Parse(args); err != nil {
		return err
	}

	root := brand.DataRoot()
	st, err := store.Open(root)
	if err != nil {
		return err
	}
	defer st.Close()

	if len(args) == 0 {
		settings := st.AllSettings()
		fmt.Println("当前协议端口映射（监听 -> 公网）：")
		for _, p := range singbox.Protocols {
			fmt.Printf("  %-14s %d/%s -> %d/%s\n",
				p.Key, singbox.ProtocolPort(p, settings), strings.ToUpper(p.Proto),
				singbox.PublicProtocolPort(p, settings), strings.ToUpper(p.Proto))
		}
		return nil
	}

	updates := map[string]string{}
	if *off {
		for _, p := range singbox.Protocols {
			updates["listen_port_"+p.Key] = ""
			updates["public_port_"+p.Key] = ""
		}
	} else {
		pairs := []struct {
			key string
			val int
		}{
			{"listen_port_vless-reality", *vlessListen},
			{"public_port_vless-reality", *vlessPublic},
			{"listen_port_hysteria2", *hy2Listen},
			{"public_port_hysteria2", *hy2Public},
			{"listen_port_anytls", *anytlsListen},
			{"public_port_anytls", *anytlsPublic},
			{"listen_port_tuic", *tuicListen},
			{"public_port_tuic", *tuicPublic},
		}
		for _, item := range pairs {
			if item.val == 0 {
				continue
			}
			if item.val < 1 || item.val > 65535 {
				return fmt.Errorf("端口 %d 超出范围（1-65535）", item.val)
			}
			updates[item.key] = strconv.Itoa(item.val)
		}
		if len(updates) == 0 {
			return errors.New("请指定至少一个端口参数，或使用 --off 清除映射")
		}
	}

	if err := st.SetSettings(updates); err != nil {
		return err
	}
	if err := singbox.Apply(root, st, true); err != nil {
		return err
	}
	st.LogAction("nat", "ports", "ok", fmt.Sprintf("%d keys updated", len(updates)))
	fmt.Println("NAT 端口映射已更新并应用到 sing-box。")
	return nil
}

func cmdSetUpdateRepo(args []string) error {
	if len(args) != 1 || !repoSlugRe.MatchString(strings.TrimSpace(args[0])) {
		return errors.New("用法：nodepanel set-update-repo <owner/repo>（例如 Enteral11/nodepanel）")
	}
	repo := strings.TrimSpace(args[0])
	st, err := store.Open(brand.DataRoot())
	if err != nil {
		return err
	}
	defer st.Close()
	if err := st.SetSetting("update_repo", repo); err != nil {
		return err
	}
	fmt.Printf("更新仓库已设置为：%s\n", repo)
	return nil
}

func writeUpdateState(st *store.Store, state, msg string) {
	if st == nil {
		return
	}
	raw, _ := json.Marshal(map[string]string{
		"state":   state,
		"message": msg,
		"at":      time.Now().Format(store.TimeLayout),
	})
	_ = st.SetSetting("update_status", string(raw))
}

func cmdUpdate(args []string) error {
	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	targetVer := fs.String("version", "", "指定版本标签（如 v2.1.0，留空自动检查最新 Release）")
	repoFlag := fs.String("repo", "", "覆盖 GitHub 仓库（默认读取面板设置）")
	checkOnly := fs.Bool("check", false, "仅检查最新版本，不下载安装")
	if err := fs.Parse(args); err != nil {
		return err
	}

	root := brand.DataRoot()
	st, err := store.Open(root)
	if err != nil {
		return err
	}
	defer st.Close()

	repo := strings.TrimSpace(*repoFlag)
	if repo == "" {
		repo = strings.TrimSpace(st.GetSetting("update_repo", "Enteral11/nodepanel"))
	}
	if !repoSlugRe.MatchString(repo) {
		repo = "Enteral11/nodepanel"
	}

	writeUpdateState(st, "checking", "正在从 GitHub 检查最新版本…")
	apiURL := fmt.Sprintf("https://api.github.com/repos/%s/releases/latest", repo)
	if *targetVer != "" {
		apiURL = fmt.Sprintf("https://api.github.com/repos/%s/releases/tags/%s", repo, strings.TrimSpace(*targetVer))
	}
	client := &http.Client{Timeout: 30 * time.Second}
	req, err := http.NewRequest(http.MethodGet, apiURL, nil)
	if err != nil {
		writeUpdateState(st, "error", "构造更新请求失败："+err.Error())
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "NodePanel/"+brand.Version)
	resp, err := client.Do(req)
	if err != nil {
		writeUpdateState(st, "error", "连接 GitHub 失败："+err.Error())
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg := fmt.Sprintf("GitHub API 返回状态码 %d", resp.StatusCode)
		writeUpdateState(st, "error", msg)
		return errors.New(msg)
	}
	var rel struct {
		TagName string `json:"tag_name"`
		Assets  []struct {
			Name               string `json:"name"`
			BrowserDownloadURL string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		writeUpdateState(st, "error", "解析 Release 元数据失败："+err.Error())
		return err
	}
	if rel.TagName == "" {
		writeUpdateState(st, "error", "未找到有效版本标签")
		return errors.New("未找到有效版本标签")
	}
	if *checkOnly {
		fmt.Printf("当前版本：v%s\n最新版本：%s (%s)\n", brand.Version, rel.TagName, repo)
		return nil
	}
	if rel.TagName == "v"+brand.Version && *targetVer == "" {
		writeUpdateState(st, "done", fmt.Sprintf("当前已是最新版本 %s。", rel.TagName))
		fmt.Printf("当前已是最新版本 %s。\n", rel.TagName)
		return nil
	}

	assetName := fmt.Sprintf("nodepanel-%s-%s", runtime.GOOS, runtime.GOARCH)
	if runtime.GOOS == "windows" {
		assetName += ".exe"
	}
	binURL, sumURL := "", ""
	for _, a := range rel.Assets {
		if a.Name == assetName {
			binURL = a.BrowserDownloadURL
		} else if a.Name == "SHA256SUMS.txt" {
			sumURL = a.BrowserDownloadURL
		}
	}
	if binURL == "" {
		msg := fmt.Sprintf("Release %s 中未包含当前架构产物 %s", rel.TagName, assetName)
		writeUpdateState(st, "error", msg)
		return errors.New(msg)
	}

	writeUpdateState(st, "downloading", fmt.Sprintf("正在下载 %s (%s)…", assetName, rel.TagName))
	expectedHash := ""
	if sumURL != "" {
		if sumBytes, err := httpDownloadBytes(sumURL, 2<<20); err == nil {
			sc := bufio.NewScanner(strings.NewReader(string(sumBytes)))
			for sc.Scan() {
				fields := strings.Fields(sc.Text())
				if len(fields) >= 2 && strings.TrimPrefix(fields[1], "*") == assetName {
					expectedHash = strings.ToLower(fields[0])
					break
				}
			}
		}
	}
	if expectedHash == "" {
		msg := "缺少 SHA256SUMS.txt 校验项，已中止更新以确保安全"
		writeUpdateState(st, "error", msg)
		return errors.New(msg)
	}

	exePath, err := os.Executable()
	if err != nil {
		writeUpdateState(st, "error", "无法定位当前程序路径："+err.Error())
		return err
	}
	exePath, _ = filepath.EvalSymlinks(exePath)
	tmpBin := exePath + ".new-" + time.Now().Format("20060102150405")
	defer os.Remove(tmpBin)

	actualHash, err := httpDownloadFileWithSHA256(binURL, tmpBin)
	if err != nil {
		writeUpdateState(st, "error", "下载二进制失败："+err.Error())
		return err
	}
	writeUpdateState(st, "verifying", "正在校验 SHA-256 指纹…")
	if !strings.EqualFold(actualHash, expectedHash) {
		msg := fmt.Sprintf("SHA-256 校验失败：期望 %s，实际 %s", expectedHash, actualHash)
		writeUpdateState(st, "error", msg)
		return errors.New(msg)
	}
	if err := os.Chmod(tmpBin, 0o755); err != nil {
		writeUpdateState(st, "error", "设置可执行权限失败："+err.Error())
		return err
	}

	writeUpdateState(st, "installing", fmt.Sprintf("校验通过，正在替换为 %s 并重启服务…", rel.TagName))
	bakPath := exePath + ".bak"
	_ = os.Remove(bakPath)
	if err := os.Rename(exePath, bakPath); err != nil {
		writeUpdateState(st, "error", "备份旧版本失败："+err.Error())
		return err
	}
	if err := os.Rename(tmpBin, exePath); err != nil {
		_ = os.Rename(bakPath, exePath)
		writeUpdateState(st, "error", "替换二进制失败并已回滚："+err.Error())
		return err
	}
	_ = st.SetSetting("installed_release", rel.TagName)
	st.LogAction("update", rel.TagName, "ok", assetName)
	writeUpdateState(st, "done", fmt.Sprintf("已成功更新至 %s，正在重启服务…", rel.TagName))

	if runtime.GOOS == "linux" {
		_, _, _ = sysops.RunCmd(20*time.Second, "systemctl", "restart", brand.ServiceHelper)
		_, _, _ = sysops.RunCmd(20*time.Second, "systemctl", "restart", brand.ServiceWeb)
	}
	fmt.Printf("已成功更新至 %s（SHA-256 校验通过）。\n", rel.TagName)
	return nil
}

func httpDownloadBytes(url string, maxBytes int64) ([]byte, error) {
	c := &http.Client{Timeout: 60 * time.Second}
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "NodePanel/"+brand.Version)
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxBytes))
}

func httpDownloadFileWithSHA256(url, dst string) (string, error) {
	c := &http.Client{Timeout: 5 * time.Minute}
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "NodePanel/"+brand.Version)
	resp, err := c.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return "", err
	}
	defer out.Close()
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(out, h), resp.Body); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func cmdBackup(args []string) error {
	dst := fmt.Sprintf("nodepanel-backup-%s.db", time.Now().Format("20060102-150405"))
	if len(args) > 0 {
		dst = args[0]
	}
	st, err := store.Open(brand.DataRoot())
	if err != nil {
		return err
	}
	defer st.Close()
	if err := st.BackupTo(dst); err != nil {
		return err
	}
	fmt.Printf("热备份已写入：%s\n", dst)
	return nil
}

func cmdRestore(args []string) error {
	if len(args) != 1 {
		return errors.New("用法：nodepanel restore <备份文件>")
	}
	st, err := store.Open(brand.DataRoot())
	if err != nil {
		return err
	}
	defer st.Close()
	if err := st.RestoreFrom(args[0]); err != nil {
		return err
	}
	fmt.Println("数据库校验通过并已恢复。请执行 nodepanel repair 重建配置并重启服务。")
	return nil
}

func cmdUninstall(args []string) error {
	fs := flag.NewFlagSet("uninstall", flag.ContinueOnError)
	purge := fs.Bool("purge", false, "同时彻底删除数据目录、证书和 sing-box")
	yes := fs.Bool("yes", false, "跳过交互确认直接执行卸载")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if runtime.GOOS != "linux" {
		return errors.New("uninstall 命令仅适用于 Linux systemd 部署环境")
	}
	if os.Geteuid() != 0 {
		return errors.New("卸载需要 root 权限，请使用 sudo nodepanel uninstall")
	}
	if !*yes {
		fmt.Printf("即将卸载 %s 系统服务与程序", brand.ProductName())
		if *purge {
			fmt.Printf("（含 --purge：将彻底删除 %s 与证书目录）", brand.DataRoot())
		} else {
			fmt.Printf("（将保留数据目录 %s，便于日后重装）", brand.DataRoot())
		}
		fmt.Print("。确认继续？[y/N]: ")
		ans, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		ans = strings.ToLower(strings.TrimSpace(ans))
		if ans != "y" && ans != "yes" {
			fmt.Println("已取消卸载。")
			return nil
		}
	}

	units := []string{
		brand.ServiceWeb + ".service",
		brand.ServiceHelper + ".service",
		brand.ServiceUpdate + ".service",
		singbox.ServiceName + ".service",
		brand.CLIName() + "-cert-renew.timer",
		brand.CLIName() + "-cert-renew.service",
	}
	for _, u := range units {
		_, _, _ = sysops.RunCmd(15*time.Second, "systemctl", "disable", "--now", u)
		_ = os.Remove(filepath.Join("/etc/systemd/system", u))
	}
	_, _, _ = sysops.RunCmd(15*time.Second, "systemctl", "daemon-reload")

	for _, p := range []string{
		"/usr/local/libexec/" + brand.CLIName() + "-activate-panel-cert",
		"/usr/local/libexec/" + brand.CLIName() + "-renew-panel-cert",
		"/usr/local/libexec/" + brand.CLIName() + "-cert-renew",
		"/usr/local/bin/" + brand.CLIName(),
		"/usr/local/bin/" + brand.CLIName() + ".bak",
	} {
		_ = os.Remove(p)
	}
	if *purge {
		_ = os.RemoveAll(brand.DataRoot())
		_ = os.RemoveAll(brand.CertStore())
		_ = os.RemoveAll("/etc/nodepanel-acme")
		_ = os.Remove(brand.SingBoxBin())
		fmt.Printf("%s 已彻底卸载（含全部数据与证书）。\n", brand.ProductName())
	} else {
		fmt.Printf("%s 已卸载完成。数据目录 %s 已保留，如需彻底清除可加 --purge。\n", brand.ProductName(), brand.DataRoot())
	}
	return nil
}
