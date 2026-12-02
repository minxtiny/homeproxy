import { useState } from 'react';
import { Activity, AlertTriangle, RefreshCw, Terminal, X } from 'lucide-react';
import type { ServiceStatus } from '../types/api';

interface ServiceStatusBarProps {
  status: ServiceStatus | null;
  logs: string[];
  reloading: boolean;
  onReload: () => void;
}

export function ServiceStatusBar({
  status,
  logs,
  reloading,
  onReload,
}: ServiceStatusBarProps) {
  const [showLogs, setShowLogs] = useState(false);

  const running = status?.running ?? false;

  return (
    <>
      <div className="rounded-xl border border-slate-800 bg-slate-900/70 px-4 py-3 flex flex-wrap items-center justify-between gap-3">
        <div className="flex flex-wrap items-center gap-4 text-sm">
          <div className="flex items-center gap-2">
            <span
              className={`inline-block h-2.5 w-2.5 rounded-full ${
                running ? 'bg-emerald-400 shadow-[0_0_8px_rgba(52,211,153,0.7)]' : 'bg-rose-400'
              }`}
            />
            <span className="font-medium text-slate-200">
              sing-box {running ? '运行中' : '未运行'}
            </span>
          </div>

          {status?.pid ? (
            <span className="text-xs text-slate-400 font-mono">PID: {status.pid}</span>
          ) : null}

          <span className="inline-flex items-center gap-1 rounded-md bg-slate-800 px-2 py-0.5 text-xs text-slate-300">
            <Activity className="h-3.5 w-3.5 text-indigo-400" />
            生效端口: {status?.active_mappings ?? 0}
          </span>

          {status?.last_error ? (
            <span className="inline-flex items-center gap-1.5 text-xs text-amber-300">
              <AlertTriangle className="h-3.5 w-3.5 shrink-0" />
              {status.last_error}
            </span>
          ) : null}
        </div>

        <div className="flex items-center gap-2">
          <button
            type="button"
            onClick={() => setShowLogs(true)}
            className="inline-flex items-center gap-1.5 rounded-lg border border-slate-700 bg-slate-800/80 px-3 py-1.5 text-xs font-medium text-slate-200 hover:bg-slate-700 transition-colors cursor-pointer"
          >
            <Terminal className="h-3.5 w-3.5" />
            日志 ({logs.length})
          </button>
          <button
            type="button"
            onClick={onReload}
            disabled={reloading}
            className="inline-flex items-center gap-1.5 rounded-lg bg-indigo-600/90 px-3 py-1.5 text-xs font-medium text-white hover:bg-indigo-500 disabled:opacity-50 transition-colors cursor-pointer"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${reloading ? 'animate-spin' : ''}`} />
            {reloading ? '重载中...' : '校验并重载'}
          </button>
        </div>
      </div>

      {showLogs && (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/70 p-4">
          <div className="w-full max-w-3xl rounded-2xl border border-slate-700 bg-slate-900 shadow-2xl overflow-hidden">
            <div className="flex items-center justify-between border-b border-slate-800 px-5 py-3.5">
              <div className="flex items-center gap-2">
                <Terminal className="h-4 w-4 text-indigo-400" />
                <h3 className="text-sm font-semibold text-slate-100">sing-box 最近日志</h3>
              </div>
              <button
                type="button"
                onClick={() => setShowLogs(false)}
                className="rounded-lg p-1 text-slate-400 hover:bg-slate-800 hover:text-slate-200 cursor-pointer"
              >
                <X className="h-4 w-4" />
              </button>
            </div>
            <div className="max-h-96 overflow-y-auto bg-slate-950 p-4 font-mono text-xs text-slate-300 space-y-1">
              {logs.length === 0 ? (
                <p className="text-slate-500">暂无日志输出</p>
              ) : (
                logs.map((line, idx) => (
                  <div key={idx} className="whitespace-pre-wrap break-all leading-relaxed">
                    {line}
                  </div>
                ))
              )}
            </div>
          </div>
        </div>
      )}
    </>
  );
}
