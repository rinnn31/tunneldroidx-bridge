package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"strconv"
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
	AgentStatusConnected    = "connected"
	AgentStatusDisconnected = "disconnected"
)

type ExposedDeviceState struct {
	SerialNumber string `json:"serial_number"`
	Online       bool   `json:"online"`
	Busy         bool   `json:"busy"`
	SessionToken string `json:"session_token"`
	TokenExpiry  string `json:"token_expiry"`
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
	if cfg.DebugMode {
		level = slog.LevelDebug
	}
	logger.InitSlogLogger(level, "logs", func(line string) {
		runtime.EventsEmit(a.ctx, "log:new", line)
	})

	a.deviceService = device.NewDeviceService()
	a.tunnelServer = tunnel.NewTunnelServer(a.deviceService)

	a.deviceService.RegisterDeviceStateChangedCallback(func(serial string, state *device.DeviceState) {
		agentStatus, _ := a.agentStatus.Load().(string)
		if agentStatus == AgentStatusConnected {
			runtime.EventsEmit(a.ctx, "device:state_changed", ExposedDeviceState{
				SerialNumber: serial,
				Online:       state.Online,
				Busy:         state.Busy,
			})
		}
	})
	a.deviceService.RegisterDeviceSessionUpdateCallback(func(serial string, session *device.DeviceSession) {
		agentStatus, _ := a.agentStatus.Load().(string)
		if agentStatus == AgentStatusConnected {
			runtime.EventsEmit(a.ctx, "device:state_changed", ExposedDeviceState{
				SerialNumber: serial,
				SessionToken: session.SessionToken,
				TokenExpiry:  session.TokenExpiry.Format("2006-01-02 15:04:05"),
			})
		}
	})

	slog.Info("Application started")
}

func (a *App) Shutdown(ctx context.Context) {
	_ = a.StopWorker()
	if a.closeLogger != nil {
		a.closeLogger()
	}
}

/* Exposed methods for frontend */
func (a *App) GetConfig() config.Config {
	return *a.cfg
}

func (a *App) SaveConfig(cfg config.Config) bool {
	if err := config.SaveConfig(&cfg); err != nil {
		slog.Error("Failed to save config", "error", err)
		return false
	}
	a.cfg = &cfg
	slog.Info("Config saved")
	return true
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

func (a *App) StartWorker(cfg config.Config, selectedDevices []*device.DeviceInfo) error {
	status, _ := a.agentStatus.Load().(string)
	if status == AgentStatusConnected || status == AgentStatusConnecting {
		return fmt.Errorf("Chương trình đang chạy, vui lòng dừng trước khi khởi động lại")
	}
	if len(selectedDevices) == 0 {
		return fmt.Errorf("Vui lòng chọn ít nhất một thiết bị để ")
	}
	if cfg.DeviceID == "" {
		return fmt.Errorf("Vui lòng nhập Device ID")
	}

	a.setAgentStatus(AgentStatusConnecting)

	a.deviceService.StartService(selectedDevices)

	relayHost, relayPort, err := splitHostPort(cfg.RelayBindAddr)
	if err != nil {
		a.setAgentStatus(AgentStatusIdle)
		return fmt.Errorf("Địa chỉ relay server không hợp lệ: %w", err)
	}
	if err := a.tunnelServer.Start(relayHost, relayPort); err != nil {
		a.setAgentStatus(AgentStatusIdle)
		slog.Error("Failed to start tunnel server", "error", err)
		return fmt.Errorf("khởi động tunnel server thất bại")
	}

	hubHost, hubPort, err := splitHostPort(cfg.HubServerAddr)
	if err != nil {
		a.setAgentStatus(AgentStatusIdle)
		_ = a.tunnelServer.Stop()
		return fmt.Errorf("Địa chỉ hub server không hợp lệ")
	}

	a.agent = agent.NewAgent(a.deviceService, cfg.DeviceID)
	a.agent.OnConnected(func() {
		a.setAgentStatus(AgentStatusConnected)
	})
	a.agent.OnDisconnected(func(reason string) {
		slog.Warn("Hub connection lost", "reason", reason)
		a.setAgentStatus(AgentStatusDisconnected)
	})

	if err := a.agent.Start(hubHost, hubPort); err != nil {
		a.setAgentStatus(AgentStatusIdle)
		_ = a.tunnelServer.Stop()

		slog.Error("Failed to start hub agent", "error", err)
		return fmt.Errorf("Khởi động hub agent thất bại: %w", err)
	}

	slog.Info("Worker started", "devices", len(selectedDevices), "device_id", cfg.DeviceID, "relay", cfg.RelayBindAddr, "hub", cfg.HubServerAddr)
	return nil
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

func splitHostPort(addr string) (string, uint16, error) {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return "", 0, err
	}
	p, err := strconv.ParseUint(portStr, 10, 16)
	if err != nil {
		return "", 0, fmt.Errorf("invalid port %q: %w", portStr, err)
	}
	return host, uint16(p), nil
}
