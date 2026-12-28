import type {
  Trend,
  AccountRow,
  CheckinPlan,
  CheckinEntry,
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
  remark?: string;
  auto?: boolean;
  name: string;
  nodeId: string;
  wireGuardIp: string;
}

export type UpdateState = 'current' | 'available' | 'ahead' | 'incompatible' | 'unknown';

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
  updateState?: UpdateState;
  arch: string;
  lastSeenAt: string | null;
  uptimeSeconds: number;
  machine?: {os:string; kernel?:string; cpus:number; memoryMiB?:number; mode:'binary'|'docker';
    egress?: {ip:string; location?:string; isp?:string; checkedAt:string}};
  sla?: {start:string; online:number; samples:number; hourly:(number|null)[]};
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

export interface UsageCount {
  requests:number; successful:number; failed:number; input:number; output:number; missing:number;
  cost:number; priced:number; credits:number; pending:number;
}
export type UsageEntry=UsageCount & {name:string; detail:string};
export type UsageData=Record<'today'|'week'|'period',UsageCount> & Record<'buckets'|'models'|'keys'|'nodes'|'accounts'|'pairs',Record<string,UsageEntry>>;
interface Session {
  totpEnabled?:boolean;
  passkeyEnabled?: boolean;
  isAuthenticated: boolean;
  csrfToken: string;
}

const base = '/api/v1';
const nodePath = (id: string) => `/nodes/${encodeURIComponent(id)}`;
let csrfToken = '';
let sessionRequest = 0;
let passkeyEnabled = false;
let totpEnabled = false;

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

export function supportsPasskey() {
  return window.isSecureContext && typeof PublicKeyCredential !== 'undefined' &&
    typeof PublicKeyCredential.parseRequestOptionsFromJSON === 'function' &&
    typeof PublicKeyCredential.parseCreationOptionsFromJSON === 'function' &&
    typeof PublicKeyCredential.prototype.toJSON === 'function' && !!navigator.credentials;
}

async function promptPasskey(password?: string) {
  if (!supportsPasskey()) throw Error('当前浏览器或访问地址不支持通行密钥。');
  const setup = password !== undefined;
  const path = setup ? '/settings/passkey' : '/session/passkey';
  const {publicKey} = await request<{publicKey: PublicKeyCredentialCreationOptionsJSON | PublicKeyCredentialRequestOptionsJSON}>(
    path, 'POST', setup ? {password} : {},
  );
  try {
    const credential = setup
      ? await navigator.credentials.create({publicKey: PublicKeyCredential.parseCreationOptionsFromJSON(publicKey as PublicKeyCredentialCreationOptionsJSON)})
      : await navigator.credentials.get({publicKey: PublicKeyCredential.parseRequestOptionsFromJSON(publicKey)});
    if (credential instanceof PublicKeyCredential) return credential.toJSON();
  } catch (error) {
    if (error instanceof DOMException && error.name === 'NotAllowedError')
      throw Error('通行密钥验证已取消或超时，请重试。');
  }
  throw Error('无法使用通行密钥，请检查设备与访问域名。');
}

async function session(password?: string | null) {
  const revision = ++sessionRequest;
  const result =
    password === null
      ? await request<Session>('/session/passkey', 'PUT', {credential: await promptPasskey()})
      : password === undefined
      ? await request<Session>('/session')
      : await request<Session>('/session', 'POST', {password});
  if (revision === sessionRequest) {
    csrfToken = result.csrfToken;
    passkeyEnabled = result.passkeyEnabled === true;
    totpEnabled = result.totpEnabled === true;
  }
  return result.isAuthenticated;
}

export const center = {
  hasPasskey: () => passkeyEnabled && supportsPasskey(),
  passkey: () => request<{enabled:boolean; available:boolean}>('/settings/passkey'),
  enablePasskey: async (password:string) => request<void>('/settings/passkey','PUT',{credential:await promptPasskey(password)}),
  disablePasskey: (password:string) => request<void>('/settings/passkey','DELETE',{password}),
  hasTotp: () => totpEnabled,
  totp: () => request<{enabled:boolean; demo?:boolean}>('/settings/totp'),
  startTotp: (password:string) => request<{uri:string}>('/settings/totp','POST',{password}),
  enableTotp: (code:string) => request<void>('/settings/totp','PUT',{code}),
  disableTotp: (password:string) => request<void>('/settings/totp','DELETE',{password}),
  capacity: () => request<{limit:number;action:'warn'|'block';counts:Record<string,number>;pending:Record<string,number>}>('/account-capacity'),
  usage: (start:string,end:string) => request<UsageData>('/usage?'+new URLSearchParams({start,end})),
  session,
  logout: () => request<void>('/session', 'DELETE'),
  checkNode: (id: string) => request<{node: MeshNode; latencyMs:number}>(nodePath(id) + '/check', 'POST'),
  nodes: () => request<MeshNode[]>('/nodes'),
  releases: () =>
    request<{
      centerVersion: string;
      minimumWorkerVersion?: string;
      supportedProtocols?: number[];
      activeRelease?: {version: string; centerVersion?: string; release?: string} | null;
      centerUpdateState?: UpdateState;
      workerVersions?: {version: string; protocol: number; count: number; state: UpdateState | ''}[];
      autoEnroll: boolean;
      settings: {manifestUrl: string};
      assets?: AssetSettings;
    }>('/settings'),
  saveAssets: ({version, mode, baseUrl}: AssetSettings, password: string) =>
    request<AssetSettings>('/settings/cdn', 'PUT', {
      version, mode, baseUrl: mode === 'custom' ? baseUrl.trim() : '', password,
    }),
  sync: (preview = false) => request<{manifest: {version: string; centerVersion?: string; workerProtocol?: number; release?: string}}>('/releases/sync', 'POST', {preview}),
  enrollment: (id: string) => request<{enrollCommand: string} | undefined>(nodePath(id) + '/enrollment', 'POST', {}),
  reissue: (id: string) => request<MeshNode>(nodePath(id) + '/reissue', 'POST', {replaceWireGuard: true}),
  pair: (id: string) => request<MeshNode>(nodePath(id) + '/pair', 'POST', {}),
  upgrade: (id: string, password: string, force = false, version = '') => request<{skipped?: boolean; version: string}>(nodePath(id) + '/upgrade', 'POST', {password, force, version}),
  createNode: (fields: Registration) =>
    request<MeshNode>(
      '/nodes',
      'POST',
      fields.auto ? {auto: true, name: fields.name, nodeId: fields.nodeId, remark: fields.remark} : fields,
    ),
  setNodeRemark: (id: string, remark: string) => request<MeshNode>(nodePath(id) + '/remark', 'PUT', {remark}),
  renameNode: (id: string, name: string) => request<MeshNode>(nodePath(id) + '/name', 'PUT', {name}),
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
  checkin: (accountRefs: string[]) => request<{queued:number; skipped:number}>('/checkins','POST',{accountRefs}),
  checkins: (ref='') => request<{plan:CheckinPlan; logs:CheckinEntry[]}>('/checkins'+(ref?'?accountRef='+encodeURIComponent(ref):'')),
  saveCheckinPlan: (plan:CheckinPlan) => request<CheckinPlan>('/settings/checkin','PUT',plan),
  syncProfile: (ref: string) => request<void>(`/accounts/${encodeURIComponent(ref)}/profile`, 'POST'),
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
