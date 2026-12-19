import {useCallback, useEffect, useRef, useState, type ReactNode} from 'react';
import {errorText} from '@/api/center';

export function useResource<T>(load: () => Promise<T>, interval = 30000) {
  const [data, set] = useState<T>();
  const [error, fail] = useState('');
  const [loading, wait] = useState(true);
  const fn = useRef(load);
  fn.current = load;
  const rev = useRef(0);
  const active = useRef(false);
  const running = useRef(false);

  const refresh = useCallback(async (clear = false) => {
    if (!active.current) return;
    const id = ++rev.current;
    if (clear) set(undefined);
    running.current = true;
    wait(true);
    try {
      const res = await fn.current();
      if (id === rev.current) {
        set(res);
        fail('');
      }
    } catch (e) {
      if (id === rev.current) fail(errorText(e));
    } finally {
      if (id === rev.current) {
        running.current = false;
        wait(false);
      }
    }
  }, []);

  useEffect(() => {
    active.current = true;
    void refresh();
    const tick = () => {
      if (!document.hidden && !running.current && !document.querySelector('[role="dialog"]')) {
        void refresh();
      }
    };
    const force = () => {
      void refresh();
    };
    const timer = interval ? window.setInterval(tick, interval) : undefined;
    if (interval) window.addEventListener('mesh:updated', force);
    return () => {
      active.current = false;
      rev.current++;
      clearInterval(timer);
      window.removeEventListener('mesh:updated', force);
    };
  }, [refresh, interval]);

  return {data, loading, error, refresh};
}

export function useAction() {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const lock = useRef(false);

  async function run(action: () => Promise<void>) {
    if (lock.current) return;
    lock.current = true;
    setBusy(true);
    setError('');
    try {
      await action();
    } catch (e) {
      setError(errorText(e));
    } finally {
      lock.current = false;
      setBusy(false);
    }
  }

  return {run, busy, error, clear: () => setError('')};
}

export function Sheet({
  title,
  description,
  children,
  footer,
  close,
  busy,
  size = 'md',
  keepEscape,
}: {
  title: string;
  description?: string;
  children: ReactNode;
  footer?: ReactNode;
  close: () => void;
  busy?: boolean;
  size?: 'sm' | 'md' | 'lg';
  keepEscape?: boolean;
}) {
  useEffect(() => {
    function onKey(e: KeyboardEvent) {
      if (e.key === 'Escape' && !busy && !keepEscape) {
        e.preventDefault();
        close();
      }
    }
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [busy, keepEscape, close]);

  const dlgClass = size === 'sm' ? 'dlg dlg-sm' : size === 'lg' ? 'dlg dlg-lg' : 'dlg';

  return (
    <div
      className="veil"
      onClick={(e) => {
        if (e.target === e.currentTarget && !busy) close();
      }}
    >
      <div className={dlgClass} role="dialog" aria-modal="true" aria-label={title}>
        <header>
          <div>
            <h3>{title}</h3>
            {description && <div className="hint">{description}</div>}
          </div>
          {!busy && (
            <button
              type="button"
              className="ghost dlg-close"
              aria-label="关闭对话框"
              onClick={close}
            >
              ×
            </button>
          )}
        </header>
        <div className="body">{children}</div>
        {footer && <footer>{footer}</footer>}
      </div>
    </div>
  );
}

export function Notice({
  error,
  loading,
  refresh,
}: {
  error?: string;
  loading?: boolean;
  refresh?: () => void;
}) {
  if (error) {
    return (
      <div role="alert" className="state err" style={{marginBottom: 14}}>
        <span style={{flex: 1}}>{error}</span>
        {refresh && (
          <button type="button" className="xs" onClick={() => refresh()}>
            重试
          </button>
        )}
      </div>
    );
  }
  if (loading) {
    return (
      <div role="status" className="empty">
        <div className="big">加载中…</div>
      </div>
    );
  }
  return null;
}

export function CopyText({
  text,
  label = '复制',
  className = 'xs',
}: {
  text: string;
  label?: string;
  className?: string;
}) {
  const [result, set] = useState('');
  return (
    <button
      type="button"
      className={className}
      onClick={async () => {
        try {
          await navigator.clipboard.writeText(text);
          set('已复制');
          pushToast('已复制到剪贴板', 'ok');
          window.setTimeout(() => set(''), 1800);
        } catch {
          set('请手动复制');
        }
      }}
    >
      {result || label}
    </button>
  );
}

export function Fields({rows}: {rows: Array<[string, ReactNode]>}) {
  return (
    <dl className="kv-list">
      {rows.map(([k, v]) => (
        <div key={k} className="kv-row">
          <dt>{k}</dt>
          <dd>{v}</dd>
        </div>
      ))}
    </dl>
  );
}

interface ToastItem {
  id: number;
  text: string;
  kind: 'info' | 'ok' | 'err';
}

let toastSeq = 0;

export function pushToast(text: string, kind: 'info' | 'ok' | 'err' = 'info') {
  window.dispatchEvent(new CustomEvent('mesh:toast', {detail: {text, kind}}));
}

export function ToastHost() {
  const [items, setItems] = useState<ToastItem[]>([]);

  useEffect(() => {
    function onToast(e: Event) {
      const detail = (e as CustomEvent<{text: string; kind?: 'info' | 'ok' | 'err'}>).detail;
      if (!detail?.text) return;
      const id = ++toastSeq;
      setItems((prev) => [...prev.slice(-3), {id, text: detail.text, kind: detail.kind ?? 'info'}]);
      window.setTimeout(() => {
        setItems((prev) => prev.filter((item) => item.id !== id));
      }, 2800);
    }
    window.addEventListener('mesh:toast', onToast);
    return () => window.removeEventListener('mesh:toast', onToast);
  }, []);

  if (!items.length) return null;
  return (
    <div id="toasts" aria-live="polite">
      {items.map((item) => (
        <div
          key={item.id}
          className={item.kind === 'ok' ? 'tst ok' : item.kind === 'err' ? 'tst err' : 'tst'}
        >
          {item.text}
        </div>
      ))}
    </div>
  );
}
