// Headless UI smoke test: serves frontend/dist with a mocked Go backend and drives
// the app in Chrome to catch runtime errors and layout breakage.
// Usage: npm run build && node smoke.mjs
import { spawn } from 'node:child_process';
import fs from 'node:fs';
import http from 'node:http';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const here = path.dirname(fileURLToPath(import.meta.url));
const dist = path.join(here, 'dist');
const outDir = path.join(here, '..', 'build');
const PORT = 4173;
const CDP_PORT = 9333;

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

const profile = fs.mkdtempSync(path.join(process.env.TEMP || '.', 'emterm-smoke-'));
const chrome = spawn(
  CHROME,
  [
    '--headless=new',
    `--remote-debugging-port=${CDP_PORT}`,
    `--user-data-dir=${profile}`,
    '--no-first-run',
    '--no-default-browser-check',
    '--disable-gpu',
    '--window-size=1280,820',
    'about:blank',
  ],
  { stdio: 'ignore' },
);

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

async function waitCDP() {
  for (let i = 0; i < 60; i++) {
    try {
      const r = await fetch(`http://127.0.0.1:${CDP_PORT}/json/list`);
      const list = await r.json();
      const page = list.find((t) => t.type === 'page');
      if (page) return page;
    } catch {
      /* retry */
    }
    await sleep(200);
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
const errors = [];
const events = [];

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
    errors.push(msg.params.exceptionDetails.exception?.description || msg.params.exceptionDetails.text);
  }
  if (msg.method === 'Runtime.consoleAPICalled' && msg.params.type === 'error') {
    const line = msg.params.args.map((a) => a.value ?? a.description ?? '').join(' ');
    if (!/WebSocket|Failed when connecting|127\.0\.0\.1:9\b/i.test(line)) errors.push(line);
  }
  if (msg.method === 'Log.entryAdded' && msg.params.entry.level === 'error') {
    const entry = msg.params.entry;
    const txt = entry.text || '';
    // 图形桌面用例连的是假地址（mock 没有真的 VNC 服务），这类 ws 失败是预期内的
    const expected = /favicon/i.test(txt) || /favicon/i.test(entry.url || '') ||
      /WebSocket|Failed when connecting|127\.0\.0\.1:9\b/i.test(txt);
    if (!expected) {
      errors.push(`[log] ${txt}`);
    }
  }
  events.push(msg.method);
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

async function shot(name, clean = true) {
  // 截图前清掉浮层（toast / 下拉 / 弹窗），保证 README 里的图干净
  if (clean) {
    await evaluate(
      `(() => {
        document.querySelectorAll('.toast').forEach(t => t.remove());
        document.querySelectorAll('.pf-pop').forEach(t => { t.style.display = 'none'; });
        return true;
      })()`,
    ).catch(() => {});
  }
  let r;
  try {
    r = await send('Page.captureScreenshot', { format: 'png' });
  } catch (e) {
    const info = await evaluate(
      `JSON.stringify({ iw: innerWidth, ih: innerHeight, bw: document.body.clientWidth, bh: document.body.clientHeight })`,
    ).catch(() => 'no-page');
    console.log(`[shot] ${name} 失败：${e.message} 视口=${info}`);
    throw e;
  }
  const file = path.join(outDir, name);
  fs.writeFileSync(file, Buffer.from(r.data, 'base64'));
  return file;
}

const MOCK = `
(() => {
  const SESSIONS = [
    { id: 's1', kind: 'ssh', name: '生产 Web', group: '生产', host: '10.0.0.11', port: 22, user: 'root', auth: 'password',
      keyPath: '', color: '#5b9dff', hasPassword: true, hasKeyPass: false,
      forwards: [{ type: 'local', listenHost: '127.0.0.1', listenPort: 3306, destHost: '10.0.0.11', destPort: 3306, enabled: true }],
      createdAt: 0, updatedAt: 0 },
    { id: 's2', kind: 'ssh', name: '数据库跳板', group: '生产', host: '10.0.0.12', port: 2222, user: 'dba', auth: 'key',
      keyPath: 'C:\\\\Users\\\\me\\\\.ssh\\\\id_ed25519', color: '#7fd88f', hasPassword: false, hasKeyPass: true,
      forwards: [], createdAt: 0, updatedAt: 0 },
    { id: 'fail', kind: 'ssh', name: '会失败的机器', group: '测试', host: '192.0.2.10', port: 22, user: 'root', auth: 'password',
      keyPath: '', color: '#f07178', hasPassword: true, hasKeyPass: false, forwards: [], createdAt: 0, updatedAt: 0 },
    { id: 's3', kind: 'desktop', name: '设计机', group: '设计', host: '10.0.0.20', port: 22, user: 'designer',
      auth: 'password', keyPath: '', color: '#c792ea', hasPassword: true, hasKeyPass: false, forwards: [],
      vncPort: 5900, hasVncPass: false, vncAuto: '', createdAt: 0, updatedAt: 0 },
    { id: 's4', kind: 'desktop', name: '没装VNC的机器', group: '设计', host: '10.0.0.21', port: 22, user: 'root',
      auth: 'password', keyPath: '', color: '#ffb454', hasPassword: true, hasKeyPass: false, forwards: [],
      vncPort: 5900, hasVncPass: false, vncAuto: '', createdAt: 0, updatedAt: 0 },
  ];
  const uploaded = [];
  // 记录所有写给 pty 的数据，用来断言「只发送了一条命令」
  const writes = [];
  window.__writes = writes;
  const LOCAL = [
    { name: 'Downloads', path: 'C:\\\\Users\\\\demo\\\\Downloads', size: 0, mode: 'drwxr-xr-x', isDir: true, isLink: false, modTime: 1764000000 },
    { name: 'projects', path: 'C:\\\\Users\\\\demo\\\\projects', size: 0, mode: 'drwxr-xr-x', isDir: true, isLink: false, modTime: 1764000000 },
    { name: 'notes.txt', path: 'C:\\\\Users\\\\demo\\\\notes.txt', size: 2048, mode: '-rw-r--r--', isDir: false, isLink: false, modTime: 1764000000 },
    { name: 'setup.exe', path: 'C:\\\\Users\\\\demo\\\\setup.exe', size: 18432000, mode: '-rw-r--r--', isDir: false, isLink: false, modTime: 1764000000 },
  ];
  const REMOTE = [
    { name: 'apps', path: '/home/demo/apps', size: 4096, mode: 'drwxr-xr-x', isDir: true, isLink: false, modTime: 1764000000 },
    { name: 'logs', path: '/home/demo/logs', size: 4096, mode: 'drwxr-xr-x', isDir: true, isLink: false, modTime: 1764000000 },
    { name: 'deploy.sh', path: '/home/demo/deploy.sh', size: 2048, mode: '-rwxr-xr-x', isDir: false, isLink: false, modTime: 1764000000 },
    { name: 'nginx.conf', path: '/home/demo/nginx.conf', size: 3120, mode: '-rw-r--r--', isDir: false, isLink: false, modTime: 1764000000 },
    { name: 'a-very-long-file-name-that-should-truncate-cleanly.tar.gz', path: '/home/demo/a-very-long-file-name-that-should-truncate-cleanly.tar.gz', size: 18432000, mode: '-rw-r--r--', isDir: false, isLink: false, modTime: 1764000000 },
  ];
  const SETTINGS = { fontFamily: 'Consolas, monospace', fontSize: 14, fontWeight: 500, lineHeight: 1.1, theme: 'One Half Dark',
    scrollback: 5000, copyOnSelect: true, rightClickPaste: true, cursorStyle: 'bar', cursorBlink: true,
    padding: 10, confirmClose: false, connectTimeout: 15, keepAlive: 45, disableHighlight: false,
    disableEnglishInput: true, disableLineNumbers: false, disableRestoreTabs: true,
    aiEndpoint: 'https://api.example.com/v1', aiModel: 'gpt-4o-mini', aiModels: 'gpt-4o-mini,deepseek-chat',
    aiKey: '', aiContextLines: 40, aiFileMode: 'auto' };
  const handlers = {};
  const emit = (name, payload) => (handlers[name] || []).forEach((cb) => cb(payload));
  let n = 0;
  window.runtime = {
    EventsOn: (name, cb) => { (handlers[name] = handlers[name] || []).push(cb); },
    EventsOff: () => {},
  };
  window.__emit = emit;
  const runXfer = (dir, paths) => {
    const items = paths.map((p) => {
      const name = p.split(/[\\\\/]/).pop();
      return { id: dir + '|' + p, name, direction: dir, done: 0, total: 1024, status: 'queued', error: '' };
    });
    setTimeout(() => emit('xfer:queue', items), 10);
    setTimeout(() => emit('xfer:item', { ...items[0], status: 'running', done: 512 }), 120);
    setTimeout(() => {
      emit('xfer:item', { ...items[0], status: 'done', done: 1024, total: 1024 });
      emit('xfer:finished', { direction: dir });
    }, 320);
  };
  window.go = { main: { App: {
    Info: async () => ({ version: '0.1.0', configPath: 'C:\\\\Users\\\\me\\\\AppData\\\\Roaming\\\\EmTerm\\\\config.json', knownHostsPath: 'C:\\\\Users\\\\me\\\\AppData\\\\Roaming\\\\EmTerm\\\\known_hosts', bootError: '' }),
    // 后端从各旧数据目录合并出来的本地数据：旧版 AI 历史（一个键里多段对话，带设备）+ 普通设置
    LocalData: async () => ({
      // 界面设置来自「最后在用的目录」：合并进来后必须在首屏就生效
      values: {
        'emterm.hl.rules.v1': '[{"id":"smoke-merged","pattern":"MERGED","color":"#ff0000"}]',
        'emterm.sidebar.w': '311',
        'emterm.tools.w': '477',
      },
      // 同一个保存会话在两个旧目录里各有一段独立对话：两段都要保留；空白对话不搬
      legacy: [
        { device: 'root@10.0.0.11:22', json: JSON.stringify([
          { id: '5f0f6f1e-3333-4333-8333-444444444444', title: '新对话', messages: [], promptHistory: [], updatedAt: 1760000003000 },
        ]) },
        { device: 'root@10.0.0.11:22', json: JSON.stringify([
          { id: '5f0f6f1e-1111-4111-8111-222222222222', title: '看看磁盘', messages: [{ role: 'user', text: '看看磁盘空间' }, { role: 'ai', text: '还剩 42G' }], promptHistory: ['看看磁盘空间'], updatedAt: 1760000002000 },
        ]) },
        { device: 'dba@10.0.0.12:2222', json: JSON.stringify([
          { id: '5f0f6f1e-2222-4222-8222-333333333333', title: '慢查询', messages: [{ role: 'user', text: '查一下慢查询' }, { role: 'ai', text: '先看 slow log' }], promptHistory: [], updatedAt: 1760000001000 },
        ]) },
      ],
      sources: 2, rewritten: 3,
    }),
    TakeAutoConnect: async () => '',
    ListSessions: async () => SESSIONS,
    WindowHint: async () => ({ w: 0, h: 0 }), SetWindowSize: async () => {}, SaveWindowSize: async () => {},
    WindowBounds: async () => ({ x: 0, y: 0, w: 1200, h: 800 }), SetWindowBounds: async () => {},
    SaveSession: async (s) => ({ ...s, id: s.id || 'new-' + (++n), hasPassword: !!s.password, hasKeyPass: !!s.keyPass }),
    ScanImports: async (opts) => {
      (window.__importScanCalls = window.__importScanCalls || []).push(opts);
      const manual = (opts && opts.paths) || [];
      const ishellDb = 'C:\\\\Users\\\\me\\\\AppData\\\\Roaming\\\\cc.ishell.pro\\\\ishellpro.db';
      const xsh = 'C:\\\\Users\\\\me\\\\AppData\\\\Roaming\\\\NetSarang\\\\Xshell\\\\Sessions\\\\prod.xsh';
      const xsh2 = 'C:\\\\Users\\\\me\\\\AppData\\\\Roaming\\\\NetSarang\\\\Xshell\\\\Sessions\\\\db.xsh';
      const candidates = [
        { key: 'ishellpro-0-' + ishellDb, source: 'ishellpro', sourceLabel: 'iShellPro', sourcePath: ishellDb,
          name: '生产 Web', host: '10.0.0.11', port: 22, user: 'root', auth: 'password', keyPath: '', status: 'exists',
          note: 'EmTerm 里已有相同会话（同一用户/主机/端口），跳过' },
        { key: 'ishellpro-1-' + ishellDb, source: 'ishellpro', sourceLabel: 'iShellPro', sourcePath: ishellDb,
          name: '玲琅预发布', host: '47.100.1.10', port: 22, user: 'root', auth: 'password', keyPath: '', status: 'new', note: '' },
        { key: 'ishellpro-2-' + ishellDb, source: 'ishellpro', sourceLabel: 'iShellPro', sourcePath: ishellDb,
          name: 'Windows 跳板', host: '10.0.0.30', port: 3389, user: 'admin', auth: 'password', keyPath: '', status: 'unsupported',
          note: '不是 SSH 协议（RDP），未导入' },
        { key: 'xshell-0-' + xsh, source: 'xshell', sourceLabel: 'Xshell', sourcePath: xsh,
          name: 'prod', host: '47.100.1.10', port: 22, user: 'root', auth: 'password', keyPath: '', status: 'duplicate',
          note: '与本次扫描到的另一条会话重复（同一用户/主机/端口），跳过' },
        { key: 'xshell-1-' + xsh2, source: 'xshell', sourceLabel: 'Xshell', sourcePath: xsh2,
          name: '数据库', host: '10.0.0.22', port: 2222, user: 'dba', auth: 'key', keyPath: 'C:\\\\Users\\\\me\\\\.ssh\\\\id_ed25519',
          status: 'new', note: '' },
      ];
      const warnings = manual.length ? ['已手动追加：' + manual[0]] : [];
      for (const p of manual) {
        const has = candidates.some((c) => c.sourcePath === p);
        if (!has) {
          candidates.push({ key: 'manual-0-' + p, source: 'openssh', sourceLabel: 'OpenSSH', sourcePath: p,
            name: '跳板机', host: '47.100.1.30', port: 22, user: 'ops', auth: 'password', keyPath: '', status: 'new', note: '' });
        }
      }
      return { candidates, scanned: ['iShellPro：' + ishellDb, 'Xshell：' + xsh], warnings };
    },
    ChooseImportFile: async () => 'C:\\\\Users\\\\me\\\\.ssh\\\\config',
    ChooseImportDir: async () => 'C:\\\\Users\\\\me\\\\AppData\\\\Roaming\\\\NetSarang\\\\Xshell\\\\Sessions',
    ImportSessions: async (items) => {
      (window.__importCalls = window.__importCalls || []).push(items);
      let imported = 0;
      let skipped = 0;
      const errs = [];
      for (const it of items) {
        if (!String(it.host || '').trim()) {
          errs.push('主机地址不能为空');
          continue;
        }
        const dup = SESSIONS.some((s) => s.kind !== 'desktop' && s.host.toLowerCase() === String(it.host).toLowerCase()
          && s.port === it.port && (s.user || 'root').toLowerCase() === (it.user || 'root').toLowerCase());
        if (dup) {
          skipped++;
          continue;
        }
        SESSIONS.push({ id: 'imp-' + (++n), kind: 'ssh', name: it.name, group: '', host: it.host, port: it.port,
          user: it.user || 'root', auth: it.auth || 'password', keyPath: it.keyPath || '', color: '#5fd7d7',
          hasPassword: false, hasKeyPass: false, forwards: [], createdAt: 0, updatedAt: 0 });
        imported++;
      }
      return { imported, skipped, errors: errs };
    },
    DuplicateSession: async (id) => {
      const src = SESSIONS.find((s) => s.id === id) || SESSIONS[0];
      return { ...src, id: 'dup-' + (++n), name: (src?.name || '会话') + ' 副本' };
    },
    DeleteSession: async () => {}, GetSecret: async () => 'demo-pass', ClearSecret: async () => {},
    GetSettings: async () => SETTINGS,
    SaveSettings: async (s) => { (window.__savedSettings = window.__savedSettings || []).push(s); },
    // AI 回复：一个多命令 shell 块（应拆成逐条可运行）+ 一个 yaml 块（整段填入）
    // + 一个带 shebang/函数的脚本块（不能拆行），外加两条只读执行记录
    AiChat: async (termId, prompt, context, permission, history) => {
      (window.__aiCalls = window.__aiCalls || []).push({ prompt, permission, history });
      await new Promise((r) => setTimeout(r, 250));
      // 处理过程中推一次（含进行中），结束时推落实后的最终状态 + ai:todo-done，和真实后端一致
      const todos = [
        { status: 'done', text: '检查系统版本' },
        { status: 'doing', text: '安装 Docker' },
        { status: 'failed', text: '启动 Docker 服务（演示失败步骤）' },
      ];
      const final = [
        { status: 'done', text: '检查系统版本' },
        { status: 'done', text: '安装 Docker' },
        { status: 'failed', text: '启动 Docker 服务（演示失败步骤）' },
      ];
      setTimeout(() => emit('ai:todo', { termId, todos: final }), 20);
      setTimeout(() => emit('ai:todo-done', { termId }), 30);
      return ({
      content: [
        '安装 Docker 分三步，逐条执行：',
        '',
        '\`\`\`bash',
        '# 1. 更新软件源（Debian / Ubuntu）',
        'sudo apt-get update',
        'sudo apt-get install -y ca-certificates curl',
        'sudo systemctl enable --now docker',
        'cat > /etc/docker/daemon.json <<\\'EOF\\'',
        '{"log-driver": "json-file"}',
        'EOF',
        '\`\`\`',
        '',
        '装好后用 \`docker --version\` 验证。测试配一个 compose 文件：',
        '',
        '| 配置项 | 值 | 含义 |',
        '| --- | --- | --- |',
        '| PermitRootLogin | yes | 允许 root 直接登录 |',
        '| PasswordAuthentication | no | 禁用密码登录 |',
        '',
        '[[exec: journalctl -u sshd | sed -E \\'s/.*from ([0-9a-fA-F.]+) port\\\\1/\\\\1/\\' | head -5]]',
        '',
        '\`\`\`yaml',
        'services:',
        '  web:',
        '    image: nginx:alpine',
        '\`\`\`',
        '',
        '再给你一份巡检脚本，建议存成文件复用：',
        '',
        '\`\`\`bash',
        '#!/usr/bin/env bash',
        'set -u',
        'line() { echo; echo "===== $* ====="; }',
        'line "1. 主机信息"',
        'hostname; cat /etc/os-release 2>/dev/null | head -3',
        'line "2. 磁盘"',
        'df -h',
        '\`\`\`',
      ].join('\\n'),
      execs: [
        { cmd: 'openssl x509 -enddate -noout -in /etc/nginx/ssl/a.crt',
          output: 'notAfter=Mar  1 00:00:00 2026 GMT', err: '', denied: '' },
        { cmd: 'systemctl restart nginx', output: '', err: '', denied: 'systemctl 只允许查看状态（重启/停止/启用等请手动执行）' },
      ],
      artifacts: [
        { name: '巡检报告.md', path: 'C:\\\\Users\\\\demo\\\\Documents\\\\EmTerm\\\\巡检报告.md',
          desc: '服务器巡检结果', size: 2048, remote: false },
        { name: 'nginx.conf', path: '/etc/nginx/nginx.conf',
          desc: 'nginx 主配置', size: 3120, remote: true },
      ],
      todos,
      });
    },
    OpenAIArtifact: async (path) => {
      (window.__openArtifactCalls = window.__openArtifactCalls || []).push(path);
    },
    SaveAIArtifact: async (termId, remote, path, name) => {
      (window.__saveArtifactCalls = window.__saveArtifactCalls || []).push({ termId, remote, path, name });
      return 'C:\\\\Users\\\\demo\\\\Desktop\\\\' + name;
    },
    AiTest: async () => '连接正常',
    AiModels: async () => ['gpt-4o-mini', 'deepseek-chat'],
    AiStop: async (termId) => { (window.__aiStopCalls = window.__aiStopCalls || []).push(termId); },
    AiConfirm: async (id, allow) => { (window.__aiConfirmCalls = window.__aiConfirmCalls || []).push(id + ':' + allow); },
    Connect: async (id) => {
      if (id === 'fail') return { ok: false, termId: '', needTrust: false, host: '', fingerprint: '',
        message: '认证失败：服务器拒绝了登录凭据。请依次检查：① 密码是否输错或已过期；② 这个账号是否只允许密钥登录；③ 服务器是否限制了登录的 IP。\\n技术细节：ssh: unable to authenticate, attempted methods [none password], no supported methods remain' };
      const termId = 'term-' + id + '-' + (++n);
      setTimeout(() => emit('term:data', { termId, data: btoa('2026-11-30 17:06:53 root@10.0.0.11:22 [ERROR] disk 84% used at /var/log/nginx.log\\r\\nnginx.service started on port 8080\\r\\n\\x1b[32mdemo@host\\x1b[0m:~$ ') }), 60);
      return { ok: true, termId, needTrust: false, host: '', fingerprint: '', message: '' };
    },
    TrustHost: async () => {},
    Write: async (termId, data) => {
      writes.push({ term: termId, data: String(data) });
      emit('term:data', { termId, data: btoa(data.replace(/\\r/g, '\\r\\n')) });
    },
    Resize: async () => {}, Disconnect: async () => {},
    OpenDesktop: async (id) => {
      if (id === 's4') throw new Error('远程 5900 端口上没有 VNC 服务。\\n\\n远程系统：Ubuntu 22.04\\n图形会话：X11（:0）\\n没装任何 VNC 服务端。');
      return { id: 'desk-1', host: '198.51.100.5', url: 'ws://127.0.0.1:9/desktop/desk-1?t=demo', port: 5900, note: '', title: id };
    },
    CloseDesktop: async () => {},
    PrepareDesktop: async (id, install) => ({
      ok: false, port: 0, session: 'wayland',
      hint: '图形会话：Wayland——x11vnc 在 Wayland 下拿不到整屏画面',
      log: 'S:用 apt-get 安装 x11vnc\\nS:没装 x11vnc，先装\\nI:E: Unable to locate package x11vnc',
    }),
    SftpHome: async () => '/home/demo', SftpList: async () => REMOTE.concat(uploaded),
    SftpMkdir: async () => {}, SftpRemove: async () => {}, SftpRename: async () => {},
    LocalHome: async () => 'C:\\\\Users\\\\demo', LocalDownloads: async () => 'C:\\\\Users\\\\demo\\\\Downloads',
    LocalRoots: async () => [{ name: 'C:', path: 'C:\\\\', isDir: true }],
    LocalList: async () => LOCAL, LocalMkdir: async () => {}, LocalRemove: async () => {}, LocalRename: async () => {},
    UploadPaths: async (t, locals) => {
      const names = locals.map((p) => p.split(/[\\\\/]/).pop());
      names.forEach((n, i) => uploaded.push({ name: String(n), path: '/home/demo/' + n, size: 1024, mode: '-rw-r--r--', isDir: false, isLink: false, modTime: 1764000000 + i }));
      runXfer('up', locals);
    },
    DownloadPaths: async (t, remotes) => { runXfer('down', remotes); },
    DropUpload: async (t, locals, dir) => {
      runXfer('up', locals);
      return { dir: dir || '/home/demo', count: locals.length,
        names: locals.map((p) => p.split(/[\\\\/]/).pop()), total: 1024 * locals.length, note: '' };
    },
    StartForward: async (t, r) => ({ key: r.type + ':' + r.listenHost + ':' + r.listenPort, rule: r, listenAt: '127.0.0.1:' + r.listenPort }),
    StopForward: async () => {},
    RunningForwards: async () => [{ key: 'local:127.0.0.1:3306', rule: SESSIONS[0].forwards[0], listenAt: '127.0.0.1:3306' }],
    PickFile: async () => 'C:\\\\Users\\\\me\\\\.ssh\\\\id_ed25519',
    OpenConfigDir: async () => {},
    StartMonitor: async (termId) => {
      const base = {
        supported: true, ready: true, message: '', hostname: 'demo-host', ip: '192.0.2.10',
        kernel: '5.14.0-437.el9.x86_64', uptimeSec: 8123456, cores: 8,
        cpuPercent: 12, cpuUser: 6, cpuSys: 6, cpuIoWait: 0.2, cpuTemp: 46.5,
        coreList: [{ index: 0, percent: 3 }, { index: 1, percent: 8 }, { index: 2, percent: 0 }, { index: 3, percent: 22 }],
        procs: [{ pid: 318779, user: 'root', cpu: 5.5, mem: 6.3, name: 'python', cmd: 'python -m app.worker_main' },
                { pid: 9999, user: 'deploy', cpu: 2.4, mem: 7.2, name: 'java', cmd: '/usr/lib/jvm/java-1.8.0/bin/java -jar app.jar' }],
        memTotal: 24910810, memUsed: 14700000, memFree: 900000, memCached: 6500000, memBuffers: 0, memAvail: 10000000,
        memProcs: [{ pid: 9999, user: 'deploy', cpu: 2.4, mem: 7.2, name: 'java', cmd: '/usr/lib/jvm/java-1.8.0/bin/java -jar app.jar' },
                   { pid: 318779, user: 'root', cpu: 5.5, mem: 6.3, name: 'python', cmd: 'python -m app.worker_main' }],
        swapTotal: 12582912, swapUsed: 2400000,
        load1: 1.2, load5: 0.8, load15: 0.6,
        diskTotal: 85899345, diskUsed: 72155450,
        parts: [{ mount: '/', device: '/dev/mapper/news-root', total: 85899345, used: 72155450, avail: 13743895, percent: 84 },
                { mount: '/boot', device: '/dev/sda1', total: 1063256, used: 254000, avail: 809256, percent: 24 }],
        net: [{ name: 'ens192', ip: '192.0.2.10', rxRate: 1200, txRate: 800 },
              { name: 'ens256', ip: '198.51.100.25', rxRate: 0, txRate: 0 },
              { name: 'docker0', ip: '172.17.0.1', rxRate: 0, txRate: 0 },
              { name: 'br-1a2b3c4d5e6f', ip: '172.18.0.1', rxRate: 0, txRate: 0 }],
        routes: [{ dest: 'default', gateway: '192.0.2.1', dev: 'ens192', src: '', proto: 'static', scope: '', metric: '100' },
                 { dest: '192.0.2.0/24', gateway: '', dev: 'ens192', src: '192.0.2.10', proto: 'kernel', scope: 'link', metric: '' },
                 { dest: '172.17.0.0/16', gateway: '', dev: 'docker0', src: '172.17.0.1', proto: 'kernel', scope: 'link', metric: '' }],
        rxRate: 1200, txRate: 800, gateway: '192.0.2.1',
        connStates: { LISTEN: 40, ESTAB: 8, 'TIME-WAIT': 2 }, connTotal: 357, fdUsed: 4832, fdMax: 1048576,
        listenPorts: [{ proto: 'tcp', addr: '0.0.0.0', port: 22, proc: 'sshd', pid: 1065 },
                      { proto: 'tcp', addr: '0.0.0.0', port: 80, proc: 'nginx', pid: 1124778 },
                      { proto: 'udp', addr: '127.0.0.1', port: 323, proc: 'chronyd', pid: 944 }],
        ts: 0 };
      for (let i = 0; i < 4; i++) {
        setTimeout(() => emit('monitor:data', { termId, info: {
          ...base, cpuUser: 5 + i * 2, cpuSys: 4 + i, cpuPercent: 9 + i * 2, load1: 1.1 + i * 0.1,
        } }), 150 + i * 220);
      }
    },
    StopMonitor: async () => {},
    ScanLargeFiles: async () => [
      { size: 3221225472, path: '/var/log/big-app.log' },
      { size: 1073741824, path: '/home/deploy/dump.sql' },
      { size: 524288000, path: '/opt/backup.tar.gz' },
    ],
    FirewallInfo: async () => ({ hasFirewalld: true, active: true, enabled: true, version: '1.2.0',
      zone: 'public', target: 'default', interfaces: ['ens192'], sources: [], services: ['ssh', 'dhcpv6-client'],
      ports: ['80/tcp'], richRules: [], hasUfw: false, ufwStatus: '',
      iptables: '-A DOCKER-CT -o br-8df0e42ab457 -m conntrack --ctstate RELATED,ESTABLISHED -j ACCEPT\\\\n-A INPUT -p tcp --dport 22 -j ACCEPT\\\\n-A INPUT -p tcp --dport 8080 -j DROP',
      rules: [
        { chain: 'DOCKER-CT', target: 'ACCEPT', proto: '', src: '', dst: '', dport: '', sport: '', inIf: '', outIf: 'br-8df0e42ab457', state: 'RELATED,ESTABLISHED', note: '允许：连接状态 RELATED,ESTABLISHED、从 br-8df0e42ab457 出去', raw: '-A DOCKER-CT -o br-8df0e42ab457 -m conntrack --ctstate RELATED,ESTABLISHED -j ACCEPT' },
        { chain: 'INPUT', target: 'ACCEPT', proto: 'tcp', src: '', dst: '', dport: '22', sport: '', inIf: '', outIf: '', state: '', note: '允许：TCP 端口 22', raw: '-A INPUT -p tcp --dport 22 -j ACCEPT' },
        { chain: 'INPUT', target: 'DROP', proto: 'tcp', src: '', dst: '', dport: '8080', sport: '', inIf: '', outIf: '', state: '', note: '丢弃（不回任何包）：TCP 端口 8080', raw: '-A INPUT -p tcp --dport 8080 -j DROP' },
      ],
      nft: '', message: '' }),
    FirewallAction: async () => 'success',
    CheckPort: async () => ({ port: 8080, listening: true, process: 'nginx', firewalld: ['tcp'], services: ['ssh'],
      blockedBy: [], allowedBy: [], note: '看起来是通的：有进程在听，防火墙也放行了' }),
    AllowService: async () => 'success',
    NginxInfo: async () => ({ installed: true, active: true, enabled: true, version: 'nginx version: nginx/1.24.0',
      testOk: true, testMsg: 'nginx: configuration file /etc/nginx/nginx.conf test is successful',
      configs: ['/etc/nginx/nginx.conf', '/etc/nginx/conf.d/demo.conf'], listening: ['0.0.0.0:80'],
      errorTail: '2026/12/04 09:00:01 [error] upstream timed out (110: Connection timed out)', siteCount: 12, message: '' }),
    NginxConfig: async () => 'server {\\\\n  listen 80;\\\\n  server_name demo.local;\\\\n}',
    NginxSaveConfig: async () => ({ testOk: true, testMsg: 'nginx: configuration file ... test is successful', reloadMsg: '', backup: '/opt/apps/nginx/conf/conf.d/dsh-8080.conf.<时间戳>' }),
    NginxBackup: async () => '/opt/apps/nginx/conf/conf.d/.emterm-backup/dsh-8080.conf.20261204-101500',
    NginxDirs: async () => ['/etc/nginx/conf.d', '/opt/apps/nginx/conf/conf.d'],
    NginxCreateConfig: async () => ({ testOk: true, testMsg: '', reloadMsg: '', backup: '' }),
    NginxAction: async () => 'nginx: configuration file test is successful',
    DockerService: async () => '',
    DockerContainer: async () => 'ok',
    DockerLogs: async () => '2026-12-04T13:18:02Z  [INFO] container started successfully\\n2026-12-04T13:18:05Z  [INFO] listening on 0.0.0.0:8080\\n2026-12-04T13:18:09Z  [WARN] upstream response slow: 2.4s\\n2026-12-04T13:18:11Z  [ERROR] connection refused to redis:6379\\n2026-12-04T13:18:12Z  [ERROR] failed to poll task: timeout',
    ProcList: async () => ({ root: true, note: '', items: [
      { pid: 8123, ppid: 1, user: 'root', cpu: 32.4, mem: 18.2, rss: 1288490188, state: 'S', etimes: 90210, kind: 'java', name: 'dsh-8080.jar', cmd: 'java -jar /opt/apps/dsh/dsh-8080.jar --spring.profiles.active=prod', exe: '/usr/lib/jvm/java-17/bin/java' },
      { pid: 2211, ppid: 1, user: 'www', cpu: 4.1, mem: 2.3, rss: 201326592, state: 'S', etimes: 3600, kind: 'python', name: 'collector.py', cmd: 'python3 /opt/scripts/collector.py', exe: '/usr/bin/python3' },
      { pid: 990, ppid: 1, user: 'root', cpu: 0.2, mem: 0.4, rss: 31457280, state: 'S', etimes: 7200, kind: 'nginx', name: 'nginx', cmd: 'nginx: worker process', exe: '/usr/sbin/nginx' },
    ] }),
    ProcLogs: async () => '__SRC__systemd 单元 demo-app.service（journalctl -u）\\n2026-12-04T13:18:02Z demo-app[8123]: started\\n2026-12-04T13:18:05Z demo-app[8123]: listening on 8080',
    ProcKill: async () => '已安全退出（SIGTERM）',
    ProcStart: async () => '已在后台启动，PID 9911',
    RouteInfo: async () => ({
      persisted: false,
      hints: ['没找到开机持久化配置：现在这些路由/策略是运行时的，重启后会丢失'],
      tables: [
        { name: 'main', id: 'main', kind: 'main', routes: [
          { table: 'main', dst: 'default', via: '192.168.20.1', dev: 'eth0', proto: 'dhcp', scope: 'global', src: '', kind: 'default' },
          { table: 'main', dst: '192.168.20.0/24', via: '', dev: 'eth0', proto: 'kernel', scope: 'link', src: '', kind: 'connected' },
          { table: 'main', dst: '224.0.0.0/4', via: '', dev: 'eth0', proto: 'static', scope: 'link', src: '', kind: 'system' },
          { table: 'main', dst: '172.17.0.0/16', via: '', dev: 'docker0', proto: 'kernel', scope: 'link', src: '', kind: 'system' },
        ] },
        { name: '100', id: '100', kind: 'policy', routes: [
          { table: '100', dst: '10.8.0.0/24', via: '192.168.20.254', dev: 'eth0', proto: 'static', scope: 'global', src: '', kind: 'policy' },
        ] },
      ],
      rules: [
        { prio: '0', from: 'all', to: '', table: 'local', mark: '', raw: '0: from all lookup local' },
        { prio: '32765', from: '192.168.20.0/24', to: '', table: '100', mark: '', raw: '32765: from 192.168.20.0/24 lookup 100' },
      ],
    }),
    RouteAdd: async () => '已添加',
    RouteDel: async () => '已删除',
    RuleAdd: async () => '已添加策略',
    RuleDel: async () => '已删除策略',
    LogQuery: async () => ({ source: 'journalctl', total: 3, hours: 72, scanned: 812, message: '', counts: { auth: 1, app: 1, service: 1 },
      issues: [
        { key: 'app|upstream timed out', level: 'err', category: 'app', message: 'upstream timed out (110: Connection timed out)', sample: '2026-12-04T09:50:00+0800 host nginx[2]: upstream timed out (110: Connection timed out)', count: 12, first: '12-04 09:50', last: '12-04 13:18', unit: 'nginx', cause: '反向代理等后端响应超时：后端处理太慢、线程池打满，或 SQL/外部接口卡住。', advice: '看后端服务的 CPU/线程数和慢查询；必要时调大 proxy_read_timeout，但先定位慢在哪。' },
        { key: 'net|connection refused', level: 'err', category: 'net', message: 'connection refused to redis:6379', sample: '2026-12-04T10:02:00+0800 host app[9]: dial tcp 127.0.0.1:6379: connect: connection refused', count: 5, first: '12-04 10:02', last: '12-04 11:40', unit: 'app', cause: '目标端口上没有程序在监听：服务没启动、端口写错，或者只监听在 127.0.0.1 而对方从别的地址连。', advice: 'ss -lntp | grep <端口> 看谁在听；systemctl status <服务> 确认是否启动、bind 地址是否正确。' },
        { key: 'app|slow', level: 'warn', category: 'app', message: 'upstream response slow: 2.4s', sample: '2026-12-04T12:00:00+0800 host app[9]: upstream response slow: 2.4s', count: 3, first: '12-04 12:00', last: '12-04 12:30', unit: 'app', cause: '请求超时：链路中某一跳响应太慢（网络、数据库、外部接口）。', advice: '按耗时定位：先看这条日志前后有没有更具体的慢查询/外部接口错误。' },
      ],
      insights: [
        { key: 'auth-fail', level: 'warn', kind: '告警', cat: 'auth', title: '有登录失败记录', count: 7, meaning: 'sshd 上出现 Failed password / Invalid user：有人用错密码或脚本配错账号。', impact: '有人在尝试登录这台机器；密码弱的话可能被入侵', advice: '确认是不是你自己/自动化脚本；不是就改密码，或装 fail2ban。', sample: 'Failed password for root from 192.0.2.5', time: '12-04 13:00', unit: 'sshd', span: '09:47 → 10:12', context: ['2026-12-04T09:47:00+0800 host sshd[1]: Failed password for root from 192.0.2.5', '2026-12-04T10:12:00+0800 host sshd[2]: Invalid user test from 192.0.2.9'] },
        { key: 'session', level: 'info', kind: '提示', cat: 'auth', title: '会话开启很频繁（一般是你自己或脚本）', count: 708, meaning: 'systemd-logind 记录到大量 session 开启，SSH 登录、cron、CI 拉起的 shell 都会产生这种记录。', impact: '没有直接故障，只说明登录/定时任务/探活很频繁', advice: '如果不是你在操作，查一下定时任务（crontab -l）和监控探活。', sample: 'Started Session 11130 of User root.', time: '12-04 14:09', unit: 'systemd-logind', span: '12-04 00:00 → 14:09', context: ['2026-12-04T14:09:00+0800 host systemd-logind: New session 11130 of user root.'] },
        { key: 'app', level: 'warn', kind: '告警', cat: 'app', title: '应用报错（最多的一类）', count: 40, meaning: '日志里出现 error/failed/exception，数量最多的是下面这条。', impact: '相关接口会报错，用户可能看到 5xx 或功能不可用', advice: '点开下面「按问题归纳」看同一条报错的次数和跨度。', sample: 'upstream timed out (110: Connection timed out)', time: '12-04 13:18', unit: 'nginx', span: '09:50 → 13:18', context: ['2026-12-04T09:50:00+0800 host nginx[2]: upstream timed out'] },
      ],
      groups: [
        { category: 'auth', level: 'warn', sample: 'Failed password for root from 192.0.2.5 port 51022 ssh2', count: 7, first: '12-04 09:47', last: '12-04 10:12', raw: '2026-12-04T09:47:00+0800 localhost sshd[1]: Failed password for root from 192.0.2.5 port 51022 ssh2' },
        { category: 'app', level: 'err', sample: 'upstream timed out (110: Connection timed out)', count: 3, first: '12-04 09:50', last: '12-04 10:01', raw: '2026-12-04T09:50:00+0800 localhost nginx[2]: upstream timed out' },
        { category: 'service', level: 'info', sample: 'Started nginx.service', count: 1, first: '12-04 09:59', last: '12-04 09:59', raw: '2026-12-04T09:59:00+0800 localhost systemd[1]: Started nginx.service' },
      ],
      entries: [
        { time: '12-04 09:47', unit: 'sshd', level: 'warn', category: 'auth', message: 'Failed password for root from 192.0.2.5 port 51022 ssh2', raw: '2026-12-04T09:47:00+0800 localhost sshd[1]: Failed password for root from 192.0.2.5 port 51022 ssh2' },
        { time: '12-04 09:50', unit: 'nginx', level: 'err', category: 'app', message: 'upstream timed out (110: Connection timed out)', raw: '2026-12-04T09:50:00+0800 localhost nginx[2]: upstream timed out' },
        { time: '12-04 09:59', unit: 'systemd', level: 'info', category: 'service', message: 'Started nginx.service', raw: '2026-12-04T09:59:00+0800 localhost systemd[1]: Started nginx.service' },
      ] }),
    DockerContainers: async () => [
      { id: 'bf7889162fee', name: 'demo-app-1', image: 'demo/app:20261130-bc3f1840',
        state: 'running', status: 'Up 6 hours (healthy)', ports: '0.0.0.0:13000->3000/tcp',
        cpu: 2.1, memUsed: 268435456, memLimit: 2147483648, memPct: 12.5 },
      { id: 'a9152e3f02fa', name: 'ams-ops-hub', image: 'demo/ops-hub:20261117',
        state: 'running', status: 'Up 13 days (healthy)', ports: '0.0.0.0:8080->8080/tcp',
        cpu: 0.3, memUsed: 104857600, memLimit: 1073741824, memPct: 9.8 },
      { id: 'ae5a5f31a0a7', name: 'maomao', image: 'maomao',
        state: 'exited', status: 'Exited (0) 2 weeks ago', ports: '',
        cpu: 0, memUsed: 0, memLimit: 0, memPct: 0 },
    ],
    HostServices: async () => [
      { name: 'nginx', state: 'active', version: 'nginx/1.24.0' },
      { name: 'mysqld', state: 'active', version: '8.0.36' },
      { name: 'docker', state: 'active', version: '' },
    ],
    K8sOverview: async () => ({ available: true, command: 'kubectl', message: '', nodes: [
      { name: 'demo-host', status: 'Ready', roles: 'control-plane', version: 'v1.28.4', ip: '192.0.2.10' },
    ], pods: [
      { name: 'demo-app-1-7d9f8c', namespace: 'default', ready: '1/1', status: 'Running', restarts: '0', age: '6h', node: 'demo-host' },
      { name: 'ams-ops-hub-55c8b7d', namespace: 'ops', ready: '2/2', status: 'Running', restarts: '1', age: '13d', node: 'demo-host' },
    ] }),
    CheckUpdate: async () => ({ current: '0.1.0', latest: '0.2.0', hasUpdate: true,
      notes: '## 本次更新\\n- 修复一个测试问题\\n- 新增一个测试功能', publishedAt: '2026-12-03 10:00',
      pageUrl: 'https://example.com/releases', assetUrl: 'https://example.com/a.exe', assetName: 'emterm.exe', size: 14356000, error: '' }),
    DownloadUpdate: async () => {
      for (let i = 1; i <= 4; i++) {
        emit('update:progress', { done: i * 3700000, total: 15185920 });
        await new Promise((r) => setTimeout(r, 350));
      }
      return '';
    },
    ApplyUpdate: async () => {},
  } } };
})();
`;

await send('Page.enable');
await send('Runtime.enable');
await send('Log.enable');
await send('Emulation.setDeviceMetricsOverride', { width: 1280, height: 820, deviceScaleFactor: 1, mobile: false });
await send('Page.addScriptToEvaluateOnNewDocument', { source: MOCK });

await send('Page.navigate', { url: `http://127.0.0.1:${PORT}/` });
let rendered = false;
for (let i = 0; i < 100; i++) {
  await sleep(200);
  try {
    const n = await evaluate(`document.querySelectorAll('.session-item').length`);
    if (n >= 3) {
      rendered = true;
      break;
    }
  } catch {
    /* 页面还没准备好 */
  }
}
if (!rendered) console.error('警告：界面在 20 秒内没有渲染出来');
if (!rendered) console.error('BOOT_ERRORS=' + JSON.stringify(errors));
await sleep(400);

const report = {};
report.sessions = await evaluate(`document.querySelectorAll('.session-item').length`);
report.groups = await evaluate(`document.querySelectorAll('.session-group').length`);
report.emptyVisible = await evaluate(`!document.querySelector('.empty').classList.contains('hidden')`);
report.overflowX = await evaluate(`document.documentElement.scrollWidth - window.innerWidth`);
report.tabNewButtons = await evaluate(`document.querySelectorAll('.tab-new').length`);
report.titlebar = await evaluate(`document.querySelectorAll('.titlebar').length`);
report.titlebarDrag = await evaluate(`(() => {
  const tb = document.querySelector('.titlebar');
  const style = getComputedStyle(tb).getPropertyValue('--wails-draggable').trim();
  return 'css=' + style;
})()`);
report.winButtons = await evaluate(`document.querySelectorAll('.win-btn').length`);
report.toolbar = await evaluate(`document.querySelectorAll('.toolbar').length`);
report.oldTopbar = await evaluate(`document.querySelectorAll('.topbar').length`);
await shot('ui-01-empty.png');

// failing session -> Chinese error toast
await evaluate(
  `[...document.querySelectorAll('.session-item')].find(e => e.textContent.includes('会失败')).dispatchEvent(new MouseEvent('dblclick', { bubbles: true }))`,
);
await sleep(600);
report.toastText = await evaluate(`document.querySelector('.toast')?.textContent?.slice(0, 30) || ''`);
report.toastBox = await evaluate(`(() => { const t = document.querySelector('.toast'); if (!t) return null; const r = t.getBoundingClientRect(); return { left: Math.round(r.left), right: Math.round(r.right), h: Math.round(r.height) }; })()`);
await shot('ui-02-error-toast.png');

// connect
await evaluate(
  `[...document.querySelectorAll('.session-item')].find(e => e.textContent.includes('生产 Web')).dispatchEvent(new MouseEvent('dblclick', { bubbles: true }))`,
);
await sleep(800);
report.tabs = await evaluate(`document.querySelectorAll('.tab').length`);
report.termActive = await evaluate(`document.querySelectorAll('.term-pane.active').length`);
report.sessionBars = await evaluate(`document.querySelectorAll('.session-bar').length`);
report.sbSize = await evaluate(`document.querySelector('.sb-size')?.textContent || ''`);
report.statusSize = await evaluate(`document.querySelector('.status-mid').textContent`);
report.termDiag = await evaluate(`(() => {
  const r = (sel) => { const e = document.querySelector(sel); if (!e) return null; const b = e.getBoundingClientRect(); return { w: Math.round(b.width), h: Math.round(b.height), top: Math.round(b.top) }; };
  return {
    pane: r('.term-pane.active'),
    host: r('.term-host'),
    canvas: r('.term-canvas'),
    xterm: r('.xterm'),
    screen: r('.xterm-screen'),
    rows: document.querySelectorAll('.xterm-rows > div').length,
    text: (document.querySelector('.xterm-rows')?.textContent || '').slice(0, 40),
  };
})()`);
await evaluate(`document.querySelector('.term-canvas').click()`);
await sleep(200);
report.connectedRows = await evaluate(`document.querySelectorAll('.session-item.connected').length`);
report.liveBadge = await evaluate(`document.querySelectorAll('.session-live').length`);
report.gutterLines = await evaluate(`document.querySelectorAll('.term-gutter-line').length`);
report.statusBtns = await evaluate(
  `[...document.querySelectorAll('.status-btn')].map(b => b.textContent).join(' | ')`,
);
report.tabActions = await evaluate(`document.querySelectorAll('.tab-act').length`);
report.railBtns = await evaluate(`document.querySelectorAll('.rail-btn:not(.hidden)').length`);
report.railAIButtons = await evaluate(`[...document.querySelectorAll('.rail-btn')].filter(b => /AI/.test(b.textContent || '') || /AI/.test(b.title || '')).length`);
report.railRect = await evaluate(
  `(() => { const b = document.querySelector('.rail-btn:not(.hidden)'); if (!b) return 'none'; const r = b.getBoundingClientRect(); const cs = getComputedStyle(b); return [Math.round(r.x), Math.round(r.y), Math.round(r.width), Math.round(r.height), cs.display, cs.color, cs.fontSize, cs.visibility].join('|'); })()`,
);
report.railText = await evaluate(
  `[...document.querySelectorAll('.rail-btn')].map(b => b.textContent + '/' + b.tagName).join(' | ')`,
);
report.railClip = await evaluate(
  `(() => { const r = document.querySelector('.rail'); if (!r) return 'none'; const cs = getComputedStyle(r); return [cs.width, cs.height, cs.overflow, cs.display].join('|'); })()`,
);
report.railHit = await evaluate(
  `(() => { const btn = document.querySelector('.rail-btn'); const b = btn.getBoundingClientRect(); const el = document.elementFromPoint(Math.round(b.x + b.width / 2), Math.round(b.y + b.height / 2)); const cs = getComputedStyle(btn); const svg = btn.querySelector('svg'); return [el ? (el.className || el.tagName) : 'null', cs.opacity, cs.zIndex, cs.overflow, btn.innerHTML.slice(0, 60), svg ? svg.getBoundingClientRect().width : -1].join(' ~ '); })()`,
);
report.railGeom = await evaluate(
  `(() => { const pick = (sel) => { const e = document.querySelector(sel); if (!e) return sel + ':none'; const r = e.getBoundingClientRect(); return sel + ':' + Math.round(r.x) + ',' + Math.round(r.width); }; return [pick('.workspace'), pick('.term-area'), pick('.term-pane.active'), pick('.term-host'), pick('.xterm'), pick('.xterm-screen'), pick('.xterm-viewport'), pick('.rail')].join(' | '); })()`,
);
// 工具面板打开时图标条是隐藏的，先关掉面板再量图标条
await evaluate(`document.querySelector('.tools-head .btn.icon[title="关闭工具面板"]')?.click()`);
await sleep(400);
report.railVisibleClosed = await evaluate(
  `getComputedStyle(document.querySelector('.rail')).width !== '0px'`,
);
report.railLabelsClosed = await evaluate(
  `[...document.querySelectorAll('.rail-btn')].map(b => b.textContent.trim()).join('|')`,
);
{
  const box = JSON.parse(
    await evaluate(
      `JSON.stringify((() => { const r = document.querySelector('.rail').getBoundingClientRect(); return { x: r.x, y: r.y, width: r.width, height: r.height }; })())`,
    ),
  );
  const res = await send('Page.captureScreenshot', {
    format: 'png',
    clip: { x: box.x, y: box.y, width: box.width, height: box.height, scale: 3 },
  });
  fs.writeFileSync(path.join(outDir, 'rail-only.png'), Buffer.from(res.data, 'base64'));
}
// 再点第一个按钮（现在是「工具」）把面板打开，验证“面板开 → 图标条收”，并留一张截图
await evaluate(`document.querySelector('.rail-btn')?.click()`);
await sleep(600);
report.railHiddenAgain = await evaluate(
  `parseFloat(getComputedStyle(document.querySelector('.rail')).width) <= 1`,
);
report.tabActLabels = await evaluate(
  `[...document.querySelectorAll('.tab-act')].map(b => b.textContent.trim() || b.title).join(' | ')`,
);
report.layoutDebug = await evaluate(
  `(() => { const g = (s) => { const e = document.querySelector(s); if (!e) return s + ':none'; const r = e.getBoundingClientRect(); return s + ':' + Math.round(r.x) + ',' + Math.round(r.width); }; return [g('.main'), g('.workspace'), g('.term-area'), g('.term-host'), g('.xterm'), g('.rail'), g('.tools-host')].join(' | '); })()`,
);
await shot('ui-03b-tools-docked.png');
report.newSessionBtn = await evaluate(`document.querySelector('.new-session-btn')?.textContent || ''`);
await shot('ui-03-terminal.png');

// 把文件拖进终端：悬停出蒙层，松手直接上传
// 先让 shell 用 OSC 7 报一次当前目录，蒙层里应该显示它
await evaluate(`(() => {
  const host = document.querySelector('.term-pane.active .term-host');
  return window.go.main.App.Write(host.dataset.term, '\\x1b]7;file://demo-host/home/demo/apps\\x1b\\\\');
})()`);
await sleep(250);
await evaluate(`(() => {
  const host = document.querySelector('.term-pane.active .term-host');
  const r = host.getBoundingClientRect();
  const dt = new DataTransfer();
  const file = new File(['hello'], 'notes.txt');
  Object.defineProperty(file, 'path', { value: 'C:\\\\Users\\\\demo\\\\notes.txt' });
  dt.items.add(file);
  window.__dropDt = dt;
  host.dispatchEvent(new DragEvent('dragover', { bubbles: true, cancelable: true, dataTransfer: dt,
    clientX: Math.round(r.left + r.width / 2), clientY: Math.round(r.top + r.height / 2) }));
})()`);
await sleep(200);
report.dropVeil = await evaluate(`document.querySelectorAll('.drop-veil').length`);
report.dropVeilPath = await evaluate(`document.querySelector('.drop-veil-path')?.textContent || ''`);
await shot('ui-21-drop-veil.png');
await evaluate(`(() => {
  const host = document.querySelector('.term-pane.active .term-host');
  const r = host.getBoundingClientRect();
  host.dispatchEvent(new DragEvent('drop', { bubbles: true, cancelable: true, dataTransfer: window.__dropDt,
    clientX: Math.round(r.left + r.width / 2), clientY: Math.round(r.top + r.height / 2) }));
})()`);
await sleep(220);
report.dropVeilGone = await evaluate(`document.querySelectorAll('.drop-veil').length`);
report.dropHud = await evaluate(`document.querySelectorAll('.drop-hud').length`);
report.dropHudState = await evaluate(`document.querySelector('.drop-hud')?.dataset.state || ''`);
report.dropHudPct = await evaluate(`document.querySelector('.drop-hud-pct')?.textContent || ''`);
report.dropHudSub = await evaluate(`document.querySelector('.drop-hud-sub')?.textContent || ''`);
report.dropToast = await evaluate(
  `[...document.querySelectorAll('.toast')].filter(t => t.textContent.includes('上传')).length`,
);
await shot('ui-22-drop-progress.png');
await sleep(900);
report.dropHudDone = await evaluate(
  `(() => { const h = document.querySelector('.drop-hud'); return h ? h.dataset.state + '|' + (h.querySelector('.drop-hud-title')?.textContent || '') + '|' + (h.querySelector('.drop-hud-pct')?.textContent || '') : 'none'; })()`,
);
await shot('ui-23-drop-done.png');
await sleep(3200);
report.dropHudGone = await evaluate(`document.querySelectorAll('.drop-hud').length`);

// 会话组（左右分屏）
await evaluate(`document.querySelector('.tab-act[title^="左右分屏"]').click()`);
await sleep(400);
report.groupPicker = await evaluate(`document.querySelectorAll('.group-pick').length`);
await evaluate(`(() => { const b=[...document.querySelectorAll('.group-pick input')]; b[0].click(); b[1].click(); })()`);
await sleep(250);
await evaluate(`[...document.querySelectorAll('.modal-foot .btn')].find(b => b.textContent.includes('创建'))?.click()`);
await sleep(1600);
report.groupTabName = await evaluate(`document.querySelector('.tab.group .tab-name')?.textContent || ''`);
report.groupPanes = await evaluate(`document.querySelectorAll('.term-pane.active').length`);
report.paneHeads = await evaluate(`document.querySelectorAll('.pane-head').length`);
report.toolsHiddenInGroup = await evaluate(`!document.querySelector('.tools-host').classList.contains('open')`);
await shot('ui-22-group.png');
// 再点一次 = 取消分组
await evaluate(`document.querySelector('.tab-act[title^="左右分屏"]').click()`);
await sleep(600);
report.groupGone = await evaluate(`!document.querySelector('.tab.group')`);

// 沉浸式：全屏 + 隐藏界面，Esc 退出
await evaluate(`document.querySelector('.tab-act[title^="全屏"]').click()`);
await sleep(500);
report.immersiveOn = await evaluate(`document.body.classList.contains('immersive')`);
report.immersiveExit = await evaluate(
  `getComputedStyle(document.querySelector('.immersive-exit')).display !== 'none'`,
);
await shot('ui-23-immersive.png');
await evaluate(`document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))`);
await sleep(500);
report.immersiveOff = await evaluate(`!document.body.classList.contains('immersive')`);
// 关掉多开的那个会话标签，回到单标签
await evaluate(`(() => { const b=[...document.querySelectorAll('.tab .tab-close')]; if (b.length > 1) b[1].click(); })()`);
await sleep(400);
// 确保工具面板还开着
await evaluate(`(() => { if (!document.querySelector('.tools-tab')) document.querySelector('.rail-btn[title*="工具"]').click(); })()`);
await sleep(400);

// completion
await evaluate(`document.querySelector('.xterm-helper-textarea')?.focus()`);
await send('Input.insertText', { text: 'df' });
await sleep(350);
report.ghostText = await evaluate(`(() => { const m = document.querySelector('.completion-menu'); if (!m) return ''; const r = m.getBoundingClientRect(); if (!r.width) return ''; return [...m.querySelectorAll('.completion-row')].slice(0, 5).map(x => x.textContent).join(' | '); })()`);
report.tipText = await evaluate(`(() => { const m = document.querySelector('.completion-menu'); if (!m) return ''; return String(m.querySelectorAll('.completion-row').length); })()`);
report.firstRow = await evaluate(
  `document.querySelector('.completion-row .cx-cmd')?.textContent || ''`,
);
await shot('ui-12-completion.png');

// Tab 不应夺走焦点，且应接受补全
report.focusBeforeTab = await evaluate(`document.activeElement?.className || ''`);
await send('Input.dispatchKeyEvent', { type: 'keyDown', key: 'Tab', code: 'Tab', windowsVirtualKeyCode: 9 });
await send('Input.dispatchKeyEvent', { type: 'keyUp', key: 'Tab', code: 'Tab', windowsVirtualKeyCode: 9 });
await sleep(400);
report.focusAfterTab = await evaluate(`document.activeElement?.className || ''`);
report.ghostAfterTab = await evaluate(`(() => { const m = document.querySelector('.completion-menu'); return m ? m.style.display : null; })()`);

// 回车：用选中的候选执行，而不是执行手动输入的前缀
await send('Input.dispatchKeyEvent', { type: 'keyDown', key: 'Escape', code: 'Escape', windowsVirtualKeyCode: 27 });
await send('Input.dispatchKeyEvent', { type: 'keyUp', key: 'Escape', code: 'Escape', windowsVirtualKeyCode: 27 });
await sleep(200);
await send('Input.insertText', { text: 'df' });
await sleep(300);
await send('Input.dispatchKeyEvent', { type: 'keyDown', key: 'ArrowDown', code: 'ArrowDown', windowsVirtualKeyCode: 40 });
await send('Input.dispatchKeyEvent', { type: 'keyUp', key: 'ArrowDown', code: 'ArrowDown', windowsVirtualKeyCode: 40 });
await sleep(200);
report.selectedBeforeEnter = await evaluate(
  `document.querySelector('.completion-row.sel')?.textContent || ''`,
);
await send('Input.dispatchKeyEvent', { type: 'keyDown', key: 'Enter', code: 'Enter', windowsVirtualKeyCode: 13, text: '\r' });
await send('Input.dispatchKeyEvent', { type: 'keyUp', key: 'Enter', code: 'Enter', windowsVirtualKeyCode: 13 });
await sleep(300);
report.menuAfterEnter = await evaluate(`document.querySelector('.completion-menu')?.style.display || 'none'`);

// Ctrl+Space 现在打开 AI 面板（会话搜索改由未连接时的选择流程承担）
await evaluate(
  `document.dispatchEvent(new KeyboardEvent('keydown', { key: ' ', code: 'Space', ctrlKey: true, bubbles: true }))`,
);
await sleep(350);
report.aiDialogOpen = await evaluate(`document.querySelectorAll('.ai-dialog-overlay').length`);
report.aiDialogInput = await evaluate(`document.querySelectorAll('.ai-dialog .ai-input').length`);
report.aiDialogControls = await evaluate(`document.querySelectorAll('.ai-dialog .ai-cfg-toggle, .ai-dialog .ai-model-sel, .ai-dialog .ai-ctx-label').length`);
report.aiTargetDialog = await evaluate(`(() => { const t = document.querySelector('.ai-dialog .ai-target'), i = document.querySelector('.ai-dialog .ai-input'); if (!t || !i) return 'none'; return t.textContent.replace(/\\s+/g, ' ').trim() + '|above=' + (t.getBoundingClientRect().bottom <= i.getBoundingClientRect().top + 1); })()`);
await shot('ui-11-ai.png');
await evaluate(`document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))`);
await sleep(250);
report.aiDialogClosed = await evaluate(`document.querySelectorAll('.ai-dialog-overlay').length`);
await evaluate(`[...document.querySelectorAll('.tools-tab')].find(b => b.dataset.tab === 'ai')?.click()`);
await sleep(200);
report.aiQuickItems = await evaluate(`document.querySelectorAll('.ai-quick-item').length`);
report.aiEmptyAboveInput = await evaluate(`(() => { const a = document.querySelector('.ai-empty-title'), b = document.querySelector('.ai-pane:not(.dialog-mode) .ai-input'); if (!a || !b) return 'none'; return a.getBoundingClientRect().top < b.getBoundingClientRect().top; })()`);
report.aiInputAtBottom = await evaluate(`(() => { const p = document.querySelector('.tools-view[data-view="ai"]'), b = p?.querySelector('.ai-input'); if (!p || !b) return 'none'; return Math.round(p.getBoundingClientRect().bottom - b.getBoundingClientRect().bottom); })()`);
report.aiTargetSidebar = await evaluate(`(() => { const t = document.querySelector('.ai-pane:not(.dialog-mode) .ai-target'), i = document.querySelector('.ai-pane:not(.dialog-mode) .ai-input'); if (!t || !i) return 'none'; return t.textContent.replace(/\\s+/g, ' ').trim() + '|above=' + (t.getBoundingClientRect().bottom <= i.getBoundingClientRect().top + 1); })()`);
await evaluate(`document.querySelector('.ai-pane:not(.dialog-mode) .ai-cfg-toggle')?.click()`);
await sleep(250);
report.aiConfigModalFields = await evaluate(`document.querySelectorAll('.modal .ai-field-input').length`);
report.aiDetectBtn = await evaluate(`[...document.querySelectorAll('.modal .btn')].some(b => b.textContent === '自动识别')`);
report.aiConfigFileMode = await evaluate(`(() => {
  const f = [...document.querySelectorAll('.modal .ai-field')].find(x => (x.querySelector('.ai-field-label')?.textContent || '').includes('生成文件位置'));
  const s = f?.querySelector('select');
  if (!s) return 'none';
  const opts = [...s.options].map(o => o.value).join(',');
  s.value = 'remote';
  s.dispatchEvent(new Event('change', { bubbles: true }));
  return 'init=auto opts=' + opts + ' picked=' + s.value;
})()`);
await shot('ui-11b-ai-config.png');
await evaluate(`[...document.querySelectorAll('.modal-foot .btn')].find(b => b.textContent === '保存')?.click()`);
await sleep(250);
report.aiConfigFileModeSaved = await evaluate(`(window.__savedSettings || []).slice(-1)[0]?.aiFileMode || ''`);
report.aiConfigModalClosed = await evaluate(`document.querySelectorAll('.modal').length`);
await evaluate(`[...document.querySelectorAll('.tools-tab')].find(b => b.dataset.tab === 'all')?.click()`);
await sleep(150);
report.aiVisibleOnOtherTab = await evaluate(`[...document.querySelectorAll('.ai-pane')].filter(e => e.getClientRects().length > 0).length`);
report.aiSessionRows = await evaluate(`document.querySelectorAll('.ai-pane:not(.dialog-mode) .ai-sess').length`);
report.aiBlankLabels = await evaluate(`[...document.querySelectorAll('.ai-pane:not(.dialog-mode) .ai-sess-name')].filter(b => b.textContent === '新对话').length`);
await evaluate(`document.querySelector('.ai-pane:not(.dialog-mode) .ai-sess-add')?.click()`);
await sleep(150);
report.aiSessionRowsAfterAdd = await evaluate(`document.querySelectorAll('.ai-pane:not(.dialog-mode) .ai-sess').length`);
report.aiBlankLabelsAfterAdd = await evaluate(`[...document.querySelectorAll('.ai-pane:not(.dialog-mode) .ai-sess-name')].filter(b => b.textContent === '新对话').length`);
await evaluate(`document.querySelector('.ai-pane:not(.dialog-mode) .ai-sess-x')?.click()`);
await sleep(150);
report.aiSessionRowsAfterClose = await evaluate(`document.querySelectorAll('.ai-pane:not(.dialog-mode) .ai-sess').length`);
report.aiDuplicateTitle = await evaluate(`document.querySelectorAll('.ai-sess-title-current').length`);
report.aiModelOptions = await evaluate(`document.querySelectorAll('.ai-model-sel option').length`);
// 四档权限下拉（默认自动接收编辑）+ 历史会话入口
report.aiPermSelect = await evaluate(`(() => {
  const sel = document.querySelector('.ai-pane:not(.dialog-mode) .ai-perm-sel');
  if (!sel) return 'none';
  return 'value=' + sel.value + ' options=' + [...sel.options].map(o => o.textContent).join('|');
})()`);
report.aiHistoryEntry = await evaluate(`document.querySelectorAll('.ai-pane:not(.dialog-mode) .ai-sess-hist').length`);
// AI 权限：每次打开都是「自动接收编辑」，不记住上次的档位，也不往 localStorage 里写；
// 只有用户亲手改下拉框才在这次运行里生效（浏览器自动恢复表单值触发的 change 不能把权限改掉）。
// 1) 启动时：默认档，且 localStorage 里没有权限键；
// 2) 真实键盘输入：焦点给下拉框，按「下」从「自动」走到「计划模式」→ 生效，但不落盘；
// 3) 脚本派发一个 change 改成「完全访问」→ 不是用户操作，不该生效，下拉框也要弹回原值。
const permSel = `.ai-pane:not(.dialog-mode) .ai-perm-sel`;
const permState = `(() => {
  const sel = document.querySelector('${permSel}');
  return 'select=' + sel.value + ' stored=' + localStorage.getItem('emterm.ai.permission');
})()`;
report.aiPermDefault = await evaluate(permState);
// 上面的用例把工具面板切到了「全部」标签，AI 面板是隐藏的（隐藏的元素拿不到焦点），先切回来
await evaluate(`[...document.querySelectorAll('.tools-tab')].find(b => b.dataset.tab === 'ai')?.click()`);
await sleep(200);
await evaluate(`document.querySelector('${permSel}').focus()`);
await sleep(100);
report.aiPermFocus = await evaluate(`document.activeElement === document.querySelector('${permSel}')`);
const pressKey = async (key, code, vk) => {
  await send('Input.dispatchKeyEvent', { type: 'keyDown', key, code, windowsVirtualKeyCode: vk });
  await send('Input.dispatchKeyEvent', { type: 'keyUp', key, code, windowsVirtualKeyCode: vk });
  await sleep(200);
};
await pressKey('ArrowDown', 'ArrowDown', 40);
report.aiPermUserChange = await evaluate(permState);
await evaluate(`(() => {
  const sel = document.querySelector('${permSel}');
  sel.value = 'full';
  sel.dispatchEvent(new Event('change', { bubbles: true }));
  return true;
})()`);
await sleep(100);
report.aiPermTrustedOnly = await evaluate(permState);
report.aiSendBtnIdle = await evaluate(`(() => {
  const b = document.querySelector('.ai-pane:not(.dialog-mode) .ai-send-btn');
  return b ? 'disabled=' + b.disabled + ' ready=' + b.classList.contains('ready') : 'none';
})()`);
await evaluate(`(() => {
  const i = document.querySelector('.ai-pane:not(.dialog-mode) .ai-input');
  i.value = '测试发送按钮';
  i.dispatchEvent(new Event('input', { bubbles: true }));
  return true;
})()`);
report.aiSendBtnReady = await evaluate(`(() => {
  const b = document.querySelector('.ai-pane:not(.dialog-mode) .ai-send-btn');
  return b ? 'disabled=' + b.disabled + ' ready=' + b.classList.contains('ready') : 'none';
})()`);
report.aiSendBtnPos = await evaluate(`(() => {
  const i = document.querySelector('.ai-pane:not(.dialog-mode) .ai-input');
  const b = document.querySelector('.ai-pane:not(.dialog-mode) .ai-send-btn');
  if (!i || !b) return 'none';
  const ir = i.getBoundingClientRect(), br = b.getBoundingClientRect();
  return 'in=' + (br.left >= ir.left && br.right <= ir.right && br.top >= ir.top && br.bottom <= ir.bottom)
    + ' dy=' + Math.round(Math.abs((br.top + br.height / 2) - (ir.top + ir.height / 2)))
    + ' svg=' + !!b.querySelector('.ai-send-icon svg')
    + ' arrow=' + ((b.querySelector('.ai-send-icon')?.textContent || '').includes('↑'));
})()`);
await evaluate(`(() => {
  const i = document.querySelector('.ai-pane:not(.dialog-mode) .ai-input');
  i.value = '';
  i.dispatchEvent(new Event('input', { bubbles: true }));
  return true;
})()`);
await evaluate(`document.querySelector('.ai-pane:not(.dialog-mode) .ai-sess-hist')?.click()`);
await sleep(250);
report.aiHistoryInline = await evaluate(`(() => {
  const pane = document.querySelector('.ai-pane:not(.dialog-mode)');
  const items = pane?.querySelectorAll('.ai-history-view .ai-hist-item') || [];
  const when = pane?.querySelector('.ai-history-view .ai-hist-when')?.textContent || '';
  return 'open=' + !!pane?.classList.contains('history-open')
    + ' modal=' + document.querySelectorAll('.modal .ai-hist-item').length
    + ' items=' + items.length
    + ' when=' + /^\\d{4}-\\d{2}-\\d{2} \\d{2}:\\d{2}$/.test(when.trim())
    + ' queryHidden=' + (getComputedStyle(pane.querySelector('.ai-query')).display === 'none');
})()`);
// 历史按「连接的设备」归档：合并进来的旧对话（设备 root@10.0.0.11:22）要出现在这台设备的历史列表里，
// 另一台设备（dba@10.0.0.12:2222）的对话不能混进来；空白对话不搬；旧键 / 过渡键都已清理
report.localMerged = await evaluate(`(() => {
  const pane = document.querySelector('.ai-pane:not(.dialog-mode)');
  const titles = [...pane.querySelectorAll('.ai-history-view .ai-hist-title')].map((e) => e.textContent);
  const keys = [];
  let legacy = 0;
  for (let i = 0; i < localStorage.length; i++) {
    const k = localStorage.key(i);
    if (k.startsWith('emterm.ai.history.')) legacy++;
    else if (k.startsWith('emterm.ai.v2.')) keys.push(k);
  }
  // 界面设置是模块顶层读 localStorage 的：合并必须在主程序加载之前完成，首屏就要生效
  const sb = document.querySelector('.sidebar');
  const sidebarW = sb ? Math.round(sb.getBoundingClientRect().width) : 0;
  const toolsW = getComputedStyle(document.documentElement).getPropertyValue('--tools-w').trim();
  const v2ok = keys.every((k) => /^emterm\.ai\.v2\..+\.[0-9a-f-]{36}$/.test(k));
  const onThisDevice = keys.filter((k) => k.startsWith('emterm.ai.v2.root@10.0.0.11:22.'));
  const otherDevice = keys.filter((k) => k.startsWith('emterm.ai.v2.dba@10.0.0.12:2222.'));
  return 'hasMerged=' + titles.includes('看看磁盘')
    + ' noOtherDevice=' + !titles.includes('慢查询')
    + ' v2keys=' + keys.length
    + ' v2ok=' + v2ok
    + ' thisDevice=' + onThisDevice.length
    + ' otherDevice=' + otherDevice.length
    + ' legacyKeys=' + legacy
    + ' sidebarW=' + sidebarW
    + ' toolsW=' + toolsW
    + ' hlRules=' + (localStorage.getItem('emterm.hl.rules.v1') || '').includes('smoke-merged')
    + ' titles=' + titles.join('|');
})()`);
await shot('ui-11i-ai-history.png');
await evaluate(`document.querySelector('.ai-pane:not(.dialog-mode) .ai-history-view .ai-hist-item')?.click()`);
await sleep(200);
report.aiHistoryOpenBack = await evaluate(`(() => {
  const pane = document.querySelector('.ai-pane:not(.dialog-mode)');
  const wrap = pane?.querySelector('.ai-log-wrap');
  return 'open=' + !!pane?.classList.contains('history-open')
    + ' logVisible=' + (wrap ? getComputedStyle(wrap).display !== 'none' : false);
})()`);

// AI 回复里的命令块：逐条拆分、按钮不重叠、配色、弹窗点完自动关闭
await evaluate(`document.dispatchEvent(new KeyboardEvent('keydown', { key: ' ', code: 'Space', ctrlKey: true, bubbles: true }))`);
await sleep(350);
await evaluate(`(() => {
  const i = document.querySelector('.ai-dialog .ai-input');
  i.value = '帮我装 docker';
  i.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }));
  return true;
})()`);
await sleep(700);
// AI 产出文件卡片：左侧图标+文件名+大小/用途，右侧居中的按钮：本机文件「打开」、服务器文件「下载」
report.aiFileCards = await evaluate(`(() => {
  const cards = [...document.querySelectorAll('.ai-dialog .ai-file')];
  return 'n=' + cards.length + ' names=' + cards.map(c => c.querySelector('.ai-file-name')?.textContent || '').join('|')
    + ' btns=' + cards.map(c => (c.querySelector('.ai-file-btn')?.textContent || '') + ':' + (c.querySelector('.ai-file-btn')?.className || '')).join('|');
})()`);
report.aiFileCardLayout = await evaluate(`(() => {
  const cards = [...document.querySelectorAll('.ai-dialog .ai-file')];
  const out = cards.map(c => {
    const main = c.querySelector('.ai-file-main'), side = c.querySelector('.ai-file-side');
    const ico = c.querySelector('.ai-file-ico'), name = c.querySelector('.ai-file-name'), meta = c.querySelector('.ai-file-meta');
    const btn = c.querySelector('.ai-file-btn');
    if (!main || !side || !ico || !name || !meta || !btn) return 'missing';
    const cr = c.getBoundingClientRect(), mr = main.getBoundingClientRect(), sr = side.getBoundingClientRect(), br = btn.getBoundingClientRect();
    const nr = name.getBoundingClientRect(), metar = meta.getBoundingClientRect(), ir = ico.getBoundingClientRect();
    const dx = Math.round(Math.abs((br.left + br.width / 2) - (sr.left + sr.width / 2)));
    const dy = Math.round(Math.abs((br.top + br.height / 2) - (sr.top + sr.height / 2)));
    return 'icoLeft=' + (ir.left <= nr.left + 1)
      + ' metaBelow=' + (metar.top >= nr.bottom - 1)
      + ' dx=' + dx + ' dy=' + dy
      + ' sideRight=' + (br.left >= mr.right - 1)
      + ' inCard=' + (br.right <= cr.right + 1 && br.bottom <= cr.bottom + 1 && br.left >= cr.left && br.top >= cr.top);
  });
  const m = cards[0]?.querySelector('.ai-file-meta');
  return out.join(' || ') + ' meta=' + (m?.textContent || '') + ' svg=' + !!cards[0]?.querySelector('.ai-file-ico svg');
})()`);
// 本机文件点「打开」：直接调用 OpenAIArtifact，不再走另存为 / 下载
await evaluate(`document.querySelector('.ai-dialog .ai-file .ai-file-open')?.click()`);
await sleep(250);
report.aiFileOpenLocal = await evaluate(`(() => {
  const p = (window.__openArtifactCalls || []).slice(-1)[0] || '';
  const saved = (window.__saveArtifactCalls || []).length;
  return 'opened=' + p + ' saveCalls=' + saved;
})()`);
// 服务器文件点「下载」：走另存为，保存后自动打开所在文件夹（由后端完成）
await evaluate(`document.querySelector('.ai-dialog .ai-file .ai-file-dl')?.click()`);
await sleep(250);
report.aiFileDownloadRemote = await evaluate(`(() => {
  const c = (window.__saveArtifactCalls || []).slice(-1)[0];
  if (!c) return 'none';
  const toast = [...document.querySelectorAll('.toast.ok .toast-msg')].slice(-1)[0]?.textContent || '';
  return 'remote=' + c.remote + ' name=' + c.name + ' path=' + c.path + ' calls=' + window.__saveArtifactCalls.length
    + ' opened=' + (window.__openArtifactCalls || []).length + ' toast=' + toast;
})()`);
report.aiFilePersisted = await evaluate(`(() => {
  let hit = 0;
  for (let i = 0; i < localStorage.length; i++) {
    const k = localStorage.key(i);
    if (!k.startsWith('emterm.ai.v2.')) continue;
    try {
      const c = JSON.parse(localStorage.getItem(k) || '{}');
      for (const m of (c.messages || [])) if (Array.isArray(m.artifacts) && m.artifacts.length) hit++;
    } catch { /* ignore */ }
  }
  return 'hit=' + hit;
})()`);
report.aiCmdRows = await evaluate(`document.querySelectorAll('.ai-dialog .ai-code-line').length`);
report.aiCmdSendBtns = await evaluate(
  `[...document.querySelectorAll('.ai-dialog .ai-code-line-actions .btn')].filter(b => b.textContent === '运行命令').length`,
);
report.aiCmdRunAll = await evaluate(
  `[...document.querySelectorAll('.ai-dialog .ai-code-bar .btn')].filter(b => b.textContent === '运行全部').length`,
);
report.aiCmdCommentRows = await evaluate(`document.querySelectorAll('.ai-dialog .ai-code-line.plain .tk-cmt').length`);
// 脚本块（shebang / 函数）：不拆行、不给单条运行
report.aiScriptBlock = await evaluate(`(() => {
  const b = [...document.querySelectorAll('.ai-dialog .ai-code')].find(c => (c.textContent || '').includes('#!/usr/bin/env bash'));
  if (!b) return 'none';
  return 'rows=' + b.querySelectorAll('.ai-code-line').length
    + ' btns=' + [...b.querySelectorAll('.ai-code-bar .btn')].map(x => x.textContent).join(',')
    + ' tag=' + (b.querySelector('.ai-code-count')?.textContent || '');
})()`);
// markdown 表格：真正渲染成 table，而不是一排 | 竖线
report.aiTable = await evaluate(`(() => {
  const t = document.querySelector('.ai-dialog .ai-md-table');
  if (!t) return 'none';
  return 'cols=' + t.querySelectorAll('thead th').length
    + ' rows=' + t.querySelectorAll('tbody tr').length
    + ' head=' + [...t.querySelectorAll('thead th')].map(x => x.textContent).join('/')
    + ' cell=' + (t.querySelector('tbody tr td')?.textContent || '');
})()`);
// 回复里残留的 [[exec: …]]（含正则字符类）不能露给用户
report.aiExecLeak = await evaluate(`!!(document.querySelector('.ai-dialog .ai-log')?.textContent || '').includes('[[exec:')`);
// 文字能选中复制：AI 回复和自己发的问题都要 user-select:text
report.aiSelectable = await evaluate(`(() => {
  const r = document.querySelector('.ai-dialog .ai-bubble.ai .ai-md-p');
  const u = document.querySelector('.ai-dialog .ai-bubble.user .ai-user-text');
  if (!r || !u) return 'none';
  return 'ai=' + getComputedStyle(r).userSelect + ' user=' + getComputedStyle(u).userSelect;
})()`);
// AI 实际执行过的只读命令：默认收起、一条已执行、一条被拒绝
report.aiExecRows = await evaluate(`document.querySelectorAll('.ai-dialog .ai-exec').length`);
report.aiExecBadges = await evaluate(
  `[...document.querySelectorAll('.ai-dialog .ai-exec .ai-exec-badge')].map(b => b.textContent).join('|')`,
);
report.aiExecOutput = await evaluate(
  `[...document.querySelectorAll('.ai-dialog .ai-exec-out')].map(p => p.textContent.trim()).join('|')`,
);
report.aiExecDeniedNote = await evaluate(
  `[...document.querySelectorAll('.ai-dialog .ai-exec-note')].map(p => p.textContent.trim()).join('|')`,
);
report.aiExecCollapsed = await evaluate(`document.querySelectorAll('.ai-dialog .ai-exec[open]').length`);
report.aiExecToggle = await evaluate(`document.querySelectorAll('.ai-dialog .ai-exec-label input[type=checkbox]').length`);
// 命令记录整组默认收起：标题显示条数与分类/未执行数，点开才展示逐条命令
report.aiExecGroupClosed = await evaluate(`(() => {
  const g = document.querySelector('.ai-dialog .ai-exec-group');
  if (!g) return 'none';
  const t = g.querySelector('summary.ai-exec-title')?.textContent || '';
  const vis = (e) => (typeof e.checkVisibility === 'function' ? e.checkVisibility() : e.getBoundingClientRect().height > 0);
  const shown = [...g.querySelectorAll('.ai-exec')].filter(vis).length;
  return 'closed=' + (!g.open)
    + ' rows=' + g.querySelectorAll('.ai-exec').length
    + ' shown=' + shown
    + ' hasCount=' + t.includes('AI 实际操作了 2 条')
    + ' hasKind=' + t.includes('执行 1')
    + ' hasDeny=' + t.includes('未执行 1');
})()`);
await evaluate(`document.querySelector('.ai-dialog .ai-exec-group > summary')?.click()`);
await sleep(200);
report.aiExecGroupOpened = await evaluate(`(() => {
  const g = document.querySelector('.ai-dialog .ai-exec-group');
  if (!g) return 'none';
  const vis = (e) => (typeof e.checkVisibility === 'function' ? e.checkVisibility() : e.getBoundingClientRect().height > 0);
  const shown = [...g.querySelectorAll('.ai-exec')].filter(vis).length;
  return 'open=' + g.open + ' shown=' + shown;
})()`);
await evaluate(`document.querySelector('.ai-dialog .ai-exec-group > summary')?.click()`);
await sleep(150);
report.aiExecGroupCollapsedAgain = await evaluate(`(() => {
  const g = document.querySelector('.ai-dialog .ai-exec-group');
  if (!g) return 'none';
  const vis = (e) => (typeof e.checkVisibility === 'function' ? e.checkVisibility() : e.getBoundingClientRect().height > 0);
  return 'closed=' + (!g.open) + ' shown=' + [...g.querySelectorAll('.ai-exec')].filter(vis).length;
})()`);
report.aiPermDialog = await evaluate(`(() => {
  const sel = document.querySelector('.ai-dialog .ai-perm-sel');
  return sel ? sel.value + '|' + sel.options.length : 'none';
})()`);
// AI 输入框上方悬浮 Todo：默认收起只看进度，展开显示全部步骤，可再次收起
report.todoTabGone = await evaluate(`[...document.querySelectorAll('.tools-tab')].every(b => b.dataset.tab !== 'todo')`);
report.todoFloatCollapsed = await evaluate(`(() => {
  const f = document.querySelector('.ai-dialog .ai-todo-float');
  const q = document.querySelector('.ai-dialog .ai-query');
  if (!f || !q) return 'none';
  const fr = f.getBoundingClientRect(), qr = q.getBoundingClientRect();
  return 'hidden=' + f.hidden
    + ' open=' + f.classList.contains('open')
    + ' above=' + (fr.bottom <= qr.top + 1)
    + ' listShown=' + (getComputedStyle(f.querySelector('.todo-list')).display !== 'none')
    + ' summary=' + (f.querySelector('.todo-summary')?.textContent || '');
})()`);
await evaluate(`document.querySelector('.ai-dialog .ai-todo-head')?.click()`);
await sleep(200);
report.todoRows = await evaluate(`[...document.querySelectorAll('.ai-dialog .ai-todo-float .todo-row')].map(r => r.dataset.status + ':' + (r.querySelector('.todo-text')?.textContent || '')).join(' | ')`);
report.todoExpanded = await evaluate(`(() => {
  const f = document.querySelector('.ai-dialog .ai-todo-float');
  const q = document.querySelector('.ai-dialog .ai-query');
  if (!f || !q) return 'none';
  const fr = f.getBoundingClientRect(), qr = q.getBoundingClientRect();
  return 'open=' + f.classList.contains('open')
    + ' listShown=' + (getComputedStyle(f.querySelector('.todo-list')).display !== 'none')
    + ' rows=' + f.querySelectorAll('.todo-row').length
    + ' above=' + (fr.bottom <= qr.top + 1)
    + ' chosen=' + [...f.querySelectorAll('.todo-row')].filter(r => getComputedStyle(r).display !== 'none').length;
})()`);
await shot('ui-11h-todo.png');
await evaluate(`document.querySelector('.ai-dialog .ai-todo-head')?.click()`);
await sleep(150);
report.todoCollapsedAgain = await evaluate(`(() => {
  const f = document.querySelector('.ai-dialog .ai-todo-float');
  if (!f) return 'none';
  return 'open=' + f.classList.contains('open')
    + ' listShown=' + (getComputedStyle(f.querySelector('.todo-list')).display !== 'none');
})()`);
// AI 已经回复完：Todo 里不能再有转圈的「进行中」（用户反馈过一直加载的问题）
report.todoNoSpinnerAfterDone = await evaluate(`(() => {
  const f = document.querySelector('.ai-dialog .ai-todo-float');
  if (!f) return 'none';
  const doing = [...f.querySelectorAll('.todo-row.doing')];
  return 'idle=' + f.classList.contains('idle')
    + ' doing=' + doing.length
    + ' spinning=' + doing.filter(r => getComputedStyle(r.querySelector('.todo-icon')).animationName !== 'none').length
    + ' summary=' + (f.querySelector('.todo-summary')?.textContent || '');
})()`);
// Todo 跟随 AI 会话保存：从 localStorage 能读回来（重启 / 重连不丢）
report.todoPersisted = await evaluate(`(() => {
  // 新规范：每段对话一个键 emterm.ai.v2.<设备>.<对话ID>
  let hit = 0;
  const keys = [];
  for (let i = 0; i < localStorage.length; i++) {
    const k = localStorage.key(i);
    if (!k.startsWith('emterm.ai.v2.')) continue;
    keys.push(k);
    try {
      const c = JSON.parse(localStorage.getItem(k) || '{}');
      if (Array.isArray(c.todos) && c.todos.length) hit++;
    } catch { /* ignore */ }
  }
  return 'keysWithTodos=' + hit + ' keys=' + keys.join(',');
})()`);
// 上翻后出现回到底部箭头，点击回到底部
report.aiBackBottom = await evaluate(`(() => {
  const log = document.querySelector('.ai-dialog .ai-log');
  const btn = document.querySelector('.ai-dialog .ai-back-bottom');
  if (!log || !btn) return 'none';
  log.scrollTop = 0;
  log.dispatchEvent(new Event('scroll'));
  const shown = btn.classList.contains('show');
  btn.click();
  return 'overflow=' + (log.scrollHeight > log.clientHeight) + ' shown=' + shown;
})()`);
await sleep(450);
report.aiBackBottomAfter = await evaluate(`(() => {
  const log = document.querySelector('.ai-dialog .ai-log');
  const btn = document.querySelector('.ai-dialog .ai-back-bottom');
  if (!log || !btn) return 'none';
  const dist = Math.round(log.scrollHeight - log.scrollTop - log.clientHeight);
  return 'dist=' + dist + ' shown=' + btn.classList.contains('show');
})()`);
report.aiBackBottomCenter = await evaluate(`(() => {
  const log = document.querySelector('.ai-dialog .ai-log');
  const btn = document.querySelector('.ai-dialog .ai-back-bottom');
  if (!log || !btn) return 'none';
  log.scrollTop = 0;
  log.dispatchEvent(new Event('scroll'));
  const lr = log.getBoundingClientRect();
  const br = btn.getBoundingClientRect();
  const bg = getComputedStyle(btn).backgroundColor;
  return 'dx=' + Math.round(Math.abs((br.left + br.width / 2) - (lr.left + lr.width / 2)))
    + ' size=' + Math.round(br.width) + ' bg=' + bg;
})()`);
report.aiBackBottomIcon = await evaluate(`(() => {
  const btn = document.querySelector('.ai-dialog .ai-back-bottom');
  if (!btn) return 'none';
  const svg = btn.querySelector('svg');
  const glyph = (btn.textContent || '').trim();
  const h = Math.round(svg?.getBoundingClientRect().height || 0);
  return 'svg=' + !!svg + ' h=' + h + ' glyph="' + glyph + '"';
})()`);
await evaluate(`[...document.querySelectorAll('.tools-tab')].find(b => b.dataset.tab === 'ai')?.click()`);
await sleep(200);

report.aiHeredocRow = await evaluate(`(() => {
  const row = [...document.querySelectorAll('.ai-dialog .ai-code-line')].find(x => (x.textContent || '').includes('daemon.json'));
  if (!row) return 'none';
  const t = row.querySelector('.ai-code-text')?.textContent || '';
  return t.split('\\n').length + ' lines | ' + (t.includes('json-file') ? 'body' : 'no-body');
})()`);
report.aiCodeColors = await evaluate(`(() => {
  const d = document.querySelector('.ai-dialog .ai-code');
  if (!d) return 'none';
  return ['tk-cmd', 'tk-flag', 'tk-path', 'tk-num', 'tk-cmt'].map(c => c + ':' + d.querySelectorAll('.' + c).length).join(' ');
})()`);
report.aiCodeBtnLayout = await evaluate(`(() => {
  const btns = [...document.querySelectorAll('.ai-dialog .ai-code-bar .btn, .ai-dialog .ai-code-line-actions .btn')];
  let over = 0;
  for (let i = 0; i < btns.length; i++) {
    for (let j = i + 1; j < btns.length; j++) {
      const a = btns[i].getBoundingClientRect(), b = btns[j].getBoundingClientRect();
      if (a.width && b.width && a.left < b.right - 1 && b.left < a.right - 1 && a.top < b.bottom - 1 && b.top < a.bottom - 1) over++;
    }
  }
  const clipped = btns.filter((b) => {
    const box = b.closest('.ai-code').getBoundingClientRect(), r = b.getBoundingClientRect();
    return r.right > box.right + 1 || r.left < box.left - 1;
  }).length;
  return 'btns=' + btns.length + ' overlap=' + over + ' clipped=' + clipped;
})()`);
await shot('ui-11c-ai-commands.png');

// 运行全部 → 权限确认弹窗：事项、命令清单、影响、按钮
const writesBeforeBatch = await evaluate(`(window.__writes || []).length`);
await evaluate(`[...document.querySelectorAll('.ai-dialog .ai-code-bar .btn')].find(b => b.textContent === '运行全部')?.click()`);
await sleep(350);
report.aiPermOpen = await evaluate(`document.querySelectorAll('.overlay .cmd-perm').length`);
report.aiPermTitle = await evaluate(`document.querySelector('.overlay .modal-title')?.textContent || ''`);
report.aiPermGoal = await evaluate(`document.querySelector('.overlay .cmd-perm-goal-text')?.textContent || ''`);
report.aiPermHost = await evaluate(`document.querySelector('.overlay .cmd-perm-host')?.textContent || ''`);
report.aiPermCmds = await evaluate(`document.querySelectorAll('.overlay .cmd-perm-cmd').length`);
report.aiPermRisks = await evaluate(
  `[...document.querySelectorAll('.overlay .cmd-perm-risk')].map(e => (e.className.split(' ').pop() || '') + ':' + e.textContent).join(' | ')`,
);
report.aiPermFoot = await evaluate(`[...document.querySelectorAll('.overlay .modal-foot .btn')].map(b => b.textContent).join(' | ')`);
report.aiPermCountdown = await evaluate(`(() => { const b = [...document.querySelectorAll('.overlay .modal-foot .btn')].find(x => x.textContent.startsWith('取消')); return b ? /取消（\\d+s）/.test(b.textContent) : false; })()`);
report.aiPermNote = await evaluate(`document.querySelector('.overlay .cmd-perm-note')?.textContent || ''`);
await shot('ui-11e-ai-permission.png');

// 授权框必须由用户明确点按钮决定：点遮罩、按 Esc、点 ✕ 都不能当成拒绝
report.aiPermOverlayLock = await evaluate(`(() => {
  const overlay = document.querySelector('.overlay');
  const modal = overlay?.querySelector('.modal');
  const before = document.querySelectorAll('.overlay .cmd-perm').length;
  overlay?.dispatchEvent(new MouseEvent('mousedown', { bubbles: true }));
  return 'before=' + before
    + ' after=' + document.querySelectorAll('.overlay .cmd-perm').length
    + ' shake=' + !!modal?.classList.contains('modal-shake')
    + ' closeBtn=' + !!overlay?.querySelector('.modal-head .btn.icon')
    + ' note=' + (document.querySelector('.overlay .cmd-perm-note')?.textContent || '').includes('不会关闭');
})()`);
await sleep(400);
report.aiPermEscLock = await evaluate(`(() => {
  document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
  return 'perm=' + document.querySelectorAll('.overlay .cmd-perm').length
    + ' dialog=' + document.querySelectorAll('.ai-dialog-overlay').length;
})()`);
report.aiPermDialogLock = await evaluate(`(() => {
  const dlg = document.querySelector('.ai-dialog-overlay');
  dlg?.dispatchEvent(new MouseEvent('mousedown', { bubbles: true }));
  return 'dialog=' + document.querySelectorAll('.ai-dialog-overlay').length;
})()`);
// 切到别的窗口时倒计时暂停（按钮显示「已暂停」），回来后自动重置为 30 秒
await sleep(1100);
await evaluate(`window.dispatchEvent(new Event('blur'))`);
report.aiPermPaused = await evaluate(`([...document.querySelectorAll('.overlay .modal-foot .btn')].find(b => b.textContent.startsWith('取消'))?.textContent || '')`);
await sleep(1300);
report.aiPermPausedStill = await evaluate(`([...document.querySelectorAll('.overlay .modal-foot .btn')].find(b => b.textContent.startsWith('取消'))?.textContent || '')`);
await evaluate(`window.dispatchEvent(new Event('focus'))`);
report.aiPermReset = await evaluate(`([...document.querySelectorAll('.overlay .modal-foot .btn')].find(b => b.textContent.startsWith('取消'))?.textContent || '')`);

// 取消：一条都不执行，AI 弹窗留在原地
await evaluate(`[...document.querySelectorAll('.overlay .modal-foot .btn')].find(b => b.textContent.startsWith('取消'))?.click()`);
await sleep(300);
report.aiPermCancel = await evaluate(
  `'perm=' + document.querySelectorAll('.overlay .cmd-perm').length`
  + ` + ' dialog=' + document.querySelectorAll('.ai-dialog-overlay').length`
  + ` + ' extraWrites=' + ((window.__writes || []).length - ${writesBeforeBatch})`,
);

// 允许运行：弹窗收起，命令开始逐条进终端，右下角出现运行状态条
await evaluate(`[...document.querySelectorAll('.ai-dialog .ai-code-bar .btn')].find(b => b.textContent === '运行全部')?.click()`);
await sleep(300);
await evaluate(`[...document.querySelectorAll('.overlay .modal-foot .btn')].find(b => b.textContent.startsWith('允许运行'))?.click()`);
await sleep(500);
report.aiRunStarted = await evaluate(`(() => {
  const w = (window.__writes || []).slice(${writesBeforeBatch});
  return 'writes=' + w.length
    + ' first=' + JSON.stringify((w[0]?.data || '').replace(/\\u0015/g, ''))
    + ' dialog=' + document.querySelectorAll('.ai-dialog-overlay').length
    + ' bar=' + document.querySelectorAll('.run-bar').length
    + ' text=' + (document.querySelector('.run-bar-text')?.textContent || '');
})()`);
await shot('ui-11f-ai-running.png');

// 停止：后面没发的命令不再执行
await evaluate(`document.querySelector('.run-bar-stop')?.click()`);
await sleep(300);
const writesAtStop = await evaluate(`(window.__writes || []).length`);
report.aiRunStopped = await evaluate(`document.querySelector('.run-bar-text')?.textContent || ''`);
await sleep(1600);
report.aiRunStopWrites = await evaluate(`(window.__writes || []).length - ${writesAtStop}`);

// Ctrl+Space 每次都是全新会话：重新发一次问题再测单条「运行命令」
const aiSessBeforeReopen = await evaluate(`document.querySelectorAll('.ai-pane:not(.dialog-mode) .ai-sess').length`);
await evaluate(`document.dispatchEvent(new KeyboardEvent('keydown', { key: ' ', code: 'Space', ctrlKey: true, bubbles: true }))`);
await sleep(400);
report.aiReopenFresh = await evaluate(
  `'rows=' + document.querySelectorAll('.ai-dialog .ai-code-line').length`
  + ` + ' sess=' + (document.querySelectorAll('.ai-pane:not(.dialog-mode) .ai-sess').length - ${aiSessBeforeReopen})`,
);
await evaluate(`(() => { const i = document.querySelector('.ai-dialog .ai-input'); i.value = '帮我装 docker'; i.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true })); return true; })()`);
await sleep(700);
const writesBeforeOne = await evaluate(`(window.__writes || []).length`);
await evaluate(`[...document.querySelectorAll('.ai-dialog .ai-code-line-actions .btn')].filter(b => b.textContent === '运行命令')[1]?.click()`);
await sleep(350);
report.aiPermOneCmd = await evaluate(`document.querySelectorAll('.overlay .cmd-perm-cmd').length`);
await evaluate(`[...document.querySelectorAll('.overlay .modal-foot .btn')].find(b => b.textContent.startsWith('允许运行'))?.click()`);
await sleep(600);
report.aiDialogAfterRun = await evaluate(`document.querySelectorAll('.ai-dialog-overlay').length`);
report.aiRunOneOnly = await evaluate(`(() => {
  const w = (window.__writes || []).slice(${writesBeforeOne});
  const hit = ['apt-get update', 'apt-get install', 'systemctl', 'image: nginx']
    .map(k => k + ':' + (w.some(x => x.data.includes(k)) ? 1 : 0)).join(' ');
  const panes = [...document.querySelectorAll('.term-pane')];
  const last = w.length ? w[w.length - 1].term : 'none';
  return 'writes=' + w.length + ' ' + hit + ' | term=' + last + ' panes=' + panes.length;
})()`);
report.aiSidebarRows = await evaluate(`document.querySelectorAll('.ai-pane:not(.dialog-mode) .ai-code-line').length`);
report.aiSidebarBtns = await evaluate(`document.querySelectorAll('.ai-pane:not(.dialog-mode) .ai-code-line-actions .btn').length`);
// 侧边栏点「复制」不关面板
await evaluate(`[...document.querySelectorAll('.ai-pane:not(.dialog-mode) .ai-code-line-actions .btn')].filter(b => b.title.startsWith('复制'))[0]?.click()`);
await sleep(350);
report.aiSidebarKept = await evaluate(
  `document.querySelectorAll('.ai-pane:not(.dialog-mode)').length + '|' + document.querySelectorAll('.ai-dialog-overlay').length`,
);
// 弹窗里点「复制」同样自动关闭；再按 Ctrl+Space 又是空白新会话，得重新问一次
await evaluate(`document.dispatchEvent(new KeyboardEvent('keydown', { key: ' ', code: 'Space', ctrlKey: true, bubbles: true }))`);
await sleep(350);
report.aiDialogReopenRows = await evaluate(`document.querySelectorAll('.ai-dialog .ai-code-line').length`);
await evaluate(`(() => { const i = document.querySelector('.ai-dialog .ai-input'); i.value = '帮我装 docker'; i.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true })); return true; })()`);
await sleep(700);
await evaluate(
  `[...document.querySelectorAll('.ai-dialog .ai-code-line-actions .btn')].filter(b => b.closest('.ai-code-line')).find(b => b.title.startsWith('复制'))?.click()`,
);
await sleep(300);
report.aiDialogAfterCopy = await evaluate(`document.querySelectorAll('.ai-dialog-overlay').length`);

// AI 主动请求写操作（ai:confirm）：弹同一个授权框，把用户的选择回给后端
const confirmTerm = await evaluate(`document.querySelector('[data-term]')?.dataset.term || ''`);
await evaluate(
  `window.__emit('ai:confirm', { id: 'c1', termId: '${confirmTerm}', title: '帮我建个测试文件',`
  + ` summary: '在 /opt 下创建 test.txt，写入 ABC', cmds: ['touch /opt/test.txt'] })`,
);
await sleep(400);
report.aiConfirmModal = await evaluate(`document.querySelectorAll('.overlay .cmd-perm').length`);
report.aiConfirmGoal = await evaluate(`document.querySelector('.overlay .cmd-perm-goal-text')?.textContent || ''`);
report.aiConfirmCmds = await evaluate(`document.querySelectorAll('.overlay .cmd-perm-cmd').length`);
await shot('ui-11g-ai-confirm.png');
await evaluate(`[...document.querySelectorAll('.overlay .modal-foot .btn')].find(b => b.textContent.startsWith('允许运行'))?.click()`);
await sleep(450);
report.aiConfirmAllowed = await evaluate(
  `'modal=' + document.querySelectorAll('.overlay .cmd-perm').length`
  + ` + ' calls=' + (window.__aiConfirmCalls || []).join(',')`,
);
await evaluate(
  `window.__emit('ai:confirm', { id: 'c2', termId: '${confirmTerm}', title: '删掉测试文件',`
  + ` summary: '', cmds: ['rm -f /opt/test.txt'] })`,
);
await sleep(350);
await evaluate(`[...document.querySelectorAll('.overlay .modal-foot .btn')].find(b => b.textContent.startsWith('取消'))?.click()`);
await sleep(350);
report.aiConfirmDenied = await evaluate(`(window.__aiConfirmCalls || []).join(',')`);

// 只读查看命令（防火墙规则、/etc/passwd、awk 比较符）不能误报成改防火墙/改密码/写文件
await evaluate(
  `window.__emit('ai:confirm', { id: 'c3', termId: '${confirmTerm}', title: '查看防火墙和用户',`
  + ` summary: '', cmds: ['firewall-cmd --list-all', 'iptables -nvL', "awk 'NR>1 && NF>=4 {print $4}' /etc/passwd", 'grep root /etc/passwd'] })`,
);
await sleep(350);
report.aiConfirmReadOnlyTitle = await evaluate(`document.querySelector('.overlay .modal-title')?.textContent || ''`);
report.aiConfirmReadOnlyRisks = await evaluate(
  `[...document.querySelectorAll('.overlay .cmd-perm-risk')].map(e => (e.className.split(' ').pop() || '') + ':' + e.textContent).join(' | ')`,
);
report.aiConfirmReadOnlyNote = await evaluate(
  `(document.querySelector('.overlay .cmd-perm-note')?.textContent || '').includes('不会改动服务器')`,
);
await evaluate(`[...document.querySelectorAll('.overlay .modal-foot .btn')].find(b => b.textContent.startsWith('取消'))?.click()`);
await sleep(250);

// 真正改防火墙/改密码/改文件仍要显示对应警告
await evaluate(
  `window.__emit('ai:confirm', { id: 'c4', termId: '${confirmTerm}', title: '修改配置',`
  + ` summary: '', cmds: ['firewall-cmd --add-port=8080/tcp --permanent', 'passwd root', "sed -i 's/a/b/' /etc/nginx/nginx.conf"] })`,
);
await sleep(350);
report.aiConfirmRealRisks = await evaluate(
  `[...document.querySelectorAll('.overlay .cmd-perm-risk')].map(e => (e.className.split(' ').pop() || '') + ':' + e.textContent).join(' | ')`,
);
await evaluate(`[...document.querySelectorAll('.overlay .modal-foot .btn')].find(b => b.textContent.startsWith('取消'))?.click()`);
await sleep(250);

// 思考中的转圈动画 + 同一段会话里的追问会带上之前的问答
await evaluate(`document.dispatchEvent(new KeyboardEvent('keydown', { key: ' ', code: 'Space', ctrlKey: true, bubbles: true }))`);
await sleep(350);
await evaluate(`(() => { const i = document.querySelector('.ai-dialog .ai-input'); i.value = '第一问'; i.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true })); return true; })()`);
await sleep(120);
report.aiWaitingSpinner = await evaluate(`(() => {
  const w = document.querySelector('.ai-dialog .ai-waiting');
  if (!w) return 'none';
  return 'spinner=' + w.querySelectorAll('.ai-spinner').length + ' text=' + (w.querySelector('.ai-waiting-text')?.textContent || '');
})()`);
report.aiStopBtnBusy = await evaluate(`(() => {
  const b = document.querySelector('.ai-dialog .ai-send-btn');
  return b ? 'busy=' + b.classList.contains('busy') + ' title=' + b.title : 'none';
})()`);
report.aiStopBtnPos = await evaluate(`(() => {
  const i = document.querySelector('.ai-dialog .ai-input');
  const b = document.querySelector('.ai-dialog .ai-send-btn');
  if (!i || !b) return 'none';
  const ir = i.getBoundingClientRect(), br = b.getBoundingClientRect();
  return 'in=' + (br.left >= ir.left && br.right <= ir.right && br.top >= ir.top && br.bottom <= ir.bottom)
    + ' dy=' + Math.round(Math.abs((br.top + br.height / 2) - (ir.top + ir.height / 2)))
    + ' inWrap=' + !!b.closest('.ai-input-wrap');
})()`);
await evaluate(`document.querySelector('.ai-dialog .ai-send-btn')?.click()`);
await sleep(80);
report.aiStopCalled = await evaluate(`'calls=' + (window.__aiStopCalls || []).length + ' title=' + (document.querySelector('.ai-dialog .ai-send-btn')?.title || '')`);
await sleep(500);
// 兜底场景：后端只推了带「进行中」的 Todo、没发 ai:todo-done（旧版后端 / 事件丢失）。
// AI 已经不在处理，界面不能一直转圈。
await evaluate(`window.__emit('ai:todo', { termId: ${JSON.stringify(confirmTerm)}, todos: [
  { status: 'done', text: '检查配置' },
  { status: 'doing', text: '补全配置' },
  { status: 'doing', text: '启动服务' },
] })`);
await sleep(200);
report.todoFallbackNoDoneEvent = await evaluate(`(() => {
  const f = document.querySelector('.ai-dialog .ai-todo-float');
  if (!f) return 'none';
  const doing = [...f.querySelectorAll('.todo-row.doing')];
  return 'busy=' + f.classList.contains('idle')
    + ' spinning=' + doing.filter(r => getComputedStyle(r.querySelector('.todo-icon')).animationName !== 'none').length
    + ' states=' + [...f.querySelectorAll('.todo-row.doing .todo-state')].map(x => x.textContent).join('/')
    + ' summary=' + (f.querySelector('.todo-summary')?.textContent || '');
})()`);
await evaluate(`(() => { const i = document.querySelector('.ai-dialog .ai-input'); i.value = '第二问'; i.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true })); return true; })()`);
await sleep(650);
report.aiHistorySent = await evaluate(`(() => {
  const calls = window.__aiCalls || [];
  const c = calls[calls.length - 1];
  const h = c?.history || [];
  return 'role=' + (h[0]?.role || '') + ' first=' + (h[0]?.content || '') + ' n=' + h.length;
})()`);
await evaluate(`document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))`);
await sleep(200);

// tools panel (opened by default)
await sleep(400);
report.toolsOpen = await evaluate(`document.querySelector('.tools-host').classList.contains('open')`);
report.toolCards = await evaluate(`document.querySelectorAll('.tcard').length`);
report.toolHost = await evaluate(`document.querySelector('.th-name')?.textContent || ''`);
report.toolCpu = await evaluate(`document.querySelector('.tcard .tv-big')?.textContent || ''`);
report.toolParts = await evaluate(`document.querySelectorAll('.tlist .trow').length`);
report.toolTabs = await evaluate(`document.querySelectorAll('.tools-tab').length`);
report.toolRings = await evaluate(`document.querySelectorAll('.ring-item').length`);
report.toolRingsText = await evaluate(
  `[...document.querySelectorAll('.ring-item .ring-title')].map(e => e.textContent).join(' | ')`,
);
report.toolNetCount = await evaluate(`document.querySelectorAll('[data-ref="net"] .tnet').length`);
report.toolRouteCount = await evaluate(`document.querySelectorAll('[data-ref="routes"] .troute').length`);
await shot('ui-15-tools-overview.png');
await evaluate(`(() => { const c = document.querySelector('.tools-view.active') || document.querySelector('.tools-content'); if (!c) return; const s = c.querySelector('.tools-scroll') || c; s.scrollTop = 9999; if (c.parentElement) c.parentElement.scrollTop = 9999; })()`);
await sleep(250);
// 分组后的页签：先点组，再点子页签
const openTab = async (group, sub, sel = 'tools-tab') => {
  await evaluate(`[...document.querySelectorAll('.tools-tab')].find(b => b.textContent === '${group}')?.click()`);
  await sleep(250);
  if (sub) {
    await evaluate(`[...document.querySelectorAll('.tools-view.active .svc-tab')].find(b => b.textContent === '${sub}')?.click()`);
    await sleep(350);
  }
};
report.netHiddenNote = await evaluate(
  `[...document.querySelectorAll('.tempty')].map(e => e.textContent).filter(t => t.includes('隐藏')).join(' | ')`,
);
await shot('ui-16-tools-bottom.png');
await shot('ui-04-tools.png');
await openTab('资源','内存');
await sleep(250);
report.toolView = await evaluate(`document.querySelector('.tools-view.active')?.dataset.view || ''`);
report.memDonut = await evaluate(`document.querySelectorAll('.mem-donut circle').length`);
report.memProcs = await evaluate(`document.querySelectorAll('.tools-view.active [data-ref="memprocs"] .proc-row').length`);
report.memAvail = await evaluate(`document.querySelector('[data-ref="memAvailV"]')?.textContent || ''`);
await shot('ui-05-tools-mem.png');
await openTab('资源','磁盘');
await sleep(250);
report.toolViewDisk = await evaluate(`document.querySelector('.tools-view.active')?.dataset.view || ''`);
report.diskCards = await evaluate(`document.querySelectorAll('.tools-view.active .disk-card').length`);
await evaluate(`document.querySelector('.tools-view.active .lf-results')?.scrollIntoView()`);
await evaluate(`[...document.querySelectorAll('.tools-view.active .btn')].find(b => b.textContent.includes('扫描'))?.click()`);
await sleep(500);
report.lfItems = await evaluate(`document.querySelectorAll('.lf-item').length`);
await shot('ui-06-tools-disk.png');
await openTab('资源','网络');
await sleep(300);
report.netPorts = await evaluate(`document.querySelectorAll('.tools-view.active .lp-row').length`);
report.netStatVal = await evaluate(`document.querySelector('.tools-view.active .scard-val')?.textContent || ''`);
report.netChart = await evaluate(`document.querySelectorAll('[data-ref="netchart"] .spark-svg').length`);
await shot('ui-18-tools-net.png');
await openTab('服务','Docker');
await sleep(500);
report.dockerCards = await evaluate(`document.querySelectorAll('.dc-card').length`);
report.dockerName = await evaluate(`document.querySelector('.dc-name')?.textContent || ''`);
report.svcRows = await evaluate(`document.querySelectorAll('.svc-row').length`);
await shot('ui-19-tools-docker.png');
// 容器日志配色
await evaluate(`[...document.querySelectorAll('.tools-view.active .dc-card .btn')].find(b => b.textContent === '日志')?.click()`);
await sleep(700);
report.dockerLogLevels = await evaluate(
  `(() => { const all = [...document.querySelectorAll('.dl-line')]; return all.length + ' 行 / ' + ['dl-error','dl-warn','dl-ok','dl-info'].map(c => c + ':' + all.filter(x => x.classList.contains(c)).length).join(', '); })()`,
);
await shot('ui-37-docker-log.png');
await evaluate(`[...document.querySelectorAll('.modal-foot .btn')].find(b => b.textContent === '关闭')?.click()`);
await sleep(300);
await evaluate(`[...document.querySelectorAll('.tools-view.active .svc-tab')].find(b => b.textContent === 'K8s')?.click()`);
await sleep(500);
report.k8sNodes = await evaluate(`document.querySelectorAll('.tools-view.active .k8s-row').length`);
report.k8sPods = await evaluate(`document.querySelectorAll('.tools-view.active .k8s-pod-row').length`);
await shot('ui-21-tools-k8s.png');
await openTab('资源','处理器');
await sleep(300);
report.cpuStatCards = await evaluate(`document.querySelectorAll('.tools-view.active .scard').length`);
report.cpuStatVals = await evaluate(
  `[...document.querySelectorAll('.tools-view.active .scard-val')].map(e => e.textContent).join(' | ')`,
);
report.cpuCores = await evaluate(`document.querySelectorAll('.tools-view.active .core-item').length`);
report.cpuProcs = await evaluate(`document.querySelectorAll('.tools-view.active .proc-row').length`);
report.cpuChart = await evaluate(`document.querySelectorAll('[data-ref="cpuchart"] .spark-svg').length`);
await shot('ui-17-cpu.png');

// 常用服务：子页签（Docker / Nginx / K8s）
await openTab('服务');
await sleep(600);
report.svcTabs = await evaluate(
  `[...document.querySelectorAll('.tools-view.active .svc-tab')].map(e => e.textContent).join(' | ')`,
);
await evaluate(`[...document.querySelectorAll('.tools-view.active .svc-tab')].find(b => b.textContent === 'Nginx')?.click()`);
await sleep(700);
report.ngxConfigs = await evaluate(
  `[...document.querySelectorAll('.tools-view.active .ngx-conf-path')].map(e => e.textContent).join(' | ')`,
);
report.ngxStatus = await evaluate(
  `document.querySelector('.tools-view.active .ngx-name')?.textContent || ''`,
);
await shot('ui-30-nginx.png');
// 配置文件编辑器：大窗口 + 保存并重载
await evaluate(`document.querySelector('.tools-view.active .ngx-conf')?.click()`);
await sleep(700);
report.ngxEditor = await evaluate(
  `(() => { const t = document.querySelector('.ngx-code'); if (!t) return 'none'; return [t.tagName, t.value.length, Math.round(t.getBoundingClientRect().width) + 'x' + Math.round(t.getBoundingClientRect().height)].join('|'); })()`,
);
report.ngxHighlight = await evaluate(
  `(() => { const p = document.querySelector('.ngx-hl'); return p ? [p.querySelectorAll('.ngx-t-dir').length, p.querySelectorAll('.ngx-t-punc').length, p.querySelectorAll('.ngx-t-str,.ngx-t-var,.ngx-t-num').length].join('/') : 'none'; })()`,
);
report.ngxBackupHint = await evaluate(`document.querySelector('.ngx-ed .ngx-ed-hint')?.textContent || ''`);
report.ngxTemplates = await evaluate(
  `[...document.querySelectorAll('.ngx-tpl option')].map(o => o.textContent).slice(0, 3).join(' | ')`,
);
report.ngxSaveBtn = await evaluate(
  `[...document.querySelectorAll('.modal-foot .btn')].map(b => b.textContent).join(' | ')`,
);
await evaluate(`[...document.querySelectorAll('.modal-foot .btn')].find(b => b.textContent.includes('保存'))?.click()`);
await sleep(600);
report.ngxSaveStatus = await evaluate(`document.querySelector('.ngx-save-ok, .ngx-save-fail')?.textContent || ''`);
await shot('ui-32-nginx-editor.png');
await evaluate(`document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))`);
await sleep(300);
await evaluate(`[...document.querySelectorAll('.tools-view.active .svc-tab')].find(b => b.textContent === 'K8s')?.click()`);
await sleep(500);
report.k8sInServices = await evaluate(`document.querySelectorAll('.tools-view.active .k8s-row').length`);
report.svcActions = await evaluate(
  `[...document.querySelectorAll('.tools-view.active .tcard-head .btn')].map(b => b.textContent).join(' | ')`,
);

// 工具显示与排序设置
await evaluate(`[...document.querySelectorAll('.tools-head .btn.icon')].find(b => b.textContent === '⚙')?.click()`);
await sleep(400);
report.toolSettingsRows = await evaluate(
  `[...document.querySelectorAll('.tl-row')].map(r => r.querySelector('.tl-name')?.textContent + ':' + (r.querySelector('.tl-group')?.value || '')).join(' | ')`,
);
report.todoInToolSettings = await evaluate(`[...document.querySelectorAll('.tl-name')].some(x => x.textContent === 'Todo')`);
report.topTabs = await evaluate(`[...document.querySelectorAll('.tools-tab')].map(b => b.textContent).join(' | ')`);
await shot('ui-33-tool-settings.png');
// 隐藏「处理器」并验证页签消失
await evaluate(`(() => { const r = [...document.querySelectorAll('.tl-row')].find(x => x.querySelector('.tl-name')?.textContent === '处理器'); const cb = r?.querySelector('input'); if (cb) { cb.checked = false; cb.dispatchEvent(new Event('change', { bubbles: true })); } })()`);
await evaluate(`[...document.querySelectorAll('.modal-foot .btn')].find(b => b.textContent === '完成')?.click()`);
await sleep(400);
report.tabsAfterHide = await evaluate(`[...document.querySelectorAll('.tools-tab')].map(b => b.textContent).join(' | ')`);
// 还原
await evaluate(`[...document.querySelectorAll('.tools-head .btn.icon')].find(b => b.textContent === '⚙')?.click()`);
await sleep(300);
await evaluate(`[...document.querySelectorAll('.modal-foot .btn')].find(b => b.textContent === '恢复默认')?.click()`);
await evaluate(`[...document.querySelectorAll('.modal-foot .btn')].find(b => b.textContent === '完成')?.click()`);
await sleep(300);

// 进程 / 路由
await evaluate(`[...document.querySelectorAll('.tools-tab')].find(b => b.textContent === '进程')?.click()`);
await sleep(700);
report.procRows = await evaluate(`document.querySelectorAll('.tools-view.active .pr-row').length`);
report.procFirst = await evaluate(`document.querySelector('.tools-view.active .pr-name')?.textContent || ''`);
report.procFilters = await evaluate(`[...document.querySelectorAll('.pr-filter')].map(b => b.textContent + (b.classList.contains('active') ? '*' : '')).join(' | ')`);
report.procBtns = await evaluate(`[...document.querySelectorAll('.pr-row:first-of-type .pr-actions .btn')].map(b => b.textContent).join(' | ')`);
await evaluate(`document.querySelector('.tools-view.active .pr-row .pr-actions .btn')?.click()`);
await sleep(500);
report.procLogSrc = await evaluate(`document.querySelector('.pr-log-src')?.textContent || ''`);
report.procLogBody = await evaluate(`(document.querySelector('.pr-log')?.textContent || '').slice(0, 60)`);
await evaluate(`[...document.querySelectorAll('.modal-foot .btn')].find(b => b.textContent === '关闭')?.click()`);
await sleep(300);
report.procOverlap = await evaluate(`(() => {
  const rows = [...document.querySelectorAll('.tools-view.active .pr-row')];
  if (rows.length < 2) return 'few';
  const a = rows[0].getBoundingClientRect(), b = rows[1].getBoundingClientRect();
  return b.top >= a.bottom - 1 ? 'ok' : 'OVERLAP ' + a.bottom.toFixed(0) + '>' + b.top.toFixed(0);
})()`);
await shot('ui-34-proc.png');
// 工具面板拖拽调宽
report.toolsResizer = await evaluate(`!!document.querySelector('.tools-resizer.on')`);
report.toolsWidthBefore = await evaluate(`Math.round(document.querySelector('.tools-host').getBoundingClientRect().width)`);
await evaluate(`(() => {
  const r = document.querySelector('.tools-resizer.on');
  if (!r) return 'no-resizer';
  const rect = r.getBoundingClientRect();
  const x = rect.left + 2, y = rect.top + 200;
  r.dispatchEvent(new MouseEvent('mousedown', { bubbles: true, clientX: x, clientY: y }));
  window.dispatchEvent(new MouseEvent('mousemove', { bubbles: true, clientX: x - 90, clientY: y }));
  window.dispatchEvent(new MouseEvent('mouseup', { bubbles: true, clientX: x - 90, clientY: y }));
  return 'dragged';
})()`);
await sleep(400);
report.toolsWidthAfter = await evaluate(`Math.round(document.querySelector('.tools-host').getBoundingClientRect().width)`);
await openTab('网络','路由');
await sleep(700);
report.routeRows = await evaluate(`document.querySelectorAll('.tools-view.active .rt-row').length`);
report.routeHero = await evaluate(`document.querySelector('.tools-view.active .rt-hero-main')?.textContent || ''`);
report.routeFlag = await evaluate(`document.querySelector('.tools-view.active .rt-banner')?.textContent || ''`);
report.routePolicyFold = await evaluate(
  `[...document.querySelectorAll('.tools-view.active .rt-fold summary')].map(s => s.textContent).join(' || ')`,
);
await shot('ui-35-route.png');
// 防火墙的放行端口下拉
await openTab('网络','防火墙');
await sleep(900);
report.pfField = await evaluate(`document.querySelector('.pf-trigger')?.textContent || ''`);
report.pfLabel = await evaluate(`document.querySelector('.pf-label')?.textContent || ''`);
await evaluate(`document.querySelector('.pf-trigger')?.click()`);
await sleep(300);
report.pfItems = await evaluate(`document.querySelectorAll('.pf-item').length`);
report.pfSearch = await evaluate(`!!document.querySelector('.pf-search')`);
await shot('ui-36-fw-ports.png', false);
await evaluate(`document.body.click()`);
await sleep(200);

// 日志
await evaluate(`[...document.querySelectorAll('.tools-tab')].find(b => b.textContent === '日志')?.click()`);
await sleep(800);
report.logInsights = await evaluate(
  `[...document.querySelectorAll('.tools-view.active .log-ins')].map(e => e.querySelector('.log-ins-name')?.textContent + '｜' + (e.querySelector('.log-ins-advice')?.textContent || '')).join(' || ')`,
);
report.logSummary = await evaluate(
  `[...document.querySelectorAll('.tools-view.active .log-summary-line')].map(e => e.textContent).join(' | ')`,
);
report.logGroups = await evaluate(`document.querySelectorAll('.tools-view.active .log-group').length`);
await shot('ui-38-logs.png');
await evaluate(`[...document.querySelectorAll('.tools-view.active .log-view-btn')].find(b => b.textContent === '时间线')?.click()`);
await sleep(300);
report.logRows = await evaluate(`document.querySelectorAll('.tools-view.active .log-row').length`);
report.logBadges = await evaluate(
  `[...document.querySelectorAll('.tools-view.active .log-badge')].map(e => e.textContent).join(' | ')`,
);
report.logCounts = await evaluate(
  `[...document.querySelectorAll('.tools-view.active .log-count')].map(e => e.textContent).join(' | ')`,
);
await shot('ui-31-logs.png');

// 防火墙页签
await openTab('网络','防火墙');
await sleep(600);
report.fwChips = await evaluate(
  `[...document.querySelectorAll('.tools-view.active .fw-chip')].map(e => e.textContent).join(' | ')`,
);
report.fwTags = await evaluate(
  `[...document.querySelectorAll('.tools-view.active .fw-tag')].map(e => e.textContent).join(' | ')`,
);
report.fwButtons = await evaluate(
  `[...document.querySelectorAll('.tools-view.active .fw-btns .btn')].map(e => e.textContent).join(' | ')`,
);
await shot('ui-29-firewall.png');
await evaluate(`document.querySelector('.tools-head .btn.icon[title*="关闭"]')?.click()`);
await sleep(300);

// transfer window
await evaluate(`document.dispatchEvent(new KeyboardEvent('keydown', { key: 'F', ctrlKey: true, shiftKey: true, bubbles: true }))`);
await sleep(800);
report.xferPanes = await evaluate(`document.querySelectorAll('.xpane').length`);
report.xferLocalRows = await evaluate(`document.querySelectorAll('.xpane.local .ftile').length`);
report.xferRemoteRows = await evaluate(`document.querySelectorAll('.xpane.remote .ftile').length`);
await shot('ui-04-transfer.png');

// 亮色主题下的传输窗口：应使用蓝白配色
await evaluate(`document.documentElement.dataset.theme = 'light'`);
await sleep(250);
report.lightFolderFill = await evaluate(
  `(() => { const p = document.querySelector('.ftile.dir .fo-front'); return p ? getComputedStyle(p).fill : ''; })()`,
);
// 浅色主题下的行内命令与授权框命令：颜色要跟着主题变深（--code-cmd），不能还是深色主题的浅蓝
report.lightCodeColors = await evaluate(`(() => {
  const box = document.createElement('div');
  box.innerHTML = '<span class="ai-md-inline"><code class="ai-md-code">http://192.168.30.10:81/</code></span>'
    + '<ol class="cmd-perm-cmds"><li class="cmd-perm-cmd"><code>systemctl --reload nginx</code></li></ol>';
  document.body.append(box);
  const inline = box.querySelector('.ai-md-code');
  const perm = box.querySelector('.cmd-perm-cmd code');
  const ic = getComputedStyle(inline).color;
  const pc = getComputedStyle(perm).color;
  const bg = getComputedStyle(inline).backgroundColor;
  const rgb = (s) => (s.match(/\\d+/g) || []).slice(0, 3).map(Number);
  const lum = (arr) => {
    const f = (c) => { c /= 255; return c <= 0.03928 ? c / 12.92 : Math.pow((c + 0.055) / 1.055, 2.4); };
    return 0.2126 * f(arr[0]) + 0.7152 * f(arr[1]) + 0.0722 * f(arr[2]);
  };
  const l1 = lum(rgb(ic)), l2 = lum(rgb(bg));
  const contrast = (Math.max(l1, l2) + 0.05) / (Math.min(l1, l2) + 0.05);
  const token = getComputedStyle(document.documentElement).getPropertyValue('--code-cmd').trim();
  box.remove();
  return 'inline=' + ic + ' perm=' + pc + ' bg=' + bg + ' same=' + (ic === pc)
    + ' contrast=' + contrast.toFixed(2) + ' readable=' + (ic === pc && contrast >= 4.5) + ' token=' + token;
})()`);
await shot('ui-13-transfer-light.png');
await evaluate(`document.documentElement.dataset.theme = 'dark'`);
await sleep(150);

// 多选：直接点文件即可累加选择
await evaluate(`document.querySelectorAll('.xpane.local .ftile')[0].click()`);
await sleep(120);
await evaluate(`document.querySelectorAll('.xpane.local .ftile')[3].click()`);
await sleep(150);
report.checkedCount = await evaluate(`document.querySelectorAll('.xpane.local .ftile.sel').length`);
report.upBtnText = await evaluate(`document.querySelector('.tbtn.up')?.textContent || ''`);
await shot('ui-14-transfer-multi.png');
// 只保留一个选中用于上传测试
await evaluate(`document.querySelectorAll('.xpane.local .ftile')[0].click()`);

// select a local file and upload
await evaluate(`document.querySelector('.tbtn.up')?.click()`);
await sleep(900);
report.queueRows = await evaluate(`document.querySelectorAll('.qrow').length`);
report.queueStatus = await evaluate(`document.querySelector('.qrow .qstatus')?.textContent || ''`);
report.queueFill = await evaluate(`document.querySelector('.qrow .qfill')?.style.width || ''`);
report.flashTiles = await evaluate(`document.querySelectorAll('.xpane.remote .ftile.flash').length`);
await shot('ui-05-transfer-running.png');

// drag & drop: local row -> remote pane
await evaluate(`(() => {
  const row = document.querySelectorAll('.xpane.local .ftile')[3];
  const dt = new DataTransfer();
  row.dispatchEvent(new DragEvent('dragstart', { bubbles: true, dataTransfer: dt }));
  const list = document.querySelector('.xpane.remote .xpane-list');
  list.dispatchEvent(new DragEvent('dragover', { bubbles: true, dataTransfer: dt }));
  list.dispatchEvent(new DragEvent('drop', { bubbles: true, dataTransfer: dt }));
})()`);
await sleep(700);
report.queueAfterDrag = await evaluate(`document.querySelectorAll('.qrow').length`);
report.dragDropClass = await evaluate(`!!document.querySelector('.xpane.remote .xpane-list.drop')`);
await shot('ui-06-transfer-drag.png');
await evaluate(`document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))`);
await sleep(250);

// edit session (rules + swatches)
await evaluate(
  `(() => { const el = [...document.querySelectorAll('.session-item')].find(e => e.textContent.includes('生产 Web')); const r = el.getBoundingClientRect(); el.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, clientX: r.left + 30, clientY: r.top + 10 })); })()`,
);
await sleep(300);
// 右键菜单里应该有「移动到分组」，悬停展开二级菜单列出已有分组
report.sidebarMenu = await evaluate(
  `[...document.querySelectorAll('.menu > .menu-item')].map(e => e.textContent.trim()).join(' | ')`,
);
await evaluate(
  `(() => { const it = [...document.querySelectorAll('.menu > .menu-item')].find(e => e.textContent.includes('移动到分组')); it?.dispatchEvent(new MouseEvent('mouseenter')); })()`,
);
await sleep(300);
report.moveSubmenu = await evaluate(
  `[...document.querySelectorAll('.menu.submenu .menu-item')].map(e => e.textContent.trim()).join(' | ')`,
);
await shot('ui-27-move-group.png');
await evaluate(`document.body.dispatchEvent(new MouseEvent('mousedown', { bubbles: true }))`);
await sleep(200);

await evaluate(
  `(() => { const el = [...document.querySelectorAll('.session-item')].find(e => e.textContent.includes('生产 Web')); const r = el.getBoundingClientRect(); el.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, clientX: r.left + 30, clientY: r.top + 10 })); })()`,
);
await sleep(300);
await evaluate(`[...document.querySelectorAll('.menu-item')].find(e => e.textContent.includes('编辑')).click()`);
await sleep(500);
report.editModal = await evaluate(`document.querySelectorAll('.session-form').length`);
report.ruleRows = await evaluate(`document.querySelectorAll('.fwd-row').length`);
report.swatches = await evaluate(`document.querySelectorAll('.swatch').length`);
report.autoSwatch = await evaluate(`document.querySelectorAll('.swatch.auto').length`);
// 标记颜色不再出现容易被当成报错/警告的绿/黄/红，旧会话存下的也会被换成中性色
report.swatchSemantic = await evaluate(`(() => {
  const bad = ['rgb(127, 216, 143)', 'rgb(230, 192, 123)', 'rgb(240, 113, 120)'];
  const all = [...document.querySelectorAll('.swatch')].map(e => getComputedStyle(e).backgroundColor);
  return 'bad=' + all.filter(c => bad.includes(c)).length
    + ' colors=' + all.filter(c => !c.includes('0, 0, 0')).length;
})()`);
report.legacyDots = await evaluate(`(() => {
  const bad = ['rgb(127, 216, 143)', 'rgb(230, 192, 123)', 'rgb(240, 113, 120)'];
  return [...document.querySelectorAll('.session-item .dot')].filter(e => bad.includes(getComputedStyle(e).backgroundColor)).length;
})()`);
// 分组输入：聚焦后应列出已有分组，而不是浏览器原生的大白框
await evaluate(
  `(() => { const i = document.querySelector('.combo input'); i.focus(); i.value = '生产'; i.dispatchEvent(new Event('input', { bubbles: true })); })()`,
);
await sleep(300);
report.comboOptions = await evaluate(
  `[...document.querySelectorAll('.combo-item')].map(e => e.textContent.trim()).join(' | ')`,
);
report.comboStyle = await evaluate(
  `(() => { const m = document.querySelector('.combo-menu'); const i = document.querySelector('.combo input'); return [m ? getComputedStyle(m).backgroundColor : 'no-menu', i ? getComputedStyle(i).backgroundColor : 'no-input'].join(' | '); })()`,
);
await shot('ui-06-edit-session.png');
await evaluate(`document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))`);
await sleep(250);

// settings：深色/浅色开关 + 主题列表
await evaluate(`document.dispatchEvent(new KeyboardEvent('keydown', { key: ',', ctrlKey: true, bubbles: true }))`);
await sleep(450);
report.settingsModal = await evaluate(`document.querySelectorAll('.settings-form').length`);
report.settingsSections = await evaluate(`document.querySelectorAll('.settings-section').length`);
report.themeItemsBefore = await evaluate(`document.querySelectorAll('.dd-item').length`);
await evaluate(`document.querySelector('.dd-btn')?.click()`);
await sleep(250);
report.themeItems = await evaluate(`document.querySelectorAll('.dd-item').length`);
report.themeSeg = await evaluate(`document.querySelectorAll('.seg-btn').length`);
await shot('ui-10-settings.png');
const themeBefore = await evaluate(`getComputedStyle(document.documentElement).getPropertyValue('--term-bg').trim()`);
await evaluate(`[...document.querySelectorAll('.dd-item')][1]?.click()`);
await sleep(400);
const themeAfter = await evaluate(`getComputedStyle(document.documentElement).getPropertyValue('--term-bg').trim()`);
report.themeChanged = themeBefore !== themeAfter;
report.themeBg = themeAfter;
await shot('ui-09-theme-picker.png');
await evaluate(`document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))`);
await sleep(300);

// forwarding
await evaluate(`document.querySelector('.rail-btn[title*="转发"]').click()`);
await sleep(500);
report.fwdRows = await evaluate(`document.querySelectorAll('.fwd-row').length`);
report.fwdBadge = await evaluate(`document.querySelector('.fwd-row .badge')?.textContent || ''`);
await shot('ui-08-forwards.png');
await evaluate(`document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))`);
await sleep(250);

// 高亮规则
await evaluate(`document.querySelector('.status-btn[title*="高亮"]')?.click()`);
await sleep(400);
report.hlRows = await evaluate(`document.querySelectorAll('.hl-row').length`);
report.hlNames = await evaluate(
  `[...document.querySelectorAll('.hl-name')].slice(0, 4).map(e => e.textContent).join(' | ')`,
);
await shot('ui-20-highlight-rules.png');
await evaluate(`document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))`);
await sleep(200);

// 版本更新：标题栏版本号后面的红点 → 点开面板
report.verDot = await evaluate(
  `(() => { const d = document.querySelector('.ver-dot'); if (!d) return 'none'; return d.classList.contains('hidden') ? 'hidden' : 'shown'; })()`,
);
await evaluate(`document.querySelector('.ver-dot')?.click()`);
await sleep(900);
report.updateModal = await evaluate(`document.querySelectorAll('.upd').length`);
report.updateSub = await evaluate(`document.querySelector('.upd-sub')?.textContent || ''`);
report.updateNotes = await evaluate(
  `[...document.querySelectorAll('.upd-notes-h, .upd-notes-li')].map(e => e.textContent).join(' | ')`,
);
report.updateBtns = await evaluate(
  `[...document.querySelectorAll('.upd-foot .btn')].map(b => b.textContent).join(' | ')`,
);
await shot('ui-25-update.png');
// 点「忽略本次更新」→ 标题栏红点消失
await evaluate(
  `[...document.querySelectorAll('.upd-foot .btn')].find(b => b.textContent.includes('忽略'))?.click()`,
);
await sleep(500);
report.dotAfterIgnore = await evaluate(
  `(() => { const d = document.querySelector('.ver-dot'); return !d || d.classList.contains('hidden'); })()`,
);
await evaluate(`document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))`);
await sleep(300);

// 再打开一次，点「立即更新」：进度条内嵌在说明上方，不单独占一页
await evaluate(`document.querySelector('.titlebar .ver')?.click()`);
await sleep(800);
await evaluate(
  `[...document.querySelectorAll('.upd-foot .btn')].find(b => b.textContent.includes('立即更新'))?.click()`,
);
await sleep(700);
report.updateInlineProgress = await evaluate(`document.querySelectorAll('.upd-inline-progress').length`);
report.updateNotesKept = await evaluate(
  `[...document.querySelectorAll('.upd-notes-h, .upd-notes-li')].map(e => e.textContent).join(' | ')`,
);
report.updatePct = await evaluate(`document.querySelector('.upd-inline-pct')?.textContent || ''`);
report.updateDlBtns = await evaluate(
  `[...document.querySelectorAll('.upd-foot .btn')].map(b => b.textContent).join(' | ')`,
);
report.verProgShown = await evaluate(
  `(() => { const p = document.querySelector('.ver-prog'); return p && !p.classList.contains('hidden') ? p.textContent : 'hidden'; })()`,
);
await shot('ui-25b-update-progress.png');
// 下载完成后不再自动重启：面板切到「立即重启 / 稍后重启」
await sleep(1600);
report.updateReadyBtns = await evaluate(
  `[...document.querySelectorAll('.upd-foot .btn')].map(b => b.textContent).join(' | ')`,
);
report.verProgReady = await evaluate(
  `(() => { const p = document.querySelector('.ver-prog'); return p ? p.className + ':' + p.textContent : 'none'; })()`,
);
await shot('ui-25c-update-ready.png');
await evaluate(`document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))`);
await sleep(200);

// 已下载完成后再点标题栏：不该先等一次网络检查，面板要立刻显示「立即重启」
await evaluate(`
  window.go.main.App.CheckUpdate = () => new Promise((resolve) => setTimeout(() => resolve({
    current: '0.1.0', latest: '0.2.0', hasUpdate: true, notes: '## 慢检查\\n- 这次检查故意慢 1.2 秒',
    publishedAt: '2026-12-03 10:00', pageUrl: '', assetUrl: 'https://example.com/emterm.exe',
    assetName: 'emterm.exe', size: 0, error: '' }), 1200));
`);
await evaluate(`document.querySelector('.titlebar .ver')?.click()`);
await sleep(250);
report.readyReopenBtns = await evaluate(
  `[...document.querySelectorAll('.upd-foot .btn')].map(b => b.textContent).join(' | ')`,
);
report.readyReopenSpinner = await evaluate(`document.querySelectorAll('.upd-loading').length`);
await sleep(1400);
await evaluate(`document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))`);
await sleep(200);

// 已是最新版本时也要显示当前版本的更新说明
await evaluate(`
  window.go.main.App.CheckUpdate = async () => ({ current: '0.1.0', latest: '0.1.0', hasUpdate: false,
    notes: '## 本版说明\\n- 已是最新也要能看到说明', publishedAt: '2026-12-03 10:00',
    pageUrl: '', assetUrl: '', assetName: '', size: 0, error: '' });
`);
await evaluate(`document.querySelector('.titlebar .ver')?.click()`);
await sleep(800);
report.latestNotes = await evaluate(
  `[...document.querySelectorAll('.upd-notes-h, .upd-notes-li')].map(e => e.textContent).join(' | ')`,
);
report.latestOk = await evaluate(`document.querySelector('.upd-ok-title')?.textContent || ''`);
await shot('ui-26-update-latest.png');
await evaluate(`document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))`);
await sleep(200);
report.typeCards = await evaluate(`document.querySelectorAll('.type-card').length`);
report.railDesktopBtn = await evaluate(
  `[...document.querySelectorAll('.rail-btn')].some(b => b.title.includes('桌面'))`,
);
await shot('ui-24-no-desktop-ui.png');

// 侧边栏（约 360px 宽）里的同一段 AI 回复：代码按钮不重叠、长命令正常换行
await evaluate(`document.querySelector('.rail-btn[title*="工具"]')?.click()`);
await sleep(600);
await evaluate(`[...document.querySelectorAll('.tools-tab')].find(b => b.dataset.tab === 'ai')?.click()`);
await sleep(700);
report.aiSidebarLayout = await evaluate(`(() => {
  const pane = [...document.querySelectorAll('.ai-pane')].find(p => p.getClientRects().length);
  if (!pane) return 'none';
  const btns = [...pane.querySelectorAll('.ai-code-line-actions .btn, .ai-code-bar .btn')];
  let over = 0;
  for (let i = 0; i < btns.length; i++) {
    for (let j = i + 1; j < btns.length; j++) {
      const a = btns[i].getBoundingClientRect(), b = btns[j].getBoundingClientRect();
      if (a.width && b.width && a.left < b.right - 1 && b.left < a.right - 1 && a.top < b.bottom - 1 && b.top < a.bottom - 1) over++;
    }
  }
  const clipped = btns.filter((b) => {
    const box = b.closest('.ai-code').getBoundingClientRect(), r = b.getBoundingClientRect();
    return r.right > box.right + 1 || r.left < box.left - 1;
  }).length;
  return 'w=' + Math.round(pane.getBoundingClientRect().width) + ' rows=' + pane.querySelectorAll('.ai-code-line').length
    + ' btns=' + btns.length + ' overlap=' + over + ' clipped=' + clipped;
})()`);
report.aiSidebarTodo = await evaluate(`(() => {
  const pane = [...document.querySelectorAll('.ai-pane')].find(p => p.getClientRects().length);
  const f = pane?.querySelector('.ai-todo-float');
  if (!f) return 'none';
  const q = pane.querySelector('.ai-query');
  return 'hidden=' + f.hidden
    + ' open=' + f.classList.contains('open')
    + ' above=' + (f.getBoundingClientRect().bottom <= q.getBoundingClientRect().top + 1)
    + ' summary=' + (f.querySelector('.todo-summary')?.textContent || '');
})()`);
await shot('ui-11d-ai-sidebar-code.png');

// 重启软件后 Todo 不能转圈：会话存盘时某一步可能停在「进行中」（比如软件被关掉、SSH 断了），
// 下次打开这段会话，后端并没有在处理，残留的「进行中」必须显示成「未完成」、不转圈。
// 做法仿照真实场景：往当前设备的键下写一段带 doing 的对话，整页重载，再打开 AI 面板看。
const staleChatID = '0f0e0d0c-0b0a-4908-8706-050403020100';
const staleDevice = 'root@10.0.0.11:22';
await evaluate(`(() => {
  localStorage.setItem('emterm.ai.v2.${staleDevice}.${staleChatID}', JSON.stringify({
    id: '${staleChatID}', title: '装 Nginx 装到一半断了', updatedAt: Date.now(),
    messages: [{ role: 'user', text: '帮我安装 Nginx' }, { role: 'ai', text: 'AI 正在思考…' }],
    promptHistory: ['帮我安装 Nginx'],
    todos: [
      { status: 'done', text: '检查 yum 源' },
      { status: 'doing', text: '安装 Nginx' },
      { status: 'pending', text: '启动服务' },
    ],
  }));
  return true;
})()`);
await send('Page.reload');
let reloaded = false;
for (let i = 0; i < 100; i++) {
  await sleep(200);
  try {
    if ((await evaluate(`document.querySelectorAll('.session-item').length`)) >= 3) {
      reloaded = true;
      break;
    }
  } catch {
    /* 页面还没准备好 */
  }
}
report.todoAfterReloadBoot = reloaded;
// 连上当前设备，AI 面板才会出现；打开工具侧栏、切到 AI 标签、展开 Todo
await evaluate(`document.querySelector('.rail-btn[title*="工具"]')?.click()`);
await sleep(300);
await evaluate(
  `[...document.querySelectorAll('.session-item')].find(e => e.textContent.includes('生产 Web')).dispatchEvent(new MouseEvent('dblclick', { bubbles: true }))`,
);
await sleep(600);
await evaluate(`[...document.querySelectorAll('.tools-tab')].find(b => b.dataset.tab === 'ai')?.click()`);
await sleep(500);
report.todoAfterReloadTitle = await evaluate(`document.querySelector('.ai-pane:not(.dialog-mode) .ai-sess-title-current')?.textContent || ''`);
await evaluate(`document.querySelector('.ai-pane:not(.dialog-mode) .ai-todo-head')?.click()`);
await sleep(250);
report.todoAfterReload = await evaluate(`(() => {
  const f = document.querySelector('.ai-pane:not(.dialog-mode) .ai-todo-float');
  if (!f) return 'none';
  const doing = [...f.querySelectorAll('.todo-row.doing')];
  return 'shown=' + !f.hidden
    + ' idle=' + f.classList.contains('idle')
    + ' doing=' + doing.length
    + ' spinning=' + doing.filter(r => getComputedStyle(r.querySelector('.todo-icon')).animationName !== 'none').length
    + ' states=' + [...f.querySelectorAll('.todo-row.doing .todo-state')].map(x => x.textContent).join('/')
    + ' summary=' + (f.querySelector('.todo-summary')?.textContent || '');
})()`);

// ---------- 导入会话（iShellPro / Xshell 等其它客户端） ----------
// 前面的用例可能留着「选择要监控的会话」面板（palette-overlay），先关掉再测导入弹窗
await evaluate(`(() => {
  for (let i = 0; i < 4; i++) {
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
  }
  for (let i = 0; i < 4; i++) {
    const b = [...document.querySelectorAll('.overlay .modal-head .btn.icon')].pop();
    if (!b) break;
    b.click();
  }
  return document.querySelectorAll('.overlay, .palette-overlay').length;
})()`);
await sleep(200);
await evaluate(`document.querySelector('.import-session-btn')?.click()`);
await sleep(500);
report.importDialog = await evaluate(`(() => {
  const m = document.querySelector('.modal');
  if (!m) return 'none';
  const rows = [...m.querySelectorAll('.import-row')];
  return {
    title: m.querySelector('.modal-title')?.textContent || '',
    status: m.querySelector('.import-status')?.textContent || '',
    groups: [...m.querySelectorAll('.import-group')].map(g => g.querySelector('.import-src')?.textContent + '|' + g.querySelectorAll('.import-row').length),
    rows: rows.length,
    checked: rows.filter(r => r.querySelector('.import-chk')?.checked).length,
    disabled: rows.filter(r => r.querySelector('.import-chk')?.disabled).length,
    badges: [...m.querySelectorAll('.import-badge')].map(b => b.textContent),
    btn: m.querySelector('.modal-foot .btn.primary')?.textContent || '',
    btnDisabled: m.querySelector('.modal-foot .btn.primary')?.disabled,
    tip: (m.querySelector('.import-tip')?.textContent || '').includes('不会修改源客户端'),
    scanCall: JSON.stringify((window.__importScanCalls || [])[0] || null),
  };
})()`);
report.importBtnPos = await evaluate(`(() => {
  const b = document.querySelector('.import-session-btn'), n = document.querySelector('.new-session-btn');
  if (!b || !n) return 'none';
  const rb = b.getBoundingClientRect(), rn = n.getBoundingClientRect();
  return 'text=' + b.textContent + ' sameHead=' + (b.parentElement === n.parentElement)
    + ' beforeNew=' + (rb.right <= rn.left + 1)
    + ' inView=' + (rb.left >= 0 && rb.right <= innerWidth && rb.top >= 0);
})()`);
report.importOverflow = await evaluate(`(() => {
  const l = document.querySelector('.import-list'), m = document.querySelector('.modal');
  if (!l || !m) return 'none';
  const r = m.getBoundingClientRect();
  return 'modalTop=' + Math.round(r.top) + ' modalBottom=' + Math.round(r.bottom) + ' vh=' + innerHeight
    + ' listScrolls=' + (l.scrollHeight > l.clientHeight) + ' docOverflowX=' + (document.documentElement.scrollWidth - innerWidth);
})()`);
await shot('ui-27a-import-dialog.png');

// 手动输入路径再扫描：路径合并进扫描，结果带警告
await evaluate(`(() => {
  const inp = document.querySelector('.import-toolbar .input');
  inp.value = 'C:\\\\Users\\\\me\\\\.ssh\\\\config';
  inp.dispatchEvent(new Event('input', { bubbles: true }));
  [...document.querySelectorAll('.import-toolbar .btn')].find(b => b.textContent === '扫描')?.click();
  return true;
})()`);
await sleep(450);
report.importAfterManual = await evaluate(`(() => {
  const calls = window.__importScanCalls || [];
  const last = calls[calls.length - 1] || {};
  const rows = [...document.querySelectorAll('.import-row')];
  return {
    callCount: calls.length,
    auto: last.auto,
    paths: last.paths,
    rows: rows.length,
    checked: rows.filter(r => r.querySelector('.import-chk')?.checked).length,
    warnShown: !document.querySelector('.import-warnings')?.classList.contains('hidden'),
    warnText: document.querySelector('.import-warn-line')?.textContent || '',
    status: document.querySelector('.import-status')?.textContent || '',
  };
})()`);

// 「选择文件…」返回了同一个路径：不应重复追加
await evaluate(`[...document.querySelectorAll('.import-toolbar .btn')].find(b => b.textContent.includes('选择文件'))?.click()`);
await sleep(450);
report.importFilePick = await evaluate(`(() => {
  const calls = window.__importScanCalls || [];
  const last = calls[calls.length - 1] || {};
  return { callCount: calls.length, paths: last.paths, rows: document.querySelectorAll('.import-row').length };
})()`);
await shot('ui-27b-import-manual.png');

// 取消勾选第一条可导入项后导入：只导入剩下的，进「未分组」
await evaluate(`document.querySelector('.import-row.selected .import-chk')?.click()`);
await sleep(120);
report.importBtnAfterUncheck = await evaluate(`document.querySelector('.modal-foot .btn.primary')?.textContent || ''`);
await evaluate(`document.querySelector('.modal-foot .btn.primary')?.click()`);
await sleep(800);
report.importResult = await evaluate(`(() => {
  const calls = window.__importCalls || [];
  const last = calls[calls.length - 1] || [];
  return {
    calls: calls.length,
    picked: last.map(x => x.name + '@' + x.host + ':' + x.port),
    modalGone: document.querySelectorAll('.modal').length === 0,
    toast: document.querySelector('.toast')?.textContent || '',
    groups: [...document.querySelectorAll('.session-group')].map(e => e.textContent),
    imported: [...document.querySelectorAll('.session-item')]
      .filter(e => /10\\.0\\.0\\.22:2222|47\\.100\\.1\\.30:22|47\\.100\\.1\\.10:22/.test(e.querySelector('.session-sub')?.textContent || ''))
      .map(e => e.querySelector('.session-name')?.textContent + '|' + e.querySelector('.session-sub')?.textContent),
    color: [...document.querySelectorAll('.session-item')].find(e => (e.querySelector('.session-sub')?.textContent || '') === 'dba@10.0.0.22:2222')?.style.getPropertyValue('--session-color') || '',
    count: document.querySelectorAll('.session-item').length,
  };
})()`);

// 关于弹窗：EmTerm 标题后面应有「导出配置」「导入配置」入口
await evaluate(`(() => {
  document.querySelectorAll('.overlay .modal-head .btn.icon').forEach(b => b.click());
  document.querySelector('.status-btn[title="关于 EmTerm"]')?.click();
  return true;
})()`);
await sleep(400);
report.about = await evaluate(`(() => {
  const m = Array.from(document.querySelectorAll('.modal')).pop();
  if (!m) return 'none';
  const head = m.querySelector('.about-head');
  const name = head?.querySelector('.about-name')?.getBoundingClientRect();
  const btns = [...(head?.querySelectorAll('.about-actions .btn') || [])];
  return {
    title: m.querySelector('.modal-title')?.textContent || '',
    buttons: btns.map(b => b.textContent),
    afterName: name ? btns.every(b => b.getBoundingClientRect().left >= name.right - 1) : false,
    inView: name ? btns.every(b => { const r = b.getBoundingClientRect(); return r.left >= 0 && r.right <= innerWidth && r.top >= 0; }) : false,
  };
})()`);

// 点「导出配置」：弹出设密码的导出弹窗
await evaluate(`(() => {
  const m = Array.from(document.querySelectorAll('.modal')).pop();
  [...(m?.querySelectorAll('.about-actions .btn') || [])].find(b => b.textContent === '导出配置')?.click();
  return true;
})()`);
await sleep(350);
report.aboutExport = await evaluate(`(() => {
  const m = Array.from(document.querySelectorAll('.modal')).pop();
  return {
    title: m?.querySelector('.modal-title')?.textContent || '',
    passwordInputs: m ? m.querySelectorAll('input[type=password]').length : 0,
    submit: m?.querySelector('.modal-foot .btn.primary')?.textContent || '',
    hintMentionsAll: (m?.textContent || '').includes('全部会话') && (m?.textContent || '').includes('AI 对话历史'),
  };
})()`);

// 关闭导出弹窗，再点「导入配置」：空密码提交应提示错误
await evaluate(`(() => {
  const m = Array.from(document.querySelectorAll('.modal')).pop();
  [...(m?.querySelectorAll('.modal-foot .btn') || [])].find(b => b.textContent === '取消')?.click();
  document.querySelector('.status-btn[title="关于 EmTerm"]')?.click();
  return true;
})()`);
await sleep(350);
await evaluate(`(() => {
  const m = Array.from(document.querySelectorAll('.modal')).pop();
  [...(m?.querySelectorAll('.about-actions .btn') || [])].find(b => b.textContent === '导入配置')?.click();
  return true;
})()`);
await sleep(350);
report.aboutImport = await evaluate(`(() => {
  const m = Array.from(document.querySelectorAll('.modal')).pop();
  return {
    title: m?.querySelector('.modal-title')?.textContent || '',
    passwordInputs: m ? m.querySelectorAll('input[type=password]').length : 0,
    submit: m?.querySelector('.modal-foot .btn.primary')?.textContent || '',
  };
})()`);
await evaluate(`document.querySelector('.modal .modal-foot .btn.primary')?.click()`);
await sleep(150);
report.aboutImportEmptyPass = await evaluate(`(() => {
  const m = Array.from(document.querySelectorAll('.modal')).pop();
  return { error: m?.querySelector('.hint.error')?.textContent || '', stillOpen: !!m };
})()`);
await evaluate(`(() => {
  const m = Array.from(document.querySelectorAll('.modal')).pop();
  [...(m?.querySelectorAll('.modal-foot .btn') || [])].find(b => b.textContent === '取消')?.click();
  return true;
})()`);

console.log(JSON.stringify({ report, errors }, null, 2));

await send('Page.close').catch(() => {});
ws.close();
chrome.kill();
server.close();
try {
  fs.rmSync(profile, { recursive: true, force: true });
} catch {
  /* chrome may still hold files */
}
process.exit(errors.length ? 1 : 0);
