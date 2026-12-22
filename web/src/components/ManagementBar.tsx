import {useEffect, useRef, useState, type PointerEvent} from 'react';
import {CirclePlus, Globe, Menu, Moon, Monitor, Search, Sun, User, X, Pin, Move} from 'lucide-react';
import {pages, type NavItem} from '@/lib/pages';
import {center} from '@/api/center';
import {useTheme} from '@/lib/theme';
import {Sheet, useResource} from './shared';

function PageLinks({page, close, search}: {page: NavItem; close: () => void; search?: string}) {
  const matches = pages.filter(p => !search || `${p.label} ${p.id} ${p.description}`.toLowerCase().includes(search.trim().toLowerCase()));
  return <nav className="page-links" aria-label="页面导航">
    {matches.map(item => <div key={item.id}>
      {!search && item.group && <div className="nav-group">{item.group}</div>}
      <a href={`#${item.id}`} onClick={close} aria-current={item === page ? 'page' : undefined}>
        <item.icon size={17} />{item.label}
      </a>
    </div>)}
    {!matches.length && <p className="hint">没有匹配的页面</p>}
  </nav>;
}

export function ManagementBar({page, logout, add}: {page: NavItem; logout: () => Promise<void>; add: () => void}) {
  const [panel, setPanel] = useState<'search' | 'profile' | 'logout' | null>(null);
  const [query, search] = useState('');
  const drawer = useRef<HTMLDialogElement>(null);
  const theme = useTheme();
  const ThemeIcon = {light: Sun, dark: Moon, system: Monitor}[theme.mode];
  const [pinned, pin] = useState(() => {
    try { return localStorage.getItem('mesh.dock.pinned') === 'true'; } catch { return false; }
  });
  const dock = useRef<HTMLElement>(null);
  const drag = useRef<{x:number; y:number; left:number; top:number; moved:boolean} | null>(null);
  function startDrag(event: PointerEvent<HTMLElement>) {
    drag.current = null;
    if (pinned || event.button !== 0 || !event.isPrimary) return;
    const rect = event.currentTarget.getBoundingClientRect();
    drag.current = {x:event.clientX, y:event.clientY, left:rect.left + rect.width / 2, top:rect.top, moved:false};
  }
  function moveDock(event: PointerEvent<HTMLElement>) {
    const start = drag.current;
    if (!start || !event.buttons || !event.isPrimary) return;
    const dx = event.clientX - start.x, dy = event.clientY - start.y;
    if (!start.moved && Math.hypot(dx, dy) < 7) return;
    const bar = event.currentTarget;
    bar.setPointerCapture(event.pointerId);
    start.moved = true;
    const margin = Math.min(innerWidth / 2, 350);
    bar.style.left = `${Math.min(innerWidth-margin, Math.max(margin, start.left+dx))}px`;
    bar.style.top = `${Math.min(innerHeight-80, Math.max(66, start.top+dy))}px`;
  }
  useEffect(() => {
    function reset() { dock.current?.removeAttribute('style'); drag.current = null; }
    if (pinned) reset();
    window.addEventListener('resize', reset);
    return () => window.removeEventListener('resize', reset);
  }, [pinned]);
  function close() {
    drawer.current?.close();
    setPanel(null);
    search('');
  }
  useEffect(() => {
    const media = matchMedia('(max-width: 960px), (orientation: portrait)');
    const collapse = () => drawer.current?.close();
    function shortcut(e: KeyboardEvent) {
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'k' && !document.querySelector('.veil, dialog[open]')) {
        e.preventDefault();
        setPanel('search');
      }
    }
    window.addEventListener('keydown', shortcut);
    window.addEventListener('hashchange', close);
    media.addEventListener('change', collapse);
    return () => {
      window.removeEventListener('keydown', shortcut);
      window.removeEventListener('hashchange', close);
      media.removeEventListener('change', collapse);
    };
  }, []);
  const profile = () => {close(); setPanel('profile');};

  return <>
    <div className="tools">
      <button className="nav-btn" aria-label="打开导航" aria-controls="navDrawer" onClick={() => drawer.current?.showModal()}><Menu size={18} /></button>
      <button className="quick-search" onClick={() => setPanel('search')} aria-label="搜索页面"><Search size={15} /><span>搜索页面</span><kbd>Ctrl K</kbd></button>
      <button className="icon" aria-label="切换主题" title={`当前主题：${theme.label}`} onClick={theme.cycle}><ThemeIcon size={16} /></button>
      <span className="region"><Globe size={14} />国内版</span>
    </div>
    <nav className="dock" aria-label="主导航" ref={dock} data-pinned={pinned}
      onPointerDown={startDrag} onPointerMove={moveDock} onPointerCancel={() => {drag.current = null;}}
      onDragStart={e => e.preventDefault()}
      onClickCapture={e => {
        if (drag.current?.moved && e.detail) {e.preventDefault(); e.stopPropagation();}
        drag.current = null;
      }}>
      {pages.map(item => <a key={item.id} href={`#${item.id}`} aria-label={item.label}
        className={item.group && item !== pages[0] ? 'separated' : ''} aria-current={page === item ? 'page' : undefined}>
        <item.icon />
      </a>)}
      <button aria-label="添加账号" onClick={add}><CirclePlus /></button>
      <button aria-label="个人中心" onClick={profile}><User /></button>
    </nav>
    <dialog ref={drawer} id="navDrawer" onClick={e => {if (e.target === e.currentTarget) close();}} aria-label="主导航">
      <div className="drawer-body">
        <div className="inline"><strong>WorkBuddy Mesh</strong><button className="icon ghost" aria-label="关闭导航" onClick={close}><X size={18} /></button></div>
        <PageLinks page={page} close={close} />
        <button onClick={() => {close(); add();}}><CirclePlus size={16} />添加账号</button>
        <button onClick={profile}><User size={16} />个人中心</button>
      </div>
    </dialog>
    {panel === 'search' && <Sheet title="搜索页面" close={close} size="sm">
      <input autoFocus type="search" placeholder="输入页面名称或功能" value={query} onChange={e => search(e.target.value)}
        onKeyDown={e => {if (e.key === 'Enter' && !e.nativeEvent.isComposing) e.currentTarget.parentElement?.querySelector('a')?.click();}} />
      <PageLinks page={page} close={close} search={query} />
    </Sheet>}
    {panel === 'profile' && <Sheet title="WorkBuddy Mesh" description="调度中心 · 国内版" close={close} size="sm">
      <ProfileStatus />
      <button className="dock-mode" onClick={() => {
        pin(!pinned);
        try { localStorage.setItem('mesh.dock.pinned', String(!pinned)); } catch { /* optional */ }
      }}>{pinned ? <Move size={16} /> : <Pin size={16} />}{pinned ? '允许拖动底栏' : '固定到底部居中'}</button>
      <button onClick={theme.cycle}><ThemeIcon size={16} />主题：{theme.label}</button>
      {center.gatewayManaged() ? <span>由一门管理登录</span> : <button className="danger" onClick={() => setPanel('logout')}>退出登录</button>}
    </Sheet>}
    {panel === 'logout' && <Sheet title="退出登录？" close={close} size="sm" footer={<>
      <button onClick={close}>取消</button><button className="danger" onClick={() => void logout()}>确认退出</button>
    </>}><p>退出后需重新登录控制台。</p></Sheet>}
  </>;
}

function ProfileStatus() {
  const status = useResource(center.overview);
  return <p>{status.error ? '中控异常' : status.data ? `在线节点 ${status.data.onlineNodes} · 可用账号 ${status.data.readyAccounts}` : '连接中…'}</p>;
}
