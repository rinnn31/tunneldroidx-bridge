package device

import (
	"encoding/binary"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
)

const (
	A_CNXN = 0x4e584e43
	A_AUTH = 0x48545541
	A_OPEN = 0x4e45504f
	A_OKAY = 0x59414b4f
	A_WRTE = 0x45545257
	A_CLSE = 0x45534c43

	MaxDataLength = 4096
)

type ADBStatus string

const (
	StatusAuthorized   ADBStatus = "device"
	StatusUnauthorized ADBStatus = "unauthorized"
)

type ConnectADBResult struct {
	IsADB  bool
	Status ADBStatus
}

func CreateADBConnect(rw io.ReadWriter) (*ConnectADBResult, error) {
	features := "host::"
	systemIdentity := []byte(features)

	var checksum uint32
	for _, b := range systemIdentity {
		checksum += uint32(b)
	}

	header := make([]byte, 24)
	binary.LittleEndian.PutUint32(header[0:4], A_CNXN)
	binary.LittleEndian.PutUint32(header[4:8], 0x01000000)
	binary.LittleEndian.PutUint32(header[8:12], MaxDataLength)
	binary.LittleEndian.PutUint32(header[12:16], uint32(len(systemIdentity)))
	binary.LittleEndian.PutUint32(header[16:20], checksum)
	binary.LittleEndian.PutUint32(header[20:24], A_CNXN^0xFFFFFFFF)

	if _, err := rw.Write(header); err != nil {
		return nil, fmt.Errorf("cannot write CNXN header: %v", err)
	}

	if len(systemIdentity) > 0 {
		if _, err := rw.Write(systemIdentity); err != nil {
			return nil, fmt.Errorf("cannot write CNXN payload: %v", err)
		}
	}

	respHeader := make([]byte, 24)
	if _, err := io.ReadFull(rw, respHeader); err != nil {
		return &ConnectADBResult{IsADB: false}, err
	}

	cmd := binary.LittleEndian.Uint32(respHeader[0:4])
	dataLen := binary.LittleEndian.Uint32(respHeader[12:16])
	magic := binary.LittleEndian.Uint32(respHeader[20:24])

	if magic != (cmd ^ 0xFFFFFFFF) {
		return &ConnectADBResult{IsADB: false}, nil
	}

	if dataLen > 0 {
		payloadBuf := make([]byte, dataLen)
		if _, err := io.ReadFull(rw, payloadBuf); err != nil {
			return &ConnectADBResult{IsADB: false}, fmt.Errorf("failed to read payload: %w", err)
		}
	}

	switch cmd {
	case A_CNXN:
		return &ConnectADBResult{
			IsADB:  true,
			Status: StatusAuthorized,
		}, nil

	case A_AUTH:
		return &ConnectADBResult{
			IsADB:  true,
			Status: StatusUnauthorized,
		}, nil

	default:
		return &ConnectADBResult{IsADB: false}, nil
	}
}

var streamCounter uint32

func ExecShell(rw io.ReadWriter, command string) (string, error) {
	localID := atomic.AddUint32(&streamCounter, 1)
	servicePayload := fmt.Appendf(nil, "shell:%s", command)

	openHdr := make([]byte, 24)
	binary.LittleEndian.PutUint32(openHdr[0:4], A_OPEN)
	binary.LittleEndian.PutUint32(openHdr[4:8], localID)
	binary.LittleEndian.PutUint32(openHdr[8:12], 0)
	binary.LittleEndian.PutUint32(openHdr[12:16], uint32(len(servicePayload)))
	binary.LittleEndian.PutUint32(openHdr[16:20], adbChecksum(servicePayload))
	binary.LittleEndian.PutUint32(openHdr[20:24], A_OPEN^0xFFFFFFFF)

	if _, err := rw.Write(openHdr); err != nil {
		return "", fmt.Errorf("error sending OPEN header: %w", err)
	}
	if _, err := rw.Write(servicePayload); err != nil {
		return "", fmt.Errorf("error sending OPEN payload: %w", err)
	}

	var remoteID uint32
	var output strings.Builder

	for {
		hdr := make([]byte, 24)
		if _, err := io.ReadFull(rw, hdr); err != nil {
			return output.String(), fmt.Errorf("error reading packet header: %w", err)
		}

		cmd := binary.LittleEndian.Uint32(hdr[0:4])
		arg0 := binary.LittleEndian.Uint32(hdr[4:8])
		arg1 := binary.LittleEndian.Uint32(hdr[8:12])
		dataLen := binary.LittleEndian.Uint32(hdr[12:16])

		var payload []byte
		if dataLen > 0 {
			payload = make([]byte, dataLen)
			if _, err := io.ReadFull(rw, payload); err != nil {
				return output.String(), fmt.Errorf("error reading packet payload: %w", err)
			}
		}

		switch cmd {
		case A_OKAY:
			if arg1 != localID {
				continue
			}
			remoteID = arg0

		case A_WRTE:
			if arg1 != localID {
				continue
			}

			output.Write(payload)

			ackHdr := make([]byte, 24)
			binary.LittleEndian.PutUint32(ackHdr[0:4], A_OKAY)
			binary.LittleEndian.PutUint32(ackHdr[4:8], localID)
			binary.LittleEndian.PutUint32(ackHdr[8:12], remoteID)
			binary.LittleEndian.PutUint32(ackHdr[20:24], A_OKAY^0xFFFFFFFF)
			if _, err := rw.Write(ackHdr); err != nil {
				return output.String(), fmt.Errorf("error sending ACK: %w", err)
			}

		case A_CLSE:
			if arg1 != localID {
				continue
			}

			closeHdr := make([]byte, 24)
			binary.LittleEndian.PutUint32(closeHdr[0:4], A_CLSE)
			binary.LittleEndian.PutUint32(closeHdr[4:8], localID)
			binary.LittleEndian.PutUint32(closeHdr[8:12], remoteID)
			binary.LittleEndian.PutUint32(closeHdr[20:24], A_CLSE^0xFFFFFFFF)
			_, _ = rw.Write(closeHdr)

			return output.String(), nil

		default:
		}
	}
}

func adbChecksum(data []byte) uint32 {
	var sum uint32
	for _, b := range data {
		sum += uint32(b)
	}
	return sum
}
