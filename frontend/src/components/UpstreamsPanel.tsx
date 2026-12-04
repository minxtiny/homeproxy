import { useRef, useState, type FormEvent } from 'react';
import {
  Activity,
  CheckCircle2,
  Plus,
  Trash2,
  Upload,
  XCircle,
} from 'lucide-react';
import { apiClient, ApiError } from '../api/client';
import type {
  BatchImportResponse,
  UpstreamProtocol,
  UpstreamProxy,
} from '../types/api';

interface UpstreamsPanelProps {
  upstreams: UpstreamProxy[];
  onRefresh: () => Promise<void>;
}

export function UpstreamsPanel({ upstreams, onRefresh }: UpstreamsPanelProps) {
  const [showBatch, setShowBatch] = useState(false);
  const [showAdd, setShowAdd] = useState(false);
  const [batchText, setBatchText] = useState('');
  const [batchProto, setBatchProto] = useState<UpstreamProtocol>('http');
  const [batchResult, setBatchResult] = useState<BatchImportResponse | null>(null);
  const [submitting, setSubmitting] = useState(false);
  const [checkingId, setCheckingId] = useState<string | null>(null);
  const [errorMsg, setErrorMsg] = useState('');
  const batchLockRef = useRef(false);
  const addLockRef = useRef(false);

  // Single add form state
  const [name, setName] = useState('');
  const [protocol, setProtocol] = useState<UpstreamProtocol>('http');
  const [host, setHost] = useState('');
  const [port, setPort] = useState('12321');
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');

  async function handleBatchSubmit(e: FormEvent) {
    e.preventDefault();
    if (!batchText.trim() || batchLockRef.current) return;
    batchLockRef.current = true;
    setSubmitting(true);
    setErrorMsg('');
    setBatchResult(null);
    try {
      const res = await apiClient.batchImportUpstreams(batchText, batchProto);
      setBatchResult(res);
      if (res.created.length > 0) {
        await onRefresh();
      }
      if (!res.errors || res.errors.length === 0) {
        setBatchText('');
      }
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : '批量导入失败');
    } finally {
      batchLockRef.current = false;
      setSubmitting(false);
    }
  }

  async function handleAddSubmit(e: FormEvent) {
    e.preventDefault();
    if (addLockRef.current) return;
    addLockRef.current = true;
    setSubmitting(true);
    setErrorMsg('');
    try {
      await apiClient.createUpstream({
        name: name.trim() || undefined,
        protocol,
        host: host.trim(),
        port: Number(port),
        username: username.trim() || undefined,
        password: password || undefined,
      });
      setName('');
      setHost('');
      setPort('12321');
      setUsername('');
      setPassword('');
      setShowAdd(false);
      await onRefresh();
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : '新增上游代理失败');
    } finally {
      addLockRef.current = false;
      setSubmitting(false);
    }
  }

  async function handleCheck(id: string) {
    setCheckingId(id);
    setErrorMsg('');
    try {
      const res = await apiClient.checkUpstream(id);
      if (!res.probe.healthy && res.probe.error) {
        setErrorMsg(`探测失败: ${res.probe.error}`);
      }
      await onRefresh();
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : '健康检查失败');
    } finally {
      setCheckingId(null);
    }
  }

  async function handleDelete(u: UpstreamProxy) {
    setErrorMsg('');
    try {
      await apiClient.deleteUpstream(u.id);
      await onRefresh();
    } catch (err) {
      if (err instanceof ApiError && err.status === 409) {
        setErrorMsg(`无法删除「${u.name}」：该上游代理正在被端口映射引用，请先删除或修改对应映射。`);
      } else {
        setErrorMsg(err instanceof Error ? err.message : '删除失败');
      }
    }
  }

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h2 className="text-lg font-semibold text-slate-100">上游代理池</h2>
          <p className="text-xs text-slate-400">
            管理 IPRoyal 等 HTTP / SOCKS5 住宅代理出口节点
          </p>
        </div>
        <div className="flex items-center gap-2">
          <button
            type="button"
            onClick={() => {
              setShowBatch((v) => !v);
              setShowAdd(false);
              setErrorMsg('');
            }}
            className="inline-flex items-center gap-1.5 rounded-lg border border-slate-700 bg-slate-800 px-3 py-2 text-xs font-medium text-slate-200 hover:bg-slate-700 cursor-pointer"
          >
            <Upload className="h-3.5 w-3.5" />
            批量导入
          </button>
          <button
            type="button"
            onClick={() => {
              setShowAdd((v) => !v);
              setShowBatch(false);
              setErrorMsg('');
            }}
            className="inline-flex items-center gap-1.5 rounded-lg bg-indigo-600 px-3 py-2 text-xs font-medium text-white hover:bg-indigo-500 cursor-pointer"
          >
            <Plus className="h-3.5 w-3.5" />
            新增节点
          </button>
        </div>
      </div>

      {errorMsg && (
        <div className="rounded-lg border border-rose-500/30 bg-rose-500/10 px-4 py-2.5 text-xs text-rose-300">
          {errorMsg}
        </div>
      )}

      {showBatch && (
        <form
          onSubmit={handleBatchSubmit}
          className="rounded-xl border border-slate-800 bg-slate-900/80 p-4 space-y-3"
        >
          <div className="flex flex-wrap items-center justify-between gap-2">
            <label className="text-xs font-medium text-slate-300">
              每行一条代理（支持 host:port:user:pass、host:port、http://、socks5://）
            </label>
            <div className="flex items-center gap-2 text-xs">
              <span className="text-slate-400">无协议前缀时默认：</span>
              <select
                value={batchProto}
                onChange={(e) => setBatchProto(e.target.value as UpstreamProtocol)}
                className="rounded-md border border-slate-700 bg-slate-950 px-2 py-1 text-slate-200"
              >
                <option value="http">HTTP</option>
                <option value="socks5">SOCKS5</option>
              </select>
            </div>
          </div>

          <textarea
            rows={5}
            value={batchText}
            onChange={(e) => setBatchText(e.target.value)}
            placeholder={'geo.iproyal.com:12321:user:pass\nsocks5://user:pass@1.2.3.4:1080'}
            className="w-full rounded-lg border border-slate-700 bg-slate-950 p-3 font-mono text-xs text-slate-200 placeholder-slate-600 focus:border-indigo-500 focus:outline-none"
          />

          {batchResult && (
            <div className="rounded-lg border border-slate-800 bg-slate-950 p-3 text-xs space-y-1.5">
              <p className="text-emerald-400">
                成功导入 {batchResult.created.length} 条上游代理
              </p>
              {batchResult.errors && batchResult.errors.length > 0 && (
                <div className="space-y-1 text-rose-300">
                  <p className="font-medium">以下行解析失败：</p>
                  {batchResult.errors.map((err, idx) => (
                    <div key={idx} className="font-mono">
                      第 {err.line} 行: {err.message}
                    </div>
                  ))}
                </div>
              )}
            </div>
          )}

          <div className="flex justify-end gap-2">
            <button
              type="button"
              onClick={() => setShowBatch(false)}
              className="rounded-lg border border-slate-700 px-3 py-1.5 text-xs text-slate-300 hover:bg-slate-800 cursor-pointer"
            >
              收起
            </button>
            <button
              type="submit"
              disabled={submitting}
              className="rounded-lg bg-indigo-600 px-4 py-1.5 text-xs font-medium text-white hover:bg-indigo-500 disabled:opacity-50 cursor-pointer"
            >
              {submitting ? '导入中...' : '解析并导入'}
            </button>
          </div>
        </form>
      )}

      {showAdd && (
        <form
          onSubmit={handleAddSubmit}
          className="rounded-xl border border-slate-800 bg-slate-900/80 p-4 grid grid-cols-1 sm:grid-cols-3 gap-3"
        >
          <input
            type="text"
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder="节点名称（可选）"
            className="rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-xs text-slate-200"
          />
          <select
            value={protocol}
            onChange={(e) => setProtocol(e.target.value as UpstreamProtocol)}
            className="rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-xs text-slate-200"
          >
            <option value="http">HTTP</option>
            <option value="socks5">SOCKS5</option>
          </select>
          <input
            type="text"
            required
            value={host}
            onChange={(e) => setHost(e.target.value)}
            placeholder="主机地址 (如 geo.iproyal.com)"
            className="rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-xs text-slate-200"
          />
          <input
            type="number"
            required
            min={1}
            max={65535}
            value={port}
            onChange={(e) => setPort(e.target.value)}
            placeholder="端口"
            className="rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-xs text-slate-200"
          />
          <input
            type="text"
            value={username}
            onChange={(e) => setUsername(e.target.value)}
            placeholder="用户名（可选）"
            className="rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-xs text-slate-200"
          />
          <input
            type="password"
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            placeholder="密码（可选）"
            className="rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-xs text-slate-200"
          />
          <div className="sm:col-span-3 flex justify-end gap-2">
            <button
              type="button"
              onClick={() => setShowAdd(false)}
              className="rounded-lg border border-slate-700 px-3 py-1.5 text-xs text-slate-300 hover:bg-slate-800 cursor-pointer"
            >
              取消
            </button>
            <button
              type="submit"
              disabled={submitting}
              className="rounded-lg bg-indigo-600 px-4 py-1.5 text-xs font-medium text-white hover:bg-indigo-500 disabled:opacity-50 cursor-pointer"
            >
              {submitting ? '保存中...' : '保存节点'}
            </button>
          </div>
        </form>
      )}

      <div className="overflow-x-auto rounded-xl border border-slate-800 bg-slate-900/50">
        <table className="w-full text-left text-xs">
          <thead className="border-b border-slate-800 bg-slate-900/90 text-slate-400">
            <tr>
              <th className="px-4 py-3 font-medium">名称 / 地址</th>
              <th className="px-4 py-3 font-medium">协议</th>
              <th className="px-4 py-3 font-medium">认证凭据</th>
              <th className="px-4 py-3 font-medium">健康状态</th>
              <th className="px-4 py-3 font-medium">出口 IP / 延迟</th>
              <th className="px-4 py-3 font-medium text-right">操作</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-slate-800/70">
            {upstreams.length === 0 ? (
              <tr>
                <td colSpan={6} className="px-4 py-8 text-center text-slate-500">
                  暂无上游代理节点，点击右上角「批量导入」或「新增节点」添加。
                </td>
              </tr>
            ) : (
              upstreams.map((u) => (
                <tr key={u.id} className="hover:bg-slate-800/30">
                  <td className="px-4 py-3">
                    <div className="font-medium text-slate-200">{u.name}</div>
                    <div className="font-mono text-[11px] text-slate-400">
                      {u.host}:{u.port}
                    </div>
                  </td>
                  <td className="px-4 py-3">
                    <span className="rounded bg-slate-800 px-2 py-0.5 font-mono uppercase text-slate-300">
                      {u.protocol}
                    </span>
                  </td>
                  <td className="px-4 py-3 text-slate-400 font-mono">
                    {u.username
                      ? `${u.username}${u.has_password ? ' : ••••' : ''}`
                      : u.has_password
                        ? '••••'
                        : '无'}
                  </td>
                  <td className="px-4 py-3">
                    {u.status === 'healthy' ? (
                      <span className="inline-flex items-center gap-1 rounded-full bg-emerald-500/15 px-2.5 py-0.5 text-emerald-300">
                        <CheckCircle2 className="h-3 w-3" />
                        可用
                      </span>
                    ) : u.status === 'unhealthy' ? (
                      <span className="inline-flex items-center gap-1 rounded-full bg-rose-500/15 px-2.5 py-0.5 text-rose-300">
                        <XCircle className="h-3 w-3" />
                        异常
                      </span>
                    ) : (
                      <span className="inline-flex items-center rounded-full bg-slate-800 px-2.5 py-0.5 text-slate-400">
                        未检测
                      </span>
                    )}
                  </td>
                  <td className="px-4 py-3 font-mono text-slate-300">
                    {u.exit_ip ? `${u.exit_ip} (${u.latency_ms ?? 0} ms)` : '—'}
                  </td>
                  <td className="px-4 py-3 text-right">
                    <div className="inline-flex items-center gap-2">
                      <button
                        type="button"
                        onClick={() => handleCheck(u.id)}
                        disabled={checkingId === u.id}
                        className="inline-flex items-center gap-1 rounded-md border border-slate-700 bg-slate-800 px-2.5 py-1 text-slate-200 hover:bg-slate-700 disabled:opacity-50 cursor-pointer"
                      >
                        <Activity className={`h-3 w-3 ${checkingId === u.id ? 'animate-pulse text-indigo-400' : ''}`} />
                        {checkingId === u.id ? '探测中' : '测速'}
                      </button>
                      <button
                        type="button"
                        onClick={() => handleDelete(u)}
                        title="删除节点"
                        className="rounded-md p-1.5 text-slate-400 hover:bg-rose-500/15 hover:text-rose-300 cursor-pointer"
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </button>
                    </div>
                  </td>
                </tr>
              ))
            )}
          </tbody>
        </table>
      </div>
    </div>
  );
}
