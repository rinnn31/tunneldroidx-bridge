package tunnel

import (
	"bufio"
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/http/httptest"
	"testing"
	"time"

	"tunnel-droid-x-worker/internal/device"
)

func TestTunnelTransportsAndRestart(t *testing.T) {
	certServer := httptest.NewTLSServer(nil)
	defer certServer.Close()
	roots := x509.NewCertPool()
	roots.AddCert(certServer.Certificate())
	serverTLS := &tls.Config{MinVersion: tls.VersionTLS12, Certificates: certServer.TLS.Certificates}
	clientTLS := &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots, ServerName: "example.com"}

	ds := device.NewDeviceService()
	defer ds.Close()
	ts := NewTunnelServer(ds)
	defer ts.Stop()
	// Reuse the same server to verify that Stop/Start resets cancellation.
	for _, useTLS := range []bool{false, true, false, true} {
		var cfg *tls.Config
		if useTLS {
			cfg = serverTLS
		}
		if err := ts.Start("127.0.0.1", 0, cfg); err != nil {
			t.Fatal(err)
		}
		if err := ts.ctx.Err(); err != nil {
			t.Fatalf("new server context is canceled: %v", err)
		}
		addr := ts.listener.Addr().String()
		var conn net.Conn
		var err error
		if useTLS {
			conn, err = tls.DialWithDialer(&net.Dialer{Timeout: 2 * time.Second}, "tcp", addr, clientTLS)
		} else {
			conn, err = net.DialTimeout("tcp", addr, 2*time.Second)
		}
		if err != nil {
			t.Fatalf("connect (TLS=%v): %v", useTLS, err)
		}
		_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
		if _, err := conn.Write([]byte("invalid-token\n")); err != nil {
			conn.Close()
			t.Fatal(err)
		}
		line, err := bufio.NewReader(conn).ReadString('\n')
		conn.Close()
		if err != nil || line != "ERROR: unauthorized\n" {
			t.Fatalf("token handshake (TLS=%v): %q, %v", useTLS, line, err)
		}
		if useTLS {
			plain, err := net.DialTimeout("tcp", addr, 2*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			_ = plain.SetDeadline(time.Now().Add(2 * time.Second))
			_, _ = plain.Write([]byte("invalid-token\n"))
			line, err := bufio.NewReader(plain).ReadString('\n')
			plain.Close()
			if err == nil || line == "ERROR: unauthorized\n" {
				t.Fatal("TLS listener accepted a plaintext token handshake")
			}
		}
		if err := ts.Stop(); err != nil {
			t.Fatal(err)
		}
	}
}
