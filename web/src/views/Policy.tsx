import {Choice} from '@/components/Choice';
import {useEffect, useState} from 'react';
import {RefreshCw} from 'lucide-react';
import {RequestPanel} from './RequestPanel';
import {AssetPanel} from './AssetPanel';
import {Group} from './SettingsGroup';
import {Mapping} from './Mapping';
import {ApiError, center, type UpdateState} from '@/api/center';
import type {Advanced, Policy as Settings} from '@/api/contracts';
import {Notice, pushToast, useAction, useResource} from '@/components/shared';
import './policy.css';

import {Security} from './Security';
const tabs = ['上游配置', '模型映射', '前端资源', '系统更新', '登录安全'];
type Key = keyof Omit<Advanced, 'prices' | 'aliases'> | keyof Omit<Settings, 'advanced' | 'version'>;
type Field = [Key, string, string, number?, number?, number?];
const maxBodyMiB = 2 ** 43 - 1; // Largest whole MiB convertible to signed 64-bit bytes.
const sections: [string, string, Field[]][] = [
  ['设备账号上限', '按归属节点计数，包含停用和失效账号。重新授权原账号不占用新名额。', [
    ['accountLimit','每台设备最大账号数','0 表示不限制。调整上限不会移除已有账号。',0,1000],
    ['limitAction','超限处理','阻止新增时，等待扫码的任务也会预留名额。'],
  ]],
  [
    '限流与冷却',
    '上游指定的等待时间更长时，以它为准。',
    [
      ['softSeconds', '软限流冷却', '聊天限流只暂停对应模型。优先使用上游重置时间或 Retry-After，未指定时使用此值。', 1, 604800],
      ['backoffSeconds', '退避上限', '账号级连续限流的退避上限。聊天模型限流不逐次翻倍。', 1, 604800],
      ['emptySeconds', '积分耗尽冷却', '留空等到次日北京时间 04:00，或指定时长。', 1, 604800],
    ],
  ],
  [
    '功能开关',
    '仅对新的推理请求生效。节点执行参数需更新 Worker 后生效。',
    [
      [
        'reasoningFallback',
        '思考内容兜底为正文',
        '正常结束且无正文、无工具调用时，使用已返回的推理内容。支持双栏显示的客户端可能显示两遍。',
      ],
    ],
  ],
  [
    '会话粘性',
    '同一密钥、模型与 X-Session-ID 优先复用原账号。',
    [
      ['stickySeconds', '会话保持时间', '单位为秒，设为 0 关闭。', 0, 86400],
      ['cleanupSeconds', '过期记录清理周期', '仅影响清理频率，过期的会话立即失效。', 60, 86400],
    ],
  ],
  [
    '并发与熔断',
    '节点容量和账号健康状态始终优先。',
    [
      [
        'concurrency',
        '单账号最大并发',
        '0 表示不限，可设为 1–64。新版节点不限制并发总数，旧版按节点实际容量调度。',
        0,
        64,
      ],
      ['creditFloor', '保底积分', '优先选余额达标的账号，全部低于保底时仍可用。', 0, 1000000],
      ['failures', '连续失败熔断阈值', '仅统计网络、上游故障和响应中断。授权异常单独处理。', 1, 100],
      ['breakSeconds', '熔断基础冷却', '达到阈值后暂停该账号，成功调用后重置。', 1, 604800],
      ['breakMaxSeconds', '熔断冷却上限', '反复熔断时指数退避的上限。', 1, 604800],
      ['idleWeight', '闲置调度 / 小时', '每闲置一小时增加的排序权重，不改变真实积分。', 0, 10, 0.1],
      ['idleMax', '闲置调度上限', '限制闲置调度增加的总权重。', 0, 100, 0.5],
      ['expiryHours', '临期积分窗口', '单位为小时。优先使用窗口内到期的积分，0 关闭。', 0, 8760],
      [
        'exploreSeconds',
        '成本档位探索周期',
        '按同模型已确认的积分与 Token 估算成本，用正常请求复核低成本候选。0 关闭。',
        0,
        604800,
      ],
    ],
  ],
  [
    '请求上限',
    '默认不限制推理请求大小。超过 4 MiB 的请求需要新版 Worker。',
    [
      ['bodyMiB', '请求体上限（MiB）', '填 0 关闭限制，或填正整数。上限包含中控追加的提示词。', 0, maxBodyMiB],
      [
        'firstSeconds',
        '首帧等待超时（秒）',
        '从 Worker 发起请求到上游返回首个数据事件，30 秒至 10 分钟。',
        30,
        600,
      ],
    ],
  ],
  [
    '出站客户端',
    '仅作用于节点发往国内版上游的推理请求。请勿填写密钥。',
    [
      ['userAgent', 'User-Agent', '留空使用 Mesh 默认标识。'],
      ['clientName', '客户端名称', '用于产品和 IDE 名称。'],
      ['clientVersion', '客户端版本', '用于 IDE 版本。'],
      ['cliVersion', 'CLI 版本', '用于 CLI 版本标识。'],
      ['forwardIp', '透传客户端 IP', '仅发送直连中控的地址，忽略外部转发头。'],
      ['gzip', 'gzip 请求压缩', '仅压缩超过 64 KiB 的请求正文。'],
      ['http2', 'HTTP/2', '与上游协商 HTTP/2，不支持时使用 HTTP/1.1。'],
    ],
  ],
  [
    '调度策略与有效期',
    '中控负责选号，Worker 执行指定账号。',
    [
      ['strategy', '账号选择顺序', '只在健康、已授权的候选中选择。'],
      ['snapshotTtlSeconds', '节点快照有效期', '快照过期后暂停调度。', 15, 3600],
      ['quotaTtlSeconds', '积分有效期', '从实际查询余额算起，不随节点心跳延长。', 15, 86400],
    ],
  ],
];
function duration(n: number) {
  return n && n % 3600 === 0 ? `${n / 3600}h` : n && n % 60 === 0 ? `${n / 60}m` : `${n}s`;
}
function isDuration(k: Key) {
  return k.endsWith('Seconds') && k !== 'stickySeconds' && k !== 'firstSeconds';
}
function display(k: Key, v: number | string | boolean) {
  if (k === 'emptySeconds' && v === 0) return '';
  return isDuration(k) ? duration(Number(v)) : String(v);
}
function value(k: Key, text: string) {
  if (k === 'emptySeconds' && !text) return 0;
  const match = text.trim().match(/^(\d+)([hms]?)$/i);
  if (!match) return NaN;
  return Number(match[1]) * (match[2]?.toLowerCase() === 'h' ? 3600 : match[2]?.toLowerCase() === 'm' ? 60 : 1);
}
function Fields({
  title,
  note,
  fields,
  settings,
  locked,
  commit,
  generation,
}: {
  title: string;
  note: string;
  fields: Field[];
  generation: number;
  settings: Settings;
  locked: boolean;
  commit: (s: Settings, done: () => void) => void;
}) {
  const [changes, set] = useState<Partial<Record<Key, string>>>({});
  useEffect(() => set({}), [generation]);
  const [last, remember] = useState(1800);
  const base = {...settings, ...settings.advanced};
  const edits = fields.filter(([k]) => changes[k] != null && changes[k] !== display(k, base[k]!));
  const clear = () => set({});
  const update = (k: Key, v: string) => set((prev) => ({...prev, [k]: v}));
  function save() {
    const next = {...settings, advanced: settings.advanced && {...settings.advanced}};
    for (const [k, name, , min, max] of edits) {
      const text = changes[k]!;
      const v =
        typeof base[k] === 'boolean'
          ? text === 'true'
          : typeof base[k] === 'number'
            ? isDuration(k)
              ? value(k, text)
              : Number(text)
            : text;
      if (
        typeof v === 'number' &&
        !(k === 'emptySeconds' && !text) &&
        (!text || !Number.isFinite(v) || v < min! || v > max!)
      ) {
        pushToast(`${name}：请输入 ${min}–${max}${isDuration(k) ? ' 秒，可用 s、m、h' : ''}`, 'err');
        return;
      }
      Object.assign(k in settings ? next : next.advanced!, {[k]: v});
    }
    commit(next, clear);
  }
  const sticky = Number(changes.stickySeconds ?? settings.stickySeconds);
  return (
    <Group
      title={title}
      note={note}
      dirty={!!edits.length}
      disabled={locked}
      onSave={save}
      onReset={clear}
      label={title === '会话粘性' ? '保存策略' : undefined}
    >
      {title === '会话粘性' && (
        <label className="cfg-row switch">
          <span>会话粘性路由</span>
          <input
            type="checkbox"
            checked={sticky > 0}
            onChange={(e) => {
              if (sticky > 0) remember(sticky);
              update('stickySeconds', String(e.target.checked ? last : 0));
            }}
          />
        </label>
      )}
      {fields.map(([k, name, hint, min, max, step]) => {
        const v = base[k];
        if (v == null) return null;
        const text = changes[k] ?? display(k, v);
        return (
          <label className={`cfg-row ${typeof v === 'boolean' ? 'switch' : ''}`} key={k}>
            <span>
              {name}
              <small>{hint}</small>
            </span>
            {k === 'limitAction' ? (
              <Choice aria-label={name} value={text} disabled={locked} onValueChange={v=>update(k,v)}>
                <option value="warn">仅警告，允许继续</option><option value="block">阻止新增</option>
              </Choice>
            ) : k === 'strategy' ? (
              <Choice aria-label={name} value={text} disabled={locked} onValueChange={(v) => update(k, v)}>
                <option value="earliest_expiry">临期优先</option>
                <option value="least_busy">低负载优先</option>
              </Choice>
            ) : typeof v === 'boolean' ? (
              <input
                type="checkbox"
                aria-label={name}
                checked={text === 'true'}
                onChange={(e) => update(k, String(e.target.checked))}
              />
            ) : typeof v === 'number' && !isDuration(k) ? (
              <input
                type="number"
                required
                aria-label={name}
                value={text}
                min={min}
                max={max}
                step={step ?? 1}
                onChange={(e) => update(k, e.target.value)}
              />
            ) : (
              <input
                aria-label={name}
                type="text"
                className={isDuration(k) ? 'duration' : ''}
                maxLength={128}
                placeholder={k === 'emptySeconds' ? '次日 04:00' : isDuration(k) ? '如 30m' : '选填'}
                value={text}
                onChange={(e) => update(k, e.target.value)}
              />
            )}
          </label>
        );
      })}
    </Group>
  );
}
function Catalog() {
  const [group, set] = useState(() => {
    try {
      return localStorage.getItem('mesh.groupExpiry') === '1';
    } catch {
      return false;
    }
  });
  const [info, show] = useState('每次最多查询一个健康账号，结果取决于该账号的授权。');
  const a = useAction();
  return (
    <section className="cfg-group">
      <div className="cfg-row">
        <span>
          模型列表<small>{info}</small>
        </span>
        <button
          disabled={a.busy}
          onClick={() =>
            a.run(async () => {
              const result = await center.refreshModels();
              show(
                (result.source === 'demo'
                  ? '本地演示'
                  : result.stopped
                    ? '上游限制，已停止查询'
                    : result.cached
                      ? '已复用最近目录'
                      : result.source === 'upstream'
                        ? '拉取成功'
                        : '未更新，沿用已有目录') + ` · ${result.models.length} 个模型`,
              );
              window.dispatchEvent(new Event('mesh:updated'));
            })
          }
        >
          <RefreshCw size={14} />
          {a.busy ? '拉取中…' : '重新拉取'}
        </button>
      </div>
      <Notice error={a.error} />
      <label className="cfg-row switch">
        <span>
          积分到期按日分组<small>账号详情按北京时间汇总，同日批次可展开。仅保存在当前浏览器。</small>
        </span>
        <input
          type="checkbox"
          checked={group}
          onChange={(e) => {
            try {
              localStorage.setItem('mesh.groupExpiry', e.target.checked ? '1' : '0');
              set(e.target.checked);
            } catch {
              pushToast('浏览器未允许保存偏好', 'err');
            }
          }}
        />
      </label>
    </section>
  );
}
function useReleases() {
  return useResource(center.releases);
}
export default function Policy() {
  const releases = useReleases();
  const [tab, select] = useState(location.hash.split('?')[1]==='tab=models'?1:0);
  const [current, set] = useState<Settings>();
  const [conflict, block] = useState(false);
  const [generation, reload] = useState(0);
  const a = useAction();
  const load = useResource(async () => {
    const s = await center.policy();
    set(s);
    if (conflict) reload((n) => n + 1);
    block(false);
    a.clear();
    return s;
  }, 0);
  const locked = load.loading || conflict || a.busy;
  function commit(next: Settings, done: (s: Settings) => void) {
    void a.run(async () => {
      try {
        const saved = await center.updatePolicy(next);
        set(saved);
        done(saved);
        pushToast('配置已保存', 'ok');
      } catch (e) {
        if (e instanceof ApiError && e.status === 409) block(true);
        else {
          pushToast(e instanceof Error ? e.message : '保存失败', 'err');
          throw e;
        }
      }
    });
  }
  return (
    <div className="settings-page">
      <div className="cfg-nav">
        {tabs.map((t, i) => (
          <button key={t} aria-pressed={tab === i} onClick={() => select(i)}>
            {t}
          </button>
        ))}
        {tab === 0 && <small>策略版本 {current?.version}</small>}
      </div>
      <Notice {...load} loading={load.loading && !current} />
      <Notice error={a.error} />
      {conflict && (
        <div role="alert" className="state err cfg-conflict">
          策略已被其他会话修改，重新读取会丢弃本地策略草稿。
          <button
            onClick={async () => {
              await load.refresh();
            }}
            disabled={load.loading}
          >
            读取最新策略
          </button>
        </div>
      )}
      <div hidden={tab !== 0} className="cfg-stack">
        <Catalog />
        <RequestPanel />
        {current &&
          sections
            .filter(([, , fields]) =>
              fields.some(([key]) => key in current || (current.advanced && key in current.advanced)),
            )
            .map(([title, note, fields]) => (
              <Fields
                key={title}
                title={title}
                note={note}
                fields={fields}
                settings={current}
                locked={locked}
                commit={commit}
                generation={generation}
              />
            ))}
      </div>
      <div hidden={tab !== 1}>
        {current?.advanced && <Mapping key={generation} settings={current} locked={locked} commit={commit} />}
      </div>
      <div hidden={tab !== 2}>
        {releases.data?.assets && <AssetPanel config={releases.data.assets} refresh={releases.refresh} />}
      </div>
      {tab===4 && <Security/>}
      <div hidden={tab !== 3}>
        <Releases s={releases} />
      </div>
    </div>
  );
}

const updateLabels = {
  current: ['ok', '已是最新'], available: ['accent', '有可用更新'],
  ahead: ['mute', '高于发布版'], incompatible: ['warn', '不兼容'], unknown: ['mute', '无法比较'],
} as const;

function Releases({s}: {s: ReturnType<typeof useReleases>}) {
  const a = useAction();
  const data = s.data;
  const latest = data?.activeRelease;
  const workers = data?.workerVersions ?? [];
  const rows: {name: string; current?: string; target?: string; state?: UpdateState | ''; detail?: string}[] = [
    {name: '中控', current: data?.centerVersion, target: latest?.centerVersion ?? latest?.version, state: data?.centerUpdateState},
    ...(workers.length ? workers.map((w) => ({
      name: 'Worker', current: w.version || '未上报', target: latest?.version, state: w.state,
      detail: `${w.count} 台 · 协议 ${w.protocol}`,
    })) : [{name: 'Worker', current: '暂无已绑定节点', target: latest?.version, state: undefined}]),
  ];
  return (
    <div className="box">
      <header>
        <h3>系统版本</h3>
        <span className="grow" />
        <button disabled={a.busy || !data?.settings.manifestUrl} onClick={() => a.run(async () => {
          await center.sync();
          await s.refresh();
          pushToast('已同步最新版本清单', 'ok');
        })}>
          <RefreshCw size={14} aria-hidden="true" /> {a.busy ? '正在检查…' : '检查更新'}
        </button>
      </header>
      <Notice error={a.error || s.error} loading={s.loading && !data} />
      {data && <>
        <div className="tbl-wrap">
          <table className="acc release-versions" aria-label="系统版本">
            <thead><tr><th>组件</th><th>当前版本</th><th>最新版本</th><th>状态</th></tr></thead>
            <tbody>{rows.map((row) => {
              const detail = row.detail;
              const [tone, label] = !latest ? ['mute', '待检查'] : row.state
                ? updateLabels[row.state] : ['mute', '—'];
              return (
                <tr key={`${row.name}-${row.current}-${detail}`}>
                  <td className="who"><strong>{row.name}</strong>{detail && <small className="hint">{detail}</small>}</td>
                  <td data-l="当前版本">{row.current}</td>
                  <td data-l="最新版本">{row.target || '—'}</td>
                  <td data-l="状态"><span className={`tag ${tone}`}>{label}</span></td>
                </tr>
              );
            })}</tbody>
          </table>
        </div>
        <div className="fbar hint">
          <span>最低支持 Worker {data.minimumWorkerVersion || '—'} · 通信协议 {data.supportedProtocols?.join('、') || '—'}</span>
          <span>{data.settings.manifestUrl ? '检查更新只同步版本清单。Worker 版本取自节点最近一次上报。' : '请先配置中控发布仓 MESH_RELEASE_REPO。'}</span>
        </div>
      </>}
    </div>
  );
}
