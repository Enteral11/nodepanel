package web

import (
	"net/http"
	"sort"
	"strings"

	"github.com/Enteral11/nodepanel/internal/brand"
	"github.com/Enteral11/nodepanel/internal/sysops"
)

func langCookieName() string { return brand.CLIName() + "_lang" }

// DetectLang determines the active UI language ("zh" or "en") from:
// 1. ?lang=en|zh query parameter
// 2. persistent nodepanel_lang cookie
// 3. browser Accept-Language header (defaults to "zh" when empty or Chinese)
func DetectLang(r *http.Request) string {
	if q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("lang"))); q == "en" || q == "zh" {
		return q
	}
	if c, err := r.Cookie(langCookieName()); err == nil {
		if v := strings.ToLower(strings.TrimSpace(c.Value)); v == "en" || v == "zh" {
			return v
		}
	}
	al := strings.ToLower(strings.TrimSpace(r.Header.Get("Accept-Language")))
	if al == "" {
		return "zh"
	}
	// Inspect first language preference tag.
	first := strings.TrimSpace(strings.Split(strings.Split(al, ",")[0], ";")[0])
	if strings.HasPrefix(first, "zh") {
		return "zh"
	}
	if strings.HasPrefix(first, "en") {
		return "en"
	}
	return "zh"
}

// SetLangCookie persists the selected UI language for 1 year.
func SetLangCookie(w http.ResponseWriter, r *http.Request, lang string) {
	if lang != "en" && lang != "zh" {
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     langCookieName(),
		Value:    lang,
		Path:     "/",
		MaxAge:   365 * 86400,
		HttpOnly: false,
		SameSite: http.SameSiteLaxMode,
		Secure:   sysops.IsSecureRequest(r),
	})
}

type i18nPair struct{ zh, en string }

var enCatalog = []i18nPair{
	// HTML lang & Brand
	{`lang="zh-CN"`, `lang="en"`},
	{`节点面板`, `NodePanel`},

	// Navigation & Header
	{`>概览<`, `>Overview<`},
	{`>用户<`, `>Users<`},
	{`>中转/落地<`, `>Egress<`},
	{`>中转 / 落地<`, `>Relay & Egress<`},
	{`>设置<`, `>Settings<`},
	{`>退出<`, `>Sign Out<`},
	{`管理菜单`, `Main Navigation`},
	{`手机管理菜单`, `Mobile Navigation`},

	// Login & 2FA
	{`<title>登录</title>`, `<title>Sign In</title>`},
	{`<h1>登录</h1>`, `<h1>Sign In</h1>`},
	{`>登录<`, `>Sign In<`},
	{`<title>两步验证</title>`, `<title>Two-Factor Auth</title>`},
	{`<h1>两步验证</h1>`, `<h1>Two-Factor Authentication</h1>`},
	{`两步验证（2FA）`, `Two-Factor Authentication (2FA)`},
	{`6 位动态验证码或一次性恢复码`, `6-digit Authenticator Code or Recovery Code`},
	{`例如：123456 或 ABCD-EF12`, `e.g. 123456 or ABCD-EF12`},
	{`打开 Apple 密码 / Google Authenticator 查看当前验证码。`, `Open Apple Passwords or Google Authenticator for your current code.`},
	{`验证并进入`, `Verify & Sign In`},
	{`← 返回密码登录`, `← Back to Password Sign-In`},
	{`忘记密码？用 SSH 登录服务器后，运行安装完成时提示的重置命令。`, `Forgot password? SSH into your server and run nodepanel reset-password.`},
	{`账号或密码不正确。`, `Invalid username or password.`},
	{`验证码或恢复码不正确，请重试。`, `Invalid verification or recovery code.`},
	{`已强制所有设备下线，请重新登录。`, `All sessions have been signed out. Please sign in again.`},

	// Dashboard: Page head, alerts, stats, chart, users table, server card
	{`新手引导`, `Quick Guide`},
	{`检查并修复`, `Check & Repair`},
	{`正在检查…`, `Checking…`},
	{`更多帮助 ↗`, `More Help ↗`},
	{`还没有可用的用户。添加一个用户后，VPN 服务会自动启动。`, `No active users yet. Add a user to automatically start the VPN service.`},
	{`VPN 服务没有在运行。点「检查并修复」会重建配置并重新启动。`, `The VPN service is stopped. Click "Check & Repair" to rebuild config and restart.`},
	{`还没有收到任何流量。如果客户端连不上，请先到服务器商家后台的「防火墙 / 安全组」放行下方列出的端口。`, `No traffic recorded yet. If clients cannot connect, allow the firewall ports listed below in your VPS provider console.`},
	{`服务状态`, `Service Status`},
	{`运行中`, `Running`},
	{`未启动`, `Idle`},
	{`未运行`, `Stopped`},
	{`需处理`, `Action Needed`},
	{` 个可用`, ` active`},
	{`在线`, `Online`},
	{`近 3 分钟`, `Last 3 min`},
	{`累计流量`, `Total Traffic`},
	{`近 7 天流量趋势`, `7-Day Traffic Trend`},
	{`日峰值 `, `Peak `},
	{`添加用户`, `Add User`},
	{`>名称<`, `>Name<`},
	{`>状态<`, `>Status<`},
	{`>已用流量<`, `>Traffic<`},
	{`>最后活动<`, `>Last Seen<`},
	{`>已暂停<`, `>Paused<`},
	{`>可用<`, `>Active<`},
	{`>分享<`, `>Share<`},
	{`上限 `, `Quota `},
	{` · 每月 `, ` · Resets Day `},
	{` 日清零`, ``},
	{`至 `, `Exp `},
	{`暂无用户`, `No users yet`},
	{`>服务器<`, `>Server<`},
	{`连通性自检`, `Health Check`},
	{`服务器地址`, `Server Address`},
	{`自动探测`, `Auto-detected`},
	{`HTTPS 证书`, `HTTPS Certificate`},
	{`即将到期：剩余 `, `Expiring soon: `},
	{`剩余 `, `Valid for `},
	{` 天</span>`, ` days</span>`},
	{`有效期至 `, `Expires `},
	{`（支持零中断热加载）`, ` (zero-downtime hot reload)`},
	{`连接方式`, `Protocols`},
	{`日常连接`, `Primary`},
	{`弱网连接`, `Lossy Network`},
	{`兼容连接`, `Fallback`},
	{`低延迟连接`, `Low Latency`},
	{`需放行端口`, `Firewall Ports`},
	{`在服务器商家后台的防火墙 / 安全组放行。`, `Open these ports in your VPS firewall / security group. `},
	{` 用于证书续期，`, ` is for ACME renewal, `},
	{` 是管理页面和订阅。`, ` serves the panel & subscriptions.`},

	// Users Page
	{`名称仅限英文、数字或下划线（最长 32 字符）。可设置流量上限、每月清零日与到期日期，超限或到期自动暂停。`, `Use letters, digits, or underscores (max 32 chars). Users exceeding quota or expiry are paused automatically.`},
	{`例如：mama 或 iphone`, `e.g. alice or iphone`},
	{`备注（可选）`, `Note (optional)`},
	{`例如：老妈 iPhone`, `e.g. Mom's iPhone`},
	{`每月自动清零日（可选）`, `Monthly Reset Day (optional)`},
	{`1–28（留空不清零）`, `1–28 (blank = off)`},
	{`流量上限（GB，可选）`, `Traffic Quota (GB, optional)`},
	{`留空表示不限流量`, `Blank for unlimited`},
	{`到期日期（可选）`, `Expiration Date (optional)`},
	{`>添加<`, `>Add<`},
	{`正在添加…`, `Adding…`},
	{`用户列表`, `Users`},
	{`搜索名称或备注…`, `Search name or note…`},
	{`>全部<`, `>All<`},
	{`>即将到期<`, `>Expiring<`},
	{`没有符合当前筛选条件的用户。`, `No users match the current filter.`},
	{`配额、备注与周期`, `Quota, Note & Cycle`},
	{`已用 `, `Used `},
	{`长期有效`, `No expiry`},
	{`到期：`, `Expires: `},
	{`（已过期）`, ` (Expired)`},
	{`不限流量`, `Unlimited traffic`},
	{`当前不限流量、长期有效`, `Unlimited traffic and no expiration`},
	{`。可随时设定上限，超额或到期将自动暂停。`, `. Set a quota or expiry anytime to auto-pause when reached.`},
	{`>备注<`, `>Note<`},
	{`每月清零日`, `Monthly Reset Day`},
	{`1–28（0关闭）`, `1–28 (0 = off)`},
	{`流量上限（GB）`, `Quota (GB)`},
	{`留空或 0 不限`, `Blank or 0 = unlimited`},
	{`到期日期`, `Expiration Date`},
	{`保存设置`, `Save Limits`},
	{`发给使用者`, `Share Setup Guide`},
	{`对方打开教程链接、输入访问码，按自己的设备一步步装好。两者请分开发送，例如链接发微信，访问码电话告知。`, `Send the guide link and access code separately. The recipient follows step-by-step instructions for their device.`},
	{`教程链接`, `Guide Link`},
	{`访问码`, `Access Code`},
	{`预览教程页 ↗`, `Preview Guide ↗`},
	{`订阅链接`, `Subscription URL`},
	{`已经会用客户端的人，直接在客户端「添加订阅」里粘贴或扫码即可，手机电脑共用。`, `Paste or scan in any supported client. Works across mobile and desktop.`},
	{`同一个链接，客户端会自动识别格式：Karing / sing-box / v2rayN 拿完整配置，Clash Verge 拿 Clash 配置。不用另外发一条。`, `Auto-detects client format: Karing, sing-box, v2rayN, and Clash Verge all work with this single link.`},
	{`用 Clash / Clash Verge 的看这里`, `Using Clash / Clash Verge?`},
	{`高级：单条协议链接（一般用不到）`, `Advanced: Individual Protocol URIs`},
	{`暂停使用`, `Pause`},
	{`恢复使用`, `Resume`},
	{`清零流量`, `Reset Traffic`},
	{`更多操作`, `More`},
	{`重置订阅链接`, `Rotate Subscription`},
	{`更换教程链接和访问码`, `Rotate Guide Code`},
	{`删除用户`, `Delete User`},
	{`已暂停。恢复使用后原来的链接立即生效，不需要重新发送。`, `Paused. Resuming immediately restores existing links.`},

	// Egress Page
	{`出网走向的两个可叠加功能：用户的连接方式和订阅链接始终不变，改完保存即生效。`, `Two stackable outbound routing options. Client configs and subscription URLs never change.`},
	{`叠加时流量走 用户 → 本机 → 落地机 → 住宅代理 → 目标。`, `Stacked path: Client → Entry → Landing → Residential Proxy → Target.`},
	{`出网策略`, `Outbound Policy`},
	{`住宅代理落地`, `Residential Proxy Exit`},
	{`把本机的出网流量交给住宅代理，网站看到的是代理的 IP。`, `Route outbound traffic through an upstream SOCKS5/HTTP residential proxy.`},
	{`用户的连接方式和订阅链接完全不用改。`, `User links remain completely unchanged.`},
	{`代理类型`, `Proxy Type`},
	{`关闭（直连）`, `Off (Direct)`},
	{`HTTP 代理`, `HTTP Proxy`},
	{`代理地址`, `Proxy Host`},
	{`住宅代理的域名或公网 IP`, `Proxy domain or public IP`},
	{`>端口<`, `>Port<`},
	{`如 1080`, `e.g. 1080`},
	{`用户名（可选）`, `Username (optional)`},
	{`不需要认证就留空`, `Leave blank if no auth`},
	{`密码（可选）`, `Password (optional)`},
	{`填了用户名就必须填密码`, `Required when username is set`},
	{`UDP 也走代理`, `Forward UDP via Proxy`},
	{`否（推荐）`, `No (Recommended)`},
	{`>否<`, `>No<`},
	{`>是<`, `>Yes<`},
	{`中转落地（本机作为入口机）`, `Relay Uplink (This Server as Entry)`},
	{`>协议<`, `>Protocol<`},
	{`落地机地址`, `Landing Host`},
	{`落地机的公网 IP 或域名`, `Landing server IP or domain`},
	{`公钥 pbk`, `Public Key (pbk)`},
	{`43 个字符`, `43 characters`},
	{`十六进制`, `Hex string`},
	{`混淆密码（可选）`, `Obfs Password (optional)`},
	{`允许内网地址`, `Allow Private IP`},
	{`保存更改`, `Save Changes`},
	{`正在保存…`, `Saving…`},
	{`我是落地机，导出接入参数`, `Export Parameters (As Landing Node)`},
	{`用哪个协议`, `Protocol`},
	{`中转用户名`, `Relay Username`},
	{`生成参数`, `Generate Parameters`},
	{`正在生成…`, `Generating…`},

	// Settings Page
	{`管理账号`, `Admin Account`},
	{`>账号<`, `>Username<`},
	{`当前密码`, `Current Password`},
	{`修改账号或密码都需要先验证当前密码。`, `Enter your current password to save changes.`},
	{`新密码`, `New Password`},
	{`不修改请留空`, `Leave blank to keep unchanged`},
	{`至少 8 位，建议字母和数字混合。`, `At least 8 characters.`},
	{`>显示<`, `>Show<`},
	{`>保存<`, `>Save<`},
	{`全部设备下线`, `Sign Out All Devices`},
	{`怀疑账号在陌生设备登录时，一键作废所有历史会话。`, `Invalidate every active session across all browsers and devices.`},
	{`全部下线`, `Sign Out All`},
	{`>已启用<`, `>Enabled<`},
	{`>未启用<`, `>Disabled<`},
	{`使用动态验证码保护管理面板`, `Protect your panel with time-based one-time passwords`},
	{`基于标准 RFC 6238 TOTP，零外部服务依赖，启用后同时生成 8 个一次性恢复码。`, `Standard RFC 6238 TOTP with zero external dependencies and 8 one-time recovery codes.`},
	{`开始配置`, `Set Up 2FA`},
	{`验证并启用`, `Verify & Enable`},
	{`关闭两步验证`, `Disable 2FA`},
	{`输入当前管理密码以关闭 2FA`, `Current password to disable 2FA`},
	{`请立即保存以下 8 个一次性恢复码（仅显示本次）`, `Save these 8 one-time recovery codes now (shown once)`},
	{`复制全部恢复码`, `Copy All Codes`},
	{`通知告警（Telegram / Webhook）`, `Alerts (Telegram / Webhook)`},
	{`留空表示不启用 Telegram`, `Leave blank to disable Telegram`},
	{`例如：123456789`, `e.g. 123456789`},
	{`通用 Webhook URL（可选）`, `Generic Webhook URL (optional)`},
	{`触发事件`, `Alert Events`},
	{`流量达 80% 预警与超限/到期暂停`, `80% quota warning & auto-pause`},
	{`连续登录失败安全告警`, `Repeated login failure alerts`},
	{`HTTPS 证书 7 天内到期提醒`, `HTTPS certificate expiring within 7 days`},
	{`保存告警配置`, `Save Alerts`},
	{`保存并测试发送`, `Save & Send Test`},
	{`系统信息`, `System Info`},
	{`登录地址`, `Login URL`},
	{`面板端口`, `Panel Port`},
	{`HTTPS，面板与订阅共用`, `HTTPS shared by panel & subscriptions`},
	{`伪装域名`, `REALITY SNI`},
	{`未设置`, `Not set`},
	{`版本更新`, `Software Update`},
	{`当前版本 `, `Current Version `},
	{`更新期间账号密码、用户和订阅链接都不会变。`, `Accounts, users, and subscription links are preserved during updates.`},
	{`检查并更新`, `Check & Update`},
	{`备份与恢复`, `Backup & Restore`},
	{`下载完整备份`, `Download Full Backup`},
	{`导出包含全部用户、流量记录与系统设置的 SQLite 数据库文件。`, `Export a WAL-safe SQLite snapshot containing all users, traffic, and settings.`},
	{`下载备份 (.db)`, `Download (.db)`},
	{`上传并恢复`, `Upload & Restore`},
	{`命令行救援`, `CLI Rescue Commands`},
	{`忘记密码或地址时，SSH 登录服务器执行，点命令即可复制：`, `Click any command to copy for SSH recovery:`},
	{`重置密码`, `Reset Password`},
	{`查看登录地址`, `Show Login URL`},
	{`修改端口`, `Change Port`},
	{`>备份<`, `>Backup<`},
	{`>恢复<`, `>Restore<`},
	{`一键卸载`, `Uninstall`},
	{`高级设置`, `Advanced Settings`},
	{`服务器地址（支持公网 IP 或自定义域名）`, `Server Address (Public IP or Custom Domain)`},
	{`节点名称前缀（可选）`, `Node Name Prefix (optional)`},
	{`管理页面端口`, `Panel Port`},
	{`保持登录`, `Session Lifetime (Days)`},
	{`弱网连接混淆密码`, `Hysteria2 Obfs Password`},
	{`更换伪装域名`, `Rotate REALITY SNI`},
	{`自动更换`, `Auto-Pick`},
	{`安全与操作日志`, `Security & Audit Logs`},
	{`最近登录记录`, `Recent Sign-Ins`},
	{`最近操作审计`, `Recent Admin Actions`},
	{`>时间<`, `>Time<`},
	{`>来源 IP<`, `>Source IP<`},
	{`>结果<`, `>Result<`},
	{`>成功<`, `>Success<`},
	{`>失败<`, `>Failed<`},
	{`>操作<`, `>Action<`},
	{`>目标<`, `>Target<`},
	{`>正常<`, `>OK<`},
	{`暂无登录记录。`, `No login records yet.`},
	{`暂无操作记录。`, `No audit records yet.`},

	// Common Controls & Relative Time
	{`>复制<`, `>Copy<`},
	{`>密码<`, `>Password<`},
	{`>刚刚<`, `>Just now<`},
	{` 分钟前`, ` min ago`},
	{` 小时前`, ` hr ago`},
	{` 天前`, ` d ago`},
}

var enReplacer = func() *strings.Replacer {
	sorted := append([]i18nPair(nil), enCatalog...)
	sort.SliceStable(sorted, func(i, j int) bool {
		return len(sorted[i].zh) > len(sorted[j].zh)
	})
	args := make([]string, 0, len(sorted)*2)
	for _, p := range sorted {
		args = append(args, p.zh, p.en)
	}
	return strings.NewReplacer(args...)
}()

// TranslateHTML translates rendered Chinese HTML into crisp English when lang == "en".
func TranslateHTML(html, lang string) string {
	if lang != "en" {
		return html
	}
	return enReplacer.Replace(html)
}
