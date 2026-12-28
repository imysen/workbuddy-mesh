// @vitest-environment jsdom
import {afterEach, beforeEach, describe, it, expect, vi} from 'vitest';
import {act, render, fireEvent, screen, cleanup, within} from '@testing-library/react';
import {Login} from './views/Login';
import {Security} from './views/Security';
import {CopyText} from './components/shared';
import {AddAccountDialog} from './components/AddAccountDialog';
import Accounts from './views/Accounts';
import Home from './views/Overview';
import {ModelLimits} from './components/ModelLimits';
import Nodes from './views/Nodes';
import PolicyPage from './views/Policy';
import {RequestPanel} from './views/RequestPanel';
import {AssetPanel} from './views/AssetPanel';
import Keys from './views/Keys';
import {ApiError, center, type MeshNode} from './api/center';
import type {Authorization, AccountRow, Policy, Execution, Overview} from './api/contracts';
import {evidenceBlocked, resultOf, settledCost} from './labels';
import QRCode from 'qrcode';
const defaultRules = {
  version: 1, mode: 'passthrough' as const, prompt: '', replaceIdentity: false, identity: '',
  historyTurns: 0, stripNames: false, blockedModels: [],
};
const node = {nodeId: 'node-1', name: '测试节点', wireGuardIp: '10.0.0.1', state: 'online'} as MeshNode;
const qr = 'data:image/png;base64,VGVTdA==';
function task(id: string, seconds = 60): Authorization {
  return {
    authorizationId: id,
    nodeId: node.nodeId,
    expiresAt: new Date(Date.now() + seconds * 1000).toISOString(),
    status: 'pending',
    verificationUri: `https://www.workbuddy.cn/login?state=${id}`,
  };
}
beforeEach(() => {
  HTMLElement.prototype.scrollIntoView = vi.fn();
  HTMLElement.prototype.hasPointerCapture = () => false;
  vi.stubGlobal(
    'ResizeObserver',
    class {
      observe() {}
      unobserve() {}
      disconnect() {}
    },
  );
  vi.stubGlobal('matchMedia', () => ({
    matches: false,
    addListener() {},
    removeListener() {},
    addEventListener() {},
    removeEventListener() {},
  }));
  vi.spyOn(center, 'capacity').mockResolvedValue({counts:{'node-1':2},limit:5,pending:{},action:'warn'});
  vi.spyOn(center, 'accounts').mockResolvedValue([]);
  vi.spyOn(center, 'cancelAuthorization').mockResolvedValue(undefined);
  vi.spyOn(QRCode, 'toDataURL').mockResolvedValue(qr as never);
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  localStorage.clear();
  history.replaceState(null, '', '/');
});
const button = (name: string) => screen.getByRole('button', {name});
const click = async (name: string) =>
  act(async () => {
    fireEvent.click(button(name));
  });
async function choose(trigger: HTMLElement, name:RegExp) {
  fireEvent.keyDown(trigger, {key:'ArrowDown'});
  const option = await screen.findByRole('option', {name});
  fireEvent.keyDown(option, {key:'Enter'});
}
const advance = async (ms: number) =>
  act(async () => {
    await vi.advanceTimersByTimeAsync(ms);
  });
it('名额包含待扫码任务，阻止新增但允许重新授权，警告模式不拦截', async () => {
  const full = {counts: {'node-1': 4}, limit: 5, pending: {'node-1': 1}};
  vi.mocked(center.capacity).mockResolvedValue({...full, action: 'block'});
  const ui = render(<AddAccountDialog close={() => {}} nodes={[node]} />);
  await screen.findByText(/1 个待扫码，已达到设备账号上限/);
  expect(button('获取登录二维码').hasAttribute('disabled')).toBe(true);
  ui.rerender(<AddAccountDialog close={() => {}} nodes={[node]} accountRef="existing" />);
  expect(button('获取登录二维码').hasAttribute('disabled')).toBe(false);
  ui.rerender(<AddAccountDialog close={() => {}} nodes={[node]} />);
  vi.mocked(center.capacity).mockResolvedValue({...full, action: 'warn'});
  await click('刷新名额');
  expect(screen.getByText(/当前仅警告/)).toBeTruthy();
  expect(button('获取登录二维码').hasAttribute('disabled')).toBe(false);
});
describe('国内扫码授权', () => {
  beforeEach(() =>
    vi.useFakeTimers({toFake: ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval', 'Date']}),
  );
  async function begin(close = vi.fn()) {
    const ui = render(<AddAccountDialog close={close} nodes={[node]} />);
    await click('获取登录二维码');
    return ui;
  }
  it('只提供扫码，二维码本地生成，成功后自动关闭并停止查询', async () => {
    const update = vi.fn();
    window.addEventListener('mesh:updated', update, {once: true});
    vi.spyOn(center, 'authorize').mockResolvedValue(task('one'));
    const poll = vi
      .spyOn(center, 'progress')
      .mockResolvedValue({...task('one'), status: 'authorized', accountRef: 'a'});
    const close = vi.fn(() => ui.unmount());
    const ui = await begin(close);
    expect(document.querySelector('input')).toBeNull();
    expect(screen.getByRole('img').getAttribute('src')).toBe(qr);
    expect(screen.getByRole('link',{name:'打开原始登录链接'}).getAttribute('href')).toBe('https://www.workbuddy.cn/login?state=one');
    expect(screen.getByText('已配置 2 / 5 个')).toBeTruthy();
    await advance(10000);
    expect(document.body.innerHTML).not.toContain('state=one');
    expect(poll).toHaveBeenCalledTimes(1);
    expect(update).toHaveBeenCalledTimes(1);
    expect(screen.queryByRole('img')).toBeNull();
    expect(close).toHaveBeenCalledTimes(1);
    expect(center.cancelAuthorization).not.toHaveBeenCalled();
    expect(screen.queryByRole('dialog')).toBeNull();
  });
  it.each([
    'https://invalid.example/login?state=bad',
    'https://www.workbuddy.cn/login?state=a&state=b',
    'https://copilot.tencent.com/login?state=x&token=unsafe',
  ])('拒绝非预期的登录地址 %s', async (verificationUri) => {
    vi.spyOn(center, 'authorize').mockResolvedValue({...task('bad'), status: 'pending', verificationUri});
    await begin();
    expect(screen.getByRole('alert').textContent).toContain('登录地址无效');
    expect(center.cancelAuthorization).toHaveBeenCalledWith('bad');
    expect(QRCode.toDataURL).not.toHaveBeenCalled();
  });
  it('刷新后忽略旧回复，超过本地时间仍等待，收到上游过期后停止查询', async () => {
    vi.spyOn(center, 'authorize')
      .mockResolvedValueOnce(task('old'))
      .mockImplementationOnce(async () => task('new', 2));
    let resolve!: (a: Authorization) => void;
    const poll = vi.spyOn(center, 'progress')
      .mockImplementationOnce(() => new Promise(r => { resolve = r; }))
      .mockResolvedValueOnce(task('new', -60))
      .mockResolvedValueOnce({...task('new'), status:'expired', errorCode:'authorizationExpired'});
    const close = vi.fn();
    await begin(close);
    await advance(3500);
    await click('刷新二维码');
    expect(center.cancelAuthorization).toHaveBeenCalledWith('old');
    await act(async () => resolve({...task('old'), status: 'authorized', accountRef: 'old'}));
    expect(close).not.toHaveBeenCalled();
    await advance(3600);
    expect(screen.getByText('等待扫码')).toBeTruthy();
    expect(screen.getByRole('img')).toBeTruthy();
    await advance(10000);
    expect(poll).toHaveBeenCalledTimes(3);
    expect(screen.getByText('二维码已过期')).toBeTruthy();
    expect(close).not.toHaveBeenCalled();
    expect(screen.queryByRole('img')).toBeNull();
    expect(screen.queryByRole('link')).toBeNull();
    expect(screen.queryByText(/authorizationExpired/)).toBeNull();
    expect(center.cancelAuthorization).not.toHaveBeenCalledWith('new');
    expect(button('刷新二维码').hasAttribute('disabled')).toBe(false);
  });
  it('关闭时尚未返回的任务到达后也会撤销', async () => {
    let resolve!: (a: Authorization) => void;
    vi.spyOn(center, 'authorize').mockImplementation(
      () =>
        new Promise((r) => {
          resolve = r;
        }),
    );
    const ui = await begin();
    ui.unmount();
    await act(async () => resolve(task('late')));
    expect(center.cancelAuthorization).toHaveBeenCalledWith('late');
    expect(QRCode.toDataURL).not.toHaveBeenCalled();
  });
});
it('切换提示词模式、黑名单和隐私配置，保存时提交同一份草稿', async () => {
  vi.spyOn(center, 'requestPolicy').mockResolvedValue(defaultRules);
  const update = vi.spyOn(center, 'saveRequestPolicy').mockImplementation(async (data) => ({...data, version: 2}));
  render(<RequestPanel />);
  const mode = await screen.findByLabelText('系统提示词模式');
  expect(screen.queryByLabelText('中控系统提示词')).toBeNull();
  await choose(mode, /^追加/);
  expect(button('保存请求配置').hasAttribute('disabled')).toBe(true);
  fireEvent.change(screen.getByLabelText('中控系统提示词'), {target: {value: '请用中文'}});
  fireEvent.change(screen.getByLabelText('历史裁剪轮数'), {target: {value: '3'}});
  fireEvent.change(screen.getByLabelText('模型黑名单'), {target: {value: 'a，cn:b\nc, '}});
  fireEvent.click(screen.getByLabelText('出站消息脱敏'));
  await click('保存请求配置');
  expect(update).toHaveBeenCalledWith({...defaultRules, mode: 'append', prompt: '请用中文',
    historyTurns: 3, stripNames: true, blockedModels: ['a', 'cn:b', 'c']});
  expect(button('保存请求配置').hasAttribute('disabled')).toBe(true);
});
it('前端资源配置变更保留草稿并阻止覆盖新版本', async () => {
  const config = {mode: 'inherit' as const, baseUrl: '', effectiveUrl: '', version: 0};
  const next = {...config, version: 1, mode: 'local' as const};
  const refresh = vi.fn(async () => {});
  const save = vi.spyOn(center, 'saveAssets').mockResolvedValue({...next, version: 2});
  const panel = render(<AssetPanel config={config} refresh={refresh} />);
  const mode = screen.getByLabelText('前端资源加载方式');
  await choose(mode, /^自定义 CDN/);
  fireEvent.change(screen.getByLabelText('CDN 加速基址'), {target: {value: 'https://static.example/web'}});
  panel.rerender(<AssetPanel config={next} refresh={refresh} />);
  expect(screen.getByDisplayValue('https://static.example/web')).toBeTruthy();
  expect(button('保存前端配置').hasAttribute('disabled')).toBe(true);
  await click('读取最新配置');
  expect(screen.queryByLabelText('CDN 加速基址')).toBeNull();
  await choose(mode, /^跟随编排/);
  fireEvent.change(screen.getByLabelText('中控密码或动态码'), {target: {value: 'test-only'}});
  await click('保存前端配置');
  expect(save).toHaveBeenCalledWith({...next, mode: 'inherit'}, 'test-only');
  expect(refresh).toHaveBeenCalledOnce();
  expect(screen.queryByLabelText('中控密码或动态码')).toBeNull();
});
it('系统更新只同步清单，按已绑定节点实际版本分组，不把推荐版当作运行版本', async () => {
  vi.spyOn(center, 'requestPolicy').mockResolvedValue(defaultRules);
  vi.spyOn(center, 'policy').mockResolvedValue({version: 1, strategy:'earliest_expiry', stickySeconds:60, snapshotTtlSeconds:60, quotaTtlSeconds:600});
  const settings = {centerVersion:'v1.2.0', autoEnroll:true, settings:{manifestUrl:'https://example.invalid/latest.json'}};
  const manifest = {centerVersion:'v1.2.1', version:'v1.2.0'};
  vi.spyOn(center, 'releases').mockResolvedValueOnce(settings).mockResolvedValue({...settings,
    activeRelease:manifest, centerUpdateState:'available', workerVersions:[
      {version:'v1.0.0',protocol:1,count:2,state:'available'},
      {version:'v1.2.0',protocol:1,count:1,state:'current'},
    ]});
  const sync=vi.spyOn(center,'sync').mockResolvedValue({manifest});
  const upgrade=vi.spyOn(center,'upgrade');
  render(<PolicyPage />);
  await click('系统更新');
  expect(await screen.findByText('暂无已绑定节点')).toBeTruthy();
  await click('检查更新');
  expect(sync).toHaveBeenCalledOnce();
  expect(upgrade).not.toHaveBeenCalled();
  expect(await screen.findByText('v1.2.1')).toBeTruthy();
  expect(screen.getByText('2 台 · 协议 1')).toBeTruthy();
  expect(screen.getAllByText('有可用更新')).toHaveLength(2);
  expect(screen.getByText('已是最新')).toBeTruthy();
  expect(screen.queryByText('切换到此版本')).toBeNull();
});
it('并发更新不覆盖本地草稿，明确点击后读取新版本', async () => {
  vi.spyOn(center, 'requestPolicy').mockResolvedValue(defaultRules);
  vi.spyOn(center,'releases').mockResolvedValue({centerVersion:'dev',autoEnroll:false,settings:{manifestUrl:''}});
  const original: Policy = {
    version: 1,
    strategy: 'earliest_expiry',
    stickySeconds: 100,
    snapshotTtlSeconds: 60,
    quotaTtlSeconds: 600,
  };
  vi.spyOn(center, 'policy')
    .mockResolvedValueOnce(original)
    .mockResolvedValue({...original, version: 2});
  vi.spyOn(center, 'updatePolicy').mockRejectedValue(new ApiError(409, 'conflict', 'conflict'));
  render(<PolicyPage />);
  const field = (await screen.findByLabelText('会话保持时间')) as HTMLInputElement;
  fireEvent.change(field, {target: {value: '831'}});
  await click('保存策略');
  expect(screen.getByRole('alert').textContent).toContain('策略已被其他会话修改');
  expect(field.value).toBe('831');
  expect(button('保存策略').hasAttribute('disabled')).toBe(true);
  await click('读取最新策略');
  expect(screen.getByText('策略版本 2')).toBeTruthy();
  expect(field.value).toBe('100');
});
it('推理请求上限可设为超过 4 MiB 的整数，填 0 取消限制', async () => {
  vi.spyOn(center, 'requestPolicy').mockResolvedValue(defaultRules);
  vi.spyOn(center, 'releases').mockResolvedValue({centerVersion: 'dev', autoEnroll: false, settings: {manifestUrl: ''}});
  vi.spyOn(center, 'overview').mockResolvedValue({models: ['m']} as Overview);
  const initial: Policy = {
    version: 1, strategy: 'earliest_expiry', stickySeconds: 1800, snapshotTtlSeconds: 60, quotaTtlSeconds: 600,
    advanced: {aliases: {}, prices: {}, bodyMiB: 0, firstSeconds: 120} as Policy['advanced'],
  };
  vi.spyOn(center, 'policy').mockResolvedValue(initial);
  const put = vi.spyOn(center, 'updatePolicy').mockImplementation(async (s) => ({...s, version: s.version + 1}));
  render(<PolicyPage />);
  const field = await screen.findByLabelText('请求体上限（MiB）') as HTMLInputElement;
  expect(field.value).toBe('0');
  for (const value of ['-1', '1.5', '8796093022208']) {
    fireEvent.change(field, {target: {value}});
    await click('保存请求上限');
  }
  expect(put).not.toHaveBeenCalled();
  for (const bodyMiB of [64, 0]) {
    fireEvent.change(field, {target: {value: String(bodyMiB)}});
    await click('保存请求上限');
    expect(put).toHaveBeenLastCalledWith(expect.objectContaining({advanced: {...initial.advanced, bodyMiB}}));
  }
});
it('分区保存不会提交其他组草稿，切换标签和撤销只影响当前组', async()=>{
  vi.spyOn(center,'requestPolicy').mockResolvedValue(defaultRules);
  vi.spyOn(center,'releases').mockResolvedValue({centerVersion:'dev',autoEnroll:false,settings:{manifestUrl:''}});
  vi.spyOn(center,'overview').mockResolvedValue({models:['m']} as Overview);
  const initial:Policy={version:4,strategy:'earliest_expiry',stickySeconds:1800,snapshotTtlSeconds:60,quotaTtlSeconds:600,
    advanced:{aliases:{},prices:{},concurrency:3,softSeconds:600,backoffSeconds:7200,emptySeconds:0,creditFloor:0} as Policy['advanced']};
  vi.spyOn(center,'policy').mockResolvedValue(initial);
  const put=vi.spyOn(center,'updatePolicy').mockImplementation(async s=>({...s,version:s.version+1}));
  render(<PolicyPage/>);
  const soft=await screen.findByLabelText('软限流冷却') as HTMLInputElement;
  fireEvent.change(soft,{target:{value:'12m'}});
  fireEvent.change(screen.getByLabelText('单账号最大并发'),{target:{value:'65'}});
  await click('保存并发与熔断');
  expect(put).not.toHaveBeenCalled();
  fireEvent.change(screen.getByLabelText('单账号最大并发'),{target:{value:'64'}});
  await click('保存并发与熔断');
  expect(put).toHaveBeenCalledWith({...initial,advanced:{...initial.advanced,concurrency:64}});
  await click('模型映射');await click('添加映射');
  fireEvent.change(screen.getByLabelText('别名 1'),{target:{value:'*'}});
  fireEvent.change(screen.getByLabelText('目标模型 1'),{target:{value:'m'}});
  await click('保存模型别名');await click('上游配置');
  expect(soft.value).toBe('12m');await click('保存限流与冷却');
  expect(put).toHaveBeenLastCalledWith({...initial,version:6,advanced:{...initial.advanced,concurrency:64,aliases:{'*':'m'},softSeconds:720}});
  fireEvent.change(soft,{target:{value:'19m'}});await click('撤销限流与冷却');expect(soft.value).toBe('12m');
});
it('回执冲突或结果未知不允许补录费用', () => {
  const row = {settlement: 'pending', receipt: {outcome: 'succeeded'}, conflict: true} as Execution;
  expect(resultOf(row)).toBe('回执冲突');
  expect(settledCost(row)).toBeNull();
  expect(evidenceBlocked(row)).toContain('冲突');
  row.conflict = false;
  row.receipt!.outcome = 'unknown';
  expect(evidenceBlocked(row)).toContain('未知');
});
it('密钥仅创建成功时展示一次，关闭后仅显示前缀', async () => {
  const key = {keyId: 'k', name: 'app', models: ['m'], prefix: 'display', isRevoked: false};
  vi.spyOn(center, 'keys').mockResolvedValueOnce([]).mockResolvedValue([key]);
  vi.spyOn(center, 'overview').mockResolvedValue({models: ['m']} as Overview);
  vi.spyOn(center, 'createKey').mockResolvedValue({key, secret: 'mock-private'});
  render(<Keys />);
  await screen.findByText('暂无密钥');
  await click('创建密钥');
  fireEvent.change(screen.getByLabelText('密钥名称'), {target: {value: 'app'}});
  fireEvent.click(screen.getByRole('checkbox'));
  await click('确认签发');
  expect(screen.getByText('mock-private')).toBeTruthy();
  await click('我已保存');
  expect(document.body.innerHTML).not.toContain('mock-private');
  expect(screen.getByText('display…')).toBeTruthy();
});
function limitedAccount(ref:string):AccountRow {
  return {
    account:{accountRef:ref, nickname:'测试用户'+ref, models:['embedding-demo'], capacity:1, inFlight:0, state:'ready',
      ownerEpoch:1,packages:null,quotaObservedAt:null,
      modelLimits:{'embedding-demo':new Date(Date.now()+60000).toISOString()},
      modelLimitInfo:{'embedding-demo':{reason:'modelUnavailable',startedAt:new Date(Date.now()-3540000).toISOString()}}},
    availability:'unknown_quota', nodeId:node.nodeId, label:'',isEnabled:true,availableCredits:'17',
    generatedAt:new Date().toISOString(),nextExpiry:null,
  };
}
it('首页按账号显示节点模型限制，即使回执列表为空，余额仍待核对',async()=>{
  vi.spyOn(center,'nodes').mockResolvedValue([node]);
  vi.spyOn(center,'accounts').mockResolvedValue([limitedAccount('A'),limitedAccount('B')]);
  vi.spyOn(center,'overview').mockResolvedValue({models:[],readyAccounts:0,onlineNodes:1,knownCredits:'0',unknownBalances:2,
    asOf:new Date().toISOString(),pendingCount:0,requestCount:0,inputTokens:0,outputTokens:0,confirmedCredits:'0'});
  vi.spyOn(center,'trend').mockResolvedValue({points:[],limits:[]});
  render(<Home/>);
  expect(await screen.findAllByText('embedding-demo')).toHaveLength(2);
  const links=screen.getAllByText('embedding-demo').map(el=>el.closest('a')!);
  for (const ref of ['A','B']) {
    const row=links.find(el=>el.textContent?.includes('测试用户'+ref));
    expect(row?.getAttribute('href')).toBe('#logs?model=embedding-demo&account='+ref);
    for(const text of ['测试用户'+ref,'测试节点','模型不可用','共 1小时','剩余','恢复']) expect(row?.textContent).toContain(text);
  }
});
it('同一限制的快照和回执只显示一次，倒计时结束自动消失', async()=>{
  vi.useFakeTimers();
  const a=limitedAccount('A');
  const receipt={accountRef:'A',nodeId:node.nodeId,model:'cn:embedding-demo',until:a.account.modelLimits!['embedding-demo']!};
  render(<ModelLimits rows={[a]} receipts={[receipt]}/>);
  expect(screen.getAllByText('embedding-demo')).toHaveLength(1);
  await advance(59000);
  expect(screen.getByText('剩余 1秒')).toBeTruthy();
  await advance(1000);
  expect(screen.queryByText('embedding-demo')).toBeNull();
});
it('账号行显示具体限制；一键签到只提交筛选结果中未签的账号',async()=>{
  const a=limitedAccount('A'),b=limitedAccount('B'),c=limitedAccount('C');
  b.checkin={accountRef:'B',source:'login',state:'already',at:new Date().toISOString()};
  vi.spyOn(center,'accounts').mockResolvedValue([a,b,c]);
  vi.spyOn(center,'nodes').mockResolvedValue([node]);
  const submit=vi.spyOn(center,'checkin').mockResolvedValue({queued:1,skipped:0});
  render(<Accounts/>);
  await screen.findByText('一键签到 · 2');
  expect(button('已签').hasAttribute('disabled')).toBe(true);
  fireEvent.change(screen.getByLabelText('搜索账号'),{target:{value:'测试用户A'}});
  expect(screen.getByText('embedding-demo')).toBeTruthy();
  await click('一键签到 · 1');
  expect(submit).toHaveBeenCalledWith(['A']);
});
it('积分保留完整精度，未知排最后，备注修改后可搜索并按状态过滤', async () => {
  const asset = (accountRef: string, availableCredits: string | null) =>
    ({
      account: {accountRef, models: ['demo'], capacity: 1, inFlight: 0, state: 'ready'},
      nodeId: node.nodeId,
      label: '',
      isEnabled: true,
      availability: 'ready',
      availableCredits,
    }) as AccountRow;
  const list = [
    asset('unknown', null),
    asset('one', '1.000000000000000001'),
    asset('two', '1.000000000000000002'),
  ];
  localStorage.setItem('mesh.accounts.sort', 'desc');
  vi.spyOn(center, 'nodes').mockResolvedValue([node]);
  vi.spyOn(center, 'accounts').mockImplementation(async () => list.map((a) => ({...a})));
  vi.spyOn(center, 'packages').mockResolvedValue([]);
  vi.spyOn(center, 'labelAccount').mockImplementation(async (ref, label) => {
    list.find((a) => a.account.accountRef === ref)!.label = label;
  });
  vi.spyOn(center, 'syncProfile').mockImplementation(async ref => {
    list.find(a => a.account.accountRef === ref)!.account.nickname = '示例昵称';
  });
  render(<Accounts />);
  const table = within(await screen.findByRole('table'));
  const refs = () => table.getAllByTitle(/^(one|two|unknown)$/).map((x) => x.title);
  expect(refs()).toEqual(['two', 'one', 'unknown']);
  await click('降序');
  expect(refs()).toEqual(['one', 'two', 'unknown']);
  fireEvent.click(table.getByTitle('one'));
  fireEvent.change(screen.getByLabelText('账号备注'), {target: {value: '测试备注'}});
  await click('保存备注');
  await click('同步名称');
  expect(center.syncProfile).toHaveBeenCalledWith('one');
  expect(within(screen.getByRole('dialog')).getByText('示例昵称')).toBeTruthy();
  await click('关闭对话框');
  expect(center.labelAccount).toHaveBeenCalledWith('one', '测试备注');
  expect(table.getByTitle('one').textContent).toContain('示例昵称');
  expect(table.getByTitle('one').textContent).toContain('测试备注');
  fireEvent.change(screen.getByRole('searchbox'), {target: {value: '示例昵称'}});
  expect(refs()).toEqual(['one']);
  fireEvent.change(screen.getByRole('searchbox'), {target: {value: '测试备注'}});
  expect(refs()).toEqual(['one']);
  await click('已停用 0');
  expect(screen.getByText('没有匹配的账号')).toBeTruthy();
});

it('授权、节点与积分异常分色，待核验展示复核时间', async () => {
  const cases = [
    ['auth_pending','授权待核验','waiting'], ['auth_review','授权需人工确认','review'],
    ['revoked','凭据已撤销','critical'], ['exhausted','积分耗尽','neutral'],
    ['clock_skew','节点时间异常','node'], ['ready','可用','good'],
  ] as const;
  vi.spyOn(center,'nodes').mockResolvedValue([node]);
  vi.spyOn(center,'packages').mockResolvedValue([]);
  vi.spyOn(center,'accounts').mockResolvedValue(cases.map(([availability]) => ({
    account: {accountRef:availability, models:['demo'], capacity:1, inFlight:0, state:'ready',
      reviewAt:availability==='auth_pending' ? '2026-12-19T04:00:00Z' : undefined},
    nodeId:node.nodeId,label:'',isEnabled:true,availability,availableCredits:null,
  }) as AccountRow));
  render(<Accounts />);
  await within(await screen.findByRole('table')).findByText('凭据已撤销');
  for (const [, text, tone] of cases) {
    const badge = within(screen.getByRole('table')).getByText(text);
    expect(badge.classList.contains(tone)).toBe(true);
    expect(badge.closest('tr')?.classList.contains(tone)).toBe(true);
  }
  expect(screen.getByText(/^复核 /)).toBeTruthy();
});

it('回滚中控后，兼容的高版本节点保持在线，回退须明确确认', async () => {
  const newer = {...node, isEnabled:true, protocol:1, version:'v1.2.0', targetVersion:'v1.0.0',
    targetRelease:'c1.0.1-w1.0.0', updateState:'ahead' as const,
    ssh:{user:'root',port:22,hostKeySha256:'test',enabled:true,keyAvailable:true}};
  vi.spyOn(center,'nodes').mockResolvedValue([newer]);
  const upgrade = vi.spyOn(center,'upgrade').mockResolvedValue({version:'v1.0.0'});
  render(<Nodes />);
  await screen.findByRole('button',{name:'管理 测试节点'});
  expect(screen.queryByText('检测更新')).toBeNull();
  await click('管理 测试节点');
  expect(button('安装推荐版本').hasAttribute('disabled')).toBe(true);
  fireEvent.click(screen.getByLabelText('确认回退至推荐版'));
  expect(button('安装推荐版本').hasAttribute('disabled')).toBe(false);
  fireEvent.change(screen.getByPlaceholderText('中控密码或动态码'),{target:{value:'example'}});
  await click('安装推荐版本');
  expect(upgrade).toHaveBeenCalledWith('node-1','example',true,'c1.0.1-w1.0.0');
});

it('新宿主机默认一条命令，不再下载配置或请求独立的 Worker 安装命令', async () => {
  vi.spyOn(center,'nodes').mockResolvedValue([]);
  vi.spyOn(center,'releases').mockResolvedValue({centerVersion:'dev',autoEnroll:true,settings:{manifestUrl:''}});
  const command = ` (
  cat <<'WGCONF'
[Interface]
PrivateKey = $literal
WGCONF
)`;
  const create = vi.spyOn(center,'createNode').mockResolvedValue({...node,managed:true,enrollCommand:command});
  const install = vi.spyOn(center,'install');
  const writeText = vi.fn().mockResolvedValue(undefined);
  vi.stubGlobal('navigator', {...navigator, clipboard:{writeText}});
  render(<Nodes />);
  const add = await screen.findAllByRole('button', {name:'添加节点'});
  fireEvent.click(add[0]!);
  fireEvent.change(screen.getByPlaceholderText('例如：北京节点'),{target:{value:'demo'}});
  await click('生成安装命令');
  expect(create).toHaveBeenCalledWith(expect.objectContaining({auto:true,wireGuardIp:''}));
  expect(screen.getByRole('dialog').querySelector('pre.command-preview')).toBeTruthy();
  await click('一键复制安装命令');
  expect(writeText).toHaveBeenCalledWith(command);
  expect(screen.getByRole('dialog').querySelector('pre')?.textContent).toBe(command);
  expect(install).not.toHaveBeenCalled();
  expect(screen.queryByText(/下载引导脚本|下载 wg0/)).toBeNull();
});
it('重新登录后可通过旧隧道绑定，无需密码、指纹或重发命令', async () => {
  const pending = {...node, managed: true, isEnabled: true, state: 'pending' as const,
    ssh: {user: '', port: 22, hostKeySha256: '', enabled: false, keyAvailable: false}};
  vi.spyOn(center, 'nodes').mockResolvedValue([pending]);
  const restore = vi.spyOn(center, 'enrollment').mockResolvedValue({enrollCommand:'original-command'});
  const writeText = vi.fn().mockResolvedValue(undefined);
  vi.stubGlobal('navigator', {...navigator, clipboard:{writeText}});
  const pair = vi.spyOn(center, 'pair').mockRejectedValueOnce(new Error('隧道暂不可用')).mockResolvedValue(node);
  const issue = vi.spyOn(center, 'reissue');
  render(<Nodes />);
  await screen.findByText('安装');
  await click('安装');
  expect(screen.getByRole('dialog').querySelector('input[type=password]')).toBeNull();
  expect(restore).toHaveBeenCalledWith(node.nodeId);
  await click('一键复制安装命令');
  expect(writeText).toHaveBeenCalledWith('original-command');
  await click('验证宿主机并绑定');
  expect(screen.getByText('隧道暂不可用')).toBeTruthy();
  await click('验证宿主机并绑定');
  expect(pair).toHaveBeenCalledWith(node.nodeId);
  expect(issue).not.toHaveBeenCalled();
  expect(screen.queryByRole('dialog')).toBeNull();
});
it('旧待接入节点只在明确要求时补发，不误给 Worker 单独安装命令', async () => {
  const pending = {...node,managed:true,state:'pending' as const,ssh:{user:'',port:22,hostKeySha256:'',enabled:false,keyAvailable:false}};
  vi.spyOn(center,'nodes').mockResolvedValue([pending]);
  vi.spyOn(center,'enrollment').mockResolvedValue(undefined);
  const issue = vi.spyOn(center,'reissue').mockResolvedValue({...pending,enrollCommand:'new-command'});
  const install = vi.spyOn(center,'install');
  render(<Nodes />);
  await screen.findByText('安装');
  await click('安装');
  expect(issue).not.toHaveBeenCalled();
  expect(install).not.toHaveBeenCalled();
  expect(screen.getByText(/未留存安装命令/)).toBeTruthy();
  fireEvent.click(screen.getByText('重新生成 wg0 配置'));
  expect(screen.getByRole('dialog').querySelector('input[type=password]')).toBeNull();
  await click('作废旧配置并生成安装命令');
  expect(issue).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole('checkbox', {name: /我确认作废/}));
  await click('作废旧配置并生成安装命令');
  expect(issue).toHaveBeenCalledWith(node.nodeId);
  expect(button('一键复制安装命令')).toBeTruthy();
});

it('改名时拒绝空白和超长名称，失败保留输入，重试后更新停用节点卡片', async () => {
  const disabled: MeshNode = {...node, isEnabled: false, state: 'disabled',
    ssh: {user: '', port: 22, hostKeySha256: '', enabled: false, keyAvailable: false}};
  const updated = {...disabled, name: '南京 01'};
  vi.spyOn(center, 'nodes').mockResolvedValueOnce([disabled]).mockResolvedValue([updated]);
  const rename = vi.spyOn(center, 'renameNode').mockRejectedValueOnce(new ApiError(500, 'storage', '保存失败')).mockResolvedValue(updated);
  render(<Nodes />);
  await screen.findByRole('button', {name: '修改节点名称 测试节点'});
  await click('修改节点名称 测试节点');
  const input = screen.getByRole('textbox', {name: '节点名称'}) as HTMLInputElement;
  expect(input.value).toBe(node.name);
  for (const value of ['  ', '名'.repeat(81), ` ${node.name} `]) {
    fireEvent.change(input, {target: {value}});
    expect(button('保存名称').hasAttribute('disabled')).toBe(true);
  }
  fireEvent.change(input, {target: {value: ' 南京 01 '}});
  await click('保存名称');
  expect(screen.getByRole('alert').textContent).toContain('保存失败');
  expect(input.value).toBe(' 南京 01 ');
  await click('保存名称');
  expect(rename).toHaveBeenLastCalledWith(node.nodeId, updated.name);
  expect(screen.queryByRole('dialog')).toBeNull();
  expect(screen.getByRole('article', {name: updated.name}).textContent).toContain('已停用');
});

it('可按出口和备注查找节点，保存及清空备注后刷新卡片', async () => {
  const current: MeshNode = {...node, ssh: {user:'', port:22, hostKeySha256:'', enabled:false, keyAvailable:false},
    machine:{os:'Linux', cpus:2, mode:'docker', egress:{ip:'203.0.113.18',location:'中国 浙江 宁波',isp:'电信',checkedAt:new Date().toISOString()}}};
  vi.spyOn(center,'nodes').mockImplementation(async () => [{...current}]);
  const save = vi.spyOn(center,'setNodeRemark').mockImplementation(async (_,remark) => { current.remark=remark; return {...current}; });
  render(<Nodes />);
  await screen.findByText('203.0.113.18');
  expect(screen.getByText('中国 浙江 宁波 · 电信')).toBeTruthy();
  const search = screen.getByRole('searchbox', {name:'搜索节点'});
  for(const value of ['宁波','电信','203.0.113']) {
    fireEvent.change(search,{target:{value}});
    expect(screen.getByRole('article')).toBeTruthy();
  }
  for(const value of ['  二楼机柜  ','']) {
    await click('编辑节点备注 测试节点');
    const field = screen.getByRole('textbox',{name:'节点备注'});
    fireEvent.change(field,{target:{value:'长'.repeat(257)}});
    expect(button('保存备注').hasAttribute('disabled')).toBe(true);
    fireEvent.change(field,{target:{value}});
    await click('保存备注');
    expect(save).toHaveBeenLastCalledWith(node.nodeId,value.trim());
    fireEvent.change(search,{target:{value:'机柜'}});
    expect(!!screen.queryByRole('article')).toBe(!!value);
  }
});

describe('删除节点', () => {
  const disabled: MeshNode = {...node, managed: true, isEnabled: false, state: 'disabled',
    ssh: {user: '', port: 22, hostKeySha256: '', enabled: false, keyAvailable: false}};
  it('已停用且尚未上报的节点可直接打开删除确认，取消不删除，成功后刷新列表', async () => {
    vi.spyOn(center, 'nodes').mockResolvedValueOnce([disabled]).mockResolvedValue([]);
    const remove = vi.spyOn(center, 'remove').mockResolvedValue(undefined);
    render(<Nodes />);
    await screen.findByRole('button', {name: '删除节点 测试节点'});
    await click('删除节点 测试节点');
    const dialog = screen.getByRole('dialog', {name: '删除节点'});
    expect(dialog.textContent).toContain(disabled.wireGuardIp);
    expect(dialog.textContent).toContain('受管 SSH 密钥');
    await click('取消');
    expect(remove).not.toHaveBeenCalled();
    await click('管理 测试节点');
    await click('删除节点');
    await click('确认删除');
    expect(remove).toHaveBeenCalledExactlyOnceWith(disabled.nodeId);
    expect(screen.getByText('暂无节点')).toBeTruthy();
  });
  it('启用中的节点须单独停用，删除受阻时保留节点并显示错误', async () => {
    const enabled = {...disabled, isEnabled: true, state: 'pending' as const};
    vi.spyOn(center, 'nodes').mockResolvedValueOnce([enabled]).mockResolvedValue([disabled]);
    const disable = vi.spyOn(center, 'enable').mockResolvedValue(disabled);
    const remove = vi.spyOn(center, 'remove').mockRejectedValue(new ApiError(409, 'enabled', '仍有在途请求'));
    render(<Nodes />);
    await screen.findByRole('button', {name: '删除节点 测试节点'});
    await click('删除节点 测试节点');
    expect(screen.queryByText('确认删除')).toBeNull();
    expect(disable).not.toHaveBeenCalled();
    await click('先停用节点');
    expect(disable).toHaveBeenCalledExactlyOnceWith(disabled.nodeId, false);
    expect(remove).not.toHaveBeenCalled();
    await click('确认删除');
    expect(screen.getByRole('alert').textContent).toContain('仍有在途请求');
    expect(button('删除节点 测试节点')).toBeTruthy();
  });
});


describe('全站复制', () => {
  const shell = " (\n  echo '$literal'\n)";
  afterEach(() => { Reflect.deleteProperty(document, 'execCommand'); });
  it.each(['缺少接口', '接口拒绝'])('%s 时直接复制完整原文并清理选区', async mode => {
    vi.stubGlobal('navigator', {clipboard: mode === '接口拒绝' ? {writeText: vi.fn().mockRejectedValue(Error('blocked'))} : undefined});
    let selected = '';
    document.execCommand = vi.fn(() => {
      const field = document.activeElement as HTMLTextAreaElement;
      selected = field.value.slice(field.selectionStart, field.selectionEnd);
      return true;
    });
    render(<div role="dialog"><CopyText text={shell} /></div>);
    const trigger = button('复制');
    trigger.focus();
    fireEvent.click(trigger);
    await screen.findByRole('button', {name:'已复制'});
    expect(document.execCommand).toHaveBeenCalledWith('copy');
    expect(selected).toBe(shell);
    expect(document.activeElement).toBe(trigger);
    expect(document.querySelector('textarea')).toBeNull();
  });
  it('两条路径都被禁止时直接选中原文并允许重试', async () => {
    vi.stubGlobal('navigator', {});
    document.execCommand = vi.fn().mockReturnValueOnce(false).mockReturnValue(true);
    render(<CopyText text={shell} />);
    fireEvent.click(button('复制'));
    const field = await screen.findByRole('textbox') as HTMLTextAreaElement;
    await vi.waitFor(() => expect(field.selectionEnd - field.selectionStart).toBe(shell.length));
    expect(screen.queryByText('已复制')).toBeNull();
    fireEvent.click(button('复制'));
    await screen.findByRole('button', {name:'已复制'});
    expect(screen.queryByRole('textbox')).toBeNull();
  });
});

it('已安装节点隐藏安装和更新，异常时可手动重试', async () => {
  const installed = {...node,version:'v1.0.0',targetVersion:'v1.0.0',updateState:'current' as const,
    ssh:{user:'root',port:22,hostKeySha256:'',enabled:false,keyAvailable:false}};
  vi.spyOn(center,'nodes').mockResolvedValue([installed]);
  const check=vi.spyOn(center,'checkNode').mockRejectedValueOnce(new Error('连接失败')).mockResolvedValue({node:installed,latencyMs:16});
  const upgrade=vi.spyOn(center,'upgrade');
  const install=vi.spyOn(center,'install');
  render(<Nodes/>);
  await screen.findByText('在线',{selector:'span.tag'});
  expect(screen.queryByText('检测更新')).toBeNull();
  expect(screen.queryByText('安装')).toBeNull();
  vi.mocked(center.nodes).mockResolvedValue([{...installed,state:'offline'}]);
  await click('刷新');
  await screen.findByText('未重试');
  await click('手动重试');
  await click('手动重试');
  expect(screen.getByText('16 ms')).toBeTruthy();
  expect(check).toHaveBeenCalledTimes(2);
  expect(upgrade).not.toHaveBeenCalled();
  expect(install).not.toHaveBeenCalled();
});


describe('控制台登录方式', () => {
  const props = {offline:'', retry:vi.fn(), login:vi.fn().mockResolvedValue(undefined)};
  it('会话加载后默认动态码，切换到密码时不沿用动态码输入', async () => {
    const totp = vi.spyOn(center, 'hasTotp').mockReturnValue(false);
    const view = render(<Login {...props} loading />);
    expect(screen.queryByLabelText('管理员密码')).toBeNull();
    totp.mockReturnValue(true);
    view.rerender(<Login {...props} loading={false} />);
    const input = screen.getByLabelText('验证器动态码');
    expect(input.getAttribute('autocomplete')).toBe('one-time-code');
    fireEvent.change(input, {target:{value:'000001'}});
    fireEvent.click(screen.getByRole('button',{name:'管理员密码'}));
    expect((screen.getByLabelText('管理员密码') as HTMLInputElement).value).toBe('');
  });
  it('同时可用优先通行密钥，取消后可切换且清除旧提示', async () => {
    vi.spyOn(center, 'hasTotp').mockReturnValue(true);
    vi.spyOn(center, 'hasPasskey').mockReturnValue(true);
    const login = vi.fn().mockRejectedValue(new Error('已取消'));
    render(<Login {...props} login={login} loading={false} />);
    fireEvent.click(screen.getByRole('button',{name:'使用通行密钥登录'}));
    expect((await screen.findByRole('alert')).textContent).toContain('已取消');
    expect(login).toHaveBeenCalledWith(null);
    fireEvent.click(screen.getByRole('button',{name:'动态码'}));
    expect(screen.queryByRole('alert')).toBeNull();
    expect(screen.getByLabelText('验证器动态码')).toBeTruthy();
  });
  it('无其他方式时仅展示密码，设置页不再显示登录来源', async () => {
    const view=render(<Login {...props} loading={false} />);
    expect(screen.getByLabelText('管理员密码')).toBeTruthy();
    expect(screen.queryByRole('group',{name:'登录方式'})).toBeNull();
    vi.spyOn(center,'totp').mockResolvedValue({enabled:true});
    vi.spyOn(center,'passkey').mockResolvedValue({enabled:true,available:false});
    view.rerender(<Security />);
    expect(await screen.findByText('解除通行密钥')).toBeTruthy();
    expect(screen.queryByText(/登录来源|一门/)).toBeNull();
  });
});
