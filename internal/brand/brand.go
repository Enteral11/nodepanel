// Package brand centralizes product identifiers, paths, and systemd service names.
// Every value supports the same environment overrides as NodePanel v1.x so existing
// deployments migrate seamlessly to the Go single-binary edition.
package brand

import "os"

const (
	Version        = "2.0.0"
	ServiceWeb     = "nodepanel-web"
	ServiceHelper  = "nodepanel-helper"
	ServiceUpdate  = "nodepanel-update"
	UpdateManifest = "nodepanel-update.json"
	UpdateSig      = UpdateManifest + ".sig"
)

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func ProductName() string { return envOr("IVPN_PRODUCT_NAME", "NodePanel") }
func CLIName() string     { return envOr("IVPN_CLI_NAME", "nodepanel") }

func DataRoot() string {
	if v := os.Getenv("IVPN_DATA_DIR"); v != "" {
		return v
	}
	return envOr("IVPANEL_DATA_DIR", "/etc/nodepanel")
}

func RunDir() string    { return envOr("IVPANEL_RUN_DIR", "/run/nodepanel") }
func CertStore() string { return envOr("IVPANEL_CERT_STORE", "/etc/nodepanel-cert") }
func WebUser() string   { return envOr("IVPANEL_WEB_USER", "nodepanel-web") }
func SBUser() string    { return envOr("IVPANEL_SB_USER", "nodepanel-sb") }
func HelpURL() string   { return os.Getenv("IVPN_HELP_URL") }
func SingBoxBin() string {
	return envOr("IVPN_SINGBOX_BIN", "/usr/local/bin/sing-box")
}
func PreviewMode() bool { return os.Getenv("IVPN_PREVIEW") == "1" }
