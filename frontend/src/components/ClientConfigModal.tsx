import { useState } from 'react';
import { Check, Copy, Download, X } from 'lucide-react';
import type { ClientConfigResponse } from '../types/api';
import { downloadJSONFile } from '../utils/credentials';

interface ClientConfigModalProps {
  mappingName: string;
  config: ClientConfigResponse | null;
  onClose: () => void;
}

export function ClientConfigModal({
  mappingName,
  config,
  onClose,
}: ClientConfigModalProps) {
  const [copiedShare, setCopiedShare] = useState(false);
  const [copiedJson, setCopiedJson] = useState(false);

  if (!config) return null;

  const formattedJson = JSON.stringify(config.singbox_config, null, 2);

  async function copyText(text: string, setFlag: (v: boolean) => void) {
    try {
      await navigator.clipboard.writeText(text);
      setFlag(true);
      setTimeout(() => setFlag(false), 1800);
    } catch {
      // Clipboard API may be unavailable in non-HTTPS contexts.
    }
  }

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/70 p-4">
      <div className="w-full max-w-2xl rounded-2xl border border-slate-700 bg-slate-900 shadow-2xl overflow-hidden">
        <div className="flex items-center justify-between border-b border-slate-800 px-5 py-4">
          <div>
            <h3 className="text-base font-semibold text-slate-100">导出客户端配置</h3>
            <p className="text-xs text-slate-400">{mappingName} · 支持客户端 TUN 全局模式</p>
          </div>
          <button
            type="button"
            onClick={onClose}
            className="rounded-lg p-1 text-slate-400 hover:bg-slate-800 hover:text-slate-200 cursor-pointer"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        <div className="p-5 space-y-5">
          <div>
            <div className="flex items-center justify-between mb-1.5">
              <label className="text-xs font-medium text-slate-300">分享链接 (Shadowrocket / v2rayN / Clash)</label>
              <button
                type="button"
                onClick={() => copyText(config.share_url, setCopiedShare)}
                className="inline-flex items-center gap-1 text-xs text-indigo-400 hover:text-indigo-300 cursor-pointer"
              >
                {copiedShare ? <Check className="h-3.5 w-3.5" /> : <Copy className="h-3.5 w-3.5" />}
                {copiedShare ? '已复制' : '复制链接'}
              </button>
            </div>
            <input
              type="text"
              readOnly
              value={config.share_url}
              className="w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 font-mono text-xs text-slate-200 focus:outline-none"
            />
          </div>

          <div>
            <div className="flex items-center justify-between mb-1.5">
              <label className="text-xs font-medium text-slate-300">sing-box 客户端 TUN 配置 ({config.filename})</label>
              <div className="flex items-center gap-3">
                <button
                  type="button"
                  onClick={() => copyText(formattedJson, setCopiedJson)}
                  className="inline-flex items-center gap-1 text-xs text-slate-300 hover:text-white cursor-pointer"
                >
                  {copiedJson ? <Check className="h-3.5 w-3.5 text-emerald-400" /> : <Copy className="h-3.5 w-3.5" />}
                  {copiedJson ? '已复制' : '复制 JSON'}
                </button>
                <button
                  type="button"
                  onClick={() => downloadJSONFile(config.filename, config.singbox_config)}
                  className="inline-flex items-center gap-1 rounded-md bg-indigo-600 px-2.5 py-1 text-xs font-medium text-white hover:bg-indigo-500 cursor-pointer"
                >
                  <Download className="h-3.5 w-3.5" />
                  下载 JSON
                </button>
              </div>
            </div>
            <pre className="max-h-72 overflow-auto rounded-lg border border-slate-800 bg-slate-950 p-3 font-mono text-xs text-slate-300">
              {formattedJson}
            </pre>
          </div>
        </div>
      </div>
    </div>
  );
}
