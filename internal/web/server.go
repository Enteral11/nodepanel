package web

import (
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	qrcode "github.com/skip2/go-qrcode"

	"github.com/Enteral11/nodepanel/internal/brand"
	"github.com/Enteral11/nodepanel/internal/links"
	"github.com/Enteral11/nodepanel/internal/notify"
	"github.com/Enteral11/nodepanel/internal/singbox"
	"github.com/Enteral11/nodepanel/internal/store"
	"github.com/Enteral11/nodepanel/internal/sysops"
)

const onlineWindowSec = 180

var (
	usernameRe = regexp.MustCompile(`^[A-Za-z0-9_]{1,32}$`)
	sniHostRe  = regexp.MustCompile(`^[A-Za-z0-9.\-]{1,253}$`)
)

// Server serves the complete NodePanel HTTP/HTTPS web panel and subscription endpoints.
type Server struct {
	DataRoot    string
	Preview     bool
	Store       *store.Store
	Signer      *Signer
	Renderer    *Renderer
	StaticPath  string
	RateLimiter *RateLimiter

	loginSlots chan struct{}
	qrSlots    chan struct{}
	qrMu       sync.RWMutex
	qrCache    map[string][]byte
	staticFS   http.Handler
}

func NewServer(dataRoot string, st *store.Store, preview bool) (*Server, error) {
	signer, err := LoadOrCreateSigner(dataRoot)
	if err != nil {
		return nil, err
	}
	staticPath := "/" + sysops.AssetPath(dataRoot)
	renderer, err := NewRenderer(staticPath)
	if err != nil {
		return nil, err
	}
	subStatic, err := fs.Sub(EmbeddedFS, "static")
	if err != nil {
		return nil, err
	}
	return &Server{
		DataRoot:    dataRoot,
		Preview:     preview,
		Store:       st,
		Signer:      signer,
		Renderer:    renderer,
		StaticPath:  staticPath,
		RateLimiter: NewRateLimiter(),
		loginSlots:  make(chan struct{}, 4),
		qrSlots:     make(chan struct{}, 4),
		qrCache:     map[string][]byte{},
		staticFS:    http.StripPrefix(staticPath+"/", http.FileServer(http.FS(subStatic))),
	}, nil
}

func (s *Server) loginURL() string { return "/" + sysops.LoginPath(s.DataRoot) }

func (s *Server) sessionMaxAge() int {
	days, err := strconv.Atoi(s.Store.GetSetting("session_days", "30"))
	if err != nil || days < 1 {
		days = 30
	}
	return days * 86400
}

func (s *Server) currentSession(r *http.Request) *SessionData {
	c, err := r.Cookie(sessionCookieName())
	if err != nil || c.Value == "" {
		return nil
	}
	var data SessionData
	if err := s.Signer.Verify(brand.CLIName()+"-web", c.Value, &data); err != nil {
		return nil
	}
	if time.Now().Unix()-data.IAT > int64(s.sessionMaxAge()) {
		return nil
	}
	if data.Epoch != s.Store.GetSessionEpoch() {
		return nil
	}
	return &data
}

func (s *Server) verifyCSRF(w http.ResponseWriter, r *http.Request, sess *SessionData) bool {
	got := r.FormValue("csrf_token")
	if sess == nil || sess.CSRF == "" || subtle.ConstantTimeCompare([]byte(sess.CSRF), []byte(got)) != 1 {
		ref := r.Header.Get("Referer")
		if ref == "" {
			ref = "/"
		}
		http.Redirect(w, r, ref, http.StatusFound)
		return false
	}
	return true
}

func (s *Server) redirectWithMessage(w http.ResponseWriter, r *http.Request, target, msg, errMsg string) {
	q := url.Values{}
	now := time.Now().Unix()
	if msg != "" {
		if tok, err := s.Signer.Sign(brand.CLIName()+"-notice", NoticePayload{Text: msg, IAT: now}); err == nil {
			q.Set("msg", tok)
		}
	}
	if errMsg != "" {
		if tok, err := s.Signer.Sign(brand.CLIName()+"-notice", NoticePayload{Text: errMsg, IAT: now}); err == nil {
			q.Set("error", tok)
		}
	}
	if encoded := q.Encode(); encoded != "" {
		if strings.Contains(target, "?") {
			target += "&" + encoded
		} else {
			target += "?" + encoded
		}
	}
	http.Redirect(w, r, target, http.StatusFound)
}

func (s *Server) readNotices(r *http.Request) (string, string) {
	decode := func(raw string) string {
		if raw == "" {
			return ""
		}
		var p NoticePayload
		if err := s.Signer.Verify(brand.CLIName()+"-notice", raw, &p); err != nil {
			return ""
		}
		if age := time.Now().Unix() - p.IAT; age < 0 || age > NoticeMaxAge {
			return ""
		}
		return p.Text
	}
	q := r.URL.Query()
	return decode(q.Get("msg")), decode(q.Get("error"))
}

func (s *Server) render(w http.ResponseWriter, r *http.Request, status int, name string, data map[string]any) {
	lang := DetectLang(r)
	if q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("lang"))); q == "en" || q == "zh" {
		SetLangCookie(w, r, q)
	}
	if data == nil {
		data = map[string]any{}
	}
	data["CurrentPath"] = r.URL.RequestURI()
	s.Renderer.RenderWithLang(w, status, name, lang, data)
}

func (s *Server) applyConfig() error {
	if s.Preview {
		return nil
	}
	return singbox.Apply(s.DataRoot, s.Store, true)
}

func (s *Server) subBase(r *http.Request) string {
	if s.Preview {
		scheme := "http"
		if sysops.IsSecureRequest(r) {
			scheme = "https"
		}
		return scheme + "://" + r.Host
	}
	host := s.Store.GetSetting("public_host", "")
	if host == "" {
		scheme := "http"
		if sysops.IsSecureRequest(r) {
			scheme = "https"
		}
		return scheme + "://" + r.Host
	}
	port := sysops.PanelPort(s.DataRoot)
	if port == 443 {
		auth, _ := sysops.Authority(host, 0)
		return "https://" + auth
	}
	auth, _ := sysops.Authority(host, port)
	return "https://" + auth
}

func (s *Server) subURL(r *http.Request, c store.Client) string {
	return s.subBase(r) + "/sub/" + c.SubToken
}

func (s *Server) guideURL(r *http.Request, c store.Client) string {
	return s.subBase(r) + "/guide/" + c.GuideToken
}

func setSecurityHeaders(w http.ResponseWriter, r *http.Request, isStatic bool) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
	h.Set("X-Robots-Tag", "noindex, nofollow, noarchive")
	h.Set("Content-Security-Policy",
		"default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
	if !isStatic {
		h.Set("Cache-Control", "no-store")
	}
	if sysops.IsSecureRequest(r) {
		h.Set("Strict-Transport-Security", "max-age=31536000")
	}
}

func writeNotFound(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusNotFound)
	_, _ = w.Write([]byte("Not Found"))
}

// ServeHTTP dispatches all routes while hiding protected paths behind uniform 404s.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	isStatic := strings.HasPrefix(path, s.StaticPath+"/")
	setSecurityHeaders(w, r, isStatic)

	// Public static assets & client download redirector under random asset prefix.
	if isStatic && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		rest := strings.TrimPrefix(path, s.StaticPath)
		if strings.HasPrefix(rest, "/download/") {
			key := strings.TrimPrefix(rest, "/download/")
			if target, ok := resolveDownloadURL(key); ok {
				http.Redirect(w, r, target, http.StatusFound)
				return
			}
			writeNotFound(w)
			return
		}
		s.staticFS.ServeHTTP(w, r)
		return
	}

	// Language switcher (cookie-only preference, safe on both public and authenticated pages).
	if (path == "/lang/en" || path == "/lang/zh") && r.Method == http.MethodGet {
		lang := strings.TrimPrefix(path, "/lang/")
		SetLangCookie(w, r, lang)
		dest := "/"
		if nxt := strings.TrimSpace(r.URL.Query().Get("next")); strings.HasPrefix(nxt, "/") && !strings.HasPrefix(nxt, "//") {
			dest = nxt
		} else if ref := r.Header.Get("Referer"); ref != "" {
			if u, err := url.Parse(ref); err == nil && strings.HasPrefix(u.Path, "/") && !strings.HasPrefix(u.Path, "//") {
				dest = u.Path
				if u.RawQuery != "" {
					dest += "?" + u.RawQuery
				}
			}
		} else if s.currentSession(r) == nil {
			dest = s.loginURL()
		}
		http.Redirect(w, r, dest, http.StatusFound)
		return
	}

	// Public subscription & guide endpoints.
	if strings.HasPrefix(path, "/sub/") {
		s.handleSub(w, r)
		return
	}
	if strings.HasPrefix(path, "/guide/") {
		s.handleGuide(w, r)
		return
	}

	// Hidden login path & optional 2FA verification step.
	if path == s.loginURL() {
		if r.Method == http.MethodGet {
			s.handleLoginGet(w, r)
			return
		}
		if r.Method == http.MethodPost {
			s.handleLoginPost(w, r)
			return
		}
		writeNotFound(w)
		return
	}
	if path == s.loginURL()+"/2fa" {
		if r.Method == http.MethodGet {
			s.handleLogin2FAGet(w, r)
			return
		}
		if r.Method == http.MethodPost {
			s.handleLogin2FAPost(w, r)
			return
		}
		writeNotFound(w)
		return
	}

	// Everything else requires a valid authenticated admin session; otherwise 404.
	sess := s.currentSession(r)
	if sess == nil {
		writeNotFound(w)
		return
	}

	switch {
	case path == "/" && r.Method == http.MethodGet:
		s.handleDashboard(w, r, sess)
	case path == "/api/overview" && r.Method == http.MethodGet:
		s.handleAPIOverview(w, r, sess)
	case path == "/api/health-check" && r.Method == http.MethodPost:
		s.handleAPIHealthCheck(w, r, sess)
	case path == "/repair" && r.Method == http.MethodPost:
		s.handleRepair(w, r, sess)
	case path == "/users" && r.Method == http.MethodGet:
		s.handleUsersGet(w, r, sess)
	case path == "/users/add" && r.Method == http.MethodPost:
		s.handleUsersAdd(w, r, sess)
	case strings.HasPrefix(path, "/users/") && r.Method == http.MethodPost:
		s.handleUserAction(w, r, sess)
	case path == "/egress" && r.Method == http.MethodGet:
		s.handleEgressGet(w, r, sess)
	case path == "/egress" && r.Method == http.MethodPost:
		// FIXED BUG: dedicated POST /egress endpoint instead of misrouted /settings/update!
		s.handleEgressPost(w, r, sess)
	case path == "/settings" && r.Method == http.MethodGet:
		s.handleSettingsGet(w, r, sess)
	case path == "/settings/account" && r.Method == http.MethodPost:
		s.handleSettingsAccount(w, r, sess)
	case path == "/settings/logout-all" && r.Method == http.MethodPost:
		s.handleLogoutAll(w, r, sess)
	case path == "/settings/totp/setup" && r.Method == http.MethodPost:
		s.handleTOTPSetup(w, r, sess)
	case path == "/settings/totp/qr.png" && r.Method == http.MethodGet:
		s.handleTOTPQR(w, r, sess)
	case path == "/settings/totp/enable" && r.Method == http.MethodPost:
		s.handleTOTPEnable(w, r, sess)
	case path == "/settings/totp/disable" && r.Method == http.MethodPost:
		s.handleTOTPDisable(w, r, sess)
	case path == "/settings/notify" && r.Method == http.MethodPost:
		s.handleSettingsNotify(w, r, sess)
	case path == "/settings/server" && r.Method == http.MethodPost:
		s.handleSettingsServer(w, r, sess)
	case path == "/settings/rescan-sni" && r.Method == http.MethodPost:
		s.handleRescanSNI(w, r, sess)
	case path == "/settings/export-uplink" && r.Method == http.MethodPost:
		s.handleExportUplink(w, r, sess)
	case path == "/settings/update" && r.Method == http.MethodPost:
		s.handleStartUpdate(w, r, sess)
	case path == "/settings/update-status" && r.Method == http.MethodGet:
		s.handleUpdateStatus(w, r)
	case path == "/settings/backup" && r.Method == http.MethodGet:
		s.handleSettingsBackup(w, r, sess)
	case path == "/settings/restore" && r.Method == http.MethodPost:
		s.handleSettingsRestore(w, r, sess)
	case path == "/logout" && r.Method == http.MethodPost:
		s.handleLogout(w, r, sess)
	default:
		writeNotFound(w)
	}
}

// --- Formatting Helpers ---

func humanBytes(n int64) string {
	v := float64(n)
	units := []string{"B", "KB", "MB", "GB", "TB"}
	for i, u := range units {
		if v < 1024 || i == len(units)-1 {
			if u == "B" {
				return fmt.Sprintf("%.0f B", v)
			}
			return fmt.Sprintf("%.1f %s", v, u)
		}
		v /= 1024
	}
	return "0 B"
}

func secondsSince(stamp string) (float64, bool) {
	if stamp == "" {
		return 0, false
	}
	t, err := time.ParseInLocation(store.TimeLayout, stamp, time.Local)
	if err != nil {
		return 0, false
	}
	sec := time.Since(t).Seconds()
	if sec < 0 {
		sec = 0
	}
	return sec, true
}

func recentlyActive(stamp string) bool {
	sec, ok := secondsSince(stamp)
	return ok && sec < onlineWindowSec
}

func humanSince(stamp string) string {
	sec, ok := secondsSince(stamp)
	if !ok {
		return ""
	}
	switch {
	case sec < 60:
		return "刚刚"
	case sec < 3600:
		return fmt.Sprintf("%d 分钟前", int(sec/60))
	case sec < 86400:
		return fmt.Sprintf("%d 小时前", int(sec/3600))
	default:
		return fmt.Sprintf("%d 天前", int(sec/86400))
	}
}

// --- Auth Handlers ---

type pending2FA struct {
	Username string `json:"u"`
	IAT      int64  `json:"t"`
}

func pending2FACookieName() string { return brand.CLIName() + "_2fa" }
func flashRecoveryCookie() string  { return brand.CLIName() + "_rec" }

func (s *Server) issueSessionCookie(w http.ResponseWriter, r *http.Request, username string) error {
	tok, err := s.Signer.Sign(brand.CLIName()+"-web", SessionData{
		Username: username,
		CSRF:     randomCSRF(),
		IAT:      time.Now().Unix(),
		Epoch:    s.Store.GetSessionEpoch(),
	})
	if err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName(),
		Value:    tok,
		Path:     "/",
		MaxAge:   s.sessionMaxAge(),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   sysops.IsSecureRequest(r),
	})
	return nil
}

func (s *Server) handleLoginGet(w http.ResponseWriter, r *http.Request) {
	msg, errMsg := s.readNotices(r)
	s.render(w, r, http.StatusOK, "login.html", map[string]any{
		"LoginPath": s.loginURL(),
		"Msg":       msg,
		"Error":     errMsg,
	})
}

func (s *Server) handleLoginPost(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	username := r.FormValue("username")
	password := r.FormValue("password")
	ip := clientIP(r)
	if s.Store.LoginBlocked(ip, LoginWindowSec, LoginMaxIP, LoginMaxGlobal) {
		s.render(w, r, http.StatusOK, "login.html", map[string]any{
			"LoginPath": s.loginURL(),
			"Error":     fmt.Sprintf("失败次数太多，请 10 分钟后再试。忘记密码可以在服务器上运行 %s reset-password。", brand.CLIName()),
		})
		return
	}
	select {
	case s.loginSlots <- struct{}{}:
		defer func() { <-s.loginSlots }()
	default:
		http.Error(w, "登录请求较多，请稍后重试。", http.StatusTooManyRequests)
		return
	}
	ok := s.Store.VerifyAdmin(username, password)
	s.Store.RecordLogin(username, ip, ok)
	if !ok {
		if fails := s.Store.RecentFailedLoginsFromIP(ip, LoginWindowSec); fails >= 3 {
			notify.SendAsync(s.Store.AllSettings(), "login_fail", "面板登录失败告警",
				fmt.Sprintf("来源 IP：%s\n尝试账号：%s\n近 10 分钟内已失败 %d 次", ip, username, fails))
		}
		s.render(w, r, http.StatusOK, "login.html", map[string]any{
			"LoginPath": s.loginURL(),
			"Error":     "账号或密码不正确。",
		})
		return
	}
	if s.Store.GetSetting("totp_enabled", "0") == "1" && s.Store.GetSetting("totp_secret", "") != "" {
		ptok, err := s.Signer.Sign(brand.CLIName()+"-2fa", pending2FA{Username: username, IAT: time.Now().Unix()})
		if err != nil {
			http.Error(w, "2fa error", http.StatusInternalServerError)
			return
		}
		http.SetCookie(w, &http.Cookie{
			Name:     pending2FACookieName(),
			Value:    ptok,
			Path:     s.loginURL(),
			MaxAge:   300,
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
			Secure:   sysops.IsSecureRequest(r),
		})
		http.Redirect(w, r, s.loginURL()+"/2fa", http.StatusFound)
		return
	}
	if err := s.issueSessionCookie(w, r, username); err != nil {
		http.Error(w, "session error", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/", http.StatusFound)
}

func (s *Server) readPending2FA(r *http.Request) *pending2FA {
	c, err := r.Cookie(pending2FACookieName())
	if err != nil || c.Value == "" {
		return nil
	}
	var p pending2FA
	if err := s.Signer.Verify(brand.CLIName()+"-2fa", c.Value, &p); err != nil {
		return nil
	}
	age := time.Now().Unix() - p.IAT
	if age < 0 || age > 300 {
		return nil
	}
	return &p
}

func (s *Server) handleLogin2FAGet(w http.ResponseWriter, r *http.Request) {
	if s.readPending2FA(r) == nil {
		http.Redirect(w, r, s.loginURL(), http.StatusFound)
		return
	}
	s.render(w, r, http.StatusOK, "login-2fa.html", map[string]any{
		"ActionPath": s.loginURL() + "/2fa",
		"LoginPath":  s.loginURL(),
		"Error":      "",
	})
}

func (s *Server) handleLogin2FAPost(w http.ResponseWriter, r *http.Request) {
	p := s.readPending2FA(r)
	if p == nil {
		http.Redirect(w, r, s.loginURL(), http.StatusFound)
		return
	}
	ip := clientIP(r)
	if !s.RateLimiter.Allow("2fa", p.Username, ip, 10, 5*time.Minute) {
		s.render(w, r, http.StatusTooManyRequests, "login-2fa.html", map[string]any{
			"ActionPath": s.loginURL() + "/2fa",
			"LoginPath":  s.loginURL(),
			"Error":      "验证码尝试过于频繁，请 5 分钟后再试。",
		})
		return
	}
	_ = r.ParseForm()
	code := strings.TrimSpace(r.FormValue("code"))
	secret := s.Store.GetSetting("totp_secret", "")
	valid := VerifyTOTP(secret, code, time.Now())
	usedRecovery := false
	if !valid {
		if matched, nextJSON := ConsumeRecoveryCode(s.Store.GetSetting("totp_recovery_hashes", ""), code); matched {
			valid = true
			usedRecovery = true
			_ = s.Store.SetSetting("totp_recovery_hashes", nextJSON)
		}
	}
	if !valid {
		s.Store.RecordLogin(p.Username, ip, false)
		s.render(w, r, http.StatusUnauthorized, "login-2fa.html", map[string]any{
			"ActionPath": s.loginURL() + "/2fa",
			"LoginPath":  s.loginURL(),
			"Error":      "验证码或恢复码不正确，请重试。",
		})
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: pending2FACookieName(), Value: "", Path: s.loginURL(), MaxAge: -1, HttpOnly: true,
	})
	if err := s.issueSessionCookie(w, r, p.Username); err != nil {
		http.Error(w, "session error", http.StatusInternalServerError)
		return
	}
	if usedRecovery {
		s.Store.LogAction("2fa recovery", p.Username, "ok", ip)
	}
	http.Redirect(w, r, "/", http.StatusFound)
}

func (s *Server) handleLogoutAll(w http.ResponseWriter, r *http.Request, sess *SessionData) {
	if !s.verifyCSRF(w, r, sess) {
		return
	}
	_, _ = s.Store.BumpSessionEpoch()
	s.Store.LogAction("logout all", sess.Username, "ok", clientIP(r))
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName(),
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   sysops.IsSecureRequest(r),
	})
	s.redirectWithMessage(w, r, s.loginURL(), "已强制所有设备下线，请重新登录。", "")
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request, sess *SessionData) {
	if !s.verifyCSRF(w, r, sess) {
		return
	}
	_, _ = s.Store.BumpSessionEpoch()
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName(),
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   sysops.IsSecureRequest(r),
	})
	http.Redirect(w, r, s.loginURL(), http.StatusFound)
}

// --- Dashboard & Repair ---

type HomeClientRow struct {
	ID         int64
	Name       string
	Note       string
	Enabled    bool
	Online     bool
	Traffic    string
	QuotaLabel string
	ExpiresAt  string
	ResetDay   int
	LastSeen   string
}

type DailyBar struct {
	Day       string
	ShortDay  string
	TotalText string
	X         int
	Y         int
	Height    int
	LabelX    int
	HasData   bool
}

func buildDailyBars(rows []store.DailyTraffic) ([]DailyBar, string) {
	var maxBytes int64
	for _, d := range rows {
		if t := d.Uplink + d.Downlink; t > maxBytes {
			maxBytes = t
		}
	}
	const (
		chartTop    = 14
		chartHeight = 110
		barWidth    = 36
		stepX       = 84
		startX      = 28
	)
	bars := make([]DailyBar, 0, len(rows))
	for i, d := range rows {
		tot := d.Uplink + d.Downlink
		h := 4
		if maxBytes > 0 && tot > 0 {
			h = int(math.Round(float64(tot) / float64(maxBytes) * float64(chartHeight)))
			if h < 6 {
				h = 6
			}
		}
		short := d.Day
		if len(d.Day) >= 10 {
			short = d.Day[5:10]
		}
		x := startX + i*stepX
		bars = append(bars, DailyBar{
			Day:       d.Day,
			ShortDay:  short,
			TotalText: humanBytes(tot),
			X:         x,
			Y:         chartTop + chartHeight - h,
			Height:    h,
			LabelX:    x + barWidth/2,
			HasData:   tot > 0,
		})
	}
	peak := "0 B"
	if maxBytes > 0 {
		peak = humanBytes(maxBytes)
	}
	return bars, peak
}

func parseLimitInputs(quotaGBStr, expiresStr string) (int64, string, error) {
	var quotaBytes int64
	if q := strings.TrimSpace(quotaGBStr); q != "" {
		gb, err := strconv.ParseFloat(q, 64)
		if err != nil || gb < 0 || gb > 100000 {
			return 0, "", fmt.Errorf("流量上限请输入 0 到 100000 之间的数字（GB）")
		}
		quotaBytes = int64(math.Round(gb * 1024 * 1024 * 1024))
	}
	exp := strings.TrimSpace(expiresStr)
	if exp != "" {
		if _, err := time.ParseInLocation(store.DateLayout, exp, time.Local); err != nil {
			return 0, "", fmt.Errorf("到期日期格式不正确，应为 YYYY-MM-DD")
		}
	}
	return quotaBytes, exp, nil
}

func formatQuotaGB(bytes int64) string {
	if bytes <= 0 {
		return ""
	}
	gb := float64(bytes) / (1024 * 1024 * 1024)
	if math.Abs(gb-math.Round(gb)) < 0.05 {
		return fmt.Sprintf("%.0f", math.Round(gb))
	}
	return fmt.Sprintf("%.1f", gb)
}

type GuideView struct {
	Name       string
	SubURL     string
	GuideURL   string
	SingboxURL string
	DeepLinks  map[string]string
}

func parseResetDay(raw string) (int, error) {
	s := strings.TrimSpace(raw)
	if s == "" || s == "0" {
		return 0, nil
	}
	d, err := strconv.Atoi(s)
	if err != nil || d < 1 || d > 28 {
		return 0, fmt.Errorf("每月重置日请填 1 到 28 之间的整数（留空或 0 表示不自动重置）")
	}
	return d, nil
}

func (s *Server) runScheduledChecks() {
	resets, _ := s.Store.ProcessMonthlyResets()
	paused, _ := s.Store.EnforceLimits()
	if len(resets) > 0 || len(paused) > 0 {
		_ = s.applyConfig()
	}
	settings := s.Store.AllSettings()
	if len(paused) > 0 {
		notify.SendAsync(settings, "quota", "用户超限/到期已自动暂停",
			"受影响用户："+strings.Join(paused, "、"))
	}
	if warned, _ := s.Store.CheckQuotaWarnings(); len(warned) > 0 {
		names := make([]string, 0, len(warned))
		for _, c := range warned {
			names = append(names, c.Name)
		}
		notify.SendAsync(settings, "quota", "用户流量已达 80% 预警",
			"接近配额上限的用户："+strings.Join(names, "、"))
	}
}

func (s *Server) certInfo() (days int, notAfter string, hasInfo bool, warn bool) {
	if s.Preview {
		return 84, time.Now().AddDate(0, 0, 84).Format(store.DateLayout), true, false
	}
	d, na, ok := CertDaysRemaining(s.DataRoot)
	return d, na, ok, ok && d <= 7
}

func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request, sess *SessionData) {
	s.runScheduledChecks()
	settings := s.Store.AllSettings()
	clients, _ := s.Store.ListClients()
	traffic := s.Store.AllTraffic()
	running := s.Preview || singbox.ServiceRunning()

	var activeCount, recentCount int
	var totalUp, totalDown int64
	rows := make([]HomeClientRow, 0, len(clients))
	for _, c := range clients {
		if c.Enabled {
			activeCount++
		}
		tr := traffic[c.Name]
		total := tr.Uplink + tr.Downlink
		totalUp += tr.Uplink
		totalDown += tr.Downlink
		online := c.Enabled && recentlyActive(tr.LastSeen)
		if online {
			recentCount++
		}
		tStr := ""
		if total > 0 {
			tStr = humanBytes(total)
		}
		qLabel := ""
		if c.QuotaBytes > 0 {
			qLabel = humanBytes(c.QuotaBytes)
		}
		rows = append(rows, HomeClientRow{
			ID:         c.ID,
			Name:       c.Name,
			Note:       c.Note,
			Enabled:    c.Enabled,
			Online:     online,
			Traffic:    tStr,
			QuotaLabel: qLabel,
			ExpiresAt:  c.ExpiresAt,
			ResetDay:   c.ResetDay,
			LastSeen:   humanSince(tr.LastSeen),
		})
	}
	dailyBars, dailyPeak := buildDailyBars(s.Store.RecentDailyTraffic(7))
	certDays, certNotAfter, certHasInfo, certWarn := s.certInfo()

	var guideView *GuideView
	if gn := r.URL.Query().Get("guide"); gn != "" {
		if c, _ := s.Store.GetClient(gn); c != nil {
			su := s.subURL(r, *c)
			guideView = &GuideView{
				Name:       c.Name,
				SubURL:     su,
				GuideURL:   s.guideURL(r, *c),
				SingboxURL: strings.TrimRight(su, "/") + "/singbox.json",
				DeepLinks:  links.DeepLinks(su),
			}
		}
	}
	firstVisit := settings["guide_seen"] != "1"
	if firstVisit {
		_ = s.Store.SetSetting("guide_seen", "1")
	}
	openStep := 0
	if guideView != nil {
		openStep = 2
	} else if firstVisit || len(clients) == 0 || r.URL.Query().Get("guide_error") != "" {
		openStep = 1
	}

	platKey := links.DetectPlatform(r.Header.Get("User-Agent"))
	var myPlat *links.PlatformInfo
	for i := range links.Platforms {
		if links.Platforms[i].Key == platKey {
			myPlat = &links.Platforms[i]
			break
		}
	}

	var protos []singbox.Protocol
	for _, k := range singbox.EnabledKeys(settings) {
		p := singbox.ByKey[k]
		p.Port = singbox.ProtocolPort(p, settings)
		protos = append(protos, p)
	}

	msg, errMsg := s.readNotices(r)
	sniBroken := settings["reality_sni_ok"] == "0"
	s.render(w, r, http.StatusOK, "dashboard.html", map[string]any{
		"Active":          "home",
		"CSRFToken":       sess.CSRF,
		"Msg":             msg,
		"Error":           errMsg,
		"Running":         running,
		"Ready":           running && activeCount > 0 && !sniBroken,
		"ClientCount":     len(clients),
		"ActiveCount":     activeCount,
		"RecentCount":     recentCount,
		"TrafficTotal":    humanBytes(totalUp + totalDown),
		"TrafficUplink":   humanBytes(totalUp),
		"TrafficDownlink": humanBytes(totalDown),
		"HasTraffic":      totalUp+totalDown > 0,
		"Clients":         rows,
		"Protocols":       protos,
		"FirewallRules":   singbox.FirewallRules(settings),
		"PanelPort":       sysops.PanelPort(s.DataRoot),
		"ACMEPort":        sysops.ACMEPort,
		"Guide":           guideView,
		"GuideOpenStep":   openStep,
		"FirstVisit":      firstVisit,
		"SNIBroken":       sniBroken,
		"RealitySNI":      settings["reality_sni"],
		"ServerHost":      settings["public_host"],
		"MyPlatform":      myPlat,
		"Downloads":       links.Downloads,
		"PlatformHelpURL": brand.HelpURL(),
		"DailyBars":       dailyBars,
		"DailyPeak":       dailyPeak,
		"CertDays":        certDays,
		"CertNotAfter":    certNotAfter,
		"CertHasInfo":     certHasInfo,
		"CertWarn":        certWarn,
	})
}

func (s *Server) handleAPIOverview(w http.ResponseWriter, r *http.Request, _ *SessionData) {
	clients, _ := s.Store.ListClients()
	traffic := s.Store.AllTraffic()
	running := s.Preview || singbox.ServiceRunning()
	var activeCount, recentCount int
	var totalUp, totalDown int64
	type apiClient struct {
		Name     string `json:"name"`
		Enabled  bool   `json:"enabled"`
		Online   bool   `json:"online"`
		Traffic  string `json:"traffic"`
		LastSeen string `json:"last_seen"`
	}
	list := make([]apiClient, 0, len(clients))
	for _, c := range clients {
		if c.Enabled {
			activeCount++
		}
		tr := traffic[c.Name]
		tot := tr.Uplink + tr.Downlink
		totalUp += tr.Uplink
		totalDown += tr.Downlink
		on := c.Enabled && recentlyActive(tr.LastSeen)
		if on {
			recentCount++
		}
		tStr := "—"
		if tot > 0 {
			tStr = humanBytes(tot)
		}
		ls := humanSince(tr.LastSeen)
		if ls == "" {
			ls = "—"
		}
		list = append(list, apiClient{
			Name: c.Name, Enabled: c.Enabled, Online: on, Traffic: tStr, LastSeen: ls,
		})
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"running":          running,
		"client_count":     len(clients),
		"active_count":     activeCount,
		"recent_count":     recentCount,
		"traffic_total":    humanBytes(totalUp + totalDown),
		"traffic_uplink":   humanBytes(totalUp),
		"traffic_downlink": humanBytes(totalDown),
		"has_traffic":      totalUp+totalDown > 0,
		"clients":          list,
	})
}

func (s *Server) handleAPIHealthCheck(w http.ResponseWriter, r *http.Request, sess *SessionData) {
	if !s.verifyCSRF(w, r, sess) {
		return
	}
	settings := s.Store.AllSettings()
	sniHost := settings["reality_sni"]
	if sniHost == "" {
		sniHost = singbox.FallbackSNI
	}
	certDays, certNotAfter, certHasInfo, _ := s.certInfo()

	var sniOK bool
	var sniMS int64
	egressOK := true
	running := true
	if s.Preview {
		sniOK = true
		sniMS = 38
	} else {
		running = singbox.ServiceRunning()
		ok, dur := singbox.ProbeSNI(sniHost, 4*time.Second)
		sniOK = ok
		sniMS = dur.Milliseconds()
		if sysops.RelayAvailable(settings) && !singbox.RelayUsable(settings) {
			egressOK = false
		}
		if sysops.UplinkAvailable(settings) && !singbox.UplinkUsable(settings) {
			egressOK = false
		}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"running":        running,
		"sni_host":       sniHost,
		"sni_ok":         sniOK,
		"sni_ms":         sniMS,
		"egress_ok":      egressOK,
		"cert_has_info":  certHasInfo,
		"cert_days":      certDays,
		"cert_not_after": certNotAfter,
	})
}

func (s *Server) handleRepair(w http.ResponseWriter, r *http.Request, sess *SessionData) {
	if !s.verifyCSRF(w, r, sess) {
		return
	}
	if s.Preview {
		s.Store.LogAction("repair", "preview", "ok", "")
		s.redirectWithMessage(w, r, "/", "已经重新检查并启动，连接恢复正常（预览模式）。", "")
		return
	}
	swapped := ""
	sniOK := true
	oldSNI := s.Store.GetSetting("reality_sni", "")
	if !singbox.SNIUsable(oldSNI) {
		sniOK = false
		if picked, err := singbox.PickSNI(nil); err == nil && singbox.SNIUsable(picked) {
			sniOK = true
			if picked != oldSNI {
				_ = s.Store.SetSetting("reality_sni", picked)
				swapped = picked
			}
		}
	}
	if sniOK {
		_ = s.Store.SetSetting("reality_sni_ok", "1")
	} else {
		_ = s.Store.SetSetting("reality_sni_ok", "0")
	}
	if err := s.applyConfig(); err != nil {
		s.Store.LogAction("repair", "singbox", "error", err.Error())
		s.redirectWithMessage(w, r, "/", "", fmt.Sprintf("修复没有成功。请稍后再试，或在服务器上运行 %s repair 查看原因。", brand.CLIName()))
		return
	}
	if swapped != "" {
		s.Store.LogAction("repair", "auto sni", "ok", swapped)
		s.redirectWithMessage(w, r, "/", fmt.Sprintf("伪装域名连不上，已自动换成 %s 并重启。", swapped), "")
		return
	}
	if !sniOK {
		s.redirectWithMessage(w, r, "/", "", "服务已重启，但所有候选伪装域名都连不上，请稍后再试或在设置页手动填写。")
		return
	}
	s.Store.LogAction("repair", "singbox", "ok", "")
	s.redirectWithMessage(w, r, "/", "已经重新检查并启动，连接恢复正常。", "")
}

// --- Users CRUD ---

type ConnMethodsView struct {
	SubURL   string
	MethodID string
	Methods  []links.ConnectionMethod
}

type UserRow struct {
	ID           int64
	Name         string
	Note         string
	Enabled      bool
	Online       bool
	Traffic      string
	LastSeen     string
	QuotaBytes   int64
	QuotaGB      string
	QuotaLabel   string
	QuotaPct     int
	QuotaTone    string
	ExpiresAt    string
	Expired      bool
	ExpiringSoon bool
	ResetDay     int
	SubToken     string
	SubURL       string
	GuideURL     string
	GuideCode    string
	ConnView     ConnMethodsView
}

func isExpiringSoon(expiresAt string, now time.Time) bool {
	if expiresAt == "" {
		return false
	}
	t, err := time.ParseInLocation(store.DateLayout, expiresAt, time.Local)
	if err != nil {
		return false
	}
	end := t.Add(24*time.Hour - time.Second)
	return end.Before(now.AddDate(0, 0, 7))
}

func (s *Server) handleUsersGet(w http.ResponseWriter, r *http.Request, sess *SessionData) {
	s.runScheduledChecks()
	settings := s.Store.AllSettings()
	pin := ""
	if !s.Preview {
		pin = singbox.CertPin(s.DataRoot)
	}
	clients, _ := s.Store.ListClients()
	traffic := s.Store.AllTraffic()
	now := time.Now()
	rows := make([]UserRow, 0, len(clients))
	for _, c := range clients {
		su := s.subURL(r, c)
		tr := traffic[c.Name]
		total := tr.Uplink + tr.Downlink
		tStr := ""
		if total > 0 {
			tStr = humanBytes(total)
		}
		qLabel, qTone := "", ""
		qPct := 0
		if c.QuotaBytes > 0 {
			qLabel = humanBytes(c.QuotaBytes)
			qPct = int(math.Round(float64(total) / float64(c.QuotaBytes) * 100))
			if qPct > 100 {
				qPct = 100
			}
			if qPct >= 95 {
				qTone = "danger"
			} else if qPct >= 80 {
				qTone = "warn"
			}
		}
		rows = append(rows, UserRow{
			ID:           c.ID,
			Name:         c.Name,
			Note:         c.Note,
			Enabled:      c.Enabled,
			Online:       c.Enabled && recentlyActive(tr.LastSeen),
			Traffic:      tStr,
			LastSeen:     humanSince(tr.LastSeen),
			QuotaBytes:   c.QuotaBytes,
			QuotaGB:      formatQuotaGB(c.QuotaBytes),
			QuotaLabel:   qLabel,
			QuotaPct:     qPct,
			QuotaTone:    qTone,
			ExpiresAt:    c.ExpiresAt,
			Expired:      c.IsExpired(now),
			ExpiringSoon: isExpiringSoon(c.ExpiresAt, now),
			ResetDay:     c.ResetDay,
			SubToken:     c.SubToken,
			SubURL:       su,
			GuideURL:     s.guideURL(r, c),
			GuideCode:    s.Signer.GuideCode(c.GuideToken),
			ConnView: ConnMethodsView{
				SubURL:   su,
				MethodID: strconv.FormatInt(c.ID, 10),
				Methods:  links.ConnectionCardLinks(c, settings, pin, s.Preview),
			},
		})
	}
	msg, errMsg := s.readNotices(r)
	s.render(w, r, http.StatusOK, "users.html", map[string]any{
		"Active":    "users",
		"CSRFToken": sess.CSRF,
		"Msg":       msg,
		"Error":     errMsg,
		"OpenName":  r.URL.Query().Get("open"),
		"Clients":   rows,
	})
}

func (s *Server) handleUsersAdd(w http.ResponseWriter, r *http.Request, sess *SessionData) {
	if !s.verifyCSRF(w, r, sess) {
		return
	}
	next := r.FormValue("next")
	failTo := "/users"
	if next == "guide" {
		failTo = "/?guide_error=1"
	}
	name := strings.TrimSpace(r.FormValue("name"))
	if !store.ClientNameRe.MatchString(name) {
		s.redirectWithMessage(w, r, failTo, "", "名称只能用英文、数字和下划线，最长 32 个字符。")
		return
	}
	quotaBytes, expiresAt, err := parseLimitInputs(r.FormValue("quota_gb"), r.FormValue("expires_at"))
	if err != nil {
		s.redirectWithMessage(w, r, failTo, "", err.Error())
		return
	}
	resetDay, err := parseResetDay(r.FormValue("reset_day"))
	if err != nil {
		s.redirectWithMessage(w, r, failTo, "", err.Error())
		return
	}
	note := strings.TrimSpace(r.FormValue("note"))
	added, err := s.Store.AddClientFull(name, quotaBytes, expiresAt, note, resetDay)
	if err != nil || !added {
		s.redirectWithMessage(w, r, failTo, "", "这个名称已经用过了，换一个。")
		return
	}
	if err := s.applyConfig(); err != nil {
		_ = s.Store.DeleteClient(name)
		s.Store.LogAction("add client", name, "error", err.Error())
		s.redirectWithMessage(w, r, failTo, "", "没有添加成功，请先在首页点一次「检查并修复」。")
		return
	}
	s.Store.LogAction("add client", name, "ok", "")
	if next == "guide" {
		http.Redirect(w, r, "/?guide="+url.QueryEscape(name), http.StatusFound)
		return
	}
	s.redirectWithMessage(w, r, "/users?open="+url.QueryEscape(name), name+" 已经添加。把下面的教程链接和访问码发给他就能用。", "")
}

func (s *Server) handleUserAction(w http.ResponseWriter, r *http.Request, sess *SessionData) {
	if !s.verifyCSRF(w, r, sess) {
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/users/")
	parts := strings.Split(rest, "/")
	if len(parts) != 2 {
		writeNotFound(w)
		return
	}
	name, action := parts[0], parts[1]
	switch action {
	case "toggle":
		c, _ := s.Store.GetClient(name)
		if c == nil {
			s.redirectWithMessage(w, r, "/users", "", "没有找到这个用户。")
			return
		}
		enable := !c.Enabled
		_ = s.Store.SetClientEnabled(name, enable)
		if err := s.applyConfig(); err != nil {
			_ = s.Store.SetClientEnabled(name, c.Enabled)
			s.Store.LogAction("toggle client", name, "error", err.Error())
			s.redirectWithMessage(w, r, "/users", "", "暂时无法更改状态，请稍后再试。")
			return
		}
		msg := name + " 已经暂停。"
		if enable {
			msg = name + " 已经恢复使用。"
		}
		s.redirectWithMessage(w, r, "/users", msg, "")
	case "delete":
		c, _ := s.Store.GetClient(name)
		if c == nil {
			s.redirectWithMessage(w, r, "/users", "", "没有找到这个用户。")
			return
		}
		tr, hasTr := s.Store.AllTraffic()[name]
		_ = s.Store.DeleteClient(name)
		if err := s.applyConfig(); err != nil {
			var trPtr *store.Traffic
			if hasTr {
				trPtr = &tr
			}
			_ = s.Store.RestoreClient(c, trPtr)
			s.Store.LogAction("delete client", name, "error", err.Error())
			s.redirectWithMessage(w, r, "/users", "", "没有删除成功，旧连接仍然有效。")
			return
		}
		s.Store.LogAction("delete client", name, "ok", "")
		s.redirectWithMessage(w, r, "/users", name+" 已经删除，他手上的链接立刻失效。", "")
	case "rotate":
		old, _, err := s.Store.RotateClientCredentials(name)
		if err != nil || old == nil {
			s.redirectWithMessage(w, r, "/users", "", "没有找到这个用户。")
			return
		}
		if err := s.applyConfig(); err != nil {
			_ = s.Store.RestoreClientCredentials(name, old)
			s.Store.LogAction("rotate credentials", name, "error", err.Error())
			s.redirectWithMessage(w, r, "/users", "", "没有换成功，旧链接和旧连接仍然有效。")
			return
		}
		s.Store.LogAction("rotate credentials", name, "ok", "")
		s.redirectWithMessage(w, r, "/users", name+" 的旧链接和旧连接已经全部失效，请重新发送。", "")
	case "rotate-guide":
		tok, _ := s.Store.RotateGuideToken(name)
		if tok == "" {
			s.redirectWithMessage(w, r, "/users", "", "没有找到这个用户。")
			return
		}
		s.Store.LogAction("rotate guide", name, "ok", "")
		s.redirectWithMessage(w, r, "/users", name+" 的旧教程入口和访问码已失效，VPN 连接不受影响。", "")
	case "limits":
		c, _ := s.Store.GetClient(name)
		if c == nil {
			s.redirectWithMessage(w, r, "/users", "", "没有找到这个用户。")
			return
		}
		quotaBytes, expiresAt, err := parseLimitInputs(r.FormValue("quota_gb"), r.FormValue("expires_at"))
		if err != nil {
			s.redirectWithMessage(w, r, "/users?open="+url.QueryEscape(name), "", err.Error())
			return
		}
		resetDay, err := parseResetDay(r.FormValue("reset_day"))
		if err != nil {
			s.redirectWithMessage(w, r, "/users?open="+url.QueryEscape(name), "", err.Error())
			return
		}
		note := strings.TrimSpace(r.FormValue("note"))
		if err := s.Store.UpdateClientLimitsAndMeta(name, quotaBytes, expiresAt, note, resetDay); err != nil {
			s.redirectWithMessage(w, r, "/users?open="+url.QueryEscape(name), "", "保存配置失败："+err.Error())
			return
		}
		s.runScheduledChecks()
		s.Store.LogAction("update limits", name, "ok", fmt.Sprintf("quota=%d exp=%s reset=%d", quotaBytes, expiresAt, resetDay))
		s.redirectWithMessage(w, r, "/users?open="+url.QueryEscape(name), name+" 的配额、备注与周期设置已更新。", "")
	case "reset-traffic":
		c, _ := s.Store.GetClient(name)
		if c == nil {
			s.redirectWithMessage(w, r, "/users", "", "没有找到这个用户。")
			return
		}
		reenable := !c.Enabled && !c.IsExpired(time.Now())
		if err := s.Store.ResetClientTraffic(name, reenable); err != nil {
			s.redirectWithMessage(w, r, "/users?open="+url.QueryEscape(name), "", "清零流量失败："+err.Error())
			return
		}
		if reenable {
			_ = s.applyConfig()
		}
		s.Store.LogAction("reset traffic", name, "ok", "")
		s.redirectWithMessage(w, r, "/users?open="+url.QueryEscape(name), name+" 的已用流量已清零。", "")
	default:
		writeNotFound(w)
	}
}

// --- Egress (FIXED: Dedicated GET/POST /egress) ---

func (s *Server) handleEgressGet(w http.ResponseWriter, r *http.Request, sess *SessionData) {
	settings := s.Store.AllSettings()
	msg, errMsg := s.readNotices(r)
	s.render(w, r, http.StatusOK, "egress.html", map[string]any{
		"Active":       "egress",
		"CSRFToken":    sess.CSRF,
		"Msg":          msg,
		"Error":        errMsg,
		"Settings":     settings,
		"RelayActive":  sysops.RelayAvailable(settings),
		"UplinkActive": sysops.UplinkAvailable(settings),
	})
}

func (s *Server) handleEgressPost(w http.ResponseWriter, r *http.Request, sess *SessionData) {
	if !s.verifyCSRF(w, r, sess) {
		return
	}
	_ = r.ParseForm()
	boolFlag := func(v string) string {
		if v == "1" || v == "on" || v == "true" {
			return "1"
		}
		return "0"
	}
	relayVals := map[string]string{
		"relay_type":     strings.ToLower(strings.TrimSpace(r.FormValue("relay_type"))),
		"relay_server":   strings.TrimSpace(r.FormValue("relay_server")),
		"relay_port":     strings.TrimSpace(r.FormValue("relay_port")),
		"relay_username": strings.TrimSpace(r.FormValue("relay_username")),
		"relay_password": r.FormValue("relay_password"),
		"relay_udp":      boolFlag(r.FormValue("relay_udp")),
	}
	if relayVals["relay_type"] != "" {
		if _, err := sysops.ParseRelaySettings(relayVals); err != nil {
			s.redirectWithMessage(w, r, "/egress", "", "住宅代理设置有问题："+err.Error())
			return
		}
	} else {
		relayVals["relay_server"] = ""
		relayVals["relay_port"] = ""
		relayVals["relay_username"] = ""
		relayVals["relay_password"] = ""
	}

	uplinkVals := map[string]string{
		"uplink_type":          strings.ToLower(strings.TrimSpace(r.FormValue("uplink_type"))),
		"uplink_server":        strings.TrimSpace(r.FormValue("uplink_server")),
		"uplink_port":          strings.TrimSpace(r.FormValue("uplink_port")),
		"uplink_uuid":          strings.TrimSpace(r.FormValue("uplink_uuid")),
		"uplink_password":      r.FormValue("uplink_password"),
		"uplink_sni":           strings.TrimSpace(r.FormValue("uplink_sni")),
		"uplink_public_key":    strings.TrimSpace(r.FormValue("uplink_public_key")),
		"uplink_short_id":      strings.TrimSpace(r.FormValue("uplink_short_id")),
		"uplink_hy2_obfs":      strings.TrimSpace(r.FormValue("uplink_hy2_obfs")),
		"uplink_allow_private": boolFlag(r.FormValue("uplink_allow_private")),
	}
	if uplinkVals["uplink_type"] != "" {
		if _, err := sysops.ParseUplinkSettings(uplinkVals); err != nil {
			s.redirectWithMessage(w, r, "/egress", "", "中转落地设置有问题："+err.Error())
			return
		}
	} else {
		for _, k := range []string{"uplink_server", "uplink_port", "uplink_uuid", "uplink_password",
			"uplink_sni", "uplink_public_key", "uplink_short_id", "uplink_hy2_obfs"} {
			uplinkVals[k] = ""
		}
	}

	before := s.Store.AllSettings()
	updates := map[string]string{}
	for k, v := range relayVals {
		updates[k] = v
	}
	for k, v := range uplinkVals {
		updates[k] = v
	}
	if relayVals["relay_type"] != "" {
		if s.Preview || singbox.RelayUsable(relayVals) {
			updates["relay_ok"] = "1"
		} else {
			updates["relay_ok"] = "0"
		}
	} else {
		updates["relay_ok"] = "1"
	}
	if uplinkVals["uplink_type"] != "" {
		if s.Preview || singbox.UplinkUsable(uplinkVals) {
			updates["uplink_ok"] = "1"
		} else {
			updates["uplink_ok"] = "0"
		}
	} else {
		updates["uplink_ok"] = "1"
	}

	if err := s.Store.SetSettings(updates); err != nil {
		s.redirectWithMessage(w, r, "/egress", "", "保存失败："+err.Error())
		return
	}
	if err := s.applyConfig(); err != nil {
		rollback := map[string]string{}
		for k := range updates {
			rollback[k] = before[k]
		}
		_ = s.Store.SetSettings(rollback)
		_ = s.applyConfig()
		s.Store.LogAction("change egress", "egress", "error", err.Error())
		s.redirectWithMessage(w, r, "/egress", "", "出网配置没有生效，已恢复原来的配置。")
		return
	}
	s.Store.LogAction("change egress", "egress", "ok", "")
	s.redirectWithMessage(w, r, "/egress", "出网策略已保存并生效，用户的订阅链接无需改动。", "")
}

// --- Settings ---

type UpdateStatus struct {
	State   string `json:"state"`
	Message string `json:"message"`
	At      string `json:"at"`
}

func (s *Server) readUpdateStatus() UpdateStatus {
	var st UpdateStatus
	raw := s.Store.GetSetting("update_status", "")
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &st)
	}
	return st
}

func (s *Server) popRecoveryCodes(w http.ResponseWriter, r *http.Request) []string {
	c, err := r.Cookie(flashRecoveryCookie())
	if err != nil || c.Value == "" {
		return nil
	}
	http.SetCookie(w, &http.Cookie{
		Name: flashRecoveryCookie(), Value: "", Path: "/settings", MaxAge: -1, HttpOnly: true,
	})
	var payload struct {
		Codes []string `json:"c"`
		IAT   int64    `json:"t"`
	}
	if err := s.Signer.Verify(brand.CLIName()+"-rec", c.Value, &payload); err != nil {
		return nil
	}
	if time.Now().Unix()-payload.IAT > 180 {
		return nil
	}
	return payload.Codes
}

func (s *Server) handleSettingsGet(w http.ResponseWriter, r *http.Request, sess *SessionData) {
	settings := s.Store.AllSettings()
	msg, errMsg := s.readNotices(r)
	pendingSecret := ""
	if r.URL.Query().Get("totp_setup") == "1" {
		pendingSecret = settings["totp_pending_secret"]
	}
	s.render(w, r, http.StatusOK, "settings.html", map[string]any{
		"Active":            "settings",
		"CSRFToken":         sess.CSRF,
		"Msg":               msg,
		"Error":             errMsg,
		"AdminUsername":     sess.Username,
		"Settings":          settings,
		"EnabledKeys":       singbox.EnabledKeys(settings),
		"AllProtocols":      singbox.Protocols,
		"LoginFullURL":      s.subBase(r) + s.loginURL(),
		"PanelPort":         sysops.PanelPort(s.DataRoot),
		"ACMEPort":          sysops.ACMEPort,
		"FirewallRules":     singbox.FirewallRules(settings),
		"UpdateStatus":      s.readUpdateStatus(),
		"LoginLogs":         s.Store.ListLoginLogs(15),
		"OperationLogs":     s.Store.ListOperationLogs(20),
		"TOTPEnabled":       settings["totp_enabled"] == "1" && settings["totp_secret"] != "",
		"TOTPPendingSecret": pendingSecret,
		"TOTPRecoveryCodes": s.popRecoveryCodes(w, r),
		"NotifyQuota":       notify.EventEnabled(settings, "quota"),
		"NotifyLoginFail":   notify.EventEnabled(settings, "login_fail"),
		"NotifyCert":        notify.EventEnabled(settings, "cert"),
		"NodePrefix":        settings["node_prefix"],
	})
}

func (s *Server) handleTOTPSetup(w http.ResponseWriter, r *http.Request, sess *SessionData) {
	if !s.verifyCSRF(w, r, sess) {
		return
	}
	sec := GenerateTOTPSecret()
	_ = s.Store.SetSetting("totp_pending_secret", sec)
	http.Redirect(w, r, "/settings?totp_setup=1#totp-card", http.StatusFound)
}

func (s *Server) handleTOTPQR(w http.ResponseWriter, r *http.Request, sess *SessionData) {
	sec := s.Store.GetSetting("totp_pending_secret", "")
	if sec == "" {
		writeNotFound(w)
		return
	}
	uri := OTPAuthURL(brand.ProductName(), sess.Username, sec)
	png, err := s.qrPNG(uri)
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	_, _ = w.Write(png)
}

func (s *Server) handleTOTPEnable(w http.ResponseWriter, r *http.Request, sess *SessionData) {
	if !s.verifyCSRF(w, r, sess) {
		return
	}
	_ = r.ParseForm()
	code := strings.TrimSpace(r.FormValue("code"))
	sec := s.Store.GetSetting("totp_pending_secret", "")
	if sec == "" {
		s.redirectWithMessage(w, r, "/settings", "", "请先点击「开始配置两步验证」。")
		return
	}
	if !VerifyTOTP(sec, code, time.Now()) {
		s.redirectWithMessage(w, r, "/settings?totp_setup=1", "", "6 位动态验证码不正确，请确认手机时间已自动同步后重试。")
		return
	}
	plain, hashes := GenerateRecoveryCodes(8)
	hashJSON, _ := json.Marshal(hashes)
	_ = s.Store.SetSettings(map[string]string{
		"totp_enabled":         "1",
		"totp_secret":          sec,
		"totp_pending_secret":  "",
		"totp_recovery_hashes": string(hashJSON),
	})
	if tok, err := s.Signer.Sign(brand.CLIName()+"-rec", map[string]any{"c": plain, "t": time.Now().Unix()}); err == nil {
		http.SetCookie(w, &http.Cookie{
			Name:     flashRecoveryCookie(),
			Value:    tok,
			Path:     "/settings",
			MaxAge:   180,
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
			Secure:   sysops.IsSecureRequest(r),
		})
	}
	s.Store.LogAction("enable 2fa", sess.Username, "ok", "")
	s.redirectWithMessage(w, r, "/settings#totp-card", "两步验证（2FA）已启用！请立即妥善保存下方的一次性恢复码。", "")
}

func (s *Server) handleTOTPDisable(w http.ResponseWriter, r *http.Request, sess *SessionData) {
	if !s.verifyCSRF(w, r, sess) {
		return
	}
	_ = r.ParseForm()
	if !s.Store.VerifyAdmin(sess.Username, r.FormValue("current_password")) {
		s.redirectWithMessage(w, r, "/settings#totp-card", "", "当前密码不正确，未关闭两步验证。")
		return
	}
	_ = s.Store.SetSettings(map[string]string{
		"totp_enabled":         "0",
		"totp_secret":          "",
		"totp_pending_secret":  "",
		"totp_recovery_hashes": "",
	})
	s.Store.LogAction("disable 2fa", sess.Username, "ok", "")
	s.redirectWithMessage(w, r, "/settings#totp-card", "已关闭两步验证。", "")
}

func (s *Server) handleSettingsNotify(w http.ResponseWriter, r *http.Request, sess *SessionData) {
	if !s.verifyCSRF(w, r, sess) {
		return
	}
	_ = r.ParseForm()
	tgToken := strings.TrimSpace(r.FormValue("tg_bot_token"))
	tgChat := strings.TrimSpace(r.FormValue("tg_chat_id"))
	whURL := strings.TrimSpace(r.FormValue("webhook_url"))
	if whURL != "" {
		u, err := url.Parse(whURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			s.redirectWithMessage(w, r, "/settings#notify-card", "", "Webhook 地址必须是有效的 http:// 或 https:// 链接。")
			return
		}
	}
	var events []string
	for _, ev := range r.Form["notify_events"] {
		switch ev {
		case "quota", "login_fail", "cert":
			events = append(events, ev)
		}
	}
	updates := map[string]string{
		"tg_bot_token":  tgToken,
		"tg_chat_id":    tgChat,
		"webhook_url":   whURL,
		"notify_events": strings.Join(events, ","),
	}
	_ = s.Store.SetSettings(updates)
	s.Store.LogAction("update notify", "settings", "ok", strings.Join(events, ","))

	if r.FormValue("send_test") == "1" {
		if s.Preview {
			s.redirectWithMessage(w, r, "/settings#notify-card", "通知设置已保存（预览模式已模拟发送测试消息）。", "")
			return
		}
		all := s.Store.AllSettings()
		if !notify.Configured(all) {
			s.redirectWithMessage(w, r, "/settings#notify-card", "", "请至少填写 Telegram Bot Token + Chat ID 或 Webhook 地址后再测试。")
			return
		}
		if err := notify.Send(all, "test", "测试告警通知", "这是一条来自 NodePanel v"+brand.Version+" 的测试消息，说明告警通道工作正常。"); err != nil {
			s.redirectWithMessage(w, r, "/settings#notify-card", "", "设置已保存，但测试发送失败："+err.Error())
			return
		}
		s.redirectWithMessage(w, r, "/settings#notify-card", "通知设置已保存，测试消息发送成功！", "")
		return
	}
	s.redirectWithMessage(w, r, "/settings#notify-card", "通知告警设置已保存。", "")
}

func (s *Server) handleSettingsBackup(w http.ResponseWriter, r *http.Request, sess *SessionData) {
	tmp := filepath.Join(os.TempDir(), fmt.Sprintf("nodepanel-dl-%d.db", time.Now().UnixNano()))
	defer os.Remove(tmp)
	if err := s.Store.BackupTo(tmp); err != nil {
		s.redirectWithMessage(w, r, "/settings", "", "生成备份失败："+err.Error())
		return
	}
	raw, err := os.ReadFile(tmp)
	if err != nil {
		s.redirectWithMessage(w, r, "/settings", "", "读取备份失败："+err.Error())
		return
	}
	s.Store.LogAction("web backup", sess.Username, "ok", fmt.Sprintf("%d bytes", len(raw)))
	fname := fmt.Sprintf("nodepanel-backup-%s.db", time.Now().Format("20060102-150405"))
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, fname))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

func (s *Server) handleSettingsRestore(w http.ResponseWriter, r *http.Request, sess *SessionData) {
	r.Body = http.MaxBytesReader(w, r.Body, 32<<20)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		s.redirectWithMessage(w, r, "/settings", "", "上传备份文件过大或格式无效。")
		return
	}
	if !s.verifyCSRF(w, r, sess) {
		return
	}
	file, _, err := r.FormFile("backup_file")
	if err != nil {
		s.redirectWithMessage(w, r, "/settings", "", "请选择要恢复的 .db 备份文件。")
		return
	}
	defer file.Close()
	tmp := filepath.Join(os.TempDir(), fmt.Sprintf("nodepanel-restore-%d.db", time.Now().UnixNano()))
	defer os.Remove(tmp)
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		s.redirectWithMessage(w, r, "/settings", "", "创建临时文件失败。")
		return
	}
	if _, err := io.Copy(out, file); err != nil {
		_ = out.Close()
		s.redirectWithMessage(w, r, "/settings", "", "读取上传文件失败。")
		return
	}
	_ = out.Close()
	if err := s.Store.RestoreFrom(tmp); err != nil {
		s.redirectWithMessage(w, r, "/settings", "", "恢复失败："+err.Error())
		return
	}
	if err := s.applyConfig(); err != nil {
		s.Store.LogAction("web restore", sess.Username, "error", err.Error())
		s.redirectWithMessage(w, r, "/settings", "", "数据库已恢复，但重启服务失败，请在首页点「检查并修复」。")
		return
	}
	s.Store.LogAction("web restore", sess.Username, "ok", "")
	s.redirectWithMessage(w, r, "/settings", "备份已恢复并重新应用配置。", "")
}

func (s *Server) handleSettingsAccount(w http.ResponseWriter, r *http.Request, sess *SessionData) {
	if !s.verifyCSRF(w, r, sess) {
		return
	}
	_ = r.ParseForm()
	username := strings.TrimSpace(r.FormValue("username"))
	curPW := r.FormValue("current_password")
	newPW := r.FormValue("password")
	ip := clientIP(r)
	if s.Store.LoginBlocked(ip, LoginWindowSec, LoginMaxIP, LoginMaxGlobal) {
		s.redirectWithMessage(w, r, "/settings", "", "失败次数太多，请 10 分钟后再试。")
		return
	}
	ok := s.Store.VerifyAdmin(sess.Username, curPW)
	s.Store.RecordLogin(sess.Username, ip, ok)
	if !ok {
		s.redirectWithMessage(w, r, "/settings", "", "当前密码不正确，请重新输入。")
		return
	}
	if !usernameRe.MatchString(username) {
		s.redirectWithMessage(w, r, "/settings", "", "管理账号只能用英文、数字和下划线。")
		return
	}
	if newPW != "" {
		if _, err := store.ValidateAdminPassword(newPW); err != nil {
			s.redirectWithMessage(w, r, "/settings", "", err.Error())
			return
		}
	}
	if err := s.Store.UpdateAdminCredentials(sess.Username, username, newPW); err != nil {
		s.redirectWithMessage(w, r, "/settings", "", "这个管理账号不能用，换一个。")
		return
	}
	_, _ = s.Store.BumpSessionEpoch()
	s.Store.LogAction("change account", username, "ok", "")
	http.SetCookie(w, &http.Cookie{Name: sessionCookieName(), Value: "", Path: "/", MaxAge: -1, HttpOnly: true})
	http.Redirect(w, r, s.loginURL(), http.StatusFound)
}

func (s *Server) handleSettingsServer(w http.ResponseWriter, r *http.Request, sess *SessionData) {
	if !s.verifyCSRF(w, r, sess) {
		return
	}
	_ = r.ParseForm()
	rawHost := strings.TrimSpace(r.FormValue("public_host"))
	host := rawHost
	if !s.Preview && rawHost != "" {
		h, err := sysops.CanonicalPublicHost(rawHost)
		if err != nil {
			s.redirectWithMessage(w, r, "/settings", "", err.Error())
			return
		}
		host = h
	}
	days, err := strconv.Atoi(r.FormValue("session_days"))
	if err != nil || days < 1 {
		days = 30
	} else if days > 365 {
		days = 365
	}
	oldPort := sysops.PanelPort(s.DataRoot)
	reqPort := oldPort
	if ps := strings.TrimSpace(r.FormValue("panel_port")); ps != "" {
		p, err := strconv.Atoi(ps)
		if err != nil || p < 1024 || p > 65535 || p == sysops.ACMEPort {
			s.redirectWithMessage(w, r, "/settings", "", "管理页面端口必须在 1024 到 65535 之间。")
			return
		}
		reqPort = p
	}
	var keys []string
	for _, k := range r.Form["protocols"] {
		if _, ok := singbox.ByKey[k]; ok {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		keys = append([]string(nil), singbox.DefaultKeys...)
	}
	sni := strings.TrimSpace(r.FormValue("reality_sni"))
	if sni != "" && !sniHostRe.MatchString(sni) {
		s.redirectWithMessage(w, r, "/settings", "", "伪装域名格式不正确。")
		return
	}

	before := s.Store.AllSettings()
	hostChanged := before["public_host"] != "" && host != "" && host != before["public_host"]
	nodePrefix := strings.TrimSpace(r.FormValue("node_prefix"))
	if len([]rune(nodePrefix)) > 32 {
		nodePrefix = string([]rune(nodePrefix)[:32])
	}
	updates := map[string]string{
		"public_host":  host,
		"session_days": strconv.Itoa(days),
		"hy2_obfs":     strings.TrimSpace(r.FormValue("hy2_obfs")),
		"protocols":    strings.Join(keys, ","),
		"node_prefix":  nodePrefix,
	}
	if sni != "" {
		updates["reality_sni"] = sni
		if s.Preview || singbox.SNIUsable(sni) {
			updates["reality_sni_ok"] = "1"
		} else {
			updates["reality_sni_ok"] = "0"
		}
	}
	_ = s.Store.SetSettings(updates)
	if err := s.applyConfig(); err != nil {
		rollback := map[string]string{}
		for k := range updates {
			rollback[k] = before[k]
		}
		_ = s.Store.SetSettings(rollback)
		_ = s.applyConfig()
		s.redirectWithMessage(w, r, "/settings", "", "设置没有生效，已恢复原来的配置。")
		return
	}
	if reqPort != oldPort {
		if s.Preview {
			s.redirectWithMessage(w, r, "/settings", "预览模式不会实际切换管理端口。", "")
			return
		}
		if _, err := sysops.PrivilegedAction(map[string]any{"action": "change_panel_port", "port": reqPort}); err != nil {
			s.redirectWithMessage(w, r, "/settings", "", "其它设置已保存，但端口没有修改："+err.Error())
			return
		}
		auth, _ := sysops.Authority(singbox.PublicHost(s.Store.AllSettings()), reqPort)
		s.render(w, r, http.StatusOK, "port-switch.html", map[string]any{
			"Active":    "settings",
			"CSRFToken": sess.CSRF,
			"NewPort":   reqPort,
			"OldPort":   oldPort,
			"NewURL":    "https://" + auth + "/settings",
		})
		return
	}
	s.Store.LogAction("change server", "settings", "ok", "")
	if hostChanged {
		s.redirectWithMessage(w, r, "/settings", "设置已保存。若已切换为自定义域名或新 IP，请确认 HTTPS 证书已匹配新地址。", "")
		return
	}
	s.redirectWithMessage(w, r, "/settings", "设置已保存。", "")
}

func (s *Server) handleRescanSNI(w http.ResponseWriter, r *http.Request, sess *SessionData) {
	if !s.verifyCSRF(w, r, sess) {
		return
	}
	target := "/settings"
	if r.FormValue("next") == "home" {
		target = "/"
	}
	if s.Preview {
		s.redirectWithMessage(w, r, target, "预览模式不执行扫描。", "")
		return
	}
	cur := s.Store.GetSetting("reality_sni", "")
	var cands []string
	for _, h := range singbox.SNICandidates {
		if h != cur {
			cands = append(cands, h)
		}
	}
	picked, err := singbox.PickSNI(cands)
	if err != nil {
		s.redirectWithMessage(w, r, target, "", "没有找到其他可用的伪装域名，原设置保持不变。")
		return
	}
	_ = s.Store.SetSettings(map[string]string{"reality_sni": picked, "reality_sni_ok": "1"})
	if err := s.applyConfig(); err != nil {
		_ = s.Store.SetSetting("reality_sni", cur)
		s.redirectWithMessage(w, r, target, "", "扫描后重启失败，已恢复原伪装域名。")
		return
	}
	s.redirectWithMessage(w, r, target, fmt.Sprintf("伪装域名已更换为 %s。", picked), "")
}

func (s *Server) handleExportUplink(w http.ResponseWriter, r *http.Request, sess *SessionData) {
	if !s.verifyCSRF(w, r, sess) {
		return
	}
	_ = r.ParseForm()
	key := strings.TrimSpace(r.FormValue("key"))
	if key != "vless-reality" && key != "hysteria2" {
		s.redirectWithMessage(w, r, "/egress", "", "中转落地只支持日常连接（VLESS+REALITY）和弱网连接（Hysteria2）。")
		return
	}
	name := strings.TrimSpace(r.FormValue("client_name"))
	if name == "" {
		name = "entry"
	}
	if !store.ClientNameRe.MatchString(name) {
		s.redirectWithMessage(w, r, "/egress", "", "用于中转的用户名只能用英文、数字和下划线。")
		return
	}
	client, _ := s.Store.GetClient(name)
	if client == nil {
		ok, err := s.Store.AddClient(name)
		if err != nil || !ok {
			s.redirectWithMessage(w, r, "/egress", "", "创建中转用户失败。")
			return
		}
		if err := s.applyConfig(); err != nil {
			_ = s.Store.DeleteClient(name)
			s.redirectWithMessage(w, r, "/egress", "", "创建中转用户失败，请先在首页点一次「检查并修复」。")
			return
		}
		client, _ = s.Store.GetClient(name)
	}
	if !client.Enabled {
		s.redirectWithMessage(w, r, "/egress", "", fmt.Sprintf("用户 %s 已暂停，请先恢复再导出。", name))
		return
	}
	settings := s.Store.AllSettings()
	proto := singbox.ByKey[key]
	type kvEntry struct{ Key, Value string }
	values := map[string]string{
		"uplink_type":   key,
		"uplink_server": settings["public_host"],
		"uplink_port":   strconv.Itoa(singbox.PublicProtocolPort(proto, settings)),
	}
	var order []string
	if key == "vless-reality" {
		sni := settings["reality_sni"]
		if sni == "" {
			sni = singbox.FallbackSNI
		}
		values["uplink_uuid"] = client.UUID
		values["uplink_sni"] = sni
		values["uplink_public_key"] = settings["reality_public_key"]
		values["uplink_short_id"] = settings["reality_short_id"]
		order = []string{"uplink_type", "uplink_server", "uplink_port", "uplink_uuid", "uplink_sni", "uplink_public_key", "uplink_short_id"}
	} else {
		values["uplink_password"] = client.Password
		values["uplink_hy2_obfs"] = settings["hy2_obfs"]
		order = []string{"uplink_type", "uplink_server", "uplink_port", "uplink_password", "uplink_hy2_obfs"}
	}
	if values["uplink_server"] == "" {
		s.redirectWithMessage(w, r, "/egress", "", "本机还没有配置服务器地址，请先在「设置 → 高级设置」中填写。")
		return
	}
	entries := make([]kvEntry, 0, len(order))
	for _, k := range order {
		entries = append(entries, kvEntry{Key: k, Value: values[k]})
	}
	notes := []string{
		"把下面的参数原样填到入口机的「中转/落地 → 中转落地」里，保存即可生效。",
		fmt.Sprintf("入口机在本机上的身份是用户 %s：在「用户」页暂停或重置它，入口机会立刻断开。", name),
	}
	s.render(w, r, http.StatusOK, "uplink-export.html", map[string]any{
		"Active":     "egress",
		"CSRFToken":  sess.CSRF,
		"ClientName": name,
		"TechName":   proto.TechName,
		"Entries":    entries,
		"Values":     values,
		"Notes":      notes,
	})
}

func (s *Server) handleStartUpdate(w http.ResponseWriter, r *http.Request, sess *SessionData) {
	if !s.verifyCSRF(w, r, sess) {
		return
	}
	if s.Preview {
		s.redirectWithMessage(w, r, "/settings", "预览模式不会实际更新。", "")
		return
	}
	raw, _ := json.Marshal(UpdateStatus{State: "queued", Message: "正在启动更新…", At: time.Now().Format(store.TimeLayout)})
	_ = s.Store.SetSetting("update_status", string(raw))
	if _, err := sysops.PrivilegedAction(map[string]any{"action": "start_update"}); err != nil {
		_ = s.Store.SetSetting("update_status", "")
		s.redirectWithMessage(w, r, "/settings", "", "没能启动更新："+err.Error())
		return
	}
	s.render(w, r, http.StatusOK, "update.html", map[string]any{
		"Active":    "settings",
		"CSRFToken": sess.CSRF,
	})
}

func (s *Server) handleUpdateStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(s.readUpdateStatus())
}

// --- Public Guide & Subscriptions ---

func (s *Server) guideUnlocked(r *http.Request, token string) bool {
	if s.currentSession(r) != nil {
		return true
	}
	c, err := r.Cookie(guideCookieName())
	if err != nil || c.Value == "" {
		return false
	}
	var gs GuideSession
	if err := s.Signer.Verify(brand.CLIName()+"-guide", c.Value, &gs); err != nil {
		return false
	}
	age := time.Now().Unix() - gs.IAT
	return gs.Token == token && age >= 0 && age < GuideSessionAge
}

func (s *Server) handleGuide(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimPrefix(r.URL.Path, "/guide/")
	if token == "" || strings.Contains(token, "/") {
		writeNotFound(w)
		return
	}
	client, _ := s.Store.GetClientByGuideToken(token)
	if client == nil || !client.Enabled {
		writeNotFound(w)
		return
	}
	if r.Method == http.MethodPost {
		if !s.RateLimiter.Allow("guide", token, clientIP(r), 5, time.Minute) {
			http.Error(w, "请求太频繁，请稍后再试。", http.StatusTooManyRequests)
			return
		}
		_ = r.ParseForm()
		supplied := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(r.FormValue("code")), " ", ""))
		expected := s.Signer.GuideCode(client.GuideToken)
		if subtle.ConstantTimeCompare([]byte(supplied), []byte(expected)) != 1 {
			s.render(w, r, http.StatusUnauthorized, "guide-access.html", map[string]any{
				"GuidePath": "/guide/" + token,
				"Error":     "访问码不正确。",
			})
			return
		}
		tok, _ := s.Signer.Sign(brand.CLIName()+"-guide", GuideSession{Token: token, IAT: time.Now().Unix()})
		http.SetCookie(w, &http.Cookie{
			Name:     guideCookieName(),
			Value:    tok,
			Path:     "/guide/" + token,
			MaxAge:   GuideSessionAge,
			HttpOnly: true,
			SameSite: http.SameSiteStrictMode,
			Secure:   sysops.IsSecureRequest(r),
		})
		http.Redirect(w, r, "/guide/"+token, http.StatusSeeOther)
		return
	}
	if !s.guideUnlocked(r, token) {
		s.render(w, r, http.StatusOK, "guide-access.html", map[string]any{
			"GuidePath": "/guide/" + token,
			"Error":     "",
		})
		return
	}
	settings := s.Store.AllSettings()
	pin := ""
	if !s.Preview {
		pin = singbox.CertPin(s.DataRoot)
	}
	detected := links.DetectPlatform(r.Header.Get("User-Agent"))
	plats := append([]links.PlatformInfo(nil), links.Platforms...)
	sort.SliceStable(plats, func(i, j int) bool {
		return plats[i].Key == detected && plats[j].Key != detected
	})
	su := s.subURL(r, *client)
	s.render(w, r, http.StatusOK, "howto.html", map[string]any{
		"Client":          client,
		"SubURL":          su,
		"DeepLinks":       links.DeepLinks(su),
		"Platforms":       plats,
		"Downloads":       links.Downloads,
		"PlatformHelpURL": brand.HelpURL(),
		"Detected":        detected,
		"ConnView": ConnMethodsView{
			SubURL:   su,
			MethodID: "tutorial",
			Methods:  links.ConnectionCardLinks(*client, settings, pin, s.Preview),
		},
	})
}

func (s *Server) qrPNG(payload string) ([]byte, error) {
	s.qrMu.RLock()
	if b, ok := s.qrCache[payload]; ok {
		s.qrMu.RUnlock()
		return b, nil
	}
	s.qrMu.RUnlock()

	select {
	case s.qrSlots <- struct{}{}:
		defer func() { <-s.qrSlots }()
	default:
		return nil, fmt.Errorf("二维码生成繁忙，请稍后重试")
	}
	png, err := qrcode.Encode(payload, qrcode.Medium, 256)
	if err != nil {
		return nil, err
	}
	s.qrMu.Lock()
	if len(s.qrCache) >= 128 {
		s.qrCache = map[string][]byte{}
	}
	s.qrCache[payload] = png
	s.qrMu.Unlock()
	return png, nil
}

func (s *Server) userinfoHeader(c store.Client) string {
	tr := s.Store.AllTraffic()[c.Name]
	return fmt.Sprintf("upload=%d; download=%d; total=%d; expire=%d",
		tr.Uplink, tr.Downlink, c.QuotaBytes, c.ExpireUnix())
}

func (s *Server) writeSingboxProfile(w http.ResponseWriter, c store.Client) {
	keyPin := ""
	if !s.Preview {
		keyPin = singbox.CertPublicKeyPin(s.DataRoot)
		if keyPin == "" {
			http.Error(w, "服务器证书暂时无法读取，请稍后刷新订阅。", http.StatusServiceUnavailable)
			return
		}
	}
	allSettings := s.Store.AllSettings()
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Subscription-Userinfo", s.userinfoHeader(c))
	w.Header().Set("Profile-Update-Interval", "12")
	w.Header().Set("Profile-Title", links.ProfileTitleHeader(c, allSettings))
	_ = json.NewEncoder(w).Encode(links.SingboxProfile(c, allSettings, keyPin))
}

func (s *Server) handleSub(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/sub/")
	parts := strings.Split(rest, "/")
	if len(parts) < 1 || len(parts) > 2 || parts[0] == "" {
		writeNotFound(w)
		return
	}
	token := parts[0]
	suffix := ""
	if len(parts) == 2 {
		suffix = parts[1]
	}
	client, _ := s.Store.GetClientBySubToken(token)
	if client == nil || !client.Enabled {
		writeNotFound(w)
		return
	}
	limit, bucket := 120, "sub"
	if suffix == "qr.png" {
		limit, bucket = 30, "qr"
	}
	if !s.RateLimiter.Allow(bucket, token, clientIP(r), limit, time.Minute) {
		http.Error(w, "请求太频繁，请稍后再试。", http.StatusTooManyRequests)
		return
	}
	if r.Method == http.MethodHead && suffix == "" {
		w.WriteHeader(http.StatusOK)
		return
	}
	switch suffix {
	case "singbox.json":
		s.writeSingboxProfile(w, *client)
		return
	case "qr.png":
		p := r.URL.Query().Get("p")
		var payload string
		su := s.subURL(r, *client)
		switch p {
		case "":
			payload = su
		case "singbox":
			payload = strings.TrimRight(su, "/") + "/singbox.json"
		case "clash":
			payload = strings.TrimRight(su, "/") + "?target=clash"
		case "vless-reality", "hysteria2":
			settings := s.Store.AllSettings()
			pin := ""
			if !s.Preview {
				pin = singbox.CertPin(s.DataRoot)
				if p == "hysteria2" && pin == "" {
					http.Error(w, "证书指纹暂不可用，无法生成弱网连接二维码。", http.StatusServiceUnavailable)
					return
				}
			}
			u, err := links.ShareLink(p, *client, settings, pin)
			if err != nil {
				writeNotFound(w)
				return
			}
			payload = u
		default:
			writeNotFound(w)
			return
		}
		png, err := s.qrPNG(payload)
		if err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(png)
		return
	case "":
		if r.URL.Query().Get("page") != "" || (r.URL.Query().Get("raw") == "" && strings.Contains(r.Header.Get("Accept"), "text/html")) {
			http.Redirect(w, r, s.guideURL(r, *client), http.StatusSeeOther)
			return
		}
		ua := r.Header.Get("User-Agent")
		target := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("target")))
		wantJSON := target == "singbox" || (target != "clash" && target != "base64" && target != "link" && links.WantsSingboxJSON(ua))
		wantClash := target == "clash" || (target != "singbox" && target != "base64" && target != "link" && links.WantsClashYAML(ua))
		if wantJSON {
			s.writeSingboxProfile(w, *client)
			return
		}
		allSettings := s.Store.AllSettings()
		w.Header().Set("Subscription-Userinfo", s.userinfoHeader(*client))
		w.Header().Set("Profile-Update-Interval", "12")
		w.Header().Set("Profile-Title", links.ProfileTitleHeader(*client, allSettings))
		w.Header().Set("Profile-Web-Page-Url", s.guideURL(r, *client))
		if wantClash {
			yamlBody, err := links.ClashSubscription(*client, allSettings)
			if err != nil {
				http.Error(w, "# "+err.Error(), http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Content-Type", "text/yaml; charset=utf-8")
			_, _ = w.Write([]byte(yamlBody))
			return
		}
		pin := ""
		if !s.Preview {
			pin = singbox.CertPin(s.DataRoot)
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte(links.SubscriptionBody(*client, s.Store.AllSettings(), pin)))
	default:
		writeNotFound(w)
	}
}
