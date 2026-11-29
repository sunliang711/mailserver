package healthcheck

import (
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/sunliang711/mailserver/internal/config"
)

func TestRun(t *testing.T) {
	cases := []struct {
		name   string
		status int
		tls    bool
		wantOK bool
	}{
		{name: "http", status: http.StatusOK, wantOK: true},
		{name: "unhealthy", status: http.StatusServiceUnavailable},
		{name: "redirect", status: http.StatusFound},
		{name: "self-signed TLS with DNS identity", status: http.StatusOK, tls: true, wantOK: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/healthz" {
					t.Errorf("unexpected probe path: %s", r.URL.Path)
				}
				w.Header().Set("Location", "/login")
				w.WriteHeader(tc.status)
			}))
			if tc.tls {
				server.StartTLS()
			} else {
				server.Start()
			}
			defer server.Close()
			cfg := &config.Config{Server: config.ServerConfig{Port: server.Listener.Addr().(*net.TCPAddr).Port}}
			if tc.tls {
				certPath := filepath.Join(t.TempDir(), "server.pem")
				certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
				if err := os.WriteFile(certPath, certPEM, 0o600); err != nil {
					t.Fatal(err)
				}
				cfg.TLS = config.TLSConfig{Enable: true, Cert: certPath}
			}
			// 本机探针不应受 HTTP_PROXY 或 HTTPS_PROXY 干扰。
			t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
			t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
			if err := Run(cfg); (err == nil) != tc.wantOK {
				t.Fatalf("Run error = %v, want success = %v", err, tc.wantOK)
			}
		})
	}
}

func TestRunConnectionRefused(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	if err := Run(&config.Config{Server: config.ServerConfig{Port: port}}); err == nil {
		t.Fatal("expected an error when no server is listening")
	}
}

func TestRunRejectsExpiredCertificate(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	cert := *server.Certificate()
	cert.NotBefore = time.Now().Add(-2 * time.Hour)
	cert.NotAfter = time.Now().Add(-time.Hour)
	der, err := x509.CreateCertificate(rand.Reader, &cert, &cert, cert.PublicKey, server.TLS.Certificates[0].PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	server.TLS.Certificates[0].Certificate[0] = der
	certPath := filepath.Join(t.TempDir(), "expired.pem")
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{
		Server: config.ServerConfig{Port: server.Listener.Addr().(*net.TCPAddr).Port},
		TLS:    config.TLSConfig{Enable: true, Cert: certPath},
	}
	if err := Run(cfg); err == nil {
		t.Fatal("expected TLS verification to reject an expired certificate")
	}
}

func TestLocalTLSConfigRejectsInvalidCertificate(t *testing.T) {
	certPath := filepath.Join(t.TempDir(), "server.pem")
	if _, err := localTLSConfig(certPath); err == nil {
		t.Fatal("expected missing certificate error")
	}
	for _, content := range []string{"not a certificate", string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("invalid DER")}))} {
		if err := os.WriteFile(certPath, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := localTLSConfig(certPath); err == nil {
			t.Fatal("expected invalid certificate error")
		}
	}
}

func TestProcessArgs(t *testing.T) {
	for _, sameExecutable := range []bool{true, false} {
		t.Run(strconv.FormatBool(sameExecutable), func(t *testing.T) {
			procDir := t.TempDir()
			for _, name := range []string{"self", "1"} {
				if err := os.Mkdir(filepath.Join(procDir, name), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			self := filepath.Join(procDir, "self", "exe")
			server := filepath.Join(procDir, "1", "exe")
			if err := os.WriteFile(self, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if sameExecutable {
				if err := os.Link(self, server); err != nil {
					t.Fatal(err)
				}
			} else if err := os.WriteFile(server, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			cmdline := "/usr/local/bin/mailserver\x00--config\x00/path with spaces/config.yaml\x00--port\x008100\x00"
			if err := os.WriteFile(filepath.Join(procDir, "1", "cmdline"), []byte(cmdline), 0o600); err != nil {
				t.Fatal(err)
			}
			args, err := processArgs(procDir)
			if err != nil {
				t.Fatal(err)
			}
			var want []string
			if sameExecutable {
				want = []string{"--config", "/path with spaces/config.yaml", "--port", "8100"}
			}
			if !reflect.DeepEqual(args, want) {
				t.Fatalf("process arguments = %q, want %q", args, want)
			}
		})
	}
	if args, err := processArgs(t.TempDir()); err != nil || len(args) != 0 {
		t.Fatalf("expected fallback outside Linux: arguments = %q, error = %v", args, err)
	}
}
