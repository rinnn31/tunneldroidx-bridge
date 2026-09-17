package device

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"time"

	"tunnel-droid-x-worker/internal/pool"
)

func CheckAdbOnTCP(addr string, timeout time.Duration) (bool, error) {
	conn, err := net.DialTimeout("tcp", addr, timeout)
	if err != nil {
		return false, err
	}
	defer conn.Close()

	_ = conn.SetDeadline(time.Now().Add(timeout))

	res, err := CreateADBConnect(conn)
	if err != nil {
		return false, err
	}

	if res.IsADB && res.Status == StatusAuthorized {
		return true, nil
	}

	return false, nil
}

func ScanAdbOnTCP(startAddr, endAddr string, timeout time.Duration) ([]string, error) {
	startIPStr, portStr1, err := splitHostPort(startAddr, "5555")
	if err != nil {
		return nil, err
	}

	endIPStr, portStr2, err := splitHostPort(endAddr, portStr1)
	if err != nil {
		return nil, err
	}
	if portStr1 != portStr2 {
		return nil, fmt.Errorf("startAddr and endAddr must have the same port or no port specified")
	}

	startIP := net.ParseIP(startIPStr).To4()
	endIP := net.ParseIP(endIPStr).To4()

	if startIP == nil || endIP == nil {
		return nil, fmt.Errorf("invalid IPv4 address in startAddr or endAddr")
	}

	startUint := binary.BigEndian.Uint32(startIP)
	endUint := binary.BigEndian.Uint32(endIP)

	if startUint > endUint {
		return nil, fmt.Errorf("startAddr must be less than or equal to endAddr")
	}

	var targets []string
	for cur := startUint; cur <= endUint; cur++ {
		ip := make(net.IP, 4)
		binary.BigEndian.PutUint32(ip, cur)
		targets = append(targets, fmt.Sprintf("%s:%s", ip.String(), portStr1))
	}

	results := pool.Map(
		context.Background(),
		targets,
		64,
		func(ctx context.Context, addr string) (bool, error) {
			return CheckAdbOnTCP(addr, timeout)
		},
	)

	var found []string
	for _, res := range results {
		if res.Err == nil && res.Value {
			found = append(found, targets[res.Index])
		}
	}
	return found, nil
}

func splitHostPort(addr, defaultPort string) (string, string, error) {
	host, port, err := net.SplitHostPort(addr)
	if err == nil {
		return host, port, nil
	}

	ip := net.ParseIP(addr)
	if ip != nil {
		return addr, defaultPort, nil
	}

	return "", "", fmt.Errorf("invalid address: %s", addr)
}

func CheckTCPConnection(conn net.Conn) bool {
	if conn == nil {
		return false
	}

	_ = conn.SetReadDeadline(time.Now().Add(1 * time.Millisecond))
	defer conn.SetReadDeadline(time.Time{})

	var buf [1]byte
	_, err := conn.Read(buf[:])

	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}

	if err == nil {
		return true
	}

	return false
}
