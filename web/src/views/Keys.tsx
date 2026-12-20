import {useState} from 'react';
import {center} from '@/api/center';
import type {ApiKey} from '@/api/contracts';
import {hashParam} from '@/utils';
import {CopyText, Notice, pushToast, Sheet, useAction, useResource} from '@/components/shared';

export default function Keys() {
  const s = useResource(async () => {
    const [list, meta] = await Promise.all([center.keys(), center.overview()]);
    return {list, models: meta.models.filter((m) => m !== '*')};
  });
  const [q, set] = useState('');
  const [dialog, show] = useState<ApiKey | 'create' | undefined>(
    hashParam('model') || hashParam('create') ? 'create' : undefined,
  );
  const [initial, init] = useState(hashParam('model'));
  const base = document.querySelector<HTMLMetaElement>('meta[name="mesh-api-base"]')?.content || location.origin + '/v1';

  const close = () => {
    show(undefined);
    init('');
    if (location.hash.includes('?')) history.replaceState(null, '', '#keys');
  };

  const list =
    s.data?.list.filter((k) =>
      [k.name, k.prefix, ...k.models].some((x) =>
        x.toLowerCase().includes(q.trim().toLowerCase()),
      ),
    ) ?? [];

  return (
    <div>
      <Notice {...s} loading={!s.data && s.loading} />

      {s.data && (
        <>
          <div className="box">
            <div className="url-strip">
              <span className="lb">OpenAI 兼容接入地址（Base URL）</span>
              <code>{base}</code>
              <CopyText text={base} label="复制地址" />
            </div>
          </div>

          <div className="box">
            <header>
              <h3>
                密钥管理
                <span className="hint">用于客户端调用中控 /v1 推理接口，按模型范围授权</span>
              </h3>
              <span className="grow" />
              <span className="note">共 {list.length} 个</span>
              <button
                type="button"
                className="xs primary"
                disabled={!s.data}
                onClick={() => show('create')}
              >
                创建密钥
              </button>
            </header>

            <div className="fbar">
              <input
                type="search"
                aria-label="搜索名称 / 前缀 / 模型"
                value={q}
                onChange={(e) => set(e.target.value)}
                placeholder="搜索名称 / 前缀 / 模型"
              />
            </div>

            {list.length ? (
              <div className="tbl-wrap">
                <table className="acc">
                  <thead>
                    <tr>
                      <th className="mark" aria-hidden="true" />
                      <th>名称</th>
                      <th>密钥前缀</th>
                      <th>允许的模型</th>
                      <th>状态</th>
                      <th className="c-acts">操作</th>
                    </tr>
                  </thead>
                  <tbody>
                    {list.map((k) => (
                      <tr key={k.keyId} className={k.isRevoked ? 'mute' : ''}>
                        <td className="mark">
                          <i />
                        </td>
                        <td className="who">
                          <div className="nm">{k.name}</div>
                        </td>
                        <td className="num" data-l="前缀">
                          <code>{k.prefix}…</code>
                        </td>
                        <td data-l="模型">{k.models.join('、')}</td>
                        <td data-l="状态">
                          <span className={k.isRevoked ? 'tag mute' : 'tag ok'}>
                            {k.isRevoked ? '已撤销' : '有效'}
                          </span>
                        </td>
                        <td className="c-acts">
                          {k.isRevoked ? (
                            <span className="hint" style={{marginTop: 0}}>
                              —
                            </span>
                          ) : (
                            <div className="acts">
                              <button
                                type="button"
                                className="xs danger"
                                aria-label={'撤销 ' + k.name}
                                onClick={() => show(k)}
                              >
                                撤销
                              </button>
                            </div>
                          )}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            ) : (
              <div className="empty">
                <div className="big">{q ? '没有匹配的密钥' : '暂无密钥'}</div>
                <div className="sub">
                  {q ? '请检查筛选条件。' : '点击右上角「创建密钥」后即可通过客户端调用模型。'}
                </div>
              </div>
            )}
          </div>

          {dialog && (
            <KeyDialog
              target={dialog}
              models={s.data.models}
              initial={initial}
              close={close}
              refresh={s.refresh}
            />
          )}
        </>
      )}
    </div>
  );
}

function KeyDialog({
  target,
  models,
  initial,
  refresh,
  close,
}: {
  target: 'create' | ApiKey;
  models: string[];
  initial: string;
  refresh: () => Promise<void>;
  close: () => void;
}) {
  const action = useAction();
  const [secret, reveal] = useState('');
  const [name, set] = useState('');
  const [chosen, choose] = useState<string[]>(models.includes(initial) ? [initial] : []);

  if (secret) {
    return (
      <Sheet
        title="保存你的 API 密钥"
        description="完整密钥仅显示一次，关闭后无法再次查看。"
        busy
        size="sm"
        close={close}
        footer={
          <>
            <CopyText text={secret} label="复制密钥" className="" />
            <button type="button" className="primary" onClick={close}>
              我已保存
            </button>
          </>
        }
      >
        <code className="code-box accent" tabIndex={0}>
          {secret}
        </code>
      </Sheet>
    );
  }

  if (target !== 'create') {
    return (
      <Sheet
        title="撤销密钥"
        description={`撤销 ${target.name} 后，客户端不能再发起新请求。`}
        size="sm"
        close={close}
        busy={action.busy}
        footer={
          <>
            <button type="button" disabled={action.busy} onClick={close}>
              取消
            </button>
            <button
              type="button"
              className="danger"
              disabled={action.busy}
              onClick={() =>
                action.run(async () => {
                  await center.revokeKey(target.keyId);
                  pushToast('密钥已撤销', 'ok');
                  close();
                  await refresh();
                })
              }
            >
              确认撤销
            </button>
          </>
        }
      >
        <Notice error={action.error} />
      </Sheet>
    );
  }

  return (
    <Sheet title="创建密钥" size="sm" close={close} busy={action.busy}>
      {models.length ? (
        <form
          onSubmit={(e) => {
            e.preventDefault();
            if (name.trim() && chosen.length) {
              void action.run(async () => {
                const res = await center.createKey(name.trim(), chosen);
                reveal(res.secret);
                pushToast('密钥已签发', 'ok');
                await refresh();
              });
            }
          }}
        >
          <label className="fld">
            <span className="lb">密钥名称</span>
            <input
              required
              maxLength={80}
              placeholder="填写客户端或用途"
              value={name}
              onChange={(e) => set(e.target.value)}
            />
          </label>
          <div
            style={{
              display: 'flex',
              justifyContent: 'space-between',
              alignItems: 'center',
              marginBottom: 8,
              fontSize: 12.5,
              color: 'var(--ink-2)',
            }}
          >
            <span>允许的模型 · 已选 {chosen.length} 项</span>
            <button
              type="button"
              className="xs ghost"
              onClick={() => choose(chosen.length === models.length ? [] : models)}
            >
              {chosen.length === models.length ? '清空选择' : '全选当前模型'}
            </button>
          </div>
          <div className="check-list" style={{marginBottom: 14}}>
            {models.map((m) => (
              <label key={m} className="check-item">
                <input
                  type="checkbox"
                  checked={chosen.includes(m)}
                  onChange={(e) =>
                    choose(e.target.checked ? [...chosen, m] : chosen.filter((x) => x !== m))
                  }
                />
                <code>{m}</code>
              </label>
            ))}
          </div>
          <Notice error={action.error} />
          <div className="acts" style={{justifyContent: 'flex-end'}}>
            <button type="button" disabled={action.busy} onClick={close}>
              取消
            </button>
            <button
              type="submit"
              className="primary"
              disabled={action.busy || !chosen.length || !name.trim()}
            >
              确认签发
            </button>
          </div>
        </form>
      ) : (
        <p style={{fontSize: 13, color: 'var(--ink-2)'}}>
          暂无可授权模型，请先{' '}
          <a href="#accounts" style={{color: 'var(--accent)'}} onClick={close}>
            检查账号
          </a>
          。
        </p>
      )}
    </Sheet>
  );
}
