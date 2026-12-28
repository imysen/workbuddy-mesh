export type Credits = string | null;

export interface Overview {
  asOf: string;
  onlineNodes: number;
  readyAccounts: number;
  unknownBalances: number;
  knownCredits: Credits;
  pendingCount: number;
  models: string[];
  requestCount: number;
  inputTokens: number | null;
  outputTokens: number | null;
  confirmedCredits: Credits;
}

export interface CreditPackage {
  packageRef: string;
  remainingCredits: Credits;
  expiresAt: string | null;
}

export type AccountState =
  | 'session_dead'
  | 'auth_pending'
  | 'auth_review'
  | 'gateway_error'
  | 'upstream_error'
  | 'revoked'
  | 'renew_rejected'
  | 'network_error'
  | 'ready'
  | 'busy'
  | 'queued'
  | 'refresh_unknown'
  | 'expired'
  | 'exhausted'
  | 'restricted'
  | 'disabled'
  | 'unavailable';
export type Availability =
  | AccountState
  | 'clock_skew'
  | 'removing'
  | 'version_low' | 'protocol_incompatible' | 'version_invalid'
  | 'offline'
  | 'stale'
  | 'lease_expired'
  | 'unknown_quota'
  | 'draining'
  | 'no_model';

export interface CheckinEntry {
  due?: string;
  verify?: boolean;
  accountRef: string;
  source: 'manual' | 'login' | 'scheduled';
  state: string;
  at: string;
}
export interface CheckinPlan {
  enabled: boolean;
  login: boolean;
  hours: number[];
}
export interface LimitInfo {
  startedAt?: string;
  reason?: 'modelLimited' | 'modelBusy' | 'modelUnavailable' | 'upstreamQueued';
}
export interface ModelLimit extends LimitInfo {
  model: string;
  accountRef: string;
  nodeId: string;
  until: string;
}
export interface AccountRow {
  checkin?: CheckinEntry;
  label: string;
  nodeId: string;
  isEnabled: boolean;
  generatedAt: string;
  availability: Availability;
  availableCredits: Credits;
  nextExpiry: string | null;
  account: {
    accountRef: string;
    ownerEpoch: number;
    state: AccountState;
    reviewAt?: string;
    reviewResult?: 'quota_ok' | 'denied' | 'inconclusive';
    credentialExpiresAt?: string;
    nickname?: string;
    modelLimits?: Record<string, string>;
    modelLimitInfo?: Record<string, LimitInfo>;
    models: string[];
    capacity: number;
    inFlight: number;
    quotaObservedAt: string | null;
    packages: CreditPackage[] | null;
  };
}

export type Authorization = {
  authorizationId: string;
  nodeId: string;
  expiresAt: string;
  errorCode?: string;
} & (
  | {status: 'pending'; verificationUri: string}
  | {status: 'authorized'; accountRef: string}
  | {status: 'denied' | 'expired' | 'failed'}
);

export interface Rate {hit:number; miss:number; output:number}
export interface Price {peak:Rate; offPeak:Rate}
export interface Advanced {
  accountLimit?:number; limitAction?:'block'|'warn';
  concurrency:number; softSeconds:number; backoffSeconds:number; emptySeconds:number;
  failures:number; breakSeconds:number; breakMaxSeconds:number; firstSeconds:number;
  reasoningFallback:boolean; gzip:boolean; http2:boolean; forwardIp:boolean;
  userAgent:string; clientName:string; clientVersion:string; cliVersion:string;
  cleanupSeconds:number; creditFloor:number; idleWeight:number; idleMax:number;
  expiryHours:number; exploreSeconds:number; bodyMiB:number;
  aliases:Record<string,string>; prices:Record<string,Price>;
}
export interface Policy {
  advanced?:Advanced;
  version: number;
  strategy: 'earliest_expiry' | 'least_busy';
  stickySeconds: number;
  snapshotTtlSeconds: number;
  quotaTtlSeconds: number;
}

export interface ApiKey {
  keyId: string;
  name: string;
  prefix: string;
  models: string[];
  isRevoked: boolean;
}

interface Assignment {
  executionId: string;
  requestId: string;
  nodeId: string;
  epoch: number;
  accountRef: string;
  ownerEpoch: number;
}

export interface Receipt extends Assignment {
  actualAccountRef: string | null;
  outcome: 'succeeded' | 'rejected' | 'failed' | 'cancelled' | 'unknown';
  phase: 'before_send' | 'sent' | 'streaming' | 'finished';
  finishedAt: string;
  errorCode: string | null;
  retryAfterSeconds?: number;
  usage: {cachedTokens?:number; inputTokens: number | null; outputTokens: number | null; credits: Credits} | null;
}

export interface Evidence {
  evidenceRef: string;
  credits: string;
}
export type Settlement = 'pending' | 'confirmed' | 'no_charge';
export interface TrendPoint {
  at: string;
  balance: Credits;
  cost: Credits;
  unknown: number;
}
export interface FlowAmounts {
  income: Credits;
  expense: string;
  net: Credits;
}
export interface CreditFlow {
  total: FlowAmounts;
  points: (FlowAmounts & {at: string})[];
}
export interface Trend {
  flow?: CreditFlow;
  points: TrendPoint[];
  limits: ModelLimit[];
}
export interface Execution extends Assignment {
  estimatedCny?:number;
  keyId?: string;
  keyPrefix?: string;
  keyName?: string;
  conflict?: boolean;
  model: string;
  createdAt: string;
  deadline: string;
  state: 'reserved' | 'dispatched' | 'running' | 'finished' | 'unknown';
  slotReleasedAt: string | null;
  settlement: Settlement;
  receipt: Receipt | null;
  supplement?: Evidence;
  supplementedAt?: string;
}
export interface ExecutionPage {
  items: Execution[];
  nextCursor: string | null;
}
export interface ExecutionFilter {
  from?: string;
  to?: string;
  keyId?: string;
  model?: string;
  accountRef?: string;
  nodeId?: string;
  settlement?: Settlement | '';
  requestId?: string;
  cursor?: string;
  limit?: number;
}
