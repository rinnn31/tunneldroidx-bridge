package tunnel

import (
	"bufio"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"tunnel-droid-x-worker/internal/device"
)

const (
	tokenHandshakeTimeout = 5 * time.Second
)

type TunnelEventCallback func(serial string, clientAddr string)

type tunnelCallbackEntry struct {
	id uint64
	fn TunnelEventCallback
}

type activeTunnel struct {
	clientConn net.Conn
	devConn    io.ReadWriteCloser
	cancel     context.CancelFunc
}

type TunnelServer struct {
	deviceService *device.DeviceService

	mu          sync.Mutex
	activeConns map[string]*activeTunnel

	cbSeq                 atomic.Uint64
	cbMu                  sync.RWMutex
	tunnelOpenedCallbacks []tunnelCallbackEntry
	tunnelClosedCallbacks []tunnelCallbackEntry

	listener net.Listener

	running atomic.Bool
	wg      sync.WaitGroup
	ctx     context.Context
	cancel  context.CancelFunc
}

func NewTunnelServer(deviceService *device.DeviceService) *TunnelServer {
	ctx, cancel := context.WithCancel(context.Background())

	ts := &TunnelServer{
		deviceService: deviceService,
		activeConns:   make(map[string]*activeTunnel),
		ctx:           ctx,
		cancel:        cancel,
	}

	deviceService.RegisterSessionTokenExpiredCallback(func(serial string) {
		slog.Warn("Session token expired, terminating tunnel", "serial", serial)
		ts.closeTunnel(serial)
	})

	deviceService.RegisterSessionTokenRevokedCallback(func(serial string) {
		slog.Warn("Session token revoked, terminating tunnel", "serial", serial)
		ts.closeTunnel(serial)
	})

	return ts
}

func (ts *TunnelServer) RegisterTunnelOpenedCallback(callback TunnelEventCallback) func() {
	id := ts.cbSeq.Add(1)
	ts.cbMu.Lock()
	ts.tunnelOpenedCallbacks = append(ts.tunnelOpenedCallbacks, tunnelCallbackEntry{id: id, fn: callback})
	ts.cbMu.Unlock()

	return func() {
		ts.cbMu.Lock()
		defer ts.cbMu.Unlock()
		for i, entry := range ts.tunnelOpenedCallbacks {
			if entry.id == id {
				ts.tunnelOpenedCallbacks = append(ts.tunnelOpenedCallbacks[:i], ts.tunnelOpenedCallbacks[i+1:]...)
				break
			}
		}
	}
}

func (ts *TunnelServer) RegisterTunnelClosedCallback(callback TunnelEventCallback) func() {
	id := ts.cbSeq.Add(1)
	ts.cbMu.Lock()
	ts.tunnelClosedCallbacks = append(ts.tunnelClosedCallbacks, tunnelCallbackEntry{id: id, fn: callback})
	ts.cbMu.Unlock()

	return func() {
		ts.cbMu.Lock()
		defer ts.cbMu.Unlock()
		for i, entry := range ts.tunnelClosedCallbacks {
			if entry.id == id {
				ts.tunnelClosedCallbacks = append(ts.tunnelClosedCallbacks[:i], ts.tunnelClosedCallbacks[i+1:]...)
				break
			}
		}
	}
}

func (ts *TunnelServer) notifyTunnelOpened(serial string, clientAddr string) {
	ts.cbMu.RLock()
	callbacks := make([]TunnelEventCallback, len(ts.tunnelOpenedCallbacks))
	for i, c := range ts.tunnelOpenedCallbacks {
		callbacks[i] = c.fn
	}
	ts.cbMu.RUnlock()

	for _, cb := range callbacks {
		cb(serial, clientAddr)
	}
}

func (ts *TunnelServer) notifyTunnelClosed(serial string, clientAddr string) {
	ts.cbMu.RLock()
	callbacks := make([]TunnelEventCallback, len(ts.tunnelClosedCallbacks))
	for i, c := range ts.tunnelClosedCallbacks {
		callbacks[i] = c.fn
	}
	ts.cbMu.RUnlock()

	for _, cb := range callbacks {
		cb(serial, clientAddr)
	}
}

func (ts *TunnelServer) Start(host string, port uint16, tlsConfig *tls.Config) error {
	if !ts.running.CompareAndSwap(false, true) {
		return fmt.Errorf("tunnel server is already running")
	}

	listener, err := net.Listen("tcp", net.JoinHostPort(host, fmt.Sprint(port)))
	if err != nil {
		ts.running.Store(false)
		return fmt.Errorf("failed to start tunnel server: %w", err)
	}

	if tlsConfig != nil {
		listener = tls.NewListener(listener, tlsConfig)
	}
	// Stop cancels the previous context; each new listener needs a fresh one.
	ts.ctx, ts.cancel = context.WithCancel(context.Background())
	ts.listener = listener
	slog.Info("Tunnel server started", "address", listener.Addr().String(), "tls", tlsConfig != nil)

	ts.wg.Add(1)
	go func() {
		defer ts.wg.Done()
		for {
			conn, err := listener.Accept()
			if err != nil {
				select {
				case <-ts.ctx.Done():
					return
				default:
					slog.Error("Failed to accept connection", "error", err)
					continue
				}
			}

			ts.wg.Add(1)
			go ts.handleConnection(conn)
		}
	}()

	return nil
}

func (ts *TunnelServer) Stop() error {
	if !ts.running.CompareAndSwap(true, false) {
		return nil
	}

	if ts.cancel != nil {
		ts.cancel()
	}

	var err error
	if ts.listener != nil {
		err = ts.listener.Close()
	}

	ts.mu.Lock()
	for serial, tunnel := range ts.activeConns {
		tunnel.cancel()
		_ = tunnel.clientConn.Close()
		_ = tunnel.devConn.Close()
		delete(ts.activeConns, serial)
		_ = ts.deviceService.ReleaseDeviceConnection(serial)
	}
	ts.mu.Unlock()

	ts.wg.Wait()
	slog.Info("Tunnel server stopped successfully")
	return err
}

func (ts *TunnelServer) handleConnection(conn net.Conn) {
	defer ts.wg.Done()
	defer conn.Close()

	clientAddr := conn.RemoteAddr().String()
	if tlsConn, ok := conn.(*tls.Conn); ok {
		ctx, cancel := context.WithTimeout(ts.ctx, tokenHandshakeTimeout)
		err := tlsConn.HandshakeContext(ctx)
		cancel()
		if err != nil {
			slog.Warn("TLS handshake failed", "remote", clientAddr, "error", err)
			return
		}
	}
	_ = conn.SetReadDeadline(time.Now().Add(tokenHandshakeTimeout))

	reader := bufio.NewReader(conn)
	tokenStr, err := reader.ReadString('\n')
	if err != nil {
		slog.Warn("Failed to read token handshake from client", "remote", clientAddr, "error", err)
		return
	}

	token := strings.TrimSpace(tokenStr)
	if token == "" {
		slog.Warn("Received empty token from client", "remote", clientAddr)
		return
	}

	serial, exists := ts.deviceService.GetActiveDeviceByToken(token)
	if !exists {
		slog.Warn("Unauthorized client: invalid or expired token", "remote", clientAddr)
		_, _ = conn.Write([]byte("ERROR: unauthorized\n"))
		return
	}

	devConn, err := ts.deviceService.RequestDeviceConnection(serial)
	if err != nil {
		slog.Warn("Cannot acquire device connection", "serial", serial, "error", err)
		_, _ = fmt.Fprintf(conn, "ERROR: %v\n", err)
		return
	}
	defer func() {
		_ = ts.deviceService.ReleaseDeviceConnection(serial)
	}()

	_ = conn.SetReadDeadline(time.Time{})
	if _, err := conn.Write([]byte("OK\n")); err != nil {
		slog.Error("Failed to send OK ACK to client", "serial", serial, "error", err)
		_ = devConn.Close()
		return
	}

	tunnelCtx, tunnelCancel := context.WithCancel(ts.ctx)
	defer tunnelCancel()

	tunnel := &activeTunnel{
		clientConn: conn,
		devConn:    devConn,
		cancel:     tunnelCancel,
	}

	ts.mu.Lock()
	if oldTunnel, ok := ts.activeConns[serial]; ok {
		oldTunnel.cancel()
		_ = oldTunnel.clientConn.Close()
		_ = oldTunnel.devConn.Close()
	}
	ts.activeConns[serial] = tunnel
	ts.mu.Unlock()

	defer func() {
		ts.mu.Lock()
		if cur, ok := ts.activeConns[serial]; ok && cur == tunnel {
			delete(ts.activeConns, serial)
		}
		ts.mu.Unlock()
	}()

	slog.Info("Tunnel established", "serial", serial, "client", clientAddr)
	go ts.notifyTunnelOpened(serial, clientAddr)

	ts.bridge(tunnelCtx, conn, devConn)

	slog.Info("Tunnel closed", "serial", serial, "client", clientAddr)
	go ts.notifyTunnelClosed(serial, clientAddr)
}

func (ts *TunnelServer) bridge(ctx context.Context, client net.Conn, dev io.ReadWriteCloser) {
	var once sync.Once
	closeBoth := func() {
		_ = client.Close()
		_ = dev.Close()
	}

	go func() {
		<-ctx.Done()
		once.Do(closeBoth)
	}()

	var pipeWg sync.WaitGroup
	pipeWg.Add(2)

	go func() {
		defer pipeWg.Done()
		defer once.Do(closeBoth)
		_, _ = io.Copy(dev, client)
	}()

	go func() {
		defer pipeWg.Done()
		defer once.Do(closeBoth)
		_, _ = io.Copy(client, dev)
	}()

	pipeWg.Wait()
}

func (ts *TunnelServer) closeTunnel(serial string) {
	ts.mu.Lock()
	defer ts.mu.Unlock()

	if tunnel, exists := ts.activeConns[serial]; exists {
		tunnel.cancel()
		_ = tunnel.clientConn.Close()
		_ = tunnel.devConn.Close()
		delete(ts.activeConns, serial)
	}
}
