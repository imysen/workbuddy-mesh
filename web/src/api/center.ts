import type {
  Trend,
  AccountRow,
  ApiKey,
  Authorization,
  CreditPackage,
  Evidence,
  ExecutionFilter,
  ExecutionPage,
  Overview,
  Policy,
} from './contracts';

export class ApiError extends Error {
  readonly status: number;
  readonly code: string;
  constructor(status: number, code: string, message: string) {
    super(message);
    this.status = status;
    this.code = code;
  }
}

export type NodeState = 'clock_skew' | 'version_low' | 'protocol_incompatible' | 'version_invalid' | 'online' | 'offline' | 'pending' | 'disabled';

export interface SshSettings {
  user: string;
  port: number;
  hostKeySha256: string;
  enabled: boolean;
}

export interface Registration {
  auto?: boolean;
  name: string;
  nodeId: string;
  wireGuardIp: string;
}

export interface MeshNode extends Registration {
  managed?: boolean;
  enrollCommand?: string;
  installerUrl?: string;
  bootstrap?: string;
  wgConfig?: string;
  isEnabled: boolean;
  state: NodeState;
  clockOffsetMs?: number;
  certificateSha256: string;
  version: string;
  protocol?: number;
  versionIssue?: string;
  targetVersion?: string;
  targetRelease?: string;
  updateState?: 'current' | 'available' | 'ahead' | 'incompatible' | 'unknown';
  arch: string;
  lastSeenAt: string | null;
  uptimeSeconds: number;
  ssh: SshSettings & {keyAvailable: boolean};
}

export interface ModelCatalog {
  models: string[];
  source: 'upstream' | 'stale' | 'snapshot' | 'demo';
  updatedAt: string | null;
  cached: boolean;
  attempts: number;
  partial: boolean;
  stopped: boolean;
}

export interface InstallInfo {
  command: string;
  config: string;
  releaseReady: boolean;
  detail: string;
}

export interface AuditEvent {
  time: string;
  action: string;
  nodeId: string;
  result: string;
}

export interface RequestPolicy {
  version: number;
  mode: 'passthrough' | 'append' | 'replace';
  prompt: string;
  replaceIdentity: boolean;
  identity: string;
  historyTurns: number;
  stripNames: boolean;
  blockedModels: string[];
}

export interface AssetSettings {
  version: number;
  mode: 'inherit' | 'local' | 'custom';
  baseUrl: string;
  effectiveUrl: string;
}

interface Session {
  gatewayManaged?: boolean;
  isAuthenticated: boolean;
  csrfToken: string;
}

const base = '/api/v1';
const nodePath = (id: string) => `/nodes/${encodeURIComponent(id)}`;
let csrfToken = '';
let sessionRequest = 0;
let gatewayManaged = false;

export const errorText = (error: unknown) =>
  error instanceof Error ? error.message : '操作失败，请重试。';

async function request<T>(path: string, method = 'GET', body?: unknown): Promise<T> {
  const headers = new Headers({Accept: 'application/json'});
  if (method !== 'GET') headers.set('X-CSRF-Token', csrfToken);
  if (body !== undefined) headers.set('Content-Type', 'application/json');
  const response = await fetch(base + path, {
    method,
    headers,
    credentials: 'same-origin',
    cache: 'no-store',
    redirect: 'error',
    signal: AbortSignal.timeout(
      path.endsWith('/upgrade') ? 245000 : path === '/nodes' && method === 'POST' ? 45000 : 20000,
    ),
    body: body === undefined ? undefined : JSON.stringify(body),
  }).catch(() => {
    throw new Error('无法连接中控，请检查网络和服务状态。');
  });
  if (response.status === 204) return undefined as T;
  const result = await response.json().catch(() => undefined);
  if (!response.ok) {
    // SSH 二次验证失败不必刷新会话；登录过期和跨标签页切换会话时再检查。
    if (
      (path !== '/session' || method === 'DELETE') &&
      (response.status === 401 || result?.errorCode === 'csrf')
    ) {
      window.dispatchEvent(new Event('mesh:verify-session'));
    }
    throw new ApiError(
      response.status,
      result?.errorCode ?? '',
      result?.message || `中控返回 ${response.status}，请刷新后重试。`,
    );
  }
  if (result === undefined || (result === null && !path.endsWith('/packages')))
    throw new Error('中控返回了无效的数据，请检查服务地址。');
  return result as T;
}

async function session(password?: string) {
  const revision = ++sessionRequest;
  const result =
    password === undefined
      ? await request<Session>('/session')
      : await request<Session>('/session', 'POST', {password});
  if (revision === sessionRequest) {
    csrfToken = result.csrfToken;
    gatewayManaged = result.gatewayManaged === true;
  }
  return result.isAuthenticated;
}

export const center = {
  gatewayManaged: () => gatewayManaged,
  session,
  logout: () => request<void>('/session', 'DELETE'),
  nodes: () => request<MeshNode[]>('/nodes'),
  releases: () =>
    request<{
      centerVersion: string;
      minimumWorkerVersion?: string;
      supportedProtocols?: number[];
      activeRelease?: {version: string; release?: string} | null;
      autoEnroll: boolean;
      settings: {manifestUrl: string};
      assets?: AssetSettings;
      releases: {version: string; centerVersion: string; workerVersion: string; workerProtocol: number; compatible: boolean; active: boolean; publishedAt?: string}[];
    }>('/settings'),
  saveAssets: ({version, mode, baseUrl}: AssetSettings, password: string) =>
    request<AssetSettings>('/settings/cdn', 'PUT', {
      version, mode, baseUrl: mode === 'custom' ? baseUrl.trim() : '', password,
    }),
  sync: (preview = false) => request<{manifest: {version: string; centerVersion?: string; workerProtocol?: number; release?: string}}>('/releases/sync', 'POST', {preview}),
  activate: (version: string) => request('/releases/activate', 'POST', {version}),
  reissue: (id: string, password: string) => request<MeshNode>(nodePath(id) + '/reissue', 'POST', {password}),
  pair: (id: string, password: string) => request<MeshNode>(nodePath(id) + '/pair', 'POST', {password}),
  upgrade: (id: string, password: string, force = false, version = '') => request<{skipped?: boolean; version: string}>(nodePath(id) + '/upgrade', 'POST', {password, force, version}),
  createNode: (fields: Registration) =>
    request<MeshNode>(
      '/nodes',
      'POST',
      fields.auto ? {auto: true, name: fields.name, nodeId: fields.nodeId} : fields,
    ),
  enable: (id: string, isEnabled: boolean) => request<MeshNode>(nodePath(id), 'PATCH', {isEnabled}),
  retire: (id: string, confirm: string, certificateSha256: string, password: string) =>
    request<void>(nodePath(id) + '/retire', 'POST', {confirm, certificateSha256, password}),
  removeAccount: (ref: string, ownerEpoch: number, password: string) =>
    request<void>('/accounts/' + encodeURIComponent(ref), 'DELETE', {ownerEpoch, password}),
  remove: (id: string) => request<void>(nodePath(id), 'DELETE'),
  install: (id: string) => request<InstallInfo>(`${nodePath(id)}/install`),
  confirm: (id: string, certificateSha256: string) =>
    request<MeshNode>(`${nodePath(id)}/confirm`, 'POST', {certificateSha256}),
  ssh: (id: string, settings: SshSettings, password: string) =>
    request<MeshNode>(`${nodePath(id)}/ssh`, 'PUT', {...settings, password}),
  async terminal(id: string, password: string) {
    const path = `${nodePath(id)}/terminal`;
    const {ticket} = await request<{ticket: string}>(path, 'POST', {password});
    const url = new URL(base + path, location.origin);
    url.protocol = location.protocol === 'https:' ? 'wss:' : 'ws:';
    return new WebSocket(url, ['mesh.ssh.v1', `ticket.${ticket}`]);
  },
  audit: () => request<AuditEvent[]>('/audit'),
  trend: (range: string) => request<Trend>(`/trend?range=${range}`),
  modelCatalog: () => request<ModelCatalog>('/models/catalog'),
  refreshModels: () => request<ModelCatalog>('/models/refresh', 'POST', {}),
  overview: () => request<Overview>('/overview'),
  accounts: () => request<AccountRow[]>('/accounts'),
  labelAccount: (ref: string, label: string) =>
    request<void>(`/accounts/${encodeURIComponent(ref)}/label`, 'PUT', {label}),
  setAccountEnabled: (ref: string, isEnabled: boolean) =>
    request<void>(`/accounts/${encodeURIComponent(ref)}`, 'PATCH', {isEnabled}),
  packages: (ref: string) =>
    request<CreditPackage[] | null>(`/accounts/${encodeURIComponent(ref)}/packages`),
  authorize: (nodeId: string, accountRef?: string) =>
    request<Authorization>(`${nodePath(nodeId)}/authorizations`, 'POST', accountRef ? {accountRef} : {}),
  cancelAuthorization: (id: string) => request<void>(`/authorizations/${encodeURIComponent(id)}`, 'DELETE'),
  progress: (id: string) => request<Authorization>(`/authorizations/${encodeURIComponent(id)}`),
  requestPolicy: () => request<RequestPolicy>('/settings/requests'),
  saveRequestPolicy: (data: RequestPolicy) => request<RequestPolicy>('/settings/requests', 'PUT', data),
  policy: () => request<Policy>('/policy'),
  updatePolicy: (policy: Policy) => request<Policy>('/policy', 'PUT', policy),
  keys: () => request<ApiKey[]>('/keys'),
  createKey: (name: string, models: string[]) =>
    request<{key: ApiKey; secret: string}>('/keys', 'POST', {name, models}),
  revokeKey: (keyId: string) => request<void>(`/keys/${encodeURIComponent(keyId)}`, 'DELETE'),
  executions: (filter: ExecutionFilter = {}) => {
    const params = new URLSearchParams();
    for (const [key, value] of Object.entries(filter)) if (value) params.set(key, String(value));
    return request<ExecutionPage>(`/executions${params.size ? '?' + params : ''}`);
  },
  settle: (id: string, evidence: Evidence) =>
    request<void>(`/executions/${encodeURIComponent(id)}/settlement`, 'PUT', evidence),
};
