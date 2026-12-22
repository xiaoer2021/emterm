import type { ForwardRule, SessionInput, SessionView } from './api';
import { api } from './api';
import { h, clear } from './dom';
import { confirmDialog, contextMenu, openModal, promptText, toast } from './modal';
import { FORWARD_PRESETS } from './forwards';

export interface SidebarHandlers {
  onConnect: (s: SessionView) => void;
  onEdit: (s: SessionView) => void;
  onDelete: (s: SessionView) => void;
  onDuplicate: (s: SessionView) => void;
  /** 另存为一个副本会话，并打开编辑框改名字等 */
  onSaveAs: (s: SessionView) => void;
  onNew: () => void;
  /** 从 iShellPro / Xshell 等其它客户端导入会话 */
  onImport: () => void;
  /** 把会话移到某个分组（空字符串 = 移出分组） */
  onMove: (s: SessionView, group: string) => void;
}

export class Sidebar {
  private listEl: HTMLElement;
  private handlers: SidebarHandlers;
  private sessions: SessionView[] = [];
  private query = '';
  private active = new Set<string>();
  private selected = '';
  private visible: SessionView[] = [];

  constructor(root: HTMLElement, handlers: SidebarHandlers) {
    this.handlers = handlers;

    this.listEl = h('div', { class: 'session-list', tabindex: '0' });
    this.listEl.addEventListener('keydown', (e) => this.onKey(e));

    const newBtn = h('button', {
      class: 'btn primary new-session-btn',
      title: '新建会话 (Ctrl+Shift+T)',
      onclick: () => handlers.onNew(),
    }, [h('span', { class: 'plus' }, '＋'), h('span', null, '新建会话')]);

    const importBtn = h('button', {
      class: 'btn import-session-btn',
      title: '从 iShellPro / Xshell / MobaXterm 等客户端无痕导入会话',
      onclick: () => handlers.onImport(),
    }, [h('span', { class: 'plus' }, '⇩'), h('span', null, '导入会话')]);

    root.append(
      h('div', { class: 'sidebar-head' }, [
        h('span', { class: 'sidebar-title' }, '会话'),
        h('div', { class: 'sidebar-actions' }, [importBtn, newBtn]),
      ]),
      this.listEl,
    );
  }

  setQuery(q: string): void {
    this.query = q.trim().toLowerCase();
    this.render();
  }

  setActive(ids: Set<string>): void {
    this.active = ids;
    this.render();
  }

  setSessions(list: SessionView[]): void {
    this.sessions = list;
    this.render();
  }

  private onKey(e: KeyboardEvent): void {
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault();
      this.move(e.key === 'ArrowDown' ? 1 : -1);
      return;
    }
    if (e.key === 'Enter') {
      e.preventDefault();
      const s = this.visible.find((x) => x.id === this.selected);
      if (s) this.handlers.onConnect(s);
    }
  }

  private move(delta: number): void {
    if (this.visible.length === 0) return;
    const idx = this.visible.findIndex((s) => s.id === this.selected);
    const next = idx < 0 ? 0 : Math.max(0, Math.min(this.visible.length - 1, idx + delta));
    this.selected = this.visible[next].id;
    this.render();
    const el = this.listEl.querySelector('.session-item.selected');
    if (el) (el as HTMLElement).scrollIntoView({ block: 'nearest' });
  }

  render(): void {
    clear(this.listEl);
    this.visible = [];

    const filtered = this.query
      ? this.sessions.filter((s) =>
          `${s.name} ${s.host} ${s.user} ${s.group}`.toLowerCase().includes(this.query),
        )
      : this.sessions;

    if (filtered.length === 0) {
      this.listEl.append(
        h('div', { class: 'sidebar-empty' }, this.query ? '没有匹配的会话' : '还没有会话，点右上角 ＋ 新建'),
      );
      return;
    }

    const groups = new Map<string, SessionView[]>();
    for (const s of filtered) {
      const g = s.group || '未分组';
      if (!groups.has(g)) groups.set(g, []);
      groups.get(g)!.push(s);
    }
    const names = [...groups.keys()].sort((a, b) => {
      if (a === '未分组') return 1;
      if (b === '未分组') return -1;
      return a.localeCompare(b, 'zh-CN');
    });

    for (const g of names) {
      this.listEl.append(h('div', { class: 'session-group' }, g));
      for (const s of groups.get(g)!) {
        this.visible.push(s);
        this.listEl.append(this.item(s));
      }
    }
  }

  /** 右键「自定义分组…」：输入一个名字（不存在就新建）再移动过去 */
  private async askCustomGroup(s: SessionView): Promise<void> {
    const name = await promptText(
      '移动到分组',
      '输入分组名称（不存在的分组会自动创建）',
      s.group || '',
      '例如：生产环境/Esxi平台',
    );
    if (name === null) return;
    this.handlers.onMove(s, name.trim());
  }

  private item(s: SessionView): HTMLElement {    const connected = this.active.has(s.id);
    const el = h('div', {
      class: `session-item${this.selected === s.id ? ' selected' : ''}${connected ? ' connected' : ''}`,
      style: `--session-color:${s.color || '#5b9dff'}`,
      title: `${s.user}@${s.host}:${s.port}`,
      onclick: () => {
        this.selected = s.id;
        this.render();
        this.listEl.focus();
      },
      ondblclick: () => this.handlers.onConnect(s),
      oncontextmenu: (e: Event) => {
        const me = e as MouseEvent;
        me.preventDefault();
        this.selected = s.id;
        this.render();
        const groups = [...new Set(this.sessions.map((x) => (x.group || '').trim()).filter(Boolean))]
          .sort((a, b) => a.localeCompare(b, 'zh-CN'));
        const moveItems: Array<{ label: string; onClick: () => void } | 'sep'> = groups.map((g) => ({
          label: g === s.group ? `${g}  ✓` : g,
          onClick: () => this.handlers.onMove(s, g),
        }));
        if (s.group) moveItems.push('sep', { label: '移出分组', onClick: () => this.handlers.onMove(s, '') });
        contextMenu(me.clientX, me.clientY, [
          { label: '连接', onClick: () => this.handlers.onConnect(s) },
          { label: '编辑…', onClick: () => this.handlers.onEdit(s) },
          { label: '复制会话（新开标签）', onClick: () => this.handlers.onDuplicate(s) },
          { label: '另存为…', onClick: () => this.handlers.onSaveAs(s) },
          'sep',
          {
            label: '移动到分组',
            submenu: [
              ...(moveItems.length === 0
                ? [{ label: '还没有其它分组', disabled: true, onClick: () => undefined } as const]
                : moveItems),
              'sep',
              { label: '自定义分组…', onClick: () => void this.askCustomGroup(s) },
            ],
          },
          'sep',
          { label: '删除', danger: true, onClick: () => this.handlers.onDelete(s) },
        ]);
      },
    }, [
      h('span', { class: 'dot', style: `background:${s.color || '#5b9dff'}` }),
      h('div', { class: 'session-main' }, [
        h('div', { class: 'session-name' }, [s.name]),
        h('div', { class: 'session-sub' }, `${s.user}@${s.host}:${s.port}`),
      ]),
      connected
        ? h('span', { class: 'session-live' }, '已连接')
        : h('button', {
            class: 'session-go',
            title: '连接',
            onclick: (e: Event) => {
              e.stopPropagation();
              this.handlers.onConnect(s);
            },
          }, '▶'),
    ]);
    return el;
  }
}

/* ---------------- session editor ---------------- */

// 标记颜色只用于区分会话，故意不用绿/黄/红：那三个颜色容易被当成「正常/警告/报错」
export const COLORS = ['#5b9dff', '#c792ea', '#5fd7d7', '#f78fb3', '#8b93a7', '#94a3ff'];

// 旧版本存下来的绿/黄/红映射到新配色：绿→青、黄→紫、红→粉
const LEGACY_COLORS: Record<string, string> = {
  '#7fd88f': '#5fd7d7',
  '#e6c07b': '#c792ea',
  '#f07178': '#f78fb3',
};

/** 把旧版本存下的语义色（绿/黄/红）换成语义中性的颜色 */
export function normalizeColor(color?: string): string {
  if (!color) return '';
  const hit = LEGACY_COLORS[color.trim().toLowerCase()];
  return hit ?? color;
}

/** 挑一个当前用得最少的颜色（用于新建会话时的自动配色）；exclude 是不想再选中的颜色 */
export function leastUsedColor(used: string[], exclude = ''): string {
  let best = COLORS[0];
  let bestN = Number.POSITIVE_INFINITY;
  for (const c of COLORS) {
    if (c === exclude) continue;
    const n = used.filter((u) => (u || '').toLowerCase() === c).length;
    if (n < bestN) {
      bestN = n;
      best = c;
    }
  }
  return best;
}

function field(label: string, control: HTMLElement, hint?: string): HTMLElement {
  return h('div', { class: 'field' }, [
    h('label', null, label),
    control,
    hint ? h('div', { class: 'hint' }, hint) : null,
  ]);
}

/** 分组输入框：聚焦时列出已有分组，也可以直接输入新分组名 */
function groupCombo(initial: string, groups: string[]): { el: HTMLElement; value: () => string } {
  const inp = input(initial, '选一个已有分组，或直接输入新分组名');
  const menu = h('div', { class: 'combo-menu hidden' });
  const wrap = h('div', { class: 'combo' }, [inp, menu]);

  const hide = (): void => menu.classList.add('hidden');
  const pick = (v: string): void => {
    inp.value = v;
    hide();
  };

  const open = (): void => {
    clear(menu);
    const raw = inp.value.trim();
    const q = raw.toLowerCase();
    const list = groups.filter((g) => !q || g.toLowerCase().includes(q));
    for (const g of list) {
      menu.append(
        h('div', {
          class: `combo-item${g === raw ? ' current' : ''}`,
          onmousedown: (e: Event) => {
            e.preventDefault();
            pick(g);
          },
        }, g),
      );
    }
    if (raw && !groups.includes(raw)) {
      menu.append(
        h('div', {
          class: 'combo-item new',
          onmousedown: (e: Event) => {
            e.preventDefault();
            pick(raw);
          },
        }, `新建分组「${raw}」`),
      );
    }
    if (!list.length && !raw) {
      menu.append(h('div', { class: 'combo-empty' }, '还没有分组，直接输入名字即可'));
    }
    menu.classList.remove('hidden');
  };

  inp.addEventListener('focus', open);
  inp.addEventListener('input', open);
  inp.addEventListener('blur', () => window.setTimeout(hide, 140));
  return { el: wrap, value: () => inp.value.trim() };
}

function input(value: string, placeholder = '', type = 'text'): HTMLInputElement {
  const el = h('input', { class: 'input', type, placeholder, autocomplete: 'off' }) as HTMLInputElement;
  el.value = value;
  return el;
}

export function sessionDialog(
  existing: SessionView | null,
  allSessions: SessionView[],
  opts?: { autoColor?: boolean },
): Promise<SessionInput | null> {
  return new Promise((resolve) => {
    let settled = false;
    let closing = false;

    const finish = (v: SessionInput | null): void => {
      if (settled) return;
      settled = true;
      handle.close();
      resolve(v);
    };

    const nameEl = input(existing?.name ?? '', '例如：生产环境 Web');
    const knownGroups = [...new Set(allSessions.map((s) => (s.group || '').trim()).filter(Boolean))].sort((a, b) =>
      a.localeCompare(b, 'zh-CN'),
    );
    const group = groupCombo(existing?.group ?? '', knownGroups);

    const hostEl = input(existing?.host ?? '', '10.0.0.1 或 example.com');
    const portEl = input(String(existing?.port ?? 22), '22');
    const userEl = input(existing?.user ?? 'root', 'root');
    const authEl = h('select', { class: 'input' }) as HTMLSelectElement;
    authEl.append(h('option', { value: 'password' }, '密码'), h('option', { value: 'key' }, '私钥'));
    authEl.value = existing?.auth ?? 'password';

    const passEl = input('', existing?.hasPassword ? '已保存，留空则不修改' : '登录密码', 'password');
    const keyEl = input(existing?.keyPath ?? '', 'C:\\Users\\you\\.ssh\\id_ed25519');
    const keyPassEl = input('', existing?.hasKeyPass ? '已保存，留空则不修改' : '私钥口令（没有则留空）', 'password');

    let hasPassword = existing?.hasPassword ?? false;
    let hasKeyPass = existing?.hasKeyPass ?? false;

    const browseBtn = h('button', {
      class: 'btn',
      onclick: async () => {
        const p = await window.go.main.App.PickFile('选择私钥文件') as string;
        if (p) keyEl.value = p;
      },
    }, '浏览…');

    const showPassChk = h('input', { type: 'checkbox' }) as HTMLInputElement;
    showPassChk.disabled = !hasPassword;
    const clearPassBtn = h('button', {
      class: 'btn link',
      onclick: async () => {
        if (!existing) return;
        if (!(await confirmDialog('清除密码', '确定删除该会话已保存的密码？', { danger: true }))) return;
        await api.clearSecret(existing.id, 'password');
        hasPassword = false;
        showPassChk.checked = false;
        showPassChk.disabled = true;
        passEl.value = '';
        passEl.type = 'password';
        passEl.placeholder = '未保存';
        toast('已清除保存的密码', 'ok');
      },
    }, '清除');

    showPassChk.addEventListener('change', async () => {
      if (!existing) return;
      if (showPassChk.checked) {
        try {
          const pw = await api.getSecret(existing.id, 'password');
          passEl.value = pw;
          passEl.type = 'text';
        } catch (e) {
          showPassChk.checked = false;
          toast(String(e), 'error');
        }
      } else {
        passEl.value = '';
        passEl.type = 'password';
        passEl.placeholder = '已保存，留空则不修改';
      }
    });

    const showKeyPassChk = h('input', { type: 'checkbox' }) as HTMLInputElement;
    showKeyPassChk.disabled = !hasKeyPass;
    showKeyPassChk.addEventListener('change', async () => {
      if (!existing) return;
      if (showKeyPassChk.checked) {
        try {
          const pw = await api.getSecret(existing.id, 'keyPass');
          keyPassEl.value = pw;
          keyPassEl.type = 'text';
        } catch (e) {
          showKeyPassChk.checked = false;
          toast(String(e), 'error');
        }
      } else {
        keyPassEl.value = '';
        keyPassEl.type = 'password';
        keyPassEl.placeholder = '已保存，留空则不修改';
      }
    });

    const passRow = h('div', { class: 'row-inline' }, [
      passEl,
      hasPassword
        ? h('label', { class: 'chk' }, [showPassChk, h('span', null, '显示')])
        : null,
      hasPassword ? clearPassBtn : null,
    ]);
    const keyPassRow = h('div', { class: 'row-inline' }, [
      keyPassEl,
      hasKeyPass ? h('label', { class: 'chk' }, [showKeyPassChk, h('span', null, '显示')]) : null,
    ]);

    let colorValue = existing?.color
      ? normalizeColor(existing.color)
      : (opts?.autoColor ? '' : COLORS[0]);
    if (colorValue && !COLORS.includes(colorValue)) COLORS.push(colorValue);
    const swatches = h('div', { class: 'swatches' });
    const paintSwatches = (): void => {
      clear(swatches);
      if (opts?.autoColor) {
        swatches.append(
          h('button', {
            class: `swatch auto${colorValue === '' ? ' active' : ''}`,
            title: '自动：挑一个用得最少的颜色',
            onclick: () => {
              colorValue = '';
              paintSwatches();
            },
          }, '自动'),
        );
      }
      for (const c of COLORS) {
        swatches.append(
          h('button', {
            class: `swatch${c === colorValue ? ' active' : ''}`,
            style: `background:${c}`,
            title: c,
            onclick: () => {
              colorValue = c;
              paintSwatches();
            },
          }),
        );
      }
    };
    paintSwatches();

    const rules: ForwardRule[] = (existing?.forwards ?? []).map((r) => ({ ...r }));
    const rulesBody = h('div', { class: 'rules' });
    const renderRules = (): void => {
      clear(rulesBody);
      if (rules.length === 0) {
        rulesBody.append(h('div', { class: 'hint' }, '暂无规则。连接时会自动启动打了勾的规则。'));
        return;
      }
      rules.forEach((r, idx) => {
        const type = h('select', { class: 'input mini' }) as HTMLSelectElement;
        type.append(
          h('option', { value: 'local' }, '本地转发'),
          h('option', { value: 'remote' }, '远程转发'),
          h('option', { value: 'socks' }, 'SOCKS5'),
        );
        type.value = r.type;
        type.onchange = () => {
          r.type = type.value as ForwardRule['type'];
          renderRules();
        };

        const lh = input(r.listenHost || '127.0.0.1', '本机监听地址');
        lh.className = 'input mini w-host';
        lh.title = '在你电脑上监听哪个地址，一般 127.0.0.1';
        lh.oninput = () => (r.listenHost = lh.value);
        const lp = input(String(r.listenPort || ''), '本机端口');
        lp.className = 'input mini w-port';
        lp.title = '在你电脑上开的端口，比如 13306';
        lp.oninput = () => (r.listenPort = Number(lp.value) || 0);

        const dh = input(r.destHost || '', '目标地址（服务器侧解析）');
        dh.className = 'input mini w-host';
        dh.title = '由服务器去连的地址：127.0.0.1 指服务器自己，也可以是内网其它机器';
        dh.oninput = () => (r.destHost = dh.value);
        const dp = input(String(r.destPort || ''), '目标端口');
        dp.className = 'input mini w-port';
        dp.title = '服务器那边要连的端口，比如 MySQL 3306';
        dp.oninput = () => (r.destPort = Number(dp.value) || 0);

        const enabled = h('input', { type: 'checkbox' }) as HTMLInputElement;
        enabled.checked = r.enabled;
        enabled.onchange = () => (r.enabled = enabled.checked);

        rulesBody.append(
          h('div', { class: 'fwd-row' }, [
            type,
            h('div', { class: 'rule-addr' }, [lh, lp]),
            r.type === 'socks' ? h('span', { class: 'rule-arrow muted' }, '（本机开 SOCKS5）') : h('span', { class: 'rule-arrow' }, '→'),
            r.type === 'socks' ? null : h('div', { class: 'rule-addr' }, [dh, dp]),
            h('label', { class: 'chk' }, [enabled, h('span', null, '启用')]),
            h('button', {
              class: 'btn icon danger',
              title: '删除规则',
              onclick: () => {
                rules.splice(idx, 1);
                renderRules();
              },
            }, '✕'),
          ]),
        );
      });
    };
    renderRules();

    const addRule = h('button', {
      class: 'btn',
      onclick: () => {
        rules.push({ type: 'local', listenHost: '127.0.0.1', listenPort: 0, destHost: '', destPort: 0, enabled: true });
        renderRules();
      },
    }, '＋ 添加转发规则');

    // 常用服务预设：和运行面板同一个列表，点一下就加好一条
    const presetBar = h('div', { class: 'fwd-presets' });
    for (const p of FORWARD_PRESETS) {
      presetBar.append(
        h('button', {
          class: 'chip',
          title: `本机 ${p.port + 10000} → 服务器 127.0.0.1:${p.port}`,
          onclick: () => {
            rules.push({
              type: 'local',
              listenHost: '127.0.0.1',
              listenPort: p.port + 10000,
              destHost: '127.0.0.1',
              destPort: p.port,
              enabled: true,
            });
            renderRules();
          },
        }, p.name),
      );
    }

    const authBlock = h('div', { class: 'auth-block' });
    const renderAuth = (): void => {
      clear(authBlock);
      if (authEl.value === 'key') {
        authBlock.append(
          field('私钥文件', h('div', { class: 'row-inline' }, [keyEl, browseBtn])),
          field('私钥口令', keyPassRow),
        );
      } else {
        authBlock.append(field('密码', passRow));
      }
    };
    authEl.onchange = renderAuth;
    renderAuth();

    const body = h('div', { class: 'session-form' }, [
      h('div', { class: 'form-grid' }, [
        field('名称', nameEl),
        field('分组', group.el),
        field('主机', hostEl),
        field('端口', portEl),
        field('用户名', userEl),
        field('认证方式', authEl),
        field('标记颜色', swatches),
      ]),
      authBlock,
      h('div', { class: 'section-title' }, '端口转发'),
      h('div', { class: 'hint fwd-hint' }, '本机端口 = 你电脑上监听的端口；目标地址是服务器去连的地址，127.0.0.1 指服务器自己。'),
      rulesBody,
      h('div', { class: 'fwd-add-row' }, [addRule]),
      presetBar,
    ]);

    const cancel = h('button', { class: 'btn', onclick: () => finish(null) }, '取消');
    const save = h('button', {
      class: 'btn primary',
      onclick: () => {
        const host = hostEl.value.trim();
        if (!host) {
          toast('请填写主机地址', 'error');
          hostEl.focus();
          return;
        }
        const port = Number(portEl.value) || 22;
        const input2: SessionInput = {
          id: existing?.id ?? '',
          kind: 'ssh',
          name: nameEl.value.trim(),
          group: group.value(),
          host,
          port,
          user: userEl.value.trim() || 'root',
          auth: authEl.value as 'password' | 'key',
          password: passEl.value,
          keyPath: keyEl.value.trim(),
          keyPass: keyPassEl.value,
          color: colorValue,
          forwards: rules,
        };
        finish(input2);
      },
    }, existing ? '保存' : '创建');

    const handle = openModal({
      title: existing ? '编辑会话' : '新建会话',
      body,
      footer: [cancel, save],
      width: 720,
      onClose: () => {
        if (!closing && !settled) {
          closing = true;
        }
        finish(null);
      },
    });
  });
}
