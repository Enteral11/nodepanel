package singbox

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Enteral11/nodepanel/internal/store"
)

func TestRenderConfigStackedEgressAndUDPGuard(t *testing.T) {
	settings := map[string]string{
		"public_host":         "203.0.113.10",
		"protocols":           "vless-reality,hysteria2",
		"reality_sni":         "www.amazon.co.jp",
		"reality_private_key": "PRIVKEY",
		"reality_public_key":  "PUBKEY1234567890123456789012345678901234567",
		"reality_short_id":    "a1b2c3d4",
		"uplink_type":         "vless-reality",
		"uplink_server":       "198.51.100.20",
		"uplink_port":         "443",
		"uplink_uuid":         "11111111-2222-3333-4444-555555555555",
		"uplink_sni":          "www.amazon.co.jp",
		"uplink_public_key":   "PUBKEY1234567890123456789012345678901234567",
		"uplink_short_id":     "a1b2c3d4",
		"relay_type":          "socks5",
		"relay_server":        "proxy.example.com",
		"relay_port":          "1080",
		"relay_udp":           "1",
	}
	clients := []store.Client{{ID: 1, Name: "alice", UUID: "11111111-2222-3333-4444-555555555555", Password: "secret", Enabled: true}}
	cfg := RenderConfig("/tmp/np", settings, clients, false, true)

	// Route final must be "relay" and relay must detour via "uplink".
	route := cfg["route"].(map[string]any)
	if route["final"] != "relay" {
		t.Fatalf("expected final=relay, got %v", route["final"])
	}
	outbounds := cfg["outbounds"].([]map[string]any)
	var relayDetour any
	for _, ob := range outbounds {
		if ob["tag"] == "relay" {
			relayDetour = ob["detour"]
		}
	}
	if relayDetour != "uplink" {
		t.Fatalf("expected relay detour=uplink, got %v", relayDetour)
	}
	// Because VLESS uplink does not carry UDP, rules must reject UDP to prevent IP leak.
	rules := route["rules"].([]map[string]any)
	foundUDPReject := false
	for _, r := range rules {
		if r["network"] == "udp" && r["action"] == "reject" {
			foundUDPReject = true
		}
	}
	if !foundUDPReject {
		t.Fatal("expected UDP reject rule when VLESS uplink is active")
	}
}

func TestSupervisorHelperChild(t *testing.T) {
	if os.Getenv("NP_TEST_HELPER_CHILD") != "1" {
		return
	}
	time.Sleep(30 * time.Second)
}

func TestSupervisorLifecycle(t *testing.T) {
	cfgFile := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(cfgFile, []byte(`{}`), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	sup := NewSupervisor(exe, cfgFile)
	sup.customArgs = []string{"-test.run=^TestSupervisorHelperChild$"}
	sup.customEnv = []string{"NP_TEST_HELPER_CHILD=1"}
	t.Cleanup(func() { sup.Stop() })

	if err := sup.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if !sup.Running() {
		t.Fatal("expected supervisor running after Start")
	}
	if err := sup.Restart(); err != nil {
		t.Fatalf("Restart: %v", err)
	}
	if !sup.Running() {
		t.Fatal("expected supervisor running after Restart")
	}
	sup.Stop()
	if sup.Running() {
		t.Fatal("expected supervisor stopped after Stop")
	}
}
