import {useState} from 'react';
import type {CreditFlow, FlowAmounts} from '@/api/contracts';
import {amount} from '@/utils';

const series = ['income', 'expense', 'net'] as const;
const names = {income: '收入', expense: '支出', net: '净增'};
const cnTime = new Intl.DateTimeFormat('zh-CN', {timeZone: 'Asia/Shanghai', hour: '2-digit', minute: '2-digit', hour12: false});
const cnDay = new Intl.DateTimeFormat('zh-CN', {timeZone: 'Asia/Shanghai', month: '2-digit', day: '2-digit'});

function signed(row: FlowAmounts, key: typeof series[number]) {
  const v = row[key];
  if (v == null) return '—';
  if (Number(v) === 0) return '0';
  return (key === 'expense' || v.startsWith('-') ? '−' : '+') + amount(v.replace(/^-/, ''));
}

function niceTop(peak: number) {
  const unit = 10 ** Math.floor(Math.log10(peak));
  return ([1, 2, 2.5, 5, 10].find(n => n * unit >= peak) ?? 10) * unit;
}

export function FlowChart({flow}: {flow?: CreditFlow}) {
  const [hover, setHover] = useState<number>();
  if (!flow) return <div className="empty">中控暂未提供积分收支数据。</div>;
  if (!flow.points.length || (flow.total.income == null && Number(flow.total.expense) === 0)) {
    return <div className="empty">暂无收支记录，等待余额更新或已确认的扣费。</div>;
  }
  const {points, total} = flow;
  const daily = points.length === 7;
  const step = 960 / points.length;
  const width = Math.min(24, step * 0.28);
  const top = niceTop(Math.max(1, ...points.flatMap(p => [Number(p.income), Number(p.expense)])));
  const x = (i: number) => (i + 0.5) * step;
  const y = (v: number) => 90 - v / top * 84;
  const label = (at: string) => daily ? cnDay.format(new Date(at)).replace('/', '-') : cnTime.format(new Date(at));
  const selected = hover == null ? undefined : points[hover];
  const current = selected ?? points[points.length - 1]!;
  const description = `${label(current.at)} · ${series.map(k => names[k] + ' ' + signed(current, k)).join(' · ')}`;
  return (
    <div className="flow">
      <div className="flow-summary">
        {series.map(k => <div key={k}>
          <span>{names[k]}</span>
          <strong className={total[k] == null ? '' : k === 'expense' || Number(total[k]) < 0 ? 'expense' : 'income'}>{signed(total, k)}</strong>
        </div>)}
      </div>
      <div className="flow-plot">
        <div className="flow-axis" aria-hidden="true">
          {[top, top / 2, 0, -top / 2, -top].map(v => <span key={v}>{amount(v)}</span>)}
        </div>
        <div className="flow-chart">
          <svg viewBox="0 0 960 180" preserveAspectRatio="none" role="img" aria-label="积分收入、支出和净增走势">
            {[top, top / 2, 0, -top / 2, -top].map(v => (
              <path key={v} d={`M0 ${y(v)} H960`} stroke={v ? 'var(--line)' : 'var(--ink-3)'} strokeDasharray={v ? '4 4' : undefined} />
            ))}
            {points.map((p, i) => <g key={p.at}>
              {Number(p.income) > 0 && <rect className="income" x={x(i) - width * 1.45} y={y(Number(p.income))} width={width} height={90 - y(Number(p.income))} rx="3" />}
              {Number(p.expense) > 0 && <rect className="expense" x={x(i) + width * .45} y={90} width={width} height={90 - y(Number(p.expense))} rx="3" />}
            </g>)}
            {points.map((p, i) => {
              if (p.net == null) return null;
              const last = points[i-1]?.net;
              return <g key={p.at} className="net">
                {last != null && <line x1={x(i-1)} x2={x(i)} y1={y(Number(last))} y2={y(Number(p.net))} stroke="currentColor" strokeWidth="2" vectorEffect="non-scaling-stroke" />}
                {(hover === i || (last == null && points[i+1]?.net == null)) && <circle cx={x(i)} cy={y(Number(p.net))} r="4" />}
              </g>;
            })}
            {hover != null && <path d={`M${x(hover)} 4 V176`} stroke="var(--ink-3)" strokeDasharray="3 4" />}
          </svg>
          <input type="range" min={0} max={points.length-1} aria-label="查看收支时间点" aria-valuetext={description}
            value={hover ?? points.length-1} onChange={e => setHover(+e.target.value)}
            onFocus={() => setHover(i => i ?? points.length-1)} onBlur={() => setHover(undefined)}
            onPointerMove={e => {
              const box = e.currentTarget.getBoundingClientRect();
              setHover(Math.min(points.length-1, Math.max(0, Math.floor((e.clientX-box.left)/box.width*points.length))));
            }} onPointerLeave={e => {if (e.pointerType === 'mouse') setHover(undefined);}} />
          <div className="flow-ticks">{points.map((p, i) => (
            <span key={p.at} style={{left: `${x(i)/9.6}%`}} className={daily ? (i % 2 ? 'minor' : '') : i % 4 !== 2 ? 'skip' : i % 8 !== 2 ? 'minor' : ''}>{label(p.at)}</span>
          ))}</div>
          {selected && <div className="flow-tip" style={{left: `clamp(78px, ${x(hover!)/9.6}%, 100% - 78px)`}}>
            <strong>{label(selected.at)}</strong>
            {series.map(k => <div key={k}><span className={k}>{names[k]}</span>{signed(selected,k)}</div>)}
          </div>}
        </div>
      </div>
      <div className="flow-legend">{series.map(k => <span key={k} className={k}>{names[k]}</span>)}</div>
      <div className="hint">收入按账号余额增量估算，支出只计已确认扣费。缺少可比余额时，净增断线。</div>
    </div>
  );
}
