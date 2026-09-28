package tunnel

import (
	"bufio"
	"context"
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

type activeTunnel struct {
	clientConn net.Conn
	devConn    io.ReadWriteCloser
	cancel     context.CancelFunc
}

type TunnelServer struct {
	deviceService *device.DeviceService

	mu          sync.Mutex
	activeConns map[string]*activeTunnel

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

	return ts
}

func (ts *TunnelServer) Start(host string, port uint16) error {
	if !ts.running.CompareAndSwap(false, true) {
		return fmt.Errorf("tunnel server is already running")
	}

	listener, err := net.Listen("tcp", fmt.Sprintf("%s:%d", host, port))
	if err != nil {
		ts.running.Store(false)
		return fmt.Errorf("failed to start tunnel server: %w", err)
	}

	ts.listener = listener
	slog.Info("Tunnel server started", "address", listener.Addr().String())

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

	_ = conn.SetReadDeadline(time.Now().Add(tokenHandshakeTimeout))

	reader := bufio.NewReader(conn)
	tokenStr, err := reader.ReadString('\n')
	if err != nil {
		slog.Warn("Failed to read token handshake from client", "remote", conn.RemoteAddr(), "error", err)
		return
	}

	token := strings.TrimSpace(tokenStr)
	if token == "" {
		slog.Warn("Received empty token from client", "remote", conn.RemoteAddr())
		return
	}

	serial, exists := ts.deviceService.GetActiveDeviceByToken(token)
	if !exists {
		slog.Warn("Unauthorized client: invalid or expired token", "token", token, "remote", conn.RemoteAddr())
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

	slog.Info("Tunnel established", "serial", serial, "client", conn.RemoteAddr())

	ts.bridge(tunnelCtx, conn, devConn)

	slog.Info("Tunnel closed", "serial", serial)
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
