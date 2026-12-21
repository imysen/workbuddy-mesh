import {useState} from 'react';
import {RequestPanel} from './RequestPanel';
import {AssetPanel} from './AssetPanel';
import {ApiError, center} from '@/api/center';
import type {Policy as Settings} from '@/api/contracts';
import {Notice, pushToast, useAction, useResource} from '@/components/shared';

const fields = [
  ['stickySeconds', '会话保持时间', '同一密钥、模型和 X-Session-ID 优先复用原账号，设为 0 关闭。', 0, 86400],
  ['snapshotTtlSeconds', '节点快照有效期', '未收到新快照超过此时长时暂停调度。', 15, 3600],
  ['quotaTtlSeconds', '积分有效期', '从实际查询余额算起，不随节点心跳延长。', 15, 86400],
] as const;

function useReleases() {
  return useResource(center.releases);
}

export default function Policy() {
  const releases = useReleases();
  const [current, save] = useState<Settings>();
  const [draft, set] = useState<Settings>();
  const [lastSticky, rememberSticky] = useState(900);
  const [conflict, block] = useState(false);
  const [saved, mark] = useState(false);
  const a = useAction();

  const load = useResource(async () => {
    const data = await center.policy();
    save(data);
    set(data);
    block(false);
    mark(false);
    a.clear();
    return data;
  }, 0);

  const dirty =
    !!draft &&
    !!current &&
    (draft.strategy !== current.strategy || fields.some(([key]) => current[key] !== draft[key]));

  return (
    <div>
      <Notice {...load} loading={load.loading && !draft} />

      {draft && current && (
        <form
          onSubmit={(e) => {
            e.preventDefault();
            if (!dirty || conflict || load.loading) return;
            void a.run(async () => {
              try {
                const updated = await center.updatePolicy(draft);
                save(updated);
                set(updated);
                mark(true);
                pushToast('调度策略已保存', 'ok');
              } catch (err) {
                if (err instanceof ApiError && err.status === 409) block(true);
                else throw err;
              }
            });
          }}
        >
          <div className="box">
            <header>
              <h3>
                调度策略与有效期
                <span className="hint">由中控唯一选号，Worker 严格执行指派账号</span>
              </h3>
              <span className="grow" />
              <span className="note">版本 {current.version}</span>
            </header>

            <div className="pad">
              <fieldset disabled={a.busy || load.loading} style={{border: 'none'}}>
                <div className="grid2">
                  <label className="fld">
                    <span className="lb">账号选择顺序</span>
                    <select
                      aria-label="调度顺序"
                      value={draft.strategy}
                      onChange={(e) => set({...draft, strategy: e.target.value as Settings['strategy']})}
                    >
                      <option value="earliest_expiry">临期优先（默认）</option>
                      <option value="least_busy">空闲优先</option>
                    </select>
                    <span className="hint">
                      {draft.strategy === 'earliest_expiry'
                        ? '优先使用较早到期的积分批次，同一到期时间优先临期余额较多的账号。'
                        : '优先选择当前在途负载较低的可用账号。'}
                    </span>
                  </label>

                  {fields.map(([key, title, hint, min, max]) => (
                    <label className="fld" key={key}>
                      <span className="lb">{title}（秒）</span>
                      <input
                        type="number"
                        required
                        min={min}
                        max={max}
                        aria-label={title}
                        value={Number.isNaN(draft[key]) ? '' : draft[key]}
                        onChange={(e) => set({...draft, [key]: e.target.valueAsNumber})}
                      />
                      <span className="hint">
                        {hint}范围 {min}–{max} 秒。
                      </span>
                    </label>
                  ))}
                </div>
                <label className="switch">
                  <span className="lb">会话粘性路由</span>
                  <input type="checkbox" checked={draft.stickySeconds > 0} onChange={(e) => {
                    if (draft.stickySeconds > 0) rememberSticky(draft.stickySeconds);
                    set({...draft, stickySeconds: e.target.checked ? lastSticky : 0});
                  }} />
                </label>
              </fieldset>

              {conflict ? (
                <div role="alert" className="state err" style={{marginTop: 14}}>
                  <span style={{flex: 1}}>策略已被其他会话修改，请核对后再提交。</span>
                  <button
                    type="button"
                    className="xs"
                    disabled={load.loading}
                    onClick={() => load.refresh()}
                  >
                    读取最新策略
                  </button>
                </div>
              ) : (
                <Notice error={a.error} />
              )}
            </div>

            <div className="savebar">
              {saved && !dirty && (
                <span role="status" className="ok-note">
                  策略已保存
                </span>
              )}
              <span className="grow" />
              <button
                type="button"
                disabled={!dirty || conflict || a.busy || load.loading}
                onClick={() => {
                  a.clear();
                  set(current);
                }}
              >
                恢复原值
              </button>
              <button
                type="submit"
                className="primary"
                disabled={!dirty || conflict || a.busy || load.loading}
              >
                保存策略
              </button>
            </div>
          </div>
        </form>
      )}
      <RequestPanel />
      {releases.data?.assets && <AssetPanel config={releases.data.assets} refresh={releases.refresh} />}
      <Releases s={releases} />
    </div>
  );
}

function Releases({s}: {s: ReturnType<typeof useReleases>}) {
  const [preview, setPreview] = useState<Awaited<ReturnType<typeof center.sync>>['manifest']>();
  const a = useAction();
  return (
    <div className="box">
      <header>
        <h3>版本管理 · 当前中控 {s.data?.centerVersion}</h3>
        <span className="grow" />
        <button disabled={a.busy || !s.data?.settings.manifestUrl} onClick={() => a.run(async () => {
          setPreview((await center.sync(true)).manifest);
        })}>检查更新</button>
        <button
          disabled={a.busy || !s.data?.settings.manifestUrl}
          onClick={() =>
            a.run(async () => {
              setPreview((await center.sync()).manifest);
              await s.refresh();
              pushToast('已同步并激活', 'ok');
            })
          }
        >
          同步并激活 CNB 版本
        </button>
      </header>
      <Notice error={a.error || s.error} />
      <div className="fbar">{s.data?.settings.manifestUrl || '请配置中控发布仓 MESH_RELEASE_REPO'}</div>
      <p className="hint">推荐 Worker {s.data?.activeRelease?.version || '未激活'} · 最低支持 {s.data?.minimumWorkerVersion || '—'} · 通信协议 {s.data?.supportedProtocols?.join('、') || '—'}</p>
      {preview && <div className="fbar">最新发布：中控 {preview.centerVersion || preview.version} · Worker {preview.version} · 协议 {preview.workerProtocol ?? 1}</div>}
      <p className="hint">切换组合仅设置推荐 Worker，不会自动更新中控或重启节点。</p>
      {s.data?.releases.map((r) => (
        <div className="fbar" key={r.version}>
          <strong title={r.version}>中控 {r.centerVersion} · Worker {r.workerVersion}</strong>
          <span className="hint">协议 {r.workerProtocol} {r.publishedAt && new Date(r.publishedAt).toLocaleString()}</span>
          {!r.compatible && <span className="tag warn">与当前中控不兼容</span>}
          {r.active ? (
            <span className="tag ok">当前激活</span>
          ) : (
            <button
              disabled={a.busy || !r.compatible}
              onClick={() =>
                a.run(async () => {
                  await center.activate(r.version);
                  await s.refresh();
                })
              }
            >
              切换到此版本
            </button>
          )}
        </div>
      ))}
    </div>
  );
}
