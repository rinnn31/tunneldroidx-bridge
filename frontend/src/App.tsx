import { useEffect, useRef, useState } from "react";
import { Toast } from "primereact/toast";
import { Button } from "primereact/button";

import { api, onAgentStatus, onDeviceStateChanged } from "./api";
import type { AgentStatus, DeviceInfo, DeviceState, WorkerConfig } from "./types";
import ControlPanel from "./components/ControlPanel";
import DeviceTable from "./components/DeviceTable";
import LogsPanel from "./components/LogsPanel";

const DEFAULT_CONFIG: WorkerConfig = {
    hubHost: "",
    hubPort: 0,
    relayHost: "",
    relayPort: 0,
    tunnelTls: false,
    tunnelCertFile: "",
    tunnelKeyFile: "",
    advertiseHost: "",
    workerName: "",
    connectionMode: "usb",
    tcpipStartAddress: "",
    tcpipEndAddress: "",
    tcpipPort: "5555",
    deviceId: "",
};

export default function App() {
    const toast = useRef<Toast>(null);

    const [activeTab, setActiveTab] = useState<"devices" | "logs">("devices");
    const [config, setConfig] = useState<WorkerConfig>(DEFAULT_CONFIG);
    const [agentStatus, setAgentStatus] = useState<AgentStatus>("idle");
    const [scannedDevices, setScannedDevices] = useState<DeviceInfo[]>([]);
    const [selectedSerials, setSelectedSerials] = useState<Set<string>>(new Set());
    const [deviceStates, setDeviceStates] = useState<DeviceState[]>([]);

    useEffect(() => {
        const handleContextMenu = (e: MouseEvent) => {
            e.preventDefault();
        };

        window.addEventListener("contextmenu", handleContextMenu);
        return () => window.removeEventListener("contextmenu", handleContextMenu);
    }, []);

    useEffect(() => {
        api.getConfig().then((cfg) => setConfig({ ...DEFAULT_CONFIG, ...cfg }));
    }, []);

    useEffect(() => {
        const offAgent = onAgentStatus((status) => {
            setAgentStatus(status);
            if (status === "connected") {
                toast.current?.show({ severity: "success", summary: "Đã kết nối", detail: "Worker đã được duyệt và kết nối tới Hub." });
            } else if (status === "pending") {
                toast.current?.show({ severity: "warn", summary: "Chờ duyệt", detail: "Worker đang chờ Hub duyệt thủ công." });
            } else if (status === "rejected") {
                setDeviceStates([]);
                toast.current?.show({ severity: "error", summary: "Bị từ chối", detail: "Hub đã từ chối kết nối từ Worker này." });
            } else if (status === "disconnected") {
                toast.current?.show({ severity: "warn", summary: "Mất kết nối", detail: "Đang thử kết nối lại tới Hub..." });
            } else if (status === "idle") {
                setDeviceStates([]);
            }
        });

        const offDevices = onDeviceStateChanged((incoming) => {
            setDeviceStates((prev) => {
                const next = [...prev];
                const index = next.findIndex((s) => s.serialNumber === incoming.serialNumber);
                if (index >= 0) {
                    next[index] = {
                        ...next[index],
                        ...(incoming.status !== undefined ? { status: incoming.status } : {}),
                        ...(incoming.sessionToken !== undefined ? { sessionToken: incoming.sessionToken } : {}),
                        ...(incoming.tokenExpiry !== undefined ? { tokenExpiry: incoming.tokenExpiry } : {}),
                    };
                } else {
                    next.push({
                        serialNumber: incoming.serialNumber,
                        status: incoming.status ?? "online",
                        sessionToken: incoming.sessionToken ?? "",
                        tokenExpiry: incoming.tokenExpiry ?? "",
                    });
                }
                return next;
            });
        });

        return () => {
            offAgent();
            offDevices();
        };
    }, []);

    const isRunning =
        agentStatus === "connecting" ||
        agentStatus === "pending" ||
        agentStatus === "connected" ||
        agentStatus === "disconnected";

    const startDisabled =
        agentStatus === "connecting" ||
        agentStatus === "pending" ||
        selectedSerials.size === 0 ||
        !config.deviceId ||
        !config.relayHost ||
        !config.relayPort ||
        !config.hubHost ||
        !config.hubPort ||
        (config.tunnelTls && (!config.tunnelCertFile.trim() || !config.tunnelKeyFile.trim()));

    const handleStart = async () => {
        const devices = scannedDevices.filter((d) => selectedSerials.has(d.serialNumber));
        setDeviceStates(
            devices.map((d) => ({
                serialNumber: d.serialNumber,
                status: "online",
                sessionToken: "",
                tokenExpiry: "",
            }))
        );
        const ret = await api.startWorker(config, devices);
        if (ret) {
            toast.current?.show({ severity: "success", summary: "Đã khởi động", detail: "Worker đã khởi động thành công." });
        } else {
            setDeviceStates([]);
            toast.current?.show({ severity: "error", summary: "Lỗi", detail: "Không thể khởi động Worker" });
        }
    };

    const handleStop = async () => {
        await api.stopWorker();
        setDeviceStates([]);
    };

    const agentStatusStyles: Record<AgentStatus, { color: string; text: string }> = {
        idle: {
            color: "bg-slate-400",
            text: "Chưa chạy",
        },
        connecting: {
            color: "bg-amber-500",
            text: "Đang kết nối...",
        },
        pending: {
            color: "bg-amber-500",
            text: "Chờ Hub duyệt",
        },
        connected: {
            color: "bg-emerald-500 shadow-[0_0_8px_rgba(16,185,129,0.5)]",
            text: "Đã kết nối Hub",
        },
        rejected: {
            color: "bg-rose-600",
            text: "Bị Hub từ chối",
        },
        disconnected: {
            color: "bg-rose-500",
            text: "Mất kết nối Hub",
        },
    };

    return (
        <div className="flex h-screen w-screen bg-slate-50 text-slate-800 font-sans overflow-hidden">
            <Toast ref={toast} position="top-right" pt={{
                text: { className: 'text-sm' },
            }} />

            <aside className="w-70 shrink-0 bg-[#0B1121] text-slate-400 flex flex-col z-20 shadow-2xl">
                <div className="h-18 flex items-center px-6 border-b border-slate-800/60">
                    <div className="flex items-center justify-center w-9 h-9 rounded-xl bg-blue-600 shadow-lg shadow-blue-600/20 text-white mr-3">
                        <i className="pi pi-box text-base"></i>
                    </div>
                    <span className="text-white font-extrabold text-lg tracking-wide">TunnelDroidX</span>
                </div>

                <div className="flex-1 overflow-y-auto py-8 px-4 flex flex-col gap-2">

                    <button
                        onClick={() => setActiveTab("devices")}
                        className={`flex items-center gap-3 px-4 py-3.5 rounded-xl font-bold transition-all duration-200 ${activeTab === 'devices' ? 'bg-blue-600/15 text-blue-400' : 'hover:bg-slate-800/50 hover:text-slate-200'}`}
                    >
                        <i className="pi pi-server text-lg"></i> Thiết bị & Cấu hình
                    </button>

                    <button
                        onClick={() => setActiveTab("logs")}
                        className={`flex items-center gap-3 px-4 py-3.5 rounded-xl font-bold transition-all duration-200 ${activeTab === 'logs' ? 'bg-blue-600/15 text-blue-400' : 'hover:bg-slate-800/50 hover:text-slate-200'}`}
                    >
                        <i className="pi pi-code text-lg"></i> Nhật ký hệ thống
                    </button>
                </div>

                <div className="p-5 border-t border-slate-800/60 bg-slate-900/30">
                    <div className="mb-4 flex items-center gap-4 rounded-xl bg-slate-950/80 p-3.5 border border-slate-800 shadow-inner">
                        <div className="relative flex h-3.5 w-3.5">
                            {(agentStatus === "connected" || agentStatus === "pending") && (
                                <span className="animate-ping absolute inline-flex h-full w-full rounded-full bg-emerald-400 opacity-75"></span>
                            )}
                            <span className={`relative inline-flex rounded-full h-3.5 w-3.5 ${agentStatusStyles[agentStatus].color}`}></span>
                        </div>
                        <div className="flex flex-col">
                            <span className="text-[11px] text-slate-500 font-bold uppercase tracking-wider">Trạng thái</span>
                            <span className="text-sm text-white font-bold">
                                {agentStatusStyles[agentStatus].text}
                            </span>
                        </div>
                    </div>

                    <Button
                        pt={{
                            label: { className: "text-sm" }
                        }}
                        label={agentStatus === 'connecting' ? 'Đang kết nối...' : isRunning ? 'Ngắt kết nối' : 'Khởi động Worker'}
                        icon={agentStatus === 'connecting' ? 'pi pi-spin pi-spinner' : isRunning ? 'pi pi-power-off' : 'pi pi-play'}
                        disabled={agentStatus === 'connecting' || (!isRunning && startDisabled)}
                        onClick={isRunning ? handleStop : handleStart}
                        className="w-full py-3.5 text-[15px] shadow-lg"
                    />
                </div>
            </aside>

            <div className="flex-1 flex flex-col h-full overflow-hidden bg-slate-50/50 relative">
                <header className="h-18 bg-white/70 backdrop-blur-xl border-b border-slate-200/80 flex items-center px-8 justify-between shrink-0 z-10 shadow-[0_4px_20px_-15px_rgba(0,0,0,0.05)]">
                    <div className="flex items-center gap-3 text-sm text-slate-400 font-semibold">
                        <i className="pi pi-home"></i>
                        <span>/</span>
                        <span className="text-blue-700 font-bold">{activeTab === 'devices' ? 'Thiết bị & Cấu hình' : 'Nhật ký hệ thống'}</span>
                    </div>
                </header>

                <main className="flex-1 overflow-y-auto p-6 lg:p-8">
                    <div className={activeTab === "devices" ? "flex flex-col h-full gap-6" : "hidden"}>
                        <ControlPanel
                            config={config}
                            setConfig={setConfig}
                            isRunning={isRunning}
                            scannedDevices={scannedDevices}
                            setScannedDevices={setScannedDevices}
                            selectedSerials={selectedSerials}
                            setSelectedSerials={setSelectedSerials}
                            toast={toast}
                        />
                        <DeviceTable
                            agentStatus={agentStatus}
                            isRunning={isRunning}
                            scannedDevices={scannedDevices}
                            deviceStates={deviceStates}
                            selectedSerials={selectedSerials}
                            setSelectedSerials={setSelectedSerials}
                            toast={toast}
                        />
                        <div className="min-h-1" />
                    </div>
                    <div className={activeTab === "logs" ? "flex flex-col h-full gap-6" : "hidden"}>
                        <LogsPanel />
                    </div>
                </main>
            </div>
        </div>
    );
}