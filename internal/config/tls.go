package config

import (
	"crypto/tls"
	"fmt"
	"strings"
)

// TunnelTLSConfig loads the server key pair only when TLS is enabled.
// Paths are relative to the process working directory, like config.json.
// Only paths, never private key contents, are persisted in the configuration.
func (c *Config) TunnelTLSConfig() (*tls.Config, error) {
	if !c.TunnelTLS {
		return nil, nil
	}
	if strings.TrimSpace(c.TunnelCertFile) == "" || strings.TrimSpace(c.TunnelKeyFile) == "" {
		return nil, fmt.Errorf("tunnel TLS requires both a certificate file and a private key file")
	}
	cert, err := tls.LoadX509KeyPair(c.TunnelCertFile, c.TunnelKeyFile)
	if err != nil {
		return nil, fmt.Errorf("failed to load tunnel TLS certificate/private key: %w", err)
	}
	return &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{cert},
	}, nil
}
