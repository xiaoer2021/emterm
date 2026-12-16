import { h } from './dom';

export interface MarkdownOptions {
  /** 非命令代码块上的「填入终端」按钮（不执行）；不传就不显示 */
  onSend?: (code: string) => void;
  /** 命令块上的「运行」按钮：直接把命令送进终端执行（会先弹权限确认） */
  onRun?: (cmds: string[]) => void;
  /** 复制 / 发送之后调用；Ctrl+Space 弹窗用它自动关掉弹窗 */
  onAction?: () => void;
  /** 判断这条命令是否已经在当前 AI 回复里执行过：是则不再显示「运行」按钮 */
  isRan?: (cmd: string) => boolean;
}

function escapeHTML(s: string): string {
  return s
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;');
}

/** 行内格式：先转义，再插入自己生成的标签，避免模型输出注入 HTML。 */
function inline(text: string): HTMLElement {
  const box = h('span', { class: 'ai-md-inline' });
  for (const part of text.split(/(`[^`\n]+`)/g)) {
    if (!part) continue;
    if (part.startsWith('`') && part.endsWith('`') && part.length > 2) {
      box.append(h('code', { class: 'ai-md-code' }, part.slice(1, -1)));
      continue;
    }
    let html = escapeHTML(part);
    html = html.replace(/\*\*([^*]+)\*\*/g, '<strong>$1</strong>');
    html = html.replace(/(^|[^*])\*([^*\n]+)\*/g, '$1<em>$2</em>');
    html = html.replace(/\[([^\]]+)\]\((https?:\/\/[^\s)]+)\)/g, '<a href="$2" target="_blank" rel="noreferrer">$1</a>');
    html = html.replace(/\n/g, '<br>');
    const span = h('span');
    span.innerHTML = html;
    box.append(span);
  }
  return box;
}

async function copyText(text: string): Promise<void> {
  try {
    await navigator.clipboard.writeText(text);
  } catch {
    const ta = document.createElement('textarea');
    ta.value = text;
    ta.style.position = 'fixed';
    ta.style.opacity = '0';
    document.body.append(ta);
    ta.select();
    document.execCommand('copy');
    ta.remove();
  }
}

/* ---------------- 代码块：配色 + 逐条命令 ---------------- */

const SHELL_LANGS = new Set([
  'sh', 'bash', 'shell', 'zsh', 'ksh', 'fish', 'console', 'terminal', 'shell-session',
  'powershell', 'pwsh', 'ps1', 'cmd', 'bat', 'batch', 'dos',
]);

const DIFF_LANGS = new Set(['diff', 'patch', 'udiff']);

/** 去掉 `$ `、`root@host:~# ` 这类提示符，只留命令本体。 */
function stripPrompt(line: string): string {
  return line.replace(/^\s*(?:[\w.@-]+:[^\s$#]*[$#]|[$❯➜>])\s+/, '');
}

/** `#` 注释的起点；忽略引号里的 #。 */
function commentStart(line: string): number {
  let quote = '';
  for (let i = 0; i < line.length; i++) {
    const c = line[i] ?? '';
    if (quote) {
      if (c === quote) quote = '';
      continue;
    }
    if (c === '"' || c === "'") {
      quote = c;
      continue;
    }
    if (c === '#' && (i === 0 || /\s/.test(line[i - 1] ?? ''))) return i;
  }
  return -1;
}

/** 单行 shell 配色：命令、参数、字符串、路径、数字、注释分开着色。 */
function highlightShell(line: string): string {
  const cut = commentStart(line);
  const head = cut < 0 ? line : line.slice(0, cut);
  const tail = cut < 0 ? '' : line.slice(cut);
  const out: string[] = [];
  let word = 0;
  for (const tok of head.match(/"[^"]*"?|'[^']*'?|\s+|[^\s"']+/g) ?? []) {
    if (!tok.trim()) {
      out.push(escapeHTML(tok));
      continue;
    }
    let cls = '';
    if (word === 0) cls = 'tk-cmd';
    else if (/^["']/.test(tok)) cls = 'tk-str';
    else if (/^-{1,2}[\w]/.test(tok)) cls = 'tk-flag';
    else if (/^(\|\||&&|\||;|>>|>|<|2>)$/.test(tok)) cls = 'tk-op';
    else if (/^[~/.]/.test(tok) || tok.includes('/')) cls = 'tk-path';
    else if (/^\d+$/.test(tok)) cls = 'tk-num';
    word++;
    out.push(cls ? `<span class="${cls}">${escapeHTML(tok)}</span>` : escapeHTML(tok));
  }
  if (tail) out.push(`<span class="tk-cmt">${escapeHTML(tail)}</span>`);
  return out.join('');
}

function highlightDiff(line: string): string {
  if (/^(\+\+\+|---)/.test(line)) return `<span class="tk-meta">${escapeHTML(line)}</span>`;
  if (line.startsWith('@@')) return `<span class="tk-hunk">${escapeHTML(line)}</span>`;
  if (line.startsWith('+')) return `<span class="tk-add">${escapeHTML(line)}</span>`;
  if (line.startsWith('-')) return `<span class="tk-del">${escapeHTML(line)}</span>`;
  return escapeHTML(line);
}

/** 没有标语言时，判断这段像不像命令（不像就按普通代码显示）。 */
function looksLikeCommands(lines: string[]): boolean {
  const real = lines.map((l) => l.trim()).filter((l) => l && !l.startsWith('#'));
  if (!real.length) return false;
  return real.every((l) => /^[\w.~/$-]/.test(l))
    && !real.some((l) => /^[[{<]/.test(l) || /^[\w.-]+\s*[:=]\s/.test(l) || /^<\/?[A-Za-z]/.test(l));
}

/**
 * 判断这段是一个「脚本文件」而不是一串独立命令：
 * shebang、函数定义、if/for/while/case、set -e 这类整体语义的东西，
 * 拆开逐行执行会直接报错，只能整段复制或存成文件再跑。
 */
function looksLikeScript(lines: string[]): boolean {
  const trimmed = lines.map((l) => l.trimStart()).filter((l) => l.trim());
  if (!trimmed.length) return false;
  if (/^#!/.test(trimmed[0] ?? '')) return true;
  const text = trimmed.join('\n');
  if (/(^|\n)\s*(function\s+)?[A-Za-z_][\w.-]*\s*\(\s*\)\s*\{/.test(text)) return true;
  if (/(^|\n)\s*(if|then|elif|else|fi|for|while|until|case|esac|do|done)\b/.test(text)) return true;
  if (/(^|\n)\s*set\s+-[euxo]/.test(text)) return true;
  return false;
}

interface CodeRow {
  /** 源码里的起始行号 */
  no: number;
  /** 展示用的文本（命令已去掉提示符） */
  text: string;
  /** 可发送的命令；注释 / 说明行为 undefined */
  cmd?: string;
}

/** 按行拆成可发送单元：空行跳过，注释不可发送，`\` 续行合并成一条。 */
function splitCodeRows(lines: string[]): CodeRow[] {
  const rows: CodeRow[] = [];
  for (let i = 0; i < lines.length; i++) {
    const start = i;
    let text = lines[i] ?? '';
    if (!text.trim()) continue;
    while (/\\\s*$/.test(text) && i + 1 < lines.length) {
      i++;
      text = `${text.replace(/\\\s*$/, '\\')}\n${lines[i] ?? ''}`;
    }
    // heredoc 的内容不是独立命令，整段并进同一条
    const heredoc = /<<-?\s*(['"]?)([A-Za-z_]\w*)\1/.exec(text);
    if (heredoc) {
      const word = heredoc[2] ?? '';
      while (i + 1 < lines.length) {
        i++;
        const next = lines[i] ?? '';
        text += `\n${next}`;
        if (next.trim() === word) break;
      }
    }
    const cmd = stripPrompt(text).replace(/\s+$/, '');
    if (!cmd.trim() || cmd.trimStart().startsWith('#')) {
      rows.push({ no: start + 1, text });
      continue;
    }
    rows.push({ no: start + 1, text: cmd, cmd });
  }
  return rows;
}

function actionButton(label: string, title: string, done: string, run: () => void): HTMLButtonElement {
  const btn = h('button', { class: 'btn ai-code-btn', title, type: 'button' }, label);
  btn.addEventListener('click', (e) => {
    e.preventDefault();
    e.stopPropagation();
    run();
    if (!done || !btn.isConnected) return;
    btn.textContent = done;
    btn.classList.add('done');
    window.setTimeout(() => {
      if (!btn.isConnected) return;
      btn.textContent = label;
      btn.classList.remove('done');
    }, 900);
  });
  return btn;
}

function codeBlock(code: string, lang: string, opts: MarkdownOptions): HTMLElement {
  const language = (lang || '').toLowerCase();
  const lines = code.replace(/\r\n?/g, '\n').split('\n');
  if (DIFF_LANGS.has(language)) {
    const body = h('code', { class: 'ai-code-body' });
    body.innerHTML = lines.map(highlightDiff).join('\n');
    return h('div', { class: 'ai-code' }, [
      h('div', { class: 'ai-code-bar' }, [
        h('span', { class: 'ai-code-lang' }, lang || 'diff'),
        h('div', { class: 'ai-code-actions' }, [
          actionButton('复制', '复制整段代码', '✓ 已复制', () => {
            void copyText(code);
            opts.onAction?.();
          }),
        ]),
      ]),
      h('pre', { class: 'ai-code-pre' }, [body]),
    ]);
  }

  if (SHELL_LANGS.has(language) || (!language && looksLikeCommands(lines))) {
    // 整段脚本（shebang / 函数 / 控制流）不能拆成单条命令跑，只给整段操作
    if (looksLikeScript(lines)) return scriptBlock(code, lines, lang, opts);
    return commandBlock(code, lines, lang, opts);
  }

  const actions: HTMLElement[] = [
    actionButton('复制', '复制整段代码', '✓ 已复制', () => {
      void copyText(code);
      opts.onAction?.();
    }),
  ];
  if (opts.onSend) {
    actions.push(actionButton('填入终端', '只把整段内容填进当前终端，不执行（适合 yaml/配置片段）', '✓ 已填入', () => {
      opts.onSend?.(code);
      opts.onAction?.();
    }));
  }
  const body = h('code', { class: 'ai-code-body' }, code);
  return h('div', { class: 'ai-code' }, [
    h('div', { class: 'ai-code-bar' }, [
      h('span', { class: 'ai-code-lang' }, lang || '代码'),
      h('div', { class: 'ai-code-actions' }, actions),
    ]),
    h('pre', { class: 'ai-code-pre' }, [body]),
  ]);
}

/** 整段脚本：不拆行拆命令，只给「复制全部 / 填入终端」，避免误跑半截。 */
function scriptBlock(code: string, lines: string[], lang: string, opts: MarkdownOptions): HTMLElement {
  const body = h('code', { class: 'ai-code-body' });
  body.innerHTML = lines.map(highlightShell).join('\n');
  const actions: HTMLElement[] = [
    actionButton('复制全部', '复制整段脚本', '✓ 已复制', () => {
      void copyText(code);
      opts.onAction?.();
    }),
  ];
  if (opts.onSend) {
    actions.push(actionButton('填入终端', '只把整段脚本填进终端，不执行；建议先用编辑器存成文件', '✓ 已填入', () => {
      opts.onSend?.(code);
      opts.onAction?.();
    }));
  }
  const count = lines.filter((l) => l.trim()).length;
  return h('div', { class: 'ai-code' }, [
    h('div', { class: 'ai-code-bar' }, [
      h('span', { class: 'ai-code-lang' }, lang || 'shell'),
      h('span', { class: 'ai-code-count', title: '整段脚本，拆成单条执行会报错，请整段复制或存成文件' }, `${count} 行 · 脚本`),
      h('div', { class: 'ai-code-actions' }, actions),
    ]),
    h('pre', { class: 'ai-code-pre' }, [body]),
  ]);
}

/** 命令块：一条命令一行，可单条运行，也可以整块「运行全部」。 */
function commandBlock(code: string, lines: string[], lang: string, opts: MarkdownOptions): HTMLElement {
  const rows = splitCodeRows(lines);
  const count = rows.filter((r) => r.cmd).length;

  const body: HTMLElement[] = rows.map((row) => {
    const text = h('code', { class: 'ai-code-text' });
    text.innerHTML = row.text.split('\n').map(highlightShell).join('\n');
    const cell: (Node | null)[] = [h('span', { class: 'ai-code-no' }, String(row.no)), text];
    const actions: HTMLElement[] = [];
    if (row.cmd) {
      actions.push(actionButton('复制', '复制这一条命令', '✓ 已复制', () => {
        void copyText(row.cmd ?? '');
        opts.onAction?.();
      }));
      if (opts.onRun) {
        const cmd = row.cmd;
        if (opts.isRan?.(cmd)) {
          actions.push(h('span', { class: 'ai-code-ran', title: '这条命令在本轮已经由 AI 执行过，不再重复运行' }, '已执行'));
        } else {
          actions.push(actionButton('运行命令', '运行这一条命令（会先弹出权限确认）', '', () => {
            opts.onRun?.([cmd]);
          }));
        }
      } else if (opts.onSend) {
        actions.push(actionButton('发送', '只把这一条填进终端（不自动执行）', '✓ 已填入', () => {
          opts.onSend?.(row.cmd ?? '');
          opts.onAction?.();
        }));
      }
    }
    if (actions.length) cell.push(h('div', { class: 'ai-code-line-actions' }, actions));
    return h('div', { class: `ai-code-line${row.cmd ? '' : ' plain'}` }, cell);
  });
  if (!body.length) {
    body.push(h('div', { class: 'ai-code-line plain' }, [
      h('code', { class: 'ai-code-text' }, code),
    ]));
  }

  const barActions: HTMLElement[] = [
    actionButton('复制全部', '复制整段命令', '✓ 已复制', () => {
      void copyText(code);
      opts.onAction?.();
    }),
  ];
  const pendingCmds = rows
    .map((r) => r.cmd)
    .filter((c): c is string => !!c && !opts.isRan?.(c));
  if (opts.onRun && pendingCmds.length > 0) {
    barActions.push(actionButton('运行全部', `按顺序运行这 ${pendingCmds.length} 条命令（会先弹出权限确认）`, '', () => {
      opts.onRun?.(pendingCmds);
    }));
  }

  return h('div', { class: 'ai-code' }, [
    h('div', { class: 'ai-code-bar' }, [
      h('span', { class: 'ai-code-lang' }, lang || 'shell'),
      count > 1 ? h('span', { class: 'ai-code-count' }, `${count} 条命令`) : null,
      h('div', { class: 'ai-code-actions' }, barActions),
    ]),
    h('div', { class: 'ai-code-lines' }, body),
  ]);
}

/* ---------------- 表格 ---------------- */

/** 分隔行：| --- | :---: | ---: |（也允许不写两端的竖线）。 */
function isTableSep(line: string): boolean {
  const s = line.trim();
  if (!s.includes('|')) return false;
  return /^\|?\s*:?-{1,}:?\s*(\|\s*:?-{1,}:?\s*)+\|?$/.test(s);
}

/** 拆一行表格：去掉首尾竖线后按 | 分格，单元格去除首尾空白。 */
function splitTableRow(line: string): string[] {
  let s = line.trim();
  if (s.startsWith('|')) s = s.slice(1);
  if (s.endsWith('|')) s = s.slice(0, -1);
  return s.split('|').map((c) => c.trim());
}

function tableEl(header: string[], aligns: string[], rows: string[][]): HTMLElement {
  const cols = Math.max(header.length, ...rows.map((r) => r.length), 1);
  const cellAlign = (idx: number): Record<string, string> | undefined => {
    const a = aligns[idx] ?? '';
    return a ? { style: `text-align:${a}` } : undefined;
  };
  const trHead = h('tr');
  for (let c = 0; c < cols; c++) {
    const th = h('th', cellAlign(c), [inline(header[c] ?? '')]);
    trHead.append(th);
  }
  const thead = h('thead', null, [trHead]);
  const tbody = h('tbody');
  for (const row of rows) {
    const tr = h('tr');
    for (let c = 0; c < cols; c++) {
      tr.append(h('td', cellAlign(c), [inline(row[c] ?? '')]));
    }
    tbody.append(tr);
  }
  const wrap = h('div', { class: 'ai-md-table-wrap' }, [h('table', { class: 'ai-md-table' }, [thead, tbody])]);
  return wrap;
}

/**
 * 轻量 Markdown 渲染：标题、列表、引用、分隔线、表格、行内格式和 fenced code。
 * 不引第三方库，也不信任模型输出里的 HTML —— 所有文本先转义再组 DOM。
 */
export function renderMarkdown(src: string, opts: MarkdownOptions = {}): HTMLElement {
  const root = h('div', { class: 'ai-md' });
  const lines = src.replace(/\r\n?/g, '\n').split('\n');
  let paragraph: string[] = [];
  let i = 0;

  const flush = (): void => {
    if (!paragraph.length) return;
    root.append(h('p', { class: 'ai-md-p' }, [inline(paragraph.join('\n'))]));
    paragraph = [];
  };

  while (i < lines.length) {
    const line = lines[i] ?? '';
    const trimmed = line.trim();

    const fence = trimmed.match(/^```([\w+#.-]*)/);
    if (fence) {
      flush();
      const code: string[] = [];
      i++;
      while (i < lines.length && !/^\s*```/.test(lines[i] ?? '')) {
        code.push(lines[i] ?? '');
        i++;
      }
      if (i < lines.length) i++;
      root.append(codeBlock(code.join('\n').replace(/\n$/, ''), fence[1] ?? '', opts));
      continue;
    }

    const heading = trimmed.match(/^(#{1,6})\s+(.*)$/);
    if (heading) {
      flush();
      const level = Math.min(6, heading[1].length);
      root.append(h(`h${level}` as 'h1', { class: 'ai-md-h' }, [inline(heading[2] ?? '')]));
      i++;
      continue;
    }

    if (/^([-*_])(\s*\1){2,}\s*$/.test(trimmed)) {
      flush();
      root.append(h('hr', { class: 'ai-md-hr' }));
      i++;
      continue;
    }

    // GFM 表格：表头行 + 分隔行（|---|---|），后面跟若干数据行
    if (trimmed.includes('|') && i + 1 < lines.length && isTableSep(lines[i + 1] ?? '')) {
      flush();
      const header = splitTableRow(trimmed);
      const aligns = splitTableRow(lines[i + 1] ?? '').map((c) => {
        const left = c.startsWith(':');
        const right = c.endsWith(':');
        if (left && right) return 'center';
        if (right) return 'right';
        return '';
      });
      i += 2;
      const rows: string[][] = [];
      while (i < lines.length) {
        const t = (lines[i] ?? '').trim();
        if (!t || !t.includes('|')) break;
        rows.push(splitTableRow(t));
        i++;
      }
      root.append(tableEl(header, aligns, rows));
      continue;
    }

    const ul = trimmed.match(/^[-*+]\s+(.*)$/);
    if (ul) {
      flush();
      const items: HTMLElement[] = [];
      while (i < lines.length) {
        const m = (lines[i] ?? '').trim().match(/^[-*+]\s+(.*)$/);
        if (!m) break;
        items.push(h('li', null, [inline(m[1] ?? '')]));
        i++;
      }
      root.append(h('ul', { class: 'ai-md-list' }, items));
      continue;
    }

    const ol = trimmed.match(/^\d+[.)]\s+(.*)$/);
    if (ol) {
      flush();
      const items: HTMLElement[] = [];
      while (i < lines.length) {
        const m = (lines[i] ?? '').trim().match(/^\d+[.)]\s+(.*)$/);
        if (!m) break;
        items.push(h('li', null, [inline(m[1] ?? '')]));
        i++;
      }
      root.append(h('ol', { class: 'ai-md-list' }, items));
      continue;
    }

    const quote = trimmed.match(/^>\s?(.*)$/);
    if (quote) {
      flush();
      root.append(h('blockquote', { class: 'ai-md-quote' }, [inline(quote[1] ?? '')]));
      i++;
      continue;
    }

    if (!trimmed) {
      flush();
      i++;
      continue;
    }

    paragraph.push(line);
    i++;
  }
  flush();
  return root;
}
