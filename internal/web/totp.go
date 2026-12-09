package web

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"
)

const totpPeriod = 30

// GenerateTOTPSecret creates a 160-bit RFC 4226/6238 base32 secret (no padding).
func GenerateTOTPSecret() string {
	b := make([]byte, 20)
	_, _ = rand.Read(b)
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b)
}

// OTPAuthURL builds the standard otpauth://totp URI scanned by Apple Passwords / Authenticator apps.
func OTPAuthURL(issuer, account, secret string) string {
	label := url.PathEscape(issuer + ":" + account)
	q := url.Values{
		"secret":    {secret},
		"issuer":    {issuer},
		"algorithm": {"SHA1"},
		"digits":    {"6"},
		"period":    {"30"},
	}
	return fmt.Sprintf("otpauth://totp/%s?%s", label, q.Encode())
}

func totpCodeAt(secretBytes []byte, counter uint64) string {
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], counter)
	mac := hmac.New(sha1.New, secretBytes)
	mac.Write(buf[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	binCode := (uint32(sum[offset]&0x7f) << 24) |
		(uint32(sum[offset+1]) << 16) |
		(uint32(sum[offset+2]) << 8) |
		uint32(sum[offset+3])
	return fmt.Sprintf("%06d", binCode%1_000_000)
}

// VerifyTOTP checks a 6-digit TOTP code allowing ±1 time step (±30s) clock drift.
func VerifyTOTP(secret, code string, now time.Time) bool {
	clean := strings.ReplaceAll(strings.TrimSpace(code), " ", "")
	if len(clean) != 6 {
		return false
	}
	sec := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(secret), " ", ""))
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(sec)
	if err != nil || len(key) < 10 {
		return false
	}
	step := uint64(now.Unix() / totpPeriod)
	for _, delta := range []int64{-1, 0, 1} {
		c := uint64(int64(step) + delta)
		expected := totpCodeAt(key, c)
		if subtle.ConstantTimeCompare([]byte(clean), []byte(expected)) == 1 {
			return true
		}
	}
	return false
}

// GenerateRecoveryCodes produces n human-readable one-time recovery codes (XXXX-XXXX)
// along with their SHA-256 hex digests for safe storage in SQLite.
func GenerateRecoveryCodes(n int) (plain []string, hashes []string) {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	plain = make([]string, 0, n)
	hashes = make([]string, 0, n)
	buf := make([]byte, 8)
	for i := 0; i < n; i++ {
		_, _ = rand.Read(buf)
		var sb strings.Builder
		for j := 0; j < 8; j++ {
			if j == 4 {
				sb.WriteByte('-')
			}
			sb.WriteByte(alphabet[int(buf[j])%len(alphabet)])
		}
		code := sb.String()
		plain = append(plain, code)
		hashes = append(hashes, hashRecoveryCode(code))
	}
	return plain, hashes
}

func hashRecoveryCode(code string) string {
	norm := strings.ToUpper(strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(code), "-", ""), " ", ""))
	sum := sha256.Sum256([]byte("nodepanel-recovery:" + norm))
	return hex.EncodeToString(sum[:])
}

// ConsumeRecoveryCode checks code against stored JSON hashes, removing the matched one.
func ConsumeRecoveryCode(storedJSON, code string) (matched bool, updatedJSON string) {
	if strings.TrimSpace(storedJSON) == "" {
		return false, storedJSON
	}
	var hashes []string
	if err := json.Unmarshal([]byte(storedJSON), &hashes); err != nil {
		return false, storedJSON
	}
	want := hashRecoveryCode(code)
	remaining := make([]string, 0, len(hashes))
	for _, h := range hashes {
		if !matched && subtle.ConstantTimeCompare([]byte(h), []byte(want)) == 1 {
			matched = true
			continue
		}
		remaining = append(remaining, h)
	}
	if !matched {
		return false, storedJSON
	}
	out, _ := json.Marshal(remaining)
	return true, string(out)
}
