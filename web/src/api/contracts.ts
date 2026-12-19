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

export interface AccountRow {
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
    modelLimits?: Record<string, string>;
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

export interface Policy {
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
  usage: {inputTokens: number | null; outputTokens: number | null; credits: Credits} | null;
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
export interface Trend {
  points: TrendPoint[];
  limits: {model: string; nodeId: string; accountRef: string; until: string}[];
}
export interface Execution extends Assignment {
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
