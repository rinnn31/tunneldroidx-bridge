package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"tunnel-droid-x-worker/internal/agent"
	"tunnel-droid-x-worker/internal/config"
	"tunnel-droid-x-worker/internal/device"
	"tunnel-droid-x-worker/internal/logger"
	"tunnel-droid-x-worker/internal/tunnel"
)

const (
	AgentStatusIdle         = "idle"
	AgentStatusConnecting   = "connecting"
	AgentStatusPending      = "pending"
	AgentStatusConnected    = "connected"
	AgentStatusRejected     = "rejected"
	AgentStatusDisconnected = "disconnected"
)

type ExposedDeviceState struct {
	SerialNumber string  `json:"serialNumber"`
	Status       *string `json:"status,omitempty"`
	SessionToken *string `json:"sessionToken,omitempty"`
	TokenExpiry  *string `json:"tokenExpiry,omitempty"`
}

type App struct {
	ctx context.Context

	mu            sync.Mutex
	deviceService *device.DeviceService
	tunnelServer  *tunnel.TunnelServer
	agent         *agent.Agent
	cfg           *config.Config

	agentStatus atomic.Value

	closeLogger func()
}

func NewApp() *App {
	a := &App{}
	a.agentStatus.Store(AgentStatusIdle)
	return a
}

func (a *App) Startup(ctx context.Context) {
	a.ctx = ctx
	cfg, err := config.LoadConfig()
	if err != nil {
		slog.Warn("No existing config found, using defaults", "error", err)
		cfg = config.DefaultConfig()
	}
	a.cfg = cfg

	var level slog.Level = slog.LevelInfo
	if len(os.Args) > 1 && os.Args[1] == "--debug" {
		level = slog.LevelDebug
	}
	closeLogger, err := logger.InitSlogLogger(level, "logs", func(line string) {
		runtime.EventsEmit(a.ctx, "log:new", line)
	})
	if err == nil {
		a.closeLogger = closeLogger
	}

	a.deviceService = device.NewDeviceService()
	a.tunnelServer = tunnel.NewTunnelServer(a.deviceService)

	a.deviceService.RegisterDeviceStateChangedCallback(func(serial string, status device.Status) {
		agentStatus, _ := a.agentStatus.Load().(string)
		if agentStatus != AgentStatusIdle {
			s := string(status)
			runtime.EventsEmit(a.ctx, "device:state_changed", ExposedDeviceState{
				SerialNumber: serial,
				Status:       &s,
			})
		}
	})
	a.deviceService.RegisterDeviceSessionUpdateCallback(func(serial string, session *device.DeviceSession) {
		agentStatus, _ := a.agentStatus.Load().(string)
		if agentStatus != AgentStatusIdle {
			token := session.SessionToken
			var expiry string
			if !session.TokenExpiry.IsZero() && token != "" {
				expiry = session.TokenExpiry.Format("2006-01-02 15:04:05")
			}
			runtime.EventsEmit(a.ctx, "device:state_changed", ExposedDeviceState{
				SerialNumber: serial,
				SessionToken: &token,
				TokenExpiry:  &expiry,
			})
		}
	})

	slog.Info("Application started")
}

func (a *App) Shutdown(ctx context.Context) {
	_ = a.StopWorker()
	if a.deviceService != nil {
		a.deviceService.Close()
	}
	if a.closeLogger != nil {
		a.closeLogger()
	}
}

func (a *App) GetConfig() config.Config {
	a.mu.Lock()
	defer a.mu.Unlock()
	return *a.cfg
}

func (a *App) SaveConfig(cfg config.Config) bool {
	if err := config.SaveConfig(&cfg); err != nil {
		slog.Error("Failed to save config", "error", err)
		return false
	}
	a.mu.Lock()
	a.cfg = &cfg
	a.mu.Unlock()
	return true
}

// SelectTLSFile opens a native picker and returns a path, not file contents.
// Canceling the dialog returns an empty string and leaves the UI unchanged.
func (a *App) SelectTLSFile(kind string, currentPath string) (string, error) {
	options := runtime.OpenDialogOptions{}
	switch kind {
	case "certificate":
		options.Title = "Chọn certificate cho tunnel"
		options.Filters = []runtime.FileFilter{
			{DisplayName: "Certificate (*.pem, *.crt, *.cer)", Pattern: "*.pem;*.crt;*.cer"},
			{DisplayName: "All files (*.*)", Pattern: "*.*"},
		}
	case "privateKey":
		options.Title = "Chọn private key cho tunnel"
		options.Filters = []runtime.FileFilter{
			{DisplayName: "Private key (*.pem, *.key)", Pattern: "*.pem;*.key"},
			{DisplayName: "All files (*.*)", Pattern: "*.*"},
		}
	default:
		return "", fmt.Errorf("unsupported TLS file type: %s", kind)
	}
	if currentPath != "" {
		if absolutePath, err := filepath.Abs(currentPath); err == nil {
			dir := filepath.Dir(absolutePath)
			if info, err := os.Stat(dir); err == nil && info.IsDir() {
				options.DefaultDirectory = dir
			}
		}
	}
	return runtime.OpenFileDialog(a.ctx, options)
}

func (a *App) ScanUSB() []*device.DeviceInfo {
	slog.Info("Scanning for USB devices...")
	devices, err := a.deviceService.GetAvailableDevicesOnUSB()
	if err != nil {
		slog.Error("USB scan failed", "error", err)
		return nil
	}
	slog.Info("USB scan complete", "found", len(devices))
	return devices
}

func (a *App) ScanTCP(startAddr, endAddr, port string) []*device.DeviceInfo {
	fullStart := net.JoinHostPort(startAddr, port)
	fullEnd := net.JoinHostPort(endAddr, port)

	slog.Info("Scanning for TCP/IP devices...", "from", fullStart, "to", fullEnd)
	devices, err := a.deviceService.GetAvailableDevicesOnTCP(fullStart, fullEnd, 2*time.Second)
	if err != nil {
		slog.Error("TCP/IP scan failed", "error", err)
		return nil
	}
	slog.Info("TCP/IP scan complete", "found", len(devices))
	return devices
}

func (a *App) StartWorker(cfg config.Config, selectedDevices []*device.DeviceInfo) bool {
	status, _ := a.agentStatus.Load().(string)
	if status == AgentStatusConnected || status == AgentStatusConnecting || status == AgentStatusPending {
		slog.Warn("Worker is already running, please stop it first")
		return false
	}
	if len(selectedDevices) == 0 {
		slog.Warn("No devices selected for management, please select at least one device")
		return false
	}
	if cfg.DeviceID == "" {
		slog.Warn("Device ID is empty, please provide a valid device ID")
		return false
	}

	tlsConfig, err := cfg.TunnelTLSConfig()
	if err != nil {
		slog.Error("Invalid tunnel TLS configuration", "error", err)
		return false
	}

	a.mu.Lock()
	a.cfg = &cfg
	a.mu.Unlock()

	a.setAgentStatus(AgentStatusConnecting)
	a.deviceService.StartService(selectedDevices)

	if cfg.RelayBindHost == "" || cfg.RelayBindPort <= 0 {
		a.deviceService.Stop()
		a.setAgentStatus(AgentStatusIdle)
		slog.Error("Invalid relay bind address or port", "host", cfg.RelayBindHost, "port", cfg.RelayBindPort)
		return false
	}

	if err := a.tunnelServer.Start(cfg.RelayBindHost, cfg.RelayBindPort, tlsConfig); err != nil {
		a.deviceService.Stop()
		a.setAgentStatus(AgentStatusIdle)
		slog.Error("Failed to start tunnel server", "error", err)
		return false
	}

	if cfg.HubServerHost == "" || cfg.HubServerPort <= 0 {
		_ = a.tunnelServer.Stop()
		a.deviceService.Stop()
		a.setAgentStatus(AgentStatusIdle)
		slog.Warn("Invalid hub server address or port", "host", cfg.HubServerHost, "port", cfg.HubServerPort)
		return false
	}

	a.agent = agent.NewAgent(a.deviceService, a.tunnelServer, agent.AgentConfig{
		WorkerID:      cfg.DeviceID,
		WorkerName:    cfg.WorkerName,
		AdvertiseHost: cfg.AdvertiseHost,
		RelayPort:     cfg.RelayBindPort,
		RelayTLS:      cfg.TunnelTLS,
	})
	a.agent.OnStatusChanged(func(newStatus string) {
		a.setAgentStatus(newStatus)
	})
	a.agent.OnDisconnected(func(reason string) {
		slog.Warn("Hub connection lost", "reason", reason)
		a.setAgentStatus(AgentStatusDisconnected)
	})

	if err := a.agent.Start(cfg.HubServerHost, cfg.HubServerPort); err != nil {
		_ = a.tunnelServer.Stop()
		a.deviceService.Stop()
		currentStatus, _ := a.agentStatus.Load().(string)
		if currentStatus != AgentStatusRejected {
			a.setAgentStatus(AgentStatusIdle)
		}
		slog.Error(err.Error())
		return false
	}

	slog.Info("Worker started",
		"devices", len(selectedDevices),
		"device_id", cfg.DeviceID,
		"relay", fmt.Sprintf("%s:%d", cfg.RelayBindHost, cfg.RelayBindPort),
		"advertise_host", cfg.AdvertiseHost,
		"hub", fmt.Sprintf("%s:%d", cfg.HubServerHost, cfg.HubServerPort),
	)
	return true
}

func (a *App) StopWorker() error {
	status, _ := a.agentStatus.Load().(string)
	if status == AgentStatusIdle {
		return nil
	}

	if a.agent != nil {
		a.agent.Stop()
		a.agent = nil
	}
	if a.tunnelServer != nil {
		_ = a.tunnelServer.Stop()
	}
	if a.deviceService != nil {
		a.deviceService.Stop()
	}

	a.setAgentStatus(AgentStatusIdle)
	slog.Info("Worker stopped")
	return nil
}

func (a *App) GetAgentStatus() string {
	status, _ := a.agentStatus.Load().(string)
	return status
}

func (a *App) ForceDisconnectTunnel(serial string) error {
	slog.Warn("Forcing tunnel disconnect", "serial", serial)
	return a.deviceService.ReleaseDeviceConnection(serial)
}

func (a *App) setAgentStatus(status string) {
	a.agentStatus.Store(status)
	if a.ctx != nil {
		runtime.EventsEmit(a.ctx, "agent:status", status)
	}
}
