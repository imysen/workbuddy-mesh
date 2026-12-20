import {lazy, Suspense, useEffect, useState} from 'react';
import {center} from '@/api/center';
import {Notice, useResource} from '@/components/shared';
import {AddAccountDialog} from '@/components/AddAccountDialog';
import {currentPage, pages, type PageId} from '@/lib/pages';
import {useTheme} from '@/lib/theme';

const views: Record<PageId, React.LazyExoticComponent<() => React.JSX.Element>> = {
  overview: lazy(() => import('./Overview')),
  accounts: lazy(() => import('./Accounts')),
  nodes: lazy(() => import('./Nodes')),
  usage: lazy(() => import('./Stats')),
  models: lazy(() => import('./Models')),
  keys: lazy(() => import('./Keys')),
  logs: lazy(() => import('./Logs')),
  audit: lazy(() => import('./Audit')),
  config: lazy(() => import('./Policy')),
};

export default function Console({logout}: {logout: () => Promise<void>}) {
  const [hash, setHash] = useState(location.hash);
  const [drawerOpen, setDrawerOpen] = useState(false);
  const [addOpen, setAddOpen] = useState(false);
  const [confirmLogout, setConfirmLogout] = useState(false);
  const theme = useTheme();
  const status = useResource(center.overview, 30000);

  const page = currentPage(hash);
  const View = views[page.id];

  useEffect(() => {
    function navigate() {
      setHash(location.hash);
      setDrawerOpen(false);
      window.scrollTo(0, 0);
    }
    window.addEventListener('hashchange', navigate);
    return () => window.removeEventListener('hashchange', navigate);
  }, []);

  useEffect(() => {
    document.title = `${page.label} · WorkBuddy Mesh`;
    return () => {
      document.title = 'WorkBuddy Mesh · 控制台';
    };
  }, [page]);

  useEffect(() => {
    if (!drawerOpen) return;
    const button = document.querySelector<HTMLButtonElement>('.nav-btn');
    const close = () => setDrawerOpen(false);
    const escape = (e: KeyboardEvent) => {
      if (e.key === 'Escape') close();
    };
    const mq = matchMedia('(max-width: 960px), (orientation: portrait)');
    mq.addEventListener('change', close);
    window.addEventListener('keydown', escape);
    document.querySelector<HTMLAnchorElement>('#navDrawer a.on')?.focus();
    return () => {
      window.removeEventListener('keydown', escape);
      mq.removeEventListener('change', close);
      button?.focus();
    };
  }, [drawerOpen]);
  const ov = status.data;
  const pulseClass = status.error
    ? 'pulse bad'
    : !ov
      ? 'pulse warn'
      : ov.onlineNodes > 0
        ? 'pulse'
        : 'pulse warn';
  const navStatusText = status.error
    ? '中控异常'
    : !ov
      ? '连接中'
      : `在线 · ${ov.onlineNodes} 节点 / ${ov.readyAccounts} 可用`;
  const subMeta = ov
    ? `在线节点 ${ov.onlineNodes} · 可用账号 ${ov.readyAccounts} · 模型 ${ov.models.length}`
    : '国内版';

  return (
    <div className="shell">
      <nav className={drawerOpen ? 'nav open' : 'nav'} id="navDrawer" aria-label="主导航">
        <button className="nav-btn ghost dismiss" onClick={() => setDrawerOpen(false)}>
          关闭导航 ×
        </button>
        <div className="brand">
          <div className="name">WorkBuddy Mesh</div>
          <div className="sub">调度中心 · 国内版</div>
        </div>
        <ul>
          {pages.map((item) => (
            <li key={item.id}>
              {['overview', 'accounts', 'usage', 'audit'].includes(item.id) && (
                <div className="nav-group">
                  {
                    (
                      {
                        overview: '工作台',
                        accounts: '资源管理',
                        usage: '调用与用量',
                        audit: '系统',
                      } as Record<string, string>
                    )[item.id]
                  }
                </div>
              )}
              <a
                href={`#${item.id}`}
                aria-current={page.id === item.id ? 'page' : undefined}
                className={page.id === item.id ? 'on' : undefined}
                onClick={() => setDrawerOpen(false)}
              >
                {item.icon}
                {item.label}
              </a>
            </li>
          ))}
        </ul>
        <div className="sig">
          <div className="row">
            <span className={pulseClass} />
            <span>{navStatusText}</span>
          </div>
          <div className="sig-actions">
            <span>主题：{theme.label}</span>
            {center.gatewayManaged() ? (
              <span>由一门管理登录</span>
            ) : confirmLogout ? (
              <button
                type="button"
                className="xs danger"
                onClick={() => {
                  setConfirmLogout(false);
                  void logout();
                }}
              >
                确认退出
              </button>
            ) : (
              <button type="button" className="xs ghost" onClick={() => setConfirmLogout(true)}>
                退出
              </button>
            )}
          </div>
        </div>
      </nav>

      <div inert={drawerOpen} className="main">
        <div className="topbar">
          <button
            type="button"
            className="icon ghost nav-btn"
            aria-label="打开导航"
            aria-controls="navDrawer"
            aria-expanded={drawerOpen}
            onClick={() => setDrawerOpen((v) => !v)}
          >
            <svg
              viewBox="0 0 16 16"
              width="16"
              height="16"
              fill="none"
              stroke="currentColor"
              strokeWidth="1.4"
              aria-hidden="true"
            >
              <path d="M2.5 4h11M2.5 8h11M2.5 12h11" />
            </svg>
          </button>
          <h2>{page.label}</h2>
          <span className="sep">/</span>
          <span className="meta">{subMeta}</span>
          <div className="grow" />
          <button
            type="button"
            className="icon ghost"
            title={`切换主题（当前：${theme.label}，依次切换：跟随系统 → 浅色 → 深色）`}
            aria-label="切换主题"
            onClick={theme.cycle}
          >
            <svg
              viewBox="0 0 16 16"
              width="15"
              height="15"
              fill="none"
              stroke="currentColor"
              strokeWidth="1.4"
              aria-hidden="true"
            >
              <path d="M13.2 9.6A5.6 5.6 0 0 1 6.4 2.8a5.6 5.6 0 1 0 6.8 6.8z" />
            </svg>
          </button>
          <button type="button" onClick={() => window.dispatchEvent(new Event('mesh:updated'))}>
            刷新
          </button>
          <button type="button" className="primary" onClick={() => setAddOpen(true)}>
            添加账号
          </button>
        </div>

        <section className="view">
          <Suspense fallback={<Notice loading />}>
            <View key={hash} />
          </Suspense>
        </section>
      </div>

      <div className={drawerOpen ? 'nav-veil on' : 'nav-veil'} onClick={() => setDrawerOpen(false)} />

      {addOpen && <AddAccountDialog close={() => setAddOpen(false)} />}
    </div>
  );
}
