import { api } from './api';
import { h } from './dom';
import { openModal, toast } from './modal';

/**
 * Nginx 配置编辑器：语法高亮（textarea + 高亮层）、指令补全、模板插入、自动备份、保存并重载。
 */

interface Directive {
  name: string;
  desc: string;
}

const DIRECTIVES: Directive[] = [
  { name: 'server', desc: '定义一个虚拟主机' },
  { name: 'listen', desc: '监听端口，如 80 / 443 ssl' },
  { name: 'server_name', desc: '域名，如 example.com' },
  { name: 'location', desc: '按路径匹配，如 /api/ {' },
  { name: 'proxy_pass', desc: '反代到后端，如 http://127.0.0.1:8080' },
  { name: 'proxy_set_header', desc: '给后端加请求头（Host / X-Real-IP）' },
  { name: 'proxy_http_version', desc: '反代用的 HTTP 版本，WebSocket 要 1.1' },
  { name: 'proxy_buffering', desc: '反代缓冲开关' },
  { name: 'proxy_read_timeout', desc: '等后端响应的超时' },
  { name: 'proxy_connect_timeout', desc: '连后端的超时' },
  { name: 'proxy_redirect', desc: '改写后端返回的 Location' },
  { name: 'root', desc: '站点根目录' },
  { name: 'index', desc: '默认首页文件' },
  { name: 'try_files', desc: '依次尝试文件，最后回退' },
  { name: 'alias', desc: '把路径映射到另一个目录' },
  { name: 'error_page', desc: '错误页映射，如 404 /404.html' },
  { name: 'return', desc: '直接返回状态码或跳转' },
  { name: 'rewrite', desc: '重写 URL' },
  { name: 'if', desc: '条件判断' },
  { name: 'ssl_certificate', desc: '证书文件路径' },
  { name: 'ssl_certificate_key', desc: '证书私钥路径' },
  { name: 'ssl_protocols', desc: 'TLS 版本，如 TLSv1.2 TLSv1.3' },
  { name: 'ssl_ciphers', desc: '加密套件' },
  { name: 'ssl_session_cache', desc: '会话缓存' },
  { name: 'include', desc: '引入其它配置文件' },
  { name: 'upstream', desc: '定义后端服务器组' },
  { name: 'keepalive', desc: '长连接数（upstream 里）' },
  { name: 'access_log', desc: '访问日志路径' },
  { name: 'error_log', desc: '错误日志路径与级别' },
  { name: 'client_max_body_size', desc: '上传大小上限，如 100m' },
  { name: 'gzip', desc: '开启压缩' },
  { name: 'gzip_types', desc: '要压缩的类型' },
  { name: 'add_header', desc: '加响应头' },
  { name: 'expires', desc: '静态资源缓存时间' },
  { name: 'autoindex', desc: '目录列表开关' },
  { name: 'deny', desc: '拒绝某个来源 IP' },
  { name: 'allow', desc: '放行某个来源 IP' },
  { name: 'auth_basic', desc: '基础认证提示语' },
  { name: 'auth_basic_user_file', desc: '基础认证密码文件' },
  { name: 'limit_req', desc: '限流（配合 limit_req_zone）' },
  { name: 'worker_processes', desc: '工作进程数' },
  { name: 'worker_connections', desc: '单进程连接数' },
  { name: 'http', desc: 'http 配置块' },
  { name: 'events', desc: 'events 配置块' },
  { name: 'stream', desc: '四层代理配置块' },
  { name: 'map', desc: '变量映射' },
  { name: 'set', desc: '设置变量' },
];

export interface Template {
  name: string;
  desc: string;
  body: string;
}

export const TEMPLATES: Template[] = [
  {
    name: '反向代理',
    desc: '把域名反代到本机某个端口',
    body: `server {
    listen 80;
    server_name example.com;

    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }
}
`,
  },
  {
    name: 'WebSocket 反代',
    desc: '带 Upgrade/Connection 头的反代',
    body: `server {
    listen 80;
    server_name example.com;

    location /ws/ {
        proxy_pass http://127.0.0.1:9000;
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";
        proxy_set_header Host $host;
        proxy_read_timeout 3600s;
    }
}
`,
  },
  {
    name: 'HTTPS 443',
    desc: '已有证书；并把 80 跳转到 https',
    body: `server {
    listen 80;
    server_name example.com;
    return 301 https://$host$request_uri;
}

server {
    listen 443 ssl;
    http2 on;
    server_name example.com;

    ssl_certificate     /etc/nginx/ssl/example.com.crt;
    ssl_certificate_key /etc/nginx/ssl/example.com.key;
    ssl_protocols       TLSv1.2 TLSv1.3;
    ssl_session_cache   shared:SSL:10m;

    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-Proto https;
    }
}
`,
  },
  {
    name: '静态站点',
    desc: '纯前端/静态文件目录',
    body: `server {
    listen 80;
    server_name example.com;

    root /var/www/example;
    index index.html;

    location / {
        try_files $uri $uri/ /index.html;
    }

    location ~* \\.(js|css|png|jpg|svg|woff2)$ {
        expires 7d;
        add_header Cache-Control "public";
    }
}
`,
  },
  {
    name: '负载均衡',
    desc: 'upstream 多台后端 + 反代',
    body: `upstream app_backend {
    server 127.0.0.1:8081;
    server 127.0.0.1:8082;
    keepalive 32;
}

server {
    listen 80;
    server_name example.com;

    location / {
        proxy_pass http://app_backend;
        proxy_http_version 1.1;
        proxy_set_header Connection "";
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
    }
}
`,
  },
  {
    name: '目录浏览',
    desc: '开启 autoindex，按需加认证',
    body: `server {
    listen 80;
    server_name files.example.com;

    root /data/files;
    autoindex on;
    autoindex_exact_size off;

    location / {
        auth_basic "Restricted";
        auth_basic_user_file /etc/nginx/.htpasswd;
    }
}
`,
  },
];

/* ---------------- 语法高亮 ---------------- */

const esc = (s: string): string =>
  s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;');

const BLOCK_WORDS = new Set(['http', 'server', 'location', 'events', 'upstream', 'stream', 'map', 'if', 'types']);

function hlLine(line: string): string {
  const comment = line.indexOf('#');
  let code = comment >= 0 ? line.slice(0, comment) : line;
  const tail = comment >= 0 ? `<span class="ngx-t-comment">${esc(line.slice(comment))}</span>` : '';

  // 字符串先抽出来，避免里面内容被当关键字
  const strings: string[] = [];
  code = code.replace(/"[^"]*"|'[^']*'/g, (m) => {
    strings.push(m);
    return `\u0000${strings.length - 1}\u0000`;
  });

  code = esc(code);

  // 变量
  code = code.replace(/\$[A-Za-z_][A-Za-z0-9_]*/g, (m) => `<span class="ngx-t-var">${m}</span>`);

  // 行首指令
  code = code.replace(/^(\s*)([a-z_][a-z0-9_]*)/i, (_m, sp: string, word: string) => {
    const cls = BLOCK_WORDS.has(word) ? 'ngx-t-block' : 'ngx-t-dir';
    return `${sp}<span class="${cls}">${word}</span>`;
  });

  // 数字 / 端口 / 时间
  code = code.replace(/\b(\d+(?:\.\d+)?(?:ms|s|m|h|d|k|m|g)?)\b/gi, '<span class="ngx-t-num">$1</span>');

  // 括号分号
  code = code.replace(/([{};])/g, '<span class="ngx-t-punc">$1</span>');

  // 还原字符串
  code = code.replace(/\u0000(\d+)\u0000/g, (_m, i: string) => `<span class="ngx-t-str">${esc(strings[Number(i)])}</span>`);

  return code + tail;
}

function highlight(text: string): string {
  return text.split('\n').map(hlLine).join('\n') + '\n';
}

/* ---------------- 编辑器 ---------------- */

export interface EditorOptions {
  termId: string;
  path: string;
  /** 文件建好后就有内容，用于新建场景 */
  initial?: string;
  onSaved?: () => void;
}

export function openNginxEditor(o: EditorOptions): void {
  const ta = h('textarea', { class: 'ngx-code', spellcheck: 'false', wrap: 'off' }) as HTMLTextAreaElement;
  const pre = h('pre', { class: 'ngx-hl', 'aria-hidden': 'true' });
  const code = h('code', null, '');
  pre.append(code);
  const popup = h('div', { class: 'ngx-complete hidden' });
  const status = h('div', { class: 'ngx-save-status' });
  const head = h('div', { class: 'ngx-ed-head' });

  const wrap = h('div', { class: 'ngx-ed-wrap' }, [pre, ta, popup]);
  const body = h('div', { class: 'ngx-ed' }, [head, wrap, status]);

  const closeBtn = h('button', { class: 'btn', onclick: () => m.close() }, '关闭');
  const saveBtn = h('button', { class: 'btn primary', onclick: () => void save() }, '保存并重载');

  const m = openModal({
    title: o.path,
    body,
    footer: [closeBtn, saveBtn],
    width: Math.min(1100, Math.round(window.innerWidth * 0.94)),
    bodyClass: 'ngx-ed-body',
  });

  /* 顶部工具条：模板 + 补全提示 */
  const tplSel = h('select', { class: 'input ngx-tpl' }) as HTMLSelectElement;
  tplSel.append(h('option', { value: '' }, '插入模板…'));
  for (const t of TEMPLATES) tplSel.append(h('option', { value: t.name }, `${t.name} · ${t.desc}`));
  tplSel.addEventListener('change', () => {
    const t = TEMPLATES.find((x) => x.name === tplSel.value);
    tplSel.value = '';
    if (t) insertAtCaret(`\n${t.body}`);
  });
  head.append(tplSel, h('span', { class: 'ngx-ed-hint' }, 'Ctrl+S 保存 · Ctrl+Space 补全 · Tab 缩进'));

  /* 高亮同步 */
  const sync = (): void => {
    code.innerHTML = highlight(ta.value);
    pre.scrollTop = ta.scrollTop;
    pre.scrollLeft = ta.scrollLeft;
  };

  ta.addEventListener('input', () => {
    sync();
    showComplete();
  });
  ta.addEventListener('scroll', () => {
    pre.scrollTop = ta.scrollTop;
    pre.scrollLeft = ta.scrollLeft;
  });
  ta.addEventListener('click', () => showComplete());
  ta.addEventListener('blur', () => window.setTimeout(hideComplete, 150));

  /* 光标坐标（textarea 的经典做法：用镜像 div 量） */
  const measure = (): { top: number; left: number } => {
    const div = document.createElement('div');
    const cs = getComputedStyle(ta);
    for (const p of ['fontFamily', 'fontSize', 'fontWeight', 'lineHeight', 'letterSpacing', 'padding', 'border', 'whiteSpace', 'wordWrap'] as const) {
      div.style[p] = cs[p];
    }
    div.style.position = 'absolute';
    div.style.visibility = 'hidden';
    div.style.whiteSpace = 'pre';
    div.style.width = `${ta.clientWidth}px`;
    div.textContent = ta.value.slice(0, ta.selectionStart);
    const span = document.createElement('span');
    span.textContent = '\u200b';
    div.append(span);
    document.body.append(div);
    const top = span.offsetTop - ta.scrollTop;
    const left = span.offsetLeft - ta.scrollLeft;
    div.remove();
    return { top, left };
  };

  /* 补全 */
  let items: Directive[] = [];
  let sel = 0;

  function currentWord(): string {
    const before = ta.value.slice(0, ta.selectionStart);
    const m = /[A-Za-z_][A-Za-z0-9_]*$/.exec(before);
    return m ? m[0] : '';
  }

  function hideComplete(): void {
    popup.classList.add('hidden');
    items = [];
  }

  function showComplete(): void {
    const word = currentWord();
    if (word.length < 2) {
      hideComplete();
      return;
    }
    items = DIRECTIVES.filter((d) => d.name.startsWith(word) && d.name !== word).slice(0, 8);
    if (!items.length) {
      hideComplete();
      return;
    }
    sel = 0;
    paintComplete();
    const { top, left } = measure();
    popup.style.top = `${top + 22}px`;
    popup.style.left = `${Math.max(4, Math.min(left, wrap.clientWidth - 260))}px`;
    popup.classList.remove('hidden');
  }

  function paintComplete(): void {
    popup.replaceChildren(
      ...items.map((d, i) =>
        h('div', {
          class: `ngx-complete-item${i === sel ? ' active' : ''}`,
          onmousedown: (e: Event) => {
            e.preventDefault();
            applyComplete(d);
          },
        }, [h('span', { class: 'ngx-complete-name' }, d.name), h('span', { class: 'ngx-complete-desc' }, d.desc)]),
      ),
    );
  }

  function applyComplete(d: Directive): void {
    const before = ta.value.slice(0, ta.selectionStart);
    const word = currentWord();
    const start = before.length - word.length;
    ta.value = ta.value.slice(0, start) + d.name + ta.value.slice(ta.selectionStart);
    const pos = start + d.name.length;
    ta.selectionStart = ta.selectionEnd = pos;
    hideComplete();
    sync();
    ta.focus();
  }

  function insertAtCaret(text: string): void {
    const s = ta.selectionStart;
    ta.value = ta.value.slice(0, s) + text + ta.value.slice(ta.selectionEnd);
    ta.selectionStart = ta.selectionEnd = s + text.length;
    sync();
    ta.focus();
  }

  ta.addEventListener('keydown', (e: Event) => {
    const ke = e as KeyboardEvent;

    if (ke.key === 'Tab' && !popup.classList.contains('hidden') && items.length) {
      ke.preventDefault();
      applyComplete(items[sel]);
      return;
    }
    if (!popup.classList.contains('hidden') && items.length) {
      if (ke.key === 'ArrowDown') {
        ke.preventDefault();
        sel = (sel + 1) % items.length;
        paintComplete();
        return;
      }
      if (ke.key === 'ArrowUp') {
        ke.preventDefault();
        sel = (sel - 1 + items.length) % items.length;
        paintComplete();
        return;
      }
      if (ke.key === 'Enter') {
        ke.preventDefault();
        applyComplete(items[sel]);
        return;
      }
      if (ke.key === 'Escape') {
        ke.preventDefault();
        hideComplete();
        return;
      }
    }

    if (ke.key === 'Tab') {
      ke.preventDefault();
      insertAtCaret('  ');
      return;
    }
    if ((ke.ctrlKey || ke.metaKey) && ke.key === ' ') {
      ke.preventDefault();
      const word = currentWord();
      items = DIRECTIVES.filter((d) => !word || d.name.startsWith(word)).slice(0, 8);
      if (items.length) {
        sel = 0;
        paintComplete();
        const { top, left } = measure();
        popup.style.top = `${top + 22}px`;
        popup.style.left = `${Math.max(4, Math.min(left, wrap.clientWidth - 260))}px`;
        popup.classList.remove('hidden');
      }
      return;
    }
    if ((ke.ctrlKey || ke.metaKey) && ke.key.toLowerCase() === 's') {
      ke.preventDefault();
      void save();
    }
  });

  /* 备份 + 载入 */
  const setStatus = (node: HTMLElement): void => {
    status.replaceChildren(node);
  };

  const setBusy = (text: string): void => {
    setStatus(h('div', { class: 'ngx-save-loading' }, [h('div', { class: 'spinner' }), h('span', null, text)]));
  };

  const save = async (): Promise<void> => {
    saveBtn.disabled = true;
    closeBtn.disabled = true;
    setBusy('备份 → 写入 → nginx -t → reload…');
    try {
      const res = await api.nginxSaveConfig(o.termId, o.path, ta.value);
      if (res.testOk) {
        setStatus(
          h('div', { class: 'ngx-save-ok' }, `已保存，nginx -t 通过，已 reload${res.backup ? `（修改前备份：${res.backup}）` : ''}`),
        );
        toast('nginx 配置已保存并重载', 'ok', 4000);
        o.onSaved?.();
      } else {
        setStatus(
          h('div', {}, [
            h('div', { class: 'ngx-save-fail' }, '配置有问题，没有 reload（服务器已还原为修改前的文件）'),
            h('pre', { class: 'fw-pre' }, res.testMsg || '（nginx -t 没有输出）'),
          ]),
        );
      }
    } catch (e) {
      setStatus(h('div', { class: 'ngx-save-fail' }, String(e)));
    } finally {
      saveBtn.disabled = false;
      closeBtn.disabled = false;
    }
  };

  /* 打开即有内容 + 自动备份 */
  ta.value = o.initial ?? '';
  if (o.initial === undefined) {
    setBusy('读取配置文件…');
    void api
      .nginxConfig(o.termId, o.path)
      .then((text) => {
        ta.value = text.replace(/\r\n/g, '\n');
        sync();
        setStatus(h('div', { class: 'ngx-ed-hint' }, '正在自动备份修改前的文件…'));
        return api.nginxBackup(o.termId, o.path);
      })
      .then((bak) => {
        setStatus(h('div', { class: 'ngx-ed-hint' }, `已自动备份到：${bak}`));
        ta.focus();
      })
      .catch((e) => setStatus(h('div', { class: 'ngx-save-fail' }, String(e))));
  } else {
    sync();
    setStatus(h('div', { class: 'ngx-ed-hint' }, '新文件：保存时会先 nginx -t，通过才 reload'));
    ta.focus();
  }
}
