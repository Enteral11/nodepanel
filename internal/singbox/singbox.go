// Package singbox renders sing-box configuration from SQLite state,
// validates it with `sing-box check`, and applies it with automatic rollback.
package singbox

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Enteral11/nodepanel/internal/brand"
	"github.com/Enteral11/nodepanel/internal/store"
	"github.com/Enteral11/nodepanel/internal/sysops"
)

const (
	ServiceName = "sing-box"
	FallbackSNI = "www.amazon.co.jp"
	StatsAddr   = "127.0.0.1:10086"
)

// Protocol defines a supported inbound protocol.
type Protocol struct {
	Key        string
	SimpleName string
	TechName   string
	Hint       string
	Proto      string // "tcp" or "udp"
	Port       int
	DefaultOn  bool
}

var Protocols = []Protocol{
	{Key: "vless-reality", SimpleName: "日常连接", TechName: "VLESS + REALITY + Vision",
		Hint: "推荐优先使用，速度和稳定性最均衡，也最难被识别。", Proto: "tcp", Port: 443, DefaultOn: true},
	{Key: "hysteria2", SimpleName: "弱网连接", TechName: "Hysteria2",
		Hint: "手机信号不稳、网络丢包严重时改用这个。", Proto: "udp", Port: 443, DefaultOn: true},
	{Key: "anytls", SimpleName: "兼容连接", TechName: "AnyTLS",
		Hint: "前两个都导入失败时试它，客户端支持面较广。", Proto: "tcp", Port: 8443, DefaultOn: false},
	{Key: "tuic", SimpleName: "低延迟连接", TechName: "TUIC",
		Hint: "视频通话、游戏等对延迟敏感的场景。", Proto: "udp", Port: 2053, DefaultOn: false},
}

var ByKey = func() map[string]Protocol {
	m := make(map[string]Protocol, len(Protocols))
	for _, p := range Protocols {
		m[p.Key] = p
	}
	return m
}()

var DefaultKeys = []string{"vless-reality", "hysteria2"}

var SNICandidates = []string{
	"www.leagueoflegends.com", "www.blizzard.com", "store.epicgames.com",
	"shop.tiktok.com", "www.amazon.co.jp", "account.booking.com",
	"jp.shein.com", "shopee.sg",
}

var (
	statsSupportOnce sync.Once
	statsSupportVal  bool
	pemKeyRe         = regexp.MustCompile(`(?s)-----BEGIN PRIVATE KEY-----.*?-----END PRIVATE KEY-----`)
	pemCertRe        = regexp.MustCompile(`(?s)-----BEGIN CERTIFICATE-----.*?-----END CERTIFICATE-----`)
)

func BaseDir(dataRoot string) string    { return filepath.Join(dataRoot, "singbox") }
func ConfigPath(dataRoot string) string { return filepath.Join(BaseDir(dataRoot), "config.json") }
func CertPath(dataRoot string) string   { return filepath.Join(BaseDir(dataRoot), "cert.pem") }
func KeyPath(dataRoot string) string    { return filepath.Join(BaseDir(dataRoot), "key.pem") }

func ProtocolPort(p Protocol, settings map[string]string) int {
	if raw := strings.TrimSpace(settings["listen_port_"+p.Key]); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 1 && n <= 65535 {
			return n
		}
	}
	return p.Port
}

func PublicProtocolPort(p Protocol, settings map[string]string) int {
	if raw := strings.TrimSpace(settings["public_port_"+p.Key]); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 1 && n <= 65535 {
			return n
		}
	}
	return ProtocolPort(p, settings)
}

func EnabledKeys(settings map[string]string) []string {
	var out []string
	seen := map[string]bool{}
	for _, part := range strings.Split(settings["protocols"], ",") {
		k := strings.TrimSpace(part)
		if _, ok := ByKey[k]; ok && !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	if len(out) == 0 {
		return append([]string(nil), DefaultKeys...)
	}
	return out
}

func PublicHost(settings map[string]string) string {
	v := strings.TrimSpace(settings["public_host"])
	if v == "" || v == "SERVER_IP" {
		return "SERVER_IP"
	}
	if canon, err := sysops.CanonicalHost(v); err == nil {
		return canon
	}
	return "SERVER_IP"
}

// --- Probes (Pure Go TLS 1.3 + HTTP/2 + X25519 & TCP) ---

func ProbeSNI(host string, timeout time.Duration) (bool, time.Duration) {
	if host == "" {
		return true, 0
	}
	start := time.Now()
	dialer := &net.Dialer{Timeout: timeout}
	conn, err := tls.DialWithDialer(dialer, "tcp4", net.JoinHostPort(host, "443"), &tls.Config{
		ServerName:       host,
		MinVersion:       tls.VersionTLS13,
		NextProtos:       []string{"h2"},
		CurvePreferences: []tls.CurveID{tls.X25519},
	})
	if err != nil {
		return false, 0
	}
	defer conn.Close()
	state := conn.ConnectionState()
	if state.Version != tls.VersionTLS13 || state.NegotiatedProtocol != "h2" {
		return false, 0
	}
	return true, time.Since(start)
}

func SNIUsable(host string) bool {
	if host == "" {
		return true
	}
	ok, _ := ProbeSNI(host, 4*time.Second)
	return ok
}

func PickSNI(candidates []string) (string, error) {
	if len(candidates) == 0 {
		candidates = SNICandidates
	}
	type res struct {
		host string
		ok   bool
		dur  time.Duration
	}
	ch := make(chan res, len(candidates))
	for _, h := range candidates {
		go func(host string) {
			ok, dur := ProbeSNI(host, 4*time.Second)
			ch <- res{host: host, ok: ok, dur: dur}
		}(h)
	}
	var usable []res
	for range candidates {
		r := <-ch
		if r.ok {
			usable = append(usable, r)
		}
	}
	if len(usable) == 0 {
		return "", errors.New("没有找到通过 TLS1.3、h2 和 X25519 检查的伪装域名")
	}
	sort.Slice(usable, func(i, j int) bool { return usable[i].dur < usable[j].dur })
	return usable[0].host, nil
}

func RelayUsable(settings map[string]string) bool {
	cfg, err := sysops.ParseRelaySettings(settings)
	if err != nil {
		return false
	}
	if cfg == nil {
		return true
	}
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(cfg.Server, strconv.Itoa(cfg.Port)), 6*time.Second)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func UplinkUsable(settings map[string]string) bool {
	cfg, err := sysops.ParseUplinkSettings(settings)
	if err != nil {
		return false
	}
	if cfg == nil || cfg.Kind == "hysteria2" {
		return true
	}
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(cfg.Server, strconv.Itoa(cfg.Port)), 6*time.Second)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// --- Certificates & Pins (Pure Go crypto/x509) ---

func parseCert(path string) (*x509.Certificate, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(raw)
	if block == nil {
		return nil, errors.New("invalid PEM certificate")
	}
	return x509.ParseCertificate(block.Bytes)
}

func CertPin(dataRoot string) string {
	cert, err := parseCert(CertPath(dataRoot))
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(cert.Raw)
	return strings.ToUpper(hex.EncodeToString(sum[:]))
}

func CertPublicKeyPin(dataRoot string) string {
	cert, err := parseCert(CertPath(dataRoot))
	if err != nil {
		return ""
	}
	spki, err := x509.MarshalPKIXPublicKey(cert.PublicKey)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(spki)
	return base64.StdEncoding.EncodeToString(sum[:])
}

func CertValid(dataRoot string) bool {
	cert, err := parseCert(CertPath(dataRoot))
	if err != nil {
		return false
	}
	if _, err := tls.LoadX509KeyPair(CertPath(dataRoot), KeyPath(dataRoot)); err != nil {
		return false
	}
	return time.Until(cert.NotAfter) > 24*time.Hour
}

func EnsureCert(dataRoot, host string) error {
	if CertValid(dataRoot) {
		return nil
	}
	if err := os.MkdirAll(BaseDir(dataRoot), 0o750); err != nil {
		return err
	}
	code, out, er := sysops.RunCmd(90*time.Second, brand.SingBoxBin(), "generate", "tls-keypair", host, "--months", "120")
	if code != 0 {
		return fmt.Errorf("sing-box 生成代理证书失败: %s", er)
	}
	keyPEM := pemKeyRe.FindString(out)
	certPEM := pemCertRe.FindString(out)
	if keyPEM == "" || certPEM == "" {
		return errors.New("sing-box 返回的代理证书格式不正确")
	}
	if err := sysops.WritePrivateFile(KeyPath(dataRoot), []byte(keyPEM+"\n"), 0o640); err != nil {
		return err
	}
	return sysops.WritePrivateFile(CertPath(dataRoot), []byte(certPEM+"\n"), 0o640)
}

func EnsureRealityKeys(st *store.Store) error {
	settings := st.AllSettings()
	priv, pub, sid := settings["reality_private_key"], settings["reality_public_key"], settings["reality_short_id"]
	if priv != "" && pub != "" && sid != "" {
		return nil
	}
	if priv != "" && pub != "" {
		return st.SetSetting("reality_short_id", randHex(8))
	}
	code, out, er := sysops.RunCmd(15*time.Second, brand.SingBoxBin(), "generate", "reality-keypair")
	if code != 0 {
		return fmt.Errorf("生成 REALITY 密钥失败: %s", er)
	}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if strings.Contains(line, "Private") {
			priv = fields[len(fields)-1]
		} else if strings.Contains(line, "Public") {
			pub = fields[len(fields)-1]
		}
	}
	if priv == "" || pub == "" {
		return errors.New("REALITY 密钥输出无法解析")
	}
	return st.SetSettings(map[string]string{
		"reality_private_key": priv,
		"reality_public_key":  pub,
		"reality_short_id":    randHex(8),
	})
}

func randHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// --- Configuration Rendering ---

func StatsSupported() bool {
	statsSupportOnce.Do(func() {
		code, out, _ := sysops.RunCmd(10*time.Second, brand.SingBoxBin(), "version")
		statsSupportVal = code == 0 && strings.Contains(out, "with_v2ray_api")
	})
	return statsSupportVal
}

func HasIPv6() bool {
	code, out, _ := sysops.RunCmd(5*time.Second, "ip", "-6", "route", "show", "default")
	if code != 0 {
		return true
	}
	if strings.TrimSpace(out) == "" {
		return false
	}
	code, out, _ = sysops.RunCmd(5*time.Second, "ip", "-6", "addr", "show", "scope", "global")
	if code != 0 {
		return true
	}
	return strings.Contains(out, "inet6")
}

func buildInbound(dataRoot, key string, active []store.Client, settings map[string]string) map[string]any {
	proto := ByKey[key]
	sni := settings["reality_sni"]
	if sni == "" {
		sni = FallbackSNI
	}
	ib := map[string]any{
		"tag":         key,
		"listen":      "::",
		"listen_port": ProtocolPort(proto, settings),
	}
	switch key {
	case "vless-reality":
		users := make([]map[string]any, 0, len(active))
		for _, c := range active {
			users = append(users, map[string]any{"name": c.Name, "uuid": c.UUID, "flow": "xtls-rprx-vision"})
		}
		ib["type"] = "vless"
		ib["users"] = users
		ib["tls"] = map[string]any{
			"enabled":     true,
			"server_name": sni,
			"reality": map[string]any{
				"enabled":             true,
				"handshake":           map[string]any{"server": sni, "server_port": 443},
				"private_key":         settings["reality_private_key"],
				"short_id":            []string{settings["reality_short_id"]},
				"max_time_difference": "2h",
			},
		}
	case "hysteria2":
		users := make([]map[string]any, 0, len(active))
		for _, c := range active {
			users = append(users, map[string]any{"name": c.Name, "password": c.Password})
		}
		ib["type"] = "hysteria2"
		ib["users"] = users
		ib["masquerade"] = "https://www.bing.com"
		ib["tls"] = map[string]any{
			"enabled":          true,
			"certificate_path": CertPath(dataRoot),
			"key_path":         KeyPath(dataRoot),
			"alpn":             []string{"h3"},
		}
		if obfs := settings["hy2_obfs"]; obfs != "" {
			ib["obfs"] = map[string]any{"type": "salamander", "password": obfs}
		}
	case "anytls":
		users := make([]map[string]any, 0, len(active))
		for _, c := range active {
			users = append(users, map[string]any{"name": c.Name, "password": c.Password})
		}
		ib["type"] = "anytls"
		ib["users"] = users
		ib["tls"] = map[string]any{
			"enabled":          true,
			"certificate_path": CertPath(dataRoot),
			"key_path":         KeyPath(dataRoot),
		}
	case "tuic":
		users := make([]map[string]any, 0, len(active))
		for _, c := range active {
			users = append(users, map[string]any{"name": c.Name, "uuid": c.UUID, "password": c.Password})
		}
		ib["type"] = "tuic"
		ib["users"] = users
		ib["congestion_control"] = "bbr"
		ib["zero_rtt_handshake"] = false
		ib["auth_timeout"] = "3s"
		ib["heartbeat"] = "10s"
		ib["tls"] = map[string]any{
			"enabled":          true,
			"certificate_path": CertPath(dataRoot),
			"key_path":         KeyPath(dataRoot),
			"alpn":             []string{"h3"},
		}
	}
	return ib
}

func outboundChain(settings map[string]string) ([]map[string]any, string, []map[string]any) {
	uplink := sysops.UplinkOutbound(settings)
	relay := sysops.RelayOutbound(settings)
	direct := map[string]any{"type": "direct", "tag": "direct"}
	if uplink == nil && relay == nil {
		return []map[string]any{direct}, "direct", nil
	}
	chain := []map[string]any{direct}
	if uplink != nil {
		chain = append(chain, uplink)
	}
	if relay != nil {
		if uplink != nil {
			relay["detour"] = "uplink"
		}
		chain = append(chain, relay)
	}
	finalTag := "uplink"
	if relay != nil {
		finalTag = "relay"
	}
	udpOK := false
	switch {
	case uplink != nil && relay != nil:
		udpOK = sysops.UplinkCarriesUDP(settings) && sysops.RelayCarriesUDP(settings)
	case uplink != nil:
		udpOK = sysops.UplinkCarriesUDP(settings)
	default:
		udpOK = sysops.RelayCarriesUDP(settings)
	}
	var extraRules []map[string]any
	if !udpOK {
		extraRules = append(extraRules, map[string]any{"network": "udp", "action": "reject"})
	}
	return chain, finalTag, extraRules
}

// RenderConfig generates the complete sing-box JSON document.
func RenderConfig(dataRoot string, settings map[string]string, clients []store.Client, ipv6 bool, includeStats bool) map[string]any {
	var active []store.Client
	for _, c := range clients {
		if c.Enabled {
			active = append(active, c)
		}
	}
	inbounds := []map[string]any{}
	if len(active) > 0 {
		for _, key := range EnabledKeys(settings) {
			inbounds = append(inbounds, buildInbound(dataRoot, key, active, settings))
		}
	}
	outbounds, finalTag, relayRules := outboundChain(settings)
	rules := []map[string]any{
		{"action": "resolve", "strategy": "prefer_ipv4"},
	}
	if !ipv6 {
		rules = append(rules, map[string]any{"ip_version": 6, "action": "reject"})
	}
	rules = append(rules,
		map[string]any{"ip_cidr": []string{"169.254.0.0/16"}, "action": "reject"},
		map[string]any{"ip_is_private": true, "action": "reject"},
	)
	rules = append(rules, relayRules...)

	cfg := map[string]any{
		"log":       map[string]any{"level": "warn", "timestamp": true},
		"dns":       map[string]any{"servers": []map[string]any{{"type": "local", "tag": "local"}}},
		"inbounds":  inbounds,
		"outbounds": outbounds,
		"route": map[string]any{
			"default_domain_resolver": map[string]any{"server": "local", "strategy": "prefer_ipv4"},
			"rules":                   rules,
			"final":                   finalTag,
		},
	}
	if len(active) > 0 && includeStats {
		names := make([]string, 0, len(active))
		for _, c := range active {
			names = append(names, c.Name)
		}
		cfg["experimental"] = map[string]any{
			"v2ray_api": map[string]any{
				"listen": StatsAddr,
				"stats":  map[string]any{"enabled": true, "users": names},
			},
		}
	}
	return cfg
}

// --- Service Control & Atomic Apply ---

func ServiceRunning() bool {
	if sup := ActiveSupervisor(); sup != nil {
		return sup.Running()
	}
	code, _, _ := sysops.RunCmd(5*time.Second, "systemctl", "is-active", ServiceName)
	return code == 0
}

func RestartService() error {
	if sup := ActiveSupervisor(); sup != nil {
		return sup.Restart()
	}
	if os.Geteuid() != 0 {
		_, err := sysops.PrivilegedAction(map[string]any{"action": "restart_singbox"})
		return err
	}
	code, out, er := sysops.RunCmd(30*time.Second, "systemctl", "restart", ServiceName)
	if code != 0 {
		if er != "" {
			return errors.New(er)
		}
		return errors.New(out)
	}
	return nil
}

func CollectStats(st *store.Store) map[string][2]int64 {
	if !StatsSupported() {
		return nil
	}
	deltas, err := QueryStats(StatsAddr, true, 5*time.Second)
	if err != nil || len(deltas) == 0 {
		return nil
	}
	_ = st.AddTraffic(deltas)
	return deltas
}

func Apply(dataRoot string, st *store.Store, restart bool) error {
	unlock, err := AcquireConfigLock(dataRoot)
	if err != nil {
		return err
	}
	defer unlock()

	if restart {
		CollectStats(st)
	}
	settings := st.AllSettings()
	clients, err := st.ListClients()
	if err != nil {
		return err
	}
	if err := EnsureCert(dataRoot, PublicHost(settings)); err != nil {
		return err
	}
	cfg := RenderConfig(dataRoot, settings, clients, HasIPv6(), StatsSupported())
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	cfgPath := ConfigPath(dataRoot)
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o750); err != nil {
		return err
	}
	prev, _ := os.ReadFile(cfgPath)
	tmp := filepath.Join(filepath.Dir(cfgPath), fmt.Sprintf(".config.%s.tmp", randHex(6)))
	if err := os.WriteFile(tmp, raw, 0o640); err != nil {
		return err
	}
	code, out, er := sysops.RunCmd(25*time.Second, brand.SingBoxBin(), "check", "-c", tmp)
	if code != 0 {
		_ = os.Remove(tmp)
		msg := er
		if msg == "" {
			msg = out
		}
		if msg == "" {
			msg = "sing-box check 失败"
		}
		return errors.New(msg)
	}
	if err := os.Rename(tmp, cfgPath); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if restart {
		if err := RestartService(); err != nil || !ServiceRunning() {
			if len(prev) > 0 {
				_ = sysops.WritePrivateFile(cfgPath, prev, 0o640)
				_ = RestartService()
			}
			if err != nil {
				return err
			}
			return errors.New("sing-box 重启后未进入 active 状态")
		}
	}
	return nil
}

func SyncFirewall(dataRoot string, settings map[string]string, closeDisabled bool) error {
	keep := map[string]bool{}
	for _, k := range EnabledKeys(settings) {
		p := ByKey[k]
		port := ProtocolPort(p, settings)
		keep[fmt.Sprintf("%d/%s", port, p.Proto)] = true
		if err := sysops.OpenPort(port, p.Proto); err != nil {
			return err
		}
	}
	if closeDisabled {
		pPort := sysops.PanelPort(dataRoot)
		managed := []struct {
			port  int
			proto string
		}{
			{443, "tcp"}, {443, "udp"}, {8443, "tcp"}, {2053, "udp"}, {2096, "tcp"},
		}
		for _, m := range managed {
			key := fmt.Sprintf("%d/%s", m.port, m.proto)
			if !keep[key] && m.port != pPort && m.port != sysops.ACMEPort {
				_ = sysops.ClosePort(m.port, m.proto)
			}
		}
	}
	return nil
}

func FirewallRules(settings map[string]string) []string {
	type rule struct {
		port  int
		proto string
	}
	seen := map[rule]bool{}
	var list []rule
	for _, k := range EnabledKeys(settings) {
		p := ByKey[k]
		r := rule{port: ProtocolPort(p, settings), proto: strings.ToUpper(p.Proto)}
		if !seen[r] {
			seen[r] = true
			list = append(list, r)
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].port != list[j].port {
			return list[i].port < list[j].port
		}
		return list[i].proto < list[j].proto
	})
	out := make([]string, 0, len(list))
	for _, r := range list {
		out = append(out, fmt.Sprintf("%d/%s", r.port, r.proto))
	}
	return out
}
