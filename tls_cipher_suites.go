package emaildriver

import (
	"crypto/tls"
	"slices"
	"sync"
)

var (
	tlsCipherSuitesMu sync.RWMutex
	tlsCipherSuites   []uint16
)

// SetTLSCipherSuites sets the TLS 1.0-1.2 cipher suites, as crypto/tls IDs, that
// the SMTP backend offers to the mail server, on SSL and STARTTLS connections. An
// empty list keeps Go's default list.
func SetTLSCipherSuites(suites []uint16) {
	tlsCipherSuitesMu.Lock()
	defer tlsCipherSuitesMu.Unlock()

	tlsCipherSuites = slices.Clone(suites)
}

// smtpTLSConfig returns the TLS config for the SMTP dialer, or nil to let gomail
// use its default, &tls.Config{ServerName: host}.
func smtpTLSConfig(host string, insecureSkipVerify bool) *tls.Config {
	var cfg *tls.Config
	if insecureSkipVerify {
		cfg = &tls.Config{InsecureSkipVerify: true}
	}

	tlsCipherSuitesMu.RLock()
	defer tlsCipherSuitesMu.RUnlock()

	if len(tlsCipherSuites) == 0 {
		return cfg
	}

	if cfg == nil {
		cfg = &tls.Config{ServerName: host}
	}

	cfg.CipherSuites = slices.Clone(tlsCipherSuites)

	return cfg
}
