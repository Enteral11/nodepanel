package web

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Enteral11/nodepanel/internal/brand"
	"github.com/Enteral11/nodepanel/internal/sysops"
)

const (
	NoticeMaxAge    = 600
	GuideSessionAge = 3600
	LoginWindowSec  = 600
	LoginMaxIP      = 10
	LoginMaxGlobal  = 200
)

type SessionData struct {
	Username string `json:"username"`
	CSRF     string `json:"csrf"`
	IAT      int64  `json:"iat"`
	Epoch    int    `json:"ep"`
}

type GuideSession struct {
	Token string `json:"token"`
	IAT   int64  `json:"iat"`
}

type NoticePayload struct {
	Text string `json:"t"`
	IAT  int64  `json:"iat"`
}

// Signer provides HMAC-SHA256 authenticated JSON tokens for sessions, guides, and notices.
type Signer struct {
	secret []byte
}

func LoadOrCreateSigner(dataRoot string) (*Signer, error) {
	secretPath := filepath.Join(dataRoot, "web", "session.secret")
	if raw, err := os.ReadFile(secretPath); err == nil {
		s := strings.TrimSpace(string(raw))
		if s != "" {
			return &Signer{secret: []byte(s)}, nil
		}
	}
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	hexSecret := hex.EncodeToString(b)
	if err := sysops.WritePrivateFile(secretPath, []byte(hexSecret), 0o600); err != nil {
		return nil, err
	}
	return &Signer{secret: []byte(hexSecret)}, nil
}

func (s *Signer) mac(salt string, payload []byte) []byte {
	m := hmac.New(sha256.New, s.secret)
	m.Write([]byte(salt))
	m.Write([]byte{0})
	m.Write(payload)
	return m.Sum(nil)
}

func (s *Signer) Sign(salt string, v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	enc := base64.RawURLEncoding.EncodeToString(raw)
	sig := base64.RawURLEncoding.EncodeToString(s.mac(salt, []byte(enc)))
	return enc + "." + sig, nil
}

func (s *Signer) Verify(salt, token string, dst any) error {
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return errors.New("bad signature")
	}
	want := s.mac(salt, []byte(parts[0]))
	got, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || !hmac.Equal(got, want) {
		return errors.New("bad signature")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, dst)
}

// GuideCode computes the deterministic 13-char Base32 access code (identical to v1.x).
func (s *Signer) GuideCode(guideToken string) string {
	m := hmac.New(sha256.New, s.secret)
	m.Write([]byte("guide:" + guideToken))
	sum := m.Sum(nil)
	return strings.TrimRight(base32.StdEncoding.EncodeToString(sum[:8]), "=")
}

func randomCSRF() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func sessionCookieName() string { return brand.CLIName() + "_session" }
func guideCookieName() string   { return brand.CLIName() + "_guide" }

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// RateLimiter tracks sliding-window request timestamps per key.
type RateLimiter struct {
	mu      sync.Mutex
	buckets map[string][]time.Time
}

func NewRateLimiter() *RateLimiter {
	return &RateLimiter{buckets: map[string][]time.Time{}}
}

func (rl *RateLimiter) Allow(bucket, token, ip string, limit int, window time.Duration) bool {
	now := time.Now()
	cutoff := now.Add(-window)
	rl.mu.Lock()
	defer rl.mu.Unlock()
	for k, ts := range rl.buckets {
		i := 0
		for i < len(ts) && ts[i].Before(cutoff) {
			i++
		}
		if i == len(ts) {
			delete(rl.buckets, k)
		} else if i > 0 {
			rl.buckets[k] = ts[i:]
		}
	}
	k1 := bucket + "|" + token + "|" + ip
	k2 := bucket + "|*|" + ip
	if len(rl.buckets[k1]) >= limit || len(rl.buckets[k2]) >= limit*2 {
		return false
	}
	rl.buckets[k1] = append(rl.buckets[k1], now)
	rl.buckets[k2] = append(rl.buckets[k2], now)
	return true
}
