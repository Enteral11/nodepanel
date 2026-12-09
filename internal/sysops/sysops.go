// Package sysops handles host/relay/uplink validation, bootstrap settings.json,
// firewall orchestration, and the privileged helper client.
package sysops

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Enteral11/nodepanel/internal/brand"
)

const ACMEPort = 80

var (
	hostLabelRe    = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)
	assetPathRe    = regexp.MustCompile(`^assets-[A-Za-z0-9]{32}$`)
	relayCredRe    = regexp.MustCompile(`^[!#-\[\]-~]{1,255}$`)
	uplinkUUIDRe   = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	uplinkShortRe  = regexp.MustCompile(`^[0-9a-fA-F]{2,16}$`)
	uplinkPubKeyRe = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
	uplinkSNIRe    = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)

	fallbackAssetPath = "assets-" + randomHex(16)
)

var (
	RelayTypes  = []string{"socks5", "http"}
	UplinkTypes = []string{"vless-reality", "hysteria2"}
)

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func WebSettingsPath(dataRoot string) string {
	return filepath.Join(dataRoot, "web", "settings.json")
}

func HelperSocketPath() string {
	if v := os.Getenv("IVPN_HELPER_SOCKET"); v != "" {
		return v
	}
	return filepath.Join(brand.RunDir(), "helper.sock")
}

func CanonicalHost(value string) (string, error) {
	raw := strings.TrimSpace(value)
	if raw == "SERVER_IP" {
		return raw, nil
	}
	if strings.HasPrefix(raw, "[") {
		if !strings.HasSuffix(raw, "]") {
			return "", errors.New("服务器地址格式不正确")
		}
		raw = raw[1 : len(raw)-1]
	}
	if raw == "" {
		return "", errors.New("服务器地址不能为空")
	}
	if addr, err := netip.ParseAddr(raw); err == nil {
		return addr.Unmap().String(), nil
	}
	host := strings.ToLower(strings.TrimSuffix(raw, "."))
	if len(host) > 253 {
		return "", errors.New("服务器地址格式不正确")
	}
	for _, label := range strings.Split(host, ".") {
		if !hostLabelRe.MatchString(label) {
			return "", errors.New("服务器地址格式不正确")
		}
	}
	return host, nil
}

func Authority(host string, port int) (string, error) {
	canon, err := CanonicalHost(host)
	if err != nil {
		return "", err
	}
	rendered := canon
	if strings.Contains(canon, ":") {
		rendered = "[" + canon + "]"
	}
	if port <= 0 {
		return rendered, nil
	}
	return fmt.Sprintf("%s:%d", rendered, port), nil
}

func CanonicalPublicIPv4(value string) (string, error) {
	host, err := CanonicalHost(value)
	if err != nil {
		return "", err
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return "", errors.New("当前版本只支持服务器公网 IPv4，暂不支持域名")
	}
	if !addr.Is4() {
		return "", errors.New("当前版本只支持服务器公网 IPv4")
	}
	return addr.String(), nil
}

// CanonicalPublicHost accepts either a public IPv4/IPv6 address or a valid domain name.
func CanonicalPublicHost(value string) (string, error) {
	host, err := CanonicalHost(value)
	if err != nil {
		return "", err
	}
	if host == "SERVER_IP" {
		return "", errors.New("请填写真实的公网 IP 或域名")
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		if isReservedOrPrivate(addr) {
			return "", errors.New("服务器地址不能是内网、环回或保留 IP")
		}
		return addr.Unmap().String(), nil
	}
	if !strings.Contains(host, ".") {
		return "", errors.New("域名格式不正确，需包含完整后缀（例如 panel.example.com）")
	}
	return host, nil
}

// --- Relay (Residential Proxy Egress) ---

type RelayConfig struct {
	Kind     string
	Server   string
	Port     int
	Username string
	Password string
	UDP      bool
}

func isReservedOrPrivate(addr netip.Addr) bool {
	return addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified()
}

func CanonicalRelayHost(value string) (string, error) {
	host, err := CanonicalHost(value)
	if err != nil {
		return "", err
	}
	if host == "SERVER_IP" {
		return "", errors.New("请填写真实的中转服务器地址")
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		if isReservedOrPrivate(addr) {
			return "", errors.New("中转服务器地址不能是内网、环回或保留地址")
		}
		return addr.Unmap().String(), nil
	}
	return host, nil
}

func CanonicalPort(value string) (int, error) {
	p, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil {
		return 0, errors.New("中转端口必须是数字")
	}
	if p < 1 || p > 65535 {
		return 0, errors.New("中转端口必须在 1 到 65535 之间")
	}
	return p, nil
}

func CanonicalRelayCredential(value, label string, required bool) (string, error) {
	if value == "" {
		if required {
			return "", fmt.Errorf("%s不能为空", label)
		}
		return "", nil
	}
	if !relayCredRe.MatchString(value) {
		return "", fmt.Errorf("%s只能使用可见字符（不含空格），最长 255 个字符", label)
	}
	return value, nil
}

func ParseRelaySettings(settings map[string]string) (*RelayConfig, error) {
	kind := strings.ToLower(strings.TrimSpace(settings["relay_type"]))
	if kind == "" {
		return nil, nil
	}
	if kind != "socks5" && kind != "http" {
		return nil, errors.New("中转类型只支持 socks5 或 http")
	}
	server, err := CanonicalRelayHost(settings["relay_server"])
	if err != nil {
		return nil, err
	}
	port, err := CanonicalPort(settings["relay_port"])
	if err != nil {
		return nil, err
	}
	user, err := CanonicalRelayCredential(settings["relay_username"], "中转用户名", false)
	if err != nil {
		return nil, err
	}
	pass, err := CanonicalRelayCredential(settings["relay_password"], "中转密码", user != "")
	if err != nil {
		return nil, err
	}
	return &RelayConfig{
		Kind:     kind,
		Server:   server,
		Port:     port,
		Username: user,
		Password: pass,
		UDP:      settings["relay_udp"] == "1",
	}, nil
}

func RelayOutbound(settings map[string]string) map[string]any {
	cfg, err := ParseRelaySettings(settings)
	if err != nil || cfg == nil {
		return nil
	}
	var ob map[string]any
	if cfg.Kind == "socks5" {
		netList := []string{"tcp"}
		if cfg.UDP {
			netList = []string{"tcp", "udp"}
		}
		ob = map[string]any{
			"type":        "socks",
			"tag":         "relay",
			"server":      cfg.Server,
			"server_port": cfg.Port,
			"version":     "5",
			"network":     netList,
		}
		if cfg.UDP {
			ob["udp_over_tcp"] = true
		}
	} else {
		ob = map[string]any{
			"type":        "http",
			"tag":         "relay",
			"server":      cfg.Server,
			"server_port": cfg.Port,
		}
	}
	if cfg.Username != "" {
		ob["username"] = cfg.Username
		ob["password"] = cfg.Password
	}
	return ob
}

func RelayCarriesUDP(settings map[string]string) bool {
	cfg, err := ParseRelaySettings(settings)
	return err == nil && cfg != nil && cfg.Kind == "socks5" && cfg.UDP
}

func RelayAvailable(settings map[string]string) bool {
	cfg, err := ParseRelaySettings(settings)
	return err == nil && cfg != nil
}

// --- Uplink (Entry -> Landing Node Forwarding) ---

type UplinkConfig struct {
	Kind      string
	Server    string
	Port      int
	UUID      string
	Password  string
	SNI       string
	PublicKey string
	ShortID   string
	Hy2Obfs   string
}

func CanonicalUplinkHost(value string, allowPrivate bool) (string, error) {
	host, err := CanonicalHost(value)
	if err != nil {
		return "", err
	}
	if host == "SERVER_IP" {
		return "", errors.New("请填写真实的落地机地址")
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		if addr.IsLoopback() || addr.IsUnspecified() || addr.IsMulticast() {
			return "", errors.New("落地机地址不能是环回、未指定或组播地址")
		}
		if (addr.IsPrivate() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast()) && !allowPrivate {
			return "", errors.New("落地机地址是内网地址。确认要在内网互联的话，请勾选「允许内网地址」")
		}
		return addr.Unmap().String(), nil
	}
	return host, nil
}

func ParseUplinkSettings(settings map[string]string) (*UplinkConfig, error) {
	kind := strings.ToLower(strings.TrimSpace(settings["uplink_type"]))
	if kind == "" {
		return nil, nil
	}
	if kind != "vless-reality" && kind != "hysteria2" {
		return nil, errors.New("中转落地只支持 vless-reality 或 hysteria2")
	}
	allowPriv := settings["uplink_allow_private"] == "1"
	server, err := CanonicalUplinkHost(settings["uplink_server"], allowPriv)
	if err != nil {
		return nil, err
	}
	port, err := CanonicalPort(settings["uplink_port"])
	if err != nil {
		return nil, err
	}
	cfg := &UplinkConfig{Kind: kind, Server: server, Port: port}
	if kind == "vless-reality" {
		u := strings.TrimSpace(settings["uplink_uuid"])
		if !uplinkUUIDRe.MatchString(u) {
			return nil, errors.New("落地机 UUID 格式不正确")
		}
		sni := strings.TrimSpace(settings["uplink_sni"])
		if !uplinkSNIRe.MatchString(sni) {
			return nil, errors.New("伪装域名格式不正确")
		}
		pbk := strings.TrimSpace(settings["uplink_public_key"])
		if !uplinkPubKeyRe.MatchString(pbk) {
			return nil, errors.New("落地机公钥（pbk）格式不正确，应为 43 个字符")
		}
		sid := strings.TrimSpace(settings["uplink_short_id"])
		if !uplinkShortRe.MatchString(sid) {
			return nil, errors.New("shortId 必须是 2 到 16 个十六进制字符")
		}
		cfg.UUID = u
		cfg.SNI = sni
		cfg.PublicKey = pbk
		cfg.ShortID = sid
	} else {
		pw, err := CanonicalRelayCredential(settings["uplink_password"], "落地机密码", true)
		if err != nil {
			return nil, err
		}
		obfs, err := CanonicalRelayCredential(settings["uplink_hy2_obfs"], "落地机混淆密码", false)
		if err != nil {
			return nil, err
		}
		cfg.Password = pw
		cfg.Hy2Obfs = obfs
	}
	return cfg, nil
}

func UplinkOutbound(settings map[string]string) map[string]any {
	cfg, err := ParseUplinkSettings(settings)
	if err != nil || cfg == nil {
		return nil
	}
	if cfg.Kind == "vless-reality" {
		return map[string]any{
			"type":        "vless",
			"tag":         "uplink",
			"server":      cfg.Server,
			"server_port": cfg.Port,
			"uuid":        cfg.UUID,
			"flow":        "xtls-rprx-vision",
			"tls": map[string]any{
				"enabled":     true,
				"server_name": cfg.SNI,
				"utls":        map[string]any{"enabled": true, "fingerprint": "chrome"},
				"reality": map[string]any{
					"enabled":    true,
					"public_key": cfg.PublicKey,
					"short_id":   cfg.ShortID,
				},
			},
		}
	}
	ob := map[string]any{
		"type":        "hysteria2",
		"tag":         "uplink",
		"server":      cfg.Server,
		"server_port": cfg.Port,
		"password":    cfg.Password,
		"tls": map[string]any{
			"enabled":     true,
			"server_name": cfg.Server,
			"insecure":    true,
			"alpn":        []string{"h3"},
		},
	}
	if cfg.Hy2Obfs != "" {
		ob["obfs"] = map[string]any{"type": "salamander", "password": cfg.Hy2Obfs}
	}
	return ob
}

func UplinkCarriesUDP(settings map[string]string) bool {
	cfg, err := ParseUplinkSettings(settings)
	return err == nil && cfg != nil && cfg.Kind == "hysteria2"
}

func UplinkAvailable(settings map[string]string) bool {
	cfg, err := ParseUplinkSettings(settings)
	return err == nil && cfg != nil
}

// --- Bootstrap web/settings.json ---

func ReadWebSettings(dataRoot string) map[string]any {
	raw, err := os.ReadFile(WebSettingsPath(dataRoot))
	if err != nil {
		return map[string]any{}
	}
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return out
}

func SaveWebSettings(dataRoot string, patch map[string]any) (map[string]any, error) {
	merged := ReadWebSettings(dataRoot)
	for k, v := range patch {
		merged[k] = v
	}
	buf, err := json.MarshalIndent(merged, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := WritePrivateFile(WebSettingsPath(dataRoot), buf, 0o600); err != nil {
		return nil, err
	}
	return merged, nil
}

func WritePrivateFile(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp := filepath.Join(dir, fmt.Sprintf(".%s.%s.tmp", filepath.Base(path), randomHex(6)))
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	_ = os.Chmod(tmp, mode)
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func LoginPath(dataRoot string) string {
	ws := ReadWebSettings(dataRoot)
	p := strings.Trim(strings.TrimSpace(fmt.Sprint(ws["login_path"])), "/")
	if p == "" || p == "<nil>" {
		return "login"
	}
	return p
}

func AssetPath(dataRoot string) string {
	ws := ReadWebSettings(dataRoot)
	p := strings.Trim(strings.TrimSpace(fmt.Sprint(ws["asset_path"])), "/")
	if assetPathRe.MatchString(p) {
		return p
	}
	return fallbackAssetPath
}

func PanelPort(dataRoot string) int {
	ws := ReadWebSettings(dataRoot)
	switch v := ws["panel_port"].(type) {
	case float64:
		if v >= 1 && v <= 65535 {
			return int(v)
		}
	case string:
		if n, err := strconv.Atoi(v); err == nil && n >= 1 && n <= 65535 {
			return n
		}
	}
	return 2083
}

func IsSecureRequest(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	fwd := strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0]
	return strings.EqualFold(strings.TrimSpace(fwd), "https")
}

// --- Command Execution & Privileged Helper Client ---

func RunCmd(timeout time.Duration, name string, args ...string) (int, string, string) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	code := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			code = exitErr.ExitCode()
		} else {
			code = 1
			if stderr.Len() == 0 {
				stderr.WriteString(err.Error())
			}
		}
	}
	return code, strings.TrimSpace(stdout.String()), strings.TrimSpace(stderr.String())
}

func PrivilegedAction(payload map[string]any) (map[string]any, error) {
	conn, err := net.DialTimeout("unix", HelperSocketPath(), 10*time.Second)
	if err != nil {
		return nil, fmt.Errorf("无法连接权限助手：%w", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(35 * time.Second))
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	if _, err := conn.Write(append(raw, '\n')); err != nil {
		return nil, err
	}
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil && len(line) == 0 {
		return nil, fmt.Errorf("权限助手响应失败：%w", err)
	}
	var resp struct {
		OK     bool           `json:"ok"`
		Error  string         `json:"error"`
		Result map[string]any `json:"result"`
	}
	if err := json.Unmarshal(line, &resp); err != nil {
		return nil, fmt.Errorf("权限助手响应损坏：%w", err)
	}
	if !resp.OK {
		if resp.Error != "" {
			return nil, errors.New(resp.Error)
		}
		return nil, errors.New("权限助手执行失败")
	}
	return resp.Result, nil
}

func OpenPort(port int, proto string) error {
	proto = strings.ToLower(proto)
	if (proto != "tcp" && proto != "udp") || port < 1 || port > 65535 {
		return nil
	}
	if os.Geteuid() != 0 {
		_, err := PrivilegedAction(map[string]any{
			"action": "firewall", "operation": "add", "port": port, "proto": proto,
		})
		return err
	}
	if _, err := exec.LookPath("ufw"); err == nil {
		if code, out, er := RunCmd(15*time.Second, "ufw", "allow", fmt.Sprintf("%d/%s", port, proto)); code != 0 {
			return errors.New(firstNonEmpty(er, out, "ufw 放行端口失败"))
		}
	}
	if _, err := exec.LookPath("firewall-cmd"); err == nil {
		if code, out, er := RunCmd(15*time.Second, "firewall-cmd", "--permanent", fmt.Sprintf("--add-port=%d/%s", port, proto)); code != 0 {
			return errors.New(firstNonEmpty(er, out, "firewalld 放行端口失败"))
		}
		if code, out, er := RunCmd(15*time.Second, "firewall-cmd", "--reload"); code != 0 {
			return errors.New(firstNonEmpty(er, out, "firewalld 重载失败"))
		}
	}
	return nil
}

func ClosePort(port int, proto string) error {
	proto = strings.ToLower(proto)
	if (proto != "tcp" && proto != "udp") || port < 1 || port > 65535 {
		return nil
	}
	if os.Geteuid() != 0 {
		_, err := PrivilegedAction(map[string]any{
			"action": "firewall", "operation": "remove", "port": port, "proto": proto,
		})
		return err
	}
	if _, err := exec.LookPath("ufw"); err == nil {
		code, out, er := RunCmd(15*time.Second, "ufw", "--force", "delete", "allow", fmt.Sprintf("%d/%s", port, proto))
		if code != 0 && !strings.Contains(strings.ToLower(out+er), "not exist") {
			return errors.New(firstNonEmpty(er, out, "ufw 收回端口失败"))
		}
	}
	if _, err := exec.LookPath("firewall-cmd"); err == nil {
		code, out, er := RunCmd(15*time.Second, "firewall-cmd", "--permanent", fmt.Sprintf("--remove-port=%d/%s", port, proto))
		if code != 0 && !strings.Contains(strings.ToLower(out+er), "not enabled") {
			return errors.New(firstNonEmpty(er, out, "firewalld 收回端口失败"))
		}
		if code, out, er := RunCmd(15*time.Second, "firewall-cmd", "--reload"); code != 0 {
			return errors.New(firstNonEmpty(er, out, "firewalld 重载失败"))
		}
	}
	return nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
