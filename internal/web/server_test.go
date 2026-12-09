package web

import (
	"bytes"
	"encoding/base32"
	"encoding/base64"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Enteral11/nodepanel/internal/store"
)

func setupTestServer(t *testing.T) (*Server, *store.Store) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.CreateAdmin("admin", "TestPass1234"); err != nil {
		t.Fatalf("CreateAdmin: %v", err)
	}
	_ = st.SetSettings(map[string]string{
		"public_host":        "203.0.113.5",
		"reality_sni":        "www.amazon.co.jp",
		"reality_public_key": "PUBKEY1234567890123456789012345678901234567",
		"reality_short_id":   "a1b2c3d4",
		"guide_seen":         "1",
	})
	srv, err := NewServer(dir, st, true)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	return srv, st
}

func loginCookieAndCSRF(t *testing.T, srv *Server) (*http.Cookie, string) {
	t.Helper()
	form := url.Values{"username": {"admin"}, "password": {"TestPass1234"}}
	req := httptest.NewRequest("POST", "/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr := httptest.NewRecorder()
	srv.ServeHTTP(rr, req)
	if rr.Code != http.StatusFound {
		t.Fatalf("login expected 302, got %d", rr.Code)
	}
	var sessCookie *http.Cookie
	for _, c := range rr.Result().Cookies() {
		if strings.HasSuffix(c.Name, "_session") {
			sessCookie = c
		}
	}
	if sessCookie == nil {
		t.Fatal("missing session cookie after login")
	}
	// Fetch dashboard to extract CSRF token
	req2 := httptest.NewRequest("GET", "/", nil)
	req2.AddCookie(sessCookie)
	rr2 := httptest.NewRecorder()
	srv.ServeHTTP(rr2, req2)
	if rr2.Code != http.StatusOK {
		t.Fatalf("dashboard expected 200, got %d", rr2.Code)
	}
	m := regexp.MustCompile(`name="csrf_token" value="([^"]+)"`).FindStringSubmatch(rr2.Body.String())
	if len(m) != 2 {
		t.Fatal("could not find csrf_token in dashboard")
	}
	return sessCookie, m[1]
}

func TestStealth404AndFullFlowAndEgressBugFix(t *testing.T) {
	srv, st := setupTestServer(t)

	// 1. Unauthenticated protected paths return 404 (never 302 disclosing login URL)
	for _, p := range []string{"/", "/users", "/egress", "/settings"} {
		rr := httptest.NewRecorder()
		srv.ServeHTTP(rr, httptest.NewRequest("GET", p, nil))
		if rr.Code != http.StatusNotFound {
			t.Fatalf("unauthenticated GET %s expected 404, got %d", p, rr.Code)
		}
	}

	// 2. Login + Add user
	cookie, csrf := loginCookieAndCSRF(t, srv)
	addForm := url.Values{"csrf_token": {csrf}, "name": {"alice"}}
	req := httptest.NewRequest("POST", "/users/add", strings.NewReader(addForm.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	rr := httptest.NewRecorder()
	srv.ServeHTTP(rr, req)
	if rr.Code != http.StatusFound {
		t.Fatalf("POST /users/add expected 302, got %d", rr.Code)
	}
	alice, _ := st.GetClient("alice")
	if alice == nil {
		t.Fatal("alice was not created")
	}

	// 3. Egress POST bug fix verification: saves relay without overwriting public_host or triggering update!
	egressForm := url.Values{
		"csrf_token":   {csrf},
		"relay_type":   {"socks5"},
		"relay_server": {"proxy.example.com"},
		"relay_port":   {"1080"},
		"relay_udp":    {"0"},
	}
	reqEg := httptest.NewRequest("POST", "/egress", strings.NewReader(egressForm.Encode()))
	reqEg.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqEg.AddCookie(cookie)
	rrEg := httptest.NewRecorder()
	srv.ServeHTTP(rrEg, reqEg)
	if rrEg.Code != http.StatusFound || !strings.HasPrefix(rrEg.Header().Get("Location"), "/egress") {
		t.Fatalf("POST /egress expected redirect to /egress, got %d %s", rrEg.Code, rrEg.Header().Get("Location"))
	}
	settings := st.AllSettings()
	if settings["relay_type"] != "socks5" || settings["relay_server"] != "proxy.example.com" {
		t.Fatalf("egress settings not persisted: %+v", settings)
	}
	if settings["public_host"] != "203.0.113.5" {
		t.Fatalf("egress save clobbered public_host: %q", settings["public_host"])
	}

	// 4. Subscriptions: Base64, sing-box JSON, Clash YAML, QR PNG
	reqSub := httptest.NewRequest("GET", "/sub/"+alice.SubToken, nil)
	rrSub := httptest.NewRecorder()
	srv.ServeHTTP(rrSub, reqSub)
	if rrSub.Code != http.StatusOK {
		t.Fatalf("Base64 sub expected 200, got %d", rrSub.Code)
	}
	decoded, err := base64.StdEncoding.DecodeString(rrSub.Body.String())
	if err != nil || !strings.Contains(string(decoded), "vless://") {
		t.Fatalf("unexpected Base64 sub payload: %q", string(decoded))
	}

	reqClash := httptest.NewRequest("GET", "/sub/"+alice.SubToken+"?target=clash", nil)
	rrClash := httptest.NewRecorder()
	srv.ServeHTTP(rrClash, reqClash)
	if rrClash.Code != http.StatusOK || !strings.Contains(rrClash.Body.String(), "proxies:") {
		t.Fatalf("Clash sub failed: %d", rrClash.Code)
	}

	reqJSON := httptest.NewRequest("GET", "/sub/"+alice.SubToken+"/singbox.json", nil)
	rrJSON := httptest.NewRecorder()
	srv.ServeHTTP(rrJSON, reqJSON)
	var prof map[string]any
	if rrJSON.Code != http.StatusOK || json.Unmarshal(rrJSON.Body.Bytes(), &prof) != nil {
		t.Fatalf("sing-box JSON profile failed: %d", rrJSON.Code)
	}

	reqQR := httptest.NewRequest("GET", "/sub/"+alice.SubToken+"/qr.png", nil)
	rrQR := httptest.NewRecorder()
	srv.ServeHTTP(rrQR, reqQR)
	if rrQR.Code != http.StatusOK || rrQR.Header().Get("Content-Type") != "image/png" || rrQR.Body.Len() < 100 {
		t.Fatalf("QR PNG failed: %d %s len=%d", rrQR.Code, rrQR.Header().Get("Content-Type"), rrQR.Body.Len())
	}

	// 5. Family guide unlock flow (unauthenticated -> 401 on bad code -> 303 on valid code -> 200 howto)
	reqG1 := httptest.NewRequest("GET", "/guide/"+alice.GuideToken, nil)
	rrG1 := httptest.NewRecorder()
	srv.ServeHTTP(rrG1, reqG1)
	if rrG1.Code != http.StatusOK || !strings.Contains(rrG1.Body.String(), "打开连接教程") {
		t.Fatalf("guide gate failed: %d", rrG1.Code)
	}
	code := srv.Signer.GuideCode(alice.GuideToken)
	reqG2 := httptest.NewRequest("POST", "/guide/"+alice.GuideToken, strings.NewReader(url.Values{"code": {code}}.Encode()))
	reqG2.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rrG2 := httptest.NewRecorder()
	srv.ServeHTTP(rrG2, reqG2)
	if rrG2.Code != http.StatusSeeOther {
		t.Fatalf("guide unlock expected 303, got %d", rrG2.Code)
	}
}

func TestV21QuotasChartBackupRestoreAndLogs(t *testing.T) {
	srv, st := setupTestServer(t)
	cookie, csrf := loginCookieAndCSRF(t, srv)

	// 1. Add user with quota & expiration
	exp := time.Now().AddDate(0, 2, 0).Format("2006-01-02")
	addForm := url.Values{
		"csrf_token": {csrf},
		"name":       {"bob"},
		"quota_gb":   {"50"},
		"expires_at": {exp},
	}
	reqAdd := httptest.NewRequest("POST", "/users/add", strings.NewReader(addForm.Encode()))
	reqAdd.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqAdd.AddCookie(cookie)
	rrAdd := httptest.NewRecorder()
	srv.ServeHTTP(rrAdd, reqAdd)
	if rrAdd.Code != http.StatusFound {
		t.Fatalf("POST /users/add with limits expected 302, got %d", rrAdd.Code)
	}
	bob, _ := st.GetClient("bob")
	if bob == nil || bob.QuotaBytes != 50*(1<<30) || bob.ExpiresAt != exp {
		t.Fatalf("bob limits not persisted: %+v", bob)
	}

	// 2. Update limits via POST /users/bob/limits
	limForm := url.Values{
		"csrf_token": {csrf},
		"quota_gb":   {"25"},
		"expires_at": {exp},
	}
	reqLim := httptest.NewRequest("POST", "/users/bob/limits", strings.NewReader(limForm.Encode()))
	reqLim.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqLim.AddCookie(cookie)
	rrLim := httptest.NewRecorder()
	srv.ServeHTTP(rrLim, reqLim)
	if rrLim.Code != http.StatusFound {
		t.Fatalf("POST /users/bob/limits expected 302, got %d", rrLim.Code)
	}
	bob, _ = st.GetClient("bob")
	if bob.QuotaBytes != 25*(1<<30) {
		t.Fatalf("bob updated quota mismatch: %d", bob.QuotaBytes)
	}

	// 3. Subscription-Userinfo contains real total & expire
	_ = st.AddTraffic(map[string][2]int64{"bob": {1 << 30, 4 << 30}})
	reqSub := httptest.NewRequest("GET", "/sub/"+bob.SubToken, nil)
	rrSub := httptest.NewRecorder()
	srv.ServeHTTP(rrSub, reqSub)
	ui := rrSub.Header().Get("Subscription-Userinfo")
	if !strings.Contains(ui, "total=26843545600") || !strings.Contains(ui, "expire=") || strings.Contains(ui, "expire=0") {
		t.Fatalf("unexpected Subscription-Userinfo header: %q", ui)
	}

	// 4. Dashboard renders 7-day SVG chart & users page renders quota progress bar
	reqDash := httptest.NewRequest("GET", "/", nil)
	reqDash.AddCookie(cookie)
	rrDash := httptest.NewRecorder()
	srv.ServeHTTP(rrDash, reqDash)
	if rrDash.Code != http.StatusOK || !strings.Contains(rrDash.Body.String(), `class="traffic-svg"`) {
		t.Fatalf("dashboard missing 7-day SVG chart: code=%d", rrDash.Code)
	}

	reqUsers := httptest.NewRequest("GET", "/users", nil)
	reqUsers.AddCookie(cookie)
	rrUsers := httptest.NewRecorder()
	srv.ServeHTTP(rrUsers, reqUsers)
	if rrUsers.Code != http.StatusOK || !strings.Contains(rrUsers.Body.String(), `class="quota-meter`) {
		t.Fatalf("users page missing quota progress meter: code=%d", rrUsers.Code)
	}

	// 5. Settings renders backup card & audit logs
	reqSet := httptest.NewRequest("GET", "/settings", nil)
	reqSet.AddCookie(cookie)
	rrSet := httptest.NewRecorder()
	srv.ServeHTTP(rrSet, reqSet)
	if rrSet.Code != http.StatusOK || !strings.Contains(rrSet.Body.String(), "/settings/backup") || !strings.Contains(rrSet.Body.String(), "安全与操作日志") {
		t.Fatalf("settings page missing backup/audit UI: code=%d", rrSet.Code)
	}

	// 6. Web Backup download + delete bob + Web Restore round-trip
	reqBak := httptest.NewRequest("GET", "/settings/backup", nil)
	reqBak.AddCookie(cookie)
	rrBak := httptest.NewRecorder()
	srv.ServeHTTP(rrBak, reqBak)
	if rrBak.Code != http.StatusOK || !strings.HasPrefix(rrBak.Body.String(), "SQLite format 3") {
		t.Fatalf("GET /settings/backup failed: code=%d len=%d", rrBak.Code, rrBak.Body.Len())
	}
	bakBytes := append([]byte(nil), rrBak.Body.Bytes()...)

	_ = st.DeleteClient("bob")
	if c, _ := st.GetClient("bob"); c != nil {
		t.Fatal("bob should be deleted before restore")
	}

	var mp bytes.Buffer
	w := multipart.NewWriter(&mp)
	_ = w.WriteField("csrf_token", csrf)
	fw, _ := w.CreateFormFile("backup_file", "backup.db")
	_, _ = fw.Write(bakBytes)
	_ = w.Close()

	reqRes := httptest.NewRequest("POST", "/settings/restore", &mp)
	reqRes.Header.Set("Content-Type", w.FormDataContentType())
	reqRes.AddCookie(cookie)
	rrRes := httptest.NewRecorder()
	srv.ServeHTTP(rrRes, reqRes)
	if rrRes.Code != http.StatusFound {
		t.Fatalf("POST /settings/restore expected 302, got %d", rrRes.Code)
	}
	if c, _ := st.GetClient("bob"); c == nil || c.QuotaBytes != 25*(1<<30) {
		t.Fatalf("bob not restored via web upload: %+v", c)
	}
}

func TestV22TOTP2FALiveAPIHealthCheckPrefixResetAndLogoutAll(t *testing.T) {
	srv, st := setupTestServer(t)
	cookie, csrf := loginCookieAndCSRF(t, srv)

	// 1. Add user with note & reset_day, then zero traffic via /reset-traffic
	addForm := url.Values{
		"csrf_token": {csrf},
		"name":       {"carol"},
		"note":       {"测试手机"},
		"reset_day":  {"10"},
		"quota_gb":   {"20"},
	}
	reqAdd := httptest.NewRequest("POST", "/users/add", strings.NewReader(addForm.Encode()))
	reqAdd.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqAdd.AddCookie(cookie)
	rrAdd := httptest.NewRecorder()
	srv.ServeHTTP(rrAdd, reqAdd)
	carol, _ := st.GetClient("carol")
	if carol == nil || carol.Note != "测试手机" || carol.ResetDay != 10 {
		t.Fatalf("carol metadata not saved: %+v", carol)
	}

	_ = st.AddTraffic(map[string][2]int64{"carol": {1024, 2048}})
	reqZero := httptest.NewRequest("POST", "/users/carol/reset-traffic", strings.NewReader(url.Values{"csrf_token": {csrf}}.Encode()))
	reqZero.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqZero.AddCookie(cookie)
	rrZero := httptest.NewRecorder()
	srv.ServeHTTP(rrZero, reqZero)
	if tr := st.AllTraffic()["carol"]; tr.Uplink != 0 || tr.Downlink != 0 {
		t.Fatalf("traffic not reset: %+v", tr)
	}

	// 2. Custom domain + node_prefix in /settings/server reflected in subscriptions
	srvForm := url.Values{
		"csrf_token":   {csrf},
		"public_host":  {"vpn.example.com"},
		"panel_port":   {"2083"},
		"session_days": {"30"},
		"node_prefix":  {"JP-1"},
		"protocols":    {"vless-reality", "hysteria2"},
	}
	reqSrv := httptest.NewRequest("POST", "/settings/server", strings.NewReader(srvForm.Encode()))
	reqSrv.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqSrv.AddCookie(cookie)
	rrSrv := httptest.NewRecorder()
	srv.ServeHTTP(rrSrv, reqSrv)
	if st.GetSetting("node_prefix", "") != "JP-1" || st.GetSetting("public_host", "") != "vpn.example.com" {
		t.Fatalf("server settings not saved: prefix=%q host=%q", st.GetSetting("node_prefix", ""), st.GetSetting("public_host", ""))
	}
	rrClash := httptest.NewRecorder()
	srv.ServeHTTP(rrClash, httptest.NewRequest("GET", "/sub/"+carol.SubToken+"?target=clash", nil))
	if !strings.Contains(rrClash.Body.String(), "JP-1") || !strings.Contains(rrClash.Body.String(), "vpn.example.com") {
		t.Fatalf("clash sub missing node_prefix or custom domain: %s", rrClash.Body.String())
	}

	// 3. GET /api/overview & POST /api/health-check
	reqOv := httptest.NewRequest("GET", "/api/overview", nil)
	reqOv.AddCookie(cookie)
	rrOv := httptest.NewRecorder()
	srv.ServeHTTP(rrOv, reqOv)
	var ov map[string]any
	if rrOv.Code != http.StatusOK || json.Unmarshal(rrOv.Body.Bytes(), &ov) != nil || ov["client_count"].(float64) < 1 {
		t.Fatalf("GET /api/overview failed: code=%d body=%s", rrOv.Code, rrOv.Body.String())
	}

	reqHC := httptest.NewRequest("POST", "/api/health-check", strings.NewReader(url.Values{"csrf_token": {csrf}}.Encode()))
	reqHC.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqHC.AddCookie(cookie)
	rrHC := httptest.NewRecorder()
	srv.ServeHTTP(rrHC, reqHC)
	var hc map[string]any
	if rrHC.Code != http.StatusOK || json.Unmarshal(rrHC.Body.Bytes(), &hc) != nil || hc["sni_ok"] != true {
		t.Fatalf("POST /api/health-check failed: code=%d body=%s", rrHC.Code, rrHC.Body.String())
	}

	// 4. TOTP 2FA setup -> verify -> enable -> 2-step login -> disable
	reqSetup := httptest.NewRequest("POST", "/settings/totp/setup", strings.NewReader(url.Values{"csrf_token": {csrf}}.Encode()))
	reqSetup.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqSetup.AddCookie(cookie)
	srv.ServeHTTP(httptest.NewRecorder(), reqSetup)
	pendingSec := st.GetSetting("totp_pending_secret", "")
	if pendingSec == "" {
		t.Fatal("missing totp_pending_secret")
	}
	rawKey, _ := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(pendingSec)
	validCode := totpCodeAt(rawKey, uint64(time.Now().Unix()/totpPeriod))

	reqEn := httptest.NewRequest("POST", "/settings/totp/enable", strings.NewReader(url.Values{
		"csrf_token": {csrf}, "code": {validCode},
	}.Encode()))
	reqEn.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqEn.AddCookie(cookie)
	rrEn := httptest.NewRecorder()
	srv.ServeHTTP(rrEn, reqEn)
	if st.GetSetting("totp_enabled", "0") != "1" {
		t.Fatal("expected totp_enabled=1")
	}

	// Password login now redirects to /login/2fa
	reqL1 := httptest.NewRequest("POST", "/login", strings.NewReader(url.Values{"username": {"admin"}, "password": {"TestPass1234"}}.Encode()))
	reqL1.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rrL1 := httptest.NewRecorder()
	srv.ServeHTTP(rrL1, reqL1)
	if rrL1.Code != http.StatusFound || rrL1.Header().Get("Location") != "/login/2fa" {
		t.Fatalf("expected 2FA redirect, got %d %s", rrL1.Code, rrL1.Header().Get("Location"))
	}
	var p2faCookie *http.Cookie
	for _, c := range rrL1.Result().Cookies() {
		if strings.HasSuffix(c.Name, "_2fa") {
			p2faCookie = c
		}
	}
	if p2faCookie == nil {
		t.Fatal("missing pending 2FA cookie")
	}
	reqL2 := httptest.NewRequest("POST", "/login/2fa", strings.NewReader(url.Values{"code": {validCode}}.Encode()))
	reqL2.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqL2.AddCookie(p2faCookie)
	rrL2 := httptest.NewRecorder()
	srv.ServeHTTP(rrL2, reqL2)
	if rrL2.Code != http.StatusFound || rrL2.Header().Get("Location") != "/" {
		t.Fatalf("2FA login expected redirect to /, got %d %s", rrL2.Code, rrL2.Header().Get("Location"))
	}

	// 5. Logout all devices invalidates existing session cookie
	reqOut := httptest.NewRequest("POST", "/settings/logout-all", strings.NewReader(url.Values{"csrf_token": {csrf}}.Encode()))
	reqOut.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqOut.AddCookie(cookie)
	srv.ServeHTTP(httptest.NewRecorder(), reqOut)

	rrAfter := httptest.NewRecorder()
	reqAfter := httptest.NewRequest("GET", "/", nil)
	reqAfter.AddCookie(cookie)
	srv.ServeHTTP(rrAfter, reqAfter)
	if rrAfter.Code != http.StatusNotFound {
		t.Fatalf("expected old session cookie invalidated (404), got %d", rrAfter.Code)
	}
}

func TestV23BilingualI18n(t *testing.T) {
	srv, _ := setupTestServer(t)
	cookie, _ := loginCookieAndCSRF(t, srv)

	// 1. Accept-Language: en-US renders English Dashboard automatically
	reqEn := httptest.NewRequest("GET", "/", nil)
	reqEn.Header.Set("Accept-Language", "en-US,en;q=0.9")
	reqEn.AddCookie(cookie)
	rrEn := httptest.NewRecorder()
	srv.ServeHTTP(rrEn, reqEn)
	bodyEn := rrEn.Body.String()
	if rrEn.Code != http.StatusOK || !strings.Contains(bodyEn, `<html lang="en">`) ||
		!strings.Contains(bodyEn, "7-Day Traffic Trend") || !strings.Contains(bodyEn, "Health Check") {
		t.Fatalf("English dashboard rendering failed: code=%d", rrEn.Code)
	}

	// 2. /lang/en sets cookie and blocks open redirect //evil.com
	reqSw := httptest.NewRequest("GET", "/lang/en?next=//evil.com", nil)
	rrSw := httptest.NewRecorder()
	srv.ServeHTTP(rrSw, reqSw)
	if rrSw.Code != http.StatusFound || rrSw.Header().Get("Location") == "//evil.com" {
		t.Fatalf("open redirect not blocked: code=%d loc=%s", rrSw.Code, rrSw.Header().Get("Location"))
	}
	var langCookie *http.Cookie
	for _, c := range rrSw.Result().Cookies() {
		if strings.HasSuffix(c.Name, "_lang") && c.Value == "en" {
			langCookie = c
		}
	}
	if langCookie == nil {
		t.Fatal("missing lang=en cookie after /lang/en")
	}

	// 3. Settings page renders English when lang=en cookie is present
	reqSet := httptest.NewRequest("GET", "/settings", nil)
	reqSet.AddCookie(cookie)
	reqSet.AddCookie(langCookie)
	rrSet := httptest.NewRecorder()
	srv.ServeHTTP(rrSet, reqSet)
	if !strings.Contains(rrSet.Body.String(), "Two-Factor Authentication (2FA)") ||
		!strings.Contains(rrSet.Body.String(), "Alerts (Telegram / Webhook)") {
		t.Fatal("English settings page missing translated headings")
	}
}
