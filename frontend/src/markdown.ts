import { h } from './dom';

export interface MarkdownOptions {
  /** 代码块上的「发送到终端」按钮；不传就不显示 */
  onSend?: (code: string) => void;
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

function codeBlock(code: string, lang: string, opts: MarkdownOptions): HTMLElement {
  const bar = h('div', { class: 'ai-code-bar' }, [
    h('span', { class: 'ai-code-lang' }, lang || '代码'),
  ]);
  bar.append(h('button', {
    class: 'btn icon',
    title: '复制代码',
    onclick: () => void copyText(code),
  }, '复制'));
  if (opts.onSend) {
    bar.append(h('button', {
      class: 'btn icon',
      title: '把这段命令填进当前终端（不自动执行）',
      onclick: () => opts.onSend?.(code),
    }, '发送到终端'));
  }
  return h('div', { class: 'ai-code' }, [
    bar,
    h('pre', { class: 'ai-code-pre' }, [h('code', { class: 'ai-code-body' }, code)]),
  ]);
}

/**
 * 轻量 Markdown 渲染：标题、列表、引用、分隔线、行内格式和 fenced code。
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
