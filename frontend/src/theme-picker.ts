import { clear, h } from './dom';
import { openModal } from './modal';
import { isDarkTheme, THEMES, themeByName, type TerminalTheme } from './themes';

const SAMPLE = [
  ['drwxr-xr-x', '1', 'root', 'boot'],
  ['drwxr-xr-x', '1', 'root', 'data'],
  ['drwxr-xr-x', '1', 'root', 'dev'],
  ['drwxr-xr-x', '1', 'root', 'etc'],
];

function preview(t: TerminalTheme): HTMLElement {
  const c = t.theme;
  const line = (children: (Node | string)[]): HTMLElement =>
    h('div', { class: 'tp-line' }, children);

  const prompt = line([
    h('span', { style: `color:${c.green ?? c.foreground}` }, 'next@terminal'),
    h('span', { style: `color:${c.foreground}` }, ' $ '),
    h('span', { style: `color:${c.blue ?? c.foreground}` }, 'ls'),
  ]);

  const rows = SAMPLE.map(([perm, n, owner, name]) =>
    line([
      h('span', { style: `color:${c.foreground}` }, `${perm}  `),
      h('span', { style: `color:${c.white ?? c.foreground}` }, `${n}  `),
      h('span', { style: `color:${c.foreground}` }, `${owner}  `),
      h('span', { style: `color:${c.blue ?? c.foreground}` }, name),
    ]),
  );

  return h(
    'div',
    {
      class: 'tp-preview',
      style: `background:${c.background};color:${c.foreground};border:1px solid rgba(127,127,127,.25)`,
    },
    [prompt, ...rows],
  );
}

export function openThemePicker(current: string, onPick: (name: string) => void): void {
  const grid = h('div', { class: 'tp-grid' });
  const currentName = themeByName(current).name;
  let selected = currentName;

  const paint = (): void => {
    clear(grid);
    for (const t of THEMES) {
      const dark = isDarkTheme(t);
      const card = h(
        'button',
        {
          class: `tp-card${t.name === selected ? ' active' : ''}`,
          title: t.name,
          onclick: () => {
            selected = t.name;
            onPick(t.name);
            paint();
          },
        },
        [
          h('div', { class: 'tp-head' }, [
            h('span', { class: 'tp-name' }, t.name),
            h('span', { class: `tp-badge${dark ? '' : ' light'}` }, dark ? '深色' : '浅色'),
          ]),
          preview(t),
        ],
      );
      grid.append(card);
    }
  };
  paint();

  const body = h('div', { class: 'tp-body' }, [
    h('div', { class: 'tp-hint' }, `共 ${THEMES.length} 套配色，点一下就应用到所有已打开的终端。`),
    grid,
  ]);

  openModal({
    title: '终端主题',
    body,
    width: 1060,
    bodyClass: 'tp-modal-body',
  });
}
