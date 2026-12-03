import {
    Dispatch,
    RefObject,
    SetStateAction,
    useMemo,
    useRef,
    useState,
} from "react";
import { DataTable } from "primereact/datatable";
import { Column } from "primereact/column";
import { Checkbox } from "primereact/checkbox";
import { ContextMenu } from "primereact/contextmenu";
import { Tag } from "primereact/tag";
import { Toast } from "primereact/toast";

import { api } from "../api";
import type { AgentStatus, DeviceInfo, DeviceState, DeviceStatus } from "../types";

interface Props {
    agentStatus: AgentStatus;
    isRunning: boolean;
    scannedDevices: DeviceInfo[];
    deviceStates: DeviceState[];
    selectedSerials: Set<string>;
    setSelectedSerials: Dispatch<SetStateAction<Set<string>>>;
    toast: RefObject<Toast | null>;
}

interface Row {
    serial: string;
    model: string;
    name: string;
    androidVersion: string;
    connectionType: string;
    address: string;
    checked: boolean;
    status?: DeviceStatus;
    token?: string;
    expiry?: string;
}

export default function DeviceTable({
    agentStatus,
    isRunning,
    scannedDevices,
    deviceStates,
    selectedSerials,
    setSelectedSerials,
    toast,
}: Props) {
    const contextMenuRef = useRef<ContextMenu>(null);
    const [highlightedRows, setHighlightedRows] = useState<Row[]>([]);

    const rows: Row[] = useMemo(() => {
        if (isRunning) {
            return deviceStates.map((s) => {
                const device = scannedDevices.find(
                    (d) => d.serialNumber === s.serialNumber,
                );
                return {
                    serial: s.serialNumber,
                    model: device?.deviceModel ?? "Không rõ",
                    name: device?.deviceName ?? "Không rõ",
                    androidVersion: device?.androidVersion ?? "Không rõ",
                    connectionType: device?.connectionType ?? "Không rõ",
                    address: device?.connectionAddress ?? "Không rõ",
                    checked: selectedSerials.has(s.serialNumber),
                    status: s.status,
                    token: s.sessionToken,
                    expiry: s.tokenExpiry,
                };
            });
        }
        const statusBySerial = new Map(
            deviceStates.map((s) => [s.serialNumber, s]),
        );
        return scannedDevices.map((d) => {
            const status = statusBySerial.get(d.serialNumber);
            return {
                serial: d.serialNumber,
                model: d.deviceModel,
                name: d.deviceName,
                androidVersion: d.androidVersion,
                connectionType: d.connectionType,
                address: d.connectionAddress,
                checked: selectedSerials.has(d.serialNumber),
                status: status?.status,
                token: status?.sessionToken,
                expiry: status?.tokenExpiry,
            };
        });
    }, [isRunning, scannedDevices, deviceStates, selectedSerials]);

    const toggleSerial = (serial: string, checked: boolean) => {
        setSelectedSerials((prev) => {
            const next = new Set(prev);
            if (checked) next.add(serial);
            else next.delete(serial);
            return next;
        });
    };

    const toggleAll = (checked: boolean) => {
        setSelectedSerials(
            checked ? new Set(rows.map((r) => r.serial)) : new Set(),
        );
    };

    const targetTunnelSerials = highlightedRows.length > 0
        ? highlightedRows.map((r) => r.serial)
        : Array.from(selectedSerials);

    const menuItems = [
        {
            label: "Chọn tất cả",
            icon: "pi pi-check-square",
            disabled: isRunning,
            command: () => toggleAll(true),
        },
        {
            label: "Bỏ chọn tất cả",
            icon: "pi pi-stop",
            disabled: isRunning,
            command: () => toggleAll(false),
        },
        { separator: true },
        {
            label: "Chọn dòng bôi đen",
            icon: "pi pi-check",
            disabled: isRunning || highlightedRows.length === 0,
            command: () => {
                setSelectedSerials((prev) => {
                    const next = new Set(prev);
                    highlightedRows.forEach((r) => next.add(r.serial));
                    return next;
                });
            },
        },
        {
            label: "Bỏ chọn dòng bôi đen",
            icon: "pi pi-times",
            disabled: isRunning || highlightedRows.length === 0,
            command: () => {
                setSelectedSerials((prev) => {
                    const next = new Set(prev);
                    highlightedRows.forEach((r) => next.delete(r.serial));
                    return next;
                });
            },
        },
        { separator: true },
        {
            label: "Sao chép Serial",
            icon: "pi pi-copy",
            disabled: targetTunnelSerials.length === 0,
            command: () => {
                const serials = targetTunnelSerials.join(",");
                navigator.clipboard.writeText(serials);
                toast.current?.show({
                    severity: "info",
                    summary: `Đã sao chép ${targetTunnelSerials.length} serial`,
                    detail: serials.length > 30 ? serials.slice(0, 30) + "..." : serials,
                });
            },
        },
        { separator: true },
        {
            label: "Ngắt kết nối Tunnel",
            icon: "pi pi-times-circle",
            disabled: !isRunning || targetTunnelSerials.length === 0,
            command: async () => {
                const results = await Promise.allSettled(
                    targetTunnelSerials.map((serial) => api.forceDisconnectTunnel(serial))
                );
                const failed = results.filter((r) => r.status === "rejected").length;
                if (failed === 0) {
                    toast.current?.show({
                        severity: "success",
                        summary: "Đã ngắt kết nối",
                        detail: `Đã đóng tunnel của ${targetTunnelSerials.length} thiết bị.`,
                    });
                } else {
                    toast.current?.show({
                        severity: "warn",
                        summary: "Hoàn tất một phần",
                        detail: `Thất bại ${failed}/${targetTunnelSerials.length} thiết bị.`,
                    });
                }
            },
        },
    ];

    const checkboxHeader = (
        <Checkbox
            inputId="select-all-devices"
            checked={rows.length > 0 && rows.every((r) => r.checked)}
            onChange={(e) => toggleAll(!!e.checked)}
            disabled={isRunning}
        />
    );

    return (
        <div className="flex-1 flex flex-col min-h-200 h-200 shrink-0 rounded-2xl border border-slate-200/80 bg-white shadow-[0_2px_12px_-4px_rgba(0,0,0,0.04)] overflow-hidden">
            <div className="flex items-center justify-between border-b border-slate-100 bg-slate-50/50 px-6 py-4 shrink-0">
                <h2 className="text-base font-bold text-slate-800 flex items-center gap-2">
                    Danh sách thiết bị kết nối
                </h2>
                <div className="flex items-center gap-4">
                    <span className="text-sm font-semibold text-slate-500">
                        {selectedSerials.size} / {rows.length} đã chọn
                    </span>
                    <span className="rounded-full bg-blue-100/50 px-3 py-1 text-[11px] font-bold uppercase tracking-wider text-blue-700">
                        {agentStatus === "pending" ? "Chờ duyệt" : isRunning ? "Đang chạy" : "Chế độ chờ"}
                    </span>
                </div>
            </div>

            <ContextMenu
                model={menuItems}
                ref={contextMenuRef}
                className="text-sm! w-auto! min-w-max!"
            />

            <div
                className="flex-1 overflow-hidden"
                onContextMenu={(e) => {
                    const isRow = (e.target as HTMLElement).closest('tr.p-datatable-row');
                    if (!isRow) {
                        e.preventDefault();
                        contextMenuRef.current?.show(e);
                    }
                }}
            >
                <DataTable
                    className="text-sm!"
                    value={rows}
                    dataKey="serial"
                    scrollable
                    scrollHeight="flex"
                    resizableColumns
                    columnResizeMode="expand"
                    selectionMode="multiple"
                    dragSelection
                    metaKeySelection={true}
                    selection={highlightedRows}
                    onSelectionChange={(e) => setHighlightedRows(e.value as Row[])}
                    pt={{
                        bodyRow: { className: "whitespace-nowrap" },
                    }}
                    emptyMessage={
                        <div className="flex flex-col items-center justify-center gap-4 py-20 text-slate-400">
                            <div className="flex h-20 w-20 items-center justify-center rounded-full bg-slate-50 border border-slate-100 shadow-sm">
                                <i className="pi pi-inbox text-[20pt]! text-slate-300"></i>
                            </div>
                            <p className="text-sm font-semibold text-slate-500">
                                Không có thiết bị nào được tìm thấy
                            </p>
                        </div>
                    }
                    onContextMenu={(e) => {
                        contextMenuRef.current?.show(e.originalEvent);
                    }}
                >
                    <Column
                        resizeable={false}
                        style={{ width: "3rem", minWidth: "3rem" }}
                        header={checkboxHeader}
                        body={(row: Row) => (
                            <div
                                className="inline-flex items-center"
                                onClick={(e) => e.stopPropagation()}
                                onMouseDown={(e) => e.stopPropagation()}
                                onPointerDown={(e) => e.stopPropagation()}
                            >
                                <Checkbox
                                    inputId={`select-device-${row.serial}`}
                                    checked={row.checked}
                                    onChange={(e) => toggleSerial(row.serial, !!e.checked)}
                                    disabled={isRunning}
                                />
                            </div>
                        )}
                    />
                    <Column field="serial" header="Serial ID" />
                    <Column field="androidVersion" header="Phiên bản" />
                    <Column field="name" header="Tên thiết bị" />
                    <Column field="model" header="Dòng máy" />
                    <Column
                        field="connectionType"
                        header="Kết nối"
                        body={(row: Row) => (
                            <span className="font-bold text-slate-600 uppercase text-[11px] bg-slate-100 px-2 py-1 rounded">
                                {row.connectionType}
                            </span>
                        )}
                    />
                    <Column
                        field="address"
                        header="Địa chỉ kết nối"
                        body={(row: Row) => (
                            <span className="font-mono text-sm">{row.address}</span>
                        )}
                    />
                    {isRunning && (
                        <Column
                            field="status"
                            header="Trạng thái"
                            body={(row: Row) =>
                                row.status === undefined ? (
                                    <Tag value="Chưa rõ" severity="warning" rounded />
                                ) : row.status === "online" ? (
                                    <Tag value="Online" severity="success" rounded />
                                ) : row.status === "offline" ? (
                                    <Tag value="Offline" severity="danger" rounded />
                                ) : (
                                    <Tag value="Đang được dùng" severity="info" rounded />
                                )
                            }
                        />
                    )}
                    {isRunning && (
                        <Column
                            field="sessionToken"
                            header="Session Token"
                            body={(row: Row) =>
                                row.token ? (
                                    <span className="rounded-md bg-blue-50 px-2.5 py-1.5 font-mono text-[11px] font-bold text-blue-700 tracking-wider">
                                        {row.token}
                                    </span>
                                ) : (
                                    <span className="text-sm text-slate-300">—</span>
                                )
                            }
                        />
                    )}
                    {isRunning && (
                        <Column
                            field="tokenExpiry"
                            header="Thời gian hết hạn"
                            style={{ minWidth: "13rem" }}
                            body={(row: Row) => (
                                <span className="text-xs font-medium text-slate-500">
                                    {row.expiry || "—"}
                                </span>
                            )}
                        />
                    )}
                </DataTable>
            </div>
        </div>
    );
}