export function formatTime(input: string) {
  const date = new Date(input);
  if (Number.isNaN(date.getTime())) return '时间未知';
  return date.toLocaleString('zh-CN', { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false });
}

export function duration(seconds: number) {
  if (seconds < 60) return `${seconds} 秒`;
  if (seconds < 3600) return `${Math.floor(seconds / 60)} 分钟`;
  if (seconds < 86400) return `${Math.floor(seconds / 3600)} 小时 ${Math.floor(seconds / 60) % 60} 分`;
  return `${Math.floor(seconds / 86400)} 天 ${Math.floor(seconds / 3600) % 24} 小时`;
}

export function amount(value: string | number | null | undefined) {
  if (value == null) return '未知';
  if (typeof value === 'number') return value.toLocaleString('zh-CN');
  // 积分是十进制字符串。逐组排版，避免转成浮点数后丢失原始精度。
  const [whole, fraction] = value.split('.');
  return (whole ?? '').replace(/\B(?=(\d{3})+(?!\d))/g, ',') + (fraction ? '.' + fraction : '');
}

export function timestamp(input: string | null | undefined) {
  if (!input) return '未知';
  const date = new Date(input);
  if (!Number.isFinite(date.valueOf())) return '时间未知';
  return date.toLocaleString('zh-CN', { year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false });
}

export function hashParam(key: string) {
  return new URLSearchParams(location.hash.split('?')[1]).get(key) ?? '';
}
