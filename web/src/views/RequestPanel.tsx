import {RotateCcw,Save} from 'lucide-react';
import {Choice} from '@/components/Choice';
import {useState} from 'react';
import {ApiError, center, type RequestPolicy} from '@/api/center';
import {Notice, pushToast, useAction, useResource} from '@/components/shared';

const defaultIdentity = 'You are CodeBuddy Code.';

function formData(value: RequestPolicy) {
  return {...value, blockedModels: value.blockedModels.join(', ')};
}

export function RequestPanel() {
  const [saved, save] = useState<RequestPolicy>();
  const [draft, set] = useState<ReturnType<typeof formData>>();
  const [conflict, block] = useState(false);
  const a = useAction();
  const load = useResource(async () => {
    const current = await center.requestPolicy();
    save(current);
    set(formData(current));
    block(false);
    a.clear();
    return current;
  }, 0);
  if (!draft || !saved) return <Notice {...load} />;
  const dirty = JSON.stringify(draft) !== JSON.stringify(formData(saved));
  const locked = load.loading || a.busy || conflict;
  const size = new TextEncoder().encode(draft.prompt).length;
  const custom = draft.mode !== 'passthrough';
  const identity = draft.mode !== 'replace' && draft.replaceIdentity;

  return (
    <form className="cfg-group request-panel" onSubmit={(e) => {
      e.preventDefault();
      if (locked || !dirty) return;
      void a.run(async () => {
        try {
          const updated = await center.saveRequestPolicy({
            ...draft,
            blockedModels: draft.blockedModels.split(/[,，\n]/).map((s) => s.trim()).filter(Boolean),
          });
          save(updated);
          set(formData(updated));
          pushToast('请求配置已保存，对新请求生效', 'ok');
        } catch (err) {
          if (err instanceof ApiError && err.status === 409) block(true);
          else throw err;
        }
      });
    }}>
      <header><div><h3>系统提示词</h3><p>适用于所有密钥的 Chat Completions 和 Responses 请求。</p></div>
        {dirty && <button type="button" disabled={locked} onClick={() => {set(formData(saved)); a.clear();}}><RotateCcw size={14}/>撤销</button>}
        <button className={dirty?'primary':''} aria-label="保存请求配置" disabled={locked || !dirty || size > 16384 || (custom && !draft.prompt.trim()) || (identity && !draft.identity.trim())}>
          <Save size={14}/>保存
        </button>
      </header>
      <div className="cfg-request">
        <fieldset disabled={locked} style={{border: 'none', minWidth: 0}}>
          <div className="cfg-request-rows">
            <label className="fld">
              <span className="lb">系统提示词模式</span>
              <Choice aria-label="系统提示词模式" value={draft.mode}
                onValueChange={selectedValue => set({...draft, mode: selectedValue as RequestPolicy['mode']})}>
                <option value="passthrough">透传 · 保留客户端提示词</option>
                <option value="append">追加 · 在开头的指令之后补充</option>
                <option value="replace">替换 · 使用中控提示词</option>
              </Choice>
              <span className="hint">替换仅覆盖 system 和 instructions，保留 developer 指令。</span>
            </label>
            <label className="fld">
              <span className="lb">历史裁剪轮数</span>
              <input type="number" aria-label="历史裁剪轮数" required min={0} max={1000}
                value={Number.isNaN(draft.historyTurns) ? '' : draft.historyTurns}
                onChange={(e) => set({...draft, historyTurns: e.target.valueAsNumber})} />
              <span className="hint">0 不裁剪。按用户消息计轮，包含当前轮，保留所有系统和开发者指令。</span>
            </label>
          </div>
          {custom && <>
            <label className="fld">
              <span className="lb">中控系统提示词 · {size} / 16384 字节</span>
              <textarea aria-label="中控系统提示词" rows={6} required value={draft.prompt}
                placeholder="例如：请优先使用简体中文，代码示例附上必要注释。"
                onChange={(e) => set({...draft, prompt: e.target.value})} />
            </label>
            <label className="fld">
              <span className="lb">从本机导入文本（可选）</span>
              <input type="file" accept=".txt,.md,text/plain,text/markdown" onChange={(e) => {
                const file = e.target.files?.[0];
                e.target.value = '';
                if (!file) return;
                void a.run(async () => {
                  if (file.size > 16384) throw new Error('文件超过 16 KiB');
                  const prompt = await file.text();
                  if (/[\u0000\uFFFD]/.test(prompt)) throw new Error('请使用 UTF-8 纯文本文件');
                  set({...draft, prompt});
                });
              }} />
              <span className="hint">导入只更新草稿。保存后提示词存入中控，并随请求发往上游。</span>
            </label>
          </>}
          {draft.mode !== 'replace' && <label className="cfg-row switch">
            <span className="lb">替换第一条系统消息的身份首句</span>
            <input type="checkbox" checked={draft.replaceIdentity} onChange={(e) => {
              const enabled = e.target.checked;
              set({
                ...draft,
                replaceIdentity: enabled,
                identity: enabled && !draft.identity.trim() ? defaultIdentity : draft.identity,
              });
            }} />
          </label>}
          {identity && <label className="fld">
            <span className="lb">新身份首句</span>
            <input aria-label="新身份首句" required value={draft.identity} placeholder={defaultIdentity}
              onChange={(e) => set({...draft, identity: e.target.value})} />
            <span className="hint">仅匹配以 You are 开头的首句，其余内容保留。</span>
          </label>}
          <label className="cfg-row switch">
            <span className="lb">出站消息脱敏<span className="hint">移除对话消息的 name 字段，保留工具名和调用 ID。客户端请求头始终隔离。</span></span>
            <input aria-label="出站消息脱敏" type="checkbox" checked={draft.stripNames}
              onChange={(e) => set({...draft, stripNames: e.target.checked})} />
          </label>
          <div className="hr" />
          <label className="fld">
            <span className="lb">模型黑名单</span>
            <textarea rows={2} aria-label="模型黑名单" value={draft.blockedModels} placeholder="model-a, cn:model-b"
              onChange={(e) => set({...draft, blockedModels: e.target.value})} />
            <span className="hint">逗号或换行分隔。裸名与 cn: 等效。隐藏模型并拒绝调用，已签发的密钥也受限。</span>
          </label>
        </fieldset>
        <Notice error={a.error || load.error} />
        {conflict && <div role="alert" className="state err">
          其他会话已更改配置。重新读取将丢弃当前草稿。
          <button type="button" className="xs" onClick={() => load.refresh()} disabled={load.loading}>读取最新请求配置</button>
        </div>}
      </div>
    </form>
  );
}
