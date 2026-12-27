import {Choice} from '@/components/Choice';
import {useEffect, useRef, useState} from 'react';
import QRCode from 'qrcode';
import {center, ApiError, errorText, type MeshNode} from '@/api/center';
import type {Authorization} from '@/api/contracts';
import {CopyText, Sheet, Notice, useResource, pushToast} from './shared';

interface Props {
  close: () => void;
  initialNode?: string;
  accountRef?: string;
  accountName?: string;
  nodes?: MeshNode[];
}

const idOK = (id: string) => /^[A-Za-z0-9_-]{1,128}$/.test(id);

async function discard(value?: Authorization) {
  if (value?.status === 'pending' && idOK(value.authorizationId)) {
    await center.cancelAuthorization(value.authorizationId).catch(() => {});
  }
}

function checkedURL(input: string) {
  const uri = new URL(input);
  if (
    uri.protocol !== 'https:' ||
    uri.username ||
    uri.password ||
    uri.hash ||
    uri.pathname !== '/login' ||
    !['www.workbuddy.cn', 'copilot.tencent.com'].includes(uri.host) ||
    input.length > 2200 ||
    !uri.searchParams.get('state') ||
    uri.searchParams.getAll('state').length !== 1 ||
    Array.from(uri.searchParams.keys()).some((k) =>
      /^(access_?token|refresh_?token|password|token)$/i.test(k),
    )
  ) {
    throw Error('登录地址无效，请核对节点配置。');
  }
  return input;
}

export function AddAccountDialog({close, initialNode, accountRef, accountName, nodes}: Props) {
  const source = useResource(() => (nodes ? Promise.resolve(nodes) : center.nodes()), 0);
  const list = nodes ?? source.data ?? [];
  const online = list.filter((n) => n.state === 'online');
  const [chosen, select] = useState(initialNode || '');
  const nodeId = chosen || (online.length === 1 ? online[0]!.nodeId : '');
  const selected = list.find((n) => n.nodeId === nodeId);
  const capacity = useResource(center.capacity, 0);
  const caps = capacity.data;
  const used = caps?.counts[nodeId];
  const reserved = caps?.pending[nodeId] ?? 0;
  const full = !!(!accountRef && caps?.limit && used != null && used + reserved >= caps.limit);
  const blocked = full && caps?.action === 'block';
  const [qr, setQR] = useState<{image: string; url: string}>();
  const [pending, startWait] = useState(false);
  const [error, fail] = useState('');
  const [phase, show] = useState<Exclude<Authorization['status'], 'authorized'>>();
  const current = useRef<Authorization | undefined>(undefined);
  const gen = useRef(0);
  const next = useRef(0);

  function clear() {
    gen.current++;
    clearTimeout(next.current);
    const old = current.current;
    current.current = undefined;
    return old;
  }

  useEffect(
    () => () => {
      void discard(clear());
    },
    [],
  );

  async function start() {
    if (blocked || pending || selected?.state !== 'online') return;
    const old = clear();
    const revision = gen.current;
    setQR(undefined);
    fail('');
    show(undefined);
    startWait(true);
    const valid = () => gen.current === revision;

    function finish(state: Authorization['status'], message = '') {
      if (!valid()) return;
      const task = clear();
      if (state === 'authorized') {
        close();
        pushToast('账号扫码授权完成', 'ok');
        window.dispatchEvent(new Event('mesh:updated'));
        return;
      }
      if (state === 'failed' || state === 'expired') void discard(task);
      setQR(undefined);
      show(state);
      startWait(false);
      fail(message);
    }

    async function poll() {
      const task = current.current;
      if (!valid() || !task) return;
      try {
        await accept(await center.progress(task.authorizationId));
      } catch (e) {
        if (!valid()) return;
        if (e instanceof ApiError && e.status === 410) return finish('expired');
        if (e instanceof ApiError && e.status === 404) return finish('failed', '扫码任务已失效，请刷新二维码。');
        if (e instanceof ApiError && e.status < 500 && e.status !== 429) {
          return finish('failed', errorText(e));
        }
        fail(errorText(e) + ' 稍后自动查询。');
        next.current = window.setTimeout(poll, 8000);
      }
    }

    async function accept(value: Authorization) {
      if (!valid()) return;
      const previous = current.current;
      if (
        !idOK(value.authorizationId) ||
        value.nodeId !== nodeId ||
        (previous && value.authorizationId !== previous.authorizationId) ||
        (value.status === 'authorized' && (!value.accountRef || !idOK(value.accountRef) || (accountRef && value.accountRef !== accountRef)))
      ) {
        return finish('failed', '原节点或账号不符，已停止查询。');
      }
      current.current = value;
      fail('');
      if (value.status !== 'pending') {
        if (value.status === 'expired') return finish('expired');
        const reason: Record<string, string> = {
          licenseSeatLimit: '许可证席位已满，请联系管理员检查可用席位。',
          identityMismatch: '扫码账号与原账号不一致，请使用原账号重新扫码。',
          identityConflict: '该账号已绑定或归属发生变化，请核对账号池后重试。',
          licenseExpired: '账号许可证已过期，请检查授权。',
          trialExpired: '账号试用期已结束。',
          scanInactive: '扫码任务长时间未查询，请刷新二维码。',
          staleOwner: '节点会话已变更，请刷新二维码。',
        };
        const code = value.errorCode;
        return finish(value.status, code ? (reason[code] ?? '错误代码：' + code) : '');
      }
      if (previous?.status !== 'pending' || previous.verificationUri !== value.verificationUri) {
        setQR(undefined);
        try {
          const safe = checkedURL(value.verificationUri);
          const image = await QRCode.toDataURL(safe, {
            width: 564,
            margin: 2,
            errorCorrectionLevel: 'M',
          });
          if (!valid()) return;
          setQR({image, url: safe});
        } catch {
          return finish('failed', '登录地址无效或二维码生成失败，请核对节点配置。');
        }
      }
      show('pending');
      startWait(false);
      next.current = window.setTimeout(poll, 3500);
    }

    try {
      await discard(old);
      if (!valid()) return;
      const task = await center.authorize(nodeId, accountRef);
      if (!valid()) {
        void discard(task);
        return;
      }
      await accept(task);
    } catch (e) {
      finish('failed', errorText(e));
    }
  }

  const waiting = phase === 'pending';
  const failed = phase && !waiting;
  const available = selected?.state === 'online';
  const messages = {
    pending: '等待扫码',
    expired: '二维码已过期',
    denied: '授权被拒绝',
    failed: '授权失败',
  };

  return (
    <Sheet
      title={accountRef ? '重新授权' : '添加账号'}
      description={
        accountRef
          ? '请使用原账号在原节点扫码确认。'
          : '仅支持国内版（workbuddy.cn）手机扫码授权，凭据保存在归属节点。'
      }
      size="sm"
      close={close}
    >
      <form
        onSubmit={(e) => {
          e.preventDefault();
          void start();
        }}
        style={{display: 'flex', flexDirection: 'column', gap: 14}}
      >
        <Notice error={source.error} refresh={source.refresh} />

        {accountRef ? (
          <div className="code-box">
            {selected?.name ?? nodeId} · {accountName || accountRef}
          </div>
        ) : (
          <label className="fld" style={{marginBottom: 0}}>
            <span className="lb">归属节点</span>
            <Choice
              aria-label="归属节点"
              value={nodeId}
              suffix={
                selected && used != null
                  ? `已配置 ${used}${caps?.limit ? ` / ${caps.limit}` : ''} 个`
                  : undefined
              }
              disabled={waiting || pending || !online.length}
              onValueChange={(selectedValue) => select(selectedValue)}
            >
              {!nodeId && <option value="">{online.length ? '选择在线节点' : '暂无在线节点'}</option>}
              {list.map((n) => (
                <option key={n.nodeId} value={n.nodeId} disabled={n.state !== 'online'}>
                  {n.name} · {n.wireGuardIp}
                  {n.state === 'online' ? '' : '（未就绪）'}
                </option>
              ))}
            </Choice>
          </label>
        )}

        {full && !waiting && (
          <div role="alert" className="cap-warning">
            {reserved > 0 && `${reserved} 个待扫码，`}已达到设备账号上限。
            {blocked ? '请选择其他节点。' : '当前仅警告，可继续添加。'}{' '}
            <button type="button" className="xs" onClick={() => void capacity.refresh()}>
              刷新名额
            </button>
          </div>
        )}
        <div className="qr-stage">
          {pending ? (
            <span style={{color: '#545c6e', fontSize: 12.5}}>正在生成…</span>
          ) : phase === 'expired' ? (
            <span aria-hidden="true" style={{color: '#545c6e', fontSize: 13}}>请刷新二维码</span>
          ) : failed ? (
            <span style={{color: '#cf3b34', fontSize: 13, fontWeight: 600}}>! 授权未完成</span>
          ) : qr ? (
            <img width={188} height={188} alt="WorkBuddy 登录二维码" src={qr.image} />
          ) : (
            <svg
              viewBox="0 0 24 24"
              width="52"
              height="52"
              fill="none"
              stroke="#9aa3b5"
              strokeWidth="1.5"
              aria-hidden="true"
            >
              <rect x="3" y="3" width="7" height="7" rx="1" />
              <rect x="14" y="3" width="7" height="7" rx="1" />
              <rect x="3" y="14" width="7" height="7" rx="1" />
              <path d="M14 14h3v3h-3zM19 14h2v2M14 19h2v2M18 18h3v3h-3z" />
            </svg>
          )}
        </div>

        <div className="state center" role="status" style={{fontSize: 12.5}}>
          {phase ? (
            messages[phase]
          ) : pending ? (
            '正在获取二维码…'
          ) : !online.length || (accountRef && !available) ? (
            <span>
              请先让归属节点上线。{' '}
              <a href="#nodes" style={{color: 'var(--accent)'}} onClick={close}>
                前往节点管理
              </a>
            </span>
          ) : (
            '登录凭据只保存在归属节点。'
          )}
        </div>

        {waiting && qr && (
          <div className="qr-link">
            <a
              href={qr.url}
              target="_blank"
              rel="noopener noreferrer"
              referrerPolicy="no-referrer"
              aria-label="打开原始登录链接"
            >
              {qr.url}
            </a>
            <CopyText label="复制链接" text={qr.url} />
          </div>
        )}
        <Notice
          error={error || capacity.error}
          refresh={capacity.error ? () => void capacity.refresh() : undefined}
        />

        <div className="acts" style={{justifyContent: 'flex-end'}}>
          <button type="button" onClick={close}>
            关闭
          </button>
          <button type="submit" className="primary" disabled={!available || pending || blocked}>
            {phase ? '刷新二维码' : '获取登录二维码'}
          </button>
        </div>
      </form>
    </Sheet>
  );
}
