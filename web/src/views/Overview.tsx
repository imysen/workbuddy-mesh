import {Server, Users, Wallet, Boxes, RefreshCw} from 'lucide-react';
import {StatCard, PageHeader} from '@/components/shared';
import {useState} from 'react';
import {center} from '@/api/center';
import type {TrendPoint, CreditFlow} from '@/api/contracts';
import {FlowChart} from './FlowChart';
import {Notice, useResource} from '@/components/shared';
import {accountName, accountState, healthClass} from '@/labels';
import {amount, formatTime} from '@/utils';
import './overview.css';

type Metric = 'flow' | 'balance' | 'cost';
function Chart({points, flow, metric, choose}: {
  points: TrendPoint[]; flow?: CreditFlow; metric: Metric; choose: (metric: Metric) => void;
}) {
  return (
    <div className="plot">
      <div className="chips" role="group" aria-label="积分指标">
        {(['flow', 'cost', 'balance'] as const).map(k => (
          <button key={k} aria-pressed={metric === k} className={'chip xs ' + (metric === k ? 'on' : '')} onClick={() => choose(k)}>
            {{flow: '积分收支', balance: '可调度余额', cost: '确认消耗'}[k]}
          </button>
        ))}
      </div>
      {metric === 'flow' ? <FlowChart flow={flow} /> : <HistoryChart key={metric} points={points} metric={metric} />}
    </div>
  );
}

function HistoryChart({points, metric}: {points: TrendPoint[]; metric: Exclude<Metric, 'flow'>}) {
  const [hover, focus] = useState<number>();
  const values = points.map((p) => p[metric]);
  const samples = values.filter(v => v != null).map(Number);
  const high = Math.max(1, ...samples);
  const low = Math.min(high, ...samples);
  const pad = Math.max(high * 0.01, (high - low) * 0.12);
  const floor = metric === 'cost' ? 0 : Math.max(0, low - pad);
  const top = high + pad;
  const x = (i: number) => points.length === 1 ? 480 : (i * 960) / (points.length - 1);
  const y = (v: string) => 162 - ((Number(v) - floor) * 145) / (top - floor);
  const index = hover ?? values.reduce<number>((last, v, i) => (v == null ? last : i), -1);
  const p = points[index];
  return (
    <div>
      <div className="plot-info">
        <span aria-live="polite">
          {p
            ? `${formatTime(p.at)} 起 · ${p[metric] == null ? '无记录' : amount(p[metric]) + ' 积分'}${metric === 'balance' && p.unknown ? ' · 未计入 ' + p.unknown + ' 个账号' : ''}`
            : '暂无采样记录'}
        </span>
      </div>
      <div className="plot-area">
        <div className="axis">
          <span>{amount(top)}</span>
          <span>{amount((top + floor) / 2)}</span>
          <span>{amount(floor)}</span>
        </div>
        <div className="graph">
          <svg viewBox="0 0 960 174" preserveAspectRatio="none" aria-label="按时间分桶的积分趋势">
            <defs>
              <linearGradient id="balanceFill" gradientUnits="userSpaceOnUse" x1="0" y1="17" x2="0" y2="162">
                <stop stopColor="var(--accent)" stopOpacity=".16" />
                <stop offset="100%" stopColor="var(--accent)" stopOpacity="0" />
              </linearGradient>
            </defs>
            {[17, 89.5, 162].map((v) => (
              <path key={v} d={`M0 ${v} H960`} stroke="var(--line)" strokeDasharray="4 4" />
            ))}
            {values.map((v, i) =>
              v == null ? null : (
                <g key={i} fill="var(--accent)">
                  {metric === 'cost' ? (
                    <rect x={x(i) - 9} y={y(v)} width="18" height={Math.max(1, 162 - y(v))} rx="3" />
                  ) : (
                    <>
                      {i > 0 && values[i - 1] != null && (
                        <>
                        <path d={`M${x(i-1)} ${y(values[i-1]!)} L${x(i)} ${y(v)} V162 H${x(i-1)} Z`} fill="url(#balanceFill)" />
                        <line
                          x1={x(i - 1)}
                          y1={y(values[i - 1]!)}
                          x2={x(i)}
                          y2={y(v)}
                          stroke="var(--accent)"
                          strokeWidth="2" vectorEffect="non-scaling-stroke"
                        />
                        </>
                      )}
                      <circle cx={x(i)} cy={y(v)} r={i === index ? 5 : 1.5} />
                    </>
                  )}
                </g>
              ),
            )}
            {p && <path d={`M${x(index)} 5 V162`} stroke="var(--accent)" opacity=".45" />}
          </svg>
          <input
            aria-label="查看时间点"
            type="range"
            min={0}
            max={points.length - 1}
            value={Math.max(0, index)}
            onChange={(e) => focus(+e.target.value)}
            onPointerMove={(e) => {
              const box = e.currentTarget.getBoundingClientRect();
              focus(
                Math.max(
                  0,
                  Math.min(
                    points.length - 1,
                    Math.round(((e.clientX - box.left) / box.width) * (points.length - 1)),
                  ),
                ),
              );
            }}
            onPointerLeave={() => focus(undefined)}
          />
          <div className="ticks">
            {[0, 0.33, 0.66, 1].map((n) => {
              const d = new Date(points[Math.round((points.length - 1) * n)]!.at);
              return (
                <span key={n}>
                  {points.length === 24
                    ? d.toTimeString().slice(0, 5)
                    : `${d.getMonth() + 1}/${d.getDate()}`}
                </span>
              );
            })}
          </div>
        </div>
      </div>
      <div className="hint">
        {metric === 'balance'
          ? '每段最后一次采样，缺少采样时断开。'
          : '按请求时间汇总，未计入待核对和冲突回执。'}
      </div>
    </div>
  );
}
function Details({range, set, metric, choose, names}: {
  names: Map<string, string>;
  range: string; set: (range: string) => void; metric: Metric; choose: (metric: Metric) => void;
}) {
  const t = useResource(() => center.trend(range));
  return (
    <div className="trend-grid">
      <div className="box">
        <header>
          <h3>积分走势</h3>
          <span className="grow" />
          {['24h', '7d'].map((k) => (
            <button key={k} aria-pressed={range === k} className={'xs ' + (range === k ? 'primary' : '')} onClick={() => set(k)}>
              {k === '24h' ? '24 小时' : '7 天'}
            </button>
          ))}
        </header>
        <Notice {...t} loading={!t.data && t.loading} />
        {t.data && (t.data.points.length ? <Chart points={t.data.points} flow={t.data.flow} metric={metric} choose={choose} /> : <div className="empty">暂无积分记录</div>)}
      </div>
      <div className="box limits">
        {t.data ? (<>
          <div className="issue-title">
            限流中的请求模型 <span className="tag warn">{t.data.limits.length}</span>
          </div>
          {t.data.limits.map((l) => (
            <a
              className="issue"
              key={JSON.stringify(l)}
              href={`#logs?model=${encodeURIComponent(l.model)}&account=${encodeURIComponent(l.accountRef)}`}
            >
              <strong>{l.model}</strong>
              <span>
                {l.nodeId} / {names.get(l.accountRef) || l.accountRef}
              </span>
              <span className="tag warn">冷却至 {formatTime(l.until)}</span>
            </a>
          ))}
          {!t.data.limits.length && <div className="issue hint">暂无处于冷却期的限流回执</div>}
        </>) : <div className="empty">{t.error ? '限流信息不可用' : '正在获取限流信息…'}</div>}
      </div>
    </div>
  );
}
export default function Overview() {
  const [range, set] = useState('7d');
  const [metric, choose] = useState<Metric>('flow');
  const s = useResource(() => Promise.all([center.overview(), center.nodes(), center.accounts()]));
  if (!s.data) return <Notice {...s} />;
  const [o, nodes, accounts] = s.data;
  const bad = nodes.filter((n) => n.state !== 'online');
  const unavailable = accounts.filter((a) => a.availability !== 'ready');
  return (
    <>
      <PageHeader id="overview">
        <button onClick={() => window.dispatchEvent(new Event('mesh:updated'))}><RefreshCw size={15} />刷新</button>
      </PageHeader>
      <Notice error={s.error} />
      <div className="stats s4">
        <StatCard href="#nodes" icon={Server} label="在线节点" value={`${o.onlineNodes} / ${nodes.length}`} hint={`${bad.length} 个不可用`} />
        <StatCard href="#accounts" icon={Users} label="可用账号" tone="good" value={`${o.readyAccounts} / ${accounts.length}`} hint={`${unavailable.length} 个不可用`} />
        <StatCard href="#usage" icon={Wallet} label="可调度积分" tone="warn" value={amount(o.knownCredits)} hint={`${o.unknownBalances} 个余额未知`} />
        <StatCard href="#models" icon={Boxes} label="可用模型" tone="accent" value={o.models.length} hint="国内版模型目录" />
      </div>
      <Details key={range} range={range} set={set} metric={metric} choose={choose}
        names={new Map(accounts.map(a => [a.account.accountRef, accountName(a)]))} />
      <div className="issues">
        <div className="box">
          <header>
            <h3>不可用账号 · {unavailable.length}</h3>
            <span className="grow" />
            <a href="#accounts">账号池 →</a>
          </header>
          {unavailable.map((a) => (
            <a
              className="issue"
              key={a.account.accountRef}
              href={`#accounts?account=${encodeURIComponent(a.account.accountRef)}`}
            >
              <strong title={a.account.accountRef}>{accountName(a)}</strong>
              <span>{a.nodeId}</span>
              <span className={healthClass(a.availability)}>{accountState[a.availability] || a.availability}</span>
            </a>
          ))}
          {!unavailable.length && (
            <div className="issue hint">{accounts.length ? '所有账号均可用' : '还没有添加账号'}</div>
          )}
        </div>
        <div className="box">
          <header>
            <h3>不可用节点 · {bad.length}</h3>
            <span className="grow" />
            <a href="#nodes">节点管理 →</a>
          </header>
          {bad.map((n) => (
            <a className="issue" key={n.nodeId} href="#nodes">
              <strong>{n.name}</strong>
              <span>{n.wireGuardIp}</span>
              <span className={n.state === 'disabled' ? 'tag health neutral' : 'tag health node'}>
                {
                  {
                    clock_skew: '时间异常',
                    pending: '待确认指纹',
                    disabled: '已停用',
                    version_low: '版本过低 ' + n.version, protocol_incompatible: '协议不兼容 · P' + n.protocol, version_invalid: '版本无效',
                    offline: '离线',
                    online: '在线',
                  }[n.state]
                }
              </span>
            </a>
          ))}
          {!bad.length && (
            <div className="issue hint">{nodes.length ? '所有节点均在线' : '还没有登记节点'}</div>
          )}
        </div>
      </div>
    </>
  );
}
