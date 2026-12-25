import {useState} from 'react';
import {center} from '@/api/center';
import {useAction} from '@/components/shared';
import {useTheme} from '@/lib/theme';

export function Login({
  login,
  loading,
  offline,
  retry,
}: {
  login: (p: string | null) => Promise<void>;
  loading: boolean;
  offline: string;
  retry: () => void;
}) {
  const methods = [
    ...(center.hasPasskey() ? [{id: 'passkey', name: '通行密钥'}] : []),
    ...(center.hasTotp() ? [{id: 'totp', name: '动态码'}] : []),
    {id: 'password', name: '管理员密码'},
  ];
  // The session arrives after the first render. Only store an explicit user choice.
  const [choice, choose] = useState('');
  const method = methods.find(m => m.id === choice)?.id ?? methods[0]?.id ?? 'password';
  const code = method === 'totp';
  const passkey = method === 'passkey';
  const action = useAction();
  const theme = useTheme();
  const {busy} = action;
  const error = offline || action.error;

  function submit(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy || loading || offline) return;
    if (passkey) {
      void action.run(() => login(null));
      return;
    }
    const form = event.currentTarget;
    const password = new FormData(form).get('password');
    if (typeof password === 'string' && password) {
      form.reset();
      void action.run(() => login(password));
    }
  }

  return (
    <div className="login-page">
      <button
        type="button"
        className="icon ghost login-theme"
        title={`当前主题：${theme.label}（点击切换）`}
        aria-label="切换主题"
        onClick={theme.cycle}
      >
        <svg viewBox="0 0 16 16" width="15" height="15" fill="none" stroke="currentColor" strokeWidth="1.4" aria-hidden="true">
          <path d="M13.2 9.6A5.6 5.6 0 0 1 6.4 2.8a5.6 5.6 0 1 0 6.8 6.8z" />
        </svg>
      </button>

      <div className="dlg dlg-sm">
        <header>
          <div>
            <h3>WorkBuddy Mesh · 登录控制台</h3>
            <div className="hint">调度中心国内版 · 仅限授权管理员访问</div>
          </div>
        </header>
        <form onSubmit={submit} method="post">
          <div className="body">
            {!loading && methods.length > 1 && (
              <div className="chips" role="group" aria-label="登录方式" style={{marginBottom:14}}>
                {methods.map(({id, name}) => (
                  <button key={id} type="button" disabled={busy} aria-pressed={method === id}
                    className={'chip xs ' + (method === id ? 'on' : '')}
                    onClick={() => { action.clear(); choose(id); }}>{name}</button>
                ))}
              </div>
            )}
            {loading ? <div className="hint">正在读取登录方式…</div> : passkey ? (
              <div className="hint">使用设备上的指纹、面容、PIN 或安全密钥登录。</div>
            ) : <label className="fld" style={{marginBottom: 0}}>
              <span className="lb">{code?'验证器动态码':'管理员密码'}</span>
              <input
                id={code ? 'otp' : 'password'}
                name="password"
                key={String(code)} type={code?'text':'password'}
                inputMode={code?'numeric':undefined} maxLength={code?6:undefined} pattern={code?'[0-9]{6}':undefined}
                autoComplete={code?'one-time-code':'current-password'}
                autoFocus
                required
                disabled={loading || busy || !!offline}
                placeholder={code?'请输入 6 位动态码':'请输入管理员密码'}
              />
            </label>}
            {error && (
              <div className="state err" role="alert">
                {error}
              </div>
            )}
          </div>
          <footer>
            <span className="grow" />
            {offline ? (
              <button type="button" className="primary" onClick={retry}>
                重新连接中控
              </button>
            ) : (
              <button type="submit" className="primary" disabled={busy || loading}>
                {busy || loading ? '连接中…' : passkey ? '使用通行密钥登录' : '进入'}
              </button>
            )}
          </footer>
        </form>
      </div>
    </div>
  );
}
