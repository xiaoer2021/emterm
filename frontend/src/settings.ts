import type { Settings } from './api';
import { clear, h } from './dom';
import { openModal } from './modal';
import { isDarkTheme, THEMES, themeByName } from './themes';

function row(label: string, control: HTMLElement, hint?: string): HTMLElement {
  return h('div', { class: 'field' }, [
    h('label', null, label),
    control,
    hint ? h('div', { class: 'hint' }, hint) : null,
  ]);
}

function section(title: string, children: Array<HTMLElement | null>): HTMLElement {
  return h('section', { class: 'settings-section' }, [
    h('div', { class: 'settings-section-title' }, title),
    ...children.filter((x): x is HTMLElement => !!x),
  ]);
}

function clamp(v: number, min: number, max: number): number {
  return Math.max(min, Math.min(max, v));
}

const FONTS = [
  '"Cascadia Mono Local", "Cascadia Mono", Consolas, monospace',
  'Cascadia Mono, Consolas, monospace',
  'Cascadia Code, Consolas, monospace',
  'JetBrains Mono, Cascadia Mono, Consolas, monospace',
  'Consolas, monospace',
  'Fira Code, Consolas, monospace',
  'Sarasa Mono SC, Consolas, monospace',
  'Microsoft YaHei Mono, Consolas, monospace',
];

export function settingsDialog(
  current: Settings,
  onThemeChange: (name: string) => void,
): Promise<Settings | null> {
  return new Promise((resolve) => {
    let settled = false;
    let themeName = themeByName(current.theme).name;
    let mode: 'dark' | 'light' = isDarkTheme(themeByName(themeName)) ? 'dark' : 'light';

    const finish = (v: Settings | null): void => {
      if (settled) return;
      settled = true;
      handle.close();
      resolve(v);
    };

    /* ---------- 主题下拉 ---------- */
    const ddLabel = h('span', { class: 'dd-label' }, themeName);
    const ddMenu = h('div', { class: 'dd-menu hidden' });

    const paintMenu = (): void => {
      clear(ddMenu);
      const list = THEMES.filter((t) => (isDarkTheme(t) ? 'dark' : 'light') === mode);
      for (const t of list) {
        ddMenu.append(
          h('button', {
            class: `dd-item${t.name === themeName ? ' active' : ''}`,
            onclick: (e: Event) => {
              e.stopPropagation();
              themeName = t.name;
              ddLabel.textContent = t.name;
              onThemeChange(t.name);
              ddMenu.classList.add('hidden');
            },
          }, [
            h('span', { class: 'dd-item-name' }, t.name),
            h('span', { class: 'theme-swatches' }, [
              h('i', { style: `background:${t.theme.background ?? '#000'}` }),
              h('i', { style: `background:${t.theme.foreground ?? '#fff'}` }),
              h('i', { style: `background:${t.theme.cursor ?? t.theme.blue ?? '#5b9dff'}` }),
              h('i', { style: `background:${t.theme.red ?? '#f07178'}` }),
              h('i', { style: `background:${t.theme.green ?? '#7fd88f'}` }),
            ]),
          ]),
        );
      }
      if (ddMenu.childElementCount === 0) {
        ddMenu.append(h('div', { class: 'tempty' }, '这个分组下没有主题'));
      }
    };

    const ddBtn = h('button', {
      class: 'dd-btn',
      onclick: (e: Event) => {
        e.stopPropagation();
        const willOpen = ddMenu.classList.contains('hidden');
        ddMenu.classList.toggle('hidden', !willOpen);
        if (willOpen) paintMenu();
      },
    }, [ddLabel, h('span', { class: 'dd-caret' }, '▾')]);
    const dd = h('div', { class: 'dd' }, [ddBtn, ddMenu]);

    const seg = h('div', { class: 'seg' }, [
      h('button', {
        class: `seg-btn${mode === 'dark' ? ' active' : ''}`,
        'data-mode': 'dark',
        onclick: () => pickMode('dark'),
      }, '深色'),
      h('button', {
        class: `seg-btn${mode === 'light' ? ' active' : ''}`,
        'data-mode': 'light',
        onclick: () => pickMode('light'),
      }, '浅色'),
    ]);

    const paintSeg = (): void => {
      seg.querySelectorAll('.seg-btn').forEach((b) => {
        b.classList.toggle('active', (b as HTMLElement).dataset.mode === mode);
      });
      if (!ddMenu.classList.contains('hidden')) paintMenu();
    };

    // 切深浅时，如果当前主题不属于这一组，就自动换成该组的默认主题
    const pickMode = (next: 'dark' | 'light'): void => {
      mode = next;
      const cur = THEMES.find((t) => t.name === themeName);
      const curIsSame = cur && (isDarkTheme(cur) ? 'dark' : 'light') === next;
      if (!curIsSame) {
        const preferred = next === 'dark' ? 'One Half Dark' : 'One Half Light';
        const fallback = THEMES.find((t) => (isDarkTheme(t) ? 'dark' : 'light') === next);
        const def = THEMES.find((t) => t.name === preferred) ?? fallback;
        if (def) {
          themeName = def.name;
          ddLabel.textContent = def.name;
          onThemeChange(def.name);
        }
      }
      paintSeg();
    };

    /* ---------- 字体下拉 ---------- */
    const fontSel = h('select', { class: 'input' }) as HTMLSelectElement;
    const fonts = FONTS.includes(current.fontFamily) ? FONTS : [current.fontFamily, ...FONTS];
    for (const f of fonts) fontSel.append(h('option', { value: f }, f));
    fontSel.value = current.fontFamily;

    const size = h('input', { class: 'input', type: 'number', min: '9', max: '28', step: '1' }) as HTMLInputElement;
    size.value = String(current.fontSize);

    const weight = h('select', { class: 'input' }) as HTMLSelectElement;
    weight.append(
      h('option', { value: '400' }, '常规'),
      h('option', { value: '500' }, '中等（更清晰）'),
      h('option', { value: '600' }, '半粗'),
    );
    weight.value = String(current.fontWeight || 500);

    const lineHeight = h('input', { class: 'input', type: 'number', min: '1', max: '2', step: '0.05' }) as HTMLInputElement;
    lineHeight.value = String(current.lineHeight);

    const padding = h('input', { class: 'input', type: 'number', min: '0', max: '30', step: '1' }) as HTMLInputElement;
    padding.value = String(current.padding);

    const scrollback = h('input', { class: 'input', type: 'number', min: '0', max: '200000', step: '1000' }) as HTMLInputElement;
    scrollback.value = String(current.scrollback);

    const cursor = h('select', { class: 'input' }) as HTMLSelectElement;
    cursor.append(
      h('option', { value: 'bar' }, '竖线'),
      h('option', { value: 'block' }, '方块'),
      h('option', { value: 'underline' }, '下划线'),
    );
    cursor.value = current.cursorStyle;

    const blink = h('input', { type: 'checkbox' }) as HTMLInputElement;
    blink.checked = current.cursorBlink;

    const copySel = h('input', { type: 'checkbox' }) as HTMLInputElement;
    copySel.checked = current.copyOnSelect;

    const rightPaste = h('input', { type: 'checkbox' }) as HTMLInputElement;
    rightPaste.checked = current.rightClickPaste;

    const confirmClose = h('input', { type: 'checkbox' }) as HTMLInputElement;
    confirmClose.checked = current.confirmClose;

    const highlight = h('input', { type: 'checkbox' }) as HTMLInputElement;
    highlight.checked = !current.disableHighlight;

    const english = h('input', { type: 'checkbox' }) as HTMLInputElement;
    english.checked = !current.disableEnglishInput;

    const lineNumbers = h('input', { type: 'checkbox' }) as HTMLInputElement;
    lineNumbers.checked = !current.disableLineNumbers;

    const restoreTabs = h('input', { type: 'checkbox' }) as HTMLInputElement;
    restoreTabs.checked = !current.disableRestoreTabs;

    const updateChk = h('input', { type: 'checkbox' }) as HTMLInputElement;
    updateChk.checked = !current.disableUpdateCheck;

    const autoColor = h('input', { type: 'checkbox' }) as HTMLInputElement;
    autoColor.checked = !current.disableAutoColor;

    const timeout = h('input', { class: 'input', type: 'number', min: '3', max: '120', step: '1' }) as HTMLInputElement;
    timeout.value = String(current.connectTimeout);

    const keepAlive = h('input', { class: 'input', type: 'number', min: '0', max: '600', step: '5' }) as HTMLInputElement;
    keepAlive.value = String(current.keepAlive);

    const body = h('div', { class: 'settings-form settings-wide' }, [
      section('外观', [
        row('终端主题', h('div', { class: 'theme-row' }, [dd, seg]), '左边选主题，右边切换深色 / 浅色'),
        row('字体', fontSel, '等宽字体，找不到会自动回退到下一个'),
        h('div', { class: 'field-grid' }, [
          row('字号（px）', size, 'Ctrl+滚轮也能调'),
          row('字重', weight, '发虚就选中等'),
          row('行高', lineHeight, '默认 1.2'),
        ]),
        h('div', { class: 'field-grid' }, [
          row('左右留白（px）', padding),
          row('回滚行数', scrollback, '0 表示不留历史'),
        ]),
      ]),

      section('终端', [
        h('div', { class: 'field-grid' }, [row('光标样式', cursor)]),
        h('div', { class: 'chk-grid' }, [
          h('label', { class: 'chk block' }, [blink, h('span', null, '光标闪烁')]),
          h('label', { class: 'chk block' }, [lineNumbers, h('span', null, '显示行号')]),
          h('label', { class: 'chk block' }, [restoreTabs, h('span', null, '启动时恢复上次的标签')]),
          h('label', { class: 'chk block' }, [copySel, h('span', null, '选中即复制')]),
          h('label', { class: 'chk block' }, [rightPaste, h('span', null, '右键粘贴')]),
          h('label', { class: 'chk block' }, [confirmClose, h('span', null, '关闭标签前确认')]),
        ]),
      ]),

      section('高亮与输入', [
        h('div', { class: 'chk-grid' }, [
          h('label', { class: 'chk block' }, [
            highlight,
            h('span', null, '输出高亮（规则在底部「高亮规则」里改）'),
          ]),
          h('label', { class: 'chk block' }, [
            english,
            h('span', null, '进入终端自动切英文输入法（会影响系统输入法）'),
          ]),
        ]),
      ]),

      section('更新', [
        h('div', { class: 'chk-grid' }, [
          h('label', { class: 'chk block' }, [updateChk, h('span', null, '启动时自动检查新版本')]),
          h('div', { class: 'field' }, [
            h('button', {
              class: 'btn',
              onclick: () => void import('./update').then((m) => m.checkUpdateManually()),
            }, '立即检查更新'),
          ]),
        ]),
      ]),

      section('连接', [
        h('div', { class: 'field-grid' }, [
          row('连接超时（秒）', timeout, '超过就报超时'),
          row('保活间隔（秒）', keepAlive, '0 表示关闭心跳'),
        ]),
        h('label', { class: 'chk block' }, [
          autoColor,
          h('span', null, '新建会话自动分配标记颜色（挑用得最少的一个）'),
        ]),
      ]),
    ]);

    // 点空白处收起主题下拉
    body.addEventListener('click', () => ddMenu.classList.add('hidden'));

    const cancel = h('button', { class: 'btn', onclick: () => finish(null) }, '取消');
    const save = h('button', {
      class: 'btn primary',
      onclick: () => {
        finish({
          ...current,
          fontFamily: fontSel.value || current.fontFamily,
          fontSize: clamp(Number(size.value) || current.fontSize, 9, 28),
          fontWeight: Number(weight.value) || 500,
          lineHeight: clamp(Number(lineHeight.value) || current.lineHeight, 1, 2),
          theme: themeName,
          scrollback: clamp(Number(scrollback.value) || 0, 0, 200000),
          copyOnSelect: copySel.checked,
          rightClickPaste: rightPaste.checked,
          cursorStyle: cursor.value as Settings['cursorStyle'],
          cursorBlink: blink.checked,
          padding: clamp(Number(padding.value) || 0, 0, 30),
          confirmClose: confirmClose.checked,
          connectTimeout: clamp(Number(timeout.value) || 15, 3, 120),
          keepAlive: clamp(Number(keepAlive.value) || 0, 0, 600),
          disableHighlight: !highlight.checked,
          disableEnglishInput: !english.checked,
          disableLineNumbers: !lineNumbers.checked,
          disableRestoreTabs: !restoreTabs.checked,
          disableUpdateCheck: !updateChk.checked,
          disableAutoColor: !autoColor.checked,
        });
      },
    }, '保存');

    const handle = openModal({
      title: '设置',
      body,
      footer: [cancel, save],
      width: 720,
      onClose: () => finish(null),
    });
  });
}
