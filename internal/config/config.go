package config

import (
	"encoding/json"
	"fmt"
	"os"
)

type Config struct {
	RelayBindHost  string `json:"relayHost"`
	RelayBindPort  uint16 `json:"relayPort"`
	TunnelTLS      bool   `json:"tunnelTls"`
	TunnelCertFile string `json:"tunnelCertFile"`
	TunnelKeyFile  string `json:"tunnelKeyFile"`
	AdvertiseHost  string `json:"advertiseHost"`
	WorkerName     string `json:"workerName"`
	HubServerHost  string `json:"hubHost"`
	HubServerPort  uint16 `json:"hubPort"`

	ConnectionMode string `json:"connectionMode"`
	TCPIPStartAddr string `json:"tcpipStartAddress"`
	TCPIPEndAddr   string `json:"tcpipEndAddress"`
	TCPIPPort      string `json:"tcpipPort"`

	DeviceID string `json:"deviceId"`
}

const (
	configFilePath = "config.json"
)

func LoadConfig() (*Config, error) {
	file, err := os.Open(configFilePath)
	if err != nil {
		return nil, fmt.Errorf("failed to open config file: %v", err)
	}
	defer file.Close()

	var config Config
	decoder := json.NewDecoder(file)
	if err := decoder.Decode(&config); err != nil {
		return nil, fmt.Errorf("failed to decode config file: %v", err)
	}

	if config.TCPIPPort == "" {
		config.TCPIPPort = "5555"
	}

	return &config, nil
}

func SaveConfig(config *Config) error {
	file, err := os.Create(configFilePath)
	if err != nil {
		return fmt.Errorf("failed to create config file: %v", err)
	}

	defer file.Close()
	encoder := json.NewEncoder(file)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(config); err != nil {
		return fmt.Errorf("failed to encode config file: %v", err)
	}

	return nil
}

func DefaultConfig() *Config {
	return &Config{
		RelayBindHost:  "",
		AdvertiseHost:  "",
		WorkerName:     "",
		HubServerHost:  "",
		ConnectionMode: "usb",
		TCPIPStartAddr: "",
		TCPIPEndAddr:   "",
		TCPIPPort:      "5555",
		DeviceID:       "",
	}
}
