import {useAction} from '@/components/shared';
import {useTheme} from '@/lib/theme';

export function Login({
  login,
  loading,
  offline,
  retry,
}: {
  login: (p: string) => Promise<void>;
  loading: boolean;
  offline: string;
  retry: () => void;
}) {
  const action = useAction();
  const theme = useTheme();
  const {busy} = action;
  const error = offline || action.error;

  function submit(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const form = event.currentTarget;
    const password = new FormData(form).get('password');
    if (!busy && !loading && !offline && typeof password === 'string' && password) {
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
            <label className="fld" style={{marginBottom: 0}}>
              <span className="lb">管理员密码</span>
              <input
                id="password"
                name="password"
                type="password"
                autoComplete="current-password"
                autoFocus
                required
                disabled={loading || busy || !!offline}
                placeholder="请输入管理员密码"
              />
            </label>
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
                {busy || loading ? '连接中…' : '进入'}
              </button>
            )}
          </footer>
        </form>
      </div>
    </div>
  );
}
