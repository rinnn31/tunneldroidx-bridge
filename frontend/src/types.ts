export type ConnectionType = "USB" | "TCP/IP";

export interface DeviceInfo {
  serialNumber: string;
  androidVersion: string;
  deviceModel: string;
  deviceName: string;
  connectionType: ConnectionType;
  connectionAddress: string;
}

export type DeviceStatus = "online" | "offline" | "busy";

export interface DeviceState {
  serialNumber: string;
  status: DeviceStatus;
  sessionToken: string;
  tokenExpiry: string;
}

export type ScanMode = "usb" | "tcpip";

export interface WorkerConfig {
  hubHost: string;
  hubPort: number;
  relayHost: string;
  relayPort: number;
  tunnelTls: boolean;
  tunnelCertFile: string;
  tunnelKeyFile: string;
  advertiseHost: string;
  workerName: string;
  connectionMode: ScanMode;
  tcpipStartAddress: string;
  tcpipEndAddress: string;
  tcpipPort: string;
  deviceId: string;
}

export type AgentStatus =
  | "idle"
  | "connecting"
  | "pending"
  | "connected"
  | "rejected"
  | "disconnected";