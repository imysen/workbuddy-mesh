import {createRoot} from 'react-dom/client';
import {lazy, Suspense, useCallback, useEffect, useRef, useState} from 'react';
import {center, errorText} from './api/center';
import {Login} from './views/Login';
import {Notice, ToastHost} from './components/shared';
import {useTheme} from './lib/theme';
import './styles/panel.css';
import './styles/controls.css';
import './styles/mobile.css';

const Console = lazy(() => import('./views/Console'));

function App() {
  useTheme();
  const [state, set] = useState<'checking' | 'login' | 'ready'>('checking');
  const [offline, fail] = useState('');
  const generation = useRef(0);

  const restore = useCallback(async () => {
    const n = ++generation.current;
    fail('');
    try {
      const ok = await center.session();
      if (n === generation.current) set(ok ? 'ready' : 'login');
    } catch (e) {
      if (n === generation.current) {
        set('login');
        fail(errorText(e));
      }
    }
  }, []);

  useEffect(() => {
    void restore();
    window.addEventListener('mesh:verify-session', restore);
    return () => window.removeEventListener('mesh:verify-session', restore);
  }, [restore]);

  async function login(value: string | null) {
    const n = ++generation.current;
    try {
      const ok = await center.session(value);
      if (!ok) throw Error('验证失败，请重试。');
      if (n === generation.current) set('ready');
    } catch (e) {
      await restore();
      throw e;
    }
  }

  async function logout() {
    await center.logout();
    set('checking');
    await restore();
  }

  return (
    <>
      {state !== 'ready' ? (
        <Login loading={state === 'checking'} login={login} offline={offline} retry={restore} />
      ) : (
        <Suspense fallback={<Notice loading />}>
          <Console logout={logout} />
        </Suspense>
      )}
      <ToastHost />
    </>
  );
}

createRoot(document.getElementById('app')!).render(<App />);
