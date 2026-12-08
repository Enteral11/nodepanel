package web

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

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
