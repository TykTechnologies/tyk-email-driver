package emaildriver

import (
	"bufio"
	"context"
	"crypto/tls"
	"html/template"
	"net"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
)

// markerSuite is a cipher suite Go never offers by default.
const markerSuite = tls.TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA256

// startTLSServer is a minimal SMTP server that offers STARTTLS and records the
// cipher suites of the ClientHello that follows. Its certificate is not trusted by
// the client, so the handshake fails after the ClientHello.
func startTLSServer(t *testing.T) (addr string, hellos func() [][]uint16) {
	t.Helper()

	var (
		mu  sync.Mutex
		got [][]uint16
	)

	certSrv := httptest.NewTLSServer(nil)
	t.Cleanup(certSrv.Close)

	tlsConfig := &tls.Config{
		Certificates: certSrv.TLS.Certificates,
		GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			mu.Lock()
			got = append(got, slices.Clone(hello.CipherSuites))
			mu.Unlock()

			return nil, nil
		},
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	t.Cleanup(func() {
		if err := ln.Close(); err != nil {
			t.Logf("close listener: %v", err)
		}
	})

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}

			go serveSMTP(conn, tlsConfig)
		}
	}()

	return ln.Addr().String(), func() [][]uint16 {
		mu.Lock()
		defer mu.Unlock()

		return slices.Clone(got)
	}
}

func serveSMTP(conn net.Conn, tlsConfig *tls.Config) {
	defer func() {
		if err := conn.Close(); err != nil {
			return
		}
	}()

	r := bufio.NewReader(conn)
	write := func(s string) bool {
		_, err := conn.Write([]byte(s))
		return err == nil
	}

	if !write("220 test ESMTP\r\n") {
		return
	}

	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}

		switch cmd := strings.ToUpper(strings.TrimSpace(line)); {
		case strings.HasPrefix(cmd, "EHLO"):
			if !write("250-test\r\n250 STARTTLS\r\n") {
				return
			}
		case cmd == "STARTTLS":
			if !write("220 go ahead\r\n") {
				return
			}

			// The handshake fails on purpose; only the ClientHello matters, so its
			// error is not used.
			if err := tls.Server(conn, tlsConfig).HandshakeContext(context.Background()); err != nil {
				return
			}

			return
		default:
			if !write("502 not implemented\r\n") {
				return
			}
		}
	}
}

func TestSMTPSendTLSCipherSuites(t *testing.T) {
	PortalEmailTemplatesTXT = template.Must(template.New("t").Parse("text"))
	PortalEmailTemplatesHTML = template.Must(template.New("h").Parse("<p>html</p>"))

	tests := []struct {
		name               string
		suites             []uint16
		insecureSkipVerify string
		wantMarker         bool
	}{
		{name: "unset keeps Go's default list", wantMarker: false},
		{name: "set is offered", suites: []uint16{markerSuite}, wantMarker: true},
		{
			name: "set is offered with TLSInsecureSkipVerify", suites: []uint16{markerSuite},
			insecureSkipVerify: "true", wantMarker: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			SetTLSCipherSuites(tt.suites)
			t.Cleanup(func() { SetTLSCipherSuites(nil) })

			addr, hellos := startTLSServer(t)

			conf := map[string]string{"SMTPAddress": addr}
			if tt.insecureSkipVerify != "" {
				conf["TLSInsecureSkipVerify"] = tt.insecureSkipVerify
			}

			var backend SMTPEmailBackend
			if err := backend.Init(conf); err != nil {
				t.Fatalf("Init() error = %v", err)
			}

			meta := EmailMeta{FromEmail: "from@example.com", RecipientEmail: "to@example.com", Subject: "test"}
			if err := backend.Send(meta, nil, "t", "h", "", ""); err == nil {
				t.Fatal("Send() error = nil, want the TLS handshake to fail")
			}

			got := hellos()
			if len(got) == 0 {
				t.Fatal("the server received no ClientHello")
			}

			for _, suites := range got {
				if slices.Contains(suites, markerSuite) != tt.wantMarker {
					t.Fatalf("ClientHello offers %#04x: %v, want %v", markerSuite, !tt.wantMarker, tt.wantMarker)
				}
			}
		})
	}
}

func TestSMTPTLSConfig(t *testing.T) {
	t.Run("unset keeps gomail's default", func(t *testing.T) {
		SetTLSCipherSuites(nil)

		if cfg := smtpTLSConfig("mail.example", false); cfg != nil {
			t.Fatalf("smtpTLSConfig() = %+v, want nil", cfg)
		}
	})

	t.Run("unset with TLSInsecureSkipVerify is unchanged", func(t *testing.T) {
		SetTLSCipherSuites(nil)

		cfg := smtpTLSConfig("mail.example", true)
		if cfg == nil || !cfg.InsecureSkipVerify || cfg.CipherSuites != nil || cfg.ServerName != "" {
			t.Fatalf("smtpTLSConfig() = %+v, want only InsecureSkipVerify", cfg)
		}
	})

	t.Run("set keeps gomail's server name", func(t *testing.T) {
		SetTLSCipherSuites([]uint16{markerSuite})
		t.Cleanup(func() { SetTLSCipherSuites(nil) })

		cfg := smtpTLSConfig("mail.example", false)
		if cfg == nil || cfg.ServerName != "mail.example" || !slices.Equal(cfg.CipherSuites, []uint16{markerSuite}) {
			t.Fatalf("smtpTLSConfig() = %+v, want ServerName mail.example and the cipher suites", cfg)
		}
	})

	t.Run("the caller's list is copied", func(t *testing.T) {
		own := []uint16{markerSuite}
		SetTLSCipherSuites(own)
		t.Cleanup(func() { SetTLSCipherSuites(nil) })

		own[0] = tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256

		if cfg := smtpTLSConfig("mail.example", false); !slices.Equal(cfg.CipherSuites, []uint16{markerSuite}) {
			t.Fatalf("CipherSuites = %#04x, want %#04x", cfg.CipherSuites, []uint16{markerSuite})
		}
	})
}
