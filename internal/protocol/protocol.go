package protocol

import (
	"encoding/json"

	"github.com/google/uuid"
)

const (
	// Worker -> Hub
	TypeHello              = "hello"
	TypeSyncDevices        = "sync_devices"
	TypeDeviceStateChanged = "device_state_changed"
	TypeTunnelOpened       = "tunnel_opened"
	TypeTunnelClosed       = "tunnel_closed"
	TypeTokenExpired       = "token_expired"
	TypeAck                = "ack"
	TypeError              = "error"
	TypePong               = "pong"

	// Hub -> Worker
	TypeHelloAck             = "hello_ack"
	TypeSyncTokens           = "sync_tokens"
	TypeCreateToken          = "create_token"
	TypeUpdateToken          = "update_token"
	TypeDeleteToken          = "delete_token"
	TypeClosePhoneConnection = "close_phone_connection"
	TypePing                 = "ping"
)

const (
	WorkerStatusPending  = "pending"
	WorkerStatusApproved = "approved"
	WorkerStatusRejected = "rejected"
)

type Envelope struct {
	ID      string          `json:"id"`
	Type    string          `json:"type"`
	ReplyTo string          `json:"reply_to,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

func NewEnvelope(msgType string, replyTo string, payload any) (Envelope, error) {
	var raw json.RawMessage
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return Envelope{}, err
		}
		raw = b
	}

	return Envelope{
		ID:      uuid.NewString(),
		Type:    msgType,
		ReplyTo: replyTo,
		Payload: raw,
	}, nil
}

type HelloPayload struct {
	WorkerID      string `json:"worker_id"`
	Name          string `json:"name"`
	AdvertiseHost string `json:"advertise_host"`
	RelayPort     uint16 `json:"relay_port"`
	RelayTLS      bool   `json:"relay_tls,omitempty"`
	Version       string `json:"version"`
	Timestamp     int64  `json:"timestamp"`
}

type HelloAckPayload struct {
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
}

type DeviceSyncItem struct {
	SerialNumber      string `json:"serial"`
	AndroidVersion    string `json:"android_version"`
	DeviceModel       string `json:"model"`
	DeviceName        string `json:"name,omitempty"`
	ConnectionType    string `json:"connection_type"`
	ConnectionAddress string `json:"connection_address"`
	Status            string `json:"status"`
}

type SyncDevicesPayload struct {
	Devices []DeviceSyncItem `json:"devices"`
}

type DeviceStateChangedPayload struct {
	Serial string `json:"serial"`
	Status string `json:"status"`
}

type TunnelEventPayload struct {
	Serial     string `json:"serial"`
	ClientAddr string `json:"client_addr"`
}

type TokenExpiredPayload struct {
	Serial string `json:"serial"`
}

type TokenPayload struct {
	Serial string `json:"serial"`
	Token  string `json:"token,omitempty"`
	Expiry int64  `json:"expiry,omitempty"`
}

type SyncTokensPayload struct {
	Tokens []TokenPayload `json:"tokens"`
}

type ClosePhoneConnectionPayload struct {
	Serial string `json:"serial"`
}

type ErrorPayload struct {
	Code    string `json:"code,omitempty"`
	Message string `json:"message"`
}
