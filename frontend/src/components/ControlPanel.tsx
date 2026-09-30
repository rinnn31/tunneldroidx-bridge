import { Dispatch, RefObject, SetStateAction, useEffect, useMemo, useRef, useState } from "react";
import { Button } from "primereact/button";
import { InputText } from "primereact/inputtext";
import { SelectButton } from "primereact/selectbutton";
import { Toast } from "primereact/toast";

import { api } from "../api";
import type { DeviceInfo, ScanMode, WorkerConfig } from "../types";

interface Props {
    config: WorkerConfig;
    setConfig: Dispatch<SetStateAction<WorkerConfig>>;
    isRunning: boolean;
    scannedDevices: DeviceInfo[];
    setScannedDevices: Dispatch<SetStateAction<DeviceInfo[]>>;
    selectedSerials: Set<string>;
    setSelectedSerials: Dispatch<SetStateAction<Set<string>>>;
    toast: RefObject<Toast | null>;
}

const SCAN_MODE_OPTIONS: { label: string; value: ScanMode }[] = [
    { label: "Quét qua USB", value: "usb" },
    { label: "Quét qua TCP/IP", value: "tcpip" },
];

function debounce<T extends (...args: any[]) => void>(callback: T, delay: number) {
    let timeout: ReturnType<typeof setTimeout> | undefined;
    const debounced = ((...args: Parameters<T>) => {
        if (timeout) clearTimeout(timeout);
        timeout = setTimeout(() => callback(...args), delay);
    }) as T & { cancel: () => void };
    debounced.cancel = () => {
        if (timeout) clearTimeout(timeout);
        timeout = undefined;
    };
    return debounced;
}

function splitAddr(addr: string): [string, string] {
    const idx = addr.lastIndexOf(":");
    if (idx === -1) return [addr, ""];
    return [addr.slice(0, idx), addr.slice(idx + 1)];
}

export default function ControlPanel({
    config, setConfig, isRunning,
    scannedDevices, setScannedDevices,
    setSelectedSerials, toast,
}: Props) {
    const [hubHost, setHubHost] = useState("");
    const [hubPort, setHubPort] = useState("");
    const [relayHost, setRelayHost] = useState("");
    const [relayPort, setRelayPort] = useState("");
    const [scanMode, setScanMode] = useState<ScanMode>("usb");
    const [tcpStart, setTcpStart] = useState("");
    const [tcpEnd, setTcpEnd] = useState("");
    const [tcpPort, setTcpPort] = useState("5555");
    const [scanning, setScanning] = useState(false);
    const [deviceId, setDeviceId] = useState("");

    const initialized = useRef(false);

    useEffect(() => {
        if (initialized.current) return;

        setHubHost(config.hubHost);
        setHubPort(config.hubPort.toString());
        setRelayHost(config.relayHost);
        setRelayPort(config.relayPort.toString());
        setScanMode(config.connectionMode || "usb");
        setTcpStart(config.tcpipStartAddress);
        setTcpEnd(config.tcpipEndAddress);
        setTcpPort(config.tcpipPort || "5555");
        setDeviceId(config.deviceId || "");

        initialized.current = true;
    }, [config]);

    const debouncedSave = useMemo(
        () => debounce((next: WorkerConfig) => {
            setConfig(next);
            api.saveConfig(next).catch(() => {
                toast.current?.show({ severity: "error", summary: "Lỗi", detail: "Không thể lưu cấu hình." });
            });
        }, 500),
        [setConfig, toast]
    );

    useEffect(() => {
        if (!initialized.current) return;
        debouncedSave({
            hubHost: hubHost,
            hubPort: parseInt(hubPort) || 0,
            relayHost: relayHost,
            relayPort: parseInt(relayPort) || 0,
            connectionMode: scanMode,
            tcpipStartAddress: tcpStart,
            tcpipEndAddress: tcpEnd,
            tcpipPort: tcpPort,
            deviceId: deviceId,
        });
        return () => debouncedSave.cancel();
    }, [hubHost, hubPort, relayHost, relayPort, scanMode, tcpStart, tcpEnd, tcpPort, deviceId, debouncedSave]);

    const handleScan = async () => {
        setScanning(true);
        setSelectedSerials(new Set());
        try {
            const devices = scanMode === "usb" ? await api.scanUsb() : await api.scanTcp(tcpStart, tcpEnd, tcpPort);
            setScannedDevices(devices);
            toast.current?.show({ severity: devices.length ? "success" : "warn", summary: "Quét hoàn tất", detail: `Tìm thấy ${devices.length} thiết bị.` });
        } catch (err) {
            toast.current?.show({ severity: "error", summary: "Quét thất bại", detail: String(err) });
        } finally {
            setScanning(false);
        }
    };

    return (
        <div className="grid grid-cols-1 xl:grid-cols-2 gap-6 shrink-0">
            <section className="rounded-2xl border border-slate-200/80 bg-white p-6 shadow-sm flex flex-col">
                <div className="mb-6 flex items-center gap-3">
                    <div className="flex h-9 w-9 items-center justify-center rounded-lg bg-blue-50">
                        <i className="pi pi-cog text-blue-600"></i>
                    </div>
                    <div>
                        <h2 className="text-base font-bold text-slate-800">Cấu hình</h2>
                    </div>
                </div>
    
                <div className="flex flex-col gap-3 flex-1">
                    <label className="flex flex-col gap-2 text-sm font-semibold text-slate-700">
                        DeviceID
                        <InputText className="w-full p-inputtext-sm" value={deviceId} onChange={(e) => setDeviceId(e.target.value)} placeholder="Nhập mã định danh thiết bị..." disabled={isRunning}/>
                    </label>
    
                    <div className="grid grid-cols-[1fr_100px] gap-4">
                        <label className="flex flex-col gap-2 text-sm font-semibold text-slate-700">
                            Hub Address
                            <InputText className="w-full p-inputtext-sm" value={hubHost} onChange={(e) => setHubHost(e.target.value)} placeholder="hub.example.com" disabled={isRunning}/>
                        </label>
                        <label className="flex flex-col gap-2 text-sm font-semibold text-slate-700">
                            Port
                            <InputText className="w-full p-inputtext-sm" value={hubPort} onChange={(e) => setHubPort(e.target.value)} placeholder="8080" disabled={isRunning} />
                        </label>
                    </div>
    
                    <div className="grid grid-cols-[1fr_100px] gap-4">
                        <label className="flex flex-col gap-2 text-sm font-semibold text-slate-700">
                            Relay Server
                            <InputText className="w-full p-inputtext-sm" value={relayHost} onChange={(e) => setRelayHost(e.target.value)} placeholder="0.0.0.0" disabled={isRunning} />
                        </label>
                        <label className="flex flex-col gap-2 text-sm font-semibold text-slate-700">
                            Port
                            <InputText className="w-full p-inputtext-sm" value={relayPort} onChange={(e) => setRelayPort(e.target.value)} placeholder="7000" disabled={isRunning} />
                        </label>
                    </div>
                </div>
            </section>
    
            <section className="rounded-2xl border border-slate-200/80 bg-white p-6 shadow-sm flex flex-col justify-start">
                <div className="mb-6 flex items-center gap-3">
                    <div className="flex h-9 w-9 items-center justify-center rounded-lg bg-emerald-50">
                        <i className="pi pi-search text-emerald-600"></i>
                    </div>
                    <div>
                        <h2 className="text-base font-bold text-slate-800">Quét thiết bị</h2>
                    </div>
                </div>
    
                <div className="flex flex-col gap-4">
                    <SelectButton
                        className="w-full"
                        pt={{ 
                            root: { className: 'w-full flex' },
                            button: { className: 'flex-1' },
                            label: { className: 'text-sm' } 
                        }}
                        value={scanMode}
                        onChange={(e) => e.value && setScanMode(e.value)}
                        options={SCAN_MODE_OPTIONS}
                        disabled={isRunning}
                        allowEmpty={false}
                    />
    
                    {scanMode === "tcpip" && (
                        <div className="flex flex-col gap-4">
                            <div className="grid grid-cols-2 gap-4">
                                <label className="flex flex-col gap-2 text-sm font-semibold text-slate-700">
                                    IP Bắt đầu
                                    <InputText className="w-full p-inputtext-sm" value={tcpStart} onChange={(e) => setTcpStart(e.target.value)} placeholder="192.168.1.1" disabled={isRunning} />
                                </label>
                                <label className="flex flex-col gap-2 text-sm font-semibold text-slate-700">
                                    IP Kết thúc
                                    <InputText className="w-full p-inputtext-sm" value={tcpEnd} onChange={(e) => setTcpEnd(e.target.value)} placeholder="192.168.1.254" disabled={isRunning} />
                                </label>
                            </div>
                            <label className="flex flex-col gap-2 text-sm font-semibold text-slate-700">
                                Port kết nối
                                <InputText className="w-full p-inputtext-sm" value={tcpPort} onChange={(e) => setTcpPort(e.target.value)} placeholder="5555" disabled={isRunning} />
                            </label>
                        </div>
                    )}
    
                    <Button
                        className="w-full mt-2"
                        pt={{
                            label: { className: 'text-sm' },
                        }}
                        label={scanning ? "Đang quét..." : "Thực hiện quét"}
                        icon={scanning ? "pi pi-spin pi-spinner" : "pi pi-search"}
                        onClick={handleScan}
                        disabled={scanning || isRunning}
                    />
                </div>
            </section>
        </div>
    );
}