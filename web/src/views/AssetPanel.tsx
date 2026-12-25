import {Choice} from '@/components/Choice';
import {useState} from 'react';
import {center, type AssetSettings} from '@/api/center';
import {Notice, pushToast, useAction} from '@/components/shared';

export function AssetPanel({config, refresh}: {config: AssetSettings; refresh: () => Promise<void>}) {
  const [draft, setDraft] = useState<AssetSettings>();
  const a = useAction();
  const value = draft ?? config;
  const stale = value.version !== config.version;
  const dirty = value.mode !== config.mode ||
    (value.mode === 'custom' && value.baseUrl.trim() !== config.baseUrl);

  return (
    <form className="box" onSubmit={(e) => {
      e.preventDefault();
      if (!dirty || stale || a.busy) return;
      const input = e.currentTarget.elements.namedItem('cdnPassword') as HTMLInputElement;
      const password = input.value;
      input.value = '';
      void a.run(async () => {
        try {
          await center.saveAssets(value, password);
          setDraft(undefined);
          pushToast('前端配置已保存，重新打开管理页后生效', 'ok');
        } finally {
          await refresh();
        }
      });
    }}>
      <header>
        <h3>前端静态资源</h3>
        <span className="grow" />
        <span className="tag">{config.effectiveUrl ? '已配置 CDN' : '本地加载'}</span>
      </header>
      <div className="pad">
        <fieldset disabled={a.busy} style={{border: 'none', minWidth: 0}}>
          <div className="grid2">
            <label className="fld">
              <span className="lb">一门入口加载方式</span>
              <Choice aria-label="前端资源加载方式" value={value.mode} onValueChange={selectedValue => {
                a.clear();
                setDraft({...value, mode: selectedValue as AssetSettings['mode']});
              }}>
                <option value="inherit">跟随编排（默认）</option>
                <option value="local">仅本地</option>
                <option value="custom">自定义 CDN</option>
              </Choice>
              <span className="hint">内网直连始终使用本地资源，CDN 异常时可从内网改回。</span>
            </label>
            {value.mode === 'custom' && (
              <label className="fld">
                <span className="lb">CDN 加速基址</span>
                <input type="url" aria-label="CDN 加速基址" required maxLength={512} spellCheck={false}
                  autoComplete="off" placeholder="https://static.example.org/mesh/web"
                  value={value.baseUrl} onChange={(e) => setDraft({...value, baseUrl: e.target.value})} />
                <span className="hint">只填写可信的公开 HTTPS 地址，末尾不加 /assets。无需存储桶密钥。</span>
              </label>
            )}
            {dirty && !stale && (
              <label className="fld">
                <span className="lb">中控密码或动态码</span>
                <input type="password" name="cdnPassword" autoComplete="current-password" required />
              </label>
            )}
          </div>
          {config.effectiveUrl && <p className="hint" style={{overflowWrap: 'anywhere'}}>当前基址：{config.effectiveUrl}</p>}
        </fieldset>
        <Notice error={stale ? '配置已在其他窗口修改，请读取最新配置。' : a.error} />
      </div>
      <div className="savebar">
        <span className="grow" />
        <button type="button" disabled={a.busy || !draft} onClick={() => {
          a.clear();
          setDraft(undefined);
        }}>{stale ? '读取最新配置' : '撤销修改'}</button>
        <button className="primary" disabled={a.busy || stale || !dirty} type="submit">
          {a.busy ? '正在保存…' : '保存前端配置'}
        </button>
      </div>
    </form>
  );
}
