import { useEffect, useRef, useState, type FormEvent } from 'react';
import {
  Dices,
  Edit2,
  Plus,
  Power,
  Share2,
  Shield,
  Trash2,
} from 'lucide-react';
import { apiClient, ApiError } from '../api/client';
import type {
  ClientConfigResponse,
  InboundType,
  PortMapping,
  SaveMappingInput,
  UpstreamProxy,
} from '../types/api';
import { generateRandomPassword, generateSS2022Key, generateUUID } from '../utils/credentials';
import { ClientConfigModal } from './ClientConfigModal';

interface MappingsPanelProps {
  mappings: PortMapping[];
  upstreams: UpstreamProxy[];
  onRefresh: () => Promise<void>;
}

const SS_METHODS = [
  'aes-128-gcm',
  'aes-256-gcm',
  'chacha20-ietf-poly1305',
  '2022-blake3-aes-128-gcm',
];

export function MappingsPanel({
  mappings,
  upstreams,
  onRefresh,
}: MappingsPanelProps) {
  const [editing, setEditing] = useState<PortMapping | null>(null);
  const [showForm, setShowForm] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [errorMsg, setErrorMsg] = useState('');
  const submitLockRef = useRef(false);
  const refreshTimerRef = useRef<number | null>(null);

  useEffect(() => {
    return () => {
      if (refreshTimerRef.current !== null) {
        window.clearTimeout(refreshTimerRef.current);
      }
    };
  }, []);

  function scheduleDelayedRefresh() {
    if (refreshTimerRef.current !== null) {
      window.clearTimeout(refreshTimerRef.current);
    }
    refreshTimerRef.current = window.setTimeout(() => {
      refreshTimerRef.current = null;
      void onRefresh();
    }, 450);
  }

  // Form fields
  const [name, setName] = useState('');
  const [listenPort, setListenPort] = useState('10001');
  const [inboundType, setInboundType] = useState<InboundType>('shadowsocks');
  const [method, setMethod] = useState('aes-128-gcm');
  const [credential, setCredential] = useState(() => generateRandomPassword());
  const [upstreamId, setUpstreamId] = useState('');
  const [enabled, setEnabled] = useState(true);
  const [blockQuic, setBlockQuic] = useState(true);

  // Export modal state
  const [exportTitle, setExportTitle] = useState('');
  const [exportConfig, setExportConfig] = useState<ClientConfigResponse | null>(null);

  const upstreamMap = new Map(upstreams.map((u) => [u.id, u]));

  function openCreate() {
    setEditing(null);
    setName('');
    const maxPort = mappings.reduce((acc, m) => Math.max(acc, m.listen_port), 10000);
    setListenPort(String(maxPort + 1));
    setInboundType('shadowsocks');
    setMethod('aes-128-gcm');
    setCredential(generateRandomPassword());
    setUpstreamId(upstreams[0]?.id ?? '');
    setEnabled(true);
    setBlockQuic(true);
    setErrorMsg('');
    setShowForm(true);
  }

  function openEdit(m: PortMapping) {
    setEditing(m);
    setName(m.name);
    setListenPort(String(m.listen_port));
    setInboundType(m.inbound_type);
    setMethod(m.method || 'aes-128-gcm');
    setCredential(m.credential);
    setUpstreamId(m.upstream_id);
    setEnabled(m.enabled);
    setBlockQuic(m.block_quic);
    setErrorMsg('');
    setShowForm(true);
  }

  function generateCredentialFor(type: InboundType, ssMethod: string): string {
    if (type === 'vless') return generateUUID();
    if (ssMethod.startsWith('2022-blake3-')) return generateSS2022Key(16);
    return generateRandomPassword();
  }

  function handleProtocolChange(next: InboundType) {
    setInboundType(next);
    if (!editing) {
      setCredential(generateCredentialFor(next, method));
    }
  }

  function handleMethodChange(nextMethod: string) {
    setMethod(nextMethod);
    if (!editing) {
      setCredential(generateCredentialFor(inboundType, nextMethod));
    }
  }

  async function handleSubmit(e: FormEvent) {
    e.preventDefault();
    if (submitLockRef.current) return;
    submitLockRef.current = true;
    setSubmitting(true);
    setErrorMsg('');

    const payload: SaveMappingInput = {
      name: name.trim() || undefined,
      listen_port: Number(listenPort),
      inbound_type: inboundType,
      credential: credential.trim(),
      method: inboundType === 'shadowsocks' ? method : undefined,
      upstream_id: upstreamId,
      enabled,
      block_quic: blockQuic,
    };

    try {
      if (editing) {
        await apiClient.updateMapping(editing.id, payload);
      } else {
        await apiClient.createMapping(payload);
      }
      setShowForm(false);
      await onRefresh();
      scheduleDelayedRefresh();
    } catch (err) {
      if (err instanceof ApiError && err.status === 409) {
        setErrorMsg(`端口 ${listenPort} 已被其他映射占用，请更换监听端口。`);
      } else {
        setErrorMsg(err instanceof Error ? err.message : '保存映射失败');
      }
    } finally {
      submitLockRef.current = false;
      setSubmitting(false);
    }
  }

  async function handleToggleEnabled(m: PortMapping) {
    setErrorMsg('');
    try {
      await apiClient.updateMapping(m.id, {
        name: m.name,
        listen_port: m.listen_port,
        inbound_type: m.inbound_type,
        credential: m.credential,
        method: m.method,
        upstream_id: m.upstream_id,
        enabled: !m.enabled,
        block_quic: m.block_quic,
      });
      await onRefresh();
      scheduleDelayedRefresh();
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : '切换状态失败');
    }
  }

  async function handleDelete(m: PortMapping) {
    setErrorMsg('');
    try {
      await apiClient.deleteMapping(m.id);
      await onRefresh();
      scheduleDelayedRefresh();
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : '删除映射失败');
    }
  }

  async function handleExport(m: PortMapping) {
    setErrorMsg('');
    try {
      const res = await apiClient.getClientConfig(m.id);
      setExportTitle(`${m.name} (:${m.listen_port})`);
      setExportConfig(res);
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : '获取客户端配置失败');
    }
  }

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h2 className="text-lg font-semibold text-slate-100">端口出口映射</h2>
          <p className="text-xs text-slate-400">
            每个监听端口独立路由至指定的上游代理出口，变更后自动校验并重载 sing-box
          </p>
        </div>
        <button
          type="button"
          onClick={openCreate}
          className="inline-flex items-center gap-1.5 rounded-lg bg-indigo-600 px-3 py-2 text-xs font-medium text-white hover:bg-indigo-500 cursor-pointer"
        >
          <Plus className="h-3.5 w-3.5" />
          新建端口映射
        </button>
      </div>

      {errorMsg && (
        <div className="rounded-lg border border-rose-500/30 bg-rose-500/10 px-4 py-2.5 text-xs text-rose-300">
          {errorMsg}
        </div>
      )}

      {showForm && (
        <form
          onSubmit={handleSubmit}
          className="rounded-xl border border-slate-800 bg-slate-900/80 p-5 space-y-4"
        >
          <div className="flex items-center justify-between">
            <h3 className="text-sm font-semibold text-slate-100">
              {editing ? `编辑映射 :${editing.listen_port}` : '新建端口映射'}
            </h3>
          </div>

          <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-3">
            <div>
              <label className="block text-[11px] text-slate-400 mb-1">映射名称</label>
              <input
                type="text"
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder="如 US-Residential-1"
                className="w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-xs text-slate-200"
              />
            </div>

            <div>
              <label className="block text-[11px] text-slate-400 mb-1">服务端监听端口</label>
              <input
                type="number"
                required
                min={1}
                max={65535}
                value={listenPort}
                onChange={(e) => setListenPort(e.target.value)}
                className="w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-xs text-slate-200 font-mono"
              />
            </div>

            <div>
              <label className="block text-[11px] text-slate-400 mb-1">出口上游代理</label>
              <select
                value={upstreamId}
                onChange={(e) => setUpstreamId(e.target.value)}
                className="w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-xs text-slate-200"
              >
                <option value="">本机直连 (direct)</option>
                {upstreams.map((u) => (
                  <option key={u.id} value={u.id}>
                    {u.name} ({u.protocol}://{u.host}:{u.port})
                  </option>
                ))}
              </select>
            </div>

            <div>
              <label className="block text-[11px] text-slate-400 mb-1">入站协议</label>
              <select
                value={inboundType}
                onChange={(e) => handleProtocolChange(e.target.value as InboundType)}
                className="w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-xs text-slate-200"
              >
                <option value="shadowsocks">Shadowsocks</option>
                <option value="vless">VLESS</option>
              </select>
            </div>

            {inboundType === 'shadowsocks' && (
              <div>
                <label className="block text-[11px] text-slate-400 mb-1">加密套件</label>
                <select
                  value={method}
                  onChange={(e) => handleMethodChange(e.target.value)}
                  className="w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-xs text-slate-200 font-mono"
                >
                  {SS_METHODS.map((m) => (
                    <option key={m} value={m}>
                      {m}
                    </option>
                  ))}
                </select>
              </div>
            )}

            <div className={inboundType === 'vless' ? 'sm:col-span-2' : ''}>
              <label className="block text-[11px] text-slate-400 mb-1">
                {inboundType === 'vless' ? '客户端 UUID' : '连接密码'}
              </label>
              <div className="flex gap-1.5">
                <input
                  type="text"
                  required
                  value={credential}
                  onChange={(e) => setCredential(e.target.value)}
                  className="w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-xs text-slate-200 font-mono"
                />
                <button
                  type="button"
                  onClick={() => setCredential(generateCredentialFor(inboundType, method))}
                  title="随机生成"
                  className="rounded-lg border border-slate-700 bg-slate-800 px-2.5 text-slate-300 hover:bg-slate-700 cursor-pointer"
                >
                  <Dices className="h-4 w-4" />
                </button>
              </div>
            </div>
          </div>

          <div className="flex flex-wrap items-center justify-between gap-4 pt-1">
            <div className="flex items-center gap-5 text-xs text-slate-300">
              <label className="inline-flex items-center gap-2 cursor-pointer">
                <input
                  type="checkbox"
                  checked={enabled}
                  onChange={(e) => setEnabled(e.target.checked)}
                  className="rounded border-slate-600 bg-slate-950 text-indigo-500"
                />
                启用该端口映射
              </label>
              <label className="inline-flex items-center gap-2 cursor-pointer">
                <input
                  type="checkbox"
                  checked={blockQuic}
                  onChange={(e) => setBlockQuic(e.target.checked)}
                  className="rounded border-slate-600 bg-slate-950 text-indigo-500"
                />
                阻断 QUIC (udp/443 降级为 TCP，适配仅 TCP 住宅代理)
              </label>
            </div>

            <div className="flex items-center gap-2">
              <button
                type="button"
                onClick={() => setShowForm(false)}
                className="rounded-lg border border-slate-700 px-3 py-1.5 text-xs text-slate-300 hover:bg-slate-800 cursor-pointer"
              >
                取消
              </button>
              <button
                type="submit"
                disabled={submitting}
                className="rounded-lg bg-indigo-600 px-4 py-1.5 text-xs font-medium text-white hover:bg-indigo-500 disabled:opacity-50 cursor-pointer"
              >
                {submitting ? '应用并重载...' : editing ? '保存修改' : '创建并生效'}
              </button>
            </div>
          </div>
        </form>
      )}

      <div className="overflow-x-auto rounded-xl border border-slate-800 bg-slate-900/50">
        <table className="w-full text-left text-xs">
          <thead className="border-b border-slate-800 bg-slate-900/90 text-slate-400">
            <tr>
              <th className="px-4 py-3 font-medium">名称</th>
              <th className="px-4 py-3 font-medium">监听端口</th>
              <th className="px-4 py-3 font-medium">入站协议</th>
              <th className="px-4 py-3 font-medium">绑定上游出口</th>
              <th className="px-4 py-3 font-medium">策略</th>
              <th className="px-4 py-3 font-medium text-right">操作</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-slate-800/70">
            {mappings.length === 0 ? (
              <tr>
                <td colSpan={6} className="px-4 py-8 text-center text-slate-500">
                  暂无端口映射，点击右上角「新建端口映射」创建流量出口。
                </td>
              </tr>
            ) : (
              mappings.map((m) => {
                const up = upstreamMap.get(m.upstream_id);
                return (
                  <tr key={m.id} className="hover:bg-slate-800/30">
                    <td className="px-4 py-3 font-medium text-slate-200">{m.name}</td>
                    <td className="px-4 py-3 font-mono text-indigo-300 font-semibold">
                      :{m.listen_port}
                    </td>
                    <td className="px-4 py-3">
                      <span className="rounded bg-slate-800 px-2 py-0.5 font-mono uppercase text-slate-300">
                        {m.inbound_type}
                      </span>
                    </td>
                    <td className="px-4 py-3 text-slate-300">
                      {!m.upstream_id ? (
                        <div>
                          <span className="inline-flex items-center rounded bg-sky-500/15 px-2 py-0.5 text-sky-300">
                            本机直连 (direct)
                          </span>
                        </div>
                      ) : up ? (
                        <div>
                          <div>{up.name}</div>
                          <div className="font-mono text-[11px] text-slate-400">
                            {up.protocol}://{up.host}:{up.port}
                          </div>
                        </div>
                      ) : (
                        <span className="text-slate-500">{m.upstream_id}</span>
                      )}
                    </td>
                    <td className="px-4 py-3">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <span
                          className={`rounded-full px-2 py-0.5 ${
                            m.enabled
                              ? 'bg-emerald-500/15 text-emerald-300'
                              : 'bg-slate-800 text-slate-400'
                          }`}
                        >
                          {m.enabled ? '已启用' : '已停用'}
                        </span>
                        {m.block_quic && (
                          <span className="inline-flex items-center gap-1 rounded-full bg-amber-500/15 px-2 py-0.5 text-amber-300">
                            <Shield className="h-3 w-3" />
                            QUIC阻断
                          </span>
                        )}
                      </div>
                    </td>
                    <td className="px-4 py-3 text-right">
                      <div className="inline-flex items-center gap-1.5">
                        <button
                          type="button"
                          onClick={() => handleExport(m)}
                          className="inline-flex items-center gap-1 rounded-md border border-indigo-500/30 bg-indigo-500/10 px-2.5 py-1 text-indigo-300 hover:bg-indigo-500/20 cursor-pointer"
                        >
                          <Share2 className="h-3 w-3" />
                          导出配置
                        </button>
                        <button
                          type="button"
                          onClick={() => handleToggleEnabled(m)}
                          title={m.enabled ? '停用' : '启用'}
                          className="rounded-md p-1.5 text-slate-400 hover:bg-slate-800 hover:text-slate-200 cursor-pointer"
                        >
                          <Power className={`h-3.5 w-3.5 ${m.enabled ? 'text-emerald-400' : ''}`} />
                        </button>
                        <button
                          type="button"
                          onClick={() => openEdit(m)}
                          title="编辑"
                          className="rounded-md p-1.5 text-slate-400 hover:bg-slate-800 hover:text-slate-200 cursor-pointer"
                        >
                          <Edit2 className="h-3.5 w-3.5" />
                        </button>
                        <button
                          type="button"
                          onClick={() => handleDelete(m)}
                          title="删除"
                          className="rounded-md p-1.5 text-slate-400 hover:bg-rose-500/15 hover:text-rose-300 cursor-pointer"
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </button>
                      </div>
                    </td>
                  </tr>
                );
              })
            )}
          </tbody>
        </table>
      </div>

      <ClientConfigModal
        mappingName={exportTitle}
        config={exportConfig}
        onClose={() => setExportConfig(null)}
      />
    </div>
  );
}
