import {lazy, Suspense, useState} from 'react';
import {center, type MeshNode} from '@/api/center';
import {duration, formatTime, hashParam} from '@/utils';
import {CopyText, Fields, Notice, pushToast, Sheet, useAction, useResource} from '@/components/shared';

const Shell = lazy(() => import('@/components/Terminal'));

const updates = {
  current: ['ok', '已是推荐版'], available: ['warn', '可更新'], ahead: ['health node', '高于推荐版 · 兼容'],
  incompatible: ['health bad', '需检查版本或协议'], unknown: ['mute', '等待上报'],
} as const;

const states = {
  clock_skew: '时间异常',
  online: '在线',
  version_low: '版本过低', protocol_incompatible: '协议不兼容', version_invalid: '版本无效',
  pending: '待接入',
  offline: '离线',
  disabled: '已停用',
} as const;

type DialogState = {type: 'add'} | {type: 'install' | 'ssh' | 'manage' | 'remove' | 'terminal'; node: MeshNode};

interface NodeDialogProps {
  node: MeshNode;
  close: () => void;
  refresh: () => Promise<void>;
}

function nodeRowClass(state: MeshNode['state']) {
  if (state === 'online') return '';
  if (state === 'pending') return 'cool';
  if (state === 'offline') return 'off';
  return 'mute';
}

function nodeTagClass(state: MeshNode['state']) {
  if (state === 'online') return 'tag ok';
  if (state === 'pending') return 'tag warn';
  if (state === 'offline' || ['version_low','protocol_incompatible','version_invalid'].includes(state) || state === 'clock_skew') return 'tag health node';
  return 'tag mute';
}

export default function Nodes() {
  const s = useResource(center.nodes);
  const nodes = s.data ?? [];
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
      [n.name, n.nodeId, n.wireGuardIp].some((x) => x.toLowerCase().includes(q.trim().toLowerCase())),
  );
  const props = d && d.type !== 'add' ? {node: d.node, close, refresh: s.refresh} : null;

  return (
    <div>
      <Notice {...s} loading={!s.data && s.loading} />

      {s.data && (
        <>
          <div className="stats s5">
            <div className="stat">
              <div className="v">{nodes.length}</div>
              <div className="k">节点总数</div>
            </div>
            <div className="stat good">
              <div className="v">{nodes.filter((n) => n.state === 'online').length}</div>
              <div className="k">在线</div>
            </div>
            <div className="stat warn">
              <div className="v">{nodes.filter((n) => n.state === 'pending').length}</div>
              <div className="k">待接入</div>
            </div>
            <div className="stat bad">
              <div className="v">{nodes.filter((n) => n.state === 'offline').length}</div>
              <div className="k">离线</div>
            </div>
            <div className="stat">
              <div className="v">{nodes.filter((n) => n.state === 'disabled').length}</div>
              <div className="k">已停用</div>
            </div>
          </div>

          <div className="box">
            <header>
              <h3>
                节点列表
                <span className="hint">WireGuard 边缘 Worker 接入、配对与 SSH 终端</span>
              </h3>
              <span className="grow" />
              <span className="note">共 {filtered.length} 台</span>
              <button type="button" className="xs primary" onClick={add}>
                添加节点
              </button>
            </header>

            <div className="fbar">
              <input
                type="search"
                aria-label="搜索节点"
                value={q}
                onChange={(e) => type(e.target.value)}
                placeholder="搜索名称 / 标识 / WireGuard IP"
              />
              <span className="chips">
                {Object.entries({'': '全部', ...states}).map(([id, name]) => (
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

            {filtered.length ? (
              <div className="tbl-wrap">
                <table className="acc">
                  <thead>
                    <tr>
                      <th className="mark" aria-hidden="true" />
                      <th>节点</th>
                      <th>Worker 状态</th>
                      <th>版本 / 架构</th>
                      <th>最近上报</th>
                      <th>SSH</th>
                      <th className="c-acts">操作</th>
                    </tr>
                  </thead>
                  <tbody>
                    {filtered.map((n) => {
                      const ssh = !n.ssh.enabled
                        ? '未启用'
                        : !n.ssh.keyAvailable
                          ? '缺少密钥'
                          : !n.ssh.hostKeySha256
                            ? '缺少指纹'
                            : '已配置';
                      return (
                        <tr key={n.nodeId} className={nodeRowClass(n.state)}>
                          <td className="mark">
                            <i />
                          </td>
                          <td className="who">
                            <a
                              href={`#accounts?node=${encodeURIComponent(n.nodeId)}`}
                              style={{textDecoration: 'none', display: 'block'}}
                            >
                              <div className="nm">{n.name}</div>
                              <div className="id">
                                {n.nodeId} · {n.wireGuardIp}
                              </div>
                            </a>
                          </td>
                          <td data-l="状态">
                            <span className={nodeTagClass(n.state)}>{states[n.state]}</span>
                          </td>
                          <td className="num" data-l="版本">
                            {[n.version, n.arch, n.state === 'protocol_incompatible' && n.protocol && `P${n.protocol}`].filter(Boolean).join(' / ') || '—'}
                            {n.updateState && <div><span className={'tag ' + updates[n.updateState][0]}>
                              {updates[n.updateState][1]}{n.updateState === 'available' && ` → ${n.targetVersion}`}
                            </span></div>}
                          </td>
                          <td data-l="上报">
                            <div className="num" style={{fontSize: 12.5}}>
                              {n.lastSeenAt ? formatTime(n.lastSeenAt) : '尚未上报'}
                            </div>
                            {n.uptimeSeconds > 0 && (
                              <div className="hint" style={{marginTop: 2}}>
                                运行 {duration(n.uptimeSeconds)}
                              </div>
                            )}
                          </td>
                          <td data-l="SSH">
                            <button
                              type="button"
                              className="xs ghost"
                              onClick={() => show({type: 'ssh', node: n})}
                            >
                              {ssh}
                            </button>
                          </td>
                          <td className="c-acts">
                            <div className="acts">
                              <button
                                type="button"
                                className="xs"
                                onClick={() => show({type: 'install', node: n})}
                              >
                                安装
                              </button>
                              <button
                                type="button"
                                className="xs"
                                disabled={ssh !== '已配置'}
                                onClick={() => show({type: 'terminal', node: n})}
                              >
                                终端
                              </button>
                              <button
                                type="button"
                                className="xs"
                                aria-label={`管理 ${n.name}`}
                                onClick={() => show({type: 'manage', node: n})}
                              >
                                管理
                              </button>
                              <button
                                type="button"
                                className="xs danger"
                                aria-label={`删除节点 ${n.name}`}
                                onClick={() => show({type: 'remove', node: n})}
                              >
                                删除
                              </button>
                            </div>
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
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
                <button type="button" className="primary" onClick={add}>
                  添加节点
                </button>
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
          <span className="lb">接入方式</span>
          <select value={auto ? 'auto' : 'manual'} onChange={(e) => toggle(e.target.value === 'auto')}>
            <option value="manual">已有 WireGuard · 手工登记</option>
            <option value="auto">新宿主机 · 自动分配 WireGuard 与 SSH</option>
          </select>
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
        <Notice error={a.error} />
        <div className="acts" style={{justifyContent: 'flex-end', marginTop: 14}}>
          <button type="button" disabled={a.busy} onClick={close}>
            取消
          </button>
          <button type="submit" className="primary" disabled={a.busy}>
            {auto ? '生成安装命令' : '登记并查看安装方式'}
          </button>
        </div>
      </form>
    </Sheet>
  );
}

function Install({node, close, refresh}: NodeDialogProps) {
  const pending = node.managed && !node.certificateSha256;
  const [enrollment, setEnrollment] = useState(node);
  const [replace, setReplace] = useState(false);
  const retry = useAction();
  const s = useResource(async () => pending ? undefined : center.install(node.nodeId), 0);
  const a = useAction();
  const [pin, set] = useState('');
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
      title={pending && !enrollment.enrollCommand ? '绑定已安装的 Worker' : '安装 Worker'}
      description={`${node.name} · ${node.wireGuardIp}`}
      busy={a.busy || retry.busy}
      close={close}
    >
      {!pending && <Notice {...s} />}
      {pending && enrollment.enrollCommand && (
        <>
          <h3>一条命令安装</h3>
          <p>在新宿主机的交互终端粘贴运行。自动配置 wg0 和 SSH，下载并校验安装脚本，选 1 安装二进制，选 2 使用 Docker。</p>
          <CopyText className="primary" label="复制安装命令" text={enrollment.enrollCommand} />
          <p className="hint">命令含节点私钥，仅本次显示。请使用不记录历史的终端，勿转发或粘贴到日志。</p>
          <details>
            <summary>查看命令与脚本来源</summary>
            <p className="hint" style={{overflowWrap: 'anywhere'}}>{enrollment.installerUrl}</p>
            <pre className="code-box accent" tabIndex={0}>{enrollment.enrollCommand}</pre>
            <details><summary>检查解包后的脚本（含私钥）</summary>
              <pre className="code-box" tabIndex={0}>{enrollment.bootstrap}</pre>
            </details>
          </details>
        </>
      )}
      {d && !pending && (
        <>
          <div className="hint" style={{marginTop: 0}}>
            {d.detail}
          </div>
          {d.releaseReady && d.command ? (
            <>
              <pre className="code-box accent" tabIndex={0}>
                {d.command}
              </pre>
              <div className="acts" style={{justifyContent: 'flex-start'}}>
                <CopyText text={d.command} label="复制安装命令" />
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
      ) : node.managed ? (
        <>
          <p>{enrollment.enrollCommand ? '安装完成后，点击下方按钮绑定。' : '已运行过安装命令？直接绑定即可。重新登录不会让原 wg0 配置失效。'}</p>
          <p className="hint">中控通过现有 WireGuard 隧道验证宿主机 SSH 身份并读取 Worker 证书指纹，无需手动输入。</p>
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
          {!enrollment.enrollCommand && node.isEnabled !== false && (
            <details onToggle={(e) => { if (!e.currentTarget.open) setReplace(false); }}>
              <summary>还没安装且丢失命令？重新生成 wg0 配置</summary>
              <p>中控不保存节点私钥。重新生成会保留地址，但旧安装命令和旧 wg0 配置立即失效。已安装的节点请使用上方绑定。</p>
              <label>
                <input type="checkbox" checked={replace} disabled={retry.busy || a.busy}
                  onChange={(e) => setReplace(e.target.checked)} /> 我确认作废此节点的旧 wg0 配置
              </label>
              <Notice error={retry.error} />
              <div className="acts">
                <button type="button" className="danger" disabled={!replace || retry.busy || a.busy}
                  onClick={() => retry.run(async () => {
                    a.clear();
                    setEnrollment(await center.reissue(node.nodeId));
                  })}>作废旧配置并生成安装命令</button>
              </div>
            </details>
          )}
        </>
      ) : (
        <form
          onSubmit={(e) => {
            e.preventDefault();
            void a.run(async () => {
              await center.confirm(node.nodeId, pin.trim());
              pushToast('Worker 证书指纹已确认', 'ok');
              close();
              await refresh();
            });
          }}
        >
          <label className="fld">
            <span className="lb">Worker 证书指纹</span>
            <input
              required
              pattern="[0-9a-fA-F]{64}"
              autoComplete="off"
              maxLength={64}
              placeholder="请核对并粘贴节点显示的 64 位 SHA-256 指纹"
              value={pin}
              onChange={(e) => set(e.target.value)}
            />
          </label>
          <Notice error={a.error} />
          <div className="acts" style={{justifyContent: 'flex-end'}}>
            <button type="button" disabled={a.busy || retry.busy} onClick={close}>
              稍后确认
            </button>
            <button type="submit" className="primary" disabled={a.busy || !pin}>
              确认指纹
            </button>
          </div>
        </form>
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
          ['状态', states[n.state]],
          ['当前 Worker', n.version || '尚未上报'],
          ['推荐 Worker', n.targetVersion || '未激活兼容版本'],
          ...(n.clockOffsetMs != null ? [['与中控观测偏差', n.clockOffsetMs + ' ms · 请检查校时及网络延迟'] as [string,string]] : []),
          ['Worker 指纹', n.certificateSha256 || '未确认'],
        ]}
      />
      <Notice error={a.error} />
      {mode === 'retire' && n.managed && <HostCleanup n={n} />}
      {!mode && n.ssh.enabled && n.ssh.keyAvailable && (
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
            placeholder="中控密码"
            autoComplete="current-password"
            required
            value={password}
            onChange={(e) => pw(e.target.value)}
          />
          {guarded && <label><input type="checkbox" checked={force} onChange={e => setForce(e.target.checked)} />
            {n.updateState === 'ahead' ? '确认回退至推荐版' : '确认重新安装'}</label>}
          <button disabled={a.busy || (guarded && !force)}>{guarded ? '安装推荐版本' : '升级至激活版本'}</button>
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
          <label className="fld">中控密码<input type="password" name="retirePassword" required autoComplete="current-password" /></label>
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
          <span className="lb">中控管理员密码</span>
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
