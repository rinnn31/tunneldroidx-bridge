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

export default function ControlPanel({
    config, setConfig, isRunning,
    setScannedDevices,
    setSelectedSerials, toast,
}: Props) {
    const [hubHost, setHubHost] = useState("");
    const [hubPort, setHubPort] = useState("");
    const [relayHost, setRelayHost] = useState("");
    const [relayPort, setRelayPort] = useState("");
    const [tunnelTls, setTunnelTls] = useState(false);
    const [tunnelCertFile, setTunnelCertFile] = useState("");
    const [tunnelKeyFile, setTunnelKeyFile] = useState("");
    const [tlsExpanded, setTlsExpanded] = useState(false);
    const [selectingTlsFile, setSelectingTlsFile] = useState<"certificate" | "privateKey" | null>(null);
    const [advertiseHost, setAdvertiseHost] = useState("");
    const [workerName, setWorkerName] = useState("");
    const [scanMode, setScanMode] = useState<ScanMode>("usb");
    const [tcpStart, setTcpStart] = useState("");
    const [tcpEnd, setTcpEnd] = useState("");
    const [tcpPort, setTcpPort] = useState("5555");
    const [scanning, setScanning] = useState(false);
    const [deviceId, setDeviceId] = useState("");

    const syncingFromProp = useRef(false);

    useEffect(() => {
        setTlsExpanded(config.tunnelTls ?? false);
    }, [config.tunnelTls]);

    useEffect(() => {
        syncingFromProp.current = true;
        setHubHost(config.hubHost || "");
        setHubPort(config.hubPort ? config.hubPort.toString() : "");
        setRelayHost(config.relayHost || "");
        setRelayPort(config.relayPort ? config.relayPort.toString() : "");
        setTunnelTls(config.tunnelTls ?? false);
        setTunnelCertFile(config.tunnelCertFile || "");
        setTunnelKeyFile(config.tunnelKeyFile || "");
        setAdvertiseHost(config.advertiseHost || "");
        setWorkerName(config.workerName || "");
        setScanMode(config.connectionMode || "usb");
        setTcpStart(config.tcpipStartAddress || "");
        setTcpEnd(config.tcpipEndAddress || "");
        setTcpPort(config.tcpipPort || "5555");
        setDeviceId(config.deviceId || "");
    }, [config]);

    const debouncedSave = useMemo(
        () => debounce((next: WorkerConfig) => {
            setConfig(next);
            api.saveConfig(next).then((saved) => {
                if (!saved) throw new Error("Configuration save failed");
            }).catch(() => {
                toast.current?.show({ severity: "error", summary: "Lỗi", detail: "Không thể lưu cấu hình." });
            });
        }, 500),
        [setConfig, toast]
    );

    useEffect(() => {
        if (syncingFromProp.current) {
            syncingFromProp.current = false;
            return;
        }
        debouncedSave({
            hubHost,
            hubPort: parseInt(hubPort) || 0,
            relayHost,
            relayPort: parseInt(relayPort) || 0,
            tunnelTls,
            tunnelCertFile,
            tunnelKeyFile,
            advertiseHost,
            workerName,
            connectionMode: scanMode,
            tcpipStartAddress: tcpStart,
            tcpipEndAddress: tcpEnd,
            tcpipPort: tcpPort,
            deviceId,
        });
        return () => debouncedSave.cancel();
    }, [hubHost, hubPort, relayHost, relayPort, tunnelTls, tunnelCertFile, tunnelKeyFile, advertiseHost, workerName, scanMode, tcpStart, tcpEnd, tcpPort, deviceId, debouncedSave]);

    const handleSelectTlsFile = async (kind: "certificate" | "privateKey") => {
        if (isRunning || !tunnelTls || selectingTlsFile) return;
        setSelectingTlsFile(kind);
        try {
            const path = await api.selectTlsFile(kind, kind === "certificate" ? tunnelCertFile : tunnelKeyFile);
            if (path) {
                if (kind === "certificate") setTunnelCertFile(path);
                else setTunnelKeyFile(path);
            }
        } catch (err) {
            toast.current?.show({ severity: "error", summary: "Không thể chọn file", detail: String(err) });
        } finally {
            setSelectingTlsFile(null);
        }
    };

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
                    <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
                        <label className="flex flex-col gap-2 text-sm font-semibold text-slate-700">
                            Worker ID
                            <InputText className="w-full p-inputtext-sm" value={deviceId} onChange={(e) => setDeviceId(e.target.value)} placeholder="worker-01" disabled={isRunning} />
                        </label>
                        <label className="flex flex-col gap-2 text-sm font-semibold text-slate-700">
                            Tên hiển thị (tùy chọn)
                            <InputText className="w-full p-inputtext-sm" value={workerName} onChange={(e) => setWorkerName(e.target.value)} placeholder="Mặc định theo Worker ID" disabled={isRunning} />
                        </label>
                    </div>

                    <div className="grid grid-cols-[1fr_100px] gap-4">
                        <label className="flex flex-col gap-2 text-sm font-semibold text-slate-700">
                            Hub Address
                            <InputText className="w-full p-inputtext-sm" value={hubHost} onChange={(e) => setHubHost(e.target.value)} placeholder="192.168.1.10" disabled={isRunning} />
                        </label>
                        <label className="flex flex-col gap-2 text-sm font-semibold text-slate-700">
                            Port
                            <InputText className="w-full p-inputtext-sm" value={hubPort} onChange={(e) => setHubPort(e.target.value)} placeholder="8080" disabled={isRunning} />
                        </label>
                    </div>

                    <div className="grid grid-cols-[1fr_100px] gap-4">
                        <label className="flex flex-col gap-2 text-sm font-semibold text-slate-700">
                            Relay Bind Host
                            <InputText className="w-full p-inputtext-sm" value={relayHost} onChange={(e) => setRelayHost(e.target.value)} placeholder="0.0.0.0" disabled={isRunning} />
                        </label>
                        <label className="flex flex-col gap-2 text-sm font-semibold text-slate-700">
                            Port
                            <InputText className="w-full p-inputtext-sm" value={relayPort} onChange={(e) => setRelayPort(e.target.value)} placeholder="7000" disabled={isRunning} />
                        </label>
                    </div>

                    <div className="rounded-xl border border-slate-200 bg-slate-50/50">
                        <div className="flex items-center gap-4 px-4 py-3">
                            <button
                                type="button"
                                id="tls-panel-heading"
                                className="flex flex-1 items-center gap-2 rounded text-left text-sm font-semibold text-slate-700 hover:text-blue-600 focus-visible:outline-2 focus-visible:outline-blue-500 focus-visible:outline-offset-4"
                                aria-expanded={tlsExpanded}
                                aria-controls="tls-panel-content"
                                onClick={() => setTlsExpanded((expanded) => !expanded)}
                            >
                                <i className={`pi ${tlsExpanded ? "pi-chevron-down" : "pi-chevron-right"} text-xs text-slate-400`} aria-hidden="true" />
                                TLS cho tunnel
                            </button>
                            <button
                                type="button"
                                id="tunnel-tls"
                                role="switch"
                                aria-checked={tunnelTls}
                                aria-label="Bật TLS cho tunnel"
                                disabled={isRunning || selectingTlsFile !== null}
                                onClick={() => {
                                    const enabled = !tunnelTls;
                                    setTunnelTls(enabled);
                                    setTlsExpanded(enabled);
                                }}
                                className={`relative inline-flex h-5 w-9 shrink-0 items-center rounded-full p-0.5 transition-colors duration-200 ease-in-out focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-blue-500 ${tunnelTls ? "bg-blue-600 hover:bg-blue-700" : "bg-slate-300 hover:bg-slate-400"
                                    } ${isRunning || selectingTlsFile !== null ? "cursor-not-allowed opacity-50" : "cursor-pointer"
                                    }`}
                            >
                                <span
                                    aria-hidden="true"
                                    className={`pointer-events-none inline-block h-4 w-4 rounded-full bg-white shadow-xs transition-transform duration-200 ease-in-out ${tunnelTls ? "translate-x-4" : "translate-x-0"
                                        }`}
                                />
                            </button>
                        </div>
                        <div className="tls-panel-collapse" data-expanded={tlsExpanded} aria-hidden={!tlsExpanded} inert={!tlsExpanded}>
                            <div className="min-h-0 overflow-hidden">
                                <div id="tls-panel-content" role="region" aria-labelledby="tls-panel-heading" className="mx-4 flex flex-col gap-3 border-t border-slate-200 py-4">
                                    <div className="flex flex-col gap-2">
                                        <label htmlFor="tls-cert-file" className="text-sm font-semibold text-slate-700">Certificate</label>
                                        <div className="relative">
                                            <InputText id="tls-cert-file" className="w-full p-inputtext-sm pr-11!" value={tunnelCertFile} onChange={(e) => setTunnelCertFile(e.target.value)} placeholder="C:/certs/server.crt" disabled={isRunning || !tunnelTls} required={tunnelTls} spellCheck={false} />
                                            <Button type="button" icon="pi pi-folder-open" text className="absolute! right-1 top-1/2 h-8! w-8! -translate-y-1/2" aria-label="Chọn file certificate" tooltip="Chọn file certificate" tooltipOptions={{ position: "top" }} onClick={() => handleSelectTlsFile("certificate")} loading={selectingTlsFile === "certificate"} disabled={isRunning || !tunnelTls || selectingTlsFile !== null} />
                                        </div>
                                    </div>
                                    <div className="flex flex-col gap-2">
                                        <label htmlFor="tls-key-file" className="text-sm font-semibold text-slate-700">Private key</label>
                                        <div className="relative">
                                            <InputText id="tls-key-file" className="w-full p-inputtext-sm pr-11!" value={tunnelKeyFile} onChange={(e) => setTunnelKeyFile(e.target.value)} placeholder="C:/certs/server.key" disabled={isRunning || !tunnelTls} required={tunnelTls} spellCheck={false} />
                                            <Button type="button" icon="pi pi-folder-open" text className="absolute! right-1 top-1/2 h-8! w-8! -translate-y-1/2" aria-label="Chọn file private key" tooltip="Chọn file private key" tooltipOptions={{ position: "top" }} onClick={() => handleSelectTlsFile("privateKey")} loading={selectingTlsFile === "privateKey"} disabled={isRunning || !tunnelTls || selectingTlsFile !== null} />
                                        </div>
                                    </div>
                                </div>
                            </div>
                        </div>
                    </div>

                    <label className="flex flex-col gap-2 text-sm font-semibold text-slate-700">
                        Advertise Host (tùy chọn)
                        <InputText className="w-full p-inputtext-sm" value={advertiseHost} onChange={(e) => setAdvertiseHost(e.target.value)} placeholder="Để trống để Hub tự lấy IP nguồn kết nối" disabled={isRunning} />
                    </label>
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