import {useEffect, useState} from 'react';
import type {AccountRow, ModelLimit} from '@/api/contracts';
import {formatTime} from '@/utils';
import './modelLimits.css';

const reason = {
  modelLimited: '模型限流', modelBusy: '模型繁忙', modelUnavailable: '模型不可用 · 无权限', upstreamQueued: '账号排队',
};

const key = (l: ModelLimit) => JSON.stringify([l.nodeId, l.accountRef, l.model, l.reason === 'upstreamQueued']);

// A snapshot describes the actual routing decision. Receipts cover the gap
// before the next heartbeat and provide times for pre-upgrade Workers.
export function activeLimits(rows: AccountRow[], receipts: ModelLimit[], now: number) {
  const list = new Map<string, ModelLimit>();
  for (const entry of receipts) {
    if (Date.parse(entry.until) <= now || !Number.isFinite(Date.parse(entry.until))) continue;
    const l = {...entry, model: entry.model.replace(/^cn:/, '')};
    const prev = list.get(key(l));
    if (!prev || Date.parse(l.until)>Date.parse(prev.until)) list.set(key(l),l);
  }
  for (const {nodeId, account} of rows) {
    for (const [id, until] of Object.entries(account.modelLimits ?? {})) {
      if (!(Date.parse(until) > now)) continue;
      const l = {model:id.replace(/^cn:/,''), nodeId, accountRef:account.accountRef, until, ...account.modelLimitInfo?.[id]};
      const old = list.get(key(l));
      const matched = old && Math.abs(Date.parse(until)-Date.parse(old.until)) < 2000;
      list.set(key(l), matched ? {...old,...l} : l);
    }
  }
  return [...list.values()].sort((a,b)=>Date.parse(a.until)-Date.parse(b.until));
}

function span(seconds: number) {
  const h = Math.floor(seconds/3600);
  const m = Math.floor(seconds/60)%60;
  const s = seconds%60;
  return [h && h+'小时', m && m+'分', s && s+'秒'].filter(Boolean).join('') || '0秒';
}

export function ModelLimits({rows, receipts=[], names, waiting, error}: {
  rows: AccountRow[]; receipts?: ModelLimit[]; names?: Map<string,string>; waiting?: boolean; error?: string;
}) {
  const [now, set] = useState(Date.now);
  const items = activeLimits(rows,receipts,now);
  const running = items.length>0;
  useEffect(()=>{
    if (!running) return;
    set(Date.now());
    const timer = window.setInterval(()=>set(Date.now()),1000);
    return ()=>window.clearInterval(timer);
  },[running]);
  if (!names && !running) return null;
  return <div className={names ? 'box limits' : 'inline-limits'}>
    {names && <div className="issue-title">模型限流与不可用 <span className="tag warn">{items.length}</span></div>}
    {items.map(l=>{
      const end = Date.parse(l.until);
      const start = Date.parse(l.startedAt ?? '');
      return <a className="limit-entry" key={key(l)}
        href={'#logs?model='+encodeURIComponent(l.model)+'&account='+encodeURIComponent(l.accountRef)}>
        <span className="limit-model"><strong>{l.model}</strong><span className={'tag health '+(l.reason==='modelUnavailable'?'critical':'waiting')}>{l.reason ? reason[l.reason] : '模型冷却'}</span></span>
        {names && <span>{names.get(l.accountRef) ?? l.accountRef} · {names.get(l.nodeId) ?? l.nodeId}</span>}
        <span className="limit-clock">
          {start<end && <>共 {span(Math.round((end-start)/1000))} · </>}
          <b>剩余 {span(Math.ceil((end-now)/1000))}</b>
        </span>
        <span className="limit-time">{start<end && <>{formatTime(l.startedAt!)} 开始 · </>}{formatTime(l.until)} 预计恢复</span>
      </a>;
    })}
    {!running && <div className="issue hint">{waiting?'正在获取限流信息…':error?'请求回执读取失败，当前快照无模型限制':'当前没有限流或不可用的模型'}</div>}
  </div>;
}
