import {Fragment, useEffect, useRef, useState, type PointerEvent} from 'react';
import {CirclePlus, Globe, Menu, Moon, Monitor, Search, Sun, User, X, Pin, Move} from 'lucide-react';
import {AnimatePresence, motion, useMotionValue, useReducedMotion, useSpring, useTransform, type MotionValue} from 'motion/react';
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

// WorkBuddy Manager 2.12.3 desktop dock: all circles track the same pointer.
const dockSpring = {mass: 0.1, stiffness: 150, damping: 12};

function DockLabel({show, text}: {show: boolean; text: string}) {
  const reduced = useReducedMotion();
  return <AnimatePresence>
    {show && <motion.span className="dock-label" aria-hidden="true"
      initial={{opacity: 0, y: reduced ? 0 : 10, x: '-50%'}}
      animate={{opacity: 1, y: 0, x: '-50%'}}
      exit={{opacity: 0, y: reduced ? 0 : 2, x: '-50%'}}
      transition={reduced ? {duration: 0} : undefined}>
      {text}
    </motion.span>}
  </AnimatePresence>;
}

type DockItemProps = {
  mouseX: MotionValue<number>;
  label: string;
  icon: NavItem['icon'];
  href?: string;
  current?: boolean;
  onClick?: () => void;
};

function DockItem({mouseX, label, icon: Icon, href, current, onClick}: DockItemProps) {
  const circle = useRef<HTMLSpanElement>(null);
  const [hovered, hover] = useState(false);
  const [focused, focus] = useState(false);
  const distance = useTransform(mouseX, x => {
    const box = circle.current?.getBoundingClientRect();
    return box ? x - box.left - box.width / 2 : Infinity;
  });
  const size = useSpring(useTransform(distance, [-150, 0, 150], [40, 70, 40]), dockSpring);
  const iconSize = useSpring(useTransform(distance, [-150, 0, 150], [20, 35, 20]), dockSpring);
  const content = <motion.span ref={circle} className="dock-circle" style={{width: size, height: size}}
    onMouseEnter={() => hover(true)} onMouseLeave={() => hover(false)}>
    <DockLabel show={hovered || focused} text={label} />
    <motion.span className="dock-glyph" style={{width: iconSize, height: iconSize}}><Icon size={16} /></motion.span>
  </motion.span>;
  const props = {
    'aria-label': label,
    onFocus: (e: React.FocusEvent<HTMLElement>) => focus(e.currentTarget.matches(':focus-visible')),
    onBlur: () => focus(false),
  };
  return href ? <a {...props} href={href} aria-current={current ? 'page' : undefined}>{content}</a>
    : <button {...props} type="button" onClick={onClick}>{content}</button>;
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
  const mouseX = useMotionValue(Infinity);
  const reduced = useReducedMotion();
  const [divider, setDivider] = useState<string | null>(null);
  function resetMotion() {
    mouseX.set(Infinity);
    setDivider(null);
  }
  function followMouse(e: React.MouseEvent<HTMLElement>) {
    mouseX.set(reduced ? Infinity : e.clientX);
    // Measure on pointer movement only: the growing items push the dividers sideways.
    const active = Array.from(e.currentTarget.querySelectorAll<HTMLElement>('[data-dock-group]')).find(el => {
      const rect = el.getBoundingClientRect();
      return e.clientX >= rect.left - 10 && e.clientX <= rect.right + 10;
    });
    setDivider(active?.dataset.dockGroup ?? null);
  }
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
    const margin = Math.min(innerWidth / 2, 380);
    bar.style.left = `${Math.min(innerWidth-margin, Math.max(margin, start.left+dx))}px`;
    bar.style.top = `${Math.min(innerHeight-80, Math.max(66, start.top+dy))}px`;
  }
  useEffect(() => {
    function reset() {
      dock.current?.removeAttribute('style');
      drag.current = null;
      mouseX.set(Infinity);
      setDivider(null);
    }
    if (pinned) reset();
    if (reduced) mouseX.set(Infinity);
    window.addEventListener('resize', reset);
    return () => window.removeEventListener('resize', reset);
  }, [pinned, mouseX, reduced]);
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
      onMouseMove={followMouse} onMouseLeave={resetMotion}
      onPointerDown={startDrag} onPointerMove={moveDock} onPointerCancel={() => {drag.current = null;}}
      onDragStart={e => e.preventDefault()}
      onClickCapture={e => {
        if (drag.current?.moved && e.detail) {e.preventDefault(); e.stopPropagation();}
        drag.current = null;
      }}>
      {pages.map(item => <Fragment key={item.id}>
        {item.group && item !== pages[0] && <span className="dock-divider" data-dock-group={item.id}>
          <DockLabel show={divider === item.id} text={item.group} />
        </span>}
        <DockItem mouseX={mouseX} label={item.label} icon={item.icon} href={`#${item.id}`} current={page === item} />
      </Fragment>)}
      <span className="dock-divider" aria-hidden="true" />
      <DockItem mouseX={mouseX} label="添加账号" icon={CirclePlus} onClick={() => {resetMotion(); add();}} />
      <DockItem mouseX={mouseX} label="个人中心" icon={User} onClick={() => {resetMotion(); profile();}} />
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
      <button className="danger" onClick={() => setPanel('logout')}>退出登录</button>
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
