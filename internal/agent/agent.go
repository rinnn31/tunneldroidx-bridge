package agent

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"tunnel-droid-x-worker/internal/device"
	"tunnel-droid-x-worker/internal/protocol"
	"tunnel-droid-x-worker/internal/tunnel"
)

const (
	wsHandshakeTimeout = 10 * time.Second
	wsWriteTimeout     = 10 * time.Second
	wsReadTimeout      = 45 * time.Second
	workerVersion      = "1.0.0"
)

type AgentConfig struct {
	WorkerID      string
	WorkerName    string
	AdvertiseHost string
	RelayPort     uint16
	RelayTLS      bool
}

type Agent struct {
	deviceService *device.DeviceService
	tunnelServer  *tunnel.TunnelServer
	cfg           AgentConfig

	host string
	port uint16

	connMu  sync.RWMutex
	conn    *websocket.Conn
	writeMu sync.Mutex

	approvalStatus  atomic.Value
	isManualClosing atomic.Bool
	isRejected      atomic.Bool

	reconnectChan chan struct{}
	stopChan      chan struct{}
	stopOnce      sync.Once
	unsubs        []func()

	onStatusChangedCallback func(status string)
	onDisconnectedCallback  func(reason string)
}

func NewAgent(deviceService *device.DeviceService, tunnelServer *tunnel.TunnelServer, cfg AgentConfig) *Agent {
	a := &Agent{
		deviceService: deviceService,
		tunnelServer:  tunnelServer,
		cfg:           cfg,
		reconnectChan: make(chan struct{}, 1),
		stopChan:      make(chan struct{}),
	}
	a.approvalStatus.Store("")
	return a
}

func (a *Agent) OnStatusChanged(callback func(status string)) {
	a.onStatusChangedCallback = callback
}

func (a *Agent) OnDisconnected(callback func(reason string)) {
	a.onDisconnectedCallback = callback
}

func (a *Agent) Start(host string, port uint16) error {
	a.connMu.Lock()
	if a.conn != nil {
		a.connMu.Unlock()
		return nil
	}
	a.host = host
	a.port = port
	a.isManualClosing.Store(false)
	a.isRejected.Store(false)
	a.connMu.Unlock()

	a.registerEventCallbacks()
	go a.reconnectLoop()

	if err := a.connect(); err != nil {
		a.Stop()
		return fmt.Errorf("failed to connect to hub server: %w", err)
	}

	return nil
}

func (a *Agent) registerEventCallbacks() {
	unsubState := a.deviceService.RegisterDeviceStateChangedCallback(func(serial string, status device.Status) {
		a.sendEvent(protocol.TypeDeviceStateChanged, protocol.DeviceStateChangedPayload{
			Serial: serial,
			Status: string(status),
		})
	})

	unsubExpired := a.deviceService.RegisterSessionTokenExpiredCallback(func(serial string) {
		a.sendEvent(protocol.TypeTokenExpired, protocol.TokenExpiredPayload{
			Serial: serial,
		})
	})

	a.unsubs = append(a.unsubs, unsubState, unsubExpired)

	if a.tunnelServer != nil {
		unsubOpened := a.tunnelServer.RegisterTunnelOpenedCallback(func(serial string, clientAddr string) {
			a.sendEvent(protocol.TypeTunnelOpened, protocol.TunnelEventPayload{
				Serial:     serial,
				ClientAddr: clientAddr,
			})
		})

		unsubClosed := a.tunnelServer.RegisterTunnelClosedCallback(func(serial string, clientAddr string) {
			a.sendEvent(protocol.TypeTunnelClosed, protocol.TunnelEventPayload{
				Serial:     serial,
				ClientAddr: clientAddr,
			})
		})

		a.unsubs = append(a.unsubs, unsubOpened, unsubClosed)
	}
}

func (a *Agent) unregisterEventCallbacks() {
	for _, unsub := range a.unsubs {
		if unsub != nil {
			unsub()
		}
	}
	a.unsubs = nil
}

func (a *Agent) connect() error {
	if a.isManualClosing.Load() || a.isRejected.Load() {
		return fmt.Errorf("agent is stopped or rejected")
	}

	wsURL := url.URL{
		Scheme: "ws",
		Host:   net.JoinHostPort(a.host, strconv.Itoa(int(a.port))),
		Path:   "/ws",
	}

	dialer := websocket.Dialer{
		HandshakeTimeout: wsHandshakeTimeout,
	}

	conn, _, err := dialer.Dial(wsURL.String(), nil)
	if err != nil {
		return fmt.Errorf("dial %s: %w", wsURL.String(), err)
	}

	conn.SetPingHandler(func(appData string) error {
		_ = conn.SetReadDeadline(time.Now().Add(wsReadTimeout))
		a.writeMu.Lock()
		defer a.writeMu.Unlock()
		return conn.WriteControl(websocket.PongMessage, []byte(appData), time.Now().Add(wsWriteTimeout))
	})

	a.connMu.Lock()
	if a.conn != nil {
		_ = a.conn.Close()
	}
	a.conn = conn
	a.connMu.Unlock()

	if err := a.performHandshake(conn); err != nil {
		a.closeConn(conn)
		return err
	}

	go a.readLoop(conn)
	return nil
}

func (a *Agent) performHandshake(conn *websocket.Conn) error {
	name := a.cfg.WorkerName
	if name == "" {
		name = a.cfg.WorkerID
	}

	helloEnv, err := protocol.NewEnvelope(protocol.TypeHello, "", protocol.HelloPayload{
		WorkerID:      a.cfg.WorkerID,
		Name:          name,
		AdvertiseHost: a.cfg.AdvertiseHost,
		RelayPort:     a.cfg.RelayPort,
		RelayTLS:      a.cfg.RelayTLS,
		Version:       workerVersion,
		Timestamp:     time.Now().Unix(),
	})
	if err != nil {
		return fmt.Errorf("build hello envelope: %w", err)
	}

	if err := a.writeEnvelope(conn, helloEnv); err != nil {
		return fmt.Errorf("send hello: %w", err)
	}

	_ = conn.SetReadDeadline(time.Now().Add(wsHandshakeTimeout))
	var ackEnv protocol.Envelope
	if err := conn.ReadJSON(&ackEnv); err != nil {
		return fmt.Errorf("read hello_ack: %w", err)
	}

	if ackEnv.Type != protocol.TypeHelloAck {
		return fmt.Errorf("expected hello_ack, got %s", ackEnv.Type)
	}

	var ackPayload protocol.HelloAckPayload
	if err := json.Unmarshal(ackEnv.Payload, &ackPayload); err != nil {
		return fmt.Errorf("unmarshal hello_ack: %w", err)
	}

	a.applyApprovalStatus(ackPayload.Status, ackPayload.Message)

	if ackPayload.Status == protocol.WorkerStatusRejected {
		a.isRejected.Store(true)
		return fmt.Errorf("worker rejected by hub: %s", ackPayload.Message)
	}

	a.syncDevices(conn)
	return nil
}

func (a *Agent) applyApprovalStatus(status string, message string) {
	a.approvalStatus.Store(status)

	switch status {
	case protocol.WorkerStatusApproved:
		slog.Info("Worker approved and connected to Hub")
		if a.onStatusChangedCallback != nil {
			a.onStatusChangedCallback("connected")
		}
	case protocol.WorkerStatusPending:
		slog.Warn("Worker is pending manual approval on Hub")
		if a.onStatusChangedCallback != nil {
			a.onStatusChangedCallback("pending")
		}
	case protocol.WorkerStatusRejected:
		slog.Error("Worker was rejected by Hub", "reason", message)
		if a.onStatusChangedCallback != nil {
			a.onStatusChangedCallback("rejected")
		}
	}
}

func (a *Agent) readLoop(conn *websocket.Conn) {
	defer a.closeConn(conn)

	for {
		_ = conn.SetReadDeadline(time.Now().Add(wsReadTimeout))

		_, rawMsg, err := conn.ReadMessage()
		if err != nil {
			if a.isManualClosing.Load() || a.isRejected.Load() {
				return
			}

			slog.Warn("Disconnected from Hub Server", "error", err)
			if a.onDisconnectedCallback != nil {
				a.onDisconnectedCallback(err.Error())
			}
			a.triggerReconnect()
			return
		}

		var env protocol.Envelope
		if err := json.Unmarshal(rawMsg, &env); err != nil {
			slog.Warn("Failed to decode Hub message", "error", err)
			continue
		}

		a.handleEnvelope(conn, env)
	}
}

func (a *Agent) handleEnvelope(conn *websocket.Conn, env protocol.Envelope) {
	switch env.Type {
	case protocol.TypePing:
		pongEnv, err := protocol.NewEnvelope(protocol.TypePong, env.ID, nil)
		if err == nil {
			_ = a.writeEnvelope(conn, pongEnv)
		}

	case protocol.TypeHelloAck:
		var ackPayload protocol.HelloAckPayload
		if err := json.Unmarshal(env.Payload, &ackPayload); err != nil {
			slog.Error("Invalid hello_ack payload", "error", err)
			return
		}
		a.applyApprovalStatus(ackPayload.Status, ackPayload.Message)
		if ackPayload.Status == protocol.WorkerStatusRejected {
			a.isRejected.Store(true)
			a.closeConn(conn)
		} else if ackPayload.Status == protocol.WorkerStatusApproved {
			a.syncDevices(conn)
		}

	case protocol.TypeSyncTokens:
		var payload protocol.SyncTokensPayload
		if err := json.Unmarshal(env.Payload, &payload); err != nil {
			slog.Error("Invalid sync_tokens payload", "error", err)
			a.sendError(conn, env.ID, "invalid sync_tokens payload")
			return
		}

		tokenMap := make(map[string]device.DeviceSession, len(payload.Tokens))
		for _, item := range payload.Tokens {
			tokenMap[item.Serial] = device.DeviceSession{
				SessionToken: item.Token,
				TokenExpiry:  time.Unix(item.Expiry, 0),
			}
		}
		a.deviceService.SyncSessionTokens(tokenMap)
		slog.Info("Synchronized session tokens from Hub", "count", len(tokenMap))
		a.sendAck(conn, env.ID)

	case protocol.TypeCreateToken, protocol.TypeUpdateToken:
		var payload protocol.TokenPayload
		if err := json.Unmarshal(env.Payload, &payload); err != nil {
			slog.Error("Invalid token payload", "type", env.Type, "error", err)
			a.sendError(conn, env.ID, "invalid token payload")
			return
		}

		expiryTime := time.Unix(payload.Expiry, 0)
		if err := a.deviceService.SetSessionToken(payload.Serial, payload.Token, expiryTime); err != nil {
			slog.Error("Failed to set session token", "serial", payload.Serial, "error", err)
			a.sendError(conn, env.ID, err.Error())
			return
		}
		slog.Info("Session token updated", "type", env.Type, "serial", payload.Serial)
		a.sendAck(conn, env.ID)

	case protocol.TypeDeleteToken:
		var payload protocol.TokenPayload
		if err := json.Unmarshal(env.Payload, &payload); err != nil {
			slog.Error("Invalid delete_token payload", "error", err)
			a.sendError(conn, env.ID, "invalid delete_token payload")
			return
		}

		if err := a.deviceService.DeleteSessionToken(payload.Serial); err != nil {
			slog.Warn("Delete token failed", "serial", payload.Serial, "error", err)
			a.sendError(conn, env.ID, err.Error())
			return
		}
		slog.Info("Session token deleted", "serial", payload.Serial)
		a.sendAck(conn, env.ID)

	case protocol.TypeClosePhoneConnection:
		var payload protocol.ClosePhoneConnectionPayload
		if err := json.Unmarshal(env.Payload, &payload); err != nil {
			slog.Error("Invalid close_phone_connection payload", "error", err)
			a.sendError(conn, env.ID, "invalid close_phone_connection payload")
			return
		}

		if err := a.deviceService.ReleaseDeviceConnection(payload.Serial); err != nil {
			slog.Error("Failed to disconnect phone", "serial", payload.Serial, "error", err)
			a.sendError(conn, env.ID, err.Error())
			return
		}
		slog.Info("Phone connection closed by Hub command", "serial", payload.Serial)
		a.sendAck(conn, env.ID)

	default:
		slog.Warn("Unknown message type from Hub", "type", env.Type)
		if env.ID != "" {
			a.sendError(conn, env.ID, fmt.Sprintf("unknown message type: %s", env.Type))
		}
	}
}

func (a *Agent) syncDevices(conn *websocket.Conn) {
	snapshots := a.deviceService.GetManagedDevicesWithStatus()
	items := make([]protocol.DeviceSyncItem, 0, len(snapshots))

	for _, snap := range snapshots {
		items = append(items, protocol.DeviceSyncItem{
			SerialNumber:      snap.SerialNumber,
			AndroidVersion:    snap.AndroidVersion,
			DeviceModel:       snap.DeviceModel,
			DeviceName:        snap.DeviceName,
			ConnectionType:    string(snap.ConnectionType),
			ConnectionAddress: snap.ConnectionAddress,
			Status:            string(snap.Status),
		})
	}

	env, err := protocol.NewEnvelope(protocol.TypeSyncDevices, "", protocol.SyncDevicesPayload{
		Devices: items,
	})
	if err != nil {
		slog.Error("Failed to build sync_devices envelope", "error", err)
		return
	}

	if err := a.writeEnvelope(conn, env); err != nil {
		slog.Error("Failed to sync devices to Hub", "error", err)
	} else {
		slog.Info("Synced devices to Hub", "total", len(items))
	}
}

func (a *Agent) sendEvent(msgType string, payload any) {
	a.connMu.RLock()
	conn := a.conn
	a.connMu.RUnlock()

	if conn == nil || a.isManualClosing.Load() {
		return
	}

	env, err := protocol.NewEnvelope(msgType, "", payload)
	if err != nil {
		slog.Error("Failed to build event envelope", "type", msgType, "error", err)
		return
	}

	if err := a.writeEnvelope(conn, env); err != nil {
		slog.Warn("Failed to send event to Hub", "type", msgType, "error", err)
	}
}

func (a *Agent) sendAck(conn *websocket.Conn, replyTo string) {
	if replyTo == "" {
		return
	}
	env, err := protocol.NewEnvelope(protocol.TypeAck, replyTo, nil)
	if err == nil {
		_ = a.writeEnvelope(conn, env)
	}
}

func (a *Agent) sendError(conn *websocket.Conn, replyTo string, message string) {
	if replyTo == "" {
		return
	}
	env, err := protocol.NewEnvelope(protocol.TypeError, replyTo, protocol.ErrorPayload{
		Message: message,
	})
	if err == nil {
		_ = a.writeEnvelope(conn, env)
	}
}

func (a *Agent) writeEnvelope(conn *websocket.Conn, env protocol.Envelope) error {
	a.writeMu.Lock()
	defer a.writeMu.Unlock()

	_ = conn.SetWriteDeadline(time.Now().Add(wsWriteTimeout))
	return conn.WriteJSON(env)
}

func (a *Agent) closeConn(conn *websocket.Conn) {
	a.connMu.Lock()
	if a.conn == conn {
		a.conn = nil
	}
	a.connMu.Unlock()

	if conn != nil {
		_ = conn.Close()
	}
}

func (a *Agent) triggerReconnect() {
	if a.isManualClosing.Load() || a.isRejected.Load() {
		return
	}
	select {
	case a.reconnectChan <- struct{}{}:
	default:
	}
}

func (a *Agent) reconnectLoop() {
	backoff := 2 * time.Second

	for {
		select {
		case <-a.stopChan:
			return
		case <-a.reconnectChan:
			if a.isManualClosing.Load() || a.isRejected.Load() {
				return
			}

			slog.Info("Attempting to reconnect to Hub...", "backoff", backoff)
			select {
			case <-a.stopChan:
				return
			case <-time.After(backoff):
			}

			if a.isManualClosing.Load() || a.isRejected.Load() {
				return
			}

			if err := a.connect(); err != nil {
				slog.Warn("Reconnect failed", "error", err)
				if !a.isRejected.Load() {
					backoff *= 2
					if backoff > 30*time.Second {
						backoff = 30 * time.Second
					}
					a.triggerReconnect()
				}
			} else {
				backoff = 2 * time.Second
			}
		}
	}
}

func (a *Agent) Stop() {
	a.isManualClosing.Store(true)
	a.unregisterEventCallbacks()

	a.stopOnce.Do(func() {
		close(a.stopChan)
	})

	a.connMu.Lock()
	conn := a.conn
	a.conn = nil
	a.connMu.Unlock()

	if conn != nil {
		a.writeMu.Lock()
		_ = conn.WriteControl(
			websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseNormalClosure, "worker stopped"),
			time.Now().Add(2*time.Second),
		)
		a.writeMu.Unlock()
		_ = conn.Close()
	}

	slog.Info("Agent stopped manually")
}
