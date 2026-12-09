// Package links builds protocol share URIs, Base64 subscriptions, full sing-box JSON
// profiles, Clash.Meta YAML subscriptions, deep links, and client download catalogs.
package links

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"

	"github.com/Enteral11/nodepanel/internal/brand"
	"github.com/Enteral11/nodepanel/internal/singbox"
	"github.com/Enteral11/nodepanel/internal/store"
	"github.com/Enteral11/nodepanel/internal/sysops"
)

var (
	singboxJSONUA = regexp.MustCompile(`(?i)^(SFA|SFI|SFM|SFT|Karing)`)
	clashUA       = regexp.MustCompile(`(?i)^(clash|mihomo|meta|stash|clashx|clashn|clashfor)`)
)

type ConnectionMethod struct {
	Protocol singbox.Protocol
	Link     string
}

type AppInfo struct {
	Name  string
	Key   string
	Free  bool
	Where string
}

type PlatformInfo struct {
	Key     string
	Label   string
	Apps    []AppInfo
	Blocked bool
}

type DownloadOption struct {
	Label string
	URL   string
}

var Platforms = []PlatformInfo{
	{Key: "ios", Label: "iPhone / iPad", Blocked: true, Apps: []AppInfo{
		{Name: "sing-box MT", Key: "singbox-ios", Free: true, Where: "在 App Store 安装官方客户端"},
		{Name: "Karing", Key: "karing-ios", Free: true, Where: "在 App Store 安装"},
	}},
	{Key: "android", Label: "Android 手机 / 平板", Apps: []AppInfo{
		{Name: "Karing", Key: "karing-android", Free: true, Where: "推荐普通手机使用 64 位安装包"},
		{Name: "v2rayNG", Key: "v2rayng-android", Free: true, Where: "推荐普通手机使用 64 位安装包"},
	}},
	{Key: "windows", Label: "Windows 电脑", Apps: []AppInfo{
		{Name: "sing-box", Key: "singbox-windows", Free: true, Where: "下载官方图形客户端安装程序"},
		{Name: "v2rayN", Key: "v2rayn-windows", Free: true, Where: "下载压缩包，解压后运行 v2rayN.exe"},
	}},
	{Key: "mac", Label: "Mac 电脑", Apps: []AppInfo{
		{Name: "sing-box", Key: "singbox-mac", Free: true, Where: "通用安装包适用于 Apple 芯片和 Intel Mac"},
		{Name: "v2rayN", Key: "v2rayn-mac", Free: true, Where: "按 Mac 的芯片类型选择安装包"},
	}},
}

var Downloads = map[string][]DownloadOption{
	"singbox-ios": {{Label: "前往 App Store", URL: "https://apps.apple.com/us/app/sing-box-mt/id6785326793"}},
	"karing-ios":  {{Label: "前往 App Store", URL: "https://apps.apple.com/us/app/karing/id6472431552"}},
	"karing-android": {
		{Label: "下载 64 位版", URL: "/download/karing-android-arm64"},
		{Label: "旧设备 32 位版", URL: "/download/karing-android-armv7"},
	},
	"v2rayng-android": {
		{Label: "下载 64 位版", URL: "/download/v2rayng-android-arm64"},
		{Label: "旧设备 32 位版", URL: "/download/v2rayng-android-armv7"},
	},
	"singbox-windows": {
		{Label: "下载 x64 版", URL: "/download/singbox-windows-x64"},
		{Label: "Windows ARM 版", URL: "/download/singbox-windows-arm64"},
	},
	"v2rayn-windows": {
		{Label: "下载 x64 版", URL: "/download/v2rayn-windows-x64"},
		{Label: "Windows ARM 版", URL: "/download/v2rayn-windows-arm64"},
	},
	"singbox-mac": {{Label: "下载最新版", URL: "/download/singbox-mac"}},
	"v2rayn-mac": {
		{Label: "Apple 芯片版", URL: "/download/v2rayn-mac-arm64"},
		{Label: "Intel 芯片版", URL: "/download/v2rayn-mac-x64"},
	},
}

func WantsSingboxJSON(ua string) bool { return singboxJSONUA.MatchString(ua) }
func WantsClashYAML(ua string) bool   { return clashUA.MatchString(ua) }

func DetectPlatform(ua string) string {
	l := strings.ToLower(ua)
	switch {
	case strings.Contains(l, "iphone") || strings.Contains(l, "ipad") || strings.Contains(l, "ipod"):
		return "ios"
	case strings.Contains(l, "android"):
		return "android"
	case strings.Contains(l, "mac os") || strings.Contains(l, "macintosh"):
		return "mac"
	case strings.Contains(l, "windows"):
		return "windows"
	default:
		return ""
	}
}

func remark(p singbox.Protocol, clientName string, settings map[string]string) string {
	prefix := strings.TrimSpace(settings["node_prefix"])
	if prefix != "" {
		return prefix + " · " + p.SimpleName + "-" + clientName
	}
	return p.SimpleName + "-" + clientName
}

func nodeTag(p singbox.Protocol, settings map[string]string) string {
	prefix := strings.TrimSpace(settings["node_prefix"])
	if prefix != "" {
		return prefix + " · " + p.SimpleName
	}
	return p.SimpleName
}

func spiderX(settings map[string]string, c store.Client) string {
	sum := sha256.Sum256([]byte(settings["reality_public_key"] + "|" + c.SubToken))
	return "/" + hex.EncodeToString(sum[:])[:15]
}

func buildURI(scheme, userinfo, host string, port int, params map[string]string, rem, path string) string {
	auth, err := sysops.Authority(host, port)
	if err != nil {
		auth = fmt.Sprintf("%s:%d", host, port)
	}
	keys := make([]string, 0, len(params))
	for k, v := range params {
		if v != "" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, url.PathEscape(k)+"="+url.PathEscape(params[k]))
	}
	u := fmt.Sprintf("%s://%s@%s%s", scheme, userinfo, auth, path)
	if len(parts) > 0 {
		u += "?" + strings.Join(parts, "&")
	}
	return u + "#" + url.PathEscape(rem)
}

func ShareLink(key string, c store.Client, settings map[string]string, pin string) (string, error) {
	proto, ok := singbox.ByKey[key]
	if !ok {
		return "", fmt.Errorf("未知协议：%s", key)
	}
	host := singbox.PublicHost(settings)
	port := singbox.PublicProtocolPort(proto, settings)
	rem := remark(proto, c.Name, settings)
	sni := settings["reality_sni"]
	if sni == "" {
		sni = singbox.FallbackSNI
	}
	switch key {
	case "vless-reality":
		return buildURI("vless", c.UUID, host, port, map[string]string{
			"encryption": "none",
			"security":   "reality",
			"sni":        sni,
			"fp":         "chrome",
			"pbk":        settings["reality_public_key"],
			"sid":        settings["reality_short_id"],
			"spx":        spiderX(settings, c),
			"type":       "tcp",
			"flow":       "xtls-rprx-vision",
		}, rem, ""), nil
	case "hysteria2":
		params := map[string]string{"sni": host, "insecure": "1", "pinSHA256": pin}
		if obfs := settings["hy2_obfs"]; obfs != "" {
			params["obfs"] = "salamander"
			params["obfs-password"] = obfs
		}
		return buildURI("hysteria2", url.PathEscape(c.Password), host, port, params, rem, ""), nil
	case "anytls":
		return buildURI("anytls", url.PathEscape(c.Password), host, port, map[string]string{
			"sni": host, "insecure": "1",
		}, rem, "/"), nil
	case "tuic":
		return buildURI("tuic", c.UUID+":"+url.PathEscape(c.Password), host, port, map[string]string{
			"congestion_control": "bbr", "udp_relay_mode": "native", "alpn": "h3", "allow_insecure": "1",
		}, rem, ""), nil
	default:
		return "", fmt.Errorf("未知协议：%s", key)
	}
}

func ConnectionCardLinks(c store.Client, settings map[string]string, pin string, preview bool) []ConnectionMethod {
	var out []ConnectionMethod
	for _, k := range singbox.EnabledKeys(settings) {
		p := singbox.ByKey[k]
		supported := k == "vless-reality" || (k == "hysteria2" && (pin != "" || preview))
		link := ""
		if supported {
			link, _ = ShareLink(k, c, settings, pin)
		}
		out = append(out, ConnectionMethod{Protocol: p, Link: link})
	}
	return out
}

func SubscriptionBody(c store.Client, settings map[string]string, pin string) string {
	var b strings.Builder
	for _, k := range singbox.EnabledKeys(settings) {
		if k != "vless-reality" {
			continue
		}
		if u, err := ShareLink(k, c, settings, pin); err == nil {
			b.WriteString(u)
			b.WriteByte('\n')
		}
	}
	return base64.StdEncoding.EncodeToString([]byte(b.String()))
}

func ProfileTitleHeader(c store.Client, settings ...map[string]string) string {
	prefix := brand.ProductName()
	if len(settings) > 0 {
		if p := strings.TrimSpace(settings[0]["node_prefix"]); p != "" {
			prefix = p
		}
	}
	label := c.Name
	if strings.TrimSpace(c.Note) != "" {
		label = c.Note
	}
	title := prefix + " · " + label
	return "base64:" + base64.StdEncoding.EncodeToString([]byte(title))
}

func DeepLinks(subURL string) map[string]string {
	enc := url.QueryEscape(subURL)
	profile := url.QueryEscape(strings.TrimRight(subURL, "/") + "/singbox.json")
	sb := "sing-box://import-remote-profile?url=" + profile
	karing := "karing://install-config?url=" + enc + "&name=" + url.QueryEscape(brand.ProductName())
	return map[string]string{
		"singbox-ios":     sb,
		"singbox-mac":     sb,
		"singbox-windows": sb,
		"karing-ios":      karing,
		"karing-android":  karing,
	}
}

func selfSignedTLS(serverName, keyPin string, alpn []string) map[string]any {
	t := map[string]any{"enabled": true, "server_name": serverName}
	if keyPin != "" {
		t["certificate_public_key_sha256"] = []string{keyPin}
	} else {
		t["insecure"] = true
	}
	if len(alpn) > 0 {
		t["alpn"] = alpn
	}
	return t
}

func SingboxProfile(c store.Client, settings map[string]string, keyPin string) map[string]any {
	host := singbox.PublicHost(settings)
	sni := settings["reality_sni"]
	if sni == "" {
		sni = singbox.FallbackSNI
	}
	var proxies []map[string]any
	var names []string
	for _, k := range singbox.EnabledKeys(settings) {
		p := singbox.ByKey[k]
		port := singbox.PublicProtocolPort(p, settings)
		tag := nodeTag(p, settings)
		var ob map[string]any
		switch k {
		case "vless-reality":
			ob = map[string]any{
				"type": "vless", "tag": tag, "server": host, "server_port": port,
				"uuid": c.UUID, "flow": "xtls-rprx-vision",
				"tls": map[string]any{
					"enabled": true, "server_name": sni,
					"utls": map[string]any{"enabled": true, "fingerprint": "chrome"},
					"reality": map[string]any{
						"enabled":    true,
						"public_key": settings["reality_public_key"],
						"short_id":   settings["reality_short_id"],
					},
				},
			}
		case "hysteria2":
			ob = map[string]any{
				"type": "hysteria2", "tag": tag, "server": host, "server_port": port,
				"password": c.Password, "tls": selfSignedTLS(host, keyPin, []string{"h3"}),
			}
			if obfs := settings["hy2_obfs"]; obfs != "" {
				ob["obfs"] = map[string]any{"type": "salamander", "password": obfs}
			}
		case "anytls":
			ob = map[string]any{
				"type": "anytls", "tag": tag, "server": host, "server_port": port,
				"password": c.Password, "tls": selfSignedTLS(host, keyPin, nil),
			}
		case "tuic":
			ob = map[string]any{
				"type": "tuic", "tag": tag, "server": host, "server_port": port,
				"uuid": c.UUID, "password": c.Password,
				"congestion_control": "bbr", "zero_rtt_handshake": false,
				"tls": selfSignedTLS(host, keyPin, []string{"h3"}),
			}
		}
		if ob != nil {
			proxies = append(proxies, ob)
			names = append(names, tag)
		}
	}
	selectorList := append([]string{"自动选择"}, names...)
	outbounds := []map[string]any{
		{"type": "selector", "tag": "手动选择", "outbounds": selectorList, "default": "自动选择"},
		{"type": "urltest", "tag": "自动选择", "outbounds": names, "url": "https://www.gstatic.com/generate_204", "interval": "3m"},
	}
	outbounds = append(outbounds, proxies...)
	outbounds = append(outbounds, map[string]any{"type": "direct", "tag": "direct"})

	return map[string]any{
		"log": map[string]any{"level": "warn", "timestamp": true},
		"dns": map[string]any{
			"servers": []map[string]any{
				{"type": "udp", "tag": "remote", "server": "8.8.8.8", "detour": "自动选择"},
				{"type": "local", "tag": "local"},
			},
			"rules":    []map[string]any{{"clash_mode": "Direct", "server": "local"}},
			"final":    "remote",
			"strategy": "ipv4_only",
		},
		"inbounds": []map[string]any{{
			"type": "tun", "tag": "tun-in",
			"address":    []string{"172.19.0.1/30", "fdfe:dcba:9876::1/126"},
			"auto_route": true, "strict_route": true, "stack": "mixed", "mtu": 1400,
		}},
		"outbounds": outbounds,
		"route": map[string]any{
			"default_domain_resolver": map[string]any{"server": "local", "strategy": "ipv4_only"},
			"rules": []map[string]any{
				{"ip_version": 6, "action": "reject", "no_drop": true},
				{"action": "sniff"},
				{"protocol": "dns", "action": "hijack-dns"},
				{"ip_is_private": true, "outbound": "direct"},
			},
			"final":                 "手动选择",
			"auto_detect_interface": true,
		},
	}
}

func yamlStr(v string) string {
	esc := strings.ReplaceAll(strings.ReplaceAll(v, `\`, `\\`), `"`, `\"`)
	return `"` + esc + `"`
}

func ClashSubscription(c store.Client, settings map[string]string) (string, error) {
	keys := singbox.EnabledKeys(settings)
	if len(keys) == 0 {
		return "", errors.New("当前没有启用的协议，无法生成 Clash 配置")
	}
	host := singbox.PublicHost(settings)
	sni := settings["reality_sni"]
	if sni == "" {
		sni = singbox.FallbackSNI
	}
	var b strings.Builder
	var names []string
	fmt.Fprintf(&b, "# %s · Clash / Clash.Meta 订阅\n", brand.ProductName())
	b.WriteString("mixed-port: 7890\nallow-lan: false\nmode: rule\nlog-level: info\n\nproxies:\n")
	for _, k := range keys {
		p := singbox.ByKey[k]
		port := singbox.PublicProtocolPort(p, settings)
		name := remark(p, c.Name, settings)
		names = append(names, name)
		switch k {
		case "vless-reality":
			fmt.Fprintf(&b, "  - name: %s\n    type: \"vless\"\n    server: %s\n    port: %d\n", yamlStr(name), yamlStr(host), port)
			fmt.Fprintf(&b, "    uuid: %s\n    network: \"tcp\"\n    tls: true\n    udp: true\n", yamlStr(c.UUID))
			fmt.Fprintf(&b, "    flow: \"xtls-rprx-vision\"\n    servername: %s\n    client-fingerprint: \"chrome\"\n", yamlStr(sni))
			fmt.Fprintf(&b, "    reality-opts:\n      public-key: %s\n      short-id: %s\n", yamlStr(settings["reality_public_key"]), yamlStr(settings["reality_short_id"]))
		case "hysteria2":
			fmt.Fprintf(&b, "  - name: %s\n    type: \"hysteria2\"\n    server: %s\n    port: %d\n", yamlStr(name), yamlStr(host), port)
			fmt.Fprintf(&b, "    password: %s\n    sni: %s\n    skip-cert-verify: true\n", yamlStr(c.Password), yamlStr(host))
			if obfs := settings["hy2_obfs"]; obfs != "" {
				fmt.Fprintf(&b, "    obfs: \"salamander\"\n    obfs-password: %s\n", yamlStr(obfs))
			}
		case "anytls":
			fmt.Fprintf(&b, "  - name: %s\n    type: \"anytls\"\n    server: %s\n    port: %d\n", yamlStr(name), yamlStr(host), port)
			fmt.Fprintf(&b, "    password: %s\n    sni: %s\n    skip-cert-verify: true\n", yamlStr(c.Password), yamlStr(host))
		case "tuic":
			fmt.Fprintf(&b, "  - name: %s\n    type: \"tuic\"\n    server: %s\n    port: %d\n", yamlStr(name), yamlStr(host), port)
			fmt.Fprintf(&b, "    uuid: %s\n    password: %s\n    sni: %s\n    skip-cert-verify: true\n", yamlStr(c.UUID), yamlStr(c.Password), yamlStr(host))
			b.WriteString("    congestion-controller: \"bbr\"\n    udp-relay-mode: \"native\"\n    alpn: [\"h3\"]\n")
		}
	}
	b.WriteString("\nproxy-groups:\n  - name: \"手动选择\"\n    type: select\n    proxies:\n")
	for _, n := range names {
		fmt.Fprintf(&b, "      - %s\n", yamlStr(n))
	}
	b.WriteString("  - name: \"自动选择\"\n    type: url-test\n    url: \"https://www.gstatic.com/generate_204\"\n    interval: 300\n    proxies:\n")
	for _, n := range names {
		fmt.Fprintf(&b, "      - %s\n", yamlStr(n))
	}
	b.WriteString("\nrules:\n  - GEOIP,LAN,DIRECT,no-resolve\n  - GEOIP,CN,DIRECT\n  - MATCH,手动选择\n")
	return b.String(), nil
}
