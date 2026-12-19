import type {ReactNode} from 'react';

export interface NavItem {
  id: PageId;
  label: string;
  icon: ReactNode;
}

export type PageId =
  | 'overview'
  | 'accounts'
  | 'nodes'
  | 'usage'
  | 'models'
  | 'keys'
  | 'logs'
  | 'audit'
  | 'config';

export const pages: readonly NavItem[] = [
  {
    id: 'overview',
    label: '总览',
    icon: (
      <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.4" aria-hidden="true">
        <path d="M2 2h5v6H2zM10 2h4v3h-4zM2 11h5v3H2zM10 8h4v6h-4z" />
      </svg>
    ),
  },
  {
    id: 'accounts',
    label: '账号池',
    icon: (
      <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.4" aria-hidden="true">
        <circle cx="8" cy="5.5" r="2.6" />
        <path d="M2.8 13.5c.6-2.6 2.7-4 5.2-4s4.6 1.4 5.2 4" />
      </svg>
    ),
  },
  {
    id: 'nodes',
    label: '节点管理',
    icon: (
      <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.4" aria-hidden="true">
        <rect x="2.2" y="2.4" width="11.6" height="4.2" rx="1.2" />
        <rect x="2.2" y="9.4" width="11.6" height="4.2" rx="1.2" />
        <circle cx="4.8" cy="4.5" r=".7" fill="currentColor" stroke="none" />
        <circle cx="4.8" cy="11.5" r=".7" fill="currentColor" stroke="none" />
      </svg>
    ),
  },
  {
    id: 'usage',
    label: '用量',
    icon: (
      <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.4" aria-hidden="true">
        <path d="M2 13.5h12" />
        <path d="M4.5 13.5V8.2M8 13.5V3.5M11.5 13.5v-3" />
      </svg>
    ),
  },
  {
    id: 'models',
    label: '模型列表',
    icon: (
      <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.4" aria-hidden="true">
        <path d="M8 1.8 14 5v6L8 14.2 2 11V5z" />
        <path d="M2 5l6 3.2L14 5M8 8.2v6" />
      </svg>
    ),
  },
  {
    id: 'keys',
    label: '密钥管理',
    icon: (
      <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.4" aria-hidden="true">
        <circle cx="5.6" cy="7.6" r="2.8" />
        <path d="M8 9.2 13.6 13.6M11.2 11.7l1.5-1.5M9.8 10.5l1.3-1.3" />
      </svg>
    ),
  },
  {
    id: 'logs',
    label: '请求日志',
    icon: (
      <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.4" aria-hidden="true">
        <path d="M2.5 3.5h11M2.5 8h11M2.5 12.5h7" />
      </svg>
    ),
  },
  {
    id: 'audit',
    label: '操作审计',
    icon: (
      <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.4" aria-hidden="true">
        <path d="M8 2 13 4v4.2c0 2.9-2.1 5-5 5.8-2.9-.8-5-2.9-5-5.8V4z" />
        <path d="m5.8 8.2 1.5 1.5 3-3.2" />
      </svg>
    ),
  },
  {
    id: 'config',
    label: '调度配置',
    icon: (
      <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.4" aria-hidden="true">
        <circle cx="8" cy="8" r="2.2" />
        <path d="M8 1.6v1.9M8 12.5v1.9M1.6 8h1.9M12.5 8h1.9M3.5 3.5l1.3 1.3M11.2 11.2l1.3 1.3M12.5 3.5l-1.3 1.3M4.8 11.2l-1.3 1.3" />
      </svg>
    ),
  },
] as const;

const ALIASES: Record<string, PageId> = {
  overview: 'overview',
  accounts: 'accounts',
  nodes: 'nodes',
  usage: 'usage',
  stats: 'usage',
  models: 'models',
  keys: 'keys',
  logs: 'logs',
  executions: 'logs',
  audit: 'audit',
  config: 'config',
  policy: 'config',
};

export function currentPage(hash: string): NavItem {
  const key = (hash.split('?')[0] ?? '').replace(/^#/, '');
  const id = ALIASES[key] ?? 'overview';
  return pages.find((p) => p.id === id) ?? pages[0]!;
}
