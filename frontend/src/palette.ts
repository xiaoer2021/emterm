import type { SessionView } from './api';
import { clear, h } from './dom';

/** Ctrl+Space 会话面板：输入过滤，方向键选择，回车连接。 */
export function openSessionPalette(
  sessions: SessionView[],
  onPick: (s: SessionView) => void,
  hint = '输入会话名 / 用户 / IP 搜索，回车连接，Esc 关闭',
): void {
  let filtered = sessions.slice();
  let index = 0;

  const input = h('input', {
    class: 'palette-input',
    placeholder: hint,
    spellcheck: 'false',
  }) as HTMLInputElement;

  const list = h('div', { class: 'palette-list' });
  const overlay = h('div', { class: 'palette-overlay' });
  const box = h('div', { class: 'palette' }, [input, list]);
  overlay.append(box);

  function close(): void {
    overlay.remove();
    document.removeEventListener('keydown', onKey, true);
  }

  function paint(): void {
    clear(list);
    if (filtered.length === 0) {
      list.append(h('div', { class: 'palette-empty' }, '没有匹配的会话'));
      return;
    }
    filtered.forEach((s, i) => {
      const row = h(
        'div',
        {
          class: `palette-row${i === index ? ' active' : ''}`,
          onmousemove: () => {
            if (index !== i) {
              index = i;
              paint();
            }
          },
          onclick: () => pick(s),
        },
        [
          h('span', { class: 'dot', style: `background:${s.color || '#5b9dff'}` }),
          h('span', { class: 'palette-name' }, s.name),
          h('span', { class: 'palette-host' }, `${s.user}@${s.host}:${s.port}`),
          h('span', { class: 'palette-group' }, s.group || ''),
        ],
      );
      list.append(row);
      if (i === index) {
        window.setTimeout(() => row.scrollIntoView({ block: 'nearest' }), 0);
      }
    });
  }

  function refilter(): void {
    const q = input.value.trim().toLowerCase();
    filtered = q
      ? sessions.filter((s) =>
          `${s.name} ${s.user} ${s.host} ${s.group}`.toLowerCase().includes(q),
        )
      : sessions.slice();
    index = 0;
    paint();
  }

  function pick(s: SessionView): void {
    close();
    onPick(s);
  }

  function onKey(e: KeyboardEvent): void {
    if (e.key === 'Escape') {
      e.preventDefault();
      e.stopPropagation();
      close();
      return;
    }
    if (e.key === 'ArrowDown') {
      e.preventDefault();
      index = Math.min(filtered.length - 1, index + 1);
      paint();
      return;
    }
    if (e.key === 'ArrowUp') {
      e.preventDefault();
      index = Math.max(0, index - 1);
      paint();
      return;
    }
    if (e.key === 'Enter') {
      e.preventDefault();
      const s = filtered[index];
      if (s) pick(s);
    }
  }

  input.addEventListener('input', refilter);
  document.addEventListener('keydown', onKey, true);
  overlay.addEventListener('mousedown', (e) => {
    if (e.target === overlay) close();
  });

  document.body.append(overlay);
  paint();
  window.setTimeout(() => input.focus(), 10);
}
