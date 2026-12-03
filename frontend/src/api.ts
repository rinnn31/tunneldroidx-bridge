
import * as WailsApp from "../wailsjs/go/main/App";
import { EventsOn } from "../wailsjs/runtime/runtime";

import type { DeviceInfo, DeviceState, WorkerConfig, AgentStatus, ScanMode, ConnectionType } from "./types";

export const api = {
    getConfig: (): Promise<WorkerConfig> => {
        return WailsApp.GetConfig().then((cfg) => ({
            ...cfg,
            connectionMode: cfg.connectionMode as ScanMode,
        }))
    },
    saveConfig: (cfg: WorkerConfig): Promise<boolean> => WailsApp.SaveConfig(cfg),
    selectTlsFile: (kind: "certificate" | "privateKey", currentPath: string): Promise<string> => WailsApp.SelectTLSFile(kind, currentPath),

    scanUsb: (): Promise<DeviceInfo[]> => {
        return WailsApp.ScanUSB().then(devices => {
            if (!devices) return [];
            return devices.map(d => ({
                ...d,
                connectionType: d.connectionType as ConnectionType
            }))
        })
    },
    scanTcp: (start: string, end: string, port: string): Promise<DeviceInfo[]> => {
        return WailsApp.ScanTCP(start, end, port).then(devices => {
            if (!devices) return [];
            return devices.map(d => ({
                ...d,
                connectionType: d.connectionType as ConnectionType
            }))
        })
    },

    startWorker: (cfg: WorkerConfig, devices: DeviceInfo[]): Promise<boolean> => WailsApp.StartWorker(cfg, devices),
    stopWorker: (): Promise<void> => WailsApp.StopWorker(),

    forceDisconnectTunnel: (serial: string): Promise<void> => WailsApp.ForceDisconnectTunnel(serial),
};

export function onDeviceStateChanged(cb: (state: DeviceState) => void): () => void {
    return EventsOn("device:state_changed", cb);
}

export function onAgentStatus(cb: (status: AgentStatus) => void): () => void {
    return EventsOn("agent:status", cb);
}

export function onLogLine(cb: (line: string) => void): () => void {
    return EventsOn("log:new", cb);
}
