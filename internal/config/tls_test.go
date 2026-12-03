package config

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestTunnelTLSConfig(t *testing.T) {
	srv := httptest.NewTLSServer(nil)
	defer srv.Close()
	cert := srv.TLS.Certificates[0]
	keyDER, err := x509.MarshalPKCS8PrivateKey(cert.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	certPath, keyPath := filepath.Join(dir, "server.crt"), filepath.Join(dir, "server.key")
	for path, data := range map[string][]byte{
		certPath: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Certificate[0]}),
		keyPath:  pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}),
	} {
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name    string
		cfg     Config
		wantErr bool
	}{
		{"disabled", Config{}, false},
		{"disabled ignores stale paths", Config{TunnelCertFile: "missing", TunnelKeyFile: "missing"}, false},
		{"missing both paths", Config{TunnelTLS: true}, true},
		{"missing key", Config{TunnelTLS: true, TunnelCertFile: certPath}, true},
		{"missing cert", Config{TunnelTLS: true, TunnelKeyFile: keyPath}, true},
		{"whitespace path", Config{TunnelTLS: true, TunnelCertFile: " ", TunnelKeyFile: keyPath}, true},
		{"nonexistent files", Config{TunnelTLS: true, TunnelCertFile: "missing", TunnelKeyFile: "missing"}, true},
		{"invalid PEM", Config{TunnelTLS: true, TunnelCertFile: keyPath, TunnelKeyFile: certPath}, true},
		{"valid key pair", Config{TunnelTLS: true, TunnelCertFile: certPath, TunnelKeyFile: keyPath}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.cfg.TunnelTLSConfig()
			if (err != nil) != tc.wantErr {
				t.Fatalf("TunnelTLSConfig error = %v, wantErr = %v", err, tc.wantErr)
			}
			if tc.wantErr {
				return
			}
			if !tc.cfg.TunnelTLS {
				if got != nil {
					t.Fatal("disabled TLS must return nil")
				}
				return
			}
			if got.MinVersion != tls.VersionTLS12 || len(got.Certificates) != 1 {
				t.Fatal("expected TLS 1.2 minimum and one certificate")
			}
		})
	}
}

func TestTLSConfigJSONCompatibility(t *testing.T) {
	var cfg Config
	if err := json.Unmarshal([]byte(`{"relayHost":"127.0.0.1","relayPort":7000}`), &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.TunnelTLS || cfg.TunnelCertFile != "" || cfg.TunnelKeyFile != "" {
		t.Fatal("legacy configuration must default to plain TCP")
	}
	cfg.TunnelTLS, cfg.TunnelCertFile, cfg.TunnelKeyFile = true, "server.crt", "server.key"
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var restored Config
	if err := json.Unmarshal(data, &restored); err != nil {
		t.Fatal(err)
	}
	if restored != cfg {
		t.Fatal("TLS configuration did not survive JSON round trip")
	}
}
