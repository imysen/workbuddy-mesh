import {useState} from 'react';
import {center} from '@/api/center';
import {Notice, useResource} from '@/components/shared';
import {timestamp} from '@/utils';

const actions: Record<string, string> = {
  login: '管理员登录',
  logout: '退出登录',
  'node.remark': '修改节点备注',
  'node.rename': '修改节点名称',
  'node.create': '添加节点',
  'node.enable': '启用节点',
  'node.disable': '停用节点',
  'node.enroll': '登记受管节点',
  'node.pair': '验证并绑定宿主机',
  'node.install.read': '读取原安装命令',
  'node.reissue': '重新生成 WireGuard 配置',
  'node.delete': '删除节点',
  'passkey.setup':'开始绑定通行密钥', 'passkey.enable':'绑定通行密钥', 'passkey.disable':'解除通行密钥', 'passkey.login':'通行密钥登录',
  'totp.setup': '开始绑定验证器', 'totp.enable':'绑定验证器', 'totp.disable':'解除验证器',
  'node.confirm': '确认 Worker 指纹',
  'ssh.configure': '保存 SSH 设置',
  'ssh.ticket': '申请终端连接',
  'ssh.open': '建立 SSH 会话',
  'ssh.close': '关闭 SSH 会话',
  'authorization.start': '发起账号授权',
  'authorization.authorized': '授权完成',
  'account.label': '编辑账号备注',
  'account.claim': '确认账号归属',
  'authorization.cancel': '取消扫码',
  'worker.start': '节点启动',
  'account.purge.request': '发起账号清除',
  'account.remove': '移除账号',
  'node.retire': '废弃节点',
  'account.enable': '启用账号',
  'account.disable': '停用账号',
  'requests.update': '修改模型与提示词配置',
  'settings.cdn': '修改前端 CDN',
  'policy.update': '更新调度策略',
  'key.create': '签发密钥',
  'key.revoke': '撤销密钥',
  'execution.settle': '补录费用',
};

export default function Audit() {
  const s = useResource(center.audit);
  const [q, set] = useState('');

  const rows = (s.data ?? []).filter((e) => {
    const label = actions[e.action] ?? e.action;
    const result = e.result === 'success' ? '成功' : e.result === 'failure' ? '失败' : e.result;
    return [label, e.action, e.nodeId || '中控', result].some((x) =>
      x.toLowerCase().includes(q.trim().toLowerCase()),
    );
  });

  return (
    <div>
      <Notice {...s} loading={s.loading && !s.data} />

      <div className="box">
        <header>
          <h3>
            操作审计
            <span className="hint">管理员登录、账号授权、节点与 SSH 终端操作记录</span>
          </h3>
          <span className="grow" />
          <span className="note">共 {rows.length} 条</span>
          <button
            type="button"
            className="xs"
            disabled={s.loading}
            onClick={() => s.refresh()}
          >
            刷新
          </button>
        </header>

        <div className="fbar">
          <input
            type="search"
            aria-label="搜索操作、节点或结果"
            value={q}
            onChange={(e) => set(e.target.value)}
            placeholder="搜索操作、节点或结果"
          />
          <span className="grow" />
          {q && (
            <button type="button" className="xs ghost" onClick={() => set('')}>
              重置
            </button>
          )}
        </div>

        {s.data &&
          (rows.length ? (
            <div className="tbl-wrap">
              <table className="acc zebra">
                <thead>
                  <tr>
                    <th>发生时间</th>
                    <th>操作</th>
                    <th>节点标识</th>
                    <th>结果</th>
                  </tr>
                </thead>
                <tbody>
                  {rows.map((e, i) => {
                    const label = actions[e.action] ?? e.action;
                    const result =
                      e.result === 'success' ? '成功' : e.result === 'failure' ? '失败' : e.result;
                    return (
                      <tr key={`${e.time}-${i}`}>
                        <td className="num" data-l="时间">
                          {timestamp(e.time)}
                        </td>
                        <td data-l="操作">
                          <span style={{fontWeight: 550}}>{label}</span>
                          <span
                            className="hint"
                            style={{display: 'inline', marginLeft: 8, fontFamily: 'var(--mono)'}}
                          >
                            {e.action}
                          </span>
                        </td>
                        <td className="num" data-l="节点">
                          {e.nodeId || '中控'}
                        </td>
                        <td data-l="结果">
                          <span
                            className={
                              e.result === 'success'
                                ? 'tag ok'
                                : e.result === 'failure'
                                  ? 'tag bad'
                                  : 'tag mute'
                            }
                          >
                            {result}
                          </span>
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          ) : (
            <div className="empty">
              <div className="big">{q ? '没有匹配的记录' : '暂无审计记录'}</div>
            </div>
          ))}
      </div>
    </div>
  );
}
