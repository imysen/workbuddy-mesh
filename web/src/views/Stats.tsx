import {useEffect, useState} from 'react';
import {
  Activity,
  CalendarDays,
  Coins,
  Cpu,
  KeyRound,
  RefreshCw,
  Server,
  TrendingUp,
  UserRound,
  type LucideIcon,
} from 'lucide-react';
import {center, type UsageCount, type UsageData, type UsageEntry} from '@/api/center';
import {Choice} from '@/components/Choice';
import {Notice, PageHeader, StatCard, useResource} from '@/components/shared';
import './usage.css';

const day = 86400000;
const date = (ms: number) => new Date(ms).toISOString().slice(0, 10);
const fmt = (v: number) => v.toLocaleString('zh-CN', {maximumFractionDigits: 4});
const tokens = (row: UsageCount) => row.input + row.output;
const money = (row: UsageCount) => (row.priced ? '¥' + fmt(row.cost) : '—');
const short = (n: number) =>
  n >= 1000000
    ? fmt(Math.round(n / 100000) / 10) + 'M'
    : n >= 1000
      ? fmt(Math.round(n / 100) / 10) + 'k'
      : fmt(n);
const ranges = [
  ['1', '今日'],
  ['yesterday', '昨日'],
  ['7', '近 7 天'],
  ['14', '近 14 天'],
  ['30', '近 30 天'],
  ['90', '近 90 天'],
  ['custom', '自定义'],
] as const;

export default function Stats() {
  const [range, setRange] = useState('1');
  const [today, setToday] = useState(() => date(Date.now() + 8 * 3600000));
  useEffect(() => {
    const sync = () => setToday(date(Date.now() + 8 * 3600000));
    const timer = window.setInterval(sync, 30000);
    document.addEventListener('visibilitychange', sync);
    return () => {
      window.clearInterval(timer);
      document.removeEventListener('visibilitychange', sync);
    };
  }, []);
  const prior = (n: number) => date(Date.parse(today) - n * day);
  const [from, startAt] = useState(prior(6));
  const [to, endAt] = useState(today);
  const start = range === 'custom' ? from : prior(range === 'yesterday' ? 1 : Number(range) - 1);
  const end = range === 'custom' ? to : range === 'yesterday' ? prior(1) : today;
  const valid = start && end && end >= start && end <= today && start >= prior(89);
  const [revision, reload] = useState(0);
  return (
    <div className="usage-page">
      <PageHeader id="usage">
        <Choice className="xs" value={range} onValueChange={setRange} aria-label="统计时段">
          {ranges.map(([id, name]) => (
            <option key={id} value={id}>
              {name}
            </option>
          ))}
        </Choice>
        {range === 'custom' && (
          <>
            <input
              type="date"
              aria-label="开始日期"
              value={from}
              min={prior(89)}
              max={today}
              onChange={(e) => startAt(e.target.value)}
            />
            <input
              type="date"
              aria-label="结束日期"
              value={to}
              min={from}
              max={today}
              onChange={(e) => endAt(e.target.value)}
            />
          </>
        )}
        <button onClick={() => reload((v) => v + 1)}>
          <RefreshCw size={14} />
          刷新
        </button>
      </PageHeader>
      {valid ? (
        <Report key={`${start}/${end}/${revision}`} start={start} end={end} today={today} />
      ) : (
        <p role="alert">请选择最近 90 天内的有效起止日期。</p>
      )}
    </div>
  );
}
function Report({start, end, today}: {start: string; end: string; today: string}) {
  const source = useResource(() => center.usage(start, end));
  const data = source.data;
  if (!data) return <Notice {...source} />;
  const {today: d, week: w, period: p} = data;
  const top = Object.values(data.models).sort((a, b) => b.requests - a.requests)[0];
  return (
    <>
      <Notice error={source.error} refresh={source.refresh} />
      <div className="stats s4">
        <StatCard
          icon={Activity}
          label="今日请求"
          value={fmt(d.requests)}
          hint={`${fmt(tokens(d))} Token · ${d.failed} 失败`}
        />
        <StatCard
          icon={TrendingUp}
          label="本周请求"
          value={fmt(w.requests)}
          hint={`${fmt(tokens(w))} Token`}
        />
        <StatCard
          icon={Coins}
          label="今日消耗"
          value={fmt(d.credits)}
          hint={`本周 ${fmt(w.credits)} 积分 · 仅已确认`}
        />
        <StatCard
          icon={KeyRound}
          label="时段活跃密钥"
          value={Object.keys(data.keys).length}
          hint={top ? `常用 ${top.name}` : '暂无调用'}
        />
      </div>
      <section>
        <h3>
          <Coins />
          费用估算 <a href="#config?tab=models">查看计费价目 ↗</a>
        </h3>
        <div className="usage-cost">
          {(
            [
              ['今日', d],
              ['本周', w],
              ['所选时段', p],
            ] as const
          ).map(([name, row]) => (
            <div key={name}>
              <small>{name}</small>
              <strong>{money(row)}</strong>
              <small>{row.requests - row.priced} 笔未计价</small>
            </div>
          ))}
        </div>
        <p>
          按请求发生时的模型价目估算，非实际账单。所选时段 {fmt(p.requests)} 次请求，{p.pending}{' '}
          笔积分待核对，{p.missing} 笔 Token 不完整。
        </p>
      </section>
      <Trend data={data} start={start} end={end} today={today} />
      <div className="usage-pair">
        <Breakdown title="按模型" icon={Cpu} rows={data.models} />
        <Breakdown title="按密钥" icon={KeyRound} rows={data.keys} />
      </div>
      <Breakdown title="按节点" icon={Server} rows={data.nodes} />
      <Breakdown title="账号 × 模型" icon={UserRound} rows={data.pairs} column="模型" />
      <Breakdown title="按账号每日汇总" icon={CalendarDays} rows={data.accounts} column="日期" />
    </>
  );
}
function Trend({data, start, end, today}: {data: UsageData; start: string; end: string; today: string}) {
  const [hover, select] = useState<number>();
  const hourly = start === end;
  const count = hourly ? 24 : 1 + (Date.parse(end) - Date.parse(start)) / day;
  const labels = Array.from({length: count}, (_, i) =>
    hourly ? `${String(i).padStart(2, '0')}:00` : date(Date.parse(start) + i * day),
  );
  const series = labels.map((label) => data.buckets[label]);
  const values = series.map((v) => (v ? tokens(v) : 0));
  const top = Math.max(2, Math.ceil(Math.max(...values) / 2) * 2);
  const maxCount = Math.max(1, ...series.map((v) => Math.max(v?.successful ?? 0, v?.failed ?? 0)));
  const maxCredits = Math.max(1, ...series.map((v) => v?.credits ?? 0));
  const step = 960 / count,
    x = (i: number) => (i + 0.5) * step,
    y = (v: number, max: number) => 180 - (v / max) * 172;
  const path = (vs: number[], max: number) =>
    vs.map((v, i) => `${i ? 'L' : 'M'}${x(i)} ${y(v, max)}`).join(' ');
  const endIdx = end === today && hourly ? new Date(Date.now() + 8 * 3600000).getUTCHours() : count - 1;
  const idx = hover ?? series.reduce((last, row, i) => (row ? i : last), 0);
  const point = series[idx];
  const text = `${labels[idx]} · 输入 ${fmt(point?.input ?? 0)} / 输出 ${fmt(point?.output ?? 0)} · 成功 ${point?.successful ?? 0} · 失败 ${point?.failed ?? 0} · ${fmt(point?.credits ?? 0)} 积分`;
  return (
    <section>
      <h3>
        <TrendingUp />
        Token 趋势{' '}
        <small>
          {hourly ? start : `${start} 至 ${end}`} · 北京时间按{hourly ? '小时' : '日'}汇总
        </small>
      </h3>
      {data.period.requests ? (
        <>
          <div className="usage-key">
            <span>Token</span>
            <span>成功</span>
            <span>失败</span>
            <span>确认消耗</span>
          </div>
          <div className="usage-plot">
            <div>
              {[top, top / 2, 0].map((v) => (
                <small key={v}>{short(v)}</small>
              ))}
            </div>
            <div className="usage-svg">
              <svg
                viewBox="0 0 960 184"
                preserveAspectRatio="none"
                role="img"
                aria-label="Token、成功、失败与积分趋势"
              >
                {[8, 94, 180].map((v) => (
                  <path key={v} d={`M0 ${v}H960`} stroke="var(--line)" strokeDasharray="3 3" />
                ))}
                {count <= 24 ? (
                  values.map((v, i) => (
                    <rect
                      key={i}
                      x={x(i) - Math.min(24, step * 0.36)}
                      y={y(v, top)}
                      width={Math.min(48, step * 0.72)}
                      height={180 - y(v, top)}
                      fill={hourly && today === start && i === endIdx ? 'var(--ok)' : 'var(--accent)'}
                      opacity={i === hover ? 1 : 0.78}
                      rx="4"
                    />
                  ))
                ) : (
                  <path
                    d={`${path(values, top)} L${x(count - 1)} 180 L${x(0)} 180Z`}
                    stroke="var(--accent)"
                    fill="var(--accent-soft)"
                  />
                )}
                {(['successful', 'failed', 'credits'] as const).map((k, j) => (
                  <path
                    key={k}
                    d={path(
                      series.slice(0, endIdx + 1).map((v) => v?.[k] ?? 0),
                      j === 2 ? maxCredits : maxCount,
                    )}
                    fill="none"
                    stroke={['var(--ok)', 'var(--bad)', 'var(--warn)'][j]}
                    strokeWidth="1.7"
                    vectorEffect="non-scaling-stroke"
                    strokeDasharray={j === 2 ? '5 3' : undefined}
                  />
                ))}
                {hover != null && <path d={`M${x(idx)} 0V180`} stroke="var(--ink-3)" strokeDasharray="3 3" />}
              </svg>
              <input
                type="range"
                min={0}
                max={count - 1}
                aria-label="查看时段用量"
                aria-valuetext={text}
                value={idx}
                onChange={(e) => select(Number(e.target.value))}
                onPointerMove={(e) => {
                  const r = e.currentTarget.getBoundingClientRect();
                  select(
                    Math.max(0, Math.min(count - 1, Math.floor(((e.clientX - r.left) / r.width) * count))),
                  );
                }}
              />
              <div>
                {Array.from({length: Math.min(count, 5)}, (_, i) => {
                  const v = labels[Math.round((i * (count - 1)) / Math.min(4, count - 1))]!;
                  return <small key={i}>{hourly ? v : v.slice(5)}</small>;
                })}
              </div>
            </div>
          </div>
          <p>{text}</p>
        </>
      ) : (
        <div className="usage-empty">所选时段暂无请求</div>
      )}
    </section>
  );
}
function Breakdown({
  title,
  icon: Icon,
  rows,
  column,
}: {
  title: string;
  icon: LucideIcon;
  rows: Record<string, UsageEntry>;
  column?: string;
}) {
  const [size, show] = useState(10);
  const entries = Object.entries(rows).sort(
    ([, a], [, b]) => (column === '日期' ? b.detail.localeCompare(a.detail) : 0) || b.requests - a.requests,
  );
  const max = entries.reduce((m, [, r]) => Math.max(m, r.requests), 1);
  return (
    <section>
      <h3>
        <Icon />
        {title}
        <small>{entries.length} 项</small>
      </h3>
      {entries.length ? (
        <>
          <div className="usage-scroll">
            <table>
              <thead>
                <tr>
                  <th>{column ? '账号' : '名称'}</th>
                  {column && <th>{column}</th>}
                  <th>请求</th>
                  <th>Token</th>
                  <th>费用</th>
                  <th>积分</th>
                </tr>
              </thead>
              <tbody>
                {entries.slice(0, size).map(([id, r], i) => (
                  <tr key={id}>
                    <td title={r.name}>
                      <span>{r.name}</span>
                      <i
                        style={{
                          width: `${(100 * r.requests) / max}%`,
                          background: ['var(--accent)', 'var(--ok)', 'var(--warn)', '#a78bfa', '#ec4899'][
                            i % 5
                          ],
                        }}
                      />
                    </td>
                    {column && <td>{r.detail}</td>}
                    <td title={`成功 ${r.successful}，失败 ${r.failed}`}>{fmt(r.requests)}</td>
                    <td title={`输入 ${r.input}，输出 ${r.output}`}>
                      {r.missing === r.requests ? '—' : short(tokens(r))}
                    </td>
                    <td>{money(r)}</td>
                    <td>{r.pending === r.requests ? '—' : fmt(r.credits)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          {size < entries.length && (
            <button className="xs ghost" onClick={() => show(size + 20)}>
              显示更多
            </button>
          )}
        </>
      ) : (
        <div className="usage-empty">暂无数据</div>
      )}
    </section>
  );
}
