import {useEffect, useState} from 'react';
import QRCode from 'qrcode';
import {ShieldCheck} from 'lucide-react';
import {center, supportsPasskey} from '@/api/center';
import {Notice, pushToast, useAction, useResource} from '@/components/shared';

export function Security() {
  const state = useResource(center.totp, 0);
  const a = useAction();
  const [qr, setQR] = useState('');
  const enabled = state.data?.enabled;
  useEffect(() => {
    if (qr) {
      const timer = window.setTimeout(() => setQR(''), 300000);
      return () => clearTimeout(timer);
    }
  }, [qr]);
  return (
    <section className="cfg-group">
      {state.data && <PasskeySettings demo={!!state.data.demo} />}
      <div className="cfg-row">
        <span>
          验证器动态码（TOTP）
          <small>
            未使用通行密钥时，优先用 6 位动态码登录。动态码也可确认敏感操作，每组仅能使用一次。
          </small>
        </span>
        <span className={'tag ' + (enabled ? 'ok' : 'mute')}>
          {enabled == null ? '读取中' : enabled ? '已绑定' : '未绑定'}
        </span>
      </div>
      <Notice error={a.error || state.error} />
      {state.data?.demo ? (
        <>
          <button disabled>
            <ShieldCheck size={15} />
            添加验证器
          </button>
          <p className="hint">本地演示不接收真实密码或绑定验证器。请在中控环境完成绑定。</p>
        </>
      ) : (
        enabled != null && (
          <form
            className="security-bind"
            method="post"
            onSubmit={(e) => {
              e.preventDefault();
              const form = e.currentTarget;
              const value = String(new FormData(form).get('proof'));
              form.reset();
              void a.run(async () => {
                if (enabled) await center.disableTotp(value);
                else if (!qr) {
                  const {uri} = await center.startTotp(value);
                  setQR(await QRCode.toDataURL(uri, {width: 448, margin: 3}));
                  return;
                } else await center.enableTotp(value);
                setQR('');
                pushToast(enabled ? '验证器已解除' : '验证器已绑定，请使用下一组动态码', 'ok');
                await state.refresh();
              });
            }}
          >
            {qr && (
              <>
                <img src={qr} alt="验证器绑定二维码" width={224} height={224} />
                <span>请用验证器扫码，并在 5 分钟内输入动态码。请勿分享此二维码。</span>
              </>
            )}
            <label className="fld">
              <span className="lb">{qr ? '6 位动态码' : '当前中控密码'}</span>
              <input
                name="proof"
                key={qr ? 'code' : 'password'}
                type={qr ? 'text' : 'password'}
                autoComplete={qr ? 'one-time-code' : 'current-password'}
                inputMode={qr ? 'numeric' : undefined}
                pattern={qr ? '[0-9]{6}' : undefined}
                required
                disabled={a.busy}
              />
            </label>
            <div className="acts">
              {qr && (
                <button type="button" onClick={() => setQR('')} disabled={a.busy}>
                  取消
                </button>
              )}
              <button className={enabled ? 'danger' : 'primary'} disabled={a.busy}>
                <ShieldCheck size={15} />
                {enabled ? '解除绑定' : qr ? '确认绑定' : '添加验证器'}
              </button>
            </div>
            <small className="hint">
              绑定或解除后，其他中控会话会退出。
            </small>
          </form>
        )
      )}
    </section>
  );
}

function PasskeySettings({demo}: {demo:boolean}) {
  const state = useResource(demo ? demoPasskey : center.passkey, 0);
  const action = useAction();
  const enabled = state.data?.enabled;
  const available = state.data?.available && supportsPasskey();
  return (
    <>
      <div className="cfg-row">
        <span>
          通行密钥（Passkey）
          <small>{demo ? '本地演示不绑定真实通行密钥。' : state.data && !available
            ? enabled ? '此入口或浏览器无法使用已绑定的通行密钥，请使用绑定时的域名和支持的浏览器。'
              : '请用支持通行密钥的浏览器，通过 HTTPS 域名或 localhost 添加。'
            : '绑定后优先使用设备验证登录，也可切换到动态码或管理员密码。'}</small>
        </span>
        <span className={'tag ' + (enabled ? 'ok' : 'mute')}>
          {enabled == null ? '读取中' : enabled ? '已绑定' : '未绑定'}
        </span>
      </div>
      <Notice error={action.error || state.error} />
      {enabled || available ? (
        <form className="security-bind" method="post" onSubmit={(event) => {
          event.preventDefault();
          const form = event.currentTarget;
          const password = String(new FormData(form).get('password'));
          form.reset();
          void action.run(async () => {
            if (enabled) await center.disablePasskey(password);
            else await center.enablePasskey(password);
            pushToast(enabled ? '通行密钥已解除' : '通行密钥已绑定', 'ok');
            await state.refresh();
          });
        }}>
          <label className="fld">
            <span className="lb">当前中控密码</span>
            <input name="password" type="password" autoComplete="current-password" required disabled={action.busy} />
          </label>
          <div className="acts">
            <button className={enabled ? 'danger' : 'primary'} disabled={action.busy}>
              <ShieldCheck size={15} />{enabled ? '解除通行密钥' : '添加通行密钥'}
            </button>
          </div>
          <small className="hint">绑定或解除后，其他中控会话会退出。</small>
        </form>
      ) : <button disabled><ShieldCheck size={15} />添加通行密钥</button>}
    </>
  );
}

const demoPasskey = async () => ({enabled:false, available:false});
