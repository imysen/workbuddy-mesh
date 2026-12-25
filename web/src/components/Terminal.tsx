import {useEffect, useRef, useState, type FormEvent} from 'react';
import {flushSync} from 'react-dom';
import {Terminal} from '@xterm/xterm';
import {FitAddon} from '@xterm/addon-fit';
import '@xterm/xterm/css/xterm.css';
import {center, errorText, type MeshNode} from '@/api/center';
import {Sheet, Notice} from './shared';

const shortcuts = [
  ['Esc', '\x1b'],
  ['Tab', '\t'],
  ['Ctrl+C', '\x03'],
] as const;

const labels = {
  idle: '未连接',
  connecting: '连接中',
  ready: '已连接',
  closed: '已断开',
};

const encoder = new TextEncoder();

export default function Shell({node, close}: {node: MeshNode; close: () => void}) {
  const [status, set] = useState<keyof typeof labels>('idle');
  const [error, fail] = useState('');
  const mount = useRef<HTMLDivElement>(null);
  const generation = useRef(0);
  const dispose = useRef<() => void>(() => {});
  const send = useRef<(s: string) => void>(() => {});

  const ip = node.wireGuardIp;
  const address = `${node.ssh.user}@${ip.includes(':') ? `[${ip}]` : ip}:${node.ssh.port}`;

  useEffect(
    () => () => {
      generation.current++;
      dispose.current();
    },
    [],
  );

  async function connect(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (status !== 'idle') return;
    const password = event.currentTarget.elements.namedItem('password') as HTMLInputElement;
    const request = center.terminal(node.nodeId, password.value);
    password.value = '';
    const id = ++generation.current;
    flushSync(() => {
      set('connecting');
      fail('');
    });
    try {
      const socket = await request;
      if (id !== generation.current || !mount.current) {
        socket.close();
        return;
      }
      let ready = false;
      let timeout: number | undefined;
      const term = new Terminal({
        fontFamily: '"Cascadia Mono", "SFMono-Regular", Consolas, monospace',
        fontSize: 13.5,
        scrollback: 3000,
        cursorBlink: true,
        theme: {background: '#101319', foreground: '#e8ebf2', cursor: '#5b7cfa'},
      });
      const fit = new FitAddon();
      const observer = new ResizeObserver(() => fit.fit());
      function stop() {
        ready = false;
        clearTimeout(timeout);
        socket.onmessage = socket.onerror = socket.onclose = null;
        socket.close();
        send.current = () => {};
      }
      dispose.current = () => {
        stop();
        observer.disconnect();
        term.dispose();
      };
      function disconnect(message: string) {
        stop();
        set('closed');
        fail(message);
      }
      function resize() {
        if (ready && socket.readyState === WebSocket.OPEN) {
          socket.send(JSON.stringify({type: 'resize', cols: term.cols, rows: term.rows}));
        }
      }
      send.current = (input) => {
        if (!ready || socket.readyState !== WebSocket.OPEN) return;
        const bytes = encoder.encode(input);
        for (let i = 0; i < bytes.length; i += 4096) socket.send(bytes.subarray(i, i + 4096));
        term.focus();
      };
      term.loadAddon(fit);
      term.open(mount.current);
      term.onData(send.current);
      term.onResize(resize);
      fit.fit();
      observer.observe(mount.current);
      socket.binaryType = 'arraybuffer';
      timeout = window.setTimeout(() => disconnect('终端连接超时，请检查节点的 SSH 服务。'), 30000);
      socket.onmessage = ({data}: MessageEvent<unknown>) => {
        if (data instanceof ArrayBuffer) {
          term.write(new Uint8Array(data));
          return;
        }
        if (typeof data !== 'string') return;
        try {
          const frame = JSON.parse(data);
          if (frame.type === 'ready') {
            clearTimeout(timeout);
            ready = true;
            set('ready');
            resize();
            term.focus();
          } else if (frame.type === 'error') {
            disconnect(typeof frame.message === 'string' ? frame.message : '连接 SSH 时出错。');
          }
        } catch {
          disconnect('收到无法识别的终端状态。');
        }
      };
      socket.onerror = () => disconnect('终端连接失败，请检查中控连接和 SSH 设置。');
      socket.onclose = () => disconnect(ready ? '' : '连接未能建立。');
    } catch (e) {
      if (id === generation.current) {
        reset();
        fail(errorText(e));
      }
    }
  }

  function reset() {
    generation.current++;
    dispose.current();
    dispose.current = () => {};
    fail('');
    set('idle');
  }

  return (
    <Sheet
      title={node.name + ' · SSH 终端'}
      description={address}
      close={close}
      keepEscape={status !== 'idle'}
      size={status === 'idle' ? 'sm' : 'lg'}
    >
      {status === 'idle' ? (
        <form method="post" onSubmit={connect} style={{display: 'flex', flexDirection: 'column', gap: 12}}>
          <label className="fld" style={{marginBottom: 0}}>
            <span className="lb">中控密码或动态码</span>
            <input
              name="password"
              required
              type="password"
              autoComplete="current-password"
              placeholder="验证管理员身份"
            />
          </label>
          <Notice error={error} />
          <div className="acts" style={{justifyContent: 'flex-end'}}>
            <button type="button" onClick={close}>
              取消
            </button>
            <button type="submit" className="primary">
              连接终端
            </button>
          </div>
        </form>
      ) : (
        <>
          <div className="term-box">
            <div ref={mount} className="term-mount" />
          </div>
          <Notice error={error} />
          <div style={{display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap'}}>
            <span role="status" className="hint" style={{marginRight: 'auto', marginTop: 0}}>
              {labels[status]}
            </span>
            {status === 'ready' &&
              shortcuts.map(([label, input]) => (
                <button key={label} type="button" className="xs" onClick={() => send.current(input)}>
                  {label}
                </button>
              ))}
            <button
              type="button"
              className="primary xs"
              onClick={status === 'closed' ? reset : close}
            >
              {status === 'closed' ? '重新连接' : '断开连接'}
            </button>
          </div>
        </>
      )}
    </Sheet>
  );
}
