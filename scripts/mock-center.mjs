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
  'cn:deepseek-v4.1-flash',
  'cn:deepseek-v4-flash',
  'cn:kimi-k3.1-pro',
  'cn:glm-5.3',
  'cn:glm-5.3-flash',
  'cn:hy4flash-free',
  'cn:hy3',
  'cn:mimo-v2.6-pro',
  'cn:space-bunny',
  'cn:auto',
];

let authenticated = true;
let rules = {version:1,mode:'passthrough',prompt:'',replaceIdentity:false,identity:'',historyTurns:0,stripNames:false,blockedModels:[]};
let assets = {version:1,mode:'local',baseUrl:'',effectiveUrl:''};
function previewEnrollment(node) {
  return {...node, installerUrl:'https://demo.invalid/enroll.sh',
    enrollCommand: `# WorkBuddy Mesh · 本地预览，不会安装或连接主机
printf '%s\\n' 'Worker preview: ${node.wireGuardIp}'`};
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
    nodeId: 'arm-box-01',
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
    generatedAt: iso(-20000),
    availability: 'ready',
    availableCredits: '5845.75',
    nextExpiry: iso(27 * DAY),
    account: {
      accountRef: 'demo-cn-acct-04',
      ownerEpoch: 1,
      state: 'ready',
      models: MODELS.slice(0, 9),
      capacity: 3,
      inFlight: 1,
      quotaObservedAt: iso(-45000),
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

let policy = {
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
    models: ['cn:deepseek-v4.1-flash', 'cn:kimi-k3.1-pro', 'cn:glm-5.3', 'cn:hy4flash-free'],
    isRevoked: false,
  },
  {
    keyId: 'key-demo-02',
    name: '本地开发调试',
    prefix: 'wbm_demo_dev',
    models: ['cn:deepseek-v4.1-flash', 'cn:hy4flash-free'],
    isRevoked: false,
  },
  {
    keyId: 'key-demo-03',
    name: '已废弃旧测试密钥',
    prefix: 'wbm_demo_old',
    models: ['cn:hy3'],
    isRevoked: true,
  },
];

const executions = [];
const demoModels = ['cn:deepseek-v4.1-flash', 'cn:kimi-k3.1-pro', 'cn:glm-5.3', 'cn:hy4flash-free', 'cn:mimo-v2.6-pro'];
const demoTargets = [
  ['j4125-local', 'demo-cn-acct-01'],
  ['j4125-local', 'demo-cn-acct-02'],
  ['aliyun-beijing', 'demo-cn-acct-03'],
  ['ningbo-edge', 'demo-cn-acct-04'],
];

for (let i = 0; i < 64; i++) {
  const dayOffset = Math.floor(i / 5);
  const createdMs = -(dayOffset * DAY + (i % 5) * 2.5 * HOUR + 15 * 60000);
  const [nodeId, accountRef] = demoTargets[i % demoTargets.length];
  const model = demoModels[i % demoModels.length];
  const isFail = i % 13 === 4;
  const isPending = !isFail && i < 3;
  const isFree = model === 'cn:hy4flash-free';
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

    if (path === '/api/v1/settings/requests') {
      if (method === 'PUT') rules = {...await readJson(req), version:rules.version+1};
      return send(res,200,rules);
    }
    if (path === '/api/v1/settings/cdn' && method === 'PUT') {
      const {mode,baseUrl}=await readJson(req);
      assets={mode,baseUrl,effectiveUrl:baseUrl,version:assets.version+1};
      return send(res,200,assets);
    }
    if (path === '/api/v1/settings') return send(res,200,{centerVersion:'dev',autoEnroll:true,assets,settings:{manifestUrl:''},releases:[]});
    if (path === '/api/v1/trend') {
      const weekly = url.searchParams.get('range') === '7d';
      const length = weekly ? 28 : 24;
      const points = Array.from({length},(_,i)=>({
        at: iso((i-length+1)*HOUR*(weekly?6:1)),
        balance: String(Math.round(21700-110*i+230*Math.sin(i)+(i>13?980:0))),
        cost: String(i*7+29), unknown: 0,
      }));
      const {model,nodeId,accountRef}=executions[4];
      return send(res,200,{points,limits:[{model,nodeId,accountRef,until:new Date(Date.now()+60000).toISOString()}]});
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

      if (sub === '/reissue' && method === 'POST') return send(res,200,previewEnrollment(node));
      if (sub === '/pair' && method === 'POST') {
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
      if (sub === '/reissue' && method === 'POST') return send(res,200,previewEnrollment(node));
      if (sub === '/pair' && method === 'POST') {
        Object.assign(node, {certificateSha256:'demo',state:'online',version:'dev',lastSeenAt:iso(0)});
        return send(res,200,node);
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
        policy = {...body, version: policy.version + 1};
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
