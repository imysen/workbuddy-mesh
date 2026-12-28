import {Choice} from '@/components/Choice';
import {Users, CircleCheck, TriangleAlert, CirclePause, Clock, Wallet, Server, RefreshCw, Plus} from 'lucide-react';
import {StatCard, PageHeader} from '@/components/shared';
import {useEffect, useState} from 'react';
import {center} from '@/api/center';
import type {AccountRow,CreditPackage} from '@/api/contracts';
import {amount, hashParam, timestamp} from '@/utils';
import {accountConcurrency, accountName, accountState, healthClass, healthTone, healthAdvice} from '@/labels';
import {AddAccountDialog} from '@/components/AddAccountDialog';
import {ModelLimits} from '@/components/ModelLimits';
import {CheckinMenu, CheckinButton, canCheckin} from '@/components/Checkin';
import {Fields, Notice, pushToast, Sheet, useAction, useResource} from '@/components/shared';

import './snapshot.css';

const reviewLabels = {
  quota_ok: '余额查询成功，聊天权限未确认',
  denied: '复核接口拒绝授权，请重新扫码',
  inconclusive: '复核未完成，请检查日志',
};

const groups = ['全部', '可用', '需处理', '等待中', '已停用'] as const;

function bucket(a: AccountRow) {
  return !a.isEnabled || a.availability === 'disabled'
    ? 4
    : a.availability === 'ready'
      ? 1
      : ['busy', 'queued', 'draining', 'auth_pending', 'unknown_quota'].includes(a.availability)
        ? 3
        : 2;
}

const units = (v: string) => {
  const [whole, part = ''] = v.split('.');
  return BigInt(whole + part.padEnd(18, '0'));
};

function packageDays(items: CreditPackage[]) {
  const days = new Map<string, CreditPackage[]>();
  for (const item of items) {
    const day = item.expiresAt ? new Date(Date.parse(item.expiresAt)+28800000).toISOString().slice(0,10) : '到期未知';
    if (!days.has(day)) days.set(day, []);
    days.get(day)!.push(item);
  }
  return [...days].sort(([a],[b]) => a.localeCompare(b));
}
function PackageList({items}: {items:CreditPackage[]}) {
  let group = false;
  try { group = localStorage.getItem('mesh.groupExpiry') === '1'; } catch { /* storage disabled */ }
  const detail = (p:CreditPackage) => <div className="pkg-item" key={p.packageRef}>
    <div><div>{p.packageRef}</div><div className="sub">到期：{timestamp(p.expiresAt)}</div></div>
    <b>{amount(p.remainingCredits)} 积分</b>
  </div>;
  if (!group) return items.map(detail);
  return packageDays(items).map(([day, entries]) => {
    const total=entries.reduce((sum,p)=>sum+units(p.remainingCredits??'0'),0n).toString().padStart(19,'0');
    const exact=total.slice(0,-18)+'.'+total.slice(-18);
    return <details key={day}><summary className="pkg-item" style={{cursor:'pointer'}}>
      <span>{day} · {entries.length} 批</span><b>{entries.some(p=>p.remainingCredits==null)?'合计未知':`${amount(exact)} 积分`}</b>
    </summary>{entries.map(detail)}</details>;
  });
}

function compare(a: AccountRow, b: AccountRow, order: string, asc: boolean) {
  if (order === 'default') return 0;
  const byTime = order === 'expiry';
  const x = byTime ? a.nextExpiry : a.availableCredits;
  const y = byTime ? b.nextExpiry : b.availableCredits;
  if (x == null || y == null) return Number(x == null) - Number(y == null);
  return (byTime ? Date.parse(x) - Date.parse(y) : Number(units(x) - units(y))) * (asc ? 1 : -1);
}

function getSort() {
  try {
    return localStorage.getItem('mesh.accounts.sort') ?? 'default';
  } catch {
    return 'default';
  }
}

export function expiryInfo(date: string | null) {
  const days = date ? Math.max(0, (Date.parse(date) - Date.now()) / 86400000) : 0;
  return {
    days,
    text: !date
      ? '到期未知'
      : days > 1
        ? days.toFixed(1) + ' 天'
        : days
          ? (days * 24).toFixed(1) + ' 小时'
          : '已到期',
    cls: !date ? '' : days > 7 ? 'ok' : days > 1 ? 'warn' : 'bad',
    dotColor: !date ? 'var(--ink-3)' : days > 7 ? 'var(--ok)' : days > 1 ? 'var(--warn)' : 'var(--bad)',
    width: Math.min(100, (days * 100) / 60) + '%',
  };
}

function HealthSnapshot({rows, show}: {rows: AccountRow[]; show: (a: AccountRow) => void}) {
  const [expanded, expand] = useState(false);
  const counts = new Map<AccountRow['availability'], number>();
  for (const a of rows) counts.set(a.availability, (counts.get(a.availability) ?? 0) + 1);
  return (
    <section className="box snapshot" aria-label="账号健康快照">
      <header>
        <h3>账号健康快照</h3>
        <div className="snapshot-counts">
          {[...counts].map(([state, n]) => <span className={'health ' + healthTone(state)} key={state}>{accountState[state]} {n}</span>)}
        </div>
        <span className="grow" />
        {rows.length > 9 && <button className="xs" aria-expanded={expanded} onClick={() => expand(!expanded)}>
          {expanded ? '收起' : `查看全部 ${rows.length} 个`}
        </button>}
      </header>
      {!rows.length ? <div className="empty">暂无符合条件的账号快照</div> : (
        <div className="snapshot-grid">
          {(expanded ? rows : rows.slice(0, 9)).map(a => {
            const expiry = a.account.credentialExpiresAt;
            const info = expiryInfo(expiry ?? null);
            const credit = a.availableCredits;
            const tone = credit == null ? 'var(--ink-3)' : Number(credit) <= 0 ? 'var(--bad)' : Number(credit) < 200 ? 'var(--warn)' : 'var(--ink)';
            return (
              <button key={a.account.accountRef} className="snapshot-card" onClick={() => show(a)}>
                <span className="snapshot-line">
                  <strong title={a.account.accountRef}>{accountName(a)}</strong>
                  <span className={'health ' + healthTone(a.availability)}>{accountState[a.availability]}</span>
                </span>
                <span className="bar" aria-hidden="true">
                  <i className={info.cls} style={{width: `${Math.min(100, info.days / 30 * 100)}%`}} />
                </span>
                <span className="snapshot-line">
                  <span style={{color: info.dotColor}} title={`访问凭证到期：${timestamp(expiry)}（进度条以 30 天为满格）`}>{expiry ? `凭证${info.days ? '剩余 ' : ''}${info.text}` : '凭证到期未知'}</span>
                  <span style={{color: tone}}>{credit == null ? '积分未知' : `${amount(credit)} 积分`}</span>
                </span>
              </button>
            );
          })}
        </div>
      )}
    </section>
  );
}

export default function Accounts() {
  const source = useResource(async () => {
    const [nodes, list, overview] = await Promise.all([
      center.nodes(),
      center.accounts(),
      center.overview().catch(() => undefined),
    ]);
    return {nodes, list, overview};
  });
  const {data, loading, error, refresh} = source;
  const sign = useAction();
  const checkin = (accounts:AccountRow[]) => sign.run(async () => {
    const result = await center.checkin(accounts.map(a=>a.account.accountRef));
    pushToast(`已安排 ${result.queued} 个账号签到，跳过 ${result.skipped} 个`, 'ok');
    await refresh();
  });
  const pending = data?.list.some(a => ['pending','running'].includes(a.checkin?.state ?? ''));
  useEffect(() => {
    if (!pending) return;
    const timer = window.setTimeout(()=>void refresh(), 4000);
    return ()=>window.clearTimeout(timer);
  }, [pending,data,refresh]);

  const [node, setNode] = useState(hashParam('node'));
  const [q, search] = useState(hashParam('account') || hashParam('model'));
  const [status, filter] = useState(0);
  const [expFolded, setExpFolded] = useState(true);
  const [order, sort] = useState(() =>
    ['asc', 'desc'].includes(getSort())
      ? 'credits'
      : getSort().startsWith('expiry')
        ? 'expiry'
        : 'default',
  );
  const [asc, ascending] = useState(() => !['desc', 'expiry-desc'].includes(getSort()));
  const [size, resize] = useState(20);
  const [page, go] = useState(0);
  const [dialog, open] = useState<'qr' | 'details' | 'toggle' | ''>(hashParam('authorize') ? 'qr' : '');
  const [selected, select] = useState<AccountRow>();
  const [initial, init] = useState(hashParam('authorize') === '1' ? '' : hashParam('authorize'));

  const close = () => {
    open('');
    select(undefined);
    init('');
    if (hashParam('authorize')) history.replaceState(null, '', '#accounts');
  };

  const add = () => {
    select(undefined);
    init(node);
    open('qr');
  };

  useEffect(() => {
    go(0);
  }, [q, status, node, size, order, asc]);

  useEffect(() => {
    try {
      localStorage.setItem(
        'mesh.accounts.sort',
        order === 'credits'
          ? asc
            ? 'asc'
            : 'desc'
          : order === 'expiry' && !asc
            ? 'expiry-desc'
            : order,
      );
    } catch {
      /* optional */
    }
  }, [order, asc]);

  const nodes = data?.nodes ?? [];
  const allAccounts = data?.list ?? [];
  const overview = data?.overview;
  const nodeName = (id: string) => nodes.find((n) => n.nodeId === id)?.name ?? id;

  const pool = allAccounts.filter(
    (a) =>
      (!node || node === a.nodeId) &&
      [a.account.accountRef, a.account.nickname ?? '', a.label, nodeName(a.nodeId), ...a.account.models].some((x) =>
        x.toLowerCase().includes(q.trim().toLowerCase()),
      ),
  );
  const rows = pool
    .filter((a) => !status || bucket(a) === status)
    .sort((a, b) => compare(a, b, order, asc));
  const counts = groups.map((_, i) => (i ? pool.filter((a) => bucket(a) === i).length : pool.length));
  const index = Math.max(0, Math.min(page, Math.ceil(rows.length / size) - 1));
  const batch = rows.slice(index * size, (index + 1) * size);

  const edit = (a: AccountRow, type: typeof dialog) => {
    select(a);
    init(a.nodeId);
    open(type);
  };

  const readyCount = overview?.readyAccounts ?? allAccounts.filter((a) => a.availability === 'ready').length;
  const disabledCount = allAccounts.filter((a) => !a.isEnabled || a.availability === 'disabled').length;
  const attentionCount = allAccounts.length - readyCount - disabledCount;
  const onlineNodes = overview?.onlineNodes ?? nodes.filter((n) => n.state === 'online').length;
  const expiringRows = allAccounts
    .filter((a) => a.nextExpiry && a.isEnabled)
    .sort((a, b) => Date.parse(a.nextExpiry!) - Date.parse(b.nextExpiry!));
  const expiringSoon = expiringRows.filter((a) => {
    const t = Date.parse(a.nextExpiry!);
    return t > Date.now() && t < Date.now() + 7 * 86400000;
  }).length;

  return (
    <div aria-busy={loading}>
      <PageHeader id="accounts">
        <CheckinMenu accounts={allAccounts} targets={rows.filter(canCheckin)} busy={sign.busy} submit={checkin} />
        <button disabled={loading} onClick={() => refresh()}><RefreshCw size={15} />刷新快照</button>
        <button className="primary" onClick={add}><Plus size={16} />添加账号</button>
      </PageHeader>
      <Notice error={error} loading={loading && !data} refresh={refresh} />
      <Notice error={sign.error} />

      {data && (
        <>
          <div className="stats">
            <StatCard icon={Users} label="账号总数" value={allAccounts.length} />
            <StatCard icon={CircleCheck} label="可用" tone="good" value={readyCount} />
            <StatCard icon={TriangleAlert} label="等待 / 需处理" tone={attentionCount ? 'warn' : ''} value={attentionCount} />
            <StatCard icon={CirclePause} label="已停用" value={disabledCount} />
            <StatCard icon={Clock} label="7 天内积分到期" tone={expiringSoon ? 'warn' : ''} value={expiringSoon} />
            <StatCard icon={Wallet} label="积分余额" value={overview ? amount(overview.knownCredits) : '—'} hint={overview?.unknownBalances ? `${overview.unknownBalances} 未知` : undefined} />
            <StatCard href="#nodes" icon={Server} label="在线节点" tone="accent" value={`${onlineNodes} / ${nodes.length}`} />
          </div>

          <HealthSnapshot rows={rows} show={a => edit(a, 'details')} />

          {/* 积分到期提醒 */}
          <div className={expFolded ? 'box collapsed' : 'box'}>
            <header>
              <h3>
                积分到期提醒
                <span className="hint">按账号最近到期批次排序，中控默认优先消耗临期积分</span>
              </h3>
              <span className="grow" />
              <span className="note">
                {expiringSoon > 0 ? `${expiringSoon} 个账号有积分将在 7 天内到期` : `${expiringRows.length} 个账号有到期记录`}
              </span>
              <button
                type="button"
                className="xs"
                aria-expanded={!expFolded}
                onClick={() => setExpFolded((v) => !v)}
              >
                {expFolded ? '展开' : '收起'}
              </button>
            </header>
            <div className="pad">
              {expiringRows.length ? (
                expiringRows.slice(0, 8).map((a) => {
                  const info = expiryInfo(a.nextExpiry);
                  return (
                    <div className="exp-row" key={a.account.accountRef}>
                      <span className="exp-dot" style={{background: info.dotColor}} />
                      <button
                        type="button"
                        className="who-btn exp-nm"
                        onClick={() => edit(a, 'details')}
                      >
                        {accountName(a)}
                      </button>
                      <div className="exp-main">
                        节点 <b>{nodeName(a.nodeId)}</b> · 距最近批次到期 <b>{info.text}</b>（
                        {timestamp(a.nextExpiry)}） · 当前余额 <b>{amount(a.availableCredits)}</b> 积分
                      </div>
                    </div>
                  );
                })
              ) : (
                <div className="hint" style={{marginTop: 0}}>
                  暂无账号积分到期快照，节点完成积分同步后将在此展示。
                </div>
              )}
            </div>
          </div>

          {/* 账号池主面板 */}
          <div className="box">
            <header>
              <h3>账号池</h3>
              <span className="grow" />
              <span className="note">共 {rows.length} 条</span>
              <Choice
                className="xs"
                aria-label="按归属节点筛选"
                value={node}
                onValueChange={selectedValue => setNode(selectedValue)}
              >
                <option value="">全部节点</option>
                {nodes.map((n) => (
                  <option key={n.nodeId} value={n.nodeId}>
                    {n.name}
                  </option>
                ))}
              </Choice>
            </header>

            <div className="health-key" aria-label="状态颜色说明">
              <span className="tag health good">可调度</span>
              <span className="tag health waiting">等待或限流</span>
              <span className="tag health review">需核查</span>
              <span className="tag health critical">授权或账号受限</span>
              <span className="tag health node">节点异常</span>
              <span className="tag health neutral">停用或无积分</span>
            </div>
            <div className="fbar">
              <input
                type="search"
                aria-label="搜索账号"
                value={q}
                onChange={(e) => search(e.target.value)}
                placeholder="搜索账号 / 节点 / 模型 / 备注"
              />
              <span className="chips">
                {groups.map((g, i) => (
                  <button
                    key={g}
                    type="button"
                    className={i === status ? 'xs chip on' : 'xs chip'}
                    aria-pressed={i === status}
                    aria-label={g + ' ' + counts[i]}
                    onClick={() => filter(i)}
                  >
                    {g}
                    <span className="cnt">{counts[i]}</span>
                  </button>
                ))}
              </span>
              <span className="grow" />
              <Choice
                aria-label="账号排序"
                value={order}
                onValueChange={selectedValue => {
                  const v = selectedValue;
                  sort(v);
                  ascending(v !== 'credits');
                }}
              >
                <option value="default">默认顺序</option>
                <option value="credits">按积分余额</option>
                <option value="expiry">按积分到期</option>
              </Choice>
              {order !== 'default' && (
                <button type="button" className="xs" onClick={() => ascending(!asc)}>
                  {asc ? '升序' : '降序'}
                </button>
              )}
              <Choice
                aria-label="每页条数"
                value={String(size)}
                onValueChange={selectedValue => resize(Number(selectedValue))}
              >
                {[10, 20, 50, 100].map((n) => (
                  <option key={n} value={String(n)}>
                    {n} 条
                  </option>
                ))}
              </Choice>
            </div>

            {batch.length ? (
              <div className="tbl-wrap">
                <table className="acc">
                  <thead>
                    <tr>
                      <th className="mark" aria-hidden="true" />
                      <th>账号</th>
                      <th>归属节点</th>
                      <th>状态</th>
                      <th>积分</th>
                      <th>在途</th>
                      <th>积分到期</th>
                      <th className="c-acts">操作</th>
                    </tr>
                  </thead>
                  <tbody>
                    {batch.map((a) => {
                      const info = expiryInfo(a.nextExpiry);
                      const blocked =
                        !a.isEnabled || a.availability === 'removing' || a.account.state === 'restricted' ||
                        nodes.find((n) => n.nodeId === a.nodeId)?.state !== 'online';
                      const toggleBlocked =
                        !a.isEnabled &&
                        (a.availability === 'removing' || a.account.state === 'restricted');
                      return (
                        <tr key={a.account.accountRef} className={'health-row ' + healthTone(a.availability)}>
                          <td className="mark">
                            <i />
                          </td>
                          <td className="who">
                            <button
                              type="button"
                              className="who-btn"
                              title={a.account.accountRef}
                              onClick={() => edit(a, 'details')}
                            >
                              <span aria-hidden="true" className="avatar">{Array.from(accountName(a))[0]}</span>
                              <div className="nm">
                                {accountName(a)}
                                <span className="realm-tag">国内版</span>
                              </div>
                              <div className="id">
                                {a.account.nickname && a.label ? a.label : accountName(a) !== a.account.accountRef ? a.account.accountRef : `${a.account.models.length} 个模型`}
                              </div>
                            </button>
                          </td>
                          <td data-l="节点">{nodeName(a.nodeId)}</td>
                          <td data-l="状态">
                            <span className={healthClass(a.availability)}>{accountState[a.availability]}</span>
                            {a.account.reviewResult && <div className="sub">{reviewLabels[a.account.reviewResult]}</div>}
                            {a.account.reviewAt && <div className="sub">复核 {timestamp(a.account.reviewAt).slice(5)}</div>}
                            <ModelLimits rows={[a]} />
                          </td>
                          <td className="cred" data-l="积分">
                            <div className="n">{amount(a.availableCredits)}</div>
                            <div className="hint" style={{marginTop: 2}}>
                              {a.account.quotaObservedAt
                                ? timestamp(a.account.quotaObservedAt).slice(5)
                                : '未同步'}
                            </div>
                          </td>
                          <td className="num" data-l="在途">
                            {accountConcurrency(a)}
                          </td>
                          <td data-l="到期">
                            <div className="num" style={{fontSize: 12.5}}>
                              {info.text}
                            </div>
                            {a.nextExpiry && (
                              <div className="bar" title={timestamp(a.nextExpiry)}>
                                <i className={info.cls} style={{width: info.width}} />
                              </div>
                            )}
                          </td>
                          <td className="c-acts">
                            <div className="acts">
                              <CheckinButton row={a} busy={sign.busy} submit={checkin}/>
                              <button
                                type="button"
                                className="xs"
                                onClick={() => edit(a, 'details')}
                              >
                                详情
                              </button>
                              <button
                                type="button"
                                className="xs"
                                disabled={blocked}
                                title={blocked ? '请先检查账号限制和归属节点' : '重新扫码授权'}
                                onClick={() => edit(a, 'qr')}
                              >
                                {a.availability === 'auth_review' ? '重新扫码' : '重授'}
                              </button>
                              <button
                                type="button"
                                className={a.isEnabled ? 'xs danger' : 'xs'}
                                disabled={toggleBlocked}
                                onClick={() => edit(a, 'toggle')}
                              >
                                {a.isEnabled ? '停用' : '启用'}
                              </button>
                            </div>
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            ) : allAccounts.length === 0 ? (
              <div className="empty">
                <div className="big">暂无账号</div>
                <div className="sub">
                  {nodes.some((n) => n.state === 'online')
                    ? '点击「添加账号」，扫码登录国内版 WorkBuddy。'
                    : '请先在节点管理中上线一台 Worker 节点，再扫码添加账号。'}
                </div>
              </div>
            ) : (
              <div className="empty">
                <div className="big">没有匹配的账号</div>
                <div className="sub">试试切换节点、状态或清空关键词。</div>
                <button
                  type="button"
                  onClick={() => {
                    filter(0);
                    search('');
                    setNode('');
                  }}
                >
                  清除筛选
                </button>
              </div>
            )}

            {rows.length > size && (
              <div className="pager">
                <span>
                  共 {rows.length} 条 · 第 {index + 1} / {Math.ceil(rows.length / size)} 页
                </span>
                <div className="acts">
                  <button
                    type="button"
                    className="xs"
                    disabled={!index}
                    onClick={() => go(index - 1)}
                  >
                    上一页
                  </button>
                  <button
                    type="button"
                    className="xs"
                    disabled={(index + 1) * size >= rows.length}
                    onClick={() => go(index + 1)}
                  >
                    下一页
                  </button>
                </div>
              </div>
            )}
          </div>
        </>
      )}

      {dialog === 'qr' && (data || !loading) && (
        <AddAccountDialog
          nodes={data?.nodes}
          accountRef={selected?.account.accountRef}
          accountName={selected && accountName(selected)}
          initialNode={initial}
          close={close}
        />
      )}
      {selected && dialog === 'details' && (
        <Details a={allAccounts.find(row => row.account.accountRef === selected.account.accountRef) ?? selected} node={nodeName(selected.nodeId)} close={close} refresh={refresh} />
      )}
      {selected && dialog === 'toggle' && (
        <Toggle a={selected} close={close} refresh={refresh} />
      )}
    </div>
  );
}

interface Selection {
  a: AccountRow;
  close: () => void;
  refresh: () => Promise<void>;
}

function Details({a, node, close, refresh}: Selection & {node: string}) {
  const [value, set] = useState(a.label);
  const [saved, mark] = useState(a.label);
  const [removing, setRemoving] = useState(false);
  const packages = useResource(() => center.packages(a.account.accountRef), 0);
  const action = useAction();

  return (
    <Sheet title="账号详情" description={a.account.accountRef} busy={action.busy} close={close}>
      <div className="inline">
        <strong style={{flex: 1, overflowWrap: 'anywhere'}}>{a.account.nickname || '未同步账号名称'}</strong>
        <button type="button" disabled={action.busy || !a.isEnabled}
          onClick={() => void action.run(async () => {
            await center.syncProfile(a.account.accountRef);
            await refresh();
            pushToast('账号名称已同步', 'ok');
          })}>
          <RefreshCw size={14} />同步名称
        </button>
      </div>
      <form
        className="inline"
        style={{alignItems: 'flex-end'}}
        onSubmit={(e) => {
          e.preventDefault();
          void action.run(async () => {
            await center.labelAccount(a.account.accountRef, value.trim());
            mark(value.trim());
            pushToast('备注已保存', 'ok');
            await refresh();
          });
        }}
      >
        <label className="fld" style={{flex: 1, marginBottom: 0}}>
          <span className="lb">账号备注</span>
          <input
            value={value}
            maxLength={48}
            onChange={(e) => set(e.target.value)}
            disabled={action.busy}
            placeholder="添加备注，便于区分账号"
          />
        </label>
        <button
          type="submit"
          className="primary"
          disabled={action.busy || saved === value.trim()}
        >
          保存备注
        </button>
      </form>

      <Notice error={action.error} />

      <Fields
        rows={[
          ['归属节点', node],
          ['状态', <span className={healthClass(a.availability)}>{accountState[a.availability]}</span>],
          ['处理建议', healthAdvice[a.availability] ?? '—'],
          ...(a.account.reviewResult ? [['复核结果', reviewLabels[a.account.reviewResult]] as [string,string]] : []),
          ...(a.account.reviewAt ? [['复核时间', timestamp(a.account.reviewAt)] as [string,string]] : []),
          ...(a.account.modelLimits ? [['模型限制', <ModelLimits rows={[a]}/>] as [string,React.ReactNode]] : []),
          ['积分余额', amount(a.availableCredits)],
          ['在途请求', accountConcurrency(a)],
          ['积分更新时间', timestamp(a.account.quotaObservedAt)],
          ['节点快照', timestamp(a.generatedAt)],
          ['可用模型', a.account.models.join('、') || '暂无'],
        ]}
      />

      {!a.isEnabled && (!removing ? <button className="danger" onClick={() => setRemoving(true)}>移除账号</button> :
        <form onSubmit={event => {
          event.preventDefault();
          const input = event.currentTarget.elements.namedItem('password') as HTMLInputElement;
          const password = input.value; input.value = '';
          void action.run(async () => {
            await center.removeAccount(a.account.accountRef, a.account.ownerEpoch, password);
            pushToast('节点已清除凭据，账号已移除', 'ok'); close(); await refresh();
          });
        }}>
          <p>将清除该账号在节点上的凭据并解除绑定，保留历史账单。节点未确认时只能重试移除。</p>
          <label className="fld">中控密码或动态码<input name="password" type="password" required autoComplete="current-password" /></label>
          <div className="acts"><button type="button" disabled={action.busy} onClick={() => setRemoving(false)}>取消</button><button className="danger" disabled={action.busy}>确认移除账号</button></div>
        </form>)}


      <div>
        <div style={{fontSize: 13, fontWeight: 600, marginBottom: 8}}>积分批次</div>
        <Notice {...packages} />
        {packages.data === null ? (
          <div className="hint" style={{marginTop: 0}}>
            积分未知，暂无可核实的额度快照。
          </div>
        ) : packages.data?.length === 0 ? (
          <div className="hint" style={{marginTop: 0}}>
            暂无积分批次
          </div>
        ) : (
          <div className="pkg-list">
            {packages.data && <PackageList items={packages.data}/>}
          </div>
        )}
      </div>
    </Sheet>
  );
}

function Toggle({a, close, refresh}: Selection) {
  const action = useAction();
  const title = a.isEnabled ? '停用账号' : '启用账号';
  return (
    <Sheet
      title={title}
      description={accountName(a)}
      size="sm"
      close={close}
      busy={action.busy}
      footer={
        <>
          <button type="button" disabled={action.busy} onClick={close}>
            取消
          </button>
          <button
            type="button"
            className={a.isEnabled ? 'danger' : 'primary'}
            disabled={action.busy}
            onClick={() =>
              action.run(async () => {
                await center.setAccountEnabled(a.account.accountRef, !a.isEnabled);
                pushToast(a.isEnabled ? '账号已停用' : '账号已启用', 'ok');
                close();
                await refresh();
              })
            }
          >
            {title}
          </button>
        </>
      }
    >
      <p style={{fontSize: 13, color: 'var(--ink-2)'}}>
        {a.isEnabled
          ? '立即停止新调度，节点下次续租时会停止维护。移除凭据请在停用后打开账号详情。'
          : '启用不会解除授权异常。若凭据失效，请启用后重新扫码。'}
      </p>
      <Notice error={action.error} />
    </Sheet>
  );
}
