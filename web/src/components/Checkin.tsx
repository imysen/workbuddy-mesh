import {useEffect,useRef,useState} from 'react';
import {createPortal} from 'react-dom';
import {CalendarCheck, Check, Gift, History} from 'lucide-react';
import type {AccountRow, CheckinPlan} from '@/api/contracts';
import {center} from '@/api/center';
import {accountName} from '@/labels';
import {formatTime} from '@/utils';
import {Notice, Sheet, useAction, useResource, pushToast} from './shared';
import {Choice} from './Choice';
import './checkin.css';

const states:Record<string,string> = {
  success:'签到成功', already:'今日已签', pending:'待执行', running:'签到中', temporary:'暂时失败',
  denied:'请求被拒', limited:'请求限流', unsupported:'不支持签到', inactive:'活动未开启', unknown:'结果待核实',
  auth:'授权异常', restricted:'账号受限', failed:'签到失败', skipped:'暂不可签', upgrade:'需更新节点',
  cancelled:'已取消', unsigned:'查到未签', busy:'节点繁忙',
};
const sources = {manual:'手动',login:'扫码',scheduled:'定时'};
const done = (s:string) => s==='success' || s==='already';
export function canCheckin(a:AccountRow) {
  const state=a.checkin?.state ?? '';
  if (state==='limited' && a.checkin?.due && Date.parse(a.checkin.due)>Date.now()) return false;
  return !done(state) && !['pending','running','inactive','unsupported','restricted'].includes(state)
    && a.isEnabled && a.account.inFlight===0 && ['ready','no_model','exhausted','unknown_quota'].includes(a.availability);
}
interface Action {busy:boolean; submit:(accounts:AccountRow[])=>Promise<void>}
export function CheckinButton({row,busy,submit}:Action & {row:AccountRow}) {
  const last=row.checkin;
  const state=last?.state ?? '';
  const title=last ? states[state]+' · '+formatTime(last.at)+(last.due?' · 等待至 '+formatTime(last.due):'') : canCheckin(row)?'每日签到':'请先检查账号与节点状态';
  return <button type="button" className={'xs sign-action'+(done(state)?' checked':'')}
    disabled={busy || !canCheckin(row)} title={title} onClick={()=>submit([row])}>
    {done(state)?<Check size={14}/>:<Gift size={14}/>}
    {done(state)?'已签':state==='unknown'?'核实签到':state==='pending'?(last?.verify?'待核实':'待签到'):state==='running'?'签到中':states[state] ?? '签到'}
  </button>;
}

export function CheckinMenu({accounts,targets,busy,submit}:Action & {accounts:AccountRow[];targets:AccountRow[]}) {
  const [open,set]=useState(false);
  return <>
    <button type="button" onClick={()=>set(true)}><History size={15}/>签到记录与计划</button>
    <button type="button" disabled={busy || !targets.length} onClick={()=>submit(targets)}
      title="仅签到当前筛选范围内可签到的账号，跨分页">
      <CalendarCheck size={15}/>{targets.length?'一键签到 · '+targets.length:'暂无待签'}
    </button>
    {open && createPortal(<CheckinHistory accounts={accounts} close={()=>set(false)} />,document.body)}
  </>;
}

function CheckinHistory({accounts,close}:{accounts:AccountRow[];close:()=>void}) {
  const [ref,setRef]=useState('');
  const [plan,setPlan]=useState<CheckinPlan>();
  const history=useResource(()=>center.checkins(ref),0);
  const previous=useRef(ref);
  useEffect(()=>{
    if (previous.current!==ref){previous.current=ref; void history.refresh(true);}
  },[ref,history.refresh]);
  const action=useAction();
  const names=new Map(accounts.map(a=>[a.account.accountRef,accountName(a)]));
  const current=plan ?? history.data?.plan;
  const save=()=>action.run(async()=>{
    if (!current) return;
    await center.saveCheckinPlan(current);
    pushToast('签到计划已保存','ok');
    await history.refresh();
    setPlan(undefined);
  });
  return <Sheet title="每日签到" description="按北京时间自然日统计，已签账号当天自动跳过。" size="lg" busy={action.busy} close={close}>
    {current && <div className="sign-plan">
      <label><input type="checkbox" checked={current.login} onChange={e=>setPlan({...current,login:e.target.checked})}/>扫码授权成功后签到</label>
      <label><input type="checkbox" checked={current.enabled} onChange={e=>setPlan({...current,enabled:e.target.checked})}/>每日定时签到</label>
      <button className="primary xs" disabled={action.busy || !plan || !current.hours.length} onClick={save}>保存计划</button>
      {current.enabled && <div className="sign-hours" role="group" aria-label="选择签到整点">
        {Array.from({length:24},(_,hour)=>{
          const on=current.hours.includes(hour);
          return <button key={hour} type="button" className={'xs '+(on?'primary':'')} aria-pressed={on}
            onClick={()=>setPlan({...current,hours:on?current.hours.filter(h=>h!==hour):[...current.hours,hour]})}>
            {String(hour).padStart(2,'0')}:00
          </button>;
        })}
      </div>}
    </div>}
    <Notice error={action.error}/>
    <div className="acts">
      <strong>签到记录</strong>
      <Choice value={ref} aria-label="筛选签到账号" onValueChange={v=>{setRef(v);}}>
        <option value="">全部账号</option>
        {accounts.map(a=><option key={a.account.accountRef} value={a.account.accountRef}>{accountName(a)}</option>)}
      </Choice>
      <button disabled={history.loading} onClick={()=>history.refresh()}>刷新</button>
    </div>
    <Notice {...history}/>
    {history.data && (history.data.logs.length===0 ? <div className="empty">暂无签到记录</div> :
      <div className="sign-logs">{history.data.logs.map((l,i)=><div key={i}>
        <span>{formatTime(l.at)}</span><b>{names.get(l.accountRef)??l.accountRef}</b>
        <span>{l.verify?'核实':sources[l.source]}</span>
        <span className={'tag health '+(done(l.state)?'good':['pending','running'].includes(l.state)?'waiting':'review')}>{states[l.state]??l.state}</span>
        {l.due && <small style={{gridColumn:'1/-1'}}>等待至 {formatTime(l.due)}</small>}
      </div>)}</div>)}
  </Sheet>;
}
