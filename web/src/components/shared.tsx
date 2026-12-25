import {pages, type PageId} from '@/lib/pages';
import {Check, Copy, type LucideIcon} from 'lucide-react';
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
      if (e.key === 'Escape' && !e.defaultPrevented && !document.querySelector('.choice-menu') && !busy && !keepEscape) {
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

// HTTP LAN pages and embedded consoles may not expose the async clipboard.
async function copyText(text: string, button: HTMLButtonElement) {
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch { /* Try the selection-based path while the button still has user activation. */ }
  if (!button.isConnected) return false;
  const field = document.createElement('textarea');
  field.value = text;
  field.readOnly = true;
  field.className = 'copy-buffer';
  const previous = document.activeElement;
  const selection = window.getSelection();
  const range = selection?.rangeCount ? selection.getRangeAt(0).cloneRange() : null;
  (button.closest('[role="dialog"]') ?? document.body).append(field);
  try {
    field.focus({preventScroll: true});
    field.select();
    field.setSelectionRange(0, text.length);
    return document.execCommand('copy');
  } catch {
    return false;
  } finally {
    field.remove();
    if (previous instanceof HTMLElement) previous.focus({preventScroll: true});
    if (range && selection) {
      selection.removeAllRanges();
      selection.addRange(range);
    }
  }
}

export function CopyText({text, label = '复制', className = 'xs'}: {
  text: string; label?: string; className?: string;
}) {
  const [result, set] = useState<'ready' | 'ok' | 'blocked'>('ready');
  const timer = useRef<number | undefined>(undefined);
  const fallback = useRef<HTMLTextAreaElement>(null);
  useEffect(() => {
    set('ready');
    return () => window.clearTimeout(timer.current);
  }, [text]);
  async function copy(button: HTMLButtonElement) {
    window.clearTimeout(timer.current);
    const ok = await copyText(text, button);
    if (!button.isConnected) return;
    if (ok) {
      set('ok');
      pushToast('已复制到剪贴板', 'ok');
      timer.current = window.setTimeout(() => set('ready'), 1800);
    } else {
      set('blocked');
      window.requestAnimationFrame(() => {
        fallback.current?.focus();
        fallback.current?.select();
      });
    }
  }
  return (
    <>
      <button type="button" className={className} onClick={(e) => void copy(e.currentTarget)}>
        {result === 'ok' ? <Check size={15} /> : <Copy size={15} />}
        {result === 'ok' ? '已复制' : label}
      </button>
      {result === 'blocked' && (
        <div className="copy-blocked" role="alert">
          浏览器阻止了复制，可重试或复制下方已选中的内容。
          <textarea aria-label="待复制原文" ref={fallback} value={text} readOnly onFocus={e => e.target.select()} />
        </div>
      )}
    </>
  );
}

export function PageHeader({id, children}: {id:PageId; children?:ReactNode}) {
  const page = pages.find(item => item.id === id)!;
  return <header className="page-heading">
    <div><h1>{page.label}</h1><p>{page.description}</p></div>
    {children && <div className="acts">{children}</div>}
  </header>;
}

export function StatCard({label, value, icon: Icon, tone = '', href, hint}: {
  label: ReactNode; value: ReactNode; icon: LucideIcon; tone?: string; href?: string; hint?: ReactNode;
}) {
  const Tag = href ? 'a' : 'div';
  return (
    <Tag href={href} className={`stat ${tone}`}>
      <div className="k">{label}<span><Icon size={14} /></span></div>
      <div className="v" title={String(value)}>{value}</div>
      {hint && <div className="s">{hint}</div>}
    </Tag>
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
