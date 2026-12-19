import {useState} from 'react';
import {center} from '@/api/center';
import {CopyText, Notice, useAction, useResource} from '@/components/shared';

export default function Models() {
  const s = useResource(center.overview);
  const catalog = useResource(center.modelCatalog);
  const action = useAction();
  const [summary, show] = useState('');
  function refresh() {
    void action.run(async () => {
      show('');
      const r = await center.refreshModels();
      show(
        r.source === 'demo'
          ? '当前为本地演示，未请求真实账号。'
          : r.cached
            ? '已复用最近一次结果，本次没有重复请求上游。'
            : r.stopped
              ? '上游返回限制，已停止查询。'
              : r.source === 'upstream'
                ? `已查询 ${r.attempts} 个账号，获取 ${r.models.length} 个模型。`
                : r.attempts
                  ? `尝试 ${r.attempts} 个账号后仍无法更新目录。`
                  : '暂无符合条件的在线账号。',
      );
      window.dispatchEvent(new Event('mesh:updated'));
    });
  }
  const [q, set] = useState('');
  const m = s.data;
  const result = catalog.data;
  const models = result?.models ?? m?.models ?? [];
  const ids = models.filter((id) => id.toLowerCase().includes(q.trim().toLowerCase()));

  return (
    <div>
      <Notice {...s} loading={s.loading && !m} />

      {m && (
        <>
          <div className="stats s4">
            <div className="stat">
              <div className="v">{models.length}</div>
              <div className="k">模型总数</div>
            </div>
            <div className="stat accent">
              <div className="v">{ids.length}</div>
              <div className="k">当前匹配</div>
            </div>
            <div className="stat good">
              <div className="v">{m.readyAccounts}</div>
              <div className="k">可用账号</div>
            </div>
            <div className="stat">
              <div className="v">{m.onlineNodes}</div>
              <div className="k">在线节点</div>
            </div>
          </div>

          <div className="box">
            <header>
              <h3>
                模型列表
                <span className="hint">
                  {result?.source === 'demo'
                    ? '本地演示'
                    : result?.source === 'stale'
                      ? '查询未成功，展示上次目录'
                      : result?.source === 'upstream'
                        ? '国内版上游目录'
                        : '在线账号快照'}
                  {result?.partial && ' · 仅一路返回有效结果'}
                  {result?.updatedAt && ` · 更新于 ${new Date(result.updatedAt).toLocaleString()}`}
                </span>
              </h3>
              <span className="grow" />
              <span className="note">共 {ids.length} 项</span>
              <button
                type="button"
                className="primary"
                disabled={action.busy || catalog.loading}
                onClick={refresh}
              >
                {action.busy || catalog.loading ? '正在查询模型…' : '从上游刷新模型列表'}
              </button>
            </header>
            <Notice error={action.error || catalog.error} />
            <div className="fbar">
              只查询一个账号，失败时保留上次结果。目录仅供参考，实际调用按账号权限调度。
            </div>
            {summary && (
              <div className="fbar" role="status">
                {summary}
              </div>
            )}

            <div className="fbar">
              <input
                type="search"
                aria-label="搜索模型 ID"
                value={q}
                onChange={(e) => set(e.target.value)}
                placeholder="搜索模型 ID"
              />
              <span className="grow" />
              {q && (
                <button type="button" className="xs ghost" onClick={() => set('')}>
                  重置
                </button>
              )}
            </div>

            {ids.length ? (
              <div className="tbl-wrap">
                <table className="acc md">
                  <thead>
                    <tr>
                      <th>模型 ID</th>
                      <th className="c-acts">操作</th>
                    </tr>
                  </thead>
                  <tbody>
                    {ids.map((id) => (
                      <tr key={id}>
                        <td className="who">
                          <div className="nm">
                            <code>{id}</code>
                            <span className="realm-tag">国内版</span>
                          </div>
                        </td>
                        <td className="c-acts">
                          <div className="acts">
                            <CopyText text={id} label="复制 ID" />
                            <a className="btn xs" href={`#accounts?model=${encodeURIComponent(id)}`}>
                              关联账号
                            </a>
                            <a className="btn xs primary" href={`#keys?model=${encodeURIComponent(id)}`}>
                              签发密钥
                            </a>
                          </div>
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            ) : (
              <div className="empty">
                <div className="big">{q ? '没有匹配的模型' : '暂无可用模型'}</div>
                <div className="sub">{q ? '换个关键词试试。' : '请检查节点、账号授权和积分状态。'}</div>
              </div>
            )}
          </div>
        </>
      )}
    </div>
  );
}
