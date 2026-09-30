import { useEffect, useRef, useState } from "react";
import { Button } from "primereact/button";

import { onLogLine } from "../api";

const MAX_LINES = 1000;

export default function LogsPanel() {
    const [lines, setLines] = useState<string[]>([]);
    const [autoScroll, setAutoScroll] = useState(true);
    const bottomRef = useRef<HTMLDivElement>(null);

    useEffect(() => {
        return onLogLine((line) => {
            console.log("New log line:", line);
            setLines((prev) => {
                const next = prev.length >= MAX_LINES ? prev.slice(prev.length - MAX_LINES + 1) : prev;
                return [...next, line];
            });
        });
    }, []);

    useEffect(() => {
        if (autoScroll) bottomRef.current?.scrollIntoView({ block: "end" });
    }, [lines, autoScroll]);

    const levelColor = (line: string) => {
        if (line.includes("[ERROR]")) return "text-rose-400 font-semibold";
        if (line.includes("[WARN]")) return "text-amber-400 font-semibold";
        return "text-slate-300";
    };

    return (
        <div className="flex h-full flex-col overflow-hidden rounded-2xl border border-slate-800 bg-[#0F172A] shadow-xl">
            <div className="flex items-center justify-between border-b border-slate-800/80 bg-slate-900/50 px-6 py-4">
                <div className="flex items-center gap-3">
                    <i className="pi pi-code text-blue-500 text-lg"></i>
                    <span className="text-sm font-bold text-slate-200">Terminal Output</span>
                </div>
                <div className="flex items-center gap-3">
                    <Button
                        label={autoScroll ? "Auto-scroll: Bật" : "Auto-scroll: Tắt"}
                        icon={autoScroll ? "pi pi-pause" : "pi pi-play"}
                        onClick={() => setAutoScroll((v) => !v)}
                        className="text-white! text-sm! py-1.5 px-3 bg-amber-600! border-none!"
                    />
                    <Button
                        label="Xoá Log"
                        icon="pi pi-trash"
                        onClick={() => setLines([])}
                        className="text-white! text-sm! py-1.5 px-3 bg-red-600! border-none!"
                    />
                </div>
            </div>

            <div className="flex-1 overflow-y-auto p-6 font-mono text-[13px] leading-[1.7]">
                {lines.length === 0 ? (
                    <div className="flex h-full flex-col items-center justify-center text-slate-600">
                        <i className="pi pi-server text-3xl mb-3 opacity-50"></i>
                        <p>Hệ thống đang chờ log sự kiện...</p>
                    </div>
                ) : (
                    lines.map((line, i) => (
                        <div key={i} className={`${levelColor(line)} hover:bg-slate-800/30 px-2 py-0.5 rounded transition-colors`}>
                            {line}
                        </div>
                    ))
                )}
                <div ref={bottomRef} className="h-4" />
            </div>
        </div>
    );
}