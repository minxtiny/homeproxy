import { useCallback, useEffect, useRef, useState } from 'react';
import { LogOut, Network, Server, ShieldCheck } from 'lucide-react';
import { apiClient, ApiError, setUnauthorizedHandler } from './api/client';
import { LoginView } from './components/LoginView';
import { MappingsPanel } from './components/MappingsPanel';
import { ServiceStatusBar } from './components/ServiceStatusBar';
import { UpstreamsPanel } from './components/UpstreamsPanel';
import type { PortMapping, ServiceStatus, UpstreamProxy } from './types/api';

type ActiveTab = 'mappings' | 'upstreams';

export function App() {
  const [authed, setAuthed] = useState<boolean | null>(null);
  const [tab, setTab] = useState<ActiveTab>('mappings');
  const [upstreams, setUpstreams] = useState<UpstreamProxy[]>([]);
  const [mappings, setMappings] = useState<PortMapping[]>([]);
  const [serviceStatus, setServiceStatus] = useState<ServiceStatus | null>(null);
  const [logs, setLogs] = useState<string[]>([]);
  const [reloading, setReloading] = useState(false);
  const [bannerError, setBannerError] = useState('');
  const reloadTimerRef = useRef<number | null>(null);

  const loadAll = useCallback(async () => {
    try {
      const [upList, mapList, svc] = await Promise.all([
        apiClient.listUpstreams(),
        apiClient.listMappings(),
        apiClient.getServiceStatus(),
      ]);
      setUpstreams(upList ?? []);
      setMappings(mapList ?? []);
      setServiceStatus(svc.status);
      setLogs(svc.logs ?? []);
      setAuthed(true);
      setBannerError('');
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        setAuthed(false);
        return;
      }
      setBannerError(err instanceof Error ? err.message : '加载数据失败');
      setAuthed(true);
    }
  }, []);

  useEffect(() => {
    setUnauthorizedHandler(() => setAuthed(false));
    void loadAll();
    return () => {
      setUnauthorizedHandler(null);
      if (reloadTimerRef.current !== null) {
        window.clearTimeout(reloadTimerRef.current);
      }
    };
  }, [loadAll]);

  async function handleReload() {
    setReloading(true);
    setBannerError('');
    try {
      const res = await apiClient.reloadService();
      setServiceStatus(res.status);
      setLogs(res.logs ?? []);
      if (reloadTimerRef.current !== null) {
        window.clearTimeout(reloadTimerRef.current);
      }
      reloadTimerRef.current = window.setTimeout(() => {
        reloadTimerRef.current = null;
        void loadAll();
      }, 450);
    } catch (err) {
      setBannerError(err instanceof Error ? err.message : '重载服务失败');
    } finally {
      setReloading(false);
    }
  }

  async function handleLogout() {
    try {
      await apiClient.logout();
    } finally {
      setAuthed(false);
    }
  }

  if (authed === null) {
    return (
      <div className="min-h-screen flex items-center justify-center bg-slate-950 text-sm text-slate-400">
        正在加载控制面板...
      </div>
    );
  }

  if (!authed) {
    return <LoginView onSuccess={() => void loadAll()} />;
  }

  return (
    <div className="min-h-screen bg-slate-950 text-slate-100">
      <header className="border-b border-slate-800 bg-slate-900/70 backdrop-blur">
        <div className="mx-auto max-w-6xl px-4 py-3.5 flex items-center justify-between gap-4">
          <div className="flex items-center gap-2.5">
            <div className="flex h-9 w-9 items-center justify-center rounded-lg bg-indigo-500/15 text-indigo-400 border border-indigo-500/30">
              <ShieldCheck className="h-5 w-5" />
            </div>
            <div>
              <h1 className="text-base font-semibold text-slate-100">HomeProxy</h1>
              <p className="text-[11px] text-slate-400">多出口 VPN 网关管理面板</p>
            </div>
          </div>

          <div className="flex items-center gap-2">
            <button
              type="button"
              onClick={() => setTab('mappings')}
              className={`inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-medium transition-colors cursor-pointer ${
                tab === 'mappings'
                  ? 'bg-indigo-600 text-white'
                  : 'text-slate-300 hover:bg-slate-800'
              }`}
            >
              <Network className="h-3.5 w-3.5" />
              端口映射 ({mappings.length})
            </button>
            <button
              type="button"
              onClick={() => setTab('upstreams')}
              className={`inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-medium transition-colors cursor-pointer ${
                tab === 'upstreams'
                  ? 'bg-indigo-600 text-white'
                  : 'text-slate-300 hover:bg-slate-800'
              }`}
            >
              <Server className="h-3.5 w-3.5" />
              上游代理池 ({upstreams.length})
            </button>
            <button
              type="button"
              onClick={handleLogout}
              title="退出登录"
              className="ml-2 inline-flex items-center gap-1 rounded-lg border border-slate-700 px-2.5 py-1.5 text-xs text-slate-300 hover:bg-slate-800 cursor-pointer"
            >
              <LogOut className="h-3.5 w-3.5" />
              退出
            </button>
          </div>
        </div>
      </header>

      <main className="mx-auto max-w-6xl px-4 py-6 space-y-6">
        <ServiceStatusBar
          status={serviceStatus}
          logs={logs}
          reloading={reloading}
          onReload={() => void handleReload()}
        />

        {bannerError && (
          <div className="rounded-lg border border-rose-500/30 bg-rose-500/10 px-4 py-2.5 text-xs text-rose-300">
            {bannerError}
          </div>
        )}

        {tab === 'mappings' ? (
          <MappingsPanel
            mappings={mappings}
            upstreams={upstreams}
            onRefresh={loadAll}
          />
        ) : (
          <UpstreamsPanel upstreams={upstreams} onRefresh={loadAll} />
        )}
      </main>
    </div>
  );
}

export default App;
