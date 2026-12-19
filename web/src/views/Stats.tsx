import {useState} from 'react';
import {center} from '@/api/center';
import type {Execution} from '@/api/contracts';
import {Notice, useResource} from '@/components/shared';
import {amount} from '@/utils';

interface DayBucket {
  day: string;
  requests: number;
  failed: number;
}

function UsageBarChart({rows, clipped, loading}: {rows: Execution[]; clipped: boolean; loading: boolean}) {
  const start = new Date();
  start.setHours(0, 0, 0, 0);
  start.setDate(start.getDate() - 13);

  const daily = new Map<string, DayBucket>();
  for (let i = 0; i < 14; i++) {
    const d = new Date(start.getTime() + i * 86400000);
    const key = d.toLocaleDateString('zh-CN', {month: '2-digit', day: '2-digit'});
    daily.set(key, {day: key, requests: 0, failed: 0});
  }

  for (const row of rows) {
    const d = new Date(row.createdAt);
    if (d < start) continue;
    const key = d.toLocaleDateString('zh-CN', {month: '2-digit', day: '2-digit'});
    const entry = daily.get(key);
    if (!entry) continue;
    entry.requests++;
    if (row.receipt?.outcome === 'rejected' || row.receipt?.outcome === 'failed') {
      entry.failed++;
    }
  }

  const series = Array.from(daily.values());
  const total = series.reduce((sum, item) => sum + item.requests, 0);
  const maxVal = Math.max(1, ...series.map((item) => item.requests));
  const avgVal = total / series.length;

  const W = 1000;
  const H = 200;
  const padL = 42;
  const padR = 16;
  const padT = 18;
  const padB = 28;
  const plotW = W - padL - padR;
  const plotH = H - padT - padB;
  const step = plotW / series.length;
  const barW = Math.max(12, Math.min(36, step * 0.56));
  const yOf = (v: number) => padT + plotH - (v / maxVal) * plotH;

  return (
    <div className="uschart">
      <div className="uschart-hd">
        <span className="lb">近 14 天调用趋势</span>
        <span className="note">{clipped ? '仅统计最近 200 条记录' : `共 ${total} 次请求`}</span>
        <span className="grow" />
        <span className="legend">
          <i className="sw sw-p" />
          成功/进行中
          <i className="sw sw-e" />
          失败
          <i className="sw sw-t" />
          日均
        </span>
      </div>
      <div className="uschart-body">
        {total === 0 ? (
          <div className="us-empty">{loading ? '加载中…' : '近 14 天暂无调用记录'}</div>
        ) : (
          <svg viewBox={`0 0 ${W} ${H}`} role="img" aria-label="近 14 天调用趋势柱状图">
            {[0, 0.5, 1].map((ratio) => {
              const y = padT + plotH * (1 - ratio);
              const val = Math.round(maxVal * ratio);
              return (
                <g key={ratio}>
                  <line x1={padL} y1={y} x2={W - padR} y2={y} className={ratio === 0 ? 'ax' : 'gl'} />
                  <text x={padL - 6} y={y + 3} textAnchor="end" className="tk">
                    {val}
                  </text>
                </g>
              );
            })}
            <line x1={padL} y1={yOf(avgVal)} x2={W - padR} y2={yOf(avgVal)} className="avg" />
            {series.map((item, idx) => {
              const cx = padL + idx * step + step / 2;
              const x = cx - barW / 2;
              const okCount = Math.max(0, item.requests - item.failed);
              const totalH = (item.requests / maxVal) * plotH;
              const failH = (item.failed / maxVal) * plotH;
              const okH = Math.max(0, totalH - failH);
              const yTop = padT + plotH - totalH;
              return (
                <g key={item.day}>
                  {okCount > 0 && (
                    <rect
                      x={x}
                      y={yTop + failH}
                      width={barW}
                      height={okH}
                      rx={2}
                      fill="var(--accent)"
                    >
                      <title>{`${item.day}：总请求 ${item.requests}，失败 ${item.failed}`}</title>
                    </rect>
                  )}
                  {item.failed > 0 && (
                    <rect
                      x={x}
                      y={yTop}
                      width={barW}
                      height={failH}
                      rx={2}
                      fill="var(--bad)"
                    >
                      <title>{`${item.day}：总请求 ${item.requests}，失败 ${item.failed}`}</title>
                    </rect>
                  )}
                  {item.requests === maxVal && (
                    <text x={cx} y={Math.max(11, yTop - 4)} textAnchor="middle" className="tk-peak">
                      {item.requests}
                    </text>
                  )}
                  <text x={cx} y={H - 8} textAnchor="middle" className="tk">
                    {item.day}
                  </text>
                </g>
              );
            })}
          </svg>
        )}
      </div>
    </div>
  );
}

export default function Stats() {
  const s = useResource(center.overview);
  const usage = useResource(() => center.executions({limit: 200}));
  const [dim, setDim] = useState<'model' | 'node'>('model');

  const m = s.data;
  const records = usage.data?.items ?? [];
  const start = new Date();
  start.setHours(0, 0, 0, 0);
  start.setDate(start.getDate() - 13);
  const clipped =
    !!usage.data?.nextCursor && Date.parse(records.at(-1)?.createdAt ?? '') >= +start;

  const agg = new Map<
    string,
    {name: string; requests: number; failed: number; input: number; output: number}
  >();
  for (const r of records) {
    const key = dim === 'model' ? r.model : r.nodeId;
    const item = agg.get(key) ?? {name: key, requests: 0, failed: 0, input: 0, output: 0};
    item.requests++;
    if (r.receipt?.outcome === 'failed' || r.receipt?.outcome === 'rejected') item.failed++;
    item.input += r.receipt?.usage?.inputTokens ?? 0;
    item.output += r.receipt?.usage?.outputTokens ?? 0;
    agg.set(key, item);
  }
  const ranked = Array.from(agg.values()).sort((a, b) => b.requests - a.requests);

  return (
    <div>
      <Notice {...s} loading={s.loading && !m} />

      <div className="box">
        <header>
          <h3>用量总览</h3>
          <span className="grow" />
          <span className="note">每 30 秒自动刷新</span>
          <button
            type="button"
            className="xs"
            onClick={() => {
              void s.refresh();
              void usage.refresh();
            }}
          >
            刷新
          </button>
        </header>

        {m && (
          <div className="kpis">
            <div className="kpi c-accent">
              <div className="k">累计请求</div>
              <div className="v">{amount(m.requestCount)}</div>
              <div className="s">总派单次数</div>
            </div>
            <div className="kpi c-soft">
              <div className="k">输入 Token</div>
              <div className="v">{amount(m.inputTokens)}</div>
              <div className="s">累计 Prompt</div>
            </div>
            <div className="kpi c-ok">
              <div className="k">输出 Token</div>
              <div className="v">{amount(m.outputTokens)}</div>
              <div className="s">累计 Completion</div>
            </div>
            <a className="kpi c-warn" href="#logs?settlement=pending">
              <div className="k">已确认消耗</div>
              <div className="v">{amount(m.confirmedCredits)}</div>
              <div className="s">积分 · {m.pendingCount} 笔待核对</div>
            </a>
          </div>
        )}

        <div className="pad">
          <Notice error={usage.error} refresh={usage.refresh} />
          <UsageBarChart rows={records} clipped={clipped} loading={usage.loading} />
        </div>
      </div>

      <div className="box">
        <header>
          <h3>用量明细</h3>
          <span className="vtabs">
            <button
              type="button"
              className={dim === 'model' ? 'on' : undefined}
              onClick={() => setDim('model')}
            >
              按模型
            </button>
            <button
              type="button"
              className={dim === 'node' ? 'on' : undefined}
              onClick={() => setDim('node')}
            >
              按节点
            </button>
          </span>
          <span className="grow" />
          <span className="note">基于最近 {records.length} 条记录</span>
        </header>

        {ranked.length ? (
          <div className="tbl-wrap">
            <table className="acc zebra">
              <thead>
                <tr>
                  <th>{dim === 'model' ? '模型' : '节点'}</th>
                  <th className="r">请求数</th>
                  <th className="r">失败数</th>
                  <th className="r">输入 Token</th>
                  <th className="r">输出 Token</th>
                  <th>占比</th>
                </tr>
              </thead>
              <tbody>
                {ranked.map((item) => {
                  const pct = records.length ? Math.round((item.requests / records.length) * 100) : 0;
                  return (
                    <tr key={item.name}>
                      <td className="wide">
                        <code>{item.name}</code>
                      </td>
                      <td className="num r" data-l="请求">
                        {item.requests}
                      </td>
                      <td
                        className="num r"
                        data-l="失败"
                        style={{color: item.failed ? 'var(--bad)' : undefined}}
                      >
                        {item.failed}
                      </td>
                      <td className="num r" data-l="输入">
                        {amount(item.input)}
                      </td>
                      <td className="num r" data-l="输出">
                        {amount(item.output)}
                      </td>
                      <td data-l="占比">
                        <div className="num" style={{fontSize: 11.5}}>
                          {pct}%
                        </div>
                        <div className="us-mix">
                          <i style={{width: `${pct}%`}} />
                        </div>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        ) : (
          <div className="empty">
            <div className="big">{usage.loading ? '加载中…' : '暂无调用数据'}</div>
          </div>
        )}
      </div>
    </div>
  );
}
