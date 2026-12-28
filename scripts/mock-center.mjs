#!/usr/bin/env node
/**
 * Local-only mock Center API server for side-by-side frontend UI preview.
 * Listens strictly on 127.0.0.1:18780 with synthetic, non-sensitive demo data.
 */
import http from 'node:http';
import crypto from 'node:crypto';

const PORT = Number(process.env.MOCK_PORT || 18780);
const HOST = '127.0.0.1';

const now = Date.now();
const iso = (offsetMs) => new Date(now + offsetMs).toISOString();
const DAY = 86400 * 1000;
const HOUR = 3600 * 1000;

const MODELS = [
  'deepseek-v4.1-flash',
  'deepseek-v4-flash',
  'kimi-k3.1-pro',
  'glm-5.3',
  'glm-5.3-flash',
  'hy4flash-free',
  'hy3',
  'mimo-v2.6-pro',
  'space-bunny',
  'auto',
];

let authenticated = true;
let checkinPlan = {enabled:true,login:true,hours:[9,21]};
const checkinLogs = [];
let rules = {version:1,mode:'passthrough',prompt:'',replaceIdentity:true,identity:'You are CodeBuddy Code.',historyTurns:0,stripNames:false,blockedModels:[]};
let assets = {version:1,mode:'local',baseUrl:'',effectiveUrl:''};
const enrollments = new Map();
function previewEnrollment(node, rotate = false) {
  const command = `# WorkBuddy Mesh · 本地预览，不会安装或连接主机
${rotate ? `# ${node.wireGuardIp} · ${crypto.randomBytes(4).toString('hex')}\n` : ''}printf '%s\\n' 'Worker preview: ${node.wireGuardIp}'`;
  enrollments.set(node.nodeId, command);
  return {...node, installerUrl:'https://demo.invalid/enroll.sh', enrollCommand: command};
}
const csrfToken = 'mock-csrf-demo-token';

const nodes = [
  {
    nodeId: 'j4125-local',
    name: 'J4125 本地节点',
    wireGuardIp: '10.77.61.1',
    isEnabled: true,
    state: 'online',
    certificateSha256: 'a1b2c3d4e5f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8f90',
    version: 'v0.2.2',
    arch: 'amd64',
    lastSeenAt: iso(-12000),
    uptimeSeconds: 412800,
    ssh: {user: 'root', port: 22, hostKeySha256: 'SHA256:MockHostKeyJ4125Fingerprint00000000000000001', enabled: true, keyAvailable: true},
  },
  {
    nodeId: 'aliyun-beijing',
    name: '北京阿里云节点',
    wireGuardIp: '10.77.61.2',
    isEnabled: true,
    state: 'online',
    certificateSha256: 'b2c3d4e5f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8f90a1',
    version: 'v0.2.2',
    arch: 'amd64',
    lastSeenAt: iso(-8000),
    uptimeSeconds: 289400,
    ssh: {user: 'root', port: 22, hostKeySha256: 'SHA256:MockHostKeyBeijingFingerprint000000000000002', enabled: true, keyAvailable: true},
  },
  {
    nodeId: 'ningbo-edge',
    name: '宁波浪浪云节点',
    wireGuardIp: '10.77.61.4',
    isEnabled: true,
    state: 'online',
    certificateSha256: 'c3d4e5f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8f90a1b2',
    version: 'v0.2.2',
    arch: 'amd64',
    lastSeenAt: iso(-18000),
    uptimeSeconds: 172300,
    ssh: {user: 'root', port: 22, hostKeySha256: '', enabled: true, keyAvailable: false},
  },
  {
    nodeId: 'arm-box-01', managed:true,
    name: '备用 ARM 盒子',
    wireGuardIp: '10.77.61.5',
    isEnabled: true,
    state: 'pending',
    certificateSha256: '',
    version: '',
    arch: 'arm64',
    lastSeenAt: null,
    uptimeSeconds: 0,
    ssh: {user: 'root', port: 22, hostKeySha256: '', enabled: false, keyAvailable: false},
  },
];

for (const n of nodes) if (n.managed && n.state === 'pending') previewEnrollment(n);
for (const [i,n] of nodes.slice(0,3).entries()) {
  const hourly = Array.from({length:24},(_,j)=>i===2 && j>=22 ? 0 : j===6+i ? 85 : j===7+i ? 95 : 100);
  Object.assign(n,{
    machine:{os:['Debian 12','Linux','Armbian / Ubuntu 24.04'][i],kernel:'6.6.51',cpus:[4,2,4][i],memoryMiB:[8192,2048,512][i],mode:i===1?'docker':'binary',
      egress:{ip:`203.0.113.${10+i}`,location:['中国 浙江 宁波','中国 北京','中国 江苏 南京'][i],isp:['电信','联通','移动'][i],checkedAt:iso(i===2?-2*HOUR:-60000)}},
    remark:i===0?'二楼机柜 · 主节点':'',
    arch:i===2?'arm64':'amd64', protocol:1, targetVersion:'v1.0.0',version:i===1?'v0.9.1':'v1.0.0',
    updateState:i===1?'available':'current',sla:{start:iso(-DAY),online:Math.round(hourly.reduce((a,b)=>a+b,0)*.6),samples:1440,hourly},
  });
}
Object.assign(nodes[2], {state:'offline', lastSeenAt:iso(-2*HOUR)});
const accounts = [
  {
    label: '演示主力号-01',
    nodeId: 'j4125-local',
    isEnabled: true,
    generatedAt: iso(-15000),
    availability: 'ready',
    availableCredits: '4820.50',
    nextExpiry: iso(18 * HOUR),
    account: {
      accountRef: 'demo-cn-acct-01',
      modelLimits:{'glm-5.3':iso(HOUR),'deepseek-v4.1-flash':iso(4*HOUR)},
      modelLimitInfo:{
        'glm-5.3':{startedAt:iso(-HOUR),reason:'modelLimited'},
        'deepseek-v4.1-flash':{startedAt:iso(-2*HOUR),reason:'modelUnavailable'},
      },
      ownerEpoch: 3,
      state: 'ready',
      models: MODELS,
      capacity: 3,
      inFlight: 1,
      quotaObservedAt: iso(-90000),
      packages: [
        {packageRef: 'pkg-demo-expiring-a', remainingCredits: '620.50', expiresAt: iso(18 * HOUR)},
        {packageRef: 'pkg-demo-monthly-b', remainingCredits: '4200.00', expiresAt: iso(24 * DAY)},
      ],
    },
  },
  {
    label: '演示临期号-02',
    nodeId: 'j4125-local',
    isEnabled: true,
    generatedAt: iso(-15000),
    availability: 'ready',
    availableCredits: '2150.00',
    nextExpiry: iso(2.4 * DAY),
    account: {
      accountRef: 'demo-cn-acct-02',
      ownerEpoch: 2,
      state: 'ready',
      models: MODELS.slice(0, 8),
      capacity: 3,
      inFlight: 0,
      quotaObservedAt: iso(-120000),
      packages: [
        {packageRef: 'pkg-demo-promo-c', remainingCredits: '950.00', expiresAt: iso(2.4 * DAY)},
        {packageRef: 'pkg-demo-base-d', remainingCredits: '1200.00', expiresAt: iso(19 * DAY)},
      ],
    },
  },
  {
    label: '北京节点号-A',
    nodeId: 'aliyun-beijing',
    isEnabled: true,
    generatedAt: iso(-10000),
    availability: 'busy',
    availableCredits: '5604.25',
    nextExpiry: iso(5.6 * DAY),
    account: {
      accountRef: 'demo-cn-acct-03',
      ownerEpoch: 1,
      state: 'busy',
      models: MODELS,
      capacity: 2,
      inFlight: 2,
      quotaObservedAt: iso(-60000),
      packages: [
        {packageRef: 'pkg-demo-bj-1', remainingCredits: '1604.25', expiresAt: iso(5.6 * DAY)},
        {packageRef: 'pkg-demo-bj-2', remainingCredits: '4000.00', expiresAt: iso(38 * DAY)},
      ],
    },
  },
  {
    label: '宁波演示号-01',
    nodeId: 'ningbo-edge',
    isEnabled: true,
    generatedAt: iso(-2 * HOUR),
    availability: 'offline',
    availableCredits: '5845.75',
    nextExpiry: iso(27 * DAY),
    account: {
      accountRef: 'demo-cn-acct-04',
      ownerEpoch: 1,
      state: 'ready',
      models: MODELS.slice(0, 9),
      capacity: 3,
      inFlight: 0,
      quotaObservedAt: iso(-2 * HOUR),
      packages: [
        {packageRef: 'pkg-demo-nb-1', remainingCredits: '5845.75', expiresAt: iso(27 * DAY)},
      ],
    },
  },
  {
    label: '待刷新复核号',
    nodeId: 'aliyun-beijing',
    isEnabled: true,
    generatedAt: iso(-10000),
    availability: 'refresh_unknown',
    availableCredits: null,
    nextExpiry: null,
    account: {
      accountRef: 'demo-cn-acct-05',
      ownerEpoch: 4,
      state: 'refresh_unknown',
      models: MODELS.slice(0, 6),
      capacity: 2,
      inFlight: 0,
      quotaObservedAt: null,
      packages: null,
    },
  },
  {
    label: '手动停用备用号',
    nodeId: 'j4125-local',
    isEnabled: false,
    generatedAt: iso(-15000),
    availability: 'disabled',
    availableCredits: '1320.00',
    nextExpiry: iso(41 * DAY),
    account: {
      accountRef: 'demo-cn-acct-06',
      ownerEpoch: 1,
      state: 'disabled',
      models: MODELS.slice(0, 5),
      capacity: 2,
      inFlight: 0,
      quotaObservedAt: iso(-600000),
      packages: [
        {packageRef: 'pkg-demo-idle-1', remainingCredits: '1320.00', expiresAt: iso(41 * DAY)},
      ],
    },
  },
];

// Credential lifetime is independent of credit package expiry.
[18.7, 26, 18.7, 15.5, null, 19.1].forEach((days, index) => {
  if (days != null) accounts[index].account.credentialExpiresAt = iso(days * DAY);
});

function demoFlow(weekly) {
  const end = weekly ? Math.floor((now + 8 * HOUR) / DAY) * DAY - 8 * HOUR : Math.floor(now / HOUR) * HOUR;
  const income = weekly ? [20800, 0, 21200, 21400, 21200, 21300, 800] :
    Array.from({length: 24}, (_, i) => [2, 9, 14, 19].includes(i) ? 8500 + i * 140 : 0);
  const expense = weekly ? [2700, 44200, 6000, 250, 300, 250, 236] :
    income.map((_, i) => Math.round(1200 * (1 + Math.sin(i * 1.3))) + (i === 6 ? 8100 : 0));
  const values = (a, b) => ({income: String(a / 100), expense: String(b / 100), net: String((a-b) / 100)});
  const sum = xs => xs.reduce((s, n) => s+n, 0);
  return {
    points: income.map((n, i) => ({at: new Date(end + (i+1-income.length) * (weekly ? DAY : HOUR)).toISOString(), ...values(n, expense[i])})),
    total: values(sum(income), sum(expense)),
  };
}

let policy = {
  advanced: {
    accountLimit:5,limitAction:"warn",concurrency:3, softSeconds:600, backoffSeconds:7200, emptySeconds:0,
    failures:3, breakSeconds:1800, breakMaxSeconds:21600, firstSeconds:120,
    reasoningFallback:true, gzip:true, http2:false, forwardIp:false,
    userAgent:'WorkBuddyMesh/0.2', clientName:'WorkBuddyMesh', clientVersion:'', cliVersion:'',
    cleanupSeconds:300, creditFloor:0, idleWeight:0.5, idleMax:5, expiryHours:168,
    exploreSeconds:1800, bodyMiB:0, aliases:{},prices:{},
  },
  version: 3,
  strategy: 'earliest_expiry',
  stickySeconds: 900,
  snapshotTtlSeconds: 90,
  quotaTtlSeconds: 600,
};

const apiKeys = [
  {
    keyId: 'key-demo-01',
    name: 'CLIProxyAPI 生产对接（演示）',
    prefix: 'wbm_demo_cpa',
    models: ['deepseek-v4.1-flash', 'kimi-k3.1-pro', 'glm-5.3', 'hy4flash-free'],
    isRevoked: false,
  },
  {
    keyId: 'key-demo-02',
    name: '本地开发调试',
    prefix: 'wbm_demo_dev',
    models: ['deepseek-v4.1-flash', 'hy4flash-free'],
    isRevoked: false,
  },
  {
    keyId: 'key-demo-03',
    name: '已废弃旧测试密钥',
    prefix: 'wbm_demo_old',
    models: ['hy3'],
    isRevoked: true,
  },
];

const executions = [];
const demoModels = ['deepseek-v4.1-flash', 'kimi-k3.1-pro', 'glm-5.3', 'hy4flash-free', 'mimo-v2.6-pro'];
const demoTargets = [
  ['j4125-local', 'demo-cn-acct-01'],
  ['j4125-local', 'demo-cn-acct-02'],
  ['aliyun-beijing', 'demo-cn-acct-03'],
  ['ningbo-edge', 'demo-cn-acct-04'],
];

for (let i = 0; i < 64; i++) {
  const createdMs = i < 26 ? -i*0.73*HOUR : -(i-23)*7*HOUR;
  const [nodeId, accountRef] = demoTargets[i % demoTargets.length];
  const model = demoModels[i % demoModels.length];
  const isFail = i % 13 === 4;
  const isPending = !isFail && i < 3;
  const isFree = model === 'hy4flash-free';
  const inputTokens = isFail ? 0 : 1200 + ((i * 379) % 8400);
  const outputTokens = isFail ? 0 : 320 + ((i * 211) % 2400);
  const credits = isFail || isFree ? '0' : isPending ? null : ((inputTokens * 0.0004 + outputTokens * 0.0012).toFixed(2));
  const settlement = isFail || isFree ? 'no_charge' : isPending ? 'pending' : 'confirmed';
  const key=apiKeys[i%apiKeys.length];
  executions.push({
    keyId:key.keyId,keyName:key.name,keyPrefix:key.prefix,
    executionId: `exec-demo-${String(1000 + i)}`,
    requestId: `req-demo-${String(2026121400 + i)}`,
    nodeId,
    epoch: 2,
    accountRef,
    ownerEpoch: 1,
    model,
    createdAt: iso(createdMs),
    deadline: iso(createdMs + 120000),
    state: 'finished',
    slotReleasedAt: iso(createdMs + 4200),
    settlement,
    receipt: {
      executionId: `exec-demo-${String(1000 + i)}`,
      requestId: `req-demo-${String(2026121400 + i)}`,
      nodeId,
      epoch: 2,
      accountRef,
      ownerEpoch: 1,
      actualAccountRef: accountRef,
      outcome: isFail ? 'failed' : 'succeeded',
      phase: 'finished',
      finishedAt: iso(createdMs + 4100),
      errorCode: isFail ? 'upstream_rate_limit' : null,
      usage: {inputTokens, outputTokens, credits},
    },
  });
}

const auditEvents = [
  {time: iso(-5 * 60000), action: 'login', nodeId: '', result: 'success'},
  {time: iso(-35 * 60000), action: 'account.label', nodeId: 'j4125-local', result: 'success'},
  {time: iso(-2 * HOUR), action: 'policy.update', nodeId: '', result: 'success'},
  {time: iso(-5 * HOUR), action: 'key.create', nodeId: '', result: 'success'},
  {time: iso(-9 * HOUR), action: 'authorization.authorized', nodeId: 'ningbo-edge', result: 'success'},
  {time: iso(-14 * HOUR), action: 'node.confirm', nodeId: 'ningbo-edge', result: 'success'},
  {time: iso(-1 * DAY), action: 'ssh.open', nodeId: 'aliyun-beijing', result: 'success'},
  {time: iso(-1 * DAY - 3 * HOUR), action: 'worker.start', nodeId: 'aliyun-beijing', result: 'success'},
  {time: iso(-2 * DAY), action: 'account.disable', nodeId: 'j4125-local', result: 'success'},
  {time: iso(-3 * DAY), action: 'node.create', nodeId: 'arm-box-01', result: 'success'},
];

const authTasks = new Map();

function computeOverview() {
  let known = 0;
  let unknownBalances = 0;
  for (const a of accounts) {
    if (a.availableCredits == null) unknownBalances++;
    else known += Number(a.availableCredits);
  }
  const inputTokens = executions.reduce((s, e) => s + (e.receipt?.usage?.inputTokens ?? 0), 0);
  const outputTokens = executions.reduce((s, e) => s + (e.receipt?.usage?.outputTokens ?? 0), 0);
  const confirmed = executions.reduce((s, e) => {
    if (e.settlement !== 'confirmed') return s;
    const c = e.supplement?.credits ?? e.receipt?.usage?.credits ?? '0';
    return s + Number(c);
  }, 0);
  return {
    asOf: new Date().toISOString(),
    onlineNodes: nodes.filter((n) => n.state === 'online').length,
    readyAccounts: accounts.filter((a) => a.availability === 'ready').length,
    unknownBalances,
    knownCredits: known.toFixed(2),
    pendingCount: executions.filter((e) => e.settlement === 'pending').length,
    models: MODELS,
    requestCount: executions.length,
    inputTokens,
    outputTokens,
    confirmedCredits: confirmed.toFixed(2),
  };
}

function send(res, status, data) {
  if (status === 204) {
    res.writeHead(204);
    res.end();
    return;
  }
  const body = JSON.stringify(data);
  res.writeHead(status, {
    'Content-Type': 'application/json; charset=utf-8',
    'Cache-Control': 'no-store',
  });
  res.end(body);
}

async function readJson(req) {
  const chunks = [];
  for await (const chunk of req) chunks.push(chunk);
  if (!chunks.length) return {};
  return JSON.parse(Buffer.concat(chunks).toString('utf8'));
}

function demoUsage(start,end){
 const empty=()=>({requests:0,successful:0,failed:0,input:0,output:0,missing:0,cost:0,priced:0,credits:0,pending:0});
 const out={today:empty(),week:empty(),period:empty(),buckets:{},models:{},keys:{},nodes:{},accounts:{},pairs:{}};
 const cn=new Date(Date.now()+8*HOUR),today=cn.toISOString().slice(0,10),monday=new Date(cn.getTime()-((cn.getUTCDay()+6)%7)*DAY).toISOString().slice(0,10);
 for(const e of executions){
  const dt=new Date(Date.parse(e.createdAt)+8*HOUR).toISOString(),date=dt.slice(0,10),v=e.receipt.usage;
  const inc=r=>{r.requests++;r[e.receipt.outcome==='failed'?'failed':'successful']++;r.input+=v.inputTokens;r.output+=v.outputTokens;if(e.settlement==='pending')r.pending++;else r.credits+=Number(v.credits);if(e.model.startsWith('deepseek')){r.cost+=(2*v.inputTokens+8*v.outputTokens)/1e6;r.priced++}};
  if(date===today)inc(out.today);if(date>=monday)inc(out.week);if(date<start || date>end)continue;
  inc(out.period);const bucket=start===end?dt.slice(11,13)+':00':date;
  const group=(rows,key,name,detail='')=>inc(rows[key]??={...empty(),name,detail});
  group(out.buckets,bucket,bucket);group(out.models,e.model,e.model);group(out.keys,e.keyId,e.keyName,e.keyId);group(out.nodes,e.nodeId,e.nodeId);
  group(out.accounts,date+e.accountRef,e.accountRef,date);group(out.pairs,e.accountRef+e.model,e.accountRef,e.model);
 }return out;
}
const server = http.createServer(async (req, res) => {
  try {
    const url = new URL(req.url || '/', `http://${HOST}:${PORT}`);
    const path = url.pathname;
    const method = req.method || 'GET';

    if (path === '/api/v1/session') {
      if (method === 'GET') return send(res, 200, {isAuthenticated: authenticated, csrfToken});
      if (method === 'POST') {
        await readJson(req);
        authenticated = true;
        return send(res, 200, {isAuthenticated: true, csrfToken});
      }
      if (method === 'DELETE') {
        authenticated = false;
        return send(res, 204);
      }
    }

    if (!authenticated) {
      return send(res, 401, {errorCode: 'unauthenticated', message: '请先登录'});
    }

    if(path==='/api/v1/usage')return send(res,200,demoUsage(url.searchParams.get('start'),url.searchParams.get('end')));
    if(path==='/api/v1/settings/passkey')return send(res,200,{enabled:false,available:false});
    if(path==='/api/v1/settings/totp')return send(res,200,{enabled:false,demo:true});
    if(path==='/api/v1/account-capacity')return send(res,200,{limit:policy.advanced.accountLimit,action:policy.advanced.limitAction,counts:Object.fromEntries(nodes.map(n=>[n.nodeId,accounts.filter(a=>a.nodeId===n.nodeId).length])),pending:{}});
    if (path === '/api/v1/settings/requests') {
      if (method === 'PUT') rules = {...await readJson(req), version:rules.version+1};
      return send(res,200,rules);
    }
    if (path === '/api/v1/settings/cdn' && method === 'PUT') {
      const {mode,baseUrl}=await readJson(req);
      assets={mode,baseUrl,effectiveUrl:baseUrl,version:assets.version+1};
      return send(res,200,assets);
    }
    const manifest = {centerVersion:'v1.2.0',version:'v1.0.0'};
    if (path === '/api/v1/releases/sync' && method === 'POST') return send(res,200,{manifest,applied:true});
    if (path === '/api/v1/settings') {
      const workerVersions = [];
      for (const n of nodes.filter(n=>n.certificateSha256)) {
        const group = workerVersions.find(w=>w.version===n.version && w.protocol===n.protocol);
        if (group) group.count++;
        else workerVersions.push({version:n.version,protocol:n.protocol,count:1,state:n.updateState});
      }
      return send(res,200,{centerVersion:manifest.centerVersion,centerUpdateState:'current',workerVersions,
        minimumWorkerVersion:'v0.2.2',supportedProtocols:[1],activeRelease:manifest,autoEnroll:true,assets,
        settings:{manifestUrl:'https://example.invalid/latest.json'}});
    }
    if (path === '/api/v1/trend') {
      const weekly = url.searchParams.get('range') === '7d';
      const length = weekly ? 28 : 24;
      const points = Array.from({length},(_,i)=>({
        at: iso((i-length+1)*HOUR*(weekly?6:1)),
        balance: String(Math.round(21700-110*i+230*Math.sin(i)+(i>13?980:0))),
        cost: String(i*7+29), unknown: 0,
      }));
      const {model,nodeId,accountRef}=executions[4];
      return send(res,200,{points,flow:demoFlow(weekly),limits:[{model,nodeId,accountRef,until:new Date(Date.now()+60000).toISOString()}]});
    }
    if (path === '/api/v1/models/refresh' || path === '/api/v1/models/catalog') {
      return send(res,200,{models:MODELS,source:'demo',updatedAt:null,cached:false,attempts:0,partial:false,stopped:false});
    }
    if (path === '/api/v1/overview' && method === 'GET') {
      return send(res, 200, computeOverview());
    }

    if (path === '/api/v1/nodes' && method === 'GET') {
      return send(res, 200, nodes);
    }

    if (path === '/api/v1/nodes' && method === 'POST') {
      const body = await readJson(req);
      const created = {
        nodeId: body.nodeId || `worker-${crypto.randomBytes(2).toString('hex')}`,
        name: body.name || '新节点',
        remark: body.remark?.trim() || '',
        wireGuardIp: body.wireGuardIp || `10.77.61.${nodes.length+5}`,
        managed: !!body.auto,
        isEnabled: true,
        state: 'pending',
        certificateSha256: '',
        version: '',
        arch: 'amd64',
        lastSeenAt: null,
        uptimeSeconds: 0,
        ssh: {user: 'root', port: 22, hostKeySha256: '', enabled: false, keyAvailable: false},
      };
      nodes.unshift(created);
      auditEvents.unshift({time: new Date().toISOString(), action: 'node.create', nodeId: created.nodeId, result: 'success'});
      return send(res, 201, created.managed ? previewEnrollment(created) : created);
    }

    const nodeMatch = path.match(/^\/api\/v1\/nodes\/([^/]+)(\/.*)?$/);
    if (nodeMatch) {
      const nodeId = decodeURIComponent(nodeMatch[1]);
      const sub = nodeMatch[2] || '';
      const node = nodes.find((n) => n.nodeId === nodeId);
      if (!node) return send(res, 404, {errorCode: 'not_found', message: '节点不存在'});

      if (sub === '/remark' && method === 'PUT') {
        const body = await readJson(req);
        if (typeof body?.remark !== 'string' || [...body.remark.trim()].length > 256 || body.remark.includes('\0') || Object.keys(body).length !== 1) {
          return send(res, 400, {errorCode:'invalid_remark', message:'请提供不超过 256 个字符的备注'});
        }
        node.remark = body.remark.trim();
        auditEvents.unshift({time:new Date().toISOString(),action:'node.remark',nodeId,result:'success'});
        return send(res, 200, node);
      }
      if (sub === '/name' && method === 'PUT') {
        const body = await readJson(req);
        const name = typeof body?.name === 'string' ? body.name.trim() : '';
        if (!name || [...name].length > 80 || /[\r\n\x00]/.test(name) || Object.keys(body).length !== 1) {
          return send(res, 400, {errorCode: 'invalid_name', message: '请填写 1 至 80 个字符的节点名称'});
        }
        node.name = name;
        auditEvents.unshift({time: new Date().toISOString(), action: 'node.rename', nodeId, result: 'success'});
        return send(res, 200, node);
      }
      if (sub === '/check' && method === 'POST') {
        if (node.state === 'offline') return send(res,502,{errorCode:'unreachable',message:'无法连接 Worker，请检查 WireGuard、证书及 Worker 服务。'});
        return send(res,200,{node,latencyMs:nodeId==='j4125-local'?3:36});
      }
      if (sub === '/upgrade' && method === 'POST') {
        Object.assign(node,{version:node.targetVersion,updateState:'current'});
        return send(res,200,{version:node.version});
      }
      if ((sub === '/enrollment' || sub === '/reissue') && method === 'POST') {
        if (!node.managed || node.state !== 'pending') return send(res,409,{message:'节点不在待接入状态'});
        if (sub === '/enrollment') {
          const enrollCommand = enrollments.get(nodeId);
          return enrollCommand ? send(res,200,{enrollCommand}) : send(res,204);
        }
        if ((await readJson(req)).replaceWireGuard !== true) return send(res,400,{message:'请确认作废旧配置'});
        return send(res,200,previewEnrollment(node,true));
      }
      if (sub === '/pair' && method === 'POST') {
        enrollments.delete(nodeId);
        Object.assign(node, {certificateSha256:'demo',state:'online',version:'dev',lastSeenAt:iso(0)});
        return send(res,200,node);
      }
      if (!sub && method === 'PATCH') {
        const body = await readJson(req);
        node.isEnabled = !!body.isEnabled;
        node.state = node.isEnabled ? (node.certificateSha256 ? 'online' : 'pending') : 'disabled';
        return send(res, 200, node);
      }
      if (!sub && method === 'DELETE') {
        enrollments.delete(nodeId);
        const idx = nodes.indexOf(node);
        if (idx >= 0) nodes.splice(idx, 1);
        return send(res, 204);
      }
      if (sub === '/install' && method === 'GET') {
        return send(res, 200, {
          releaseReady: true,
          detail: '本地演示环境：以下为模拟生成的 v0.2.2 双模式安装命令。',
          command: `curl -fsSL https://demo-bucket.invalid/v0.2.2/install.sh | sudo sh -s -- --node ${node.nodeId} --ip ${node.wireGuardIp}`,
          config: JSON.stringify({nodeId: node.nodeId, listen: `${node.wireGuardIp}:18782`, centerUrl: 'https://10.77.61.1:18781'}, null, 2),
        });
      }
      if (sub === '/confirm' && method === 'POST') {
        const body = await readJson(req);
        node.certificateSha256 = body.certificateSha256 || '';
        node.state = 'online';
        node.version = 'v0.2.2';
        node.lastSeenAt = new Date().toISOString();
        return send(res, 200, node);
      }
      if (sub === '/ssh' && method === 'PUT') {
        const body = await readJson(req);
        node.ssh = {...node.ssh, user: body.user, port: body.port, hostKeySha256: body.hostKeySha256, enabled: !!body.enabled};
        return send(res, 200, node);
      }
      if (sub === '/authorizations' && method === 'POST') {
        const id = `auth_demo_${crypto.randomBytes(4).toString('hex')}`;
        const task = {
          authorizationId: id,
          nodeId,
          expiresAt: new Date(Date.now() + 120000).toISOString(),
          status: 'pending',
          verificationUri: `https://www.workbuddy.cn/login?state=${id}`,
          polls: 0,
        };
        authTasks.set(id, task);
        return send(res, 200, task);
      }
    }

    const authMatch = path.match(/^\/api\/v1\/authorizations\/([^/]+)$/);
    if (authMatch) {
      const id = decodeURIComponent(authMatch[1]);
      if (method === 'DELETE') {
        authTasks.delete(id);
        return send(res, 204);
      }
      if (method === 'GET') {
        const task = authTasks.get(id);
        if (!task) return send(res, 404, {errorCode: 'not_found', message: '任务不存在'});
        if (Date.now() >= Date.parse(task.expiresAt)) {
          task.status = 'expired';
          delete task.verificationUri;
        }
        task.polls++;
        return send(res, 200, {
          authorizationId: task.authorizationId,
          nodeId: task.nodeId,
          expiresAt: task.expiresAt,
          status: task.status,
          verificationUri: task.verificationUri,
        });
      }
    }

    if (path === '/api/v1/checkins') {
      if (method==='POST') {
        const {accountRefs}=await readJson(req);
        let queued=0;
        for (const a of accounts) {
          const {accountRef}=a.account;
          if (!accountRefs.includes(accountRef) || a.checkin) continue;
          a.checkin={accountRef,source:'manual',state:'success',at:new Date().toISOString()};
          checkinLogs.unshift(a.checkin);
          queued++;
        }
        return send(res,202,{queued,skipped:accountRefs.length-queued});
      }
      const ref=url.searchParams.get('accountRef');
      return send(res,200,{plan:checkinPlan,logs:checkinLogs.filter(l=>!ref||l.accountRef===ref)});
    }
    if (path === '/api/v1/settings/checkin' && method==='PUT') {
      checkinPlan=await readJson(req);
      return send(res,200,checkinPlan);
    }
    if (path === '/api/v1/accounts' && method === 'GET') {
      return send(res, 200, accounts);
    }

    const acctMatch = path.match(/^\/api\/v1\/accounts\/([^/]+)(\/.*)?$/);
    if (acctMatch) {
      const ref = decodeURIComponent(acctMatch[1]);
      const sub = acctMatch[2] || '';
      const row = accounts.find((a) => a.account.accountRef === ref);
      if (!row) return send(res, 404, {errorCode: 'not_found', message: '账号不存在'});

      if (sub === '/label' && method === 'PUT') {
        const body = await readJson(req);
        row.label = String(body.label ?? '');
        return send(res, 204);
      }
      if (!sub && method === 'PATCH') {
        const body = await readJson(req);
        row.isEnabled = !!body.isEnabled;
        row.availability = row.isEnabled ? 'ready' : 'disabled';
        row.account.state = row.isEnabled ? 'ready' : 'disabled';
        return send(res, 204);
      }
      if (sub === '/packages' && method === 'GET') {
        return send(res, 200, row.account.packages);
      }
    }

    if (path === '/api/v1/policy') {
      if (method === 'GET') return send(res, 200, policy);
      if (method === 'PUT') {
        const body = await readJson(req);
        if (body.version !== policy.version) return send(res,409,{error:{code:'conflict',message:'策略已更改'}});
        const bodyMiB = body.advanced?.bodyMiB;
        if (body.advanced && (!Number.isInteger(bodyMiB) || bodyMiB < 0 || bodyMiB > 2 ** 43 - 1)) {
          return send(res,400,{error:{code:'invalid_body',message:'请求体上限须为 0 或可换算为 64 位字节数的正整数'}});
        }
        policy = {...policy,...body, version: policy.version + 1};
        auditEvents.unshift({time: new Date().toISOString(), action: 'policy.update', nodeId: '', result: 'success'});
        return send(res, 200, policy);
      }
    }

    if (path === '/api/v1/keys') {
      if (method === 'GET') return send(res, 200, apiKeys);
      if (method === 'POST') {
        const body = await readJson(req);
        const id = `key-demo-${crypto.randomBytes(3).toString('hex')}`;
        const secret = `wbm_demo_${crypto.randomBytes(12).toString('hex')}`;
        const key = {
          keyId: id,
          name: body.name || '未命名密钥',
          prefix: secret.slice(0, 14),
          models: Array.isArray(body.models) ? body.models : [],
          isRevoked: false,
        };
        apiKeys.unshift(key);
        auditEvents.unshift({time: new Date().toISOString(), action: 'key.create', nodeId: '', result: 'success'});
        return send(res, 200, {key, secret});
      }
    }

    const keyMatch = path.match(/^\/api\/v1\/keys\/([^/]+)$/);
    if (keyMatch && method === 'DELETE') {
      const id = decodeURIComponent(keyMatch[1]);
      const k = apiKeys.find((item) => item.keyId === id);
      if (k) k.isRevoked = true;
      return send(res, 204);
    }

    if (path === '/api/v1/executions' && method === 'GET') {
      const settlement = url.searchParams.get('settlement') || '';
      const requestId = url.searchParams.get('requestId') || '';
      const limit = Math.min(200, Math.max(1, Number(url.searchParams.get('limit') || 50)));
      const offset = Number(url.searchParams.get('cursor') || 0);
      const filtered = executions.filter(
        (e) => (!settlement || e.settlement === settlement) && (!requestId || e.requestId === requestId)
          && ['keyId','accountRef','nodeId','model'].every(k=>!url.searchParams.get(k)||url.searchParams.get(k)===e[k])
          && (!url.searchParams.get('from') || e.createdAt >= url.searchParams.get('from'))
          && (!url.searchParams.get('to') || e.createdAt < url.searchParams.get('to')),
      );
      const slice = filtered.slice(offset, offset + limit);
      const nextCursor = offset + limit < filtered.length ? String(offset + limit) : null;
      return send(res, 200, {items: slice, nextCursor});
    }

    const execSettle = path.match(/^\/api\/v1\/executions\/([^/]+)\/settlement$/);
    if (execSettle && method === 'PUT') {
      const id = decodeURIComponent(execSettle[1]);
      const body = await readJson(req);
      const row = executions.find((e) => e.executionId === id);
      if (!row) return send(res, 404, {errorCode: 'not_found', message: '执行记录不存在'});
      row.settlement = 'confirmed';
      row.supplement = {evidenceRef: body.evidenceRef, credits: body.credits};
      row.supplementedAt = new Date().toISOString();
      return send(res, 204);
    }

    if (path === '/api/v1/audit' && method === 'GET') {
      return send(res, 200, auditEvents);
    }

    return send(res, 404, {errorCode: 'not_found', message: `未找到接口：${method} ${path}`});
  } catch (err) {
    return send(res, 500, {errorCode: 'internal', message: err instanceof Error ? err.message : '模拟后端错误'});
  }
});

server.listen(PORT, HOST, () => {
  console.log(`Mock Mesh Center listening on http://${HOST}:${PORT}`);
});
