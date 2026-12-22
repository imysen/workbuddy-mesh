import {ChartColumn, Users, Server, TrendingUp, Boxes, KeyRound, ScrollText, ShieldCheck, Settings, type LucideIcon} from 'lucide-react';

export interface NavItem {
  id: PageId;
  label: string;
  icon: LucideIcon;
  description: string;
  group?: string;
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
  {id: 'overview', label: '总览', icon: ChartColumn, group: '工作台', description: '节点与账号健康、积分走势和模型限流'},
  {id: 'accounts', label: '账号池', icon: Users, group: '资源管理', description: '管理国内版账号、授权状态和积分余额'},
  {id: 'nodes', label: '节点管理', icon: Server, description: '接入 Worker，查看节点状态和管理 SSH 连接'},
  {id: 'keys', label: '密钥管理', icon: KeyRound, description: '管理 API 密钥和可调用的模型'},
  {id: 'models', label: '模型列表', icon: Boxes, description: '查询上游模型目录和可用账号'},
  {id: 'usage', label: '用量', icon: TrendingUp, group: '调用与用量', description: '请求次数、Token 用量与积分消耗'},
  {id: 'logs', label: '请求日志', icon: ScrollText, description: '按时间、密钥、账号、节点和模型查询请求'},
  {id: 'audit', label: '操作审计', icon: ShieldCheck, group: '系统', description: '查看中控管理操作及执行结果'},
  {id: 'config', label: '调度配置', icon: Settings, description: '调度策略、模型与提示词、静态资源和版本管理'},
];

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
