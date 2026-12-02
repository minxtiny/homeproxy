import type {
  BatchImportResponse,
  CheckUpstreamResponse,
  ClientConfigResponse,
  CreateUpstreamInput,
  PortMapping,
  SaveMappingInput,
  ServiceStateResponse,
  UpstreamProtocol,
  UpstreamProxy,
} from '../types/api';

export class ApiError extends Error {
  status: number;

  constructor(status: number, message: string) {
    super(message);
    this.status = status;
  }
}

type UnauthorizedHandler = () => void;
let onUnauthorized: UnauthorizedHandler | null = null;

export function setUnauthorizedHandler(handler: UnauthorizedHandler | null): void {
  onUnauthorized = handler;
}

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const headers = new Headers(init?.headers);
  if (init?.body && !headers.has('Content-Type')) {
    headers.set('Content-Type', 'application/json');
  }

  const res = await fetch(path, {
    ...init,
    headers,
    credentials: 'include',
  });

  if (res.status === 401) {
    onUnauthorized?.();
  }

  const text = await res.text();
  let data: Record<string, unknown> | null = null;
  if (text) {
    try {
      data = JSON.parse(text) as Record<string, unknown>;
    } catch {
      data = null;
    }
  }

  if (!res.ok) {
    const msg =
      data && typeof data.error === 'string'
        ? data.error
        : `请求失败 (${res.status})`;
    throw new ApiError(res.status, msg);
  }

  return (data as unknown) as T;
}

export const apiClient = {
  login(token: string) {
    return request<{ ok: boolean }>('/api/auth/login', {
      method: 'POST',
      body: JSON.stringify({ token }),
    });
  },

  logout() {
    return request<{ ok: boolean }>('/api/auth/logout', {
      method: 'POST',
    });
  },

  listUpstreams() {
    return request<UpstreamProxy[]>('/api/upstreams');
  },

  createUpstream(input: CreateUpstreamInput) {
    return request<UpstreamProxy>('/api/upstreams', {
      method: 'POST',
      body: JSON.stringify(input),
    });
  },

  batchImportUpstreams(text: string, defaultProtocol: UpstreamProtocol) {
    return request<BatchImportResponse>('/api/upstreams/batch', {
      method: 'POST',
      body: JSON.stringify({ text, default_protocol: defaultProtocol }),
    });
  },

  checkUpstream(id: string) {
    return request<CheckUpstreamResponse>(`/api/upstreams/${encodeURIComponent(id)}/check`, {
      method: 'POST',
    });
  },

  deleteUpstream(id: string) {
    return request<{ ok: boolean }>(`/api/upstreams/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    });
  },

  listMappings() {
    return request<PortMapping[]>('/api/mappings');
  },

  createMapping(input: SaveMappingInput) {
    return request<PortMapping>('/api/mappings', {
      method: 'POST',
      body: JSON.stringify(input),
    });
  },

  updateMapping(id: string, input: SaveMappingInput) {
    return request<PortMapping>(`/api/mappings/${encodeURIComponent(id)}`, {
      method: 'PUT',
      body: JSON.stringify(input),
    });
  },

  deleteMapping(id: string) {
    return request<{ ok: boolean }>(`/api/mappings/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    });
  },

  getClientConfig(id: string) {
    return request<ClientConfigResponse>(`/api/mappings/${encodeURIComponent(id)}/client-config`);
  },

  getServiceStatus() {
    return request<ServiceStateResponse>('/api/service/status');
  },

  reloadService() {
    return request<ServiceStateResponse>('/api/service/reload', {
      method: 'POST',
    });
  },
};
