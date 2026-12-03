// 生成 README 用的产品截图：起一个静态服务器 + 假后端，用 Chrome 驱动界面，
// 把关键界面截到 docs/screenshots/。用法：npm run build && node shots.mjs
import { spawn } from 'node:child_process';
import fs from 'node:fs';
import http from 'node:http';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const here = path.dirname(fileURLToPath(import.meta.url));
const dist = path.join(here, 'dist');
const outDir = path.join(here, '..', 'docs', 'screenshots');
const PORT = 4174;
const CDP_PORT = 9334;

fs.mkdirSync(outDir, { recursive: true });

const CHROME = [
  'C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe',
  'C:\\Program Files (x86)\\Microsoft\\Edge\\Application\\msedge.exe',
].find((p) => fs.existsSync(p));
if (!CHROME) {
  console.error('没有找到 Chrome/Edge');
  process.exit(1);
}

const MIME = {
  '.html': 'text/html; charset=utf-8',
  '.js': 'text/javascript; charset=utf-8',
  '.css': 'text/css; charset=utf-8',
  '.png': 'image/png',
  '.woff2': 'font/woff2',
  '.svg': 'image/svg+xml',
};

const server = http.createServer((req, res) => {
  const url = decodeURIComponent((req.url || '/').split('?')[0]);
  const rel = url === '/' ? 'index.html' : url.replace(/^\//, '');
  const file = path.join(dist, rel);
  if (!file.startsWith(dist) || !fs.existsSync(file) || fs.statSync(file).isDirectory()) {
    res.writeHead(404).end('not found');
    return;
  }
  res.writeHead(200, { 'content-type': MIME[path.extname(file)] || 'application/octet-stream' });
  fs.createReadStream(file).pipe(res);
});
await new Promise((r) => server.listen(PORT, '127.0.0.1', r));

const profile = fs.mkdtempSync(path.join(process.env.TEMP || '.', 'emterm-shots-'));
const chrome = spawn(CHROME, [
  '--headless=new',
  `--remote-debugging-port=${CDP_PORT}`,
  `--user-data-dir=${profile}`,
  '--no-first-run',
  '--no-default-browser-check',
  '--disable-gpu',
  '--window-size=1280,820',
  'about:blank',
], { stdio: 'ignore' });

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

async function waitCDP() {
  for (let i = 0; i < 80; i++) {
    try {
      const r = await fetch(`http://127.0.0.1:${CDP_PORT}/json/list`);
      const list = await r.json();
      const page = list.find((t) => t.type === 'page');
      if (page) return page;
    } catch {
      /* retry */
    }
    await sleep(250);
  }
  throw new Error('CDP 没有就绪');
}

const target = await waitCDP();
const ws = new WebSocket(target.webSocketDebuggerUrl);
await new Promise((res, rej) => {
  ws.addEventListener('open', res, { once: true });
  ws.addEventListener('error', rej, { once: true });
});

let seq = 0;
const pending = new Map();
ws.addEventListener('message', (ev) => {
  const msg = JSON.parse(ev.data);
  if (msg.id && pending.has(msg.id)) {
    const { resolve, reject } = pending.get(msg.id);
    pending.delete(msg.id);
    if (msg.error) reject(new Error(JSON.stringify(msg.error)));
    else resolve(msg.result);
    return;
  }
  if (msg.method === 'Runtime.exceptionThrown') {
    console.log('[页面异常]', msg.params.exceptionDetails.exception?.description || msg.params.exceptionDetails.text);
  }
  if (msg.method === 'Runtime.consoleAPICalled' && msg.params.type === 'error') {
    console.log('[console.error]', msg.params.args.map((a) => a.value ?? a.description ?? '').join(' '));
  }
});

function send(method, params = {}) {
  return new Promise((resolve, reject) => {
    const id = ++seq;
    pending.set(id, { resolve, reject });
    ws.send(JSON.stringify({ id, method, params }));
  });
}

async function evaluate(expression) {
  const r = await send('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true });
  if (r.exceptionDetails) throw new Error(r.exceptionDetails.text);
  return r.result.value;
}

async function shot(name) {
  const r = await send('Page.captureScreenshot', { format: 'png' });
  fs.writeFileSync(path.join(outDir, name), Buffer.from(r.data, 'base64'));
  console.log('✓', name);
}

/* ---------------- 假后端 ---------------- */

const MOCK = `
(() => {
  const SESSIONS = [
    { id: 's1', kind: 'ssh', name: 'web-01', group: '生产环境', host: '192.0.2.11', port: 22, user: 'root',
      auth: 'password', keyPath: '', color: '#5b9dff', hasPassword: true, hasKeyPass: false,
      forwards: [{ type: 'local', listenHost: '127.0.0.1', listenPort: 13306, destHost: '192.0.2.12', destPort: 3306, enabled: true }],
      createdAt: 0, updatedAt: 0 },
    { id: 's2', kind: 'ssh', name: 'db-01', group: '生产环境', host: '192.0.2.12', port: 22, user: 'dba',
      auth: 'key', keyPath: 'C:\\\\Users\\\\demo\\\\.ssh\\\\id_ed25519', color: '#7fd88f', hasPassword: false, hasKeyPass: true,
      forwards: [], createdAt: 0, updatedAt: 0 },
    { id: 's3', kind: 'ssh', name: 'k3s-node-1', group: '测试环境', host: '198.51.100.21', port: 22, user: 'ops',
      auth: 'key', keyPath: '', color: '#c792ea', hasPassword: false, hasKeyPass: false, forwards: [],
      createdAt: 0, updatedAt: 0 },
    { id: 's4', kind: 'ssh', name: 'backup-01', group: '测试环境', host: '198.51.100.22', port: 2222, user: 'root',
      auth: 'password', keyPath: '', color: '#ffb454', hasPassword: true, hasKeyPass: false, forwards: [],
      createdAt: 0, updatedAt: 0 },
  ];
  const LOCAL = [
    { name: 'Downloads', path: 'C:\\\\Users\\\\demo\\\\Downloads', size: 0, mode: 'drwxr-xr-x', isDir: true, isLink: false, modTime: 1764000000 },
    { name: 'projects', path: 'C:\\\\Users\\\\demo\\\\projects', size: 0, mode: 'drwxr-xr-x', isDir: true, isLink: false, modTime: 1764000000 },
    { name: 'notes.txt', path: 'C:\\\\Users\\\\demo\\\\notes.txt', size: 2048, mode: '-rw-r--r--', isDir: false, isLink: false, modTime: 1764000000 },
    { name: 'app-2026.11.tar.gz', path: 'C:\\\\Users\\\\demo\\\\app-2026.11.tar.gz', size: 18432000, mode: '-rw-r--r--', isDir: false, isLink: false, modTime: 1764000000 },
  ];
  const REMOTE = [
    { name: 'apps', path: '/opt/apps', size: 4096, mode: 'drwxr-xr-x', isDir: true, isLink: false, modTime: 1764000000 },
    { name: 'logs', path: '/var/log', size: 4096, mode: 'drwxr-xr-x', isDir: true, isLink: false, modTime: 1764000000 },
    { name: 'deploy.sh', path: '/opt/deploy.sh', size: 2048, mode: '-rwxr-xr-x', isDir: false, isLink: false, modTime: 1764000000 },
    { name: 'nginx.conf', path: '/etc/nginx/nginx.conf', size: 3120, mode: '-rw-r--r--', isDir: false, isLink: false, modTime: 1764000000 },
    { name: 'app-2026.11.tar.gz', path: '/opt/app-2026.11.tar.gz', size: 18432000, mode: '-rw-r--r--', isDir: false, isLink: false, modTime: 1764000000 },
  ];
  const SETTINGS = { fontFamily: 'Consolas, monospace', fontSize: 14, fontWeight: 500, lineHeight: 1.2, theme: 'One Half Dark',
    scrollback: 5000, copyOnSelect: true, rightClickPaste: true, cursorStyle: 'bar', cursorBlink: true,
    padding: 10, confirmClose: false, connectTimeout: 15, keepAlive: 45, disableHighlight: false,
    disableEnglishInput: true, disableLineNumbers: false, disableRestoreTabs: false };

  const handlers = {};
  const emit = (name, payload) => (handlers[name] || []).forEach((cb) => cb(payload));
  let n = 0;
  window.runtime = {
    EventsOn: (name, cb) => { (handlers[name] = handlers[name] || []).push(cb); },
    EventsOff: () => {},
    BrowserOpenURL: () => {},
  };

  const TRANSCRIPT = [
    '\\x1b[32mdemo@web-01\\x1b[0m:\\x1b[34m~\\x1b[0m$ uptime\\r\\n',
    ' 14:32:05 up 93 days,  6:12,  2 users,  load average: 1.32, 0.98, 0.76\\r\\n',
    '\\r\\n\\x1b[32mdemo@web-01\\x1b[0m:\\x1b[34m~\\x1b[0m$ systemctl status nginx --no-pager\\r\\n',
    '\\x1b[32m*\\x1b[0m nginx.service - A high performance web server and a reverse proxy server\\r\\n',
    '     Loaded: loaded (/usr/lib/systemd/system/nginx.service; enabled; preset: disabled)\\r\\n',
    '     Active: \\x1b[32mactive (running)\\x1b[0m since Tue 2026-09-01 10:12:33 CST; 93 days ago\\r\\n',
    '\\r\\n\\x1b[32mdemo@web-01\\x1b[0m:\\x1b[34m~\\x1b[0m$ df -h /\\r\\n',
    'Filesystem              Size  Used Avail Use% Mounted on\\r\\n',
    '\\x1b[31m/dev/mapper/rl-root    80G   68G   8G  90% /\\x1b[0m\\r\\n',
    '\\r\\n\\x1b[32mdemo@web-01\\x1b[0m:\\x1b[34m~\\x1b[0m$ docker ps --format "table {{.Names}}\\\\t{{.Status}}\\\\t{{.Ports}}"\\r\\n',
    'NAMES           STATUS                      PORTS\\r\\n',
    'demo-app-1      \\x1b[32mUp 6 hours (healthy)\\x1b[0m     0.0.0.0:13000->3000/tcp\\r\\n',
    'redis-cache     \\x1b[32mUp 13 days (healthy)\\x1b[0m     6379/tcp\\r\\n',
    '\\r\\n\\x1b[32mdemo@web-01\\x1b[0m:\\x1b[34m~\\x1b[0m$ ',
  ].join('');

  window.go = { main: { App: {
    Info: async () => ({ version: '0.2.7', configPath: 'C:\\\\Users\\\\demo\\\\AppData\\\\Roaming\\\\EmTerm\\\\config.bin',
      knownHostsPath: 'C:\\\\Users\\\\demo\\\\AppData\\\\Roaming\\\\EmTerm\\\\known_hosts', bootError: '' }),
    TakeAutoConnect: async () => '',
    ListSessions: async () => SESSIONS,
    WindowHint: async () => ({ w: 0, h: 0 }), SetWindowSize: async () => {}, SaveWindowSize: async () => {},
    WindowBounds: async () => ({ x: 0, y: 0, w: 1200, h: 800 }), SetWindowBounds: async () => {},
    SaveSession: async (s) => ({ ...s, id: s.id || 'new-' + (++n), hasPassword: !!s.password, hasKeyPass: !!s.keyPass }),
    AddForward: async (id, rule) => ({ ...SESSIONS[0], forwards: [...SESSIONS[0].forwards, rule] }),
    DeleteSession: async () => {}, GetSecret: async () => 'demo-pass', ClearSecret: async () => {},
    GetSettings: async () => SETTINGS, SaveSettings: async () => {},
    Connect: async (id) => {
      const termId = 'term-' + id + '-' + (++n);
      setTimeout(() => emit('term:data', { termId, data: btoa(TRANSCRIPT) }), 80);
      return { ok: true, termId, needTrust: false, host: '', fingerprint: '', message: '' };
    },
    TrustHost: async () => {},
    Write: async (termId, data) => { emit('term:data', { termId, data: btoa(data.replace(/\\r/g, '\\r\\n')) }); },
    Resize: async () => {}, Disconnect: async () => {},
    OpenDesktop: async () => { throw new Error('unsupported'); }, CloseDesktop: async () => {},
    PrepareDesktop: async () => ({ ok: false, port: 0, session: '', hint: '', log: '' }),
    SftpHome: async () => '/opt', SftpList: async () => REMOTE,
    SftpMkdir: async () => {}, SftpRemove: async () => {}, SftpRename: async () => {},
    LocalHome: async () => 'C:\\\\Users\\\\demo', LocalDownloads: async () => 'C:\\\\Users\\\\demo\\\\Downloads',
    LocalRoots: async () => [{ name: 'C:', path: 'C:\\\\', isDir: true }],
    LocalList: async () => LOCAL, LocalMkdir: async () => {}, LocalRemove: async () => {}, LocalRename: async () => {},
    UploadPaths: async () => {}, DownloadPaths: async () => {},
    DropUpload: async (t, locals, dir) => {
      const items = locals.map((p) => {
        const name = p.split(/[\\\\/]/).pop();
        return { id: 'up|' + p, name: String(name), direction: 'up', done: 0, total: 18432000, status: 'queued', error: '' };
      });
      setTimeout(() => emit('xfer:queue', items), 30);
      for (let i = 1; i <= 8; i++) {
        setTimeout(() => {
          items.forEach((it) => emit('xfer:item', { ...it, status: 'running', done: Math.round(18432000 * i / 8) }));
        }, i * 190);
      }
      await new Promise((r) => setTimeout(r, 1750));
      items.forEach((it) => emit('xfer:item', { ...it, status: 'done', done: 18432000, total: 18432000 }));
      emit('xfer:finished', { direction: 'up' });
      return { dir: dir || '/opt', count: locals.length, names: items.map((i) => i.name), total: 18432000, note: '' };
    },
    StartForward: async (t, r) => ({ key: r.type + ':' + r.listenHost + ':' + r.listenPort, rule: r, listenAt: '127.0.0.1:' + r.listenPort }),
    StopForward: async () => {},
    RunningForwards: async () => [{ key: 'local:127.0.0.1:13306', rule: SESSIONS[0].forwards[0], listenAt: '127.0.0.1:13306' }],
    PickFile: async () => '', OpenConfigDir: async () => {},
    StartMonitor: async (termId) => {
      const base = {
        supported: true, ready: true, message: '', hostname: 'web-01', ip: '192.0.2.11',
        kernel: '5.14.0-437.el9.x86_64', uptimeSec: 8123456, cores: 8,
        cpuPercent: 23, cpuUser: 14, cpuSys: 8, cpuIoWait: 0.6, cpuTemp: 47.5,
        coreList: [{ index: 0, percent: 3 }, { index: 1, percent: 8 }, { index: 2, percent: 0 }, { index: 3, percent: 22 },
                   { index: 4, percent: 12 }, { index: 5, percent: 5 }, { index: 6, percent: 18 }, { index: 7, percent: 2 }],
        procs: [{ pid: 318779, user: 'root', cpu: 12.5, mem: 6.3, name: 'java', cmd: 'java -jar app.jar' },
                { pid: 9999, user: 'deploy', cpu: 4.4, mem: 7.2, name: 'python', cmd: 'python -m app.worker_main' }],
        memTotal: 24910810, memUsed: 14700000, memFree: 900000, memCached: 6500000, memBuffers: 0, memAvail: 10000000,
        memProcs: [{ pid: 318779, user: 'root', cpu: 12.5, mem: 6.3, name: 'java', cmd: 'java -jar app.jar' },
                   { pid: 9999, user: 'deploy', cpu: 4.4, mem: 7.2, name: 'python', cmd: 'python -m app.worker_main' }],
        swapTotal: 12582912, swapUsed: 2400000,
        load1: 1.32, load5: 0.98, load15: 0.76,
        diskTotal: 85899345, diskUsed: 72155450,
        parts: [{ mount: '/', device: '/dev/mapper/rl-root', total: 85899345, used: 72155450, avail: 8589934, percent: 90 },
                { mount: '/boot', device: '/dev/sda1', total: 1063256, used: 254000, avail: 809256, percent: 24 }],
        net: [{ name: 'ens192', ip: '192.0.2.11', rxRate: 2400, txRate: 1200 },
              { name: 'ens256', ip: '198.51.100.31', rxRate: 0, txRate: 0 }],
        routes: [{ dest: 'default', gateway: '192.0.2.1', dev: 'ens192', src: '', proto: 'static', scope: '', metric: '100' },
                 { dest: '192.0.2.0/24', gateway: '', dev: 'ens192', src: '192.0.2.11', proto: 'kernel', scope: 'link', metric: '' }],
        rxRate: 2400, txRate: 1200, gateway: '192.0.2.1',
        connStates: { LISTEN: 40, ESTAB: 8, 'TIME-WAIT': 2 }, connTotal: 357, fdUsed: 4832, fdMax: 1048576,
        listenPorts: [{ proto: 'tcp', addr: '0.0.0.0', port: 22, proc: 'sshd', pid: 1065 },
                      { proto: 'tcp', addr: '0.0.0.0', port: 80, proc: 'nginx', pid: 1124 },
                      { proto: 'udp', addr: '127.0.0.1', port: 323, proc: 'chronyd', pid: 944 }],
        ts: 0 };
      for (let i = 0; i < 4; i++) {
        setTimeout(() => emit('monitor:data', { termId, info: { ...base, cpuPercent: 18 + i * 3, load1: 1.1 + i * 0.1 } }), 150 + i * 220);
      }
    },
    StopMonitor: async () => {},
    ScanLargeFiles: async () => [{ size: 3221225472, path: '/var/log/app/big-app.log' }],
    DockerContainers: async () => [
      { id: 'bf7889162fee', name: 'demo-app-1', image: 'demo/app:20261130', state: 'running',
        status: 'Up 6 hours (healthy)', ports: '0.0.0.0:13000->3000/tcp', cpu: 2.1, memUsed: 268435456, memLimit: 2147483648, memPct: 12.5 },
      { id: 'a9152e3f02fa', name: 'redis-cache', image: 'redis:7.2', state: 'running',
        status: 'Up 13 days (healthy)', ports: '6379/tcp', cpu: 0.3, memUsed: 104857600, memLimit: 1073741824, memPct: 9.8 },
    ],
    HostServices: async () => [
      { name: 'nginx', state: 'active', version: 'nginx/1.24.0' },
      { name: 'mysqld', state: 'active', version: '8.0.36' },
      { name: 'docker', state: 'active', version: '' },
    ],
    K8sOverview: async () => ({ available: true, command: 'kubectl', message: '', nodes: [
      { name: 'k3s-node-1', status: 'Ready', roles: 'control-plane', version: 'v1.28.4', ip: '198.51.100.21' },
    ], pods: [] }),
    CheckUpdate: async () => ({ current: '0.2.5', latest: '0.2.5', hasUpdate: false,
      notes: '## v0.2.5\\n- 下载进度内嵌在说明里\\n- 端口转发支持常用预设', publishedAt: '2026-12-03 15:20',
      pageUrl: '', assetUrl: '', assetName: '', size: 0, error: '' }),
    DownloadUpdate: async () => '', ApplyUpdate: async () => {},
  } } };
})();
`;

await send('Page.enable');
await send('Runtime.enable');
await send('Log.enable');
await send('Emulation.setDeviceMetricsOverride', { width: 1280, height: 820, deviceScaleFactor: 1, mobile: false });
await send('Page.addScriptToEvaluateOnNewDocument', { source: MOCK });
await send('Page.navigate', { url: `http://127.0.0.1:${PORT}/` });

for (let i = 0; i < 100; i++) {
  await sleep(200);
  try {
    const n = await evaluate(`document.querySelectorAll('.session-item').length`);
    if (n >= 3) break;
  } catch {
    /* retry */
  }
}
await sleep(600);

const shotRaw = async (name) => {
  // 先关掉所有提示条，截图干净些
  await evaluate(`document.querySelectorAll('.toast').forEach(t => t.remove())`);
  await sleep(120);
  await shot(name);
};

// 连接 web-01，打开工具面板
const names = await evaluate(
  `[...document.querySelectorAll('.session-item')].map(e => e.textContent.trim()).join(' | ')`,
);
console.log('会话列表：', names);
await evaluate(
  `[...document.querySelectorAll('.session-item')].find(e => e.textContent.includes('web-01'))?.dispatchEvent(new MouseEvent('dblclick', { bubbles: true }))`,
);
await sleep(1400);
await evaluate(`(() => { if (!document.querySelector('.tools-tab')) document.querySelector('.rail-btn[title*="工具"]').click(); })()`);
await sleep(1200);
await shotRaw('main.png');

// 处理器页
await evaluate(`[...document.querySelectorAll('.tools-tab')].find(b => b.textContent === '处理器')?.click()`);
await sleep(700);
await shotRaw('tools-cpu.png');

// 常用服务
await evaluate(`[...document.querySelectorAll('.tools-tab')].find(b => b.textContent === '常用服务')?.click()`);
await sleep(700);
await shotRaw('tools-docker.png');

// 文件传输
await evaluate(`document.dispatchEvent(new KeyboardEvent('keydown', { key: 'F', ctrlKey: true, shiftKey: true, bubbles: true }))`);
await sleep(900);
await shotRaw('transfer.png');
await evaluate(`document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))`);
await sleep(300);

// 端口转发
await evaluate(`[...document.querySelectorAll('.tab-act')].find(b => b.textContent.includes('转发'))?.click()`);
await sleep(600);
await shotRaw('forwards.png');
await evaluate(`document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))`);
await sleep(300);

// 高亮规则
await evaluate(`document.querySelector('.status-btn[title*="高亮"]')?.click()`);
await sleep(500);
await shotRaw('highlight.png');
await evaluate(`document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))`);
await sleep(300);

// 设置
await evaluate(`document.querySelector('.status-btn[title*="设置"]')?.click()`);
await sleep(700);
await shotRaw('settings.png');
await evaluate(`document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))`);
await sleep(300);

// 版本更新
await evaluate(`document.querySelector('.titlebar .ver')?.click()`);
await sleep(900);
await shotRaw('update.png');
await evaluate(`document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))`);
await sleep(300);

/* ---------------- 动图：工具面板滑出 + 拖拽上传 ---------------- */

const frameDir = path.join(outDir, '_frames');
fs.rmSync(frameDir, { recursive: true, force: true });
const drawerDir = path.join(frameDir, 'drawer');
const dropDir = path.join(frameDir, 'drop');
fs.mkdirSync(drawerDir, { recursive: true });
fs.mkdirSync(dropDir, { recursive: true });

let frameNo = 0;
const captureFrame = async (dir, prefix) => {
  const r = await send('Page.captureScreenshot', { format: 'png' });
  const n = String(++frameNo).padStart(4, '0');
  fs.writeFileSync(path.join(dir, `${prefix}-${n}.png`), Buffer.from(r.data, 'base64'));
};

// ---- 工具面板滑出：真实流程「还没连接 → 连上会话 → 面板滑出」 ----
// 回到底层状态：清掉恢复标签的本地记录，再刷新
await evaluate(`(() => { try { localStorage.clear(); } catch { /* ignore */ } })()`);
await evaluate(`location.reload()`);
await sleep(2000);
// 为了拍清楚，把过渡时长临时拉长到 900ms（缓动曲线不变），拍完移除
await evaluate(`(() => {
  const s = document.createElement('style');
  s.id = 'shot-slowmo';
  s.textContent = '.tools-host, .rail { transition-duration: 900ms !important; }';
  document.head.append(s);
})()`);
await sleep(200);
await evaluate(`document.querySelectorAll('.toast').forEach(t => t.remove())`);

// 未连接：只有右侧图标条
for (let i = 0; i < 3; i++) {
  await captureFrame(drawerDir, 'a');
  await sleep(90);
}

// 双击会话 → 真实连接（面板由 syncToolsVisibility 打开）
await evaluate(
  `[...document.querySelectorAll('.session-item')].find(e => e.textContent.includes('web-01'))?.dispatchEvent(new MouseEvent('dblclick', { bubbles: true }))`,
);
await sleep(1800);
await evaluate(`document.querySelectorAll('.toast').forEach(t => t.remove())`);

// 无头 Chrome 不推进 CSS 过渡（截出来只会是首尾两帧），
// 所以这里按同一条缓动曲线逐帧设置宽度，把滑出的过程拍出来
const setDrawer = (w) =>
  evaluate(`(() => {
    const host = document.querySelector('.tools-host');
    const rail = document.querySelector('.rail');
    if (!window.__frozen) {
      window.__frozen = true;
      host.style.transition = 'none';
      rail.style.transition = 'none';
    }
    const t = ${w} / 380;
    host.style.width = '${w}px';
    host.style.borderLeftColor = ${w} > 0 ? 'var(--border)' : 'transparent';
    rail.style.width = (52 * (1 - t)) + 'px';
    rail.style.opacity = String(1 - t);
  })()`);
const ease = (i, n) => Math.round(380 * (1 - Math.pow(1 - i / n, 3)));
for (let i = 0; i <= 10; i++) {
  await setDrawer(ease(i, 10));
  await sleep(30);
  await captureFrame(drawerDir, 'a');
}
for (let i = 0; i < 5; i++) {
  await captureFrame(drawerDir, 'a');
  await sleep(90);
}
await evaluate(`(() => {
  document.querySelector('.tools-host').style.cssText = '';
  document.querySelector('.rail').style.cssText = '';
  window.__frozen = false;
})()`);
await sleep(300);
await evaluate(`document.getElementById('shot-slowmo')?.remove()`);
await sleep(300);

// ---- 拖拽上传：悬停 → 松手 → 上传进度环 ----
await evaluate(`(() => {
  const host = document.querySelector('.term-pane.active .term-host');
  return window.go.main.App.Write(host.dataset.term, '\\x1b]7;file://web-01/opt\\x1b\\\\');
})()`);
await sleep(300);

await evaluate(`(() => {
  const host = document.querySelector('.term-pane.active .term-host');
  const r = host.getBoundingClientRect();
  const dt = new DataTransfer();
  const f = new File(['x'], 'app-2026.11.tar.gz');
  Object.defineProperty(f, 'path', { value: 'C:\\\\Users\\\\demo\\\\app-2026.11.tar.gz' });
  dt.items.add(f);
  window.__dt = dt;
  host.dispatchEvent(new DragEvent('dragover', { bubbles: true, cancelable: true, dataTransfer: dt,
    clientX: Math.round(r.left + r.width / 2), clientY: Math.round(r.top + r.height / 2) }));
})()`);
await sleep(200);
await captureFrame(dropDir, 'b');
await sleep(150);
await captureFrame(dropDir, 'b');
await shotRaw('drop.png');

await evaluate(`(() => {
  const host = document.querySelector('.term-pane.active .term-host');
  const r = host.getBoundingClientRect();
  host.dispatchEvent(new DragEvent('drop', { bubbles: true, cancelable: true, dataTransfer: window.__dt,
    clientX: Math.round(r.left + r.width / 2), clientY: Math.round(r.top + r.height / 2) }));
})()`);
for (let i = 0; i < 20; i++) {
  await captureFrame(dropDir, 'b');
  await sleep(120);
}

// 拼成 GIF（用 Python + Pillow）
const { spawnSync } = await import('node:child_process');
const script = path.join(here, '..', 'docs', 'make_gif.py');
for (const [dir, out, width, ms] of [
  [drawerDir, path.join(outDir, 'tools-drawer.gif'), 720, 60],
  [dropDir, path.join(outDir, 'drop-upload.gif'), 720, 120],
]) {
  const r = spawnSync('python', [script, dir, out, String(width), String(ms)], { stdio: 'inherit' });
  if (r.status !== 0) console.log('GIF 生成失败：', dir);
}
fs.rmSync(frameDir, { recursive: true, force: true });

chrome.kill();
server.close();
console.log('全部截图已输出到', outDir);
process.exit(0);