import {useState} from 'react';
import {Plus, Trash2} from 'lucide-react';
import {center} from '@/api/center';
import type {Policy, Price} from '@/api/contracts';
import {useResource} from '@/components/shared';
import {Group} from './SettingsGroup';

const builtins: Record<string, Price> = {
  'deepseek-flash': {peak: {hit: 0.04, miss: 2, output: 8}, offPeak: {hit: 0.02, miss: 1, output: 4}},
  'deepseek-v4-pro': {peak: {hit: 0.3, miss: 9, output: 27}, offPeak: {hit: 0.15, miss: 4.5, output: 13.5}},
};
function parsePrices(text: string): Record<string, Price> | null {
  try {
    const data = JSON.parse(text);
    if (!data || typeof data !== 'object' || Array.isArray(data) || Object.keys(data).length > 256) return null;
    for (const [name, price] of Object.entries(data as Record<string, Price>)) {
      if (!name.trim() || Object.keys(price).length !== 2) return null;
      for (const rate of [price.peak, price.offPeak]) {
        if (
          Object.keys(rate).length !== 3 ||
          ![rate.hit, rate.miss, rate.output].every((x) => Number.isFinite(x) && x >= 0 && x <= 1000000)
        )
          return null;
      }
    }
    return data;
  } catch {
    return null;
  }
}
export function Mapping({
  settings,
  locked,
  commit,
}: {
  settings: Policy;
  locked: boolean;
  commit: (s: Policy, done: (s: Policy) => void) => void;
}) {
  const config = settings.advanced!;
  const [rows, set] = useState(() => Object.entries(config.aliases));
  const [json, edit] = useState(() => JSON.stringify(config.prices, null, 2));
  const changed = json !== JSON.stringify(config.prices, null, 2);
  const prices = parsePrices(json);
  const {data} = useResource(center.overview, 0);
  const pairs = rows.map(([a, b]) => [a.trim(), b.trim()] as const);
  const keys = new Set(pairs.map(([a]) => a));
  const invalid =
    keys.size !== rows.length ||
    pairs.some(([a, b]) => !a || !b || keys.has(b) || b.includes('*') || (a !== '*' && a.includes('*')));
  const dirty =
    rows.length !== Object.keys(config.aliases).length ||
    rows.some(([a, b]) => config.aliases[a] !== b) ||
    invalid;
  function patch(i: number, a: string, b: string) {
    set(rows.map((row, k) => (i === k ? [a, b] : row)));
  }
  return (
    <div className="cfg-stack">
      <Group
        title="模型别名"
        note="客户端使用别名，请求会转到对应的目标模型。密钥须有目标模型权限。"
        dirty={dirty}
        invalid={invalid}
        disabled={locked}
        onReset={() => set(Object.entries(config.aliases))}
        onSave={() => {
          if (invalid) return;
          const aliases = Object.fromEntries(pairs);
          commit({...settings, advanced: {...config, aliases}}, () => set(Object.entries(aliases)));
        }}
      >
        <datalist id="actual-models">
          {data?.models.map((m) => (
            <option key={m} value={m} />
          ))}
        </datalist>
        {rows.map(([a, b], i) => (
          <div className="cfg-pair" key={i}>
            <input
              aria-label={`别名 ${i + 1}`}
              required
              maxLength={160}
              value={a}
              placeholder="客户端模型名或 *"
              onChange={(e) => patch(i, e.target.value, b)}
            />
            <span>→</span>
            <input
              aria-label={`目标模型 ${i + 1}`}
              required
              maxLength={160}
              value={b}
              list="actual-models"
              placeholder="选择或输入上游模型"
              onChange={(e) => patch(i, a, e.target.value)}
            />
            <button
              type="button"
              className="ghost"
              aria-label={`移除映射 ${i + 1}`}
              onClick={() => set(rows.filter((_, j) => j !== i))}
            >
              <Trash2 size={16} />
            </button>
          </div>
        ))}
        {dirty && invalid && <p role="alert">请填全模型名。别名不得重复，不支持链式或循环映射。</p>}
        <div className="cfg-row">
          <span>
            兜底模型<small>用 * 匹配没有显式别名且不在密钥直连列表中的名称。黑名单始终生效。</small>
          </span>
          <button type="button" disabled={rows.length >= 256} onClick={() => set([...rows, ['', '']])}>
            <Plus size={15} />
            添加映射
          </button>
        </div>
      </Group>
      <Group
        title="计费价目"
        note="人民币 / 百万 Token。仅用于日志估算，不修改实际积分或历史价格。"
        dirty={changed}
        invalid={!prices}
        disabled={locked}
        onReset={() => edit(JSON.stringify(config.prices, null, 2))}
        onSave={() => {
          if (prices)
            commit({...settings, advanced: {...config, prices}}, (updated) =>
              edit(JSON.stringify(updated.advanced!.prices, null, 2)),
            );
        }}
      >
        <div className="cfg-prices">
          <div>
            <b>模型</b>
            <b>时段</b>
            <b>缓存命中</b>
            <b>未命中</b>
            <b>输出</b>
          </div>
          {Object.entries({...builtins, ...config.prices}).flatMap(([model, price]) =>
            [price.peak, price.offPeak].map((rate, i) => (
              <div key={model + i}>
                <span>
                  {model}
                  {Object.hasOwn(config.prices, model) ? ' · 自定义' : ''}
                </span>
                <span>{i ? '空闲' : '高峰'}</span>
                <span>{rate.hit}</span>
                <span>{rate.miss}</span>
                <span>{rate.output}</span>
              </div>
            )),
          )}
        </div>
        <p>
          内置参考：Manager v2.12.3，2026-09-01 起。北京时间工作日 09:00–12:00、14:00–18:00 为高峰，排除已收录的
          2026 年节假日。未上报缓存量时按未命中估算。
        </p>
        <div className="cfg-row">
          <span>
            自定义价目 JSON
            <small>按实际模型名覆盖。peak 为高峰，offPeak 为空闲，依次填写命中、未命中和输出单价。</small>
          </span>
          <button
            type="button"
            disabled={!prices}
            onClick={() => edit(JSON.stringify({...builtins, ...prices}, null, 2))}
          >
            填入内置价目
          </button>
          <button type="button" onClick={() => edit('{}')}>
            恢复内置
          </button>
        </div>
        <textarea
          aria-label="自定义价目 JSON"
          value={json}
          rows={Math.min(18, Math.max(4, json.split('\n').length))}
          spellCheck={false}
          onChange={(e) => edit(e.target.value)}
        />
        {!prices && (
          <p role="alert">
            请检查 JSON。每个模型需包含 peak 和 offPeak，每档有 hit、miss、output 三个非负单价。
          </p>
        )}
      </Group>
    </div>
  );
}
