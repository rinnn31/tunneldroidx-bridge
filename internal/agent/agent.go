package agent

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	socketio "github.com/graarh/golang-socketio"
	"github.com/graarh/golang-socketio/transport"

	"tunnel-droid-x-worker/internal/device"
)

type MessagePayload struct {
	WorkerID string `json:"worker_id"`
	Action   string `json:"action"`
	Data     string `json:"data,omitempty"`
}

type TokenActionData struct {
	Serial string `json:"serial"`
	Token  string `json:"token"`
	Expiry int64  `json:"expiry"`
}

type PhoneActionData struct {
	Serial string `json:"serial"`
}

type Agent struct {
	deviceService *device.DeviceService
	client        *socketio.Client
	deviceID      string

	host string
	port uint16

	mu              sync.Mutex
	isManualClosing atomic.Bool
	reconnectChan   chan struct{}
	stopChan        chan struct{}

	onConnectedCallback    func()
	onDisconnectedCallback func(reason string)
}

func NewAgent(deviceService *device.DeviceService, deviceID string) *Agent {
	return &Agent{
		deviceService: deviceService,
		deviceID:      deviceID,
		reconnectChan: make(chan struct{}, 1),
		stopChan:      make(chan struct{}),
	}
}

func (a *Agent) OnConnected(callback func()) {
	a.onConnectedCallback = callback
}

func (a *Agent) OnDisconnected(callback func(reason string)) {
	a.onDisconnectedCallback = callback
}

func (a *Agent) Start(host string, port uint16) error {
	a.mu.Lock()
	if a.client != nil {
		a.mu.Unlock()
		return nil
	}
	a.host = host
	a.port = port
	a.isManualClosing.Store(false)
	a.mu.Unlock()

	go a.reconnectLoop()

	if err := a.connect(); err != nil {
		slog.Warn("Failed to connect to hub on startup, will retry in background", "error", err)
		a.triggerReconnect()
	}

	return nil
}

// Hàm connect nội bộ thực hiện Dial và gán sự kiện
func (a *Agent) connect() error {
	a.mu.Lock()
	defer a.mu.Unlock()

	client, err := socketio.Dial(
		socketio.GetUrl(a.host, int(a.port), false),
		transport.GetDefaultWebsocketTransport(),
	)

	if err != nil {
		return fmt.Errorf("failed to connect to hub server: %v", err)
	}

	client.On(socketio.OnConnection, func(c *socketio.Channel) {
		slog.Info("Connected to Hub Server")

		// Đồng bộ lại trạng thái phone mỗi khi kết nối/reconnect
		a.syncPhoneStates(c)

		if a.onConnectedCallback != nil {
			a.onConnectedCallback()
		}
	})

	client.On(socketio.OnDisconnection, func(c *socketio.Channel, reason string) {
		slog.Warn("Disconnected from Hub Server", "reason", reason)

		if a.onDisconnectedCallback != nil {
			a.onDisconnectedCallback(reason)
		}

		// Nếu không phải do worker chủ động ngắt, hoặc server chủ động kick ("io server disconnect")
		if !a.isManualClosing.Load() && reason != "io server disconnect" {
			a.triggerReconnect()
		}
	})

	client.On("message", func(c *socketio.Channel, msg MessagePayload) {
		a.handleMessage(msg)
	})

	a.client = client
	return nil
}

func (a *Agent) syncPhoneStates(c *socketio.Channel) {
	// Lấy danh sách thiết bị đang quản lý từ DeviceService
	devices := a.deviceService.GetManagedDevices()

	type SyncPayload struct {
		WorkerID string               `json:"worker_id"`
		Devices  []*device.DeviceInfo `json:"devices"`
	}

	payload := SyncPayload{
		WorkerID: a.deviceID,
		Devices:  devices,
	}

	if err := c.Emit("sync_devices", payload); err != nil {
		slog.Error("Failed to sync devices to hub", "error", err)
	} else {
		slog.Info("Successfully synced devices state to hub", "total", len(devices))
	}
}

// Kích hoạt reconnect an toàn
func (a *Agent) triggerReconnect() {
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
			if a.isManualClosing.Load() {
				return
			}

			slog.Info("Attempting to reconnect to hub...", "backoff", backoff)
			time.Sleep(backoff)

			err := a.connect()
			if err != nil {
				backoff *= 2
				if backoff > 30*time.Second {
					backoff = 30 * time.Second
				}
				a.triggerReconnect()
			} else {
				backoff = 2 * time.Second
			}
		}
	}
}

func (a *Agent) Stop() {
	a.isManualClosing.Store(true)
	close(a.stopChan)

	a.mu.Lock()
	defer a.mu.Unlock()

	if a.client != nil {
		a.client.Close()
		a.client = nil
	}
	slog.Info("Agent stopped manually")
}

func (a *Agent) handleMessage(msg MessagePayload) {
	if msg.WorkerID != a.deviceID {
		return
	}

	slog.Info("Received command from hub", "action", msg.Action)

	switch msg.Action {
	case "create_token", "update_token":
		var data TokenActionData
		if err := json.Unmarshal([]byte(msg.Data), &data); err != nil {
			slog.Error("Invalid token data format", "error", err)
			return
		}

		expiryTime := time.Unix(data.Expiry, 0)
		if err := a.deviceService.SetSessionToken(data.Serial, data.Token, expiryTime); err != nil {
			slog.Error("Failed to set session token", "serial", data.Serial, "error", err)
		}

	case "delete_token":
		var data TokenActionData
		if err := json.Unmarshal([]byte(msg.Data), &data); err != nil {
			slog.Error("Invalid token data format", "error", err)
			return
		}

		// Set the token to an expired state to mark it for deletion
		pastTime := time.Now().Add(-1 * time.Hour)
		_ = a.deviceService.SetSessionToken(data.Serial, "", pastTime)
		slog.Info("Token marked for deletion", "serial", data.Serial)

	case "close_phone_connection":
		var data PhoneActionData
		if err := json.Unmarshal([]byte(msg.Data), &data); err != nil {
			slog.Error("Invalid phone disconnect data format", "error", err)
			return
		}

		if err := a.deviceService.ReleaseDeviceConnection(data.Serial); err != nil {
			slog.Error("Failed to disconnect phone", "serial", data.Serial, "error", err)
		} else {
			slog.Info("Phone disconnected successfully", "serial", data.Serial)
		}

	default:
		slog.Warn("Unknown action received", "action", msg.Action)
	}
}
