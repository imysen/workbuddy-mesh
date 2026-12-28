import {Choice} from '@/components/Choice';
import {Server, CircleCheck, Clock, WifiOff, CirclePause, RefreshCw, Plus, Download, RotateCw, Settings2, Pencil, TerminalSquare, Trash2, ChevronDown, ArrowUpRight, Activity} from 'lucide-react';
import {StatCard, PageHeader} from '@/components/shared';
import {lazy, Suspense, useState, type Dispatch, type SetStateAction} from 'react';
import {center, type MeshNode} from '@/api/center';
import {accountConcurrency, accountName, accountState, healthClass} from '@/labels';
import type {AccountRow} from '@/api/contracts';
import './nodes.css';
import {amount, duration, formatTime, hashParam} from '@/utils';
import {CopyText, Fields, Notice, pushToast, Sheet, useAction, useResource} from '@/components/shared';

const Shell = lazy(() => import('@/components/Terminal'));

const states = {
  clock_skew: '时间异常',
  online: '在线',
  version_low: '版本过低', protocol_incompatible: '协议不兼容', version_invalid: '版本无效',
  pending: '待接入',
  offline: '离线',
  disabled: '已停用',
} as const;

type DialogState = {type: 'add'} | {type: 'install' | 'ssh' | 'manage' | 'remark' | 'rename' | 'remove' | 'terminal'; node: MeshNode};

interface NodeDialogProps {
  node: MeshNode;
  close: () => void;
  refresh: () => Promise<void>;
}

function nodeTagClass(state: MeshNode['state']) {
  if (state === 'online') return 'tag ok';
  if (state === 'pending') return 'tag warn';
  if (state === 'offline' || ['version_low','protocol_incompatible','version_invalid'].includes(state) || state === 'clock_skew') return 'tag health node';
  return 'tag mute';
}

function AvailabilityChart({sla}: {sla: MeshNode['sla']}) {
  const [hover, point] = useState<number>();
  const pct = sla?.samples ? `${(100 * sla.online / sla.samples).toFixed(2)}%` : '—';
  const slot = hover != null && sla ? new Date(Date.parse(sla.start) + hover * 3600000) : null;
  const time = slot?.toLocaleTimeString('zh-CN',{hour:'2-digit',minute:'2-digit',hour12:false});
  const v = hover == null ? null : sla?.hourly[hover];
  return <div className="node-sla">
    <div className="node-line"><span>24h SLA</span><strong>{pct}</strong>
      <span className="node-sla-readout">{time ? `${time} 起 · ${v == null ? '无采样' : v.toFixed(2)+'%'}` : sla ? `${sla.samples} 次采样` : '暂无采样'}</span>
    </div>
    <svg role="img" aria-label={`近 24 小时节点在线率 ${pct}`} viewBox="0 0 240 38" preserveAspectRatio="none"
      onPointerLeave={() => point(undefined)} onPointerMove={e => {
        const box = e.currentTarget.getBoundingClientRect();
        point(Math.min(23,Math.max(0,Math.floor((e.clientX-box.left)*24/box.width))));
      }}>
      <title>每分钟采样一次，按小时展示。未采样时段不计入在线率。</title>
      <path d="M0 4H240 M0 19H240 M0 34H240" fill="none" stroke="var(--line)" strokeDasharray="2 3"/>
      {sla?.hourly.map((value,i) => {
        if (value == null) return null;
        const prev = sla.hourly[i-1];
        const x=i*10, y=34-value*.3, y0=prev==null?y:34-prev*.3;
        const line=`M${x} ${y0} L${x+5} ${y} H${x+10}`;
        return <g key={i} color={value===100?'var(--ok)':value===0?'var(--bad)':'var(--warn)'}>
          <path d={`${line} V36 H${x} Z`} fill="currentColor" opacity=".09"/>
          <path d={line} fill="none" stroke="currentColor" vectorEffect="non-scaling-stroke" strokeWidth="1.8"/>
        </g>;
      })}
      {hover!=null && <rect x={hover*10} width="10" height="38" fill="var(--ink)" opacity=".09"/>}
    </svg>
  </div>;
}

function NodeCard({n, rows, show, refresh, accountError}: {
  n: MeshNode; rows?: AccountRow[]; show: Dispatch<SetStateAction<DialogState | undefined>>; refresh:()=>Promise<void>; accountError:boolean;
}) {
  const check = useAction();
  const [result, setResult] = useState<{ms:number; time:string; note:string}>();
  const m = n.machine;
  const egress = m?.egress;
  const stale = egress && (n.state === 'offline' || Date.now() - Date.parse(egress.checkedAt) > 3600000);
  const pending = n.state === 'pending';
  const disabled = n.state === 'disabled';
  const retry = !pending && !disabled && n.state !== 'online';
  const ssh = !n.ssh.enabled ? '未启用' : !n.ssh.keyAvailable ? '缺少密钥' : !n.ssh.hostKeySha256 ? '缺少指纹' : '已配置';
  const open = (type:Exclude<DialogState['type'],'add'>) => show({type,node:n});
  const checkNow = () => check.run(async () => {
    setResult(undefined);
    try {
      const {node,latencyMs} = await center.checkNode(n.nodeId);
      const note = node.state === 'online' ? '连接已恢复' : `可连接，${states[node.state]}，等待心跳恢复`;
      setResult({ms:latencyMs,time:new Date().toLocaleTimeString('zh-CN',{hour12:false}),note});
    } finally { await refresh(); }
  });
  const mem = m?.memoryMiB;
  const machine = [m?.os,n.arch,m && `${m.cpus} 核`,mem && (mem>=1024?`${Number((mem/1024).toFixed(1))} GiB`:`${mem} MiB`),m && (m.mode==='docker'?'Docker':'二进制')].filter(Boolean);
  const href=`#accounts?node=${encodeURIComponent(n.nodeId)}`;
  return <article className="node-card" aria-label={n.name}>
    <div className="node-line node-title">
      <h4>{n.name}<button type="button" className="icon ghost node-rename" title="修改节点名称"
        aria-label={`修改节点名称 ${n.name}`} onClick={() => open('rename')}><Pencil size={14}/></button></h4>
      <span className={nodeTagClass(n.state)}>{states[n.state]}</span>
      {retry && <span className="node-latency">{check.busy?'重试中…':check.error?'重试失败':result?'已重试':'未重试'}</span>}
      {n.version && <span className="node-version">{n.version}</span>}
      {result && <span className="node-latency" title={`最近检测 ${result.time}，含 TLS 握手`}><Activity size={13}/>{result.ms} ms</span>}
    </div>
    <div className="node-id">{n.nodeId} · {n.wireGuardIp}</div>
    <div className="node-line node-egress">
      <span title={egress ? `IPIP.net · 检测于 ${formatTime(egress.checkedAt)}` : undefined}>
        {egress ? (egress.ip.includes(':') ? '公网 IPv6' : '公网 IPv4') : '公网 IP'}
      </span>
      {egress ? <>
        <bdi>{egress.ip}</bdi>
        <span>{[egress.location, egress.isp].filter(Boolean).join(' · ') || '属地未知'}</span>
        {stale && <span className="tag warn">上次检测</span>}
      </> : <span>{pending ? '待接入' : '未上报'}</span>}
    </div>
    <div className="node-line node-spec">{machine.length ? machine.join(' · ') : '等待设备上报'}</div>
    <div className="node-line node-meta"><span>{n.lastSeenAt ? `上报 ${formatTime(n.lastSeenAt)}` : '尚未上报'}</span>
      {n.uptimeSeconds>0 && <span>运行 {duration(n.uptimeSeconds)}</span>}
      <button type="button" className="link-btn" onClick={()=>open('ssh')}>SSH {ssh}</button>
    </div>
    <div className="node-remark">
      <button type="button" className="link-btn" aria-label={`编辑节点备注 ${n.name}`} onClick={() => open('remark')}>
        <Pencil size={12}/>{n.remark ? '备注' : '添加备注'}
      </button>
      {n.remark && <span>{n.remark}</span>}
    </div>
    <AvailabilityChart sla={n.sla}/>
    <details className="node-accounts">
      <summary><ChevronDown size={14}/>绑定账号 {rows?.length ?? '—'}
        <span>{accountError ? '快照读取失败' : !rows ? '读取中…' : `${rows.filter(a=>a.availability==='ready').length} 可用`}</span>
      </summary>
      {rows?.map(a => <div className="node-account" key={a.account.accountRef}>
        <div><strong title={a.account.accountRef}>{accountName(a)}</strong><small>{a.label && `${a.account.nickname ? a.label : a.account.accountRef} · `}{accountConcurrency(a)} 并发</small>
          <small>快照 {formatTime(a.generatedAt)}{a.availability !== a.account.state && ` · 当时${accountState[a.account.state]}`}</small></div>
        <div><span className={healthClass(a.availability)}>{accountState[a.availability]}</span><small>{amount(a.availableCredits)} 积分</small></div>
      </div>)}
      {rows && !rows.length && <p>该节点尚未绑定账号</p>}
      <a href={href}>查看账号详情 <ArrowUpRight size={13}/></a>
    </details>
    {retry && check.error && <p role="alert" className="node-failure">{check.error}</p>}
    {retry && result && <p className="node-result">{result.time} · {result.note}</p>}
    <div className="node-actions">
      {disabled ? <button className="xs" onClick={()=>open('manage')}>启用节点</button> : pending ?
        <button className="primary xs" onClick={()=>open('install')}><Download size={14}/>安装</button> :
        retry && <button className="xs" title="通过隧道检测 Worker 连通性" disabled={check.busy} onClick={checkNow}>
          <RotateCw size={14}/>{check.busy?'重试中…':'手动重试'}</button>}
      <button className="xs" disabled={ssh!=='已配置'} onClick={()=>open('terminal')}><TerminalSquare size={14}/>终端</button>
      <button className="xs" aria-label={`管理 ${n.name}`} onClick={()=>open('manage')}><Settings2 size={14}/>管理</button>
      <button className="xs ghost danger" aria-label={`删除节点 ${n.name}`} onClick={()=>open('remove')}><Trash2 size={14}/>删除</button>
    </div>
  </article>;
}

export default function Nodes() {
  const s = useResource(center.nodes);
  const accounts = useResource(center.accounts);
  const refresh = async () => {await Promise.all([s.refresh(), accounts.refresh()]);};
  const nodes = s.data ?? [];
  const byNode = new Map<string, AccountRow[]>();
  for (const row of accounts.data ?? []) {
    const list = byNode.get(row.nodeId) ?? [];
    list.push(row);
    byNode.set(row.nodeId, list);
  }
  const [status, filter] = useState('');
  const [q, type] = useState('');
  const [d, show] = useState<DialogState | undefined>(hashParam('add') === '1' ? {type: 'add'} : undefined);

  function close() {
    show(undefined);
    if (hashParam('add')) history.replaceState(null, '', '#nodes');
  }

  const add = () => show({type: 'add'});
  const filtered = nodes.filter(
    (n) =>
      (!status || n.state === status) &&
      [n.name, n.nodeId, n.wireGuardIp, n.remark, n.machine?.egress?.ip, n.machine?.egress?.location, n.machine?.egress?.isp]
        .some((x) => x?.toLowerCase().includes(q.trim().toLowerCase())),
  );
  const props = d && d.type !== 'add' ? {node: d.node, close, refresh} : null;

  return (
    <div>
      <PageHeader id="nodes">
        <button disabled={s.loading || accounts.loading} onClick={refresh}><RefreshCw size={15} />刷新</button>
        <button className="primary" onClick={add}><Plus size={16} />添加节点</button>
      </PageHeader>
      <Notice {...s} loading={!s.data && s.loading} />

      {s.data && (
        <>
          <div className="stats s5">
            <StatCard icon={Server} label="节点总数" value={nodes.length} />
            <StatCard icon={CircleCheck} label="在线" tone="good" value={nodes.filter(n => n.state === 'online').length} />
            <StatCard icon={Clock} label="待接入" tone="warn" value={nodes.filter(n => n.state === 'pending').length} />
            <StatCard icon={WifiOff} label="离线" tone="bad" value={nodes.filter(n => n.state === 'offline').length} />
            <StatCard icon={CirclePause} label="已停用" value={nodes.filter(n => n.state === 'disabled').length} />
          </div>

          <div className="box node-list">
            <header>
              <h3>
                节点列表
                <span className="hint">WireGuard 边缘 Worker 接入、配对与 SSH 终端</span>
              </h3>
              <span className="grow" />
              <span className="note">共 {filtered.length} 台</span>
            </header>

            <div className="fbar">
              <input
                type="search"
                aria-label="搜索节点"
                value={q}
                onChange={(e) => type(e.target.value)}
                placeholder="搜索名称、标识、IP、属地、运营商或备注"
              />
              <Choice className="compact-filter" aria-label="节点状态" value={status} onValueChange={selectedValue => filter(selectedValue)}>
                {Object.entries({'':'全部状态', ...states}).map(([id, name]) => <option key={id} value={id}>{name} ({nodes.filter(n => !id || id === n.state).length})</option>)}
              </Choice>
              <span className="chips">
                {Object.entries({'': '全部', ...states}).filter(([id]) => !id || id === status || ['online','offline','pending','disabled'].includes(id) || nodes.some(n => n.state === id)).map(([id, name]) => (
                  <button
                    key={id}
                    type="button"
                    className={status === id ? 'xs chip on' : 'xs chip'}
                    aria-pressed={status === id}
                    onClick={() => filter(id)}
                  >
                    {name}
                    <span className="cnt">{nodes.filter((n) => !id || id === n.state).length}</span>
                  </button>
                ))}
              </span>
            </div>

            {accounts.error && <Notice error={`无法读取账号快照：${accounts.error}`} refresh={accounts.refresh} />}
            {filtered.length ? (
              <div className="node-grid">
                {filtered.map(n => <NodeCard key={`${n.nodeId}:${n.state}:${n.version}`} n={n} rows={accounts.data ? byNode.get(n.nodeId) ?? [] : undefined}
                  accountError={!!accounts.error} show={show} refresh={refresh} />)}
              </div>
            ) : nodes.length ? (
              <div className="empty">
                <div className="big">没有匹配的节点</div>
                <button
                  type="button"
                  onClick={() => {
                    filter('');
                    type('');
                  }}
                >
                  清除筛选
                </button>
              </div>
            ) : (
              <div className="empty">
                <div className="big">暂无节点</div>
                <div className="sub">添加新宿主机，一条命令配置 WireGuard、SSH 和 Worker。</div>
              </div>
            )}
          </div>
        </>
      )}

      {d?.type === 'add' && (
        <Create
          close={close}
          saved={(node) => {
            show({type: 'install', node});
            filter('');
            type('');
            void s.refresh();
          }}
        />
      )}
      {props && d?.type === 'install' && <Install {...props} />}
      {props && d?.type === 'manage' && (
        <Manage {...props} remove={() => show({type: 'remove', node: props.node})} />
      )}
      {props && d?.type === 'remark' && <EditRemark {...props} />}
      {props && d?.type === 'rename' && <RenameNode {...props} refresh={s.refresh} />}
      {props && d?.type === 'remove' && <RemoveNode {...props} />}
      {props && d?.type === 'ssh' && <SSH {...props} />}
      {props && d?.type === 'terminal' && (
        <Suspense fallback={<Notice loading />}>
          <Shell node={props.node} close={close} />
        </Suspense>
      )}
    </div>
  );
}

function Create({close, saved}: {close: () => void; saved: (n: MeshNode) => void}) {
  const a = useAction();
  const [name, set] = useState('');
  const [remark, setRemark] = useState('');
  const [id, edit] = useState<string>();
  const [ip, address] = useState('');
  const settings = useResource(center.releases, 0);
  const [choice, toggle] = useState<boolean>();
  const auto = choice ?? (settings.data?.autoEnroll !== false);
  const [suffix] = useState(() => crypto.getRandomValues(new Uint32Array(1))[0]!.toString(36).slice(-5));
  const slug = name
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^[^a-z]+/, '')
    .replace(/-+$/, '')
    .slice(0, 32);
  const nodeId = id ?? `${slug || 'worker'}-${suffix}`;

  return (
    <Sheet
      title="添加节点"
      description="新宿主机只需在终端粘贴一条命令。"
      close={close}
      busy={a.busy}
      size="sm"
    >
      <form
        onSubmit={(e) => {
          e.preventDefault();
          void a.run(async () => {
            const created = await center.createNode({
              name: name.trim(),
              remark: remark.trim() || undefined,
              wireGuardIp: auto ? '' : ip.trim(),
              auto,
              nodeId,
            });
            pushToast('节点已登记', 'ok');
            saved(created);
          });
        }}
      >
        <label className="fld">
          <span className="lb">节点名称</span>
          <input
            required
            maxLength={80}
            value={name}
            placeholder="例如：北京节点"
            onChange={(e) => set(e.target.value)}
          />
        </label>
        <label className="fld">
          <span className="lb">节点备注（选填）</span>
          <textarea rows={2} value={remark} placeholder="例如：机房、用途或到期日期" onChange={e => setRemark(e.target.value)} />
        </label>
        <label className="fld">
          <span className="lb">接入方式</span>
          <Choice aria-label="接入方式" value={auto ? 'auto' : 'manual'} onValueChange={selectedValue => toggle(selectedValue === 'auto')}>
            <option value="manual">已有 WireGuard · 手工登记</option>
            <option value="auto">新宿主机 · 自动分配 WireGuard 与 SSH</option>
          </Choice>
        </label>
        {auto ? (
          <p className="hint">
            自动分配 WireGuard 地址，命令已含 wg0、SSH 公钥和 Worker 配置。支持 root 或 sudo。
          </p>
        ) : (
          <label className="fld">
            <span className="lb">WireGuard 地址</span>
            <input
              required
              autoComplete="off"
              value={ip}
              onChange={(e) => address(e.target.value)}
              placeholder="例如：10.77.61.2"
            />
          </label>
        )}
        <label className="fld">
          <span className="lb">节点标识</span>
          <input
            required
            value={nodeId}
            pattern="^[a-z][a-z0-9\\-]{0,39}$"
            maxLength={40}
            onChange={(e) => edit(e.target.value)}
          />
          <span className="hint">小写字母开头，可含数字和短横线，登记后不可修改。</span>
        </label>
        <Notice error={[...remark.trim()].length > 256 ? '备注不能超过 256 个字符' : a.error} />
        <div className="acts" style={{justifyContent: 'flex-end', marginTop: 14}}>
          <button type="button" disabled={a.busy} onClick={close}>
            取消
          </button>
          <button type="submit" className="primary" disabled={a.busy || [...remark.trim()].length > 256}>
            {auto ? '生成安装命令' : '登记并查看安装方式'}
          </button>
        </div>
      </form>
    </Sheet>
  );
}

function Install({node, close, refresh}: NodeDialogProps) {
  const pending = node.managed && !node.certificateSha256;
  const [issued, setIssued] = useState(node.enrollCommand);
  const saved = useResource(async () => pending && !issued ? center.enrollment(node.nodeId) : undefined, 0);
  const command = issued || saved.data?.enrollCommand;
  const reading = pending && !issued && saved.loading;
  const [replace, setReplace] = useState(false);
  const retry = useAction();
  const s = useResource(async () => pending ? undefined : center.install(node.nodeId), 0);
  const a = useAction();
  const canPair = node.managed || (node.ssh.enabled && node.ssh.keyAvailable && !!node.ssh.hostKeySha256);
  const d = s.data;

  function download() {
    if (!d?.config) return;
    const url = URL.createObjectURL(new Blob([d.config], {type: 'application/json'}));
    const link = document.createElement('a');
    link.href = url;
    link.download = 'worker.json';
    link.click();
    window.setTimeout(() => URL.revokeObjectURL(url), 1000);
  }

  return (
    <Sheet
      title="安装 Worker"
      description={`${node.name} · ${node.wireGuardIp}`}
      busy={a.busy || retry.busy}
      close={close}
    >
      {!pending && <Notice {...s} />}
      {reading && <p role="status" className="hint">正在读取原安装命令…</p>}
      {pending && !issued && !reading && (saved.error ? (
        <Notice error={saved.error} refresh={saved.refresh} />
      ) : !command && (
        <p className="hint">此节点由旧版创建，未留存安装命令。已安装可直接绑定；未安装请使用之前复制的命令，或在下方重新生成。</p>
      ))}
      {pending && command && (
        <>
          <h3>{issued ? '一条命令安装' : '原安装命令'}</h3>
          <p>将整段 Shell 原文一次粘贴到新宿主机的交互终端运行。自动配置 wg0 和 SSH，下载并校验安装脚本，选 1 安装二进制，选 2 使用 Docker。</p>
          <pre className="code-box accent command-preview">{command}</pre>
          <CopyText className="primary" label="一键复制安装命令" text={command} />
          <p className="hint">命令含节点私钥，绑定前可再次复制，绑定后自动清除。请勿分享或写入日志。</p>

        </>
      )}
      {d && !pending && (
        <>
          <div className="hint" style={{marginTop: 0}}>
            {d.detail}
          </div>
          {d.releaseReady && d.command ? (
            <>
              <pre className="code-box accent command-preview">
                {d.command}
              </pre>
              <div className="acts" style={{justifyContent: 'flex-start'}}>
                <CopyText text={d.command} label="一键复制安装命令" />
              </div>
              <div className="hint" style={{marginTop: 0}}>
                v0.2.2 起，在节点终端运行命令后可选 1（二进制 + systemd）或 2（Docker
                Compose）。回车沿用已有方式，首次默认选 1。
              </div>
            </>
          ) : (
            <div>
              <button type="button" className="xs" onClick={() => s.refresh()}>
                刷新安装信息
              </button>
            </div>
          )}
          {d.config && (
            <details>
              <summary style={{cursor: 'pointer', fontSize: 12.5, color: 'var(--ink-2)'}}>
                手动安装配置（worker.json）
              </summary>
              <pre className="code-box" style={{marginTop: 8}} tabIndex={0}>
                {d.config}
              </pre>
              <div className="acts" style={{justifyContent: 'flex-start', marginTop: 8}}>
                <CopyText text={d.config} label="复制配置" />
                <button type="button" className="xs" onClick={download}>
                  下载 worker.json
                </button>
              </div>
            </details>
          )}
        </>
      )}

      {node.certificateSha256 ? (
        <Fields rows={[['已确认指纹', node.certificateSha256]]} />
      ) : canPair ? (
        <>
          <p>已经运行过安装命令？直接验证并绑定即可，无需重复安装。</p>
          <p className="hint">中控通过现有 WireGuard 隧道验证 SSH 身份并读取 Worker 证书指纹。</p>
          <Notice error={a.error} />
          {node.isEnabled === false && <p className="hint">节点已停用，请先在「管理」中启用。</p>}
          <button type="button" className="primary" disabled={a.busy || retry.busy || node.isEnabled === false}
            onClick={() => a.run(async () => {
              await center.pair(node.nodeId);
              pushToast('已固定宿主机与 Worker 指纹', 'ok');
              close();
              await refresh();
            })}>
            {a.busy ? '正在验证宿主机…' : '验证宿主机并绑定'}
          </button>
          {pending && !reading && node.isEnabled !== false && (
            <details className="replace-install" key={command ? 'saved' : 'missing'} onToggle={(e) => { if (!e.currentTarget.open) setReplace(false); }}>
              <summary>重新生成 wg0 配置</summary>
              <p>仅在需要更换密钥时使用。节点地址不变，旧命令和旧隧道将立即失效。</p>
              <label className="check-item">
                <input type="checkbox" checked={replace} disabled={retry.busy || a.busy}
                  onChange={(e) => setReplace(e.target.checked)} /> 我确认作废此节点的旧 wg0 配置
              </label>
              <Notice error={retry.error} />
              <div className="acts">
                <button type="button" className="danger" disabled={!replace || retry.busy || a.busy}
                  onClick={() => retry.run(async () => {
                    a.clear();
                    const next = await center.reissue(node.nodeId);
                    setIssued(next.enrollCommand);
                    setReplace(false);
                    pushToast('新安装命令已生成，旧配置已作废', 'ok');
                  })}>作废旧配置并生成安装命令</button>
              </div>
            </details>
          )}
        </>
      ) : (
        <p className="hint">已有隧道的节点需先在节点卡片的 SSH 设置中配置可信主机和专用密钥。完成后重新打开此窗口，即可自动读取 Worker 证书并绑定。</p>
      )}
    </Sheet>
  );
}

function HostCleanup({n}: {n: MeshNode}) {
  return (
    <details>
      <summary>已安装过的宿主机：查看本机清理说明</summary>
      <p>仅在节点宿主机上以 root 执行。确认 wg0 专供这个节点使用，并确保还有其他登录方式，再停用隧道。</p>
      <pre className="code-box">{`sed -i '/ mesh-${n.nodeId}$/d' /root/.ssh/authorized_keys
if systemctl cat mesh-wg-ddns.timer >/dev/null 2>&1; then
  systemctl disable --now mesh-wg-ddns.timer
  systemctl stop mesh-wg-ddns.service
fi
systemctl disable --now wg-quick@wg0`}</pre>
    </details>
  );
}

function EditRemark({node, close, refresh}: NodeDialogProps) {
  const a = useAction();
  const [value, setValue] = useState(node.remark ?? '');
  const remark = value.trim();
  const count = [...remark].length;
  const canSave = !a.busy && count <= 256 && remark !== (node.remark ?? '');
  return <Sheet title="编辑节点备注" description={node.name} size="sm" busy={a.busy} close={close}>
    <form onSubmit={event => {
      event.preventDefault();
      if (!canSave) return;
      void a.run(async () => {
        await center.setNodeRemark(node.nodeId, remark);
        pushToast(remark ? '备注已保存' : '备注已清除', 'ok');
        close();
        await refresh();
      });
    }}>
      <label className="fld">
        <span className="lb">节点备注</span>
        <textarea autoFocus aria-label="节点备注" rows={4} disabled={a.busy} value={value}
          placeholder="例如：机房、用途或到期日期" onChange={e => { setValue(e.target.value); a.clear(); }} />
        <span className="hint">{count} / 256 · 留空保存可清除备注</span>
      </label>
      <Notice error={count > 256 ? '备注不能超过 256 个字符' : a.error} />
      <div className="acts" style={{justifyContent: 'flex-end', marginTop: 14}}>
        <button type="button" disabled={a.busy} onClick={close}>取消</button>
        <button type="submit" className="primary" disabled={!canSave}>{a.busy ? '保存中…' : '保存备注'}</button>
      </div>
    </form>
  </Sheet>;
}

function RenameNode({node, close, refresh}: NodeDialogProps) {
  const a = useAction();
  const [name, setName] = useState(node.name);
  const trimmed = name.trim();
  const tooLong = [...trimmed].length > 80;
  const canSubmit = trimmed !== '' && trimmed !== node.name && !tooLong && !a.busy;

  return (
    <Sheet title="修改节点名称" description={`${node.nodeId} · ${node.wireGuardIp}`} size="sm" busy={a.busy} close={close}>
      <form onSubmit={event => {
        event.preventDefault();
        if (!canSubmit) return;
        void a.run(async () => {
          await center.renameNode(node.nodeId, trimmed);
          pushToast('节点名称已更新', 'ok');
          close();
          await refresh();
        });
      }}>
        <label className="fld">
          <span className="lb">节点名称</span>
          <input autoFocus required disabled={a.busy} value={name} onFocus={e => e.target.select()}
            onChange={e => { setName(e.target.value); a.clear(); }} />
        </label>
        <Notice error={tooLong ? '节点名称不能超过 80 个字符' : a.error} />
        <div className="acts" style={{justifyContent: 'flex-end', marginTop: 14}}>
          <button type="button" disabled={a.busy} onClick={close}>取消</button>
          <button type="submit" className="primary" disabled={!canSubmit}>{a.busy ? '保存中…' : '保存名称'}</button>
        </div>
      </form>
    </Sheet>
  );
}

function RemoveNode({node, close, refresh}: NodeDialogProps) {
  const [n, setNode] = useState(node);
  const a = useAction();
  return (
    <Sheet title="删除节点" description={`${n.name} · ${n.nodeId} · ${n.wireGuardIp}`} busy={a.busy} close={close}>
      {n.isEnabled ? (
        <p>请先停用此节点，停止分配新请求。停用后还需单独确认删除。</p>
      ) : (
        <>
          <p>确定删除节点「{n.name}」？删除后将撤销节点身份，无法恢复此登记。</p>
          {n.managed && <p>中控将移除该节点的 WireGuard 对端和受管 SSH 密钥，并释放地址。宿主机上的 Worker 不会自动卸载。</p>}
          {n.managed && <HostCleanup n={n} />}
        </>
      )}
      <p className="hint">有绑定账号、未结束的请求或升级任务时，无法删除节点。</p>
      <Notice error={a.error} />
      <div className="acts" style={{marginTop: 16}}>
        <button type="button" disabled={a.busy} onClick={close}>取消</button>
        {n.isEnabled ? (
          <button key="disable" type="button" className="primary" disabled={a.busy} onClick={() => a.run(async () => {
            setNode(await center.enable(n.nodeId, false));
            pushToast('节点已停用', 'ok');
            await refresh();
          })}>先停用节点</button>
        ) : (
          <button key="delete" type="button" className="danger" disabled={a.busy} onClick={() => a.run(async () => {
            await center.remove(n.nodeId);
            pushToast('节点已删除', 'ok');
            close();
            await refresh();
          })}>确认删除</button>
        )}
      </div>
    </Sheet>
  );
}

function Manage({node: n, close, refresh, remove}: NodeDialogProps & {remove: () => void}) {
  const a = useAction();
  const [mode, set] = useState<'toggle' | 'retire'>();
  const [confirmId, setConfirmId] = useState('');
  const [password, pw] = useState('');
  const [force, setForce] = useState(false);
  const guarded = n.updateState === 'ahead' || n.updateState === 'current';
  const label = n.isEnabled ? '停用节点' : '启用节点';

  return (
    <Sheet title="节点管理" description={n.name} busy={a.busy} close={close}>
      <Fields
        rows={[
          ['节点标识', n.nodeId],
          ['WireGuard', n.wireGuardIp],
          ['公网 IP', n.machine?.egress?.ip || '未上报'],
          ['属地及运营商', [n.machine?.egress?.location, n.machine?.egress?.isp].filter(Boolean).join(' · ') || '—'],
          ['出口检测时间', n.machine?.egress ? formatTime(n.machine.egress.checkedAt) : '—'],
          ['状态', states[n.state]],
          ['当前 Worker', n.version || '尚未上报'],
          ['系统内核', n.machine?.kernel || '未上报'],
          ['通信协议', n.protocol && n.version ? `P${n.protocol}` : '未上报'],
          ['推荐 Worker', n.targetVersion || '暂无兼容版本'],
          ...(n.clockOffsetMs != null ? [['与中控观测偏差', n.clockOffsetMs + ' ms · 请检查校时及网络延迟'] as [string,string]] : []),
          ['Worker 指纹', n.certificateSha256 || '未确认'],
        ]}
      />
      <Notice error={a.error} />
      {mode === 'retire' && n.managed && <HostCleanup n={n} />}

      {!mode && n.version && n.targetVersion && n.ssh.enabled && n.ssh.keyAvailable && (
        <form
          className="fbar"
          onSubmit={(e) => {
            e.preventDefault();
            void a.run(async () => {
              const result = await center.upgrade(n.nodeId, password, force, n.targetRelease || '');
              pushToast((result.skipped ? '已跳过，当前版本 ' : '已安装 Worker ') + result.version, 'ok');
              close();
              await refresh();
            });
          }}
        >
          <input
            type="password"
            placeholder="中控密码或动态码"
            autoComplete="current-password"
            required
            value={password}
            onChange={(e) => pw(e.target.value)}
          />
          {guarded && <label className="check-item"><input type="checkbox" checked={force} onChange={e => setForce(e.target.checked)} />
            {n.updateState === 'ahead' ? '确认回退至推荐版' : '确认重新安装'}</label>}
          <button disabled={a.busy || (guarded && !force)}>{guarded ? '安装推荐版本' : '升级至推荐版本'}</button>
        </form>
      )}
      {mode === 'retire' ? (
        <form onSubmit={event => {
          event.preventDefault();
          if (confirmId !== n.nodeId || a.busy) return;
          const input = event.currentTarget.elements.namedItem('retirePassword') as HTMLInputElement;
          const secret=input.value; input.value='';
          void a.run(async () => {
            await center.retire(n.nodeId,confirmId,n.certificateSha256,secret);
            pushToast('已撤销节点信任并解除账号绑定','ok'); close(); await refresh();
          });
        }}>
          <p className="state warn">仅在节点丢失身份、无法恢复时使用。将解除该节点全部账号绑定并释放地址，保留账单。无法擦除离线磁盘；重建后需重新扫码。</p>
          <label className="fld">输入节点 ID 确认：{n.nodeId}<input required value={confirmId} onChange={event=>setConfirmId(event.target.value)} autoComplete="off" /></label>
          <label className="fld">中控密码或动态码<input type="password" name="retirePassword" required autoComplete="current-password" /></label>
          <div className="acts"><button type="button" disabled={a.busy} onClick={()=>set(undefined)}>返回</button><button className="danger" disabled={a.busy || confirmId!==n.nodeId}>确认废弃节点</button></div>
        </form>
      ) : mode ? (
        <>
          <p style={{fontSize: 13, color: 'var(--ink-2)'}}>
            {n.isEnabled ? '停用后不再分配新请求。' : '确认允许该节点重新接收请求？'}
          </p>
          <div className="acts" style={{justifyContent: 'flex-end'}}>
            <button type="button" disabled={a.busy} onClick={() => set(undefined)}>
              返回
            </button>
            <button
              type="button"
              className="primary"
              disabled={a.busy}
              onClick={() =>
                a.run(async () => {
                  await center.enable(n.nodeId, !n.isEnabled);
                  pushToast(`已${label}`, 'ok');
                  close();
                  await refresh();
                })
              }
            >
              确认{label}
            </button>
          </div>
        </>
      ) : (
        <div className="acts" style={{justifyContent: 'flex-end'}}>
          {n.state === 'online' && (
            <a className="btn" href={`#accounts?authorize=${encodeURIComponent(n.nodeId)}`}>
              扫码添加账号
            </a>
          )}
          {!n.isEnabled && n.certificateSha256 && <button type="button" className="danger" onClick={()=>{pw(''); set('retire')}}>废弃节点</button>}
          {!n.isEnabled && (
            <button type="button" className="danger" onClick={remove}>
              删除节点
            </button>
          )}
          <button type="button" className="primary" onClick={() => set('toggle')}>
            {label}
          </button>
        </div>
      )}
    </Sheet>
  );
}

function SSH({node, close, refresh}: NodeDialogProps) {
  const a = useAction();
  const [enabled, enable] = useState(node.ssh.enabled);

  return (
    <Sheet title="SSH 设置" description={`${node.name} · ${node.wireGuardIp}`} close={close} busy={a.busy}>
      <form
        method="post"
        onSubmit={(e) => {
          e.preventDefault();
          const form = e.currentTarget;
          const body = new FormData(form);
          const text = (key: string) => String(body.get(key) ?? '');
          (form.elements.namedItem('password') as HTMLInputElement).value = '';
          void a.run(async () => {
            await center.ssh(
              node.nodeId,
              {
                user: text('user').trim(),
                port: Number(text('port')),
                hostKeySha256: text('pin').trim(),
                enabled,
              },
              text('password'),
            );
            pushToast('SSH 设置已保存', 'ok');
            close();
            await refresh();
          });
        }}
      >
        <label className="switch" style={{marginBottom: 10}}>
          <span className="lb">允许通过中控打开此节点的终端</span>
          <input type="checkbox" checked={enabled} onChange={(e) => enable(e.target.checked)} />
        </label>

        <div className="grid2">
          <label className="fld">
            <span className="lb">SSH 用户名</span>
            <input name="user" required autoComplete="off" defaultValue={node.ssh.user || 'root'} />
          </label>
          <label className="fld">
            <span className="lb">端口</span>
            <input
              name="port"
              type="number"
              min={1}
              max={65535}
              required
              defaultValue={node.ssh.port || 22}
            />
          </label>
        </div>

        <label className="fld">
          <span className="lb">SSH 主机指纹</span>
          <input
            name="pin"
            required={enabled}
            pattern="SHA256:[A-Za-z0-9+/]{43}"
            defaultValue={node.ssh.hostKeySha256}
            autoComplete="off"
            spellCheck={false}
            placeholder="SHA256:…"
            title="填写 OpenSSH 输出的 SHA256 指纹"
          />
          <span className="hint">请在节点上核对 OpenSSH 主机指纹，注意与 Worker 证书指纹区分。</span>
        </label>

        <div className="code-box" style={{marginBottom: 14}}>
          <div style={{fontWeight: 600, marginBottom: 4}}>
            {node.ssh.keyAvailable ? '中控已挂载私钥' : '中控未挂载私钥或无法读取'}
          </div>
          <div className="hint" style={{marginTop: 0, marginBottom: 4}}>
            将私钥只读挂载到以下路径即可使用终端：
          </div>
          <code>/run/mesh-ssh/{node.nodeId}</code>
        </div>

        <label className="fld">
          <span className="lb">中控密码或动态码</span>
          <input
            name="password"
            type="password"
            required
            autoComplete="current-password"
            placeholder="验证管理员身份"
          />
        </label>

        <Notice error={a.error} />
        <div className="acts" style={{justifyContent: 'flex-end', marginTop: 14}}>
          <button type="button" disabled={a.busy} onClick={close}>
            取消
          </button>
          <button type="submit" className="primary" disabled={a.busy}>
            {a.busy ? '正在保存…' : '保存设置'}
          </button>
        </div>
      </form>
    </Sheet>
  );
}
