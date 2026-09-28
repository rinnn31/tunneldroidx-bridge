package config

import (
	"encoding/json"
	"fmt"
	"os"
)

type Config struct {
	RelayBindAddr string `json:"relay_address"`
	HubServerAddr string `json:"hub_address"`

	ConnectionMode string `json:"connection_mode"`
	TCPIPStartAddr string `json:"tcpip_start_address"`
	TCPIPEndAddr   string `json:"tcpip_end_address"`
	TCPIPPort      string `json:"tcpip_port"`

	DeviceID string `json:"device_id"`

	DebugMode bool `json:"debug_mode"`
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
		RelayBindAddr:  "",
		HubServerAddr:  "",
		ConnectionMode: "usb",
		TCPIPStartAddr: "",
		TCPIPEndAddr:   "",
		TCPIPPort:      "",
		DeviceID:       "",
		DebugMode:      false,
	}
}
