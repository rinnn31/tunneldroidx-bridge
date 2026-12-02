package device

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"tunnel-droid-x-worker/internal/pool"
)

type DeviceStateUpdatedCallback func(serial string, status Status)
type SessionTokenExpiredCallback func(serial string)
type SessionTokenRevokedCallback func(serial string)
type DeviceSessionUpdatedCallback func(serial string, session *DeviceSession)

type ConnectionType string
type Status string

const (
	ConnectionTypeUSB   ConnectionType = "USB"
	ConnectionTypeTCPIP ConnectionType = "TCP/IP"

	OfflineStatus Status = "offline"
	OnlineStatus  Status = "online"
	BusyStatus    Status = "busy"
)

type DeviceInfo struct {
	SerialNumber      string         `json:"serialNumber"`
	AndroidVersion    string         `json:"androidVersion"`
	DeviceModel       string         `json:"deviceModel"`
	DeviceName        string         `json:"deviceName"`
	ConnectionType    ConnectionType `json:"connectionType"`
	ConnectionAddress string         `json:"connectionAddress"`
}

type ManagedDeviceSnapshot struct {
	DeviceInfo
	Status Status
}

type DeviceSession struct {
	SessionToken string
	TokenExpiry  time.Time
}

type DeviceState struct {
	mu      sync.RWMutex
	dev     *DeviceInfo
	curConn io.ReadWriteCloser
	Status  Status
}

type stateCallbackEntry struct {
	id uint64
	fn DeviceStateUpdatedCallback
}

type expiredCallbackEntry struct {
	id uint64
	fn SessionTokenExpiredCallback
}

type revokedCallbackEntry struct {
	id uint64
	fn SessionTokenRevokedCallback
}

type sessionCallbackEntry struct {
	id uint64
	fn DeviceSessionUpdatedCallback
}

type DeviceService struct {
	usbManager *USBManager

	mu             sync.RWMutex
	managedDevices map[string]*DeviceInfo
	deviceSessions map[string]*DeviceSession
	deviceStates   map[string]*DeviceState

	running atomic.Bool
	ctx     context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup

	cbSeq                        atomic.Uint64
	cbMutex                      sync.RWMutex
	deviceStateChangedCallbacks  []stateCallbackEntry
	tokenExpiredCallbacks        []expiredCallbackEntry
	tokenRevokedCallbacks        []revokedCallbackEntry
	deviceSessionUpdateCallbacks []sessionCallbackEntry
}

func NewDeviceService() *DeviceService {
	return &DeviceService{
		usbManager:     NewUSBManager(),
		managedDevices: make(map[string]*DeviceInfo),
		deviceSessions: make(map[string]*DeviceSession),
		deviceStates:   make(map[string]*DeviceState),
	}
}

func (ds *DeviceService) SetSessionToken(serial string, token string, expiry time.Time) error {
	ds.mu.Lock()
	if _, exists := ds.managedDevices[serial]; !exists {
		ds.mu.Unlock()
		return fmt.Errorf("device with serial %s is not managed", serial)
	}

	session := &DeviceSession{
		SessionToken: token,
		TokenExpiry:  expiry,
	}
	ds.deviceSessions[serial] = session
	ds.mu.Unlock()

	go ds.notifyDeviceSessionUpdated(serial, session)
	return nil
}

func (ds *DeviceService) DeleteSessionToken(serial string) error {
	ds.mu.Lock()
	if _, exists := ds.managedDevices[serial]; !exists {
		ds.mu.Unlock()
		return fmt.Errorf("device with serial %s is not managed", serial)
	}
	_, hadToken := ds.deviceSessions[serial]
	delete(ds.deviceSessions, serial)
	ds.mu.Unlock()

	if hadToken {
		go ds.notifySessionTokenRevoked(serial)
	}
	go ds.notifyDeviceSessionUpdated(serial, &DeviceSession{})
	return nil
}

// SyncSessionTokens replaces all in-memory tokens with the authoritative list from Hub.
func (ds *DeviceService) SyncSessionTokens(tokens map[string]DeviceSession) {
	now := time.Now()
	type sessionChange struct {
		serial  string
		session *DeviceSession
		revoked bool
	}
	var changes []sessionChange

	ds.mu.Lock()
	oldSessions := ds.deviceSessions
	newSessions := make(map[string]*DeviceSession, len(tokens))

	for serial, incoming := range tokens {
		if _, managed := ds.managedDevices[serial]; !managed {
			continue
		}
		if incoming.SessionToken == "" || (!incoming.TokenExpiry.IsZero() && now.After(incoming.TokenExpiry)) {
			continue
		}
		cp := &DeviceSession{
			SessionToken: incoming.SessionToken,
			TokenExpiry:  incoming.TokenExpiry,
		}
		newSessions[serial] = cp

		old, existed := oldSessions[serial]
		if !existed || old.SessionToken != cp.SessionToken || !old.TokenExpiry.Equal(cp.TokenExpiry) {
			changes = append(changes, sessionChange{
				serial:  serial,
				session: cp,
				revoked: existed && old.SessionToken != "" && old.SessionToken != cp.SessionToken,
			})
		}
	}

	for serial, old := range oldSessions {
		if _, kept := newSessions[serial]; !kept {
			changes = append(changes, sessionChange{
				serial:  serial,
				session: &DeviceSession{},
				revoked: old.SessionToken != "",
			})
		}
	}

	ds.deviceSessions = newSessions
	ds.mu.Unlock()

	for _, ch := range changes {
		if ch.revoked {
			go ds.notifySessionTokenRevoked(ch.serial)
		}
		go ds.notifyDeviceSessionUpdated(ch.serial, ch.session)
	}
}

func (ds *DeviceService) GetSessionToken(serial string) (*DeviceSession, bool) {
	ds.mu.RLock()
	defer ds.mu.RUnlock()

	session, exists := ds.deviceSessions[serial]
	if !exists {
		return nil, false
	}

	return &DeviceSession{
		SessionToken: session.SessionToken,
		TokenExpiry:  session.TokenExpiry,
	}, true
}

func (ds *DeviceService) StartService(managedDevices []*DeviceInfo) {
	if !ds.running.CompareAndSwap(false, true) {
		slog.Error("DeviceService is already running")
		return
	}

	ds.ctx, ds.cancel = context.WithCancel(context.Background())

	ds.mu.Lock()
	ds.managedDevices = make(map[string]*DeviceInfo)
	ds.deviceStates = make(map[string]*DeviceState)

	for _, device := range managedDevices {
		ds.managedDevices[device.SerialNumber] = device
		ds.deviceStates[device.SerialNumber] = &DeviceState{Status: OnlineStatus, dev: device}
	}
	ds.mu.Unlock()

	ds.wg.Add(1)
	go ds.healthCheckLoop()

	ds.wg.Add(1)
	go ds.tokenCleanupLoop()

	slog.Info("DeviceService started", "total_devices", len(managedDevices))
}

func (ds *DeviceService) healthCheckLoop() {
	defer ds.wg.Done()
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ds.ctx.Done():
			return
		case <-ticker.C:
			ds.mu.RLock()
			devices := make([]*DeviceState, 0, len(ds.deviceStates))
			for _, conn := range ds.deviceStates {
				devices = append(devices, conn)
			}
			ds.mu.RUnlock()

			pool.ForEach(
				ds.ctx,
				devices,
				100,
				func(ctx context.Context, devState *DeviceState) {
					select {
					case <-ds.ctx.Done():
						return
					default:
					}

					devState.mu.RLock()
					curStatus := devState.Status
					connType := devState.dev.ConnectionType
					connAddr := devState.dev.ConnectionAddress
					serial := devState.dev.SerialNumber
					devState.mu.RUnlock()

					if curStatus == BusyStatus {
						return
					}

					status := OfflineStatus

					switch connType {
					case ConnectionTypeUSB:
						usbConn, err := ds.usbManager.OpenDeviceConnection(connAddr, 2000)
						if err != nil {
							slog.Warn("Failed to open USB connection for health check", "serial", serial, "error", err)
							break
						}

						ret, err := CreateADBConnect(usbConn)
						_ = usbConn.Close()

						if err != nil || !ret.IsADB || ret.Status != StatusAuthorized {
							slog.Warn("Failed to create ADB connection for health check", "serial", serial, "error", err)
							break
						}
						status = OnlineStatus

					case ConnectionTypeTCPIP:
						tcpConn, err := net.DialTimeout("tcp", connAddr, 2*time.Second)
						if err != nil {
							slog.Warn("Failed to open TCP connection for health check", "serial", serial, "error", err)
							break
						}

						ret, err := CreateADBConnect(tcpConn)
						_ = tcpConn.Close()

						if err != nil || !ret.IsADB || ret.Status != StatusAuthorized {
							slog.Warn("Failed to create ADB connection for health check", "serial", serial, "error", err)
							break
						}
						status = OnlineStatus

					default:
						slog.Warn("Unsupported connection type for health check", "serial", serial, "type", connType)
					}

					devState.mu.Lock()
					if devState.Status == BusyStatus {
						devState.mu.Unlock()
						return
					}
					stateChanged := devState.Status != status
					devState.Status = status
					devState.mu.Unlock()

					if stateChanged {
						slog.Info("Device status changed", "serial", serial, "status", status)
						go ds.notifyDeviceStateChanged(serial, status)
					}
				},
			)
		}
	}
}

func (ds *DeviceService) tokenCleanupLoop() {
	defer ds.wg.Done()
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ds.ctx.Done():
			return
		case <-ticker.C:
			now := time.Now()
			var expiredDevices []string

			ds.mu.Lock()
			for serial, session := range ds.deviceSessions {
				if !session.TokenExpiry.IsZero() && now.After(session.TokenExpiry) {
					expiredDevices = append(expiredDevices, serial)
					delete(ds.deviceSessions, serial)
				}
			}
			ds.mu.Unlock()

			for _, serial := range expiredDevices {
				slog.Warn("Session token expired", "serial", serial)
				go ds.notifySessionTokenExpired(serial)
				go ds.notifyDeviceSessionUpdated(serial, &DeviceSession{})
			}
		}
	}
}

func (ds *DeviceService) Stop() {
	if !ds.running.CompareAndSwap(true, false) {
		return
	}

	if ds.cancel != nil {
		ds.cancel()
	}
	ds.wg.Wait()

	ds.mu.Lock()
	for _, devState := range ds.deviceStates {
		devState.mu.Lock()
		if devState.curConn != nil {
			_ = devState.curConn.Close()
			devState.curConn = nil
		}
		devState.mu.Unlock()
	}
	clear(ds.deviceStates)
	clear(ds.deviceSessions)
	clear(ds.managedDevices)
	ds.mu.Unlock()

	slog.Info("DeviceService stopped successfully")
}

func (ds *DeviceService) Close() {
	ds.Stop()
	if ds.usbManager != nil {
		ds.usbManager.Close()
	}
}

func (ds *DeviceService) RegisterDeviceStateChangedCallback(callback DeviceStateUpdatedCallback) func() {
	id := ds.cbSeq.Add(1)
	ds.cbMutex.Lock()
	ds.deviceStateChangedCallbacks = append(ds.deviceStateChangedCallbacks, stateCallbackEntry{id: id, fn: callback})
	ds.cbMutex.Unlock()

	return func() {
		ds.cbMutex.Lock()
		defer ds.cbMutex.Unlock()
		for i, entry := range ds.deviceStateChangedCallbacks {
			if entry.id == id {
				ds.deviceStateChangedCallbacks = append(ds.deviceStateChangedCallbacks[:i], ds.deviceStateChangedCallbacks[i+1:]...)
				break
			}
		}
	}
}

func (ds *DeviceService) RegisterSessionTokenExpiredCallback(callback SessionTokenExpiredCallback) func() {
	id := ds.cbSeq.Add(1)
	ds.cbMutex.Lock()
	ds.tokenExpiredCallbacks = append(ds.tokenExpiredCallbacks, expiredCallbackEntry{id: id, fn: callback})
	ds.cbMutex.Unlock()

	return func() {
		ds.cbMutex.Lock()
		defer ds.cbMutex.Unlock()
		for i, entry := range ds.tokenExpiredCallbacks {
			if entry.id == id {
				ds.tokenExpiredCallbacks = append(ds.tokenExpiredCallbacks[:i], ds.tokenExpiredCallbacks[i+1:]...)
				break
			}
		}
	}
}

func (ds *DeviceService) RegisterSessionTokenRevokedCallback(callback SessionTokenRevokedCallback) func() {
	id := ds.cbSeq.Add(1)
	ds.cbMutex.Lock()
	ds.tokenRevokedCallbacks = append(ds.tokenRevokedCallbacks, revokedCallbackEntry{id: id, fn: callback})
	ds.cbMutex.Unlock()

	return func() {
		ds.cbMutex.Lock()
		defer ds.cbMutex.Unlock()
		for i, entry := range ds.tokenRevokedCallbacks {
			if entry.id == id {
				ds.tokenRevokedCallbacks = append(ds.tokenRevokedCallbacks[:i], ds.tokenRevokedCallbacks[i+1:]...)
				break
			}
		}
	}
}

func (ds *DeviceService) RegisterDeviceSessionUpdateCallback(callback DeviceSessionUpdatedCallback) func() {
	id := ds.cbSeq.Add(1)
	ds.cbMutex.Lock()
	ds.deviceSessionUpdateCallbacks = append(ds.deviceSessionUpdateCallbacks, sessionCallbackEntry{id: id, fn: callback})
	ds.cbMutex.Unlock()

	return func() {
		ds.cbMutex.Lock()
		defer ds.cbMutex.Unlock()
		for i, entry := range ds.deviceSessionUpdateCallbacks {
			if entry.id == id {
				ds.deviceSessionUpdateCallbacks = append(ds.deviceSessionUpdateCallbacks[:i], ds.deviceSessionUpdateCallbacks[i+1:]...)
				break
			}
		}
	}
}

func (ds *DeviceService) notifyDeviceStateChanged(device string, status Status) {
	ds.cbMutex.RLock()
	callbacks := make([]DeviceStateUpdatedCallback, len(ds.deviceStateChangedCallbacks))
	for i, c := range ds.deviceStateChangedCallbacks {
		callbacks[i] = c.fn
	}
	ds.cbMutex.RUnlock()

	for _, callback := range callbacks {
		callback(device, status)
	}
}

func (ds *DeviceService) notifySessionTokenExpired(device string) {
	ds.cbMutex.RLock()
	callbacks := make([]SessionTokenExpiredCallback, len(ds.tokenExpiredCallbacks))
	for i, c := range ds.tokenExpiredCallbacks {
		callbacks[i] = c.fn
	}
	ds.cbMutex.RUnlock()

	for _, callback := range callbacks {
		callback(device)
	}
}

func (ds *DeviceService) notifySessionTokenRevoked(device string) {
	ds.cbMutex.RLock()
	callbacks := make([]SessionTokenRevokedCallback, len(ds.tokenRevokedCallbacks))
	for i, c := range ds.tokenRevokedCallbacks {
		callbacks[i] = c.fn
	}
	ds.cbMutex.RUnlock()

	for _, callback := range callbacks {
		callback(device)
	}
}

func (ds *DeviceService) notifyDeviceSessionUpdated(device string, session *DeviceSession) {
	ds.cbMutex.RLock()
	callbacks := make([]DeviceSessionUpdatedCallback, len(ds.deviceSessionUpdateCallbacks))
	for i, c := range ds.deviceSessionUpdateCallbacks {
		callbacks[i] = c.fn
	}
	ds.cbMutex.RUnlock()

	for _, callback := range callbacks {
		callback(device, session)
	}
}

func (ds *DeviceService) GetAvailableDevicesOnUSB() ([]*DeviceInfo, error) {
	usbDevices, err := ds.usbManager.GetAvailableUSBDevices()
	if err != nil {
		return nil, err
	}

	ret := pool.Map(
		context.Background(),
		usbDevices,
		10,
		func(ctx context.Context, devKey string) (*DeviceInfo, error) {
			usbConn, err := ds.usbManager.OpenDeviceConnection(devKey, 3000)
			if err != nil {
				return nil, fmt.Errorf("failed to open USB connection for device %s: %w", devKey, err)
			}
			defer usbConn.Close()

			res, err := CreateADBConnect(usbConn)
			if err != nil || !res.IsADB || res.Status != StatusAuthorized {
				return nil, fmt.Errorf("device %s is not authorized ADB: %w", devKey, err)
			}

			result, err := ExecShell(usbConn, "getprop ro.serialno; getprop ro.build.version.release; getprop ro.product.model")
			if err != nil {
				return nil, err
			}

			lines := strings.Split(result, "\n")
			if len(lines) < 3 {
				return nil, fmt.Errorf("invalid getprop output")
			}

			return &DeviceInfo{
				SerialNumber:      strings.TrimSpace(lines[0]),
				AndroidVersion:    strings.TrimSpace(lines[1]),
				DeviceModel:       strings.TrimSpace(lines[2]),
				ConnectionType:    ConnectionTypeUSB,
				ConnectionAddress: devKey,
			}, nil
		},
	)

	devices := make([]*DeviceInfo, 0, len(ret))
	for _, res := range ret {
		if res.Err == nil && res.Value != nil {
			devices = append(devices, res.Value)
		} else {
			devices = append(devices, &DeviceInfo{
				SerialNumber:      "Unknown",
				AndroidVersion:    "Unknown",
				DeviceModel:       "Unknown",
				ConnectionType:    ConnectionTypeUSB,
				ConnectionAddress: usbDevices[res.Index],
			})
		}
	}
	return devices, nil
}

func (ds *DeviceService) GetAvailableDevicesOnTCP(startAddr, endAddr string, timeout time.Duration) ([]*DeviceInfo, error) {
	tcpDevices, err := ScanAdbOnTCP(startAddr, endAddr, timeout)
	if err != nil {
		return nil, err
	}

	ret := pool.Map(
		context.Background(),
		tcpDevices,
		10,
		func(ctx context.Context, addr string) (*DeviceInfo, error) {
			conn, err := net.DialTimeout("tcp", addr, timeout)
			if err != nil {
				return nil, err
			}
			defer conn.Close()

			result1, err := CreateADBConnect(conn)
			if err != nil || !result1.IsADB || result1.Status != StatusAuthorized {
				return nil, fmt.Errorf("device at %s is not an authorized ADB device", addr)
			}

			result, err := ExecShell(conn, "getprop ro.serialno; getprop ro.build.version.release; getprop ro.product.model")
			if err != nil {
				return nil, err
			}

			lines := strings.Split(result, "\n")
			if len(lines) < 3 {
				return nil, fmt.Errorf("invalid getprop output")
			}

			return &DeviceInfo{
				SerialNumber:      strings.TrimSpace(lines[0]),
				AndroidVersion:    strings.TrimSpace(lines[1]),
				DeviceModel:       strings.TrimSpace(lines[2]),
				ConnectionType:    ConnectionTypeTCPIP,
				ConnectionAddress: addr,
			}, nil
		},
	)

	devices := make([]*DeviceInfo, 0, len(ret))
	for _, res := range ret {
		if res.Err == nil && res.Value != nil {
			devices = append(devices, res.Value)
		} else {
			devices = append(devices, &DeviceInfo{
				SerialNumber:      "Unknown",
				AndroidVersion:    "Unknown",
				DeviceModel:       "Unknown",
				ConnectionType:    ConnectionTypeTCPIP,
				ConnectionAddress: tcpDevices[res.Index],
			})
		}
	}
	return devices, nil
}

func (ds *DeviceService) GetManagedDevices() []*DeviceInfo {
	ds.mu.RLock()
	defer ds.mu.RUnlock()

	devices := make([]*DeviceInfo, 0, len(ds.managedDevices))
	for _, device := range ds.managedDevices {
		devices = append(devices, device)
	}
	return devices
}

func (ds *DeviceService) GetManagedDevicesWithStatus() []ManagedDeviceSnapshot {
	ds.mu.RLock()
	states := make([]*DeviceState, 0, len(ds.deviceStates))
	for _, st := range ds.deviceStates {
		states = append(states, st)
	}
	ds.mu.RUnlock()

	snapshots := make([]ManagedDeviceSnapshot, 0, len(states))
	for _, st := range states {
		st.mu.RLock()
		snapshots = append(snapshots, ManagedDeviceSnapshot{
			DeviceInfo: *st.dev,
			Status:     st.Status,
		})
		st.mu.RUnlock()
	}
	return snapshots
}

func (ds *DeviceService) GetActiveDeviceByToken(token string) (string, bool) {
	ds.mu.RLock()
	defer ds.mu.RUnlock()

	for serial, session := range ds.deviceSessions {
		if session.SessionToken == token {
			if !session.TokenExpiry.IsZero() && time.Now().After(session.TokenExpiry) {
				continue
			}
			if device, exists := ds.managedDevices[serial]; exists {
				return device.SerialNumber, true
			}
		}
	}
	return "", false
}

func (ds *DeviceService) RequestDeviceConnection(serial string) (io.ReadWriteCloser, error) {
	ds.mu.RLock()
	state, exists := ds.deviceStates[serial]
	ds.mu.RUnlock()

	if !exists {
		return nil, fmt.Errorf("device with serial %s is not found", serial)
	}

	state.mu.Lock()
	defer state.mu.Unlock()

	if state.Status == BusyStatus {
		return nil, fmt.Errorf("device with serial %s is currently busy", serial)
	}
	if state.Status == OfflineStatus {
		return nil, fmt.Errorf("device with serial %s is currently offline", serial)
	}

	switch state.dev.ConnectionType {
	case ConnectionTypeUSB:
		conn, err := ds.usbManager.OpenDeviceConnection(state.dev.ConnectionAddress, 0)
		if err != nil {
			return nil, fmt.Errorf("failed to open USB connection for device %s: %v", serial, err)
		}

		state.curConn = conn
		state.Status = BusyStatus

		go ds.notifyDeviceStateChanged(serial, BusyStatus)

		return conn, nil
	case ConnectionTypeTCPIP:
		conn, err := net.DialTimeout("tcp", state.dev.ConnectionAddress, 5*time.Second)
		if err != nil {
			return nil, fmt.Errorf("failed to open TCP connection for device %s: %v", serial, err)
		}

		if tcpConn, ok := conn.(*net.TCPConn); ok {
			_ = tcpConn.SetKeepAlive(true)
			_ = tcpConn.SetKeepAlivePeriod(3 * time.Second)
		}

		state.curConn = conn
		state.Status = BusyStatus

		go ds.notifyDeviceStateChanged(serial, BusyStatus)

		return conn, nil
	default:
		return nil, fmt.Errorf("unsupported connection type for device %s", serial)
	}
}

func (ds *DeviceService) ReleaseDeviceConnection(serial string) error {
	ds.mu.RLock()
	state, exists := ds.deviceStates[serial]
	ds.mu.RUnlock()

	if !exists {
		return fmt.Errorf("device with serial %s is not found", serial)
	}

	state.mu.Lock()
	defer state.mu.Unlock()

	if state.Status == BusyStatus {
		if state.curConn != nil {
			_ = state.curConn.Close()
			state.curConn = nil
		}
		state.Status = OnlineStatus

		go ds.notifyDeviceStateChanged(serial, OnlineStatus)
	}

	return nil
}
