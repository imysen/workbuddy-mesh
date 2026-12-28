import type {AccountRow, Availability, Execution, Receipt, Settlement} from './api/contracts';

export const accountName = (row: AccountRow) =>
  row.account.nickname || row.label || row.account.accountRef;

export const accountConcurrency = ({account}: AccountRow) =>
  `${account.inFlight} / ${account.capacity === 0 ? '不限' : account.capacity}`;

export const accountState: Record<Availability, string> = {
  clock_skew: '节点时间异常',
  version_low: '节点版本过低', protocol_incompatible: '通信协议不兼容', version_invalid: '节点版本无效',
  session_dead: '会话异常 · 12153',
  revoked: '凭据已撤销',
  renew_rejected: '续期被拒',
  auth_pending: '授权待核验',
  auth_review: '授权需人工确认',
  gateway_error: '网关鉴权异常',
  upstream_error: '上游服务异常',
  removing: '待确认移除',
  network_error: '上游网络异常',
  ready: '可用',
  busy: '并发已满',
  queued: '请求限流 / 排队',
  refresh_unknown: '续期结果未知',
  expired: '授权失效',
  exhausted: '积分耗尽',
  restricted: '账号受限',
  disabled: '已停用',
  unavailable: '暂不可用',
  offline: '节点离线',
  stale: '快照过期',
  lease_expired: '租约过期',
  unknown_quota: '积分待核对',
  draining: '暂停接单',
  no_model: '无可用模型',
};
export function healthTone(state: Availability) {
  if (state === 'ready') return 'good';
  if (['restricted','expired','revoked','session_dead','renew_rejected'].includes(state)) return 'critical';
  if (['clock_skew','offline','lease_expired','version_low','protocol_incompatible','version_invalid','stale','draining'].includes(state)) return 'node';
  if (['auth_review','refresh_unknown','network_error','gateway_error','upstream_error','unavailable','removing'].includes(state)) return 'review';
  if (['disabled','exhausted'].includes(state)) return 'neutral';
  return 'waiting';
}
export function healthClass(state: Availability) {
  return 'tag health ' + healthTone(state);
}
export const healthAdvice: Partial<Record<Availability,string>> = {
  queued:'等待上游解除限流或结束排队，无需重新扫码。',
  exhausted:'请检查积分批次和到账情况，无需重新扫码。',
  stale:'请先检查节点连接和快照更新时间。',
  offline:'请先恢复节点连接，再核对账号状态。',
  clock_skew:'请核对两端授时及网络延迟；时间恢复后自动重新申请租约。',
  refresh_unknown:'续期结果不明，已停止重试。请在原节点确认后重新扫码。',
  lease_expired:'节点与中控恢复通信后会重新申请租约。',
  auth_pending:'即将自动进行一次只读复核。不会重发聊天请求或轮换令牌。',
  auth_review:'未能确认原接口的权限，已暂停自动复核。请查看失败记录，必要时重新扫码。',
  expired:'请在原节点用原账号重新扫码。', revoked:'当前凭据已被撤销，请重新扫码授权。',
  renew_rejected:'上游拒绝续期，请重新扫码。', session_dead:'上游返回 12153，已停止自动续期。请重新扫码。',
  restricted:'上游提示账号限制，请先通过官方客户端核实。',
  gateway_error:'网关返回了鉴权错误，暂不能据此判断账号失效。',
  network_error:'请检查节点网络，凭据仍保留。', upstream_error:'请等待上游服务恢复。',
  unknown_quota:'展示最近一次余额，调度前会核对当前可用积分。',
  removing:'等待节点确认清除凭据，请恢复连接后重试移除。',
};
export function stateTone(state: Availability) {
  if (state === 'ready') return 'online';
  if (['disabled','exhausted'].includes(state)) return '';
  return healthTone(state) === 'waiting' ? 'pending' : 'offline';
}
export const settlements: Record<Settlement, string> = {
  pending: '待核对',
  confirmed: '已确认',
  no_charge: '不计费',
};
export const phases: Record<Receipt['phase'], string> = {
  before_send: '发送前',
  sent: '已发出',
  streaming: '正在传输',
  finished: '已完成',
};
const executionStates: Record<Execution['state'], string> = {
  reserved: '已预留',
  dispatched: '已派发',
  running: '执行中',
  finished: '已结束',
  unknown: '结果未知',
};
const outcomes: Record<Receipt['outcome'], string> = {
  succeeded: '成功',
  rejected: '已拒绝',
  failed: '失败',
  cancelled: '已取消',
  unknown: '结果未知',
};
export function resultOf(row: Execution) {
  if (row.conflict) return '回执冲突';
  return row.receipt ? outcomes[row.receipt.outcome] : executionStates[row.state];
}
export function settledCost(row: Execution) {
  if (row.conflict || row.settlement === 'pending') return null;
  if (row.settlement === 'no_charge') return '0';
  return row.supplement?.credits ?? row.receipt?.usage?.credits ?? null;
}
export function evidenceBlocked(row: Execution) {
  const receipt = row.receipt;
  if (row.conflict) return '回执存在冲突，已暂停补录。';
  if (receipt?.outcome === 'unknown') return '执行结果未知，暂不能补录。';
  if (row.settlement !== 'pending' || row.supplement || receipt?.usage?.credits != null)
    return '已有计费结论，无需补录。';
  if (!receipt) return '还没有收到终态回执，暂不能补录。';
  if (receipt.phase === 'before_send' || receipt.actualAccountRef == null)
    return '尚未核实实际执行账号，暂不能补录。';
  if (
    receipt.actualAccountRef !== row.accountRef ||
    receipt.accountRef !== row.accountRef ||
    receipt.executionId !== row.executionId ||
    receipt.requestId !== row.requestId ||
    receipt.nodeId !== row.nodeId ||
    receipt.epoch !== row.epoch ||
    receipt.ownerEpoch !== row.ownerEpoch
  ) {
    return '回执与派单归属不一致，暂不能补录。';
  }
  return '';
}
