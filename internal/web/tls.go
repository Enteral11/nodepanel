package web

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"math"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// CertReloader provides zero-downtime HTTPS certificate hot-reloading for Go's http.Server.
type CertReloader struct {
	certPath string
	keyPath  string

	mu        sync.RWMutex
	cert      *tls.Certificate
	certMtime time.Time
	keyMtime  time.Time
	lastCheck time.Time
}

// NewReloadingTLSConfig loads certPath/keyPath immediately and returns a tls.Config
// that automatically hot-reloads renewed certificates without restarting nodepanel-web.
func NewReloadingTLSConfig(certPath, keyPath string) (*tls.Config, error) {
	r := &CertReloader{certPath: certPath, keyPath: keyPath}
	if err := r.reload(); err != nil {
		return nil, err
	}
	return &tls.Config{
		MinVersion:     tls.VersionTLS12,
		GetCertificate: r.GetCertificate,
	}, nil
}

func (r *CertReloader) reload() error {
	cStat, err := os.Stat(r.certPath)
	if err != nil {
		return err
	}
	kStat, err := os.Stat(r.keyPath)
	if err != nil {
		return err
	}
	pair, err := tls.LoadX509KeyPair(r.certPath, r.keyPath)
	if err != nil {
		return err
	}
	r.mu.Lock()
	r.cert = &pair
	r.certMtime = cStat.ModTime()
	r.keyMtime = kStat.ModTime()
	r.lastCheck = time.Now()
	r.mu.Unlock()
	return nil
}

func (r *CertReloader) GetCertificate(_ *tls.ClientHelloInfo) (*tls.Certificate, error) {
	r.mu.RLock()
	cur := r.cert
	needCheck := time.Since(r.lastCheck) >= 5*time.Second
	prevCM, prevKM := r.certMtime, r.keyMtime
	r.mu.RUnlock()

	if needCheck {
		cStat, errC := os.Stat(r.certPath)
		kStat, errK := os.Stat(r.keyPath)
		if errC == nil && errK == nil {
			if !cStat.ModTime().Equal(prevCM) || !kStat.ModTime().Equal(prevKM) {
				if err := r.reload(); err == nil {
					r.mu.RLock()
					cur = r.cert
					r.mu.RUnlock()
				}
			} else {
				r.mu.Lock()
				r.lastCheck = time.Now()
				r.mu.Unlock()
			}
		}
	}
	return cur, nil
}

// CertDaysRemaining parses the active panel TLS certificate and returns days left until expiry.
func CertDaysRemaining(dataRoot string) (days int, notAfter string, ok bool) {
	certPath := filepath.Join(dataRoot, "web", "panel-cert-current", "fullchain.pem")
	raw, err := os.ReadFile(certPath)
	if err != nil {
		return 0, "", false
	}
	block, _ := pem.Decode(raw)
	if block == nil {
		return 0, "", false
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return 0, "", false
	}
	rem := time.Until(cert.NotAfter)
	d := int(math.Floor(rem.Hours() / 24))
	return d, cert.NotAfter.Local().Format("2006-01-02"), true
}
