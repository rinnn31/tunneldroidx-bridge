package device

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"unsafe"

	"tunnel-droid-x-worker/internal/pool"

	"golang.org/x/sys/windows"
)

var (
	modsetupapi = windows.NewLazySystemDLL("setupapi.dll")
	modwinusb   = windows.NewLazySystemDLL("winusb.dll")
	modkernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procSetupDiGetClassDevsW             = modsetupapi.NewProc("SetupDiGetClassDevsW")
	procSetupDiEnumDeviceInterfaces      = modsetupapi.NewProc("SetupDiEnumDeviceInterfaces")
	procSetupDiGetDeviceInterfaceDetailW = modsetupapi.NewProc("SetupDiGetDeviceInterfaceDetailW")
	procSetupDiDestroyDeviceInfoList     = modsetupapi.NewProc("SetupDiDestroyDeviceInfoList")

	procWinUsb_Initialize          = modwinusb.NewProc("WinUsb_Initialize")
	procWinUsb_Free                = modwinusb.NewProc("WinUsb_Free")
	procWinUsb_QueryPipe           = modwinusb.NewProc("WinUsb_QueryPipe")
	procWinUsb_ReadPipe            = modwinusb.NewProc("WinUsb_ReadPipe")
	procWinUsb_WritePipe           = modwinusb.NewProc("WinUsb_WritePipe")
	procWinUsb_SetPipePolicy       = modwinusb.NewProc("WinUsb_SetPipePolicy")
	procWinUsb_AbortPipe           = modwinusb.NewProc("WinUsb_AbortPipe")
	procWinUsb_ResetPipe           = modwinusb.NewProc("WinUsb_ResetPipe")
	procWinUsb_FlushPipe           = modwinusb.NewProc("WinUsb_FlushPipe")
	procWinUsb_GetOverlappedResult = modwinusb.NewProc("WinUsb_GetOverlappedResult")

	procCancelIoEx = modkernel32.NewProc("CancelIoEx")
)

var adbInterfaceGUID = windows.GUID{
	Data1: 0xF72FE0D4,
	Data2: 0xCBCB,
	Data3: 0x407D,
	Data4: [8]byte{0x88, 0x14, 0x9E, 0xD6, 0x73, 0xD0, 0xDD, 0x6B},
}

const (
	DIGCF_PRESENT         = 0x00000002
	DIGCF_DEVICEINTERFACE = 0x00000010

	AUTO_CLEAR_STALL      = 0x02
	PIPE_TRANSFER_TIMEOUT = 0x03
)

type spDeviceInterfaceData struct {
	cbSize             uint32
	interfaceClassGuid windows.GUID
	flags              uint32
	reserved           uintptr
}

type winusbPipeInformation struct {
	pipeType          uint32
	pipeId            byte
	maximumPacketSize uint16
	interval          byte
}

type USBManager struct {
	mu sync.RWMutex
}

func NewUSBManager() *USBManager {
	return &USBManager{}
}

func (m *USBManager) Close() {
	/* no-op for Windows */
}

func (m *USBManager) GetAvailableUSBDevices() ([]string, error) {
	paths, err := enumerateAdbDevicePaths()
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
				return false, err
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
	pathPtr, err := windows.UTF16PtrFromString(devicePath)
	if err != nil {
		return nil, err
	}

	fileHandle, err := windows.CreateFile(
		pathPtr,
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_OVERLAPPED,
		0,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to open device handle: %w", err)
	}

	var winusbHandle windows.Handle
	r1, _, errSys := procWinUsb_Initialize.Call(
		uintptr(fileHandle),
		uintptr(unsafe.Pointer(&winusbHandle)),
	)
	if r1 == 0 {
		_ = windows.CloseHandle(fileHandle)
		return nil, fmt.Errorf("WinUsb_Initialize failed: %w", errSys)
	}

	var inPipeId, outPipeId byte
	for i := uint8(0); i < 16; i++ {
		var pipeInfo winusbPipeInformation
		rQuery, _, _ := procWinUsb_QueryPipe.Call(
			uintptr(winusbHandle),
			0,
			uintptr(i),
			uintptr(unsafe.Pointer(&pipeInfo)),
		)
		if rQuery == 0 {
			break
		}

		if pipeInfo.pipeType == 2 { // Bulk Endpoint
			if (pipeInfo.pipeId & 0x80) != 0 {
				inPipeId = pipeInfo.pipeId
			} else {
				outPipeId = pipeInfo.pipeId
			}
		}
	}

	if inPipeId == 0 || outPipeId == 0 {
		procWinUsb_Free.Call(uintptr(winusbHandle))
		windows.CloseHandle(fileHandle)
		return nil, fmt.Errorf("missing bulk IN/OUT endpoints for %s", devicePath)
	}

	var autoClear byte = 1
	procWinUsb_SetPipePolicy.Call(
		uintptr(winusbHandle),
		uintptr(inPipeId),
		uintptr(AUTO_CLEAR_STALL),
		1,
		uintptr(unsafe.Pointer(&autoClear)),
	)

	if timeoutMs > 0 {
		procWinUsb_SetPipePolicy.Call(
			uintptr(winusbHandle),
			uintptr(inPipeId),
			uintptr(PIPE_TRANSFER_TIMEOUT),
			4,
			uintptr(unsafe.Pointer(&timeoutMs)),
		)
		procWinUsb_SetPipePolicy.Call(
			uintptr(winusbHandle),
			uintptr(outPipeId),
			uintptr(PIPE_TRANSFER_TIMEOUT),
			4,
			uintptr(unsafe.Pointer(&timeoutMs)),
		)
	}

	conn := &USBConn{
		fileHandle:   fileHandle,
		winusbHandle: winusbHandle,
		inPipeId:     inPipeId,
		outPipeId:    outPipeId,
	}

	conn.Drain()
	return conn, nil
}

type USBConn struct {
	fileHandle   windows.Handle
	winusbHandle windows.Handle
	inPipeId     byte
	outPipeId    byte
	closed       atomic.Bool
	closeOnce    sync.Once
}

func (c *USBConn) ResetSession() {
	if c.closed.Load() {
		return
	}

	procWinUsb_AbortPipe.Call(uintptr(c.winusbHandle), uintptr(c.inPipeId))
	procWinUsb_AbortPipe.Call(uintptr(c.winusbHandle), uintptr(c.outPipeId))
	procCancelIoEx.Call(uintptr(c.fileHandle), 0)

	if procWinUsb_FlushPipe.Find() == nil {
		procWinUsb_FlushPipe.Call(uintptr(c.winusbHandle), uintptr(c.outPipeId))
	}

	procWinUsb_ResetPipe.Call(uintptr(c.winusbHandle), uintptr(c.inPipeId))
	procWinUsb_ResetPipe.Call(uintptr(c.winusbHandle), uintptr(c.outPipeId))

	c.Drain()
}

func (c *USBConn) Drain() {
	var drainTimeout uint32 = 10
	procWinUsb_SetPipePolicy.Call(uintptr(c.winusbHandle), uintptr(c.inPipeId), PIPE_TRANSFER_TIMEOUT, 4, uintptr(unsafe.Pointer(&drainTimeout)))

	event, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return
	}
	defer windows.CloseHandle(event)

	trash := make([]byte, 4096)
	for {
		var overlapped windows.Overlapped
		overlapped.HEvent = event

		var bytesRead uint32
		r1, _, _ := procWinUsb_ReadPipe.Call(
			uintptr(c.winusbHandle),
			uintptr(c.inPipeId),
			uintptr(unsafe.Pointer(&trash[0])),
			uintptr(len(trash)),
			uintptr(unsafe.Pointer(&bytesRead)),
			uintptr(unsafe.Pointer(&overlapped)),
		)
		if r1 == 0 {
			var transferred uint32
			rGet, _, _ := procWinUsb_GetOverlappedResult.Call(
				uintptr(c.winusbHandle),
				uintptr(unsafe.Pointer(&overlapped)),
				uintptr(unsafe.Pointer(&transferred)),
				1,
			)
			if rGet == 0 {
				break
			}
		}
	}

	var normalTimeout uint32 = 3000
	procWinUsb_SetPipePolicy.Call(uintptr(c.winusbHandle), uintptr(c.inPipeId), PIPE_TRANSFER_TIMEOUT, 4, uintptr(unsafe.Pointer(&normalTimeout)))
}

func (c *USBConn) Read(p []byte) (int, error) {
	if c.closed.Load() {
		return 0, io.ErrClosedPipe
	}

	event, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return 0, fmt.Errorf("CreateEvent failed: %w", err)
	}
	defer windows.CloseHandle(event)

	var overlapped windows.Overlapped
	overlapped.HEvent = event

	var bytesRead uint32
	r1, _, err := procWinUsb_ReadPipe.Call(
		uintptr(c.winusbHandle),
		uintptr(c.inPipeId),
		uintptr(unsafe.Pointer(&p[0])),
		uintptr(len(p)),
		uintptr(unsafe.Pointer(&bytesRead)),
		uintptr(unsafe.Pointer(&overlapped)),
	)

	if r1 == 0 {
		if errors.Is(err, windows.ERROR_IO_PENDING) {
			var transferred uint32
			rGet, _, errGet := procWinUsb_GetOverlappedResult.Call(
				uintptr(c.winusbHandle),
				uintptr(unsafe.Pointer(&overlapped)),
				uintptr(unsafe.Pointer(&transferred)),
				1,
			)
			if rGet == 0 {
				if errors.Is(errGet, windows.ERROR_SEM_TIMEOUT) {
					return 0, errors.New("read timeout")
				}
				return 0, fmt.Errorf("GetOverlappedResult read error: %w", errGet)
			}
			return int(transferred), nil
		}
		if errors.Is(err, windows.ERROR_SEM_TIMEOUT) {
			return 0, errors.New("read timeout")
		}
		return 0, fmt.Errorf("WinUsb_ReadPipe error: %w", err)
	}

	return int(bytesRead), nil
}

func (c *USBConn) Write(p []byte) (int, error) {
	if c.closed.Load() {
		return 0, io.ErrClosedPipe
	}

	event, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return 0, fmt.Errorf("CreateEvent failed: %w", err)
	}
	defer windows.CloseHandle(event)

	var overlapped windows.Overlapped
	overlapped.HEvent = event

	var bytesWritten uint32
	r1, _, err := procWinUsb_WritePipe.Call(
		uintptr(c.winusbHandle),
		uintptr(c.outPipeId),
		uintptr(unsafe.Pointer(&p[0])),
		uintptr(len(p)),
		uintptr(unsafe.Pointer(&bytesWritten)),
		uintptr(unsafe.Pointer(&overlapped)),
	)

	if r1 == 0 {
		if errors.Is(err, windows.ERROR_IO_PENDING) {
			var transferred uint32
			rGet, _, errGet := procWinUsb_GetOverlappedResult.Call(
				uintptr(c.winusbHandle),
				uintptr(unsafe.Pointer(&overlapped)),
				uintptr(unsafe.Pointer(&transferred)),
				1,
			)
			if rGet == 0 {
				if errors.Is(errGet, windows.ERROR_SEM_TIMEOUT) {
					return 0, errors.New("write timeout")
				}
				return 0, fmt.Errorf("GetOverlappedResult write error: %w", errGet)
			}
			return int(transferred), nil
		}
		if errors.Is(err, windows.ERROR_SEM_TIMEOUT) {
			return 0, errors.New("write timeout")
		}
		return 0, fmt.Errorf("WinUsb_WritePipe error: %w", err)
	}

	return int(bytesWritten), nil
}

func (c *USBConn) Close() error {
	var err error
	c.closeOnce.Do(func() {
		c.closed.Store(true)

		procWinUsb_AbortPipe.Call(uintptr(c.winusbHandle), uintptr(c.inPipeId))
		procWinUsb_AbortPipe.Call(uintptr(c.winusbHandle), uintptr(c.outPipeId))
		procCancelIoEx.Call(uintptr(c.fileHandle), 0)

		if procWinUsb_FlushPipe.Find() == nil {
			procWinUsb_FlushPipe.Call(uintptr(c.winusbHandle), uintptr(c.outPipeId))
		}

		procWinUsb_ResetPipe.Call(uintptr(c.winusbHandle), uintptr(c.inPipeId))
		procWinUsb_ResetPipe.Call(uintptr(c.winusbHandle), uintptr(c.outPipeId))

		_, _, _ = procWinUsb_Free.Call(uintptr(c.winusbHandle))
		err = windows.CloseHandle(c.fileHandle)
	})
	return err
}

func (c *USBConn) CheckConnection() bool {
	if c.closed.Load() {
		return false
	}
	var pipeInfo winusbPipeInformation
	r1, _, _ := procWinUsb_QueryPipe.Call(
		uintptr(c.winusbHandle),
		0,
		uintptr(0),
		uintptr(unsafe.Pointer(&pipeInfo)),
	)
	return r1 != 0
}

func enumerateAdbDevicePaths() ([]string, error) {
	devInfoSet, _, err := procSetupDiGetClassDevsW.Call(
		uintptr(unsafe.Pointer(&adbInterfaceGUID)),
		0,
		0,
		uintptr(DIGCF_PRESENT|DIGCF_DEVICEINTERFACE),
	)
	if windows.Handle(devInfoSet) == windows.InvalidHandle {
		return nil, fmt.Errorf("SetupDiGetClassDevs failed: %w", err)
	}
	defer procSetupDiDestroyDeviceInfoList.Call(devInfoSet)

	var paths []string
	var ifData spDeviceInterfaceData
	ifData.cbSize = uint32(unsafe.Sizeof(ifData))

	for idx := uint32(0); ; idx++ {
		r1, _, _ := procSetupDiEnumDeviceInterfaces.Call(
			devInfoSet,
			0,
			uintptr(unsafe.Pointer(&adbInterfaceGUID)),
			uintptr(idx),
			uintptr(unsafe.Pointer(&ifData)),
		)
		if r1 == 0 {
			break
		}

		var reqSize uint32
		procSetupDiGetDeviceInterfaceDetailW.Call(
			devInfoSet,
			uintptr(unsafe.Pointer(&ifData)),
			0,
			0,
			uintptr(unsafe.Pointer(&reqSize)),
			0,
		)
		if reqSize == 0 {
			continue
		}

		detailBuf := make([]byte, reqSize)
		cbSize := 6
		if unsafe.Sizeof(uintptr(0)) == 8 {
			cbSize = 8
		}
		*(*uint32)(unsafe.Pointer(&detailBuf[0])) = uint32(cbSize)

		rDetail, _, _ := procSetupDiGetDeviceInterfaceDetailW.Call(
			devInfoSet,
			uintptr(unsafe.Pointer(&ifData)),
			uintptr(unsafe.Pointer(&detailBuf[0])),
			uintptr(reqSize),
			0,
			0,
		)
		if rDetail != 0 {
			pathPtr := (*uint16)(unsafe.Pointer(&detailBuf[4]))
			devicePath := windows.UTF16PtrToString(pathPtr)
			paths = append(paths, devicePath)
		}
	}

	return paths, nil
}
