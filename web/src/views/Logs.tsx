import {Choice} from '@/components/Choice';
import {useState} from 'react';
import {center} from '@/api/center';
import type {Execution, ExecutionFilter, Settlement} from '@/api/contracts';
import {accountName, evidenceBlocked, phases, resultOf, settledCost, settlements} from '@/labels';
import {amount, formatTime, hashParam, timestamp} from '@/utils';
import {Fields, Notice, pushToast, Sheet, useAction, useResource} from '@/components/shared';

const pattern = '^[a-zA-Z0-9_\\-]{1,128}$';

const reasons: Record<string,[string,string]> = {
  credentialRevoked:['critical','凭据已撤销'], authorizationRequired:['waiting','鉴权 401 · 待核验'],
  sessionDead:['critical','会话异常 · 12153'], accountRestricted:['critical','账号受限'],
  gatewayAuth:['review','网关鉴权异常'], networkError:['review','网络异常'], upstreamError:['review','上游异常'],
  firstFrameTimeout:['review','首帧等待超时'], incompleteResponse:['review','响应中断'],
  badParams:['review','请求参数错误'], promptTooLong:['review','上下文过长'], invalidImage:['review','图片无效'],
  upstreamRequestTooLarge:['review','上游拒绝过大的请求体（413）'],
  toolMismatch:['review','工具结果不匹配'], emptyContent:['review','消息为空'], emptyReasoningOnly:['review','只有思考内容'],
  upstreamBusy:['waiting','上游繁忙'], modelBusy:['waiting','模型繁忙'], modelMissing:['review','模型不存在'], modelUnavailable:['review','账号无此模型权限'],
  modelLimited:['waiting','模型限流'], upstreamQueued:['waiting','请求限流'], quotaExhausted:['neutral','积分耗尽'],
  staleOwner:['node','租约或归属已变化'], authorizationExpired:['critical','授权已过期'],
  credentialBusy:['waiting','账号正在更新授权'], capacity:['waiting','Worker 暂无执行名额'],
};
function ResultTag({row}: {row: Execution}) {
  const code = row.receipt?.errorCode;
  const reason = !row.conflict && code ? reasons[code] : undefined;
  return reason ? <span className={'tag health '+reason[0]}>{reason[1]}</span> : <span className={resultTagClass(row)}>{resultOf(row)}</span>;
}
function resultTagClass(r: Execution) {
  if (r.conflict) return 'tag bad';
  const o = r.receipt?.outcome;
  if (o === 'succeeded') return 'tag ok';
  if (o === 'failed' || o === 'rejected') return 'tag bad';
  if (o === 'cancelled' || o === 'unknown') return 'tag warn';
  return 'tag mute';
}

function settlementTagClass(s: Settlement) {
  if (s === 'confirmed') return 'tag ok';
  if (s === 'pending') return 'tag warn';
  return 'tag mute';
}

export default function Logs() {
  const [filter, set] = useState<Settlement | ''>(hashParam('settlement') === 'pending' ? 'pending' : '');
  const [q, type] = useState('');
  const keys = useResource(center.keys);
  const accounts = useResource(center.accounts, 0);
  const names = new Map(accounts.data?.map(a => [a.account.accountRef, accountName(a)]));
  const display = (ref: string) => {
    const name = names.get(ref);
    return name && name !== ref ? `${name} · ${ref}` : ref;
  };
  const [draft, change] = useState<ExecutionFilter>({
    model: hashParam('model'),
    accountRef: hashParam('account'),
  });
  const [applied, apply] = useState<ExecutionFilter>(draft);
  const [path, go] = useState<string[]>(['']);
  const [active, view] = useState<Execution>();
  const [rev, bump] = useState(0);

  return (
    <div>
      <div className="box">
        <header>
          <h3>
            请求日志
            <span className="hint">按请求 ID 核对调用结果、归属节点与计费结算状态（不存储请求正文）</span>
          </h3>
          <span className="grow" />
          <button type="button" className="xs" onClick={() => bump((n) => n + 1)}>
            刷新
          </button>
        </header>

        <form
          className="fbar"
          onSubmit={(e) => {
            e.preventDefault();
            const from = draft.from ? new Date(draft.from).toISOString() : undefined;
            const to = draft.to ? new Date(new Date(draft.to).getTime() + 60000).toISOString() : undefined;
            apply({...draft, requestId: q.trim(), from, to});
            go(['']);
            bump((n) => n + 1);
          }}
        >
          <input
            aria-label="请求 ID"
            className="search-input"
            pattern={pattern}
            placeholder="输入完整请求 ID"
            value={q}
            onChange={(e) => type(e.target.value)}
          />
          <Choice
            aria-label="调用密钥"
            value={draft.keyId || ''}
            onValueChange={selectedValue => change({...draft, keyId: selectedValue})}
          >
            <option value="">全部密钥</option>
            {keys.data?.map((k) => (
              <option key={k.keyId} value={k.keyId}>
                {k.name} · {k.prefix}…
              </option>
            ))}
          </Choice>
          {(['model', 'nodeId', 'accountRef'] as const).map((field, i) => (
            <input
              key={field}
              placeholder={['完整模型名', '节点 ID', '实际或派发账号 ID'][i]}
              list={field === 'accountRef' ? 'log-accounts' : undefined}
              value={draft[field] || ''}
              onChange={(e) => change({...draft, [field]: e.target.value.trim()})}
            />
          ))}
          <datalist id="log-accounts">
            {Array.from(names, ([ref, name]) => <option key={ref} value={ref}>{name}</option>)}
          </datalist>
          {(['from', 'to'] as const).map((field, i) => (
            <label className="log-time" key={field}>
              {i ? '截至（含）' : '起始'}
              <input
                type="datetime-local"
                step="60"
                value={draft[field] || ''}
                onChange={(e) => change({...draft, [field]: e.target.value})}
              />
            </label>
          ))}
          <span className="chips">
            {(['', 'pending', 'confirmed', 'no_charge'] as const).map((k) => (
              <button
                type="button"
                key={k}
                className={filter === k ? 'xs chip on' : 'xs chip'}
                onClick={() => {
                  set(k);
                  go(['']);
                }}
              >
                {k ? settlements[k] : '全部'}
              </button>
            ))}
          </span>
          <span className="grow" />
          <button type="submit" className="xs primary">
            查询
          </button>
          <button
            type="button"
            className="xs ghost"
            onClick={() => {
              type('');
              apply({});
              change({});
              set('');
              go(['']);
            }}
          >
            重置
          </button>
        </form>

        <History
          names={names}
          key={[JSON.stringify(applied), filter, path.at(-1), rev].join('/')}
          cursor={path.at(-1) ?? ''}
          filter={filter}
          criteria={applied}
          page={path.length}
          navigate={(cursor) => go(cursor ? [...path, cursor] : path.slice(0, -1))}
          view={view}
        />
      </div>

      {active && (
        <Receipt
          display={display}
          row={active}
          close={() => view(undefined)}
          update={() => {
            view(undefined);
            bump((n) => n + 1);
          }}
        />
      )}
    </div>
  );
}

function History({
  names,
  filter,
  cursor,
  criteria,
  page,
  navigate,
  view,
}: {
  filter: Settlement | '';
  names: Map<string, string>;
  cursor: string;
  criteria: ExecutionFilter;
  page: number;
  navigate: (cursor?: string) => void;
  view: (r: Execution) => void;
}) {
  const s = useResource(() => center.executions({settlement: filter, ...criteria, cursor, limit: 50}));

  return (
    <>
      <Notice {...s} loading={!s.data && s.loading} />
      {s.data && (
        <>
          {s.data.items.length ? (
            <div className="tbl-wrap">
              <table className="acc req zebra">
                <thead>
                  <tr>
                    <th>时间 / 耗时</th>
                    <th>请求 ID / Key</th>
                    <th>模型</th>
                    <th>节点 / 账号</th>
                    <th>结果</th>
                    <th className="r">输入 / 输出</th>
                    <th className="r">积分</th>
                    <th>结算</th>
                    <th className="c-acts">操作</th>
                  </tr>
                </thead>
                <tbody>
                  {s.data.items.map((r) => (
                    <tr key={r.executionId}>
                      <td className="num" data-l="时间">
                        {formatTime(r.createdAt)}
                        {r.receipt && (
                          <div className="hint">
                            {Math.max(0, Date.parse(r.receipt.finishedAt) - Date.parse(r.createdAt))} ms
                          </div>
                        )}
                      </td>
                      <td data-l="请求 / Key" className="log-ref">
                        <code title={r.requestId}>{r.requestId}</code>
                        <div>
                          {r.keyName || r.keyId || '未知'} {r.keyPrefix && `· ${r.keyPrefix}…`}
                        </div>
                      </td>
                      <td data-l="模型">
                        <code>{r.model.replace(/^cn:/, '')}</code>
                      </td>
                      <td data-l="节点/账号">
                        <div>{r.nodeId}</div>
                        <div className="hint" style={{marginTop: 1, fontFamily: 'var(--mono)'}}>
                          {r.receipt?.actualAccountRef ? <span title={r.receipt.actualAccountRef}>
                            {names.get(r.receipt.actualAccountRef) || r.receipt.actualAccountRef}
                          </span> : '未确认调用'}
                          {r.receipt?.actualAccountRef !== r.accountRef && <div title={r.accountRef}>派发：{names.get(r.accountRef) || r.accountRef}</div>}
                        </div>
                      </td>
                      <td data-l="结果">
                        <ResultTag row={r} />
                      </td>
                      <td className="num r" data-l="Token">
                        {amount(r.receipt?.usage?.inputTokens)} / {amount(r.receipt?.usage?.outputTokens)}
                      </td>
                      <td className="num r" data-l="积分">
                        {amount(settledCost(r))}
                        {r.estimatedCny != null && <div className="sub">估算 ¥{r.estimatedCny.toFixed(6)}</div>}
                      </td>
                      <td data-l="结算">
                        <span className={settlementTagClass(r.settlement)}>
                          {settlements[r.settlement]}
                        </span>
                      </td>
                      <td className="c-acts">
                        <div className="acts">
                          <button type="button" className="xs" onClick={() => view(r)}>
                            详情
                          </button>
                        </div>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          ) : (
            <div className="empty">
              <div className="big">暂无匹配的请求记录</div>
              <div className="sub">发起模型调用后，可在此查看执行和计费结果。</div>
            </div>
          )}

          <div className="pager">
            <span>第 {page} 页</span>
            <div className="acts">
              <button
                type="button"
                className="xs"
                aria-label="上一页"
                disabled={page <= 1}
                onClick={() => navigate()}
              >
                上一页
              </button>
              <button
                type="button"
                className="xs"
                aria-label="下一页"
                disabled={!s.data.nextCursor}
                onClick={() => navigate(s.data?.nextCursor ?? undefined)}
              >
                下一页
              </button>
            </div>
          </div>
        </>
      )}
    </>
  );
}

function Receipt({row: r, close, update, display}: {row: Execution; close: () => void; update: () => void; display: (ref: string) => string}) {
  const a = useAction();
  const b = evidenceBlocked(r);
  const receipt = r.receipt;
  const [id, set] = useState('');
  const [cost, fill] = useState('');

  return (
    <Sheet title="请求详情" description={r.requestId} close={close} busy={a.busy}>
      <Fields
        rows={[
          ['执行 ID', r.executionId],
          ['调用密钥', r.keyName || '未知'],
          ['Key ID', r.keyId || '—'],
          ['模型', r.model.replace(/^cn:/, '')],
          ['节点', r.nodeId],
          ['派单账号', display(r.accountRef)],
          ['实际执行账号', receipt?.actualAccountRef ? display(receipt.actualAccountRef) : '未知'],
          ['节点 / 归属代次', `${r.epoch} / ${r.ownerEpoch}`],
          ['发起时间', timestamp(r.createdAt)],
          ['结束时间', timestamp(receipt?.finishedAt)],
          ['释放时间', timestamp(r.slotReleasedAt)],
          ['执行阶段', receipt ? phases[receipt.phase] : '等待回执'],
          ['执行结果', resultOf(r)],
          ['错误代码', receipt?.errorCode || '—'],
          ...(receipt?.retryAfterSeconds ? [['冷却至', timestamp(new Date(Date.parse(receipt.finishedAt) + receipt.retryAfterSeconds * 1000).toISOString())] as [string,string]] : []),
          [
            '输入 / 输出 Token',
            `${amount(receipt?.usage?.inputTokens)} / ${amount(receipt?.usage?.outputTokens)}`,
          ],
          ['结算状态', settlements[r.settlement]],
          ['消耗积分', amount(settledCost(r))],
          ['参考价估算', r.estimatedCny == null ? '—' : `¥${r.estimatedCny.toFixed(8)}（${receipt?.usage?.cachedTokens == null ? '未上报缓存，按未命中估算' : `命中 ${receipt.usage.cachedTokens} Token`}）`],
          ['凭证编号', r.supplement?.evidenceRef ?? '—'],
          ['补录时间', r.supplementedAt ? timestamp(r.supplementedAt) : '—'],
        ]}
      />

      {b ? (
        <div className="hint" style={{marginTop: 0}}>
          {b}
        </div>
      ) : (
        <form
          onSubmit={(e) => {
            e.preventDefault();
            if (!evidenceBlocked(r)) {
              void a.run(async () => {
                await center.settle(r.executionId, {evidenceRef: id, credits: cost});
                pushToast('凭证补录已提交', 'ok');
                update();
              });
            }
          }}
        >
          <div style={{fontSize: 13.5, fontWeight: 600, marginBottom: 4}}>凭证补录</div>
          <div className="hint" style={{marginTop: 0, marginBottom: 10}}>
            仅填写逐笔计费凭证的内部编号和实际扣费，提交后无法修改。
          </div>
          <div className="grid2">
            <label className="fld">
              <span className="lb">凭证编号</span>
              <input
                required
                maxLength={128}
                value={id}
                pattern={pattern}
                onChange={(e) => set(e.target.value)}
                placeholder="字母、数字、短横线或下划线"
              />
            </label>
            <label className="fld">
              <span className="lb">实际积分</span>
              <input
                required
                inputMode="decimal"
                value={cost}
                pattern="^(0|[1-9][0-9]{0,30})(\\.[0-9]{1,18})?$"
                onChange={(e) => fill(e.target.value)}
                placeholder="非负十进制数"
              />
            </label>
          </div>
          <Notice error={a.error} />
          <div className="acts" style={{justifyContent: 'flex-end'}}>
            <button type="submit" className="primary" disabled={a.busy}>
              确认补录
            </button>
          </div>
        </form>
      )}
    </Sheet>
  );
}
