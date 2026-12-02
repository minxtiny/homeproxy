export type UpstreamProtocol = 'http' | 'socks5';
export type InboundType = 'shadowsocks' | 'vless';
export type UpstreamStatus = 'unknown' | 'healthy' | 'unhealthy';

export interface UpstreamProxy {
  id: string;
  name: string;
  protocol: UpstreamProtocol;
  host: string;
  port: number;
  username?: string;
  has_password: boolean;
  status: UpstreamStatus;
  exit_ip?: string;
  latency_ms?: number;
  last_checked_at?: number;
  created_at: number;
  updated_at: number;
}

export interface CreateUpstreamInput {
  name?: string;
  protocol: UpstreamProtocol;
  host: string;
  port: number;
  username?: string;
  password?: string;
}

export interface ParseErrorItem {
  line: number;
  message: string;
}

export interface BatchImportResponse {
  created: UpstreamProxy[];
  errors?: ParseErrorItem[];
}

export interface ProbeResult {
  healthy: boolean;
  exit_ip?: string;
  latency_ms: number;
  error?: string;
  checked_at: number;
}

export interface CheckUpstreamResponse {
  upstream: UpstreamProxy;
  probe: ProbeResult;
}

export interface PortMapping {
  id: string;
  name: string;
  listen_port: number;
  inbound_type: InboundType;
  credential: string;
  method?: string;
  upstream_id: string;
  enabled: boolean;
  block_quic: boolean;
  created_at: number;
  updated_at: number;
}

export interface SaveMappingInput {
  name?: string;
  listen_port: number;
  inbound_type: InboundType;
  credential: string;
  method?: string;
  upstream_id: string;
  enabled: boolean;
  block_quic: boolean;
}

export interface ServiceStatus {
  running: boolean;
  pid?: number;
  config_path: string;
  last_error?: string;
  active_mappings: number;
}

export interface ServiceStateResponse {
  status: ServiceStatus;
  logs: string[];
}

export interface ClientConfigResponse {
  share_url: string;
  singbox_config: Record<string, unknown>;
  filename: string;
}
