import './style.css';

import {
  api,
  onEvent,
  type AITodo,
  type AITodoEvent,
  type AppInfo,
  type MonitorEvent,
  type SessionInput,
  type SessionView,
  type Settings,
  type TermDataEvent,
  type TermExitEvent,
  type XferItem,
} from './api';
import { clear, h } from './dom';
import {
  AIStore,
  isAIDialogOpen,
  openAIDialog,
  openAIConfig,
  setAIDialogTodos,
  markAIDialogTodoIdle,
  AIPanel,
  type AIPanelOptions,
  type AISessionInfo,
} from './ai';
import { DesktopView } from './desktop';
import { confirmAndRun } from './cmd-run';
import {
  failDropUpload,
  finishDropUpload,
  initTerminalDrop,
  isDropJobItem,
  setDropTarget,
  startDropUpload,
  tickDropUpload,
} from './drop';
import { forwardsDialog } from './forwards';
import { importSessionsDialog } from './import-sessions';
import { confirmDialog, contextMenu, modalOpen, openModal, toast, type MenuItem } from './modal';
import { openSessionPalette } from './palette';
import { openHighlightSettings } from './highlight-dialog';
import { autoCheckUpdate, onDownloadState, onUpdateState, openUpdateDialog } from './update';
import { recentHistory, setHistoryScope } from './history';
import { leastUsedColor, normalizeColor, sessionDialog, Sidebar } from './sessions';
import { settingsDialog } from './settings';
import { b64ToBytes, TermView } from './terminal';
import { isDarkTheme, themeByName } from './themes';
import { ToolsPanel } from './tools';
import { activeTransferWindow, notifyTransferChange, openTransfer } from './transfer';
import { activeItem, ingestItem, ingestQueue } from './xfer';

interface Tab {
  termId: string;
  /** 终端标签还是图形桌面标签；桌面标签的 termId 其实是后端给的 desktopId */
  kind: 'term' | 'desktop';
  sessionId: string;
  name: string;
  subtitle: string;
  color: string;
  view: TermView | null;
  desk: DesktopView | null;
  pane: HTMLElement;
  alive: boolean;
  tools: ToolsPanel | null;
  ai: AIPanel | null;
  aiStore: AIStore | null;
  /** shell 上报的远程当前目录，拖文件进来就传这里；空 = 用主目录 */
  cwd: string;
  /** AI 最近一次归纳的 Todo（输入框上方悬浮列表） */
  todos: AITodo[];
}

interface Group {
  id: string;
  name: string;
  dir: 'h' | 'v';
  members: string[];
}

const state = {
  info: null as AppInfo | null,
  settings: null as Settings | null,
  sessions: [] as SessionView[],
  tabs: [] as Tab[],
  groups: [] as Group[],
  activeId: '',
  toolsOpen: true,
};

let sidebar: Sidebar;
const connecting = new Set<string>();

const ui = {
  tabbar: null as HTMLElement | null,
  tabsEl: null as HTMLElement | null,
  termArea: null as HTMLElement | null,
  toolsHost: null as HTMLElement | null,
  empty: null as HTMLElement | null,
  statusLeft: null as HTMLElement | null,
  statusMid: null as HTMLElement | null,
  statusZoom: null as HTMLElement | null,
  statusRule: null as HTMLElement | null,
  statusHistory: null as HTMLElement | null,
  statusRight: null as HTMLElement | null,
};

const t = (termId: string): Tab | undefined => state.tabs.find((x) => x.termId === termId);
const activeTab = (): Tab | undefined => t(state.activeId);

const SVG_NS = 'http://www.w3.org/2000/svg';

/** 16×16 线性小图标（状态栏、分屏按钮用） */
function glyphIcon(d: string): SVGElement {
  const svg = document.createElementNS(SVG_NS, 'svg');
  svg.setAttribute('viewBox', '0 0 16 16');
  svg.setAttribute('width', '13');
  svg.setAttribute('height', '13');
  svg.setAttribute('fill', 'none');
  svg.setAttribute('stroke', 'currentColor');
  svg.setAttribute('stroke-width', '1.4');
  svg.setAttribute('stroke-linecap', 'round');
  svg.setAttribute('stroke-linejoin', 'round');
  const p = document.createElementNS(SVG_NS, 'path');
  p.setAttribute('d', d);
  svg.append(p);
  return svg;
}

function logo(size: number): SVGElement {
  const svg = document.createElementNS(SVG_NS, 'svg');
  svg.setAttribute('viewBox', '0 0 24 24');
  svg.setAttribute('width', String(size));
  svg.setAttribute('height', String(size));
  svg.setAttribute('fill', 'none');
  svg.setAttribute('stroke', 'currentColor');
  svg.setAttribute('stroke-width', '1.5');
  svg.setAttribute('stroke-linejoin', 'round');
  const outer = document.createElementNS(SVG_NS, 'path');
  outer.setAttribute('d', 'M12 2.4 21.6 12 12 21.6 2.4 12Z');
  const inner = document.createElementNS(SVG_NS, 'path');
  inner.setAttribute('d', 'M12 7.2 16.8 12 12 16.8 7.2 12Z');
  inner.setAttribute('opacity', '0.5');
  svg.append(outer, inner);
  return svg;
}

function buildLayout(): void {
  const app = document.getElementById('app')!;
  app.className = 'app';
  app.replaceChildren();

  const railBtn = (path: string, label: string, title: string, fn: () => void): HTMLElement =>
    h('button', { class: 'rail-btn', title, onclick: fn }, [
      glyphIcon(path),
      h('span', { class: 'rail-label' }, label),
    ]);

  const brandMark = h('span', { class: 'logo' });
  brandMark.append(logo(18));

  // 版本号后面的小红点：有新版本才亮，点它打开更新面板
  const verDot = h('button', {
    class: 'ver-dot hidden',
    title: '检查更新',
    'aria-label': '有新版本，点击查看',
    style: '--wails-draggable: no-drag',
    onclick: () => openUpdateDialog(),
  });

  onUpdateState((info) => {
    const has = !!(info && info.hasUpdate);
    verDot.classList.toggle('hidden', !has);
    verDot.title = has
      ? `发现新版本 v${info?.latest}（当前 v${info?.current}），点击查看`
      : '检查更新';
  });

  // 下载进度：版本号旁边的小进度条，点它回到更新面板
  const verProg = h('button', {
    class: 'ver-prog hidden',
    title: '正在下载更新',
    style: '--wails-draggable: no-drag',
    onclick: () => openUpdateDialog(),
  }, [h('span', { class: 'ver-prog-fill' }), h('span', { class: 'ver-prog-text' }, '')]);
  onDownloadState((s) => {
    const fill = verProg.querySelector('.ver-prog-fill') as HTMLElement;
    const text = verProg.querySelector('.ver-prog-text') as HTMLElement;
    if (s.stage === 'downloading') {
      verProg.classList.remove('hidden');
      verProg.classList.remove('ready');
      fill.style.width = `${s.pct}%`;
      text.textContent = s.pct > 0 ? `${s.pct}%` : '…';
      verProg.title = `正在下载 v${s.latest}（${s.pct}%），点这里查看`;
    } else if (s.stage === 'ready') {
      verProg.classList.remove('hidden');
      verProg.classList.add('ready');
      fill.style.width = '100%';
      text.textContent = '重启生效';
      verProg.title = `v${s.latest} 已下载完成：关掉窗口会自动升级，点这里可立即重启`;
    } else {
      verProg.classList.add('hidden');
      verProg.classList.remove('ready');
    }
  });

  const winIcon = (d: string): SVGElement => {
    const svg = document.createElementNS(SVG_NS, 'svg');
    svg.setAttribute('viewBox', '0 0 12 12');
    svg.setAttribute('width', '12');
    svg.setAttribute('height', '12');
    svg.setAttribute('fill', 'none');
    svg.setAttribute('stroke', 'currentColor');
    svg.setAttribute('stroke-width', '1.1');
    svg.setAttribute('stroke-linecap', 'round');
    const p = document.createElementNS(SVG_NS, 'path');
    p.setAttribute('d', d);
    svg.append(p);
    return svg;
  };

  const winBtn = (cls: string, title: string, icon: SVGElement, fn: () => void): HTMLElement =>
    h('button', { class: `win-btn ${cls}`, title, style: '--wails-draggable: no-drag', onclick: fn }, [icon]);

  const titlebar = h('header', { class: 'titlebar', style: '--wails-draggable: drag' }, [
    h('div', { class: 'brand' }, [
      brandMark,
      h('span', { class: 'brand-name' }, 'EmTerm'),
      h('span', {
        class: 'ver',
        title: '检查更新',
        style: '--wails-draggable: no-drag',
        onclick: () => openUpdateDialog(),
      }, `v${state.info?.version ?? '0.1.0'}`),
      verDot,
      verProg,
    ]),
    h('div', { class: 'spacer' }),
    h('div', { class: 'win-controls' }, [
      winBtn('min', '最小化', winIcon('M2.5 6h7'), () => window.runtime.WindowMinimise?.()),
      winBtn('max', '最大化 / 还原', winIcon('M2.5 2.5h7v7h-7z'), () =>
        window.runtime.WindowToggleMaximise?.(),
      ),
      winBtn('close', '关闭', winIcon('M2.5 2.5 9.5 9.5M9.5 2.5 2.5 9.5'), () =>
        window.runtime.Quit?.(),
      ),
    ]),
  ]);
  titlebar.addEventListener('dblclick', (e) => {
    if ((e.target as HTMLElement).closest('.win-controls')) return;
    window.runtime.WindowToggleMaximise?.();
  });

  const sidebarEl = h('aside', { class: 'sidebar' });
  sidebar = new Sidebar(sidebarEl, {
    onConnect: (s) => void connectSession(s),
    onEdit: (s) => void editSession(s),
    onDelete: (s) => void deleteSession(s),
    onDuplicate: (s) => void duplicateSession(s),
    onSaveAs: (s) => void saveSessionAs(s),
    onMove: (s, group) => void moveSession(s, group),
    onNew: () => void newSession(),
    onImport: () => void importSessionsDialog({ onImported: () => reloadSessions() }),
  });

  ui.tabsEl = h('div', { class: 'tabbar-tabs' });
  ui.tabbar = h('div', { class: 'tabbar' }, [
    ui.tabsEl,
    h('div', { class: 'tabbar-actions' }, [
      h('button', {
        class: 'tab-act wide',
        title: '文件传输 (Ctrl+Shift+F)',
        onclick: () => openTransferForActive(),
      }, [
        glyphIcon('M4.5 2.5v9M4.5 11.5L2.2 9.2M4.5 11.5l2.3-2.3M11.5 13.5v-9M11.5 4.5l2.3 2.3M11.5 4.5L9.2 6.8'),
        h('span', null, '文件传输'),
      ]),
      h('button', {
        class: 'tab-act wide',
        title: '端口转发：把远端端口映射到本机（或反过来），不改动服务器的防火墙',
        onclick: () => void openForwards(),
      }, [
        glyphIcon('M2.5 4.5h3.5a2 2 0 0 1 2 2v3a2 2 0 0 0 2 2h3.5M11.5 9.5 14 11.5l-2.5 2'),
        h('span', null, '端口转发'),
      ]),
      h('div', { class: 'tab-act-sep' }),
      h('button', { class: 'tab-act', title: '左右分屏（会话组）', onclick: () => void toggleGroup('h') }, [
        glyphIcon('M1.5 3h5.5v10H1.5zM9 3h5.5v10H9z'),
      ]),
      h('button', { class: 'tab-act', title: '上下分屏（会话组）', onclick: () => void toggleGroup('v') }, [
        glyphIcon('M2.5 1.5h11v5.5h-11zM2.5 9h11v5.5h-11z'),
      ]),
      h('button', { class: 'tab-act', title: '全屏 (F11)', onclick: () => toggleImmersive() }, [
        glyphIcon('M2.5 6.5v-4h4M13.5 6.5v-4h-4M2.5 9.5v4h4M13.5 9.5v4h-4'),
      ]),
    ]),
  ]);

  const emptyLogo = h('div', { class: 'empty-logo' });
  emptyLogo.append(logo(54));

  ui.empty = h('div', { class: 'empty' }, [
    emptyLogo,
    h('div', { class: 'empty-title' }, '还没有打开的会话'),
    h('div', { class: 'empty-hint' }, '双击左侧会话连接，或按 Ctrl+Shift+T 新建'),
    h('button', { class: 'btn primary', onclick: () => void newSession() }, '新建会话'),
  ]);

  ui.termArea = h('div', { class: 'term-area' }, [ui.empty]);
  ui.toolsHost = h('div', { class: 'tools-host' });
  // 工具面板左边界的拖拽把手（面板打开时才显示）
  const toolsResizer = h('div', { class: 'tools-resizer', title: '拖动调整工具面板宽度' });
  toolsResizerEl = toolsResizer;
  toolsResizer.addEventListener('mousedown', (e) => {
    e.preventDefault();
    const startX = (e as MouseEvent).clientX;
    const startW = ui.toolsHost?.getBoundingClientRect().width || toolsW();
    const move = (ev: MouseEvent): void => {
      const maxW = Math.min(760, Math.round(window.innerWidth * 0.62));
      const w = Math.min(maxW, Math.max(300, startW - (ev.clientX - startX)));
      document.documentElement.style.setProperty('--tools-w', `${w}px`);
    };
    const up = (): void => {
      window.removeEventListener('mousemove', move);
      window.removeEventListener('mouseup', up);
      document.body.classList.remove('resizing-h');
      const w = Math.round(ui.toolsHost?.getBoundingClientRect().width || toolsW());
      localStorage.setItem('emterm.tools.w', String(w));
      for (const x of state.tabs) {
        if (x.pane.classList.contains('active')) x.view?.refit();
      }
    };
    document.body.classList.add('resizing-h');
    window.addEventListener('mousemove', move);
    window.addEventListener('mouseup', up);
  });

  ui.statusLeft = h('span', { class: 'status-left' }, '未连接');
  ui.statusMid = h('span', { class: 'status-mid' }, '');
  ui.statusZoom = h('span', { class: 'status-zoom', title: 'Ctrl+鼠标滚轮缩放终端' }, '');
  ui.statusRule = h('button', {
    class: 'status-btn',
    title: '输出高亮规则',
    onclick: () => openHighlightSettings(),
  }, [glyphIcon('M2.5 11.5 6 8l3 3 4.5-4.5'), h('span', null, '高亮规则')]);
  ui.statusHistory = h('button', {
    class: 'status-btn hidden',
    title: '这台设备的历史命令',
    onclick: () => openHistoryPanel(),
  }, [glyphIcon('M8 4.5A3.5 3.5 0 1 1 4.5 8H2.5M2.5 5.5 2.5 8H5'), h('span', null, '历史命令')]);
  ui.statusRight = h('span', { class: 'status-right' }, '');
  const settingsBtn = h('button', {
    class: 'status-btn',
    title: '设置 (Ctrl+,)',
    onclick: () => void openSettings(),
  }, [glyphIcon('M8 10.2a2.2 2.2 0 1 0 0-4.4 2.2 2.2 0 0 0 0 4.4zM13 8a5 5 0 0 0-.07-.86l1.6-1.2-1.3-2.24-1.86.76a5 5 0 0 0-1.48-.86L9.6 1.6H6.9l-.3 1.94a5 5 0 0 0-1.47.86l-1.86-.76L1.97 5.9l1.6 1.2A5 5 0 0 0 3.5 8c0 .29.03.58.07.86l-1.6 1.2 1.3 2.24 1.86-.76c.44.37.94.66 1.48.86l.3 1.94h2.7l.3-1.94a5 5 0 0 0 1.47-.86l1.86.76 1.3-2.24-1.6-1.2c.04-.28.07-.57.07-.86z'), h('span', null, '设置')]);
  const aboutBtn = h('button', {
    class: 'status-btn',
    title: '关于 EmTerm',
    onclick: () => openAbout(),
  }, [glyphIcon('M8 14.5a6.5 6.5 0 1 0 0-13 6.5 6.5 0 0 0 0 13zM8 7.3v4M8 4.9v.1'), h('span', null, '关于')]);

  const rail = h('div', { class: 'rail' }, [
    railBtn(
      'M2.5 12.5a5.5 5.5 0 1 1 11 0M8 12.5l2.6-3.4',
      '工具',
      '工具面板 · 设备监控',
      () => toggleTools(),
    ),
    railBtn(
      'M4.5 2.5v9M4.5 11.5L2.2 9.2M4.5 11.5l2.3-2.3M11.5 13.5v-9M11.5 4.5l2.3 2.3M11.5 4.5L9.2 6.8',
      '文件传输',
      '文件传输 (Ctrl+Shift+F)',
      () => openTransferForActive(),
    ),
    railBtn(
      'M2.5 4.5h3.5a2 2 0 0 1 2 2v3a2 2 0 0 0 2 2h3.5M11.5 9.5 14 11.5l-2.5 2',
      '端口转发',
      '端口转发',
      () => void openForwards(),
    ),
  ]);
  railEl = rail;

  const immersiveExitBtn = h('button', {
    class: 'immersive-exit',
    title: '退出沉浸式 (Esc)',
    onclick: () => toggleImmersive(),
  }, [glyphIcon('M6.5 2.5h-4v4M9.5 2.5h4v4M6.5 13.5h-4v-4M9.5 13.5h4v-4'), h('span', null, '退出沉浸式 (Esc)')]);

  // 侧边栏宽度可拖拽（记住上次的宽度）
  const savedSidebarW = Number(localStorage.getItem('emterm.sidebar.w'));
  if (savedSidebarW >= 170 && savedSidebarW <= 560) {
    document.documentElement.style.setProperty('--sidebar-w', `${savedSidebarW}px`);
  }
  const sidebarResizer = h('div', { class: 'sidebar-resizer', title: '拖动调整侧边栏宽度' });
  sidebarResizer.addEventListener('mousedown', (e) => {
    e.preventDefault();
    const startX = (e as MouseEvent).clientX;
    const startW = sidebarEl.getBoundingClientRect().width;
    const move = (ev: MouseEvent): void => {
      const w = Math.min(560, Math.max(170, startW + ev.clientX - startX));
      document.documentElement.style.setProperty('--sidebar-w', `${w}px`);
    };
    const up = (): void => {
      window.removeEventListener('mousemove', move);
      window.removeEventListener('mouseup', up);
      document.body.classList.remove('resizing-v');
      localStorage.setItem('emterm.sidebar.w', String(Math.round(sidebarEl.getBoundingClientRect().width)));
    };
    document.body.classList.add('resizing-v');
    window.addEventListener('mousemove', move);
    window.addEventListener('mouseup', up);
  });

  app.append(
    immersiveExitBtn,
    titlebar,
    h('div', { class: 'shell' }, [
      sidebarEl,
      sidebarResizer,
      h('main', { class: 'main' }, [
        ui.tabbar,
        h('div', { class: 'workspace' }, [ui.termArea, rail, toolsResizer, ui.toolsHost]),
      ]),
    ]),
    h('footer', { class: 'statusbar' }, [
      ui.statusLeft,
      ui.statusMid,
      ui.statusZoom,
      ui.statusRule,
      ui.statusHistory,
      settingsBtn,
      aboutBtn,
      h('div', { class: 'spacer' }),
      ui.statusRight,
    ]),
  );

  renderTabs();
  applyChrome();
}

/* ---------------- tabs ---------------- */

/** 拖拽页签调整顺序：把 dragged 插到 target 前/后。会话组由 members 决定，仅调整普通页签。 */
function moveTabOrder(draggedId: string, targetId: string, before: boolean): void {
  if (draggedId === targetId) return;
  const from = state.tabs.findIndex((x) => x.termId === draggedId);
  if (from < 0) return;
  const [moved] = state.tabs.splice(from, 1);
  const to = state.tabs.findIndex((x) => x.termId === targetId);
  if (to < 0) {
    state.tabs.splice(from, 0, moved);
    return;
  }
  state.tabs.splice(before ? to : to + 1, 0, moved);
}

function renderTabs(): void {
  const bar = ui.tabsEl;
  if (!bar) return;
  clear(bar);
  let dragTermId = '';
  const clearDropMarks = (): void => {
    bar.querySelectorAll('.tab.drop-before, .tab.drop-after').forEach((x) => x.classList.remove('drop-before', 'drop-after'));
  };

  // 会话组先渲染（一个组只占一个页签）
  for (const g of state.groups) {
    const members = g.members.map(t).filter((x): x is Tab => !!x);
    if (members.length < 2) continue;
    const activeInside = members.some((x) => x.termId === state.activeId);
    bar.append(
      h(
        'div',
        {
          class: `tab group${activeInside ? ' active' : ''}`,
          title: `${g.name}：${members.map((x) => x.name).join(' / ')}`,
          onclick: () => activate(members[0].termId),
          oncontextmenu: (e: Event) => {
            e.preventDefault();
            const me = e as MouseEvent;
            contextMenu(me.clientX, me.clientY, [
              { label: '取消分组', onClick: () => dissolveGroup(g.id) },
              { label: '关闭整个会话组', danger: true, onClick: () => void closeGroup(g.id) },
            ]);
          },
        },
        [
          h('span', { class: 'tab-badge' }, g.dir === 'h' ? '▥' : '▤'),
          h('div', { class: 'tab-info' }, [
            h('span', { class: 'tab-name' }, g.name),
            h('span', { class: 'tab-host' }, members.map((x) => x.name).join(' · ')),
          ]),
          h('div', { class: 'tab-dots' }, members.map((x) => h('span', {
            class: 'tab-dot',
            style: `background:${x.color || '#5b9dff'}`,
          }))),
          h(
            'button',
            {
              class: 'tab-close',
              title: '关闭整个会话组',
              onclick: (e: Event) => {
                e.stopPropagation();
                void closeGroup(g.id);
              },
            },
            '✕',
          ),
        ],
      ),
    );
  }

  for (const tab of state.tabs) {
    if (groupOf(tab.termId)) continue;
    const el = h(
      'div',
      {
        class: `tab${tab.termId === state.activeId ? ' active' : ''}${tab.alive ? '' : ' dead'}`,
        title: `${tab.subtitle}（可拖拽调整顺序）`,
        draggable: 'true',
        onclick: () => activate(tab.termId),
        onauxclick: (e: Event) => {
          if ((e as MouseEvent).button === 1) void closeTab(tab.termId);
        },
        oncontextmenu: (e: Event) => {
          e.preventDefault();
          const menu: MenuItem[] = [
            { label: '关闭', onClick: () => void closeTab(tab.termId) },
            { label: '关闭其他', onClick: () => void closeOthers(tab.termId) },
            'sep',
            tab.kind === 'desktop'
              ? {
                  label: '重新连接桌面',
                  onClick: () => tab.desk?.reconnect(),
                }
              : {
                  label: '重新连接',
                  onClick: () => {
                    const s = state.sessions.find((x) => x.id === tab.sessionId);
                    if (s) void connectSession(s, true);
                  },
                },
            ...(tab.kind === 'desktop'
              ? []
              : [
                  { label: '文件传输', onClick: () => openTransfer(tab.termId, tab.name) },
                  { label: '清屏', onClick: () => tab.view?.clear() },
                  {
                    label: '复制选中内容',
                    onClick: () => void navigator.clipboard.writeText(tab.view?.selection() ?? ''),
                  },
                ]),
          ];
          const me = e as MouseEvent;
          contextMenu(me.clientX, me.clientY, menu);
        },
        ondragstart: (e: Event) => {
          dragTermId = tab.termId;
          const de = e as DragEvent;
          de.dataTransfer?.setData('text/plain', tab.termId);
          if (de.dataTransfer) de.dataTransfer.effectAllowed = 'move';
          el.classList.add('dragging');
        },
        ondragend: () => {
          dragTermId = '';
          el.classList.remove('dragging');
          clearDropMarks();
        },
        ondragover: (e: Event) => {
          if (!dragTermId || dragTermId === tab.termId) return;
          e.preventDefault();
          const de = e as DragEvent;
          if (de.dataTransfer) de.dataTransfer.dropEffect = 'move';
          const rect = el.getBoundingClientRect();
          const before = de.clientX < rect.left + rect.width / 2;
          el.classList.toggle('drop-before', before);
          el.classList.toggle('drop-after', !before);
        },
        ondragleave: () => {
          el.classList.remove('drop-before', 'drop-after');
        },
        ondrop: (e: Event) => {
          e.preventDefault();
          const rect = el.getBoundingClientRect();
          const before = (e as DragEvent).clientX < rect.left + rect.width / 2;
          el.classList.remove('drop-before', 'drop-after');
          const from = dragTermId;
          dragTermId = '';
          el.classList.remove('dragging');
          if (!from || from === tab.termId) return;
          moveTabOrder(from, tab.termId, before);
          renderTabs();
          saveOpenTabs();
        },
      },
      [
        h('span', { class: 'tab-dot' }),
        h('div', { class: 'tab-info' }, [
          h('span', { class: 'tab-name' }, [
            tab.kind === 'desktop' ? h('span', { class: 'tab-kind' }, '桌面') : null,
            tab.name,
          ]),
          h('span', { class: 'tab-host' }, tab.subtitle),
        ]),
        h(
          'button',
          {
            class: 'tab-close',
            title: '关闭 (Ctrl+Shift+W)',
            onclick: (e: Event) => {
              e.stopPropagation();
              void closeTab(tab.termId);
            },
          },
          '✕',
        ),
      ],
    );
    bar.append(el);
  }
}

function activate(termId: string): void {
  const tab = t(termId);
  if (!tab) return;
  state.activeId = termId;
  for (const x of state.tabs) x.pane.classList.toggle('active', x.termId === termId);
  const s = state.sessions.find((x) => x.id === tab.sessionId);
  setHistoryScope(s ? `${s.user}@${s.host}:${s.port}` : '');
  renderTabs();
  updateStatus();
  applyGroups();
  tab.view ? tab.view.refit() : tab.desk?.refit();
  syncToolsVisibility();
  if (tab.view) tab.view.focus();
  else tab.desk?.focus();
}

/* ---------------- 会话组（分屏）/ 沉浸式 ---------------- */

function groupOf(termId: string): Group | undefined {
  return state.groups.find((g) => g.members.includes(termId));
}

function applyGroups(): void {
  const area = ui.termArea;
  if (!area) return;
  const g = groupOf(state.activeId);
  area.classList.toggle('split-h', g?.dir === 'h');
  area.classList.toggle('split-v', g?.dir === 'v');

  if (!g) {
    for (const x of state.tabs) x.pane.classList.remove('split-peer');
    requestAnimationFrame(() => activeTab()?.view?.refit());
    return;
  }

  const members = g.members.map(t).filter((x): x is Tab => !!x);
  for (const x of state.tabs) {
    const inGroup = members.includes(x);
    x.pane.classList.toggle('split-peer', inGroup && x.termId !== state.activeId);
    x.pane.classList.toggle('active', inGroup);
    x.pane.classList.toggle('focused', x.termId === state.activeId);
    if (inGroup && x.pane.parentElement !== area) area.append(x.pane);
  }
  requestAnimationFrame(() => {
    for (const x of members) x.view?.refit();
  });
}

function dissolveGroup(id: string): void {
  const g = state.groups.find((x) => x.id === id);
  if (!g) return;
  state.groups = state.groups.filter((x) => x.id !== id);
  applyGroups();
  renderTabs();
  syncToolsVisibility();
}

async function closeGroup(id: string): Promise<void> {
  const g = state.groups.find((x) => x.id === id);
  if (!g) return;
  const members = [...g.members];
  state.groups = state.groups.filter((x) => x.id !== id);
  for (const termId of members) {
    if (t(termId)) await closeTab(termId);
  }
}

/** 左右 / 上下分屏：先选两个会话，再生成「会话组NN」页签 */
async function toggleGroup(dir: 'h' | 'v'): Promise<void> {
  const cur = activeTab();
  const curGroup = cur ? groupOf(cur.termId) : undefined;
  if (curGroup) {
    dissolveGroup(curGroup.id);
    return;
  }
  await openGroupPicker(dir);
}

function openGroupPicker(dir: 'h' | 'v'): Promise<void> {
  return new Promise((resolve) => {
    const picked = new Set<string>();
    const list = h('div', { class: 'group-pick-list' });

    for (const s of state.sessions) {
      const box = h('input', { type: 'checkbox' }) as HTMLInputElement;
      const row = h('label', { class: 'group-pick' }, [
        box,
        h('span', { class: 'dot', style: `background:${s.color || '#5b9dff'}` }),
        h('span', { class: 'group-pick-name' }, s.name),
        h('span', { class: 'group-pick-host' }, `${s.user}@${s.host}:${s.port}`),
      ]);
      box.addEventListener('change', () => {
        if (box.checked) {
          if (picked.size >= 3) {
            box.checked = false;
            toast('一个会话组最多 3 个终端', 'info');
            return;
          }
          picked.add(s.id);
        } else {
          picked.delete(s.id);
        }
        row.classList.toggle('on', picked.has(s.id));
      });
      list.append(row);
    }

    const ok = h('button', {
      class: 'btn primary',
      onclick: () => {
        if (picked.size < 2) {
          toast('至少要勾选 2 个会话', 'info');
          return;
        }
        handle.close();
        void createGroup(dir, [...picked]);
      },
    }, '创建会话组');

    const handle = openModal({
      title: dir === 'h' ? '左右分屏 · 选择会话' : '上下分屏 · 选择会话',
      body: h('div', { class: 'group-pick-wrap' }, [
        h('div', { class: 'hint' }, '勾选 2 个（最多 3 个）会话，创建后会合并成一个「会话组」页签'),
        list,
      ]),
      footer: [h('button', { class: 'btn', onclick: () => handle.close() }, '取消'), ok],
      width: 520,
      bodyClass: 'group-pick-body',
      onClose: () => resolve(),
    });
  });
}

async function createGroup(dir: 'h' | 'v', sessionIds: string[]): Promise<void> {
  const termIds: string[] = [];
  for (const sid of sessionIds) {
    const s = state.sessions.find((x) => x.id === sid);
    if (!s) continue;
    const live = state.tabs.find(
      (x) => x.kind === 'term' && x.sessionId === sid && x.alive && !groupOf(x.termId),
    );
    if (live) {
      termIds.push(live.termId);
      continue;
    }
    const before = new Set(state.tabs.map((x) => x.termId));
    await connectSession(s, false, true);
    const created = state.tabs.find((x) => !before.has(x.termId));
    if (created) termIds.push(created.termId);
  }
  if (termIds.length < 2) {
    toast('连接失败，没能创建会话组', 'error');
    return;
  }
  const n = state.groups.length + 1;
  state.groups.push({
    id: `g${Date.now()}`,
    name: `会话组${String(n).padStart(2, '0')}`,
    dir,
    members: termIds,
  });
  activate(termIds[0]);
  syncToolsVisibility();
  toast(`${state.groups[state.groups.length - 1].name} 已创建：${termIds.length} 个终端并排显示`, 'info');
}

/** 工具面板宽度（CSS px），可从 --tools-w 读，默认 380 */
const TOOLS_W_DEFAULT = 380;
function toolsW(): number {
  const v = Number(getComputedStyle(document.documentElement).getPropertyValue('--tools-w').replace('px', '').trim());
  return v >= 300 && v <= 900 ? v : TOOLS_W_DEFAULT;
}
const savedToolsW = Number(localStorage.getItem('emterm.tools.w'));
if (savedToolsW >= 300 && savedToolsW <= 900) {
  document.documentElement.style.setProperty('--tools-w', `${savedToolsW}px`);
}
/** 图标条宽度，面板展开时它让位，所以窗口只补差出来的那部分 */
const RAIL_W = 52;

/** 右侧工具图标条：面板打开时隐藏，避免中间多出一条 */
let railEl: HTMLElement | null = null;
/** 工具面板左边界的拖拽把手 */
let toolsResizerEl: HTMLElement | null = null;

/** 打开工具面板前把窗口加宽，保证终端宽度不变 */
let grownFrom: { x: number; y: number; w: number; h: number } | null = null;

type Bounds = { x: number; y: number; w: number; h: number };

/** 面板展开/收起动画期间不要 refit，否则终端会先按中间尺寸重排、把布局撑出去 */
let panelAnimating = false;

/** 分步改窗口宽度，和 CSS 的 240ms 一起走，看起来是滑出来的而不是跳变 */
async function animateBounds(from: Bounds, to: Bounds): Promise<void> {
  const steps = 9;
  panelAnimating = true;
  try {
    for (let i = 1; i <= steps; i++) {
      const t = i / steps;
      const e = 1 - Math.pow(1 - t, 3);
      try {
        await api.setWindowBounds(
          Math.round(from.x + (to.x - from.x) * e),
          from.y,
          Math.round(from.w + (to.w - from.w) * e),
          from.h,
        );
      } catch {
        return;
      }
    }
  } finally {
    // 等 CSS 宽度过渡也走完，再放开 refit
    setTimeout(() => {
      panelAnimating = false;
    }, 120);
  }
}

async function growForPanel(): Promise<void> {
  if (grownFrom) return;
  try {
    const maximised = await window.runtime.WindowIsMaximised?.();
    if (maximised) return; // 最大化时没法再变宽
    const b = await api.windowBounds();
    if (!b || b.w <= 0 || b.h <= 0) return;
    const delta = toolsW() - RAIL_W;
    const availW = window.screen.availWidth;
    const roomRight = availW - (b.x + b.w);
    let target: Bounds;
    if (roomRight >= delta) {
      target = { x: b.x, y: b.y, w: b.w + delta, h: b.h };
    } else if (b.x >= delta - roomRight) {
      const shift = delta - roomRight;
      target = { x: b.x - shift, y: b.y, w: b.w + delta, h: b.h };
    } else {
      return; // 右边和左边都没空间，保持停靠
    }
    await animateBounds(b, target);
    grownFrom = b;
  } catch {
    /* ignore */
  }
}

async function shrinkForPanel(): Promise<void> {
  const b = grownFrom;
  if (!b) return;
  grownFrom = null;
  try {
    const now = await api.windowBounds();
    await animateBounds(now, b);
  } catch {
    /* ignore */
  }
}

function syncToolsVisibility(): void {
  const tab = activeTab();
  const grouped = !!groupOf(state.activeId);
  const on = !!tab && state.toolsOpen && !grouped && tab.kind !== 'desktop';
  const host = ui.toolsHost;
  if (!host) return;
  const wasOpen = host.classList.contains('open');
  // 面板打开时收起工具图标条，布局就是「终端 + 工具面板」两条
  railEl?.classList.toggle('hidden', on);
  toolsResizerEl?.classList.toggle('on', on);

  const refitAll = (): void => {
    for (const x of state.tabs) {
      if (x.pane.classList.contains('active')) x.view?.refit();
    }
  };

  if (on && !wasOpen) {
    // 面板展开（CSS 宽度过渡）和窗口加宽同时开始，肉眼是"滑出来"的
    host.classList.add('open');
    const tab = activeTab();
    if (tab) showToolsFor(tab);
    void growForPanel().finally(refitAll);
    return;
  }

  if (!on && wasOpen) {
    host.classList.remove('open');
    for (const x of state.tabs) x.tools?.stop();
    void shrinkForPanel().finally(refitAll);
    return;
  }

  if (on) {
    host.classList.add('open');
    const tab = activeTab();
    if (tab) showToolsFor(tab);
  }
  refitAll();
}
let immersiveOn = false;
function toggleImmersive(): void {
  immersiveOn = !immersiveOn;
  document.body.classList.toggle('immersive', immersiveOn);
  if (immersiveOn) {
    // 先让窗口全屏，再进入沉浸式（隐藏所有界面元素，只留终端）
    window.runtime.WindowFullscreen?.();
    toast('已进入沉浸式全屏：按 Esc 或右上角按钮退出', 'info', 4000);
  } else {
    window.runtime.WindowUnfullscreen?.();
  }
  window.setTimeout(() => {
    for (const x of state.tabs) if (x.pane.classList.contains('active')) x.view?.refit();
  }, 240);
}

/* ---------------- tools panel ---------------- */

function toggleTools(next?: boolean): void {
  const tab = activeTab();
  const grouped = !!groupOf(state.activeId);
  if (grouped) {
    toast('会话组（分屏）模式下不显示工具面板，取消分组后即可打开', 'info');
    return;
  }
  if (tab?.kind === 'desktop') {
    toast('图形桌面标签不显示工具面板，切回终端标签即可', 'info');
    return;
  }
  const want = next ?? (tab && tab.alive ? !state.toolsOpen : true);
  if (!want) {
    state.toolsOpen = false;
    syncToolsVisibility();
    return;
  }
  if (!tab || !tab.alive) {
    ensureSession(() => toggleTools(true), '选择要监控的会话，连接后自动打开工具面板');
    return;
  }
  state.toolsOpen = true;
  syncToolsVisibility();
}

/** 每个终端标签一份 AI 会话库：侧边栏和 Ctrl+Space 弹窗共享当前会话。
 *  历史按「连接的设备」（user@host:port）归档，不按保存的会话 ID，也不按 exe 文件名。 */
function aiOptions(tab: Tab): AIPanelOptions {
  const store = tab.aiStore ?? (tab.aiStore = new AIStore(aiDeviceOf(tab)));
  return {
    store,
    termId: tab.termId,
    getSettings: () => state.settings!,
    saveSettings: async (next) => {
      state.settings = next;
      await api.saveSettings(next);
    },
    context: () => collectAIContext(tab),
    session: () => aiSessionInfo(tab),
    initialTodos: tab.aiStore?.active.todos ?? [],
    onTodos: (todos) => {
      const tb = t(tab.termId);
      if (!tb) return;
      tb.todos = todos;
      tb.ai?.setTodos(todos);
      setAIDialogTodos(todos);
    },
    sendToTerminal: (text) => tab.view?.insertText(text),
    runCommands: async (cmds, meta) => {
      if (!tab.view || !tab.alive) {
        toast('这个会话没有连上，命令不能运行', 'error');
        return false;
      }
      const info = aiSessionInfo(tab);
      return confirmAndRun(tab.view, {
        commands: cmds,
        title: meta.title,
        summary: meta.summary,
        host: info.addr ? `${info.name}（${info.addr}）` : info.name,
      });
    },
    toast,
    openConfig: () => openAIConfig({
      getSettings: () => state.settings!,
      saveSettings: async (next) => {
        state.settings = next;
        await api.saveSettings(next);
      },
      toast,
    }),
  };
}

function ensureAI(tab: Tab): AIPanel {
  if (!tab.ai) {
    tab.ai = new AIPanel(aiOptions(tab));
    // 面板已经从当前会话里读到了保存的 Todo；只有标签页手里确实有更新的（后端刚推过来的）才覆盖，
    // 否则会把会话里存的 Todo 清空（从历史列表切回一段对话后 Todo 就不见了）
    if (tab.todos?.length) tab.ai.setTodos(tab.todos);
  }
  return tab.ai;
}

function showToolsFor(tab: Tab): void {
  ui.toolsHost?.classList.add('open');
  for (const x of state.tabs) {
    if (x === tab) continue;
    x.tools?.stop();
    x.tools?.el.classList.add('hidden');
  }
  if (!tab.tools) {
    const s = state.sessions.find((x) => x.id === tab.sessionId);
    ensureAI(tab);
    tab.tools = new ToolsPanel(
      tab.termId,
      s ? s.name : tab.name,
      () => toggleTools(false),
      tab.ai ?? undefined,
    );
    ui.toolsHost!.append(tab.tools.el);
  }
  tab.tools.el.classList.remove('hidden');
  void tab.tools.start();
}

async function closeTab(termId: string): Promise<void> {
  const idx = state.tabs.findIndex((x) => x.termId === termId);
  if (idx < 0) return;
  const target = state.tabs[idx];
  if (state.settings?.confirmClose && target.alive) {
    const ok = await confirmDialog('关闭标签', `确定关闭「${target.name}」？`, { okText: '关闭' });
    if (!ok) return;
  }
  const [tab] = state.tabs.splice(idx, 1);
  // 会话组里少了一个终端就自动解散
  for (const g of [...state.groups]) {
    if (!g.members.includes(termId)) continue;
    g.members = g.members.filter((x) => x !== termId);
    if (g.members.length < 2) {
      state.groups = state.groups.filter((x) => x.id !== g.id);
    }
  }
  tab.tools?.stop();
  tab.tools?.el.remove();
  tab.view?.dispose();
  tab.desk?.dispose();
  tab.pane.remove();
  if (tab.alive) {
    try {
      if (tab.kind === 'desktop') await api.closeDesktop(termId);
      else await api.disconnect(termId);
    } catch {
      /* ignore */
    }
  }
  if (state.activeId === termId) {
    const next = state.tabs[Math.min(idx, state.tabs.length - 1)];
    state.activeId = next?.termId ?? '';
  }
  if (state.tabs.length === 0) {
    state.activeId = '';
    ui.empty?.classList.remove('hidden');
    // 只是暂时收起面板，不改用户的「开着工具面板」偏好：下次连上还会自动展开
    syncToolsVisibility();
  }
  renderTabs();
  updateStatus();
  sidebar.setActive(activeSessionIds());
  saveOpenTabs();
  if (state.activeId) activate(state.activeId);
}

async function closeOthers(keep: string): Promise<void> {
  for (const tab of [...state.tabs]) {
    if (tab.termId !== keep) await closeTab(tab.termId);
  }
}

function activeSessionIds(): Set<string> {
  return new Set(state.tabs.filter((x) => x.alive).map((x) => x.sessionId));
}

/* ---------------- connect ---------------- */

/** 所有会话一律走 SSH 终端 */
function openSession(s: SessionView): void {
  void connectSession(s);
}

async function openSessionAsync(s: SessionView): Promise<void> {
  await connectSession(s);
}

async function connectSession(s: SessionView, force = false, extra = false): Promise<void> {
  const live = state.tabs.find((x) => x.kind === 'term' && x.sessionId === s.id && x.alive);
  if (live && !force && !extra) {
    activate(live.termId);
    return;
  }
  if (connecting.has(s.id)) return;
  connecting.add(s.id);

  if (ui.statusLeft) ui.statusLeft.textContent = `正在连接 ${s.user}@${s.host}:${s.port} …`;
  const overlay = showConnecting(s);
  let created = false;

  try {
    if (extra) {
      // 分屏：同一个会话再开一条通道，不动已有的标签
    } else if (force) {
      const dead = state.tabs.find((x) => x.kind === 'term' && x.sessionId === s.id);
      if (dead) await closeTab(dead.termId);
    } else {
      const dead = state.tabs.find((x) => x.kind === 'term' && x.sessionId === s.id && !x.alive);
      if (dead) await closeTab(dead.termId);
    }

    let res = await api.connect(s.id, 120, 32);
    if (res.needTrust) {
      const ok = await confirmDialog(
        '未知的主机密钥',
        `${res.message}\n\n请和服务器上的指纹核对一致后再信任（服务器上可执行：ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub）。`,
        { okText: '信任并连接' },
      );
      if (!ok) return;
      try {
        await api.trustHost(res.host);
      } catch (e) {
        toast(String(e), 'error');
        return;
      }
      res = await api.connect(s.id, 120, 32);
    }
    if (!res.ok) {
      toast(res.message || '连接失败：服务器没有返回具体原因', 'error', 9000);
      return;
    }
    createTab(res.termId, s);
    created = true;
  } finally {
    if (created) {
      // 等提示符设置 + clear 完成后再揭开，避免看到中间态
      window.setTimeout(() => {
        overlay.classList.add('fade-out');
        window.setTimeout(() => {
          overlay.remove();
          activeTab()?.view?.focus();
        }, 200);
      }, 600);
    } else {
      overlay.remove();
    }
    connecting.delete(s.id);
    updateStatus();
  }
}

function showConnecting(s: SessionView, hint = '首次连接需要确认主机指纹'): HTMLElement {
  const el = h('div', { class: 'connecting' }, [
    h('div', { class: 'connecting-card' }, [
      h('div', { class: 'spinner' }),
      h('div', { class: 'connecting-title' }, '正在连接'),
      h('div', { class: 'connecting-host' }, `${s.user}@${s.host}:${s.port}`),
      h('div', { class: 'connecting-hint' }, hint),
    ]),
  ]);
  ui.termArea?.append(el);
  return el;
}

function createTab(termId: string, s: SessionView): void {
  const view = new TermView({
    termId,
    sessionId: s.id,
    name: s.name,
    settings: state.settings!,
    onFocusRequest: () => {
      if (state.activeId !== termId) activate(termId);
    },
    onResize: () => {
      if (state.activeId === termId) updateStatus();
    },
    onCwd: (dir) => {
      const tb = t(termId);
      if (tb) tb.cwd = dir;
    },
  });

  const tab: Tab = {
    termId,
    kind: 'term',
    sessionId: s.id,
    name: s.name,
    subtitle: `${s.user}@${s.host}:${s.port}`,
    color: s.color || '#5b9dff',
    view,
    desk: null,
    pane: h('div', { class: 'term-pane' }),
    alive: true,
    tools: null,
    ai: null,
    aiStore: null,
    cwd: view.currentDir(),
    todos: [],
  };

  // 分屏时每个终端上面的标头（平时隐藏）
  const head = h('div', { class: 'pane-head' }, [
    h('span', { class: 'pane-dot', style: `background:${tab.color}` }),
    h('span', { class: 'pane-name' }, tab.name),
    h('span', { class: 'pane-host' }, tab.subtitle),
  ]);
  head.addEventListener('mousedown', (e) => {
    e.preventDefault();
    activate(termId);
  });
  tab.pane.append(head);

  ui.termArea!.append(tab.pane);
  view.mount(tab.pane);
  state.tabs.push(tab);
  ui.empty?.classList.add('hidden');
  activate(termId);
  sidebar.setActive(activeSessionIds());
  saveOpenTabs();
}

function markDead(tab: Tab): void {
  tab.alive = false;
}

const TABS_KEY = 'emterm.openTabs';

function saveOpenTabs(): void {
  try {
    const ids = state.tabs.filter((x) => x.kind === 'term').map((x) => x.sessionId);
    localStorage.setItem(TABS_KEY, JSON.stringify(ids));
  } catch {
    /* ignore */
  }
}

async function restoreTabs(): Promise<void> {
  let ids: string[] = [];
  try {
    const raw = localStorage.getItem(TABS_KEY);
    const arr: unknown = raw ? JSON.parse(raw) : [];
    if (Array.isArray(arr)) ids = arr.filter((x): x is string => typeof x === 'string');
  } catch {
    return;
  }
  if (ids.length === 0) return;
  for (const id of ids.slice(0, 6)) {
    const s = state.sessions.find((x) => x.id === id);
    if (s) await openSessionAsync(s);
  }
}

function openHistoryPanel(): void {
  const tab = activeTab();
  if (!tab || !tab.alive || !tab.view) return;

  const list = h('div', { class: 'hist-list' });
  const items = recentHistory(300);
  if (items.length === 0) {
    list.append(h('div', { class: 'tempty' }, '这台设备还没有记录到命令'));
  }
  for (const cmd of items) {
    list.append(
      h('button', {
        class: 'hist-row',
        title: '点击插入到终端',
        onclick: () => {
          handle.close();
          tab.view?.insertText(cmd);
        },
      }, [h('span', { class: 'hist-cmd' }, cmd)]),
    );
  }

  const handle = openModal({
    title: `历史命令 · ${tab.name}`,
    body: list,
    width: 640,
    bodyClass: 'hist-modal-body',
  });
}

/* ---------------- status ---------------- */

function updateStatus(): void {
  const tab = activeTab();
  if (!ui.statusLeft || !ui.statusMid) return;
  if (!tab) {
    ui.statusLeft.textContent = `${state.sessions.length} 个会话`;
    ui.statusMid.textContent = '';
  } else {
    ui.statusLeft.textContent = tab.alive
      ? `${tab.name}  ·  ${tab.subtitle}`
      : `${tab.name}  ·  ${tab.subtitle}  ·  已断开`;
    const { cols, rows } = tab.view?.size() ?? { cols: 0, rows: 0 };
    ui.statusMid.textContent = tab.kind === 'desktop'
      ? `图形桌面 · ${tab.desk?.statusText() ?? '未连接'}`
      : `${cols}×${rows}`;
  }
  // 历史命令只在有连接时出现
  if (ui.statusHistory) {
    ui.statusHistory.classList.toggle('hidden', !(tab && tab.alive && tab.kind === 'term'));
  }
}

const notifiedErrors = new Set<string>();

function updateXferStatus(): void {
  if (!ui.statusRight) return;
  const it = activeItem();
  if (!it) {
    ui.statusRight.classList.remove('active');
    return;
  }
  const pct = it.total > 0 ? Math.min(100, Math.floor((it.done / it.total) * 100)) : 0;
  ui.statusRight.textContent = `${it.direction === 'up' ? '↑ 上传' : '↓ 下载'} ${it.name} ${pct}%`;
  ui.statusRight.classList.add('active');
}

function handleXferItem(it: XferItem): void {
  ingestItem(it);
  notifyTransferChange();
  updateXferStatus();
  tickDropUpload();
  // 拖拽上传的失败在圆环里说明，不再单独弹底部提示
  if (it.status === 'error' && !notifiedErrors.has(it.id) && !isDropJobItem(it.id)) {
    notifiedErrors.add(it.id);
    toast(`传输失败：${it.name}\n${it.error}`, 'error', 9000);
  }
}

/* ---------------- 拖拽上传 ---------------- */

/** 拖进终端的文件直接传到该会话的远程当前目录；进度显示在面板正中的圆环上 */
async function uploadDropped(termId: string, paths: string[]): Promise<void> {
  const tab = t(termId);
  if (!tab || !tab.alive) {
    toast('会话已断开，先点「重连」再把文件拖进来', 'error');
    return;
  }

  const label = paths.length === 1 ? (paths[0].split(/[\\/]/).pop() ?? '文件') : `${paths.length} 项`;
  startDropUpload(termId, paths, label);
  try {
    const res = await api.dropUpload(termId, paths, tab.cwd);
    setDropTarget(res.dir, res.total, res.note);
  } catch (e) {
    failDropUpload(e instanceof Error ? e.message : String(e));
  }
}

/* ---------------- session actions ---------------- */

async function reloadSessions(): Promise<void> {
  state.sessions = await api.listSessions();
  for (const s of state.sessions) s.color = normalizeColor(s.color);
  sidebar.setSessions(state.sessions);
  for (const tab of state.tabs) {
    const s = state.sessions.find((x) => x.id === tab.sessionId);
    if (!s) continue;
    tab.name = s.name;
    tab.subtitle = `${s.user}@${s.host}:${s.port}`;
  }
  renderTabs();
  updateStatus();
}

async function newSession(): Promise<void> {
  const autoColor = !state.settings?.disableAutoColor;
  const input = await sessionDialog(null, state.sessions, { autoColor });
  if (!input) return;
  if (!input.color) input.color = leastUsedColor(state.sessions.map((x) => x.color));
  const saved = await api.saveSession(input);
  await reloadSessions();
  await connectSession(saved);
}

async function editSession(s: SessionView): Promise<void> {
  const input = await sessionDialog(s, state.sessions, { autoColor: !state.settings?.disableAutoColor });
  if (!input) return;
  if (!input.color) input.color = leastUsedColor(state.sessions.map((x) => x.color), s.color);
  await api.saveSession(input);
  await reloadSessions();
}

/** 复制会话：对同一个会话再开一条连接，新开一个终端标签。 */
async function duplicateSession(s: SessionView): Promise<void> {
  await connectSession(s, false, true);
}

/** 另存为：生成一个副本会话并立刻打开编辑框，方便改名称/用户等。 */
async function saveSessionAs(s: SessionView): Promise<void> {
  try {
    const cp = await api.duplicateSession(s.id);
    await reloadSessions();
    const fresh = state.sessions.find((x) => x.id === cp.id) ?? cp;
    await editSession(fresh);
    const saved = state.sessions.find((x) => x.id === cp.id) ?? fresh;
    toast(`已另存为「${saved.name}」`, 'ok');
  } catch (e) {
    toast(String(e), 'error');
  }
}

/** 右键「移动到分组」：只改分组的快捷保存 */
async function moveSession(s: SessionView, group: string): Promise<void> {
  try {
    await api.saveSession({
      id: s.id,
      kind: s.kind,
      name: s.name,
      group,
      host: s.host,
      port: s.port,
      user: s.user,
      auth: s.auth,
      password: '',
      keyPath: s.keyPath,
      keyPass: '',
      color: s.color,
      forwards: s.forwards ?? [],
      vncHost: s.vncHost ?? '',
      vncPort: s.vncPort ?? 0,
      vncPass: '',
      vncAuto: s.vncAuto ?? '',
    } as SessionInput);
    await reloadSessions();
    toast(group ? `已移动到「${group}」` : '已移出分组', 'ok');
  } catch (e) {
    toast(String(e), 'error');
  }
}

async function deleteSession(s: SessionView): Promise<void> {
  const ok = await confirmDialog('删除会话', `确定删除「${s.name}」？`, { danger: true, okText: '删除' });
  if (!ok) return;
  const tab = state.tabs.find((x) => x.sessionId === s.id);
  if (tab) await closeTab(tab.termId);
  await api.deleteSession(s.id);
  await reloadSessions();
}

function openTransferForActive(): void {
  ensureSession((tab) => {
    if (!tab.alive) {
      toast('会话已断开：请先重新连接', 'error');
      return;
    }
    openTransfer(tab.termId, tab.name);
  }, '选择要传输文件的会话，连接后自动打开');
}

async function openForwards(): Promise<void> {
  ensureSession((tab) => {
    const s = state.sessions.find((x) => x.id === tab.sessionId);
    if (!s) return;
    forwardsDialog(tab.termId, s);
  }, '选择要配置端口转发的会话，连接后自动打开');
}

/** 当前没有可用标签时，弹出会话列表让用户挑一个，连上后再执行操作。 */
function ensureSession(action: (tab: Tab) => void, hint: string): void {
  const tab = activeTab();
  if (tab && tab.alive) {
    action(tab);
    return;
  }
  if (state.sessions.length === 0) {
    toast('还没有会话，先新建一个', 'info');
    return;
  }
  openSessionPalette(
    state.sessions,
    (s) => {
      void (async () => {
        await connectSession(s);
        const next = activeTab();
        if (next && next.sessionId === s.id && next.alive) action(next);
      })();
    },
    hint,
  );
}

async function openSettings(): Promise<void> {
  const next = await settingsDialog(state.settings!, (name) => void setTheme(name));
  if (!next) return;
  state.settings = next;
  await api.saveSettings(next);
  applyTheme(next.theme);
  applyChrome();
  for (const tab of state.tabs) {
    tab.view?.applySettings(next);
    tab.view?.setLineNumbers(!next.disableLineNumbers);
  }
}

function applyTheme(name: string): void {
  const t = themeByName(name);
  document.documentElement.dataset.theme = isDarkTheme(t) ? 'dark' : 'light';
  document.documentElement.style.setProperty('--term-bg', String(t.theme.background ?? '#15171c'));
}

async function setTheme(name: string): Promise<void> {
  const cur = state.settings;
  if (!cur) return;
  const next = { ...cur, theme: name };
  state.settings = next;
  applyTheme(name);
  for (const tab of state.tabs) tab.view?.applySettings(next);
  try {
    await api.saveSettings(next);
  } catch (e) {
    toast(`保存设置失败：${String(e)}`, 'error');
  }
}

/* ---------------- AI 面板 / 缩放 ---------------- */

/** 收集当前会话信息、远程目录、选中文本和最近终端输出，作为 AI 的现场上下文。 */
function collectAIContext(tab: Tab): string {
  const s = state.sessions.find((x) => x.id === tab.sessionId);
  const lines = Math.max(0, Math.min(500, state.settings?.aiContextLines ?? 40));
  const tail = lines > 0 ? tab.view?.tailLines(lines) ?? '' : '';
  const selected = tab.view?.selection()?.trim() ?? '';
  const cwd = tab.cwd || tab.view?.currentDir() || '';
  return [
    `会话名称：${tab.name}`,
    `连接地址：${s ? `${s.user}@${s.host}:${s.port}` : tab.subtitle}`,
    `远程当前目录：${cwd || '未知'}`,
    selected ? `当前选中的终端文本：\n${selected}` : '',
    tail ? `最近终端输出：\n${tail}` : '',
  ].filter(Boolean).join('\n\n');
}

/** 这个标签连接的设备标识（user@host:port）：AI 历史、命令历史都按它归档。 */
function aiDeviceOf(tab: Tab): string {
  const s = state.sessions.find((x) => x.id === tab.sessionId);
  if (s && s.host) return `${s.user}@${s.host}:${s.port}`;
  // 临时连接 / 没保存的会话：用标签自己的副标题（同样是 user@host:port），没有就归到「未知设备」
  return tab.subtitle?.trim() || '未知设备';
}

/** AI 输入框上方显示的「当前会话」：备注名 + IP。 */
function aiSessionInfo(tab: Tab): AISessionInfo {
  const s = state.sessions.find((x) => x.id === tab.sessionId);
  const host = (s?.host || '').trim();
  const name = (s?.name || tab.name || '').trim() || host || '未命名会话';
  return {
    name,
    host,
    addr: s ? `${s.user}@${s.host}:${s.port}` : tab.subtitle,
    online: tab.alive,
  };
}

/** Ctrl+Space / 侧边栏 AI 入口：必须有已连接的终端标签。 */
function openAI(): void {
  if (isAIDialogOpen()) return;
  ensureSession((tab) => {
    ensureAI(tab);
    openAIDialog(aiOptions(tab));
  }, '选择要咨询 AI 的会话，连接后自动打开 AI 窗口');
}

let saveTimer = 0;
/** 导入配置成功后旧界面即将刷新：期间禁止延迟保存，避免把旧设置写回去覆盖刚导入的配置 */
let backupReloading = false;

function saveSettingsSoon(): void {
  if (backupReloading) return;
  if (saveTimer) window.clearTimeout(saveTimer);
  saveTimer = window.setTimeout(() => {
    if (state.settings) void api.saveSettings(state.settings).catch(() => undefined);
  }, 600);
}

function applyChrome(): void {
  if (!state.settings) return;
  document.documentElement.style.setProperty('--term-pad', `${state.settings.padding}px`);
  updateZoomLabel();
}

function updateZoomLabel(): void {
  if (ui.statusZoom) ui.statusZoom.textContent = `${state.settings?.fontSize ?? 16}px`;
}

function bindZoom(): void {
  document.addEventListener(
    'wheel',
    (e) => {
      if (!e.ctrlKey || !state.settings) return;
      e.preventDefault();
      const next = Math.max(9, Math.min(28, state.settings.fontSize + (e.deltaY < 0 ? 1 : -1)));
      if (next === state.settings.fontSize) return;
      const settings = { ...state.settings, fontSize: next };
      state.settings = settings;
      for (const tab of state.tabs) tab.view?.applySettings(settings);
      updateZoomLabel();
      saveSettingsSoon();
    },
    { passive: false },
  );
}

/** 收集当前 WebView 的全部本地数据（AI 历史、命令历史、高亮规则、布局等）。 */
function collectLocalStorage(): Record<string, string> {
  const out: Record<string, string> = {};
  for (let i = 0; i < localStorage.length; i++) {
    const key = localStorage.key(i);
    if (!key) continue;
    const value = localStorage.getItem(key);
    if (value !== null) out[key] = value;
  }
  return out;
}

/** 导入配置后把备份里的本地数据整体写回 localStorage。 */
function restoreLocalStorage(data: Record<string, string> | undefined): void {
  if (!data) return;
  localStorage.clear();
  for (const [key, value] of Object.entries(data)) {
    if (typeof value === 'string') localStorage.setItem(key, value);
  }
}

/** 「关于 → 导出配置」：设置备份密码，弹保存对话框导出全部数据到加密文件。 */
function openExportConfigDialog(): void {
  const pw = h('input', {
    class: 'input',
    type: 'password',
    placeholder: '至少 6 个字符',
    autocomplete: 'new-password',
    spellcheck: 'false',
  }) as HTMLInputElement;
  const pw2 = h('input', {
    class: 'input',
    type: 'password',
    placeholder: '再输入一次',
    autocomplete: 'new-password',
    spellcheck: 'false',
  }) as HTMLInputElement;
  const err = h('div', { class: 'hint error' });
  const hint = h(
    'div',
    { class: 'hint' },
    '导出的加密文件包含全部会话（含保存的密码、私钥口令、VNC 密码）、系统与 AI 设置、窗口尺寸、known_hosts，以及 AI 对话历史、命令历史、高亮规则、界面布局等全部本地数据。换电脑后在「导入配置」里输入同一个密码即可还原。密码只用来加密这个文件，EmTerm 不会保存它；忘记后文件无法解开。',
  );
  let busy = false;
  const cancel = h('button', { class: 'btn', onclick: () => handle.close() }, '取消');
  const submit = h('button', { class: 'btn primary' }, '导出…') as HTMLButtonElement;
  const run = async (): Promise<void> => {
    if (busy) return;
    const p1 = pw.value.trim();
    const p2 = pw2.value.trim();
    if (p1.length < 6) {
      err.textContent = '密码至少需要 6 个字符';
      pw.focus();
      return;
    }
    if (p1 !== p2) {
      err.textContent = '两次输入的密码不一致';
      pw2.focus();
      return;
    }
    err.textContent = '';
    busy = true;
    submit.disabled = true;
    try {
      // 把还没落盘的设置先保存进 config.bin，导出的就是当前界面正在用的配置
      if (state.settings) {
        if (saveTimer) {
          window.clearTimeout(saveTimer);
          saveTimer = 0;
        }
        await api.saveSettings(state.settings).catch(() => undefined);
      }
      const res = await api.exportConfig(p1, collectLocalStorage());
      if (res.canceled) {
        busy = false;
        submit.disabled = false;
        return;
      }
      handle.close();
      const kb = Math.max(1, Math.round(res.size / 1024));
      toast(`已导出配置（${res.sessions} 个会话、${res.localKeys} 项本地数据，${kb} KB）：${res.path}`, 'ok', 7000);
      if (res.warnings?.length) toast(`导出提示：${res.warnings.join('；')}`, 'info', 7000);
    } catch (e) {
      err.textContent = String(e);
      busy = false;
      submit.disabled = false;
    }
  };
  submit.addEventListener('click', () => void run());
  const body = h('div', { class: 'about-config-form' }, [
    h('div', { class: 'field' }, [h('label', null, '设置备份密码'), pw]),
    h('div', { class: 'field' }, [h('label', null, '确认密码'), pw2]),
    hint,
    err,
  ]);
  const handle = openModal({ title: '导出配置', body, footer: [cancel, submit], width: 520 });
}

/** 「关于 → 导入配置」：输入备份密码、选 .emcfg 文件，还原全部配置后刷新界面。 */
function openImportConfigDialog(): void {
  const pw = h('input', {
    class: 'input',
    type: 'password',
    placeholder: '导出时设置的密码',
    autocomplete: 'off',
    spellcheck: 'false',
  }) as HTMLInputElement;
  const err = h('div', { class: 'hint error' });
  const hint = h(
    'div',
    { class: 'hint' },
    '选择 .emcfg 配置备份文件并输入导出时设置的密码即可还原。导入会用备份替换本机现有的全部会话和系统设置（含 AI 配置），并写回 AI 对话历史、命令历史、高亮规则等本地数据；完成后界面会自动刷新。',
  );
  let busy = false;
  const cancel = h('button', { class: 'btn', onclick: () => handle.close() }, '取消');
  const submit = h('button', { class: 'btn primary' }, '选择备份文件并导入') as HTMLButtonElement;
  const run = async (): Promise<void> => {
    if (busy) return;
    const p = pw.value.trim();
    if (!p) {
      err.textContent = '请输入备份密码';
      pw.focus();
      return;
    }
    err.textContent = '';
    busy = true;
    submit.disabled = true;
    try {
      const res = await api.importConfig(p);
      if (res.canceled) {
        busy = false;
        submit.disabled = false;
        return;
      }
      handle.close();
      // 先停掉旧界面的延迟保存，再清空并写回 localStorage，随后刷新让各模块重新读取
      backupReloading = true;
      if (saveTimer) {
        window.clearTimeout(saveTimer);
        saveTimer = 0;
      }
      restoreLocalStorage(res.localData);
      const keys = Object.keys(res.localData ?? {}).length;
      toast(`已导入配置：${res.sessions} 个会话、${keys} 项本地数据，界面即将刷新…`, 'ok', 4000);
      if (res.warnings?.length) toast(`导入提示：${res.warnings.join('；')}`, 'info', 6000);
      window.setTimeout(() => window.location.reload(), 1000);
    } catch (e) {
      err.textContent = String(e);
      busy = false;
      submit.disabled = false;
    }
  };
  submit.addEventListener('click', () => void run());
  pw.addEventListener('keydown', (e) => {
    if (e.key === 'Enter') void run();
  });
  const body = h('div', { class: 'about-config-form' }, [
    h('div', { class: 'field' }, [h('label', null, '备份密码'), pw]),
    hint,
    err,
  ]);
  const handle = openModal({ title: '导入配置', body, footer: [cancel, submit], width: 520 });
}

function openAbout(): void {
  const info = state.info;
  const exportBtn = h('button', {
    class: 'btn sm',
    title: '把所有会话、设置和本地数据导出成加密文件（换电脑迁移用）',
    onclick: () => {
      handle.close();
      openExportConfigDialog();
    },
  }, '导出配置');
  const importBtn = h('button', {
    class: 'btn sm',
    title: '导入之前导出的加密配置文件，还原全部数据',
    onclick: () => {
      handle.close();
      openImportConfigDialog();
    },
  }, '导入配置');
  const body = h('div', { class: 'about' }, [
    h('div', { class: 'about-head' }, [
      h('div', { class: 'about-name' }, 'EmTerm'),
      h('div', { class: 'about-actions' }, [exportBtn, importBtn]),
    ]),
    h('div', { class: 'hint' }, `版本 v${info?.version ?? ''} · Go + Wails + xterm.js`),
    h('div', { class: 'kv' }, [h('span', null, '配置文件'), h('code', null, info?.configPath ?? '')]),
    h('div', { class: 'kv' }, [h('span', null, 'known_hosts'), h('code', null, info?.knownHostsPath ?? '')]),
    info?.bootError ? h('div', { class: 'hint error' }, info.bootError) : null,
  ]);
  const close = h('button', { class: 'btn', onclick: () => handle.close() }, '关闭');
  const openDir = h('button', {
    class: 'btn',
    onclick: () => void api.openConfigDir().catch((e) => toast(String(e), 'error')),
  }, '打开配置目录');
  const updateBtn = h('button', {
    class: 'btn primary',
    onclick: () => {
      handle.close();
      openUpdateDialog();
    },
  }, '检查更新');
  const handle = openModal({ title: '关于', body, footer: [openDir, updateBtn, close], width: 520 });
}

/* ---------------- shortcuts ---------------- */

let lastAIShortcutAt = 0;

/** Ctrl+Space 在中文输入法/WebView2 下可能被吞掉：keydown、keyup 双通道 + 节流兜底。 */
function tryAIShortcut(e: KeyboardEvent): boolean {
  const key = e.key || '';
  const isSpace = e.code === 'Space' || key === ' ' || e.keyCode === 32;
  const isK = key.toLowerCase() === 'k';
  if (!e.ctrlKey || (!isSpace && !isK)) return false;
  if (e.type === 'keydown' && e.repeat) return true;
  if (document.querySelector('.overlay, .palette-overlay, .ai-dialog-overlay')) return true;
  const now = Date.now();
  if (now - lastAIShortcutAt < 250) return true;
  lastAIShortcutAt = now;
  openAI();
  return true;
}

function bindShortcuts(): void {
  // 绑在 window 的捕获阶段：xterm 的隐藏 textarea 拿到焦点时也能抢到按键
  window.addEventListener(
    'keydown',
    (e) => {
      const run = (fn: () => void): void => {
        e.preventDefault();
        e.stopPropagation();
        fn();
      };

      if (tryAIShortcut(e)) {
        e.preventDefault();
        e.stopPropagation();
        return;
      }

      // 沉浸式：Esc 直接退出（捕获阶段，终端拿到焦点也能退出）
      if (e.key === 'Escape' && immersiveOn && !modalOpen()) {
        return run(() => toggleImmersive());
      }

      if (e.ctrlKey && e.shiftKey && e.key.toLowerCase() === 't') {
        return run(() => void newSession());
      }
      if (e.ctrlKey && e.shiftKey && e.key.toLowerCase() === 'w') {
        return run(() => {
          if (state.activeId) void closeTab(state.activeId);
        });
      }
      if (e.ctrlKey && e.shiftKey && e.key.toLowerCase() === 'f') {
        return run(() => openTransferForActive());
      }
      if (e.ctrlKey && e.key === ',' && !modalOpen()) {
        return run(() => void openSettings());
      }
      if (e.ctrlKey && e.key === 'Tab' && !modalOpen()) {
        const idx = state.tabs.findIndex((x) => x.termId === state.activeId);
        if (state.tabs.length < 2) return;
        run(() => {
          const next = e.shiftKey
            ? (idx - 1 + state.tabs.length) % state.tabs.length
            : (idx + 1) % state.tabs.length;
          activate(state.tabs[next].termId);
        });
        return;
      }

      // 补全面板：方向键选择、Esc 关闭、Tab / 回车都只补全，绝不直接执行
      const tab = activeTab();
      const tv = tab?.view ?? null;
      const target = e.target as HTMLElement | null;
      const inTerm = tab && target?.closest?.('.term-host');
      if (tv && inTerm && tv.hasSuggestions()) {
        if (e.key === 'ArrowDown') return run(() => tv.moveSuggestion(1));
        if (e.key === 'ArrowUp') return run(() => tv.moveSuggestion(-1));
        if (e.key === 'Escape') return run(() => tv.closeSuggestions());
        if (e.key === 'Tab') return run(() => tv.acceptSuggestion());
        if (e.key === 'Enter') return run(() => tv.acceptSuggestion());
      }

      // 终端里的 Tab 自己处理，绝不让浏览器拿去做焦点切换
      if (e.key === 'Tab' && !e.ctrlKey && !e.altKey && !e.metaKey) {
        if (tv && inTerm) run(() => tv.handleTab());
      }
    },
    true,
  );

  // 终端 / 输入法可能吞掉 window 上的 keydown，再用 keyup 和 document 捕获兜底
  window.addEventListener('keyup', (e) => {
    if (tryAIShortcut(e)) {
      e.preventDefault();
      e.stopPropagation();
    }
  }, true);
  document.addEventListener('keydown', (e) => {
    if (tryAIShortcut(e)) {
      e.preventDefault();
      e.stopPropagation();
    }
  }, true);
}

/* ---------------- bootstrap ---------------- */

async function boot(): Promise<void> {
  // 先决定窗口大小：有记录就用记录，没有就按屏幕分辨率取一个合适的尺寸
  try {
    const hint = await api.windowHint();
    const availW = window.screen.availWidth;
    const availH = window.screen.availHeight;
    const fullScreenHint =
      hint && hint.w >= Math.round(availW * 0.98) && hint.h >= Math.round(availH * 0.98);
    if (hint && hint.w >= 600 && hint.h >= 400 && !fullScreenHint) {
      await api.setWindowSize(hint.w, hint.h);
    } else {
      const w = Math.round(Math.min(1600, Math.max(1024, availW * 0.86)));
      const h = Math.round(Math.min(980, Math.max(660, availH * 0.86)));
      await api.setWindowSize(w, h);
    }
  } catch {
    /* 忽略 */
  }

  state.info = await api.info();
  state.settings = await api.getSettings();
  applyTheme(state.settings.theme);
  applyChrome();
  state.sessions = await api.listSessions();
  for (const s of state.sessions) s.color = normalizeColor(s.color);

  buildLayout();
  sidebar.setSessions(state.sessions);
  sidebar.setActive(activeSessionIds());

  // 文件/目录从资源管理器拖进终端画面 = 直接上传到那台机器的当前目录
  initTerminalDrop({
    resolveDir: (termId) => t(termId)?.cwd ?? '',
    upload: uploadDropped,
    notify: (msg, kind, ms) => toast(msg, kind, ms),
  });

  onEvent<TermDataEvent>('term:data', (p) => {
    t(p.termId)?.view?.write(b64ToBytes(p.data));
  });

  onEvent<AITodoEvent>('ai:todo', (p) => {
    const tab = t(p.termId);
    if (!tab) return;
    const todos = Array.isArray(p.todos) ? p.todos : [];
    tab.todos = todos;
    tab.ai?.setTodos(todos);
    setAIDialogTodos(todos);
  });

  // 后端通知这次 AI 处理已经结束：Todo 里不能再有转圈的步骤
  onEvent<AITodoEvent>('ai:todo-done', (p) => {
    const tab = t(p.termId);
    if (!tab) return;
    tab.ai?.markTodoIdle();
    markAIDialogTodoIdle();
  });

  onEvent<TermExitEvent>('term:exit', (p) => {
    const tab = t(p.termId);
    if (!tab) return;
    markDead(tab);
    tab.tools?.stop();
    renderTabs();
    updateStatus();
    sidebar.setActive(activeSessionIds());

    // exit / logout 属于正常退出：提示一下自动关掉标签，工具面板一起收起
    if (p.normal) {
      tab.view?.writeText('\r\n\x1b[38;5;244m── 会话已退出，正在关闭标签 ──\x1b[0m\r\n');
      window.setTimeout(() => {
        if (state.tabs.some((x) => x.termId === p.termId)) void closeTab(p.termId);
      }, 700);
      return;
    }

    tab.view?.writeText(
      `\r\n\x1b[38;5;244m── 连接已断开${p.reason ? `（${p.reason}）` : ''}，点上方「重连」或右键标签重连 ──\x1b[0m\r\n`,
    );
  });

  onEvent<MonitorEvent>('monitor:data', (p) => {
    t(p.termId)?.tools?.update(p.info);
  });

  onEvent<XferItem[]>('xfer:queue', (list) => {
    ingestQueue(list);
    notifyTransferChange();
    updateXferStatus();
    tickDropUpload();
  });
  onEvent<XferItem>('xfer:item', (it) => handleXferItem(it));
  onEvent<{ direction: string }>('xfer:finished', (p) => {
    activeTransferWindow()?.refresh();
    updateXferStatus();
    if (p?.direction === 'up') finishDropUpload();
  });

  onEvent<{ session: string; rule: string; error: string }>('fwd:error', (p) => {
    toast(`端口转发失败（${p.session}）：${p.error}`, 'error', 7000);
  });

  bindShortcuts();
  bindZoom();

  // 整个窗口失焦时还原输入法，避免影响其他软件
  window.addEventListener('blur', () => {
    if (!state.settings?.disableEnglishInput) {
      void api.setEnglishInput(false).catch(() => undefined);
    }
  });

  const auto = await api.takeAutoConnect();
  if (auto) {
    const s = state.sessions.find((x) => x.id === auto);
    if (s) openSession(s);
  } else if (!state.settings?.disableRestoreTabs) {
    void restoreTabs();
  }

  window.addEventListener('keydown', (e) => {
    if (e.key === 'F11') {
      e.preventDefault();
      toggleImmersive();
    }
  });

  window.addEventListener('resize', () => {
    if (panelAnimating) return; // 面板展开/收起过程中不重排，等动画结束统一 refit
    activeTab()?.view?.refit();
  });

  // 启动后静默检查更新（设置里可关）
  if (!state.settings?.disableUpdateCheck) autoCheckUpdate();

  let winTimer = 0;
  window.addEventListener('resize', () => {
    if (winTimer) window.clearTimeout(winTimer);
    winTimer = window.setTimeout(() => {
      // 工具面板撑开的尺寸不算用户尺寸，关了面板会还原
      if (grownFrom) return;
      void api.saveWindowSize().catch(() => undefined);
    }, 900);
  });

  if (state.info.bootError) {
    toast(`配置加载失败：${state.info.bootError}`, 'error', 12000);
  }
  // 入口处把历次版本散落在各个数据目录里的 AI 历史合并了进来（见 bootstrap.ts）：告诉用户一声
  const imported = (window as unknown as { __emtermImported?: number }).__emtermImported ?? 0;
  if (imported > 0) {
    toast(`已找回 ${imported} 段旧版本的 AI 对话，以后按「连接的设备」自动保存，换版本、改程序名都不会丢`, 'ok', 9000);
  }

  updateStatus();
}

void boot();
