package device

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"tunnel-droid-x-worker/internal/pool"

	"github.com/google/gousb"
)

const (
	AdbClass    = gousb.ClassVendorSpec // 0xFF
	AdbSubClass = gousb.Class(0x42)
	AdbProtocol = gousb.Protocol(0x01)
)

type USBManager struct {
	mu  sync.RWMutex
	ctx *gousb.Context
}

func NewUSBManager() *USBManager {
	return &USBManager{
		ctx: gousb.NewContext(),
	}
}

func (m *USBManager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ctx != nil {
		_ = m.ctx.Close()
		m.ctx = nil
	}
}

func (m *USBManager) GetAvailableUSBDevices() ([]string, error) {
	m.mu.RLock()
	ctx := m.ctx
	m.mu.RUnlock()

	if ctx == nil {
		return nil, errors.New("USB context is closed")
	}

	paths, err := m.enumerateAdbDevicePaths()
	if err != nil {
		return nil, err
	}

	results := pool.Map(
		context.Background(),
		paths,
		16,
		func(ctx context.Context, devPath string) (bool, error) {
			conn, err := m.OpenDeviceConnection(devPath, 5000)
			if err != nil {
				return false, nil
			}
			defer conn.Close()

			ret, _ := CreateADBConnect(conn)
			if ret != nil && ret.IsADB && ret.Status == StatusAuthorized {
				return true, nil
			}
			return false, nil
		},
	)

	var available []string
	for _, res := range results {
		if res.Err == nil && res.Value {
			available = append(available, paths[res.Index])
		}
	}

	return available, nil
}

func (m *USBManager) OpenDeviceConnection(devicePath string, timeoutMs uint32) (*USBConn, error) {
	m.mu.RLock()
	ctx := m.ctx
	m.mu.RUnlock()

	if ctx == nil {
		return nil, errors.New("USB context is closed")
	}

	var targetDev *gousb.Device

	devs, err := ctx.OpenDevices(func(desc *gousb.DeviceDesc) bool {
		id := formatDevicePath(desc)
		if id != devicePath {
			return false
		}
		return hasADBInterface(desc)
	})
	if err != nil {
		return nil, fmt.Errorf("failed to open devices: %w", err)
	}

	for _, dev := range devs {
		if targetDev == nil {
			targetDev = dev
		} else {
			_ = dev.Close()
		}
	}

	if targetDev == nil {
		return nil, fmt.Errorf("device not found or not an ADB device: %s", devicePath)
	}

	_ = targetDev.SetAutoDetach(true)

	cfgNum, intfNum, altNum, found := getADBInterfaceInfo(targetDev.Desc)
	if !found {
		_ = targetDev.Close()
		return nil, fmt.Errorf("missing ADB interface for %s", devicePath)
	}

	config, err := targetDev.Config(cfgNum)
	if err != nil {
		_ = targetDev.Close()
		return nil, fmt.Errorf("failed to claim config: %w", err)
	}

	intf, err := config.Interface(intfNum, altNum)
	if err != nil {
		_ = config.Close()
		_ = targetDev.Close()
		return nil, fmt.Errorf("failed to claim interface: %w", err)
	}

	var inEp *gousb.InEndpoint
	var outEp *gousb.OutEndpoint

	for _, epInfo := range intf.Setting.Endpoints {
		if epInfo.TransferType == gousb.TransferTypeBulk {
			if epInfo.Direction == gousb.EndpointDirectionIn {
				inEp, _ = intf.InEndpoint(epInfo.Number)
			} else if epInfo.Direction == gousb.EndpointDirectionOut {
				outEp, _ = intf.OutEndpoint(epInfo.Number)
			}
		}
	}

	if inEp == nil || outEp == nil {
		intf.Close()
		_ = config.Close()
		_ = targetDev.Close()
		return nil, fmt.Errorf("missing bulk IN/OUT endpoints for %s", devicePath)
	}

	var timeout time.Duration
	if timeoutMs > 0 {
		timeout = time.Duration(timeoutMs) * time.Millisecond
	} else {
		timeout = 3 * time.Second // Default timeout tương tự Windows
	}

	conn := &USBConn{
		dev:     targetDev,
		config:  config,
		intf:    intf,
		inEp:    inEp,
		outEp:   outEp,
		timeout: timeout,
	}

	conn.Drain()
	return conn, nil
}

type USBConn struct {
	dev     *gousb.Device
	config  *gousb.Config
	intf    *gousb.Interface
	inEp    *gousb.InEndpoint
	outEp   *gousb.OutEndpoint
	timeout time.Duration

	closed    atomic.Bool
	closeOnce sync.Once
}

func (c *USBConn) ResetSession() {
	if c.closed.Load() {
		return
	}

	_ = c.dev.Reset()
	c.Drain()
}

func (c *USBConn) Drain() {
	if c.closed.Load() {
		return
	}

	trash := make([]byte, 4096)
	for {
		n, err := c.readInternal(trash, 10*time.Millisecond)
		if err != nil || n == 0 {
			break
		}
	}
}

type transferResult struct {
	n   int
	err error
}

func (c *USBConn) readInternal(p []byte, d time.Duration) (int, error) {
	if c.closed.Load() {
		return 0, io.ErrClosedPipe
	}

	ch := make(chan transferResult, 1)
	go func() {
		n, err := c.inEp.Read(p)
		ch <- transferResult{n: n, err: err}
	}()

	select {
	case res := <-ch:
		return res.n, res.err
	case <-time.After(d):
		return 0, errors.New("read timeout")
	}
}

func (c *USBConn) Read(p []byte) (int, error) {
	if c.closed.Load() {
		return 0, io.ErrClosedPipe
	}
	return c.readInternal(p, c.timeout)
}

func (c *USBConn) Write(p []byte) (int, error) {
	if c.closed.Load() {
		return 0, io.ErrClosedPipe
	}

	ch := make(chan transferResult, 1)
	go func() {
		n, err := c.outEp.Write(p)
		ch <- transferResult{n: n, err: err}
	}()

	select {
	case res := <-ch:
		return res.n, res.err
	case <-time.After(c.timeout):
		return 0, errors.New("write timeout")
	}
}

func (c *USBConn) Close() error {
	var err error
	c.closeOnce.Do(func() {
		c.closed.Store(true)

		if c.intf != nil {
			c.intf.Close()
		}
		if c.config != nil {
			_ = c.config.Close()
		}
		if c.dev != nil {
			err = c.dev.Close()
		}
	})
	return err
}

func (c *USBConn) CheckConnection() bool {
	if c.closed.Load() {
		return false
	}

	_, err := c.dev.ActiveConfigNum()
	return err == nil
}

func (m *USBManager) enumerateAdbDevicePaths() ([]string, error) {
	var paths []string

	devs, err := m.ctx.OpenDevices(func(desc *gousb.DeviceDesc) bool {
		if hasADBInterface(desc) {
			paths = append(paths, formatDevicePath(desc))
			return true
		}
		return false
	})
	if err != nil {
		return nil, fmt.Errorf("failed to enumerate devices: %w", err)
	}

	for _, dev := range devs {
		_ = dev.Close()
	}

	return paths, nil
}

func formatDevicePath(desc *gousb.DeviceDesc) string {
	pathStr := "usb_"
	for idx, p := range desc.Path {
		if idx > 0 {
			pathStr += "-"
		}
		pathStr += fmt.Sprintf("%d", p)
	}
	return pathStr
}

func hasADBInterface(desc *gousb.DeviceDesc) bool {
	_, _, _, found := getADBInterfaceInfo(desc)
	return found
}

func getADBInterfaceInfo(desc *gousb.DeviceDesc) (cfgNum int, intfNum int, altNum int, found bool) {
	for _, cfg := range desc.Configs {
		for _, intf := range cfg.Interfaces {
			for _, alt := range intf.AltSettings {
				if alt.Class == AdbClass && alt.SubClass == AdbSubClass && alt.Protocol == AdbProtocol {
					return cfg.Number, intf.Number, alt.Number, true
				}
			}
		}
	}
	return 0, 0, 0, false
}
