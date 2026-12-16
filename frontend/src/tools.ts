import {
  api,
  type AITodo,
  type Container,
  type FirewallInfo,
  type LogInsight,
  type LogIssue,
  type LogResult,
  type NginxInfo,
  type ProcInfo,
  type ProcResult,
  type Route,
  type RouteEntry,
  type RouteInfo,
  type SysInfo,
} from './api';
import { clear, h } from './dom';
import type { AIPanel } from './ai';
import { confirmDialog, openModal, promptText, toast } from './modal';
import { openNginxEditor, TEMPLATES } from './nginx-editor';

type ViewKey = 'all' | 'ai' | 'cpu' | 'mem' | 'disk' | 'net' | 'docker' | 'nginx' | 'k8s' | 'proc' | 'route' | 'fw' | 'logs' | 'todo';
type GroupKey = 'res' | 'net' | 'services';
type TabId = ViewKey | GroupKey;
type TabGroup = 'top' | GroupKey;

interface ToolTabMeta {
  id: ViewKey;
  label: string;
  group: TabGroup;
}

/** 分组页签的名字 */
const GROUP_LABEL: Record<GroupKey, string> = { res: '资源', net: '网络', services: '服务' };
const GROUP_ORDER: GroupKey[] = ['res', 'net', 'services'];

const TOOL_TABS: ToolTabMeta[] = [
  { id: 'ai', label: 'AI', group: 'top' },
  { id: 'all', label: '综合', group: 'top' },
  { id: 'cpu', label: '处理器', group: 'res' },
  { id: 'mem', label: '内存', group: 'res' },
  { id: 'disk', label: '磁盘', group: 'res' },
  { id: 'net', label: '网络', group: 'res' },
  { id: 'proc', label: '进程', group: 'top' },
  { id: 'docker', label: 'Docker', group: 'services' },
  { id: 'nginx', label: 'Nginx', group: 'services' },
  { id: 'k8s', label: 'K8s', group: 'services' },
  { id: 'route', label: '路由', group: 'net' },
  { id: 'fw', label: '防火墙', group: 'net' },
  { id: 'logs', label: '日志', group: 'top' },
  { id: 'todo', label: 'Todo', group: 'top' },
];

interface ToolLayoutItem {
  id: ViewKey;
  group: TabGroup;
  hidden: boolean;
}

const TOOL_LAYOUT_KEY = 'emterm.tools.layout';

function defaultLayout(): ToolLayoutItem[] {
  return TOOL_TABS.map((t) => ({ id: t.id, group: t.group, hidden: false }));
}

function loadToolLayout(): ToolLayoutItem[] {
  try {
    const raw = localStorage.getItem(TOOL_LAYOUT_KEY);
    if (!raw) return defaultLayout();
    const saved = JSON.parse(raw) as Array<Partial<ToolLayoutItem>>;
    const def = defaultLayout();
    const out: ToolLayoutItem[] = [];
    for (const s of saved) {
      const meta = TOOL_TABS.find((t) => t.id === s.id);
      if (!meta || out.some((x) => x.id === meta.id)) continue;
      const g: TabGroup = s.group === 'top' || s.group === 'res' || s.group === 'net' || s.group === 'services' ? s.group : meta.group;
      out.push({ id: meta.id, group: g, hidden: !!s.hidden });
    }
    // 补上后来新增的页签
    for (const d of def) {
      if (!out.some((x) => x.id === d.id)) out.push(d);
    }
    return out;
  } catch {
    return defaultLayout();
  }
}

/** 日志分类（和后端 app_logs.go 里的 category 对齐） */
const LOG_CATS: Array<[string, string]> = [
  ['service', '服务启停'],
  ['auth', '登录认证'],
  ['app', '报错'],
  ['net', '网络'],
  ['disk', '磁盘'],
  ['oom', '内存OOM'],
  ['firewall', '防火墙'],
  ['pkg', '装包'],
  ['kernel', '内核'],
  ['other', '其它'],
];

function catLabel(cat: string): string {
  const hit = LOG_CATS.find(([k]) => k === cat);
  return hit ? hit[1] : '其它';
}

function fmtBytes(n: number): string {
  if (!n || n < 0) return '0 B';
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  let v = n;
  let i = 0;
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i++;
  }
  return `${v >= 100 ? v.toFixed(0) : v.toFixed(1)} ${units[i]}`;
}

function fmtCount(n: number): string {
  if (!n || n <= 0) return '0';
  if (n >= 1e9) return `${(n / 1e9).toFixed(1)}G`;
  if (n >= 1e6) return `${(n / 1e6).toFixed(1)}M`;
  if (n >= 1e4) return `${(n / 1e3).toFixed(1)}K`;
  return String(Math.round(n));
}

function fmtRate(n: number): string {
  if (!n || n < 0) return '0 B/s';
  return `${fmtBytes(n)}/s`;
}

function fmtBootTime(sec: number): string {
  if (!sec || sec <= 0) return '—';
  const boot = new Date(Date.now() - sec * 1000);
  const p = (n: number): string => String(n).padStart(2, '0');
  return `${boot.getFullYear()}-${p(boot.getMonth() + 1)}-${p(boot.getDate())} ${p(boot.getHours())}:${p(boot.getMinutes())}`;
}

function fmtDuration(sec: number): string {
  if (!sec || sec <= 0) return '—';
  const d = Math.floor(sec / 86400);
  const hh = Math.floor((sec % 86400) / 3600);
  const m = Math.floor((sec % 3600) / 60);
  if (d > 0) return `${d} 天 ${hh} 小时`;
  if (hh > 0) return `${hh} 小时 ${m} 分`;
  return `${m} 分钟`;
}

function usageColor(p: number, accent: string): string {
  if (p >= 90) return 'var(--danger)';
  if (p >= 75) return '#e6c07b';
  return accent;
}

const DOCKER_NET = /^(lo|docker|br-|veth|virbr|vnet|cni|flannel|cali|kube|tunl|dummy)/;

interface SparkPoint {
  l1: number;
  l5: number;
  l15: number;
  user: number;
  sys: number;
}

const SVG_NS = 'http://www.w3.org/2000/svg';
const ACCENT: Record<Exclude<ViewKey, 'all'>, string> = {
  ai: '#a78bfa',
  cpu: '#5b9dff',
  mem: '#e08ad8',
  disk: '#e6c07b',
  net: '#7fd88f',
  docker: '#4aa8ff',
  nginx: '#7fd88f',
  k8s: '#5b9dff',
  proc: '#e6c07b',
  route: '#7fd88f',
  fw: '#f07178',
  logs: '#e6c07b',
  todo: '#a78bfa',
};

const RING_R = 34;
const RING_C = 2 * Math.PI * RING_R;

const ICONS: Record<string, string> = {
  cpu: '<rect x="6.5" y="6.5" width="11" height="11" rx="2"/><path d="M9.5 2.5v2M14.5 2.5v2M9.5 19.5v2M14.5 19.5v2M2.5 9.5h2M2.5 14.5h2M19.5 9.5h2M19.5 14.5h2"/>',
  mem: '<rect x="2.5" y="7" width="19" height="9" rx="2"/><path d="M6.5 16v3M10.5 16v3M14.5 16v3M18.5 16v3M6.5 10.5h11"/>',
  disk: '<rect x="2.5" y="14" width="19" height="6" rx="2"/><path d="M4.5 14 7 5.5h10L19.5 14"/><path d="M6.5 17h.01M10 17h.01"/>',
  net: '<path d="M4.5 12.5a10 10 0 0 1 15 0"/><path d="M7.8 15.8a5.6 5.6 0 0 1 8.4 0"/><circle cx="12" cy="19.5" r="1"/>',
  route: '<circle cx="5" cy="6" r="2"/><circle cx="19" cy="18" r="2"/><path d="M7 6h7a4 4 0 0 1 4 4v4"/><path d="M15 12l3 3 3-3"/>',
  host: '<rect x="3" y="4" width="18" height="7" rx="2"/><rect x="3" y="13" width="18" height="7" rx="2"/><path d="M7 7.5h.01M7 16.5h.01"/>',
  gauge: '<path d="M4 18a8 8 0 1 1 16 0"/><path d="M12 18l4.5-5.5"/><circle cx="12" cy="18" r="1.4"/>',
  temp: '<path d="M10 13.6V5.2a2 2 0 1 1 4 0v8.4a4 4 0 1 1-4 0z"/><path d="M12 9.5v5"/>',
  user: '<circle cx="12" cy="8" r="3.4"/><path d="M5.2 20a6.8 6.8 0 0 1 13.6 0"/>',
  kernel: '<rect x="3.5" y="4" width="17" height="6" rx="1.6"/><rect x="3.5" y="14" width="17" height="6" rx="1.6"/><path d="M7 7h.01M7 17h.01"/>',
  io: '<path d="M2.5 12h4l2.2-5.5 3.1 11 2.2-5.5h7.5"/>',
  proc: '<rect x="4" y="4" width="16" height="16" rx="2"/><path d="M8 9h8M8 13h8M8 17h4"/>',
  search: '<circle cx="10.5" cy="10.5" r="6"/><path d="M15 15l5 5"/>',
  box: '<path d="M20.5 7.8 12 3 3.5 7.8v8.4L12 21l8.5-4.8z"/><path d="M3.5 7.8 12 12.6l8.5-4.8"/><path d="M12 12.6V21"/>',
};

function iconEl(name: string): HTMLElement {
  const span = h('span', { class: 'tcard-ico' });
  span.innerHTML =
    `<svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round">${ICONS[name] ?? ''}</svg>`;
  return span;
}

interface Ring {
  el: HTMLElement;
  arc: SVGCircleElement;
  value: HTMLElement;
  sub: HTMLElement;
}

/** 日志行按级别上色：错误红、告警黄、成功绿、信息蓝、调试灰 */
function renderLogLines(box: HTMLElement, text: string): void {
  const lines = text.split('\n');
  const frag = document.createDocumentFragment();
  for (const line of lines) {
    const lc = line.toLowerCase();
    let cls = 'dl-info';
    if (/\b(error|err|fatal|panic|exception|traceback|fail(ed|ure)?|critical|crit|denied|refused|timeout|timed out)\b/.test(lc)) {
      cls = 'dl-error';
    } else if (/\b(warn|warning|deprecated|retry|slow|degraded|oom)\b/.test(lc)) {
      cls = 'dl-warn';
    } else if (/\b(started|ready|success|succeeded|listening|connected|ok|complete|done|healthy|up)\b/.test(lc)) {
      cls = 'dl-ok';
    } else if (/\b(debug|trace)\b/.test(lc)) {
      cls = 'dl-debug';
    }
    const row = document.createElement('div');
    row.className = `dl-line ${cls}`;
    row.textContent = line || ' ';
    frag.append(row);
  }
  box.replaceChildren(frag);
}

export class ToolsPanel {
  readonly el: HTMLElement;

  private termId: string;
  private started = false;
  private history: SparkPoint[] = [];
  private series: '1' | '5' | '15' = '1';
  private tabButtons: HTMLElement[] = [];
  private message: HTMLElement;
  private label: string;
  private hideDocker = true;
  private last: SysInfo | null = null;
  private rings: Ring[] = [];
  private showUser = true;
  private showSys = true;
  private memArcs: SVGCircleElement[] = [];
  private netHistory: Array<{ rx: number; tx: number }> = [];
  private lfPaths!: HTMLInputElement;
  private lfMin!: HTMLSelectElement;
  private lfTop!: HTMLSelectElement;
  private lfBtn!: HTMLButtonElement;
  private lfRes!: HTMLElement;
  private dockerRes!: HTMLElement;
  private dockerBtn!: HTMLButtonElement;
  private dockerAt = 0;
  private svcRes!: HTMLElement;
  private k8sMsg!: HTMLElement;
  private k8sNodes!: HTMLElement;
  private k8sPods!: HTMLElement;
  private k8sBtn!: HTMLButtonElement;
  private k8sAt = 0;
  private panels: Partial<Record<ViewKey, HTMLElement>> = {};
  private tabBar!: HTMLElement;
  private viewHost!: HTMLElement;
  private layout: ToolLayoutItem[] = loadToolLayout();
  private activeTab: TabId = 'ai';
  private ngxStatus!: HTMLElement;
  private ngxConfigs!: HTMLElement;
  private ngxListen!: HTMLElement;
  private ngxErr!: HTMLElement;
  private ngxBtn!: HTMLButtonElement;
  private ngxAt = 0;
  private logList!: HTMLElement;
  private logCounts!: HTMLElement;
  private logCats!: HTMLElement;
  private logSearch!: HTMLInputElement;
  private logBtn!: HTMLButtonElement;
  private logAt = 0;
  private logHours = 72;
  private logKeyword = '';
  private logCatOn = new Set<string>();
  private logData: LogResult | null = null;
  private logSummary!: HTMLElement;
  private logView: 'groups' | 'timeline' = 'groups';
  private fwRes!: HTMLElement;
  private fwBtn!: HTMLButtonElement;
  private fwPort!: HTMLInputElement;
  private fwProto!: HTMLSelectElement;
  private fwAt = 0;
  private fwLast: FirewallInfo | null = null;
  private fwHideDocker = true;
  private fwRulesBox: HTMLElement | null = null;
  private fwCheckIn!: HTMLInputElement;
  private fwCheckRes!: HTMLElement;
  private fwSearch!: HTMLInputElement;
  private fwPop: HTMLElement | null = null;
  private fwRuleQuery = '';
  private fwRulesOpen = false;
  private fwSummary!: HTMLButtonElement;
  private fwHistory: string[] = [];

  private aiPanel?: AIPanel;
  private todos: AITodo[] = [];
  private todoSummary!: HTMLElement;
  private todoList!: HTMLElement;

  constructor(
    termId: string,
    label: string,
    onClose: () => void,
    ai?: AIPanel,
  ) {
    this.termId = termId;
    this.label = label;
    this.aiPanel = ai;
    this.message = h('div', { class: 'tunsupported' }, '正在采集…');

    this.panels = {
      ai: this.aiPanel ? this.makeView('ai', [this.aiPanel.el]) : undefined,
      all: this.buildAll(label),
      cpu: this.buildCPU(),
      mem: this.buildMem(),
      disk: this.buildDisk(),
      net: this.buildNet(),
      docker: this.makeView('docker', this.dockerCards()),
      nginx: this.makeView('nginx', this.nginxCards()),
      k8s: this.makeView('k8s', this.k8sCards()),
      proc: this.buildProc(),
      route: this.buildRoute(),
      fw: this.buildFw(),
      logs: this.buildLogs(),
      todo: this.buildTodo(),
    };
    this.tabBar = h('div', { class: 'tools-tabs' });
    this.viewHost = h('div', { class: 'tools-content' });

    this.el = h('div', { class: 'tools-pane' }, [
      h('div', { class: 'tools-head' }, [
        h('span', { class: 'tools-title' }, '工具'),
        h('span', { class: 'tools-sub' }, '实时监控'),
        h('div', { class: 'spacer' }),
        h('button', {
          class: 'btn icon',
          title: '立即刷新',
          onclick: () => {
            this.started = false;
            void this.start();
          },
        }, '↻'),
        h('button', {
          class: 'btn icon',
          title: '显示哪些工具 / 拖拽排序',
          onclick: () => this.openToolSettings(),
        }, '⚙'),
        h('button', { class: 'btn icon', title: '关闭工具面板', onclick: onClose }, '✕'),
      ]),
      this.tabBar,
      this.message,
      this.viewHost,
    ]);
    this.message.style.display = 'none';
    this.applyLayout();
  }

  /* ---------- 页签布局：显示 / 隐藏 / 拖拽排序 / 二级提升 ---------- */

  private groupHosts: Record<string, HTMLElement> = {};
  private groupActive: Record<string, ViewKey> = { res: 'cpu', net: 'route', services: 'docker' };

  private isGroup(key: TabId): key is GroupKey {
    return key === 'res' || key === 'net' || key === 'services';
  }

  private applyLayout(): void {
    for (const p of Object.values(this.panels)) p?.remove();
    this.tabBar.replaceChildren();
    this.viewHost.replaceChildren();
    this.tabButtons = [];
    this.groupHosts = {};

    const visible = this.layout.filter((x) => !x.hidden);
    const seq: TabId[] = [];
    const placed = new Set<string>();
    for (const item of visible) {
      if (item.group === 'top') {
        seq.push(item.id);
      } else if (!placed.has(item.group)) {
        placed.add(item.group);
        seq.push(item.group);
      }
    }

    for (const key of seq) {
      const label = this.isGroup(key)
        ? GROUP_LABEL[key]
        : TOOL_TABS.find((t) => t.id === key)?.label ?? key;
      this.tabBar.append(this.tabBtn(key, label));
    }

    if (!seq.includes(this.activeTab)) this.activeTab = seq[0] ?? 'all';

    for (const key of seq) {
      if (this.isGroup(key)) {
        const subs = visible.filter((x) => x.group === key).map((x) => x.id);
        if (!subs.length) continue;
        const cur: ViewKey = subs.includes(this.groupActive[key]) ? this.groupActive[key] : subs[0];
        this.groupActive[key] = cur;

        const host = h('div', { class: 'tools-view svc-group', 'data-view': key });
        const bar = h('div', { class: 'svc-tabs' });
        for (const id of subs) {
          bar.append(h('button', {
            class: `svc-tab${id === cur ? ' active' : ''}`,
            'data-svc': id,
            onclick: () => {
              this.groupActive[key] = id;
              this.switchTab(key);
            },
          }, TOOL_TABS.find((t) => t.id === id)?.label ?? id));
        }
        host.append(bar);
        this.groupHosts[key] = host;
        this.viewHost.append(host);
        const p = this.panels[cur];
        if (p) host.append(p);
      } else {
        const p = this.panels[key as ViewKey];
        if (p) this.viewHost.append(p);
      }
    }

    this.highlightTabs();
    this.activatePanels();
  }

  private tabBtn(id: TabId, label: string): HTMLButtonElement {
    const b = h('button', {
      class: `tools-tab${this.activeTab === id ? ' active' : ''}`,
      'data-tab': id,
      onclick: () => this.switchTab(id),
    }, label) as HTMLButtonElement;
    this.tabButtons.push(b);
    return b;
  }

  private highlightTabs(): void {
    this.tabBar.querySelectorAll('.tools-tab').forEach((b) => {
      b.classList.toggle('active', (b as HTMLElement).dataset.tab === this.activeTab);
    });
  }

  private activatePanels(): void {
    for (const [id, el] of Object.entries(this.panels)) {
      if (!el) continue;
      const group = this.layout.find((x) => x.id === id)?.group ?? 'top';
      const on = group === 'top'
        ? this.activeTab === (id as TabId)
        : this.activeTab === group && this.groupActive[group] === (id as ViewKey);
      el.classList.toggle('active', on);
    }
    for (const g of GROUP_ORDER) {
      this.groupHosts[g]?.classList.toggle('active', this.activeTab === g);
    }
  }

  private switchTab(key: TabId): void {
    this.activeTab = key;
    this.highlightTabs();
    if (this.isGroup(key)) {
      const host = this.groupHosts[key];
      const cur = this.groupActive[key];
      if (host) {
        host.querySelectorAll('.svc-tab').forEach((b) => {
          b.classList.toggle('active', (b as HTMLElement).dataset.svc === cur);
        });
        const p = this.panels[cur];
        if (p) {
          for (const x of Object.values(this.panels)) {
            if (x && x !== p && x.parentElement === host) x.remove();
          }
          if (p.parentElement !== host) host.append(p);
        }
      }
    }
    this.activatePanels();
    const id: ViewKey = this.isGroup(key) ? this.groupActive[key] : key;
    if (id === 'docker' && Date.now() - this.dockerAt > 15000) void this.loadDocker();
    if (id === 'nginx' && Date.now() - this.ngxAt > 15000) void this.loadNginx();
    if (id === 'k8s' && Date.now() - this.k8sAt > 15000) void this.loadK8s();
    if (id === 'fw' && Date.now() - this.fwAt > 5000) void this.loadFw();
    if (id === 'proc') void this.loadProc();
    if (id === 'route') void this.loadRoute();
    if (id === 'logs' && Date.now() - this.logAt > 5000) void this.loadLogs();
  }

  /** Ctrl+Space / 侧边栏入口：切到 AI 页并聚焦输入框 */
  focusAI(): void {
    if (!this.aiPanel) return;
    let item = this.layout.find((x) => x.id === 'ai');
    if (!item) {
      item = { id: 'ai', group: 'top', hidden: false };
      this.layout.unshift(item);
      this.persistLayout();
      this.applyLayout();
    } else if (item.hidden) {
      item.hidden = false;
      this.persistLayout();
      this.applyLayout();
    }
    this.switchTab('ai');
    this.aiPanel.focus();
  }

  /** 工具显示 / 排序设置 */
  private openToolSettings(): void {
    const zones: Array<{ key: TabGroup; label: string }> = [
      { key: 'top', label: '一级页签' },
      { key: 'res', label: '「资源」分组' },
      { key: 'net', label: '「网络」分组' },
      { key: 'services', label: '「服务」分组' },
    ];
    const lists: Record<string, HTMLElement> = {};
    for (const z of zones) lists[z.key] = h('div', { class: 'tl-list', 'data-zone': z.key });

    const groupText: Record<TabGroup, string> = { top: '一级', res: '资源', net: '网络', services: '服务' };

    const render = (): void => {
      for (const z of zones) lists[z.key].replaceChildren();
      for (const item of this.layout) {
        const meta = TOOL_TABS.find((t) => t.id === item.id);
        const cb = h('input', { type: 'checkbox' }) as HTMLInputElement;
        cb.checked = !item.hidden;
        const shift = (delta: number): void => {
          const same = this.layout.filter((x) => x.group === item.group);
          const at = same.indexOf(item);
          const swap = same[at + delta];
          if (!swap) return;
          const i = this.layout.indexOf(item);
          const j = this.layout.indexOf(swap);
          this.layout[i] = swap;
          this.layout[j] = item;
          this.persistLayout();
          render();
        };
        const sel = h('select', { class: 'tl-group' }) as HTMLSelectElement;
        for (const z of zones) {
          const opt = h('option', { value: z.key }, groupText[z.key]);
          if (item.group === z.key) opt.selected = true;
          sel.append(opt);
        }
        sel.addEventListener('change', () => {
          item.group = sel.value as TabGroup;
          this.persistLayout();
          render();
        });

        const row = h('div', {
          class: `tl-row${item.hidden ? ' off' : ''}`,
          draggable: 'true',
          'data-id': item.id,
        }, [
          h('span', { class: 'tl-grip' }, '⋮⋮'),
          cb,
          h('span', { class: 'tl-name' }, meta?.label ?? item.id),
          sel,
          h('button', { class: 'tl-mv', title: '上移', onclick: (e: Event) => { e.stopPropagation(); shift(-1); } }, '↑'),
          h('button', { class: 'tl-mv', title: '下移', onclick: (e: Event) => { e.stopPropagation(); shift(1); } }, '↓'),
        ]);
        cb.addEventListener('change', () => {
          item.hidden = !cb.checked;
          row.classList.toggle('off', item.hidden);
          this.persistLayout();
        });
        row.addEventListener('dragstart', (e) => {
          (e as DragEvent).dataTransfer?.setData('text/plain', item.id);
          row.classList.add('dragging');
        });
        row.addEventListener('dragend', () => row.classList.remove('dragging'));
        lists[item.group].append(row);
      }
      for (const z of zones) {
        if (!lists[z.key].childElementCount) {
          lists[z.key].append(h('div', { class: 'tl-empty' }, z.key === 'top' ? '拖到这里＝一级页签' : `拖到这里＝放进「${groupText[z.key]}」`));
        }
      }
    };

    const zoneDrop = (zone: HTMLElement, group: TabGroup): void => {
      zone.addEventListener('dragover', (e) => {
        e.preventDefault();
        zone.classList.add('drag-over');
      });
      zone.addEventListener('dragleave', () => zone.classList.remove('drag-over'));
      zone.addEventListener('drop', (e) => {
        e.preventDefault();
        zone.classList.remove('drag-over');
        const id = (e as DragEvent).dataTransfer?.getData('text/plain') as ViewKey | undefined;
        if (!id) return;
        const item = this.layout.find((x) => x.id === id);
        if (!item) return;
        item.group = group;
        const target = (e.target as HTMLElement).closest('.tl-row') as HTMLElement | null;
        const from = this.layout.indexOf(item);
        this.layout.splice(from, 1);
        if (target && target.dataset.id !== id) {
          const idx = this.layout.findIndex((x) => x.id === target.dataset.id);
          this.layout.splice(idx < 0 ? this.layout.length : idx, 0, item);
        } else {
          const lastIdx = this.layout.map((x, i) => ({ x, i })).filter((y) => y.x.group === group).pop();
          this.layout.splice(lastIdx ? lastIdx.i + 1 : this.layout.length, 0, item);
        }
        this.persistLayout();
        render();
      });
    };

    const body = h('div', { class: 'tl' }, [
      h('div', { class: 'tl-hint' }, '取消勾选＝不显示；拖动整行或用 ↑↓ 调顺序；右边下拉可以把工具放到一级，或收进「资源 / 网络 / 服务」分组'),
      ...zones.map((z) => h('div', null, [h('div', { class: 'tl-zone-title' }, z.label), lists[z.key]])),
    ]);
    for (const z of zones) zoneDrop(lists[z.key], z.key);
    render();

    const reset = h('button', {
      class: 'btn',
      onclick: () => {
        this.layout = defaultLayout();
        this.persistLayout();
        render();
      },
    }, '恢复默认');
    const done = h('button', {
      class: 'btn primary',
      onclick: () => {
        m.close();
        this.applyLayout();
      },
    }, '完成');
    const m = openModal({
      title: '工具显示与排序',
      body,
      footer: [reset, done],
      width: 560,
      onClose: () => this.applyLayout(),
    });
  }

  private persistLayout(): void {
    try {
      localStorage.setItem(TOOL_LAYOUT_KEY, JSON.stringify(this.layout));
    } catch {
      /* ignore */
    }
  }

  /* ---------- 视图构建 ---------- */

  private makeView(key: ViewKey, children: HTMLElement[]): HTMLElement {
    return h('div', { class: 'tools-view', 'data-view': key }, children);
  }

  private head(text: string, ref?: string, icon?: string): HTMLElement {
    return h('div', { class: 'tcard-head' }, [
      h('span', { class: 'tcard-title' }, [icon ? iconEl(icon) : null, h('span', null, text)]),
      ref ? h('span', { class: 'tv-big', 'data-ref': ref }, '—') : null,
    ]);
  }

  private bar(ref: string): HTMLElement {
    return h('div', { class: 'tbar', 'data-ref': ref }, [h('div', { class: 'tfill' })]);
  }

  private sub(ref: string, text = ''): HTMLElement {
    return h('div', { class: 'tv-sub', 'data-ref': ref }, text);
  }

  private ring(title: string, color: string): Ring {
    const svg = document.createElementNS(SVG_NS, 'svg');
    svg.setAttribute('viewBox', '0 0 80 80');
    svg.setAttribute('class', 'ring-svg');

    const bgCircle = document.createElementNS(SVG_NS, 'circle');
    bgCircle.setAttribute('cx', '40');
    bgCircle.setAttribute('cy', '40');
    bgCircle.setAttribute('r', String(RING_R));
    bgCircle.setAttribute('class', 'ring-bg');

    const arc = document.createElementNS(SVG_NS, 'circle');
    arc.setAttribute('cx', '40');
    arc.setAttribute('cy', '40');
    arc.setAttribute('r', String(RING_R));
    arc.setAttribute('class', 'ring-arc');
    arc.setAttribute('stroke', color);
    arc.setAttribute('stroke-dasharray', String(RING_C));
    arc.setAttribute('stroke-dashoffset', String(RING_C));
    arc.setAttribute('transform', 'rotate(-90 40 40)');
    svg.append(bgCircle, arc);

    const value = h('div', { class: 'ring-val' }, '—');
    const sub = h('div', { class: 'ring-sub' }, '');
    const el = h('div', { class: 'ring-item' }, [
      h('div', { class: 'ring-wrap' }, [svg, value]),
      h('div', { class: 'ring-title' }, title),
      sub,
    ]);
    return { el, arc, value, sub };
  }

  private setRing(r: Ring, pct: number, value: string, title: string, sub: string): void {
    const p = Math.max(0, Math.min(100, Number.isFinite(pct) ? pct : 0));
    r.arc.setAttribute('stroke-dashoffset', String(RING_C * (1 - p / 100)));
    r.value.textContent = value;
    const t = r.el.querySelector('.ring-title');
    if (t) t.textContent = title;
    r.sub.textContent = sub;
  }

  /** 右侧最末尾的 Todo 面板：展示 AI 归纳的任务步骤和每一步成功/失败。 */
  setTodos(todos: AITodo[]): void {
    this.todos = Array.isArray(todos) ? todos.slice() : [];
    this.renderTodos();
  }

  private buildTodo(): HTMLElement {
    this.todoSummary = h('div', { class: 'todo-summary' }, '等待 AI 归纳任务步骤');
    this.todoList = h('div', { class: 'todo-list' });
    const view = this.makeView('todo', [
      h('section', { class: 'tcard full todo-card' }, [
        h('div', { class: 'tcard-head' }, [
          h('span', { class: 'tcard-title' }, [h('span', null, '任务 Todo')]),
          this.todoSummary,
        ]),
        h('div', { class: 'todo-hint' }, 'AI 会把全部任务和问题归纳成步骤列在这里，每一步的进行中、成功或失败会实时更新。'),
        this.todoList,
      ]),
    ]);
    this.renderTodos();
    return view;
  }

  private renderTodos(): void {
    if (!this.todoList) return;
    clear(this.todoList);
    const todos = this.todos;
    const counts = { done: 0, failed: 0, doing: 0, pending: 0 } as Record<string, number>;
    for (const t of todos) {
      const st = ['done', 'failed', 'doing'].includes(t.status) ? t.status : 'pending';
      counts[st] = (counts[st] ?? 0) + 1;
    }
    this.todoSummary.textContent = todos.length
      ? `共 ${todos.length} 步 · 成功 ${counts.done} · 进行中 ${counts.doing} · 待处理 ${counts.pending} · 失败 ${counts.failed}`
      : '等待 AI 归纳任务步骤';
    if (!todos.length) {
      this.todoList.append(h('div', { class: 'todo-empty' }, '还没有 Todo。在 AI 页签里说明要安装、配置或排查的问题，AI 会拆成步骤并同步到这里。'));
      return;
    }
    const icons: Record<string, string> = { pending: '○', doing: '◐', done: '✓', failed: '✕' };
    const labels: Record<string, string> = { pending: '待处理', doing: '进行中', done: '成功', failed: '失败' };
    todos.forEach((t, i) => {
      const st = ['done', 'failed', 'doing'].includes(t.status) ? t.status : 'pending';
      this.todoList.append(h('div', { class: `todo-row ${st}`, 'data-status': st }, [
        h('span', { class: 'todo-step' }, String(i + 1)),
        h('span', { class: 'todo-icon' }, icons[st] ?? '○'),
        h('div', { class: 'todo-main' }, [
          h('div', { class: 'todo-text' }, t.text),
          h('div', { class: 'todo-state' }, labels[st] ?? st),
        ]),
      ]));
    });
  }

  private buildAll(label: string): HTMLElement {
    const ringCpu = this.ring(`CPU · —`, ACCENT.cpu);
    const ringMem = this.ring(`内存 · —`, ACCENT.mem);
    const ringDisk = this.ring(`磁盘 · —`, ACCENT.disk);
    this.rings = [ringCpu, ringMem, ringDisk];

    return this.makeView('all', [
      h('section', { class: 'tcard full host-card' }, [
        h('div', { class: 'th-top' }, [
          h('div', { class: 'th-main' }, [
            h('div', { class: 'th-row' }, [
              h('span', { class: 'th-name', 'data-ref': 'hostLabel' }, label),
              h('span', { class: 'th-chip', 'data-ref': 'hostIp' }, ''),
            ]),
            h('div', { class: 'th-meta', 'data-ref': 'hostMeta' }, '读取中…'),
          ]),
          h('div', { class: 'th-times' }, [
            h('div', { class: 'th-time-item' }, [
              h('span', { class: 'th-time-k' }, '启动'),
              h('span', { class: 'th-time-v', 'data-ref': 'bootAt' }, '—'),
            ]),
            h('div', { class: 'th-time-item' }, [
              h('span', { class: 'th-time-k' }, '已运行'),
              h('span', { class: 'th-time-v', 'data-ref': 'uptimeAgo' }, '—'),
            ]),
          ]),
        ]),
        h('div', { class: 'rings' }, [ringCpu.el, ringMem.el, ringDisk.el]),
      ]),

      h('div', { class: 'tgrid' }, [
        h('section', { class: 'tcard cpu' }, [
          this.head('CPU', 'cpuPct', 'cpu'),
          this.bar('cpuBar'),
          this.sub('cpuSub', 'User — · Sys —'),
        ]),
        h('section', { class: 'tcard mem' }, [
          this.head('内存', 'memPct', 'mem'),
          this.bar('memBar'),
          this.sub('memSub'),
        ]),
        h('section', { class: 'tcard disk' }, [
          this.head('磁盘', 'diskPct', 'disk'),
          this.bar('diskBar'),
          this.sub('diskSub'),
        ]),
        h('section', { class: 'tcard net' }, [
          this.head('网络', undefined, 'net'),
          h('div', { class: 'tn-rates card' }, [
            h('span', { class: 'tn-rate down', 'data-ref': 'netRx' }, '↓ —'),
            h('span', { class: 'tn-rate up', 'data-ref': 'netTx' }, '↑ —'),
          ]),
          this.sub('netGw'),
        ]),
      ]),

      h('section', { class: 'tcard full cpu' }, [
        h('div', { class: 'tcard-head' }, [
          h('span', { class: 'tcard-title' }, [iconEl('cpu'), h('span', null, 'CPU 负载趋势')]),
          h('div', { class: 'spacer' }),
          ...this.seriesBtns(),
        ]),
        h('div', { class: 'tload' }, [
          h('span', { class: 'tl-value', 'data-ref': 'loadCur' }, '0.00'),
          h('div', { class: 'tspark', 'data-ref': 'spark' }),
        ]),
      ]),

      h('section', { class: 'tcard full disk' }, [
        h('div', { class: 'tcard-head' }, [
          h('span', { class: 'tcard-title' }, [iconEl('disk'), h('span', null, '磁盘分区')]),
        ]),
        h('div', { class: 'tlist', 'data-ref': 'parts' }),
      ]),

      h('section', { class: 'tcard full net' }, [
        h('div', { class: 'tcard-head' }, [
          h('span', { class: 'tcard-title' }, [iconEl('net'), h('span', null, '网络接口')]),
          h('div', { class: 'spacer' }),
          this.dockerToggle(),
        ]),
        h('div', { class: 'tlist', 'data-ref': 'net' }),
      ]),

      h('section', { class: 'tcard full net' }, [
        h('div', { class: 'tcard-head' }, [
          h('span', { class: 'tcard-title' }, [iconEl('route'), h('span', null, '路由表')]),
        ]),
        this.sub('routeHint'),
        h('div', { class: 'tlist', 'data-ref': 'routes' }),
      ]),
    ]);
  }

  private dockerToggle(): HTMLElement {
    const box = h('input', { type: 'checkbox' }) as HTMLInputElement;
    box.checked = this.hideDocker;
    box.addEventListener('change', () => {
      this.hideDocker = box.checked;
      if (this.last) {
        this.renderNet(this.last);
        this.renderRoutes(this.last);
      }
    });
    return h('label', { class: 'tchk', title: '隐藏 docker0 / br-* / veth* 等容器虚拟网卡' }, [
      box,
      h('span', null, '隐藏 docker 网络'),
    ]);
  }

  private buildCPU(): HTMLElement {
    return this.makeView('cpu', [
      h('div', { class: 'stat-grid' }, [
        this.statCard('总负载', 'cpuPct', 'cpu', 'coreSub', '核心数 —'),
        this.statCard('负载均值 (1M)', 'loadCur', 'gauge', 'loadSub', '5m — · 15m —'),
        this.statCard('CPU 温度', 'cpuTemp', 'temp', '', '温度传感器'),
        this.statCard('用户态 (USER)', 'userPct', 'user', '', '用户进程'),
        this.statCard('内核态 (SYS)', 'sysPct', 'kernel', '', '系统调用/中断'),
        this.statCard('IO 等待', 'ioPct', 'io', '', '磁盘等待'),
      ]),
      h('section', { class: 'tcard full cpu' }, [
        h('div', { class: 'tcard-head' }, [
          h('span', { class: 'tcard-title' }, [iconEl('cpu'), h('span', null, '负载历史')]),
          h('div', { class: 'spacer' }),
          ...this.seriesBtns(),
          this.legendBtn('sys', 'Sys', ACCENT.mem),
          this.legendBtn('user', 'User', ACCENT.cpu),
        ]),
        h('div', { class: 'tload' }, [h('div', { class: 'tspark tall', 'data-ref': 'cpuchart' })]),
      ]),
      h('section', { class: 'tcard full cpu' }, [
        h('div', { class: 'tcard-head' }, [
          h('span', { class: 'tcard-title' }, [iconEl('cpu'), h('span', null, '核心详情')]),
        ]),
        h('div', { class: 'core-grid', 'data-ref': 'cores' }),
      ]),
      h('section', { class: 'tcard full cpu' }, [
        h('div', { class: 'tcard-head' }, [
          h('span', { class: 'tcard-title' }, [iconEl('proc'), h('span', null, '进程 CPU 占用排行')]),
          h('div', { class: 'spacer' }),
          h('span', { class: 'tv-sub', 'data-ref': 'procHint' }, ''),
        ]),
        h('div', { class: 'proc-list', 'data-ref': 'procs' }),
      ]),
    ]);
  }

  private statCard(title: string, ref: string, icon: string, subRef: string, subText: string): HTMLElement {
    return h('section', { class: 'scard' }, [
      h('div', { class: 'scard-head' }, [iconEl(icon), h('span', null, title)]),
      h('div', { class: 'scard-val', 'data-ref': ref }, '—'),
      subRef
        ? h('div', { class: 'scard-sub', 'data-ref': subRef }, subText)
        : h('div', { class: 'scard-sub' }, subText),
    ]);
  }

  private legendBtn(key: 'user' | 'sys', text: string, color: string): HTMLElement {
    const on = key === 'user' ? this.showUser : this.showSys;
    return h('button', {
      class: `legend-btn${on ? ' on' : ''}`,
      'data-legend': key,
      onclick: () => {
        if (key === 'user') this.showUser = !this.showUser;
        else this.showSys = !this.showSys;
        this.el.querySelectorAll('.legend-btn').forEach((b) => {
          const k = (b as HTMLElement).dataset.legend;
          b.classList.toggle('on', k === 'user' ? this.showUser : this.showSys);
        });
        this.drawSparks();
      },
    }, [h('span', { class: 'legend-dot', style: `background:${color}` }), h('span', null, text)]);
  }

  private buildMem(): HTMLElement {
    const donut = document.createElementNS(SVG_NS, 'svg');
    donut.setAttribute('viewBox', '0 0 140 140');
    donut.setAttribute('class', 'mem-donut');
    const R = 54;
    const C = 2 * Math.PI * R;
    const mkArc = (color: string): SVGCircleElement => {
      const c = document.createElementNS(SVG_NS, 'circle');
      c.setAttribute('cx', '70');
      c.setAttribute('cy', '70');
      c.setAttribute('r', String(R));
      c.setAttribute('fill', 'none');
      c.setAttribute('stroke', color);
      c.setAttribute('stroke-width', '15');
      c.setAttribute('stroke-dasharray', `0 ${C}`);
      c.setAttribute('stroke-dashoffset', '0');
      c.setAttribute('transform', 'rotate(-90 70 70)');
      donut.append(c);
      return c;
    };
    const base = document.createElementNS(SVG_NS, 'circle');
    base.setAttribute('cx', '70');
    base.setAttribute('cy', '70');
    base.setAttribute('r', String(R));
    base.setAttribute('fill', 'none');
    base.setAttribute('stroke', 'var(--bg-3)');
    base.setAttribute('stroke-width', '15');
    donut.append(base);
    this.memArcs = [mkArc(ACCENT.mem), mkArc(ACCENT.disk), mkArc('#3a4150')];

    const memRow = (label: string, ref: string, color: string): HTMLElement =>
      h('div', { class: 'mem-line' }, [
        h('div', { class: 'mem-line-top' }, [
          h('span', { class: 'mem-dot', style: `background:${color}` }),
          h('span', { class: 'mem-line-k' }, label),
          h('span', { class: 'mem-line-v', 'data-ref': ref }, '—'),
        ]),
        h('div', { class: 'mem-line-bar' }, [
          h('div', { class: 'mem-line-fill', 'data-ref': `${ref}Bar`, style: `background:${color}` }),
        ]),
      ]);

    return this.makeView('mem', [
      h('section', { class: 'tcard full mem' }, [
        h('div', { class: 'mem-donut-wrap' }, [
          donut,
          h('div', { class: 'mem-donut-center' }, [
            h('b', { 'data-ref': 'memPct' }, '—'),
            h('span', { 'data-ref': 'memDonutSub' }, '— / —'),
          ]),
        ]),
        h('div', { class: 'mem-two' }, [
          h('div', { class: 'mem-box ok' }, [
            h('div', { class: 'mb-k' }, '可用内存'),
            h('div', { class: 'mb-v', 'data-ref': 'memAvailV' }, '—'),
            h('div', { class: 'mb-s' }, '应用可立即使用'),
          ]),
          h('div', { class: 'mem-box bad' }, [
            h('div', { class: 'mb-k' }, '已用内存'),
            h('div', { class: 'mb-v', 'data-ref': 'memUsedV' }, '—'),
            h('div', { class: 'mb-s' }, '总计 - 可用'),
          ]),
        ]),
        h('div', { class: 'mem-lines' }, [
          memRow('页面缓存 (Cached)', 'memCachedV', ACCENT.disk),
          memRow('缓冲区 (Buffers)', 'memBuffersV', ACCENT.mem),
          memRow('空闲内存 (Free)', 'memFreeV', '#6b7480'),
        ]),
        h('div', { class: 'swap-card' }, [
          h('div', { class: 'swap-head' }, [
            iconEl('mem'),
            h('span', null, 'Swap 交换分区'),
            h('div', { class: 'spacer' }),
            h('span', { class: 'swap-pct', 'data-ref': 'swapPct' }, '—'),
          ]),
          this.bar('swapBar'),
          h('div', { class: 'tv-sub', 'data-ref': 'swapSub' }, '—'),
        ]),
      ]),
      h('section', { class: 'tcard full mem' }, [
        h('div', { class: 'tcard-head' }, [
          h('span', { class: 'tcard-title' }, [iconEl('proc'), h('span', null, '内存占用排行')]),
          h('div', { class: 'spacer' }),
          h('span', { class: 'tv-sub', 'data-ref': 'memProcHint' }, ''),
        ]),
        h('div', { class: 'proc-list', 'data-ref': 'memprocs' }),
      ]),
    ]);
  }

  private buildDisk(): HTMLElement {
    this.lfPaths = h('input', { class: 'input', spellcheck: 'false' }) as HTMLInputElement;
    this.lfPaths.value = '/home /var /opt';

    this.lfMin = h('select', { class: 'input' }, [
      h('option', { value: '100' }, '≥ 100MB'),
      h('option', { value: '500' }, '≥ 500MB'),
      h('option', { value: '1024' }, '≥ 1GB'),
      h('option', { value: '5120' }, '≥ 5GB'),
    ]) as HTMLSelectElement;

    this.lfTop = h('select', { class: 'input' }, [
      h('option', { value: '20' }, 'Top 20'),
      h('option', { value: '50' }, 'Top 50'),
      h('option', { value: '100' }, 'Top 100'),
    ]) as HTMLSelectElement;

    this.lfBtn = h('button', { class: 'btn primary', onclick: () => void this.scanLarge() }, '扫描大文件');
    this.lfRes = h('div', { class: 'lf-results' }, [
      h('div', { class: 'tempty' }, '点击「扫描大文件」按钮开始分析'),
    ]);

    return this.makeView('disk', [
      h('section', { class: 'tcard full disk' }, [
        h('div', { class: 'tcard-head' }, [
          h('span', { class: 'tcard-title' }, [iconEl('disk'), h('span', null, '磁盘分区')]),
        ]),
        h('div', { class: 'disk-list', 'data-ref': 'diskcards' }),
      ]),
      h('section', { class: 'tcard full disk' }, [
        h('div', { class: 'tcard-head' }, [
          h('span', { class: 'tcard-title' }, [iconEl('search'), h('span', null, '大文件分析')]),
          h('div', { class: 'spacer' }),
          this.lfBtn,
        ]),
        h('div', { class: 'lf-label' }, '搜索路径（空格分隔多个目录）'),
        this.lfPaths,
        h('div', { class: 'lf-row' }, [
          h('div', { class: 'lf-col' }, [h('div', { class: 'lf-label' }, '最小大小'), this.lfMin]),
          h('div', { class: 'lf-col' }, [h('div', { class: 'lf-label' }, '显示数量'), this.lfTop]),
        ]),
        this.lfRes,
      ]),
    ]);
  }

  private buildNet(): HTMLElement {
    return this.makeView('net', [
      h('div', { class: 'stat-grid' }, [
        this.statCard('总连接数', 'connTotal', 'net', 'connSub', ''),
        this.statCard('TCP 连接', 'connEstab', 'net', 'connTcpSub', ''),
        this.statCard('文件句柄', 'fdUsed', 'proc', 'fdSub', ''),
      ].slice(0, 3)),
      h('section', { class: 'tcard full net' }, [
        h('div', { class: 'tcard-head' }, [
          h('span', { class: 'tcard-title' }, [iconEl('net'), h('span', null, '流量监控')]),
          h('div', { class: 'spacer' }),
          h('span', { class: 'tn-rates' }, [
            h('span', { class: 'tn-rate down', 'data-ref': 'trafficRx' }, '↓ —'),
            h('span', { class: 'tn-rate up', 'data-ref': 'trafficTx' }, '↑ —'),
          ]),
        ]),
        h('div', { class: 'tspark tall', 'data-ref': 'netchart' }),
      ]),
      h('section', { class: 'tcard full net' }, [
        h('div', { class: 'tcard-head' }, [
          h('span', { class: 'tcard-title' }, [iconEl('net'), h('span', null, '监听端口')]),
          h('span', { class: 'lp-count', 'data-ref': 'lpCount' }, '0'),
        ]),
        h('div', { class: 'lp-list', 'data-ref': 'ports' }),
      ]),
      h('section', { class: 'tcard full net' }, [
        h('div', { class: 'tcard-head' }, [
          h('span', { class: 'tcard-title' }, [iconEl('net'), h('span', null, '网络接口')]),
          h('div', { class: 'spacer' }),
          this.dockerToggle(),
        ]),
        h('div', { class: 'tlist', 'data-ref': 'net' }),
      ]),
      h('section', { class: 'tcard full net' }, [
        h('div', { class: 'tcard-head' }, [
          h('span', { class: 'tcard-title' }, [iconEl('route'), h('span', null, '路由表')]),
        ]),
        this.sub('routeHint'),
        h('div', { class: 'tlist', 'data-ref': 'routes' }),
      ]),
    ]);
  }

  private seriesBtns(): HTMLElement[] {
    const make = (key: '1' | '5' | '15', text: string): HTMLElement =>
      h('button', {
        class: `tl-tab${this.series === key ? ' active' : ''}`,
        'data-series': key,
        onclick: () => {
          this.series = key;
          this.el.querySelectorAll('.tl-tab').forEach((b) => {
            b.classList.toggle('active', (b as HTMLElement).dataset.series === key);
          });
          this.drawSparks();
        },
      }, text);
    return [make('1', '1 分钟'), make('5', '5 分钟'), make('15', '15 分钟')];
  }

  /* ---------- 交互 ---------- */

  async loadK8s(): Promise<void> {
    this.k8sAt = Date.now();
    this.k8sBtn.disabled = true;
    clear(this.k8sMsg);
    this.k8sMsg.append('正在读取集群…');
    try {
      const info = await api.k8sOverview(this.termId);
      clear(this.k8sMsg);
      if (!info.available) {
        this.k8sMsg.append(info.message || '这台主机上没有 kubectl / k3s');
        this.setText('k8sNodeCount', '0');
        this.setText('k8sPodCount', '0');
        return;
      }
      this.k8sMsg.style.display = info.message ? '' : 'none';
      if (info.message) this.k8sMsg.append(info.message);

      clear(this.k8sNodes);
      const nodes = info.nodes ?? [];
      this.setText('k8sNodeCount', String(nodes.length));
      for (const n of nodes) {
        const ready = n.status === 'Ready';
        this.k8sNodes.append(
          h('div', { class: 'k8s-row' }, [
            h('span', { class: `dc-dot${ready ? ' on' : ''}` }),
            h('span', { class: 'k8s-name' }, n.name),
            h('span', { class: 'k8s-badge' }, n.roles || 'node'),
            h('span', { class: 'k8s-ver' }, n.version || ''),
            h('span', { class: 'k8s-ip' }, n.ip || ''),
          ]),
        );
      }

      clear(this.k8sPods);
      const pods = info.pods ?? [];
      this.setText('k8sPodCount', String(pods.length));
      for (const p of pods.slice(0, 120)) {
        const running = p.status === 'Running' || p.status === 'Completed';
        this.k8sPods.append(
          h('div', { class: 'k8s-pod-row' }, [
            h('span', { class: `dc-dot${running ? ' on' : ''}` }),
            h('span', { class: 'k8s-ns' }, p.namespace),
            h('span', { class: 'k8s-pod' }, p.name),
            h('span', { class: 'k8s-ready' }, p.ready),
            h('span', { class: 'k8s-status' }, p.status),
            h('span', { class: 'k8s-age' }, p.age),
          ]),
        );
      }
      if (pods.length === 0) this.k8sPods.append(h('div', { class: 'tempty' }, '没有读到 Pod'));
    } catch (e) {
      clear(this.k8sMsg);
      this.k8sMsg.append(String(e));
    } finally {
      this.k8sBtn.disabled = false;
    }
  }

  private dockerCards(): HTMLElement[] {
    this.dockerRes = h('div', { class: 'docker-list' }, [h('div', { class: 'tempty' }, '正在读取容器…')]);
    this.dockerBtn = h('button', { class: 'btn', onclick: () => void this.loadDocker() }, '刷新');
    this.svcRes = h('div', { class: 'svc-list' }, [h('div', { class: 'tempty' }, '读取中…')]);
    const dSvc = (label: string, action: 'start' | 'stop' | 'restart', danger = false): HTMLElement =>
      h('button', {
        class: `btn sm${danger ? ' danger' : ''}`,
        title: `对 docker 服务执行：${label}`,
        onclick: () => void this.dockerServiceAct(action, label),
      }, label);

    return [
      h('section', { class: 'tcard full docker' }, [
        h('div', { class: 'tcard-head' }, [
          h('span', { class: 'tcard-title' }, [iconEl('box'), h('span', null, 'Docker 容器')]),
          h('span', { class: 'lp-count', 'data-ref': 'dockerCount' }, '0'),
          h('div', { class: 'spacer' }),
          dSvc('启动', 'start'),
          dSvc('重启', 'restart'),
          dSvc('停止', 'stop', true),
          this.dockerBtn,
        ]),
        this.dockerRes,
      ]),
      h('section', { class: 'tcard full docker' }, [
        h('div', { class: 'tcard-head' }, [
          h('span', { class: 'tcard-title' }, [iconEl('proc'), h('span', null, '系统服务')]),
          h('span', { class: 'lp-count', 'data-ref': 'svcCount' }, '0'),
        ]),
        this.svcRes,
      ]),
    ];
  }

  private k8sCards(): HTMLElement[] {
    this.k8sMsg = h('div', { class: 'tempty' }, '正在读取集群…');
    this.k8sNodes = h('div', { class: 'tlist' });
    this.k8sPods = h('div', { class: 'k8s-pods' });
    this.k8sBtn = h('button', { class: 'btn', onclick: () => void this.loadK8s() }, '刷新');

    return [
      h('section', { class: 'tcard full k8s' }, [
        h('div', { class: 'tcard-head' }, [
          h('span', { class: 'tcard-title' }, [iconEl('box'), h('span', null, '节点')]),
          h('span', { class: 'lp-count', 'data-ref': 'k8sNodeCount' }, '0'),
          h('div', { class: 'spacer' }),
          this.k8sBtn,
        ]),
        this.k8sMsg,
        this.k8sNodes,
      ]),
      h('section', { class: 'tcard full k8s' }, [
        h('div', { class: 'tcard-head' }, [
          h('span', { class: 'tcard-title' }, [iconEl('proc'), h('span', null, 'Pod')]),
          h('span', { class: 'lp-count', 'data-ref': 'k8sPodCount' }, '0'),
        ]),
        this.k8sPods,
      ]),
    ];
  }

  private nginxCards(): HTMLElement[] {
    this.ngxStatus = h('div', { class: 'ngx-status' }, [h('div', { class: 'tempty' }, '正在读取 nginx…')]);
    this.ngxConfigs = h('div', { class: 'ngx-configs' });
    this.ngxListen = h('div', { class: 'ngx-listen' });
    this.ngxErr = h('pre', { class: 'fw-pre' }, '');
    this.ngxBtn = h('button', { class: 'btn', onclick: () => void this.loadNginx() }, '刷新');
    const newBtn = h('button', { class: 'btn primary sm', onclick: () => void this.newNginxConfig() }, '新建配置');
    const svcAct = (label: string, action: 'start' | 'stop' | 'restart' | 'reload', danger = false): HTMLElement =>
      h('button', {
        class: `btn sm${danger ? ' danger' : ''}`,
        onclick: () => void this.nginxAct(action, label),
      }, label);

    return [
      h('section', { class: 'tcard full' }, [
        h('div', { class: 'tcard-head' }, [
          h('span', { class: 'tcard-title' }, [iconEl('proc'), h('span', null, 'Nginx')]),
          h('div', { class: 'spacer' }),
          svcAct('启动', 'start'),
          svcAct('重启', 'restart'),
          svcAct('重载', 'reload'),
          svcAct('停止', 'stop', true),
          this.ngxBtn,
        ]),
        this.ngxStatus,
        this.ngxListen,
      ]),
      h('section', { class: 'tcard full' }, [
        h('div', { class: 'tcard-head' }, [
          h('span', { class: 'tcard-title' }, [iconEl('box'), h('span', null, '配置文件')]),
          h('span', { class: 'lp-count', 'data-ref': 'ngxCount' }, '0'),
          h('div', { class: 'spacer' }),
          newBtn,
        ]),
        this.ngxConfigs,
      ]),
      h('section', { class: 'tcard full' }, [
        h('div', { class: 'tcard-head' }, [
          h('span', { class: 'tcard-title' }, [iconEl('proc'), h('span', null, 'error.log 最近 25 行')]),
        ]),
        this.ngxErr,
      ]),
    ];
  }

  /** 新建配置文件：选目录 + 文件名 + 模板 */
  private async newNginxConfig(): Promise<void> {
    let dirs: string[] = [];
    try {
      dirs = await api.nginxDirs(this.termId);
    } catch (e) {
      toast(String(e), 'error', 8000);
      return;
    }
    if (!dirs.length) {
      toast('没找到可写的 nginx 配置目录（需要读权限和 root）', 'error', 8000);
      return;
    }

    const dirSel = h('select', { class: 'input' }) as HTMLSelectElement;
    for (const d of dirs) dirSel.append(h('option', { value: d }, d));
    const nameIn = h('input', { class: 'input', placeholder: 'demo.conf' }) as HTMLInputElement;
    const tplSel = h('select', { class: 'input' }) as HTMLSelectElement;
    tplSel.append(h('option', { value: '' }, '空白文件'));
    for (const t of TEMPLATES) tplSel.append(h('option', { value: t.name }, `${t.name} · ${t.desc}`));
    const status = h('div', { class: 'ngx-save-status' });

    const body = h('div', { class: 'ngx-new' }, [
      h('label', { class: 'field' }, [h('span', null, '存放目录'), dirSel]),
      h('label', { class: 'field' }, [h('span', null, '文件名'), nameIn]),
      h('label', { class: 'field' }, [h('span', null, '模板'), tplSel]),
      status,
    ]);

    const closeBtn = h('button', { class: 'btn', onclick: () => m.close() }, '取消');
    const createBtn = h('button', { class: 'btn primary' }, '创建并编辑');
    const m = openModal({ title: '新建 nginx 配置', body, footer: [closeBtn, createBtn], width: 560 });

    createBtn.addEventListener('click', () => {
      void (async () => {
        const name = nameIn.value.trim() || 'demo.conf';
        const dir = dirSel.value;
        const tpl = TEMPLATES.find((t) => t.name === tplSel.value);
        createBtn.disabled = true;
        clear(status);
        status.append(h('div', { class: 'ngx-save-loading' }, [h('div', { class: 'spinner' }), h('span', null, '正在创建并检查…')]));
        try {
          const res = await api.nginxCreateConfig(this.termId, dir, name, tpl?.body ?? '');
          if (res.testOk) {
            m.close();
            toast(`已创建 ${dir}/${name} 并重载`, 'ok', 4000);
            void this.loadNginx();
            openNginxEditor({
              termId: this.termId,
              path: `${dir}/${name}`,
              initial: tpl?.body ?? '',
              onSaved: () => void this.loadNginx(),
            });
          } else {
            clear(status);
            status.append(
              h('div', { class: 'ngx-save-fail' }, '配置没通过 nginx -t，文件已删除'),
              h('pre', { class: 'fw-pre' }, res.testMsg || '（没有输出）'),
            );
          }
        } catch (e) {
          clear(status);
          status.append(h('div', { class: 'ngx-save-fail' }, String(e)));
        } finally {
          createBtn.disabled = false;
        }
      })();
    });
  }

  async loadNginx(): Promise<void> {
    this.ngxAt = Date.now();
    this.ngxBtn.disabled = true;
    try {
      const info: NginxInfo = await api.nginxInfo(this.termId);
      clear(this.ngxStatus);
      if (!info.installed) {
        this.ngxStatus.append(h('div', { class: 'tempty' }, info.message || '这台机器没有 nginx'));
        this.setText('ngxCount', '0');
        return;
      }
      const on = info.active;
      this.ngxStatus.append(
        h('div', { class: 'ngx-line' }, [
          h('span', { class: `dc-dot${on ? ' on' : ''}` }),
          h('span', { class: 'ngx-name' }, on ? 'nginx 运行中' : 'nginx 已停止'),
          h('span', { class: 'ngx-ver' }, info.version.replace(/^nginx version:\s*/, '')),
        ]),
        h('div', { class: 'ngx-line' }, [
          h('span', { class: `fw-chip ${info.testOk ? 'ok' : 'bad'}` }, info.testOk ? '配置语法通过' : '配置有问题'),
          h('span', { class: 'fw-muted' }, info.enabled ? '开机自启 是' : '开机自启 否'),
        ]),
      );
      if (!info.testOk && info.testMsg) {
        this.ngxStatus.append(h('pre', { class: 'fw-pre' }, info.testMsg));
      }
      clear(this.ngxListen);
      this.ngxListen.append(this.portDropdown('监听端口', info.listening, undefined, '没有监听到端口'));

      clear(this.ngxConfigs);
      this.setText('ngxCount', String(info.configs.length));
      for (const path of info.configs) {
        this.ngxConfigs.append(
          h('div', {
            class: 'ngx-conf',
            title: '点击查看内容',
            onclick: () => void this.openNginxConfig(path),
          }, [
            h('span', { class: 'ngx-conf-icon' }, '📄'),
            h('span', { class: 'ngx-conf-path' }, path),
          ]),
        );
      }
      if (!info.configs.length) {
        this.ngxConfigs.append(h('div', { class: 'tempty' }, '没找到配置文件'));
      }
      this.ngxErr.textContent = info.errorTail || '（没有错误日志或日志文件不存在）';
    } catch (e) {
      clear(this.ngxStatus);
      this.ngxStatus.append(h('div', { class: 'tempty' }, String(e)));
    } finally {
      this.ngxBtn.disabled = false;
    }
  }

  private openNginxConfig(path: string): void {
    openNginxEditor({ termId: this.termId, path, onSaved: () => void this.loadNginx() });
  }

  /* ---------- 日志 ---------- */

  private buildLogs(): HTMLElement {
    this.logList = h('div', { class: 'log-list' }, [h('div', { class: 'tempty' }, '正在读取日志…')]);
    this.logCounts = h('div', { class: 'log-counts' });

    const ranges: Array<[number, string]> = [
      [24, '24 小时'],
      [72, '3 天'],
      [168, '7 天'],
    ];
    const rangeBar = h('div', { class: 'log-range' });
    for (const [h2, label] of ranges) {
      rangeBar.append(
        h('button', {
          class: `log-range-btn${h2 === this.logHours ? ' active' : ''}`,
          'data-hours': String(h2),
          onclick: () => {
            this.logHours = h2;
            this.el.querySelectorAll('.log-range-btn').forEach((b) => {
              b.classList.toggle('active', (b as HTMLElement).dataset.hours === String(h2));
            });
            void this.loadLogs();
          },
        }, label),
      );
    }

    this.logSearch = h('input', { class: 'input', placeholder: '搜索：端口 / 服务 / 关键字' }) as HTMLInputElement;
    this.logSearch.addEventListener('input', () => {
      this.logKeyword = this.logSearch.value.trim().toLowerCase();
      this.renderLogs();
    });

    this.logCats = h('div', { class: 'log-cats' });
    for (const [key, label] of LOG_CATS) {
      this.logCats.append(
        h('button', {
          class: `log-cat${this.logCatOn.has(key) ? ' active' : ''}`,
          'data-cat': key,
          onclick: () => {
            if (this.logCatOn.has(key)) this.logCatOn.delete(key);
            else this.logCatOn.add(key);
            this.renderLogs();
          },
        }, label),
      );
    }

    this.logBtn = h('button', { class: 'btn sm', onclick: () => void this.loadLogs() }, '刷新');
    this.logSummary = h('div', { class: 'log-summary' });

    return this.makeView('logs', [
      h('div', { class: 'log-top' }, [rangeBar, h('div', { class: 'spacer' }), this.logBtn]),
      this.logSummary,
      h('div', { class: 'log-filter' }, [this.logSearch, this.logCats]),
      h('div', { class: 'log-head' }, [
        h('div', { class: 'log-view' }, [
          this.logViewBtn('groups', '按问题归纳'),
          this.logViewBtn('timeline', '时间线'),
        ]),
        this.logCounts,
      ]),
      this.logList,
    ]);
  }

  private logViewBtn(key: 'groups' | 'timeline', label: string): HTMLElement {
    return h('button', {
      class: `log-view-btn${this.logView === key ? ' active' : ''}`,
      'data-view': key,
      onclick: () => {
        this.logView = key;
        this.el.querySelectorAll('.log-view-btn').forEach((b) => {
          b.classList.toggle('active', (b as HTMLElement).dataset.view === key);
        });
        this.renderLogs();
      },
    }, label);
  }

  async loadLogs(): Promise<void> {
    this.logBtn.disabled = true;
    clear(this.logList);
    this.logList.append(h('div', { class: 'tempty' }, `正在读取最近 ${this.logHours} 小时的日志…`));
    try {
      const res = await api.logQuery(this.termId, this.logHours);
      this.logAt = Date.now();
      this.logData = res;
      this.renderLogs();
    } catch (e) {
      clear(this.logList);
      this.logList.append(h('div', { class: 'tempty' }, String(e)));
    } finally {
      this.logBtn.disabled = false;
    }
  }

  private matchLog(cat: string, hay: string): boolean {
    if (this.logCatOn.size && !this.logCatOn.has(cat)) return false;
    if (this.logKeyword && !hay.toLowerCase().includes(this.logKeyword)) return false;
    return true;
  }

  private renderLogs(): void {
    const res = this.logData;
    if (!res) return;

    /* 重点摘要：先给具体报错，再给主题判断 */
    clear(this.logSummary);
    const insights: LogInsight[] = res.insights || [];
    const issues: LogIssue[] = res.issues || [];
    const errN = issues.filter((x) => x.level === 'err').length;
    const warnN = issues.filter((x) => x.level === 'warn').length;
    const lvlText: Record<string, string> = { bad: '严重', warn: '注意', info: '说明', ok: '正常' };

    this.logSummary.append(
      h('div', { class: 'log-ins-head' }, [
        h('span', { class: 'log-ins-title' }, `这 ${res.hours || this.logHours} 小时的日志`),
        h('span', { class: 'log-ins-sub' }, '按次数排序'),
      ]),
      h('div', { class: `log-brief ${errN ? 'bad' : warnN ? 'warn' : 'ok'}` }, [
        h('b', null, errN ? `${errN} 种报错需要看` : warnN ? `${warnN} 种告警要留意` : '没有发现报错'),
        h('span', null, `  ·  ${errN} 错误 / ${warnN} 告警`),
      ]),
    );

    /* 具体报错清单 */
    if (issues.length) {
      this.logSummary.append(h('div', { class: 'log-sec-title' }, '具体报错（按出现次数）'));
      for (const it of issues.slice(0, 12)) {
        this.logSummary.append(
          h('div', { class: `log-issue ${it.level}` }, [
            h('div', { class: 'li-top' }, [
              h('span', { class: `li-badge ${it.level}` }, it.level === 'err' ? 'ERROR' : 'WARN'),
              h('span', { class: 'li-msg', title: it.message }, it.message),
              h('span', { class: 'li-count' }, `×${it.count}`),
            ]),
            h('div', { class: 'li-meta' }, [
              it.unit ? h('span', null, `来源 ${it.unit}`) : h('span', null, `类别 ${catLabel(it.category)}`),
              h('span', null, it.first === it.last ? it.first : `${it.first} → ${it.last}`),
            ]),
            it.cause ? h('div', { class: 'li-line' }, [h('b', null, '是什么：'), it.cause]) : null,
            it.advice ? h('div', { class: 'li-line advice' }, [h('b', null, '怎么处理：'), it.advice]) : null,
            it.sample
              ? h('details', { class: 'li-raw' }, [
                  h('summary', null, '原始日志'),
                  h('pre', { class: 'fw-pre log-ctx-line' }, it.sample),
                ])
              : null,
          ]),
        );
      }
    }

    /* 主题判断（收起） */
    if (insights.length) {
      const wrap = h('details', { class: 'log-topics' }, [
        h('summary', null, `整体判断（${insights.length} 条主题）`),
      ]);
      for (const it of insights) {
        wrap.append(
          h('div', { class: `log-ins ${it.level}` }, [
            h('div', { class: 'log-ins-top' }, [
              h('span', { class: 'log-ins-dot' }),
              h('span', { class: 'log-ins-name' }, it.title),
              it.count > 0 ? h('span', { class: 'log-ins-count' }, `${it.count} 条`) : null,
              h('span', { class: 'log-ins-level' }, it.kind || lvlText[it.level] || it.level),
            ]),
            it.meaning ? h('div', { class: 'log-ins-mean' }, [h('b', null, '原因：'), it.meaning]) : null,
            it.impact ? h('div', { class: 'log-ins-impact' }, [h('b', null, '影响：'), it.impact]) : null,
            it.advice ? h('div', { class: 'log-ins-advice' }, [h('b', null, '怎么办：'), it.advice]) : null,
          ]),
        );
      }
      this.logSummary.append(wrap);
    }
    if (!issues.length && !insights.length && (res.summary || []).length) {
      this.logSummary.append(
        h('div', { class: 'log-summary-title' }, `这 ${res.hours || this.logHours} 小时的重点`),
        ...(res.summary || []).map((s) => h('div', { class: 'log-summary-line' }, ['· ', s])),
      );
    }

    /* 分类选中态 */
    this.logCats.querySelectorAll('.log-cat').forEach((b) => {
      const key = (b as HTMLElement).dataset.cat || '';
      b.classList.toggle('active', this.logCatOn.has(key));
    });

    /* 计数 */
    clear(this.logCounts);
    for (const [key, label] of LOG_CATS) {
      const n = (res.entries || []).filter((e) => e.category === key).length;
      if (n === 0) continue;
      this.logCounts.append(
        h('button', {
          class: `log-count${this.logCatOn.has(key) ? ' active' : ''}`,
          onclick: () => {
            if (this.logCatOn.has(key)) this.logCatOn.delete(key);
            else this.logCatOn.add(key);
            this.renderLogs();
          },
        }, [h('span', { class: `log-cat-dot ${key}` }), `${label} ${n}`]),
      );
    }
    this.logCounts.append(h('span', { class: 'fw-muted' }, `扫描 ${res.scanned || 0} 行`));

    clear(this.logList);

    if (this.logView === 'groups') {
      const groups = (res.groups || []).filter((g) => this.matchLog(g.category, `${g.sample} ${g.raw}`));
      if (!groups.length) {
        this.logList.append(h('div', { class: 'tempty' }, res.message || '没有匹配的日志'));
        return;
      }
      for (const g of groups.slice(0, 120)) {
        const row = h('div', { class: 'log-group' }, [
          h('span', { class: 'log-count-badge' }, `×${g.count}`),
          h('span', { class: `log-badge ${g.category}` }, catLabel(g.category)),
          h('span', { class: `log-msg ${g.level}` }, g.sample),
          h('span', { class: 'log-span' }, g.first === g.last ? g.first : `${g.first} → ${g.last}`),
        ]);
        const detail = h('pre', { class: 'fw-pre log-raw hidden' }, g.raw);
        row.addEventListener('click', () => detail.classList.toggle('hidden'));
        this.logList.append(row, detail);
      }
      return;
    }

    const entries = (res.entries || []).filter((e) => this.matchLog(e.category, `${e.message} ${e.unit} ${e.raw}`));
    if (!entries.length) {
      this.logList.append(h('div', { class: 'tempty' }, res.message || '没有匹配的日志'));
      return;
    }
    for (const e of entries.slice(0, 400)) {
      const row = h('div', { class: 'log-row' }, [
        h('span', { class: 'log-time' }, e.time),
        h('span', { class: `log-badge ${e.category}` }, catLabel(e.category)),
        h('span', { class: `log-msg ${e.level}` }, e.message),
      ]);
      const detail = h('pre', { class: 'fw-pre log-raw hidden' }, e.raw);
      row.addEventListener('click', () => detail.classList.toggle('hidden'));
      this.logList.append(row, detail);
    }
  }

  private renderServices(list: Array<{ name: string; state: string; version: string }>): void {
    clear(this.svcRes);
    this.setText('svcCount', String(list.length));
    if (list.length === 0) {
      this.svcRes.append(h('div', { class: 'tempty' }, '没有检测到 nginx / mysql / redis 等常见服务'));
      return;
    }
    for (const s of list) {
      const active = s.state === 'active';
      this.svcRes.append(
        h('div', { class: 'svc-row' }, [
          h('span', { class: `dc-dot${active ? ' on' : ''}` }),
          h('span', { class: 'svc-name' }, s.name),
          h('span', { class: 'svc-state' }, active ? '运行中' : s.state),
          s.version ? h('span', { class: 'svc-ver' }, s.version) : null,
        ]),
      );
    }
  }

  async loadDocker(): Promise<void> {
    if (!this.dockerRes) return;
    this.dockerAt = Date.now();
    this.dockerBtn.disabled = true;
    clear(this.dockerRes);
    this.dockerRes.append(h('div', { class: 'tempty' }, '正在读取容器…'));

    // 两块数据互不影响：没装 Docker 也能看到 nginx 等服务
    const [containers, services] = await Promise.all([
      api.dockerContainers(this.termId).then(
        (v) => ({ ok: true as const, v }),
        (e) => ({ ok: false as const, e }),
      ),
      api.hostServices(this.termId).then(
        (v) => ({ ok: true as const, v }),
        (e) => ({ ok: false as const, e }),
      ),
    ]);

    if (containers.ok) {
      this.renderDocker(containers.v);
    } else {
      clear(this.dockerRes);
      this.dockerRes.append(h('div', { class: 'tempty error' }, String(containers.e)));
      this.setText('dockerCount', '0');
    }

    if (services.ok) {
      this.renderServices(services.v);
    } else {
      clear(this.svcRes);
      this.svcRes.append(h('div', { class: 'tempty error' }, String(services.e)));
      this.setText('svcCount', '0');
    }

    this.dockerBtn.disabled = false;
  }

  /** nginx 服务启停 */
  async nginxAct(action: 'start' | 'stop' | 'restart' | 'reload', label: string): Promise<void> {
    if (action !== 'reload') {
      const ok = await confirmDialog(`${label} Nginx`, `会${label}这台机器上的 Nginx 服务，站点会短暂中断。确定？`, {
        okText: label,
        danger: action !== 'start',
      });
      if (!ok) return;
    }
    try {
      const out = await api.nginxAction(this.termId, action);
      toast(out ? out.split('\n').filter(Boolean).slice(-1)[0] : `Nginx 已${label}`, 'ok', 5000);
    } catch (e) {
      toast(String(e), 'error', 8000);
    }
    await this.loadNginx();
  }

  /** 容器日志：最近 100 条 / 实时 50 条 */
  private openDockerLogs(c: Container): void {
    let lines = 100;
    let timer: number | null = null;
    const out = h('pre', { class: 'fw-pre docker-log' }, '读取中…');
    const status = h('div', { class: 'ngx-save-status' });

    const load = async (): Promise<void> => {
      const stick = out.scrollTop + out.clientHeight >= out.scrollHeight - 30;
      try {
        const text = await api.dockerLogs(this.termId, c.id, lines);
        renderLogLines(out, text || '（这个容器没有日志）');
        if (stick) out.scrollTop = out.scrollHeight;
        clear(status);
        status.append(h('span', { class: 'fw-muted' }, `最近 ${lines} 行 · ${new Date().toLocaleTimeString()}`));
      } catch (e) {
        out.textContent = String(e);
      }
    };

    const stop = (): void => {
      if (timer !== null) {
        window.clearInterval(timer);
        timer = null;
      }
    };

    const mk = (n: number, label: string): HTMLElement =>
      h('button', {
        class: `btn sm${lines === n ? ' primary' : ''}`,
        onclick: (e: Event) => {
          const btn = e.currentTarget as HTMLElement;
          lines = n;
          btn.parentElement?.querySelectorAll('.btn').forEach((b) => b.classList.remove('primary'));
          btn.classList.add('primary');
          stop();
          void load();
        },
      }, label);

    const liveBtn = h('button', {
      class: 'btn sm',
      onclick: () => {
        if (timer !== null) {
          stop();
          liveBtn.classList.remove('primary');
          liveBtn.textContent = '实时 50 条';
          return;
        }
        lines = 50;
        liveBtn.classList.add('primary');
        liveBtn.textContent = '停止实时';
        void load();
        timer = window.setInterval(() => void load(), 2000);
      },
    }, '实时 50 条');

    const body = h('div', { class: 'ngx-ed' }, [
      h('div', { class: 'ngx-ed-head' }, [mk(100, '最近 100 条'), mk(300, '最近 300 条'), liveBtn]),
      out,
      status,
    ]);
    const m = openModal({
      title: `日志 · ${c.name}`,
      body,
      footer: [h('button', { class: 'btn primary', onclick: () => m.close() }, '关闭')],
      width: Math.min(1000, Math.round(window.innerWidth * 0.9)),
      onClose: stop,
    });
    void load();
  }

  private async dockerAct(id: string, action: 'start' | 'stop' | 'restart', label: string): Promise<void> {
    const ok = await confirmDialog(`${label}容器`, `确定要对容器 ${id.slice(0, 12)} 执行「${label}」？`, {
      okText: label,
      danger: action !== 'start',
    });
    if (!ok) return;
    try {
      const out = await api.dockerContainer(this.termId, id, action);
      toast(out ? out.split('\n')[0] : `${label}完成`, 'ok', 4000);
    } catch (e) {
      toast(String(e), 'error', 8000);
    }
    await this.loadDocker();
  }

  /** docker 服务本身的启停 */
  async dockerServiceAct(action: 'start' | 'stop' | 'restart', label: string): Promise<void> {
    const ok = await confirmDialog(`${label} docker 服务`, `会${label}整台机器的 Docker 服务，所有容器都会受影响。确定？`, {
      okText: label,
      danger: action !== 'start',
    });
    if (!ok) return;
    try {
      const out = await api.dockerService(this.termId, action);
      toast(out ? out.split('\n')[0] : `${label}完成`, 'ok', 5000);
    } catch (e) {
      toast(String(e), 'error', 8000);
    }
    await this.loadDocker();
  }

  private renderDocker(list: Container[]): void {
    clear(this.dockerRes);
    this.setText('dockerCount', String(list.length));
    if (list.length === 0) {
      this.dockerRes.append(h('div', { class: 'tempty' }, '这台主机上没有容器'));
      return;
    }
    for (const c of list) {
      const running = c.state === 'running';
      const actBtn = (label: string, action: 'start' | 'stop' | 'restart', primary = false): HTMLElement =>
        h('button', {
          class: `btn sm${primary ? ' primary' : ''}`,
          onclick: async (e: Event) => {
            (e as Event).stopPropagation?.();
            await this.dockerAct(c.id, action, label);
          },
        }, label);
      this.dockerRes.append(
        h('div', { class: `dc-card${running ? ' running' : ''}` }, [
          h('div', { class: 'dc-top' }, [
            h('span', { class: `dc-dot${running ? ' on' : ''}` }),
            h('span', { class: 'dc-name' }, c.name),
            h('span', { class: 'dc-state' }, running ? '运行中' : c.state || '已停止'),
            h('div', { class: 'spacer' }),
            h('button', {
              class: 'btn xs',
              title: '看容器日志',
              onclick: (e: Event) => {
                e.stopPropagation();
                this.openDockerLogs(c);
              },
            }, '日志'),
            running ? actBtn('重启', 'restart') : null,
            running ? actBtn('停止', 'stop') : actBtn('启动', 'start', true),
          ]),
          h('div', { class: 'dc-image' }, c.image || '—'),
          running
            ? h('div', { class: 'dc-metrics' }, [
                h('span', { class: 'dc-metric' }, [
                  h('b', null, `${c.cpu.toFixed(1)}%`),
                  h('i', null, 'CPU'),
                ]),
                h('span', { class: 'dc-metric' }, [
                  h('b', null, `${c.memPct.toFixed(1)}%`),
                  h('i', null, 'MEM'),
                ]),
                h('span', { class: 'dc-mem' }, `${fmtBytes(c.memUsed)} / ${fmtBytes(c.memLimit)}`),
              ])
            : null,
          c.ports ? h('div', { class: 'dc-ports', title: c.ports }, c.ports) : null,
          h('div', { class: 'dc-status' }, c.status || ''),
        ]),
      );
    }
  }

  /* ---------- 进程 ---------- */

  private procSearch!: HTMLInputElement;
  private procList!: HTMLElement;
  private procMsg!: HTMLElement;
  private procData: ProcInfo[] = [];
  private procQuery = '';
  private procNote = '';
  private procFilter: 'all' | 'biz' | 'mine' = 'biz';
  private procLimit = 40;

  private buildProc(): HTMLElement {
    this.procMsg = h('div', { class: 'tempty' }, '正在读取进程…');
    this.procList = h('div', { class: 'pr-list' });
    this.procSearch = h('input', {
      class: 'input',
      placeholder: '搜索：进程名 / 类型（java、python）/ 命令 / 路径',
    }) as HTMLInputElement;
    this.procSearch.addEventListener('input', () => {
      this.procQuery = this.procSearch.value.trim().toLowerCase();
      this.renderProcPanel();
    });
    const startBtn = h('button', {
      class: 'btn primary sm',
      onclick: () => this.startTask(),
    }, '启动任务');

    const filters = h('div', { class: 'pr-filters' });
    const mkFilter = (key: 'all' | 'biz' | 'mine', label: string): HTMLElement =>
      h('button', {
        class: `pr-filter${this.procFilter === key ? ' active' : ''}`,
        onclick: () => {
          this.procFilter = key;
          this.procLimit = 40;
          this.renderProcPanel();
        },
      }, label);
    filters.append(mkFilter('biz', '业务进程'), mkFilter('all', '全部进程'), mkFilter('mine', '我的用户'));

    return this.makeView('proc', [
      h('section', { class: 'tcard full' }, [
        h('div', { class: 'tcard-head' }, [
          h('span', { class: 'tcard-title' }, [iconEl('cpu'), h('span', null, '进程')]),
          h('span', { class: 'lp-count', 'data-ref': 'procCount' }, '0'),
          h('div', { class: 'spacer' }),
          startBtn,
          h('button', { class: 'btn sm', onclick: () => void this.loadProc() }, '刷新'),
        ]),
        filters,
        this.procSearch,
        this.procMsg,
        this.procList,
      ]),
    ]);
  }

  async loadProc(): Promise<void> {
    clear(this.procMsg);
    this.procMsg.style.display = '';
    this.procMsg.append(h('div', { class: 'pr-loading' }, [h('div', { class: 'spinner' }), h('span', null, '正在读取进程…')]));
    try {
      const res: ProcResult = await api.procList(this.termId);
      this.procData = res.items || [];
      this.procNote = res.note || '';
      this.procMsg.style.display = 'none';
      this.renderProcPanel();
    } catch (e) {
      clear(this.procMsg);
      this.procMsg.append(String(e));
    }
  }

  private renderProcPanel(): void {
    const q = this.procQuery;
    const bizKinds = new Set(['java', 'python', 'node', 'nginx', 'mysql', 'redis', 'postgres', 'mongodb', 'php', 'tomcat', 'elastic']);
    const me = this.procData.find((p) => p.pid === 1)?.user;
    const filtered = this.procData
      .filter((p) => {
        if (this.procFilter === 'biz' && !bizKinds.has(p.kind)) return false;
        if (this.procFilter === 'mine' && p.user !== me && p.user !== 'root') return false;
        if (!q) return true;
        const hay = `${p.name} ${p.kind} ${p.cmd} ${p.exe} ${p.user} ${p.pid}`.toLowerCase();
        return hay.includes(q);
      })
      .sort((a, b) => b.cpu - a.cpu || b.mem - a.mem);
    const list = filtered.slice(0, this.procLimit);

    this.setText('procCount', String(filtered.length));
    clear(this.procList);
    if (this.procNote) {
      this.procList.append(h('div', { class: 'pr-note' }, this.procNote));
    }
    if (!list.length) {
      this.procList.append(h('div', { class: 'tempty' }, q ? '没有匹配的进程' : '没有读到进程'));
      return;
    }

    for (const p of list) {
      const up = p.etimes < 60 ? `${p.etimes}秒` : p.etimes < 3600 ? `${Math.round(p.etimes / 60)}分` : p.etimes < 86400 ? `${Math.round(p.etimes / 3600)}小时` : `${Math.round(p.etimes / 86400)}天`;
      const row = h('div', { class: 'pr-row' }, [
        h('div', { class: 'pr-top' }, [
          h('span', { class: 'pr-name', title: p.cmd }, p.name),
          h('span', { class: 'pr-kind' }, p.kind),
          h('div', { class: 'pr-actions' }, [
            h('button', {
              class: 'btn xs',
              title: '看这个进程的日志',
              onclick: (e: Event) => {
                e.stopPropagation();
                this.openProcLogs(p);
              },
            }, '日志'),
            h('button', {
              class: 'btn xs',
              title: '安全结束：先发 SIGTERM，等它自己收尾',
              onclick: (e: Event) => {
                e.stopPropagation();
                void this.killProc(p, false);
              },
            }, '安全结束'),
          ]),
        ]),
        h('div', { class: 'pr-meta' }, [
          h('span', null, `PID ${p.pid}`),
          h('span', null, p.user),
          h('span', null, `${p.cpu.toFixed(1)}% CPU`),
          h('span', null, `${p.mem.toFixed(1)}% MEM`),
          h('span', null, `已运行 ${up}`),
        ]),
        h('div', { class: 'pr-cmd', title: p.cmd }, p.cmd || '（无权限读取完整命令）'),
        p.exe ? h('div', { class: 'pr-exe' }, p.exe) : null,
      ]);
      this.procList.append(row);
    }

    if (filtered.length > list.length) {
      this.procList.append(
        h('button', {
          class: 'btn sm pr-more',
          onclick: () => {
            this.procLimit += 60;
            this.renderProcPanel();
          },
        }, `显示更多（还有 ${filtered.length - list.length} 个）`),
      );
    }
  }

  /** 看进程日志：systemd 单元 / journal / 进程自己重定向的文件 */
  private openProcLogs(p: ProcInfo): void {
    const head = h('div', { class: 'pr-log-src' }, '正在定位日志来源…');
    const out = h('pre', { class: 'fw-pre pr-log' }, '');
    const m = openModal({
      title: `日志 · ${p.name}（PID ${p.pid}）`,
      body: h('div', { class: 'ngx-ed' }, [head, out]),
      footer: [h('button', { class: 'btn primary', onclick: () => m.close() }, '关闭')],
      width: Math.min(1000, Math.round(window.innerWidth * 0.9)),
    });
    void (async () => {
      try {
        const text = await api.procLogs(this.termId, p.pid, 200);
        const lines = (text || '').split('\n');
        if (lines[0]?.startsWith('__SRC__')) {
          head.textContent = `日志来源：${lines[0].slice(7)}`;
          out.textContent = lines.slice(1).join('\n') || '（没有内容）';
        } else {
          head.textContent = '';
          out.textContent = text;
        }
      } catch (e) {
        head.textContent = '';
        out.textContent = String(e);
      }
    })();
  }

  private async killProc(p: ProcInfo, force: boolean): Promise<void> {
    if (!force) {
      const ok = await confirmDialog(
        `结束进程 ${p.name}`,
        `PID ${p.pid}（${p.kind}）\n\n会先发 SIGTERM，让程序自己保存数据再退出；如果 6 秒内没退出，会再来问你要不要强制结束。`,
        { okText: '安全结束', danger: true },
      );
      if (!ok) return;
    } else {
      const ok = await confirmDialog(
        `强制结束 ${p.name}`,
        `PID ${p.pid} 会被 SIGKILL 直接杀掉，来不及保存数据（数据库/写文件可能损坏）。确定？`,
        { okText: '强制结束', danger: true },
      );
      if (!ok) return;
    }
    try {
      const res = await api.procKill(this.termId, p.pid, force);
      if (res === 'ALIVE') {
        toast('进程没有响应 SIGTERM，还在运行', 'error', 6000);
        await this.killProc(p, true);
        return;
      }
      toast(res, 'ok', 5000);
    } catch (e) {
      toast(String(e), 'error', 8000);
    }
    await this.loadProc();
  }

  private startTask(): void {
    void (async () => {
      const cmd = await promptText('后台启动命令', '要启动的命令', '', 'nohup java -jar /opt/app/app.jar --spring.profiles.active=prod');
      if (!cmd) return;
      try {
        const res = await api.procStart(this.termId, cmd);
        toast(res, 'ok', 6000);
      } catch (e) {
        toast(String(e), 'error', 8000);
      }
      window.setTimeout(() => void this.loadProc(), 1200);
    })();
  }

  /* ---------- 路由 ---------- */

  private routeMsg!: HTMLElement;
  private routeBody!: HTMLElement;

  private buildRoute(): HTMLElement {
    this.routeMsg = h('div', { class: 'tempty' }, '正在读取路由…');
    this.routeBody = h('div', { class: 'route-body' });
    return this.makeView('route', [
      h('section', { class: 'tcard full' }, [
        h('div', { class: 'tcard-head' }, [
          h('span', { class: 'tcard-title' }, [iconEl('net'), h('span', null, '路由表与策略')]),
          h('div', { class: 'spacer' }),
          h('button', { class: 'btn sm', onclick: () => this.newRoute() }, '新建路由'),
          h('button', { class: 'btn sm', onclick: () => void this.loadRoute() }, '刷新'),
        ]),
        this.routeMsg,
        this.routeBody,
      ]),
    ]);
  }

  async loadRoute(): Promise<void> {
    clear(this.routeMsg);
    this.routeMsg.style.display = '';
    this.routeMsg.append(h('div', { class: 'pr-loading' }, [h('div', { class: 'spinner' }), h('span', null, '正在读取路由…')]));
    try {
      const info = await api.routeInfo(this.termId);
      this.routeMsg.style.display = 'none';
      this.renderRoute(info);
    } catch (e) {
      clear(this.routeMsg);
      this.routeMsg.append(String(e));
    }
  }

  private renderRoute(info: RouteInfo): void {
    clear(this.routeBody);

    const allRoutes = (info.tables || []).flatMap((t) => t.routes);
    const def = allRoutes.filter((r) => r.kind === 'default').sort((a) => (a.table === 'main' ? -1 : 1));
    const connected = allRoutes.filter((r) => r.kind === 'connected');
    const staticR = allRoutes.filter((r) => r.kind === 'static');
    const policyRoutes = allRoutes.filter((r) => r.kind === 'policy');
    const systemRoutes = allRoutes.filter((r) => r.kind === 'system');
    const policyRules = (info.rules || []).filter((r) => r.table && r.table !== 'local' && r.table !== 'main' && r.table !== 'default');
    const baseRules = (info.rules || []).filter((r) => !policyRules.includes(r));

    const rowEl = (r: RouteEntry): HTMLElement =>
      h('div', { class: `rt-row ${r.kind}` }, [
        h('span', { class: `rt-dot ${r.kind}` }),
        h('span', { class: 'rt-dst' }, r.dst),
        r.via ? h('span', { class: 'rt-via' }, ['→ ', r.via]) : h('span', { class: 'rt-via dim' }, '直连'),
        r.dev ? h('span', { class: 'rt-chip' }, r.dev) : null,
        r.table !== 'main' ? h('span', { class: 'rt-chip subtle' }, `表 ${r.table}`) : null,
        h('div', { class: 'spacer' }),
        h('button', {
          class: 'rt-del',
          title: '删除这条路由',
          onclick: async () => {
            const ok = await confirmDialog('删除路由', `删除 ${r.dst}${r.via ? ` → ${r.via}` : ''}？`, { okText: '删除', danger: true });
            if (!ok) return;
            try {
              toast(await api.routeDel(this.termId, r.dst, r.via, r.dev, r.table), 'ok', 5000);
            } catch (e) {
              toast(String(e), 'error', 8000);
            }
            await this.loadRoute();
          },
        }, '删除'),
      ]);

    /* 1) 真正的出口 */
    const hero = h('div', { class: 'rt-hero' }, [
      h('div', { class: 'rt-hero-label' }, '上网走这里'),
      def.length
        ? h('div', { class: 'rt-hero-main' }, [
            h('span', { class: 'rt-hero-arrow' }, 'default →'),
            h('span', { class: 'rt-hero-gw' }, def[0].via || '（无网关）'),
            def[0].dev ? h('span', { class: 'rt-chip' }, def[0].dev) : null,
          ])
        : h('div', { class: 'rt-hero-main muted' }, '没有默认路由：这台机器访问不了外网'),
      connected.length
        ? h('div', { class: 'rt-hero-net' }, [
            h('span', { class: 'rt-hero-label2' }, '本机网段'),
            ...connected.slice(0, 4).map((r) => h('span', { class: 'rt-net-item' }, `${r.dst}${r.dev ? ` · ${r.dev}` : ''}`)),
          ])
        : null,
      staticR.length ? h('div', { class: 'rt-hero-net' }, [
        h('span', { class: 'rt-hero-label2' }, '额外静态路由'),
        ...staticR.slice(0, 6).map((r) => h('span', { class: 'rt-net-item' }, `${r.dst}${r.via ? ` → ${r.via}` : ''}`)),
      ]) : null,
    ]);
    this.routeBody.append(hero);

    /* 2) 持久化横幅 */
    this.routeBody.append(
      h('div', { class: `rt-banner ${info.persisted ? 'ok' : 'warn'}` }, [
        h('span', { class: 'rt-banner-dot' }),
        h('span', null, info.persisted ? '有开机持久化配置，重启后这些路由还在' : '没有开机持久化配置：现在加的路由重启后会丢'),
      ]),
      ...(info.hints || []).slice(0, 2).map((t) => h('div', { class: 'rt-hint' }, t)),
    );

    /* 3) 策略路由（折叠） */
    const policyFold = h('details', { class: 'rt-fold', open: '' }, [
      h('summary', null, [
        h('span', null, '策略路由'),
        h('span', { class: 'rt-count' }, `${policyRules.length} 条策略 · ${policyRoutes.length} 条路由`),
      ]),
    ]);
    if (!policyRules.length && !policyRoutes.length) {
      policyFold.append(h('div', { class: 'rt-empty' }, '没有自定义策略（只有系统默认的 local / main）'));
    }
    for (const p of policyRules) {
      policyFold.append(
        h('div', { class: 'rt-row policy' }, [
          h('span', { class: 'rt-dot policy' }),
          h('span', { class: 'rt-dst' }, p.from ? `来自 ${p.from}` : '所有来源'),
          h('span', { class: 'rt-via' }, ['查表 → ', p.table]),
          h('span', { class: 'rt-chip' }, `优先级 ${p.prio || '—'}`),
          h('div', { class: 'spacer' }),
          h('button', {
            class: 'rt-del',
            onclick: async () => {
              const ok = await confirmDialog('删除策略', `删除这条策略？\n${p.raw}`, { okText: '删除', danger: true });
              if (!ok) return;
              try {
                toast(await api.ruleDel(this.termId, p.from, p.table, p.prio), 'ok', 5000);
              } catch (e) {
                toast(String(e), 'error', 8000);
              }
              await this.loadRoute();
            },
          }, '删除'),
        ]),
      );
    }
    for (const r of policyRoutes) policyFold.append(rowEl(r));
    this.routeBody.append(policyFold);

    /* 4) 系统 / 容器路由（默认收起） */
    const sysFold = h('details', { class: 'rt-fold' }, [
      h('summary', null, [
        h('span', null, '系统与容器路由'),
        h('span', { class: 'rt-count' }, `${systemRoutes.length} 条（local、docker、组播等，一般不用管）`),
      ]),
    ]);
    for (const r of systemRoutes.slice(0, 120)) sysFold.append(rowEl(r));
    if (baseRules.length) {
      sysFold.append(h('div', { class: 'rt-sub' }, '系统默认策略'));
      for (const p of baseRules) {
        sysFold.append(h('div', { class: 'rt-row system' }, [
          h('span', { class: 'rt-dot system' }),
          h('span', { class: 'rt-dst' }, p.from ? `来自 ${p.from}` : '所有来源'),
          h('span', { class: 'rt-via' }, ['查表 → ', p.table]),
          h('span', { class: 'rt-chip' }, `优先级 ${p.prio || '—'}`),
        ]));
      }
    }
    this.routeBody.append(sysFold);

    /* 5) 高级：策略路由（ip rule），一般用不到 */
    this.routeBody.append(
      h('details', { class: 'rt-fold' }, [
        h('summary', null, [h('span', null, '高级：路由策略（ip rule）'), h('span', { class: 'rt-count' }, '按来源选路由表')]),
        h('div', { class: 'rt-adv' }, [
          h('div', { class: 'rt-adv-text' }, '只有做「多个网卡/多个出口按来源分流」时才需要：让来自某个网段的流量去查另一张路由表。普通加路由不用管这里。'),
          h('button', { class: 'btn sm', onclick: () => this.newRule() }, '新建策略'),
        ]),
      ]),
    );
  }

  private routeForm(title: string, fields: Array<{ key: string; label: string; placeholder: string; value?: string }>, onOk: (v: Record<string, string>) => Promise<string>, extra?: HTMLElement): void {
    const inputs: Record<string, HTMLInputElement> = {};
    const body = h('div', { class: 'ngx-new' }, fields.map((f) => {
      const inp = h('input', { class: 'input', placeholder: f.placeholder, value: f.value || '' }) as HTMLInputElement;
      inputs[f.key] = inp;
      return h('label', { class: 'field' }, [h('span', null, f.label), inp]);
    }));
    if (extra) body.append(extra);
    const status = h('div', { class: 'ngx-save-status' });
    const cancel = h('button', { class: 'btn', onclick: () => m.close() }, '取消');
    const ok = h('button', { class: 'btn primary' }, '确定');
    const m = openModal({ title, body: h('div', null, [body, status]), footer: [cancel, ok], width: 520 });
    ok.addEventListener('click', () => {
      void (async () => {
        ok.disabled = true;
        try {
          const v: Record<string, string> = {};
          for (const [k, el] of Object.entries(inputs)) v[k] = el.value.trim();
          toast(await onOk(v), 'ok', 6000);
          m.close();
          await this.loadRoute();
        } catch (e) {
          clear(status);
          status.append(h('div', { class: 'ngx-save-fail' }, String(e)));
        } finally {
          ok.disabled = false;
        }
      })();
    });
  }

  private newRoute(): void {
    const persistBox = h('input', { type: 'checkbox' }) as HTMLInputElement;
    persistBox.checked = true;
    const persistRow = h('label', { class: 'rt-persist' }, [
      persistBox,
      h('span', null, '开机自动生效（写进 /etc/rc.local）'),
    ]);
    this.routeForm('新建路由', [
      { key: 'dst', label: '目标网段', placeholder: '10.0.0.0/24 或 default（默认路由）' },
      { key: 'via', label: '网关（下一跳）', placeholder: '10.0.0.1；直连路由可留空' },
      { key: 'dev', label: '网卡（可选）', placeholder: 'eth0' },
      { key: 'table', label: '路由表（可选，一般不用填）', placeholder: 'main 或 100' },
    ], (v) => api.routeAdd(this.termId, v.dst, v.via, v.dev, v.table, persistBox.checked), persistRow);
  }

  private newRule(): void {
    this.routeForm('新建路由策略', [
      { key: 'from', label: '来源地址（留空表示所有）', placeholder: '192.168.20.0/24' },
      { key: 'table', label: '查哪张路由表', placeholder: '100 或表名' },
      { key: 'prio', label: '优先级（可选，越小越先）', placeholder: '1000' },
    ], (v) => api.ruleAdd(this.termId, v.from, v.table, v.prio));
  }

  /* ---------- 防火墙 ---------- */

  private buildFw(): HTMLElement {
    this.fwRes = h('div', { class: 'fw' });
    this.fwBtn = h('button', { class: 'btn sm', onclick: () => void this.loadFw() }, '刷新');
    return this.makeView('fw', [
      h('section', { class: 'tcard full fw-card' }, [
        h('div', { class: 'tcard-head' }, [
          h('span', { class: 'tcard-title' }, [iconEl('proc'), h('span', null, '防火墙')]),
          h('div', { class: 'spacer' }),
          this.fwBtn,
        ]),
        this.fwRes,
      ]),
    ]);
  }

  async loadFw(): Promise<void> {
    this.fwBtn.disabled = true;
    clear(this.fwRes);
    this.fwRes.append(h('div', { class: 'tempty' }, '正在读取防火墙状态…'));
    try {
      const info = await api.firewallInfo(this.termId);
      this.fwAt = Date.now();
      this.fwLast = info;
      this.renderFw(info);
    } catch (e) {
      clear(this.fwRes);
      this.fwRes.append(h('div', { class: 'tempty' }, String(e)));
    } finally {
      this.fwBtn.disabled = false;
    }
  }

  /** 一个带标题的区块 */
  private fwSection(title: string, extra: HTMLElement | null, children: HTMLElement[]): HTMLElement {
    return h('div', { class: 'fw-sec' }, [
      h('div', { class: 'fw-sec-head' }, [
        h('span', { class: 'fw-sec-title' }, title),
        h('div', { class: 'spacer' }),
        extra,
      ]),
      ...children,
    ]);
  }

  private renderFw(info: FirewallInfo): void {
    clear(this.fwRes);

    /* 状态 */
    const on = info.hasFirewalld && info.active;
    const meta: HTMLElement[] = [];
    if (info.hasFirewalld) meta.push(h('span', null, `开机自启 ${info.enabled ? '是' : '否'}`));
    if (info.zone) meta.push(h('span', null, `默认区域 ${info.zone}`));
    if (info.hasUfw) meta.push(h('span', null, 'ufw 已安装'));
    this.fwRes.append(
      h('div', { class: 'fw-status' }, [
        h('div', { class: 'fw-status-main' }, [
          h('span', { class: `fw-dot ${on ? 'on' : 'off'}` }),
          h('span', null, info.hasFirewalld ? (on ? 'firewalld 运行中' : 'firewalld 已停止') : '未安装 firewalld'),
        ]),
        meta.length ? h('div', { class: 'fw-status-meta' }, meta) : null,
      ]),
    );
    if (info.message) this.fwRes.append(h('div', { class: 'fw-note-line' }, info.message));

    /* 操作 */
    const btns = h('div', { class: 'fw-btns' });
    if (info.hasFirewalld && on) {
      btns.append(
        h('button', {
          class: 'btn sm',
          onclick: () => void this.fwAction('stop', '停止 firewalld', '停止后现有规则全部失效，被挡的端口会立刻恢复。确定？'),
        }, '停止'),
        h('button', {
          class: 'btn sm danger',
          onclick: () => void this.fwAction('stop-disable', '停止并禁止开机自启', '停止规则，并取消开机自启（重启后也不会自己起来）。确定？'),
        }, '停止并禁止自启'),
        h('button', { class: 'btn sm', onclick: () => void this.fwAction('reload', '重载规则', '') }, '重载规则'),
      );
    } else if (info.hasFirewalld) {
      btns.append(
        h('button', {
          class: 'btn sm primary',
          onclick: () => void this.fwAction('start', '启动 firewalld', '启动后只放行默认服务（通常只有 ssh），其它端口会被挡。确定？'),
        }, '启动'),
        h('button', {
          class: 'btn sm',
          onclick: () => void this.fwAction('enable', '开启并设为开机自启', '启动 firewalld 并设为开机自启。确定？'),
        }, '设为开机自启'),
      );
    }
    if (btns.childElementCount) this.fwRes.append(btns);

    /* 放行 */
    this.fwRes.append(
      this.fwSection('放行端口', null, [this.fwPortField(info), this.fwServiceRow(info), this.fwPortCheck()]),
    );

    /* iptables */
    const hideBox = h('input', { type: 'checkbox' }) as HTMLInputElement;
    hideBox.checked = this.fwHideDocker;
    hideBox.addEventListener('change', () => {
      this.fwHideDocker = hideBox.checked;
      this.renderFwRules();
    });
    this.fwSearch = h('input', { class: 'input', placeholder: '过滤：端口 / 链 / 动作' }) as HTMLInputElement;
    this.fwSearch.value = this.fwRuleQuery;
    this.fwSearch.addEventListener('input', () => {
      this.fwRuleQuery = this.fwSearch.value.trim().toLowerCase();
      this.renderFwRules();
    });
    this.fwSummary = h('button', {
      class: 'fw-summary',
      onclick: () => {
        this.fwRulesOpen = !this.fwRulesOpen;
        this.renderFwRules();
      },
    }, '');
    this.fwRulesBox = h('div', { class: 'fw-rules-block' });
    const toolbar = h('div', { class: 'fw-rules-tools' }, [this.fwSummary, h('div', { class: 'spacer' }), this.fwSearch]);
    this.fwRes.append(
      this.fwSection(
        'iptables 规则',
        h('label', { class: 'chk fw-hide' }, [hideBox, h('span', null, '隐藏 Docker')]),
        [
          h('div', { class: 'fw-note-line' }, '内核级包过滤：从上到下逐条匹配，命中即执行；Docker/K8s 会自己插链'),
          toolbar,
          this.fwRulesBox,
          info.iptables.trim()
            ? h('details', { class: 'fw-details' }, [
                h('summary', null, '原始规则'),
                h('pre', { class: 'fw-pre' }, info.iptables.trim()),
              ])
            : h('span', { class: 'fw-muted' }, ''),
        ],
      ),
    );

    if (this.fwHistory.length) {
      this.fwRes.append(
        this.fwSection(
          '最近操作',
          null,
          [h('div', { class: 'fw-history' }, this.fwHistory.slice(0, 6).map((x) => h('div', { class: 'fw-history-row' }, x)))],
        ),
      );
    }
    this.renderFwRules();
  }

  /** 端口测试：一输就知道「谁在听、防火墙放没放、有没有被拦」 */
  private fwPortCheck(): HTMLElement {
    this.fwCheckIn = h('input', { class: 'input', placeholder: '测试端口，如 8080' }) as HTMLInputElement;
    this.fwCheckIn.addEventListener('keydown', (e: Event) => {
      if ((e as KeyboardEvent).key === 'Enter') void this.runPortCheck();
    });
    this.fwCheckRes = h('div', { class: 'fw-check-res' }, '');
    return h('div', { class: 'fw-check' }, [
      h('div', { class: 'fw-form2' }, [
        this.fwCheckIn,
        h('button', { class: 'btn sm', onclick: () => void this.runPortCheck() }, '测试'),
      ]),
      this.fwCheckRes,
    ]);
  }

  private async runPortCheck(): Promise<void> {
    const port = Number(this.fwCheckIn.value.trim());
    if (!port || port < 1 || port > 65535) {
      toast('填一个 1-65535 的端口', 'error');
      return;
    }
    clear(this.fwCheckRes);
    this.fwCheckRes.append(h('span', { class: 'fw-muted' }, '检查中…'));
    try {
      const c = await api.checkPort(this.termId, port);
      clear(this.fwCheckRes);
      const line = (ok: boolean, text: string): HTMLElement =>
        h('div', { class: 'fw-check-line' }, [
          h('span', { class: `fw-check-dot${ok ? ' on' : ''}` }),
          h('span', null, text),
        ]);
      this.fwCheckRes.append(
        line(c.listening, c.listening ? `有进程在监听：${c.process || '（看不到进程名，可能需要 root）'}` : '没有进程监听这个端口'),
        line(c.firewalld.length > 0, c.firewalld.length ? `firewalld 已放行：${c.firewalld.join(' / ')}` : 'firewalld 没放行这个端口'),
      );
      if (c.blockedBy.length) {
        this.fwCheckRes.append(
          h('div', { class: 'fw-check-line' }, [
            h('span', { class: 'fw-check-dot' }),
            h('span', { class: 'fw-check-warn' }, `被 ${c.blockedBy.length} 条规则拦：${c.blockedBy[0]}`),
          ]),
        );
      }
      this.fwCheckRes.append(h('div', { class: 'fw-note-line' }, c.note));
    } catch (e) {
      clear(this.fwCheckRes);
      this.fwCheckRes.append(h('div', { class: 'fw-note-line' }, String(e)));
    }
  }

  /** 放行的端口：左边标签，右边一个下拉框（点开＝搜索 + 添加 + 逐条删除） */
  private fwPortField(info: FirewallInfo): HTMLElement {
    this.fwPop?.remove();
    this.fwPop = null;
    this.fwProto = h('select', { class: 'input pf-proto' }) as HTMLSelectElement;
    this.fwProto.append(
      h('option', { value: 'tcp' }, 'TCP'),
      h('option', { value: 'udp' }, 'UDP'),
      h('option', { value: 'both' }, 'TCP+UDP'),
    );
    this.fwPort = h('input', { class: 'input pf-input', placeholder: '8080 或 3306-3310' }) as HTMLInputElement;
    this.fwPort.addEventListener('keydown', (e: Event) => {
      if ((e as KeyboardEvent).key === 'Enter') void this.fwPortAction(false);
    });
    const search = h('input', { class: 'input pf-search', placeholder: '搜索已放行的端口…' }) as HTMLInputElement;
    const list = h('div', { class: 'pf-list' });

    const trigger = h('button', { class: 'pf-trigger' }, [
      h('span', { class: 'pf-value' }, info.ports.length ? `${info.ports.length} 个端口` : '未单独放行'),
      h('span', { class: 'pf-caret' }, '▾'),
    ]);

    const pop = h('div', { class: 'pf-pop' }, [
      h('div', { class: 'pf-add' }, [this.fwProto, this.fwPort, h('button', {
        class: 'btn primary sm',
        onclick: () => void this.fwPortAction(false),
      }, '放行')]),
      search,
      list,
    ]);
    pop.style.display = 'none';
    // 浮层挂到 body，避免被工具面板/卡片裁切，也不会被后面的元素盖住
    this.fwPop = pop;
    document.body.append(pop);

    const renderList = (): void => {
      const q = search.value.trim();
      const shown = q ? info.ports.filter((x) => x.includes(q)) : info.ports;
      clear(list);
      if (!shown.length) {
        list.append(h('div', { class: 'pf-empty' }, info.ports.length ? '没有匹配的端口' : '还没有单独放行的端口，上面输入后点「放行」'));
        return;
      }
      for (const x of shown) {
        list.append(
          h('div', { class: 'pf-item' }, [
            h('span', { class: 'pf-item-port' }, x),
            h('button', {
              class: 'btn xs danger',
              onclick: () => void this.fwPortAction(true, x),
            }, '删除'),
          ]),
        );
      }
    };

    trigger.addEventListener('click', (e) => {
      e.stopPropagation();
      const closed = pop.style.display === 'none';
      if (closed) {
        const r = trigger.getBoundingClientRect();
        const width = Math.max(280, Math.min(r.width + 60, window.innerWidth - r.left - 12));
        pop.style.position = 'fixed';
        pop.style.width = `${width}px`;
        pop.style.left = `${Math.min(r.left, window.innerWidth - width - 10)}px`;
        const below = window.innerHeight - r.bottom;
        pop.style.top = below < 260 ? `${Math.max(8, r.top - 8 - 300)}px` : `${r.bottom + 4}px`;
        pop.style.display = '';
        renderList();
        search.value = '';
        search.focus();
      } else {
        pop.style.display = 'none';
      }
    });
    search.addEventListener('input', renderList);
    pop.addEventListener('click', (e) => e.stopPropagation());
    document.addEventListener('click', () => {
      if (pop.style.display !== 'none') pop.style.display = 'none';
    });
    renderList();

    return h('div', { class: 'pf' }, [
      h('span', { class: 'pf-label' }, '放行的端口'),
      h('div', { class: 'pf-box' }, [trigger]),
    ]);
  }

  /** 已放行的服务（单条可撤销） */
  private fwServiceRow(info: FirewallInfo): HTMLElement {
    return h('div', { class: 'fw-open' }, [
      h('span', { class: 'fw-open-label' }, '服务'),
      ...(info.services.length
        ? info.services.map((x) =>
            h('span', { class: 'fw-tag removable' }, [
              h('span', null, x),
              h('button', {
                class: 'fw-tag-x',
                title: '撤销这一条',
                onclick: () => void this.fwServiceAction(x, true),
              }, '✕'),
            ]),
          )
        : [h('span', { class: 'fw-muted' }, '无')]),
      ...(info.richRules.length
        ? info.richRules.map((x) => h('span', { class: 'fw-tag' }, x))
        : []),
    ]);
  }

  /** 端口列表：收起时只显示数量，展开后有搜索 + 每条可删除 */
  private portDropdown(label: string, items: string[], onRemove?: (x: string) => void, emptyText = '无'): HTMLElement {
    const count = h('span', { class: 'pd-count' }, `${items.length} 个`);
    const caret = h('span', { class: 'pd-caret' }, '▾');
    const search = h('input', { class: 'input pd-search', placeholder: '搜索端口…' }) as HTMLInputElement;
    const list = h('div', { class: 'pd-list' });
    const body = h('div', { class: 'pd-body' }, [search, list]);
    body.style.display = 'none';

    const render = (): void => {
      const q = search.value.trim();
      const shown = q ? items.filter((x) => x.includes(q)) : items;
      clear(list);
      if (!shown.length) {
        list.append(h('div', { class: 'pd-empty' }, items.length ? '没有匹配' : emptyText));
        return;
      }
      for (const x of shown) {
        list.append(
          h('div', { class: 'pd-row' }, [
            h('span', { class: 'pd-val' }, x),
            onRemove
              ? h('button', {
                  class: 'btn xs danger',
                  title: '撤销这一条',
                  onclick: (e: Event) => {
                    e.stopPropagation();
                    onRemove(x);
                  },
                }, '删除')
              : null,
          ]),
        );
      }
    };

    const head = h('button', {
      class: 'pd-head',
      onclick: () => {
        const closed = body.style.display === 'none';
        body.style.display = closed ? '' : 'none';
        caret.textContent = closed ? '▴' : '▾';
        if (closed) {
          render();
          search.focus();
        }
      },
    }, [
      h('span', { class: 'pd-label' }, label),
      count,
      caret,
    ]);
    search.addEventListener('input', render);
    render();
    return h('div', { class: 'pd' }, [head, body]);
  }

  private async fwServiceAction(name: string, remove: boolean): Promise<void> {
    try {
      const out = await api.allowService(this.termId, name, remove);
      this.addFwHistory(`${remove ? '撤销服务' : '放行服务'} ${name}`);
      toast(out ? out.split('\n')[0] : '完成', 'ok', 5000);
    } catch (e) {
      toast(String(e), 'error', 8000);
    }
    await this.loadFw();
  }

  private addFwHistory(text: string): void {
    const now = new Date();
    const t = `${String(now.getHours()).padStart(2, '0')}:${String(now.getMinutes()).padStart(2, '0')}`;
    this.fwHistory.unshift(`${t}  ${text}`);
    if (this.fwHistory.length > 10) this.fwHistory.pop();
  }

  /** 只重画规则列表（勾选「隐藏 Docker」时用，不重新拉数据） */
  private renderFwRules(): void {
    const box = this.fwRulesBox;
    const info = this.fwLast;
    if (!box || !info) return;
    clear(box);

    const isDocker = (chain: string): boolean =>
      /^DOCKER/i.test(chain) || /^(BR-|KUBE-|CNI-)/i.test(chain);

    const all = info.rules || [];
    let base = this.fwHideDocker
      ? all.filter((r) => !isDocker(r.chain) && !/^br-|^docker|^veth/i.test(r.outIf || r.inIf || ''))
      : all;
    if (this.fwRuleQuery) {
      const q = this.fwRuleQuery;
      base = base.filter(
        (r) =>
          r.chain.toLowerCase().includes(q) ||
          r.target.toLowerCase().includes(q) ||
          r.dport.includes(q) ||
          (r.note || '').toLowerCase().includes(q) ||
          (r.outIf || '').toLowerCase().includes(q),
      );
    }

    const counts = new Map<string, number>();
    for (const r of base) counts.set(r.chain, (counts.get(r.chain) || 0) + 1);
    if (this.fwSummary) {
      const sum = [...counts.entries()].slice(0, 3).map(([c, n]) => `${c} ${n}`).join(' · ');
      this.fwSummary.textContent = `${this.fwRulesOpen ? '收起' : '展开'} ${base.length} 条${sum ? ' · ' + sum : ''}`;
      this.fwSummary.classList.toggle('open', this.fwRulesOpen);
    }
    if (!this.fwRulesOpen) return;

    if (!all.length) {
      box.append(h('div', { class: 'fw-muted' }, '没有可解析的 iptables 规则（可能用 nftables 直管）'));
      return;
    }
    if (!base.length) {
      box.append(h('div', { class: 'fw-muted' }, `当前 ${all.length} 条都被过滤掉了，改一下条件再看`));
      return;
    }

    const order: string[] = [];
    const byChain = new Map<string, typeof all>();
    for (const r of base) {
      if (!byChain.has(r.chain)) {
        byChain.set(r.chain, []);
        order.push(r.chain);
      }
      byChain.get(r.chain)!.push(r);
    }

    for (const chain of order) {
      const list = byChain.get(chain)!;
      const group = h('div', { class: 'fw-chain' }, [
        h('div', { class: 'fw-chain-name' }, [
          h('span', null, chain),
          h('span', { class: 'fw-chain-count' }, String(list.length)),
        ]),
      ]);
      for (const r of list.slice(0, 20)) {
        const cls = /ACCEPT/i.test(r.target) ? 'ok' : /DROP|REJECT/i.test(r.target) ? 'bad' : 'mute';
        group.append(
          h('div', { class: 'fw-rule', title: r.raw }, [
            h('span', { class: `fw-rule-target ${cls}` }, r.target || '—'),
            h('span', { class: 'fw-rule-note' }, r.note),
          ]),
        );
      }
      if (list.length > 20) {
        group.append(h('div', { class: 'fw-muted' }, `还有 ${list.length - 20} 条`));
      }
      box.append(group);
    }
  }

  private async fwAction(action: string, title: string, danger: string): Promise<void> {
    if (action === 'stop-disable') {
      // 能搞挂生产的按钮：要求手打 stop 才执行
      const typed = await promptText(title, `${danger}\n\n确认请输入 stop：`, '', 'stop');
      if ((typed || '').trim().toLowerCase() !== 'stop') {
        toast('已取消', 'info');
        return;
      }
    } else if (danger) {
      const ok = await confirmDialog(title, danger, { okText: '确定', danger: action !== 'reload' });
      if (!ok) return;
    }
    try {
      const out = await api.firewallAction(this.termId, action);
      this.addFwHistory(title);
      toast(out ? `${title}：${out.split('\n')[0]}` : `${title} 完成`, 'ok', 5000);
    } catch (e) {
      toast(String(e), 'error', 8000);
    }
    await this.loadFw();
  }

  private async fwPortAction(remove: boolean, one?: string): Promise<void> {
    let specs: string[] = [];
    if (one) {
      specs = [one];
    } else {
      const raw = this.fwPort.value.trim();
      if (!raw) {
        toast('先填端口，例如 8080（多个用逗号）', 'error');
        return;
      }
      const protos = this.fwProto?.value === 'both' ? ['tcp', 'udp'] : [this.fwProto?.value || 'tcp'];
      const items = raw.split(/[,，\s;]+/).filter(Boolean);
      for (const item of items) {
        if (!/^\d{1,5}(-\d{1,5})?$/.test(item)) {
          toast(`端口写法不对：${item}（只写数字或范围，如 8080、3306-3310）`, 'error', 6000);
          return;
        }
        for (const p of protos) specs.push(`${item}/${p}`);
      }
    }
    try {
      const out = await api.firewallAction(this.termId, remove ? 'remove-ports' : 'add-ports', specs.join(','));
      const last = out ? out.split('\n').filter(Boolean).slice(-1)[0] : '完成';
      toast(last, 'ok', 5000);
      if (!one) this.fwPort.value = '';
    } catch (e) {
      toast(String(e), 'error', 8000);
    }
    await this.loadFw();
  }

  async start(): Promise<void> {
    if (this.started) return;
    this.started = true;
    try {
      await api.startMonitor(this.termId);
    } catch (e) {
      this.showMessage(String(e));
    }
  }

  stop(): void {
    if (!this.started) return;
    this.started = false;
    void api.stopMonitor(this.termId).catch(() => undefined);
  }

  /* ---------- 数据更新 ---------- */

  private setText(ref: string, v: string): void {
    this.el.querySelectorAll(`[data-ref="${ref}"]`).forEach((e) => {
      (e as HTMLElement).textContent = v;
    });
  }

  private setBar(ref: string, pct: number, color: string): void {
    const p = Math.max(0, Math.min(100, pct || 0));
    this.el.querySelectorAll(`[data-ref="${ref}"]`).forEach((e) => {
      const fill = e.firstElementChild as HTMLElement | null;
      if (fill) {
        fill.style.width = `${p}%`;
        fill.style.background = color;
      }
    });
  }

  update(info: SysInfo): void {
    if (!info.supported) {
      this.showMessage(info.message || '这台主机不支持监控');
      return;
    }
    this.message.style.display = 'none';
    for (const p of Object.values(this.panels)) if (p) p.style.display = '';
    this.last = info;

    // 标题保持会话备注，主机名放到副标题
    this.setText('hostLabel', this.label);
    this.setText('hostIp', info.ip || '');
    this.setText('hostMeta', [info.hostname, `Linux ${info.kernel}`.trim(), info.cores ? `${info.cores} 核` : '']
      .filter(Boolean)
      .join(' · '));
    this.setText('bootAt', fmtBootTime(info.uptimeSec));
    this.setText('uptimeAgo', fmtDuration(info.uptimeSec));

    const memPct = info.memTotal > 0 ? (info.memUsed / info.memTotal) * 100 : 0;
    const diskPct = info.diskTotal > 0 ? (info.diskUsed / info.diskTotal) * 100 : 0;

    // 环形图：总量 + 已用
    this.setRing(
      this.rings[0],
      info.ready ? info.cpuPercent : 0,
      info.ready ? `${info.cpuPercent.toFixed(0)}%` : '…',
      `CPU · ${info.cores || '—'} 核`,
      `负载 ${info.load1.toFixed(2)}`,
    );
    this.setRing(
      this.rings[1],
      memPct,
      `${memPct.toFixed(0)}%`,
      `内存 · ${fmtBytes(info.memTotal)}`,
      `已用 ${fmtBytes(info.memUsed)}`,
    );
    this.setRing(
      this.rings[2],
      diskPct,
      `${diskPct.toFixed(0)}%`,
      `磁盘 · ${fmtBytes(info.diskTotal)}`,
      `已用 ${fmtBytes(info.diskUsed)}`,
    );

    const cpuColor = usageColor(info.cpuPercent, ACCENT.cpu);
    if (info.ready) {
      this.setText('cpuPct', `${info.cpuPercent.toFixed(0)}%`);
      this.setBar('cpuBar', info.cpuPercent, cpuColor);
      this.setText('cpuSub', `User ${info.cpuUser.toFixed(1)}% · Sys ${info.cpuSys.toFixed(1)}%`);
    } else {
      this.setText('cpuPct', '…');
      this.setText('cpuSub', '采样中…');
    }
    this.setText('userPct', `${info.cpuUser.toFixed(1)}%`);
    this.setText('sysPct', `${info.cpuSys.toFixed(1)}%`);
    this.setText('ioPct', `${info.cpuIoWait.toFixed(0)}%`);
    this.setText('cpuTemp', info.cpuTemp > 0 ? `${info.cpuTemp.toFixed(0)}°C` : 'N/A');
    this.setText('coreSub', `核心数 ${info.cores || '—'}`);
    this.setText('loadSub', `5m ${info.load5.toFixed(2)} · 15m ${info.load15.toFixed(2)}`);
    this.setText('load1', info.load1.toFixed(2));
    this.setText('load5', info.load5.toFixed(2));
    this.setText('load15', info.load15.toFixed(2));

    this.setText('memPct', `${memPct.toFixed(0)}%`);
    this.setBar('memBar', memPct, usageColor(memPct, ACCENT.mem));
    this.setText('memSub', `${fmtBytes(info.memUsed)} / ${fmtBytes(info.memTotal)}`);
    this.setText('memTotal', fmtBytes(info.memTotal));
    this.setText('memUsed', fmtBytes(info.memUsed));
    this.setText('memFree', fmtBytes(Math.max(0, info.memTotal - info.memUsed)));

    // 内存页：环形分段 + 明细
    this.setText('memDonutSub', `${fmtBytes(info.memUsed)} / ${fmtBytes(info.memTotal)}`);
    this.setText('memAvailV', fmtBytes(info.memAvail));
    this.setText('memUsedV', fmtBytes(info.memUsed));
    this.setText('memCachedV', fmtBytes(info.memCached));
    this.setText('memBuffersV', fmtBytes(info.memBuffers));
    this.setText('memFreeV', fmtBytes(info.memFree));

    const memBase = Math.max(1, info.memTotal);
    const segPct = [
      (info.memUsed / memBase) * 100,
      (info.memCached / memBase) * 100,
      (info.memFree / memBase) * 100,
    ];
    const CIRC = 2 * Math.PI * 54;
    let cum = 0;
    this.memArcs.forEach((arc, i) => {
      const pct = Math.max(0, Math.min(100, segPct[i] ?? 0));
      const len = (pct / 100) * CIRC;
      arc.setAttribute('stroke-dasharray', `${len} ${CIRC - len}`);
      arc.setAttribute('stroke-dashoffset', String(-((cum / 100) * CIRC)));
      cum += pct;
    });
    this.setWidth('memCachedVBar', (info.memCached / memBase) * 100);
    this.setWidth('memBuffersVBar', (info.memBuffers / memBase) * 100);
    this.setWidth('memFreeVBar', (info.memFree / memBase) * 100);

    const swapPct = info.swapTotal > 0 ? (info.swapUsed / info.swapTotal) * 100 : 0;
    this.setText('swapPct', info.swapTotal > 0 ? `${swapPct.toFixed(0)}%` : '无');
    this.setBar('swapBar', swapPct, usageColor(swapPct, ACCENT.mem));
    this.setText(
      'swapSub',
      info.swapTotal > 0 ? `${fmtBytes(info.swapUsed)} / ${fmtBytes(info.swapTotal)}` : '未启用交换分区',
    );

    this.setText('diskPct', `${diskPct.toFixed(0)}%`);
    this.setBar('diskBar', diskPct, usageColor(diskPct, ACCENT.disk));
    this.setText('diskSub', `${fmtBytes(info.diskUsed)} / ${fmtBytes(info.diskTotal)}`);

    // 网络页：连接数 / 句柄 / 流量 / 端口
    const states = info.connStates ?? {};
    const listen = states['LISTEN'] ?? 0;
    const estab = states['ESTAB'] ?? states['ESTABLISHED'] ?? 0;
    const tw = states['TIME-WAIT'] ?? 0;
    this.setText('connTotal', String(info.connTotal || 0));
    this.setText('connSub', `LISTEN ${listen} · TIME-WAIT ${tw}`);
    this.setText('connEstab', String(estab));
    this.setText('connTcpSub', tw > 0 ? `TIME-WAIT ${tw}` : '已建立连接');
    this.setText('fdUsed', info.fdUsed > 0 ? fmtCount(info.fdUsed) : '—');
    this.setText('fdSub', info.fdMax > 0 && info.fdMax < 1e12 ? `上限 ${fmtCount(info.fdMax)}` : '系统上限');
    this.setText('trafficRx', `↓ ${fmtRate(info.rxRate)}`);
    this.setText('trafficTx', `↑ ${fmtRate(info.txRate)}`);

    this.netHistory.push({ rx: info.rxRate, tx: info.txRate });
    if (this.netHistory.length > 60) this.netHistory.shift();
    this.drawNetChart();

    this.renderPorts(info);
    this.renderDisks(info);
    this.renderMemProcs(info);

    if (info.ready) {
      this.setText('netRx', `↓ ${fmtRate(info.rxRate)}`);
      this.setText('netTx', `↑ ${fmtRate(info.txRate)}`);
    } else {
      this.setText('netRx', '↓ 采样中');
      this.setText('netTx', '↑ 采样中');
    }

    const defRoute = (info.routes ?? []).find((r) => r.dest === 'default');
    this.setText(
      'netGw',
      defRoute
        ? `默认网关 ${defRoute.gateway || '—'} · 出口 ${defRoute.dev || '—'}${defRoute.metric ? ` · metric ${defRoute.metric}` : ''}`
        : info.gateway
          ? `默认网关 ${info.gateway}`
          : '',
    );

    this.history.push({ l1: info.load1, l5: info.load5, l15: info.load15, user: info.cpuUser, sys: info.cpuSys });
    if (this.history.length > 60) this.history.shift();
    const cur = this.series === '1' ? info.load1 : this.series === '5' ? info.load5 : info.load15;
    this.setText('loadCur', cur.toFixed(2));
    this.drawSparks();

    this.renderParts(info);
    this.renderNet(info);
    this.renderRoutes(info);
    this.renderCores(info);
    this.renderProcs(info);
  }

  private renderCores(info: SysInfo): void {
    const hosts = this.el.querySelectorAll('[data-ref="cores"]');
    const cores = info.coreList ?? [];
    hosts.forEach((host) => {
      clear(host as HTMLElement);
      if (cores.length === 0) {
        host.append(h('div', { class: 'tempty' }, '正在采样…'));
        return;
      }
      for (const c of cores) {
        const color = usageColor(c.percent, ACCENT.cpu);
        host.append(
          h('div', { class: 'core-item' }, [
            h('div', { class: 'core-top' }, [
              h('span', { class: 'core-name' }, `#${c.index}`),
              h('span', { class: 'core-pct', style: `color:${color}` }, `${c.percent.toFixed(0)}%`),
            ]),
            h('div', { class: 'core-bar' }, [
              h('div', { class: 'core-fill', style: `width:${Math.min(100, c.percent)}%;background:${color}` }),
            ]),
          ]),
        );
      }
    });
  }

  private setWidth(ref: string, pct: number): void {
    const p = Math.max(0, Math.min(100, Number.isFinite(pct) ? pct : 0));
    this.el.querySelectorAll(`[data-ref="${ref}"]`).forEach((e) => {
      (e as HTMLElement).style.width = `${p}%`;
    });
  }

  private drawNetChart(): void {
    this.el.querySelectorAll('[data-ref="netchart"]').forEach((host) => {
      clear(host as HTMLElement);
      const pts = this.netHistory;
      if (pts.length < 2) {
        host.append(h('div', { class: 'tempty' }, '正在采集流量…'));
        return;
      }
      const w = 320;
      const hgt = 96;
      const max = Math.max(1024, ...pts.map((p) => Math.max(p.rx, p.tx))) * 1.15;

      const svg = document.createElementNS(SVG_NS, 'svg');
      svg.setAttribute('viewBox', `0 0 ${w} ${hgt}`);
      svg.setAttribute('preserveAspectRatio', 'none');
      svg.setAttribute('class', 'spark-svg');

      const line = (key: 'rx' | 'tx', color: string): void => {
        const str = pts
          .map((p, i) => {
            const x = (i / (pts.length - 1)) * w;
            const v = key === 'rx' ? p.rx : p.tx;
            const y = hgt - (v / max) * (hgt - 6) - 3;
            return `${x.toFixed(1)},${y.toFixed(1)}`;
          })
          .join(' ');
        const pl = document.createElementNS(SVG_NS, 'polyline');
        pl.setAttribute('points', str);
        pl.setAttribute('fill', 'none');
        pl.setAttribute('stroke', color);
        pl.setAttribute('stroke-width', '1.6');
        pl.setAttribute('vector-effect', 'non-scaling-stroke');
        svg.append(pl);
      };

      line('rx', ACCENT.net);
      line('tx', ACCENT.mem);
      host.append(svg);
    });
  }

  private renderPorts(info: SysInfo): void {
    const ports = info.listenPorts ?? [];
    this.setText('lpCount', String(ports.length));
    const hosts = this.el.querySelectorAll('[data-ref="ports"]');
    hosts.forEach((host) => {
      clear(host as HTMLElement);
      if (ports.length === 0) {
        host.append(h('div', { class: 'tempty' }, '没有读到监听端口'));
        return;
      }
      for (const p of ports.slice(0, 80)) {
        host.append(
          h('div', { class: 'lp-row' }, [
            h('span', { class: 'lp-port' }, `:${p.port}`),
            h('span', { class: `lp-proto ${p.proto}` }, p.proto.toUpperCase()),
            h('span', { class: 'lp-proc' }, p.proc || '—'),
            h('span', { class: 'lp-pid' }, p.pid > 0 ? String(p.pid) : ''),
            h('span', { class: 'lp-addr' }, p.addr || ''),
          ]),
        );
      }
    });
  }

  private renderDisks(info: SysInfo): void {
    const parts = (info.parts ?? []).slice().sort((a, b) => b.percent - a.percent);
    const hosts = this.el.querySelectorAll('[data-ref="diskcards"]');
    hosts.forEach((host) => {
      clear(host as HTMLElement);
      if (parts.length === 0) {
        host.append(h('div', { class: 'tempty' }, '没有可用的分区信息'));
        return;
      }
      for (const p of parts) {
        const color = usageColor(p.percent, ACCENT.net);
        host.append(
          h('div', { class: 'disk-card' }, [
            h('div', { class: 'disk-head' }, [
              h('span', { class: 'disk-ico' }, [iconEl('disk')]),
              h('div', { class: 'disk-name' }, [
                h('b', null, p.mount),
                h('span', { class: 'disk-dev' }, p.device || ''),
              ]),
              h('div', { class: 'disk-pct', style: `color:${color}` }, [
                h('b', null, `${p.percent.toFixed(0)}%`),
                h('span', null, '已使用'),
              ]),
            ]),
            h('div', { class: 'disk-bar' }, [
              h('div', { class: 'disk-fill', style: `width:${Math.min(100, p.percent)}%;background:${color}` }),
            ]),
            h('div', { class: 'disk-cols' }, [
              h('div', { class: 'disk-col' }, [
                h('span', null, '已使用'),
                h('b', null, fmtBytes(p.used)),
              ]),
              h('div', { class: 'disk-col' }, [
                h('span', null, '可用'),
                h('b', { class: 'ok' }, fmtBytes(p.avail || Math.max(0, p.total - p.used))),
              ]),
              h('div', { class: 'disk-col' }, [
                h('span', null, '总计'),
                h('b', null, fmtBytes(p.total)),
              ]),
            ]),
          ]),
        );
      }
    });
  }

  private renderMemProcs(info: SysInfo): void {
    const procs = (info.memProcs ?? []).filter((p) => p.mem > 0).slice(0, 10);
    this.setText('memProcHint', procs.length > 0 ? `${procs.length} 个进程` : '');
    const hosts = this.el.querySelectorAll('[data-ref="memprocs"]');
    hosts.forEach((host) => {
      clear(host as HTMLElement);
      if (procs.length === 0) {
        host.append(h('div', { class: 'tempty' }, '没有采集到进程数据'));
        return;
      }
      for (const p of procs) {
        host.append(
          h('div', { class: 'proc-row' }, [
            h('div', { class: 'proc-top' }, [
              h('span', { class: 'proc-pid' }, String(p.pid)),
              h('span', { class: 'proc-name' }, p.name),
              h('div', { class: 'proc-metrics' }, [
                h('span', { class: 'proc-mem' }, [h('b', null, `${p.mem.toFixed(1)}%`), h('i', null, 'MEM')]),
                h('span', { class: 'proc-cpu' }, [h('b', null, `${p.cpu.toFixed(1)}%`), h('i', null, 'CPU')]),
              ]),
            ]),
            h('div', { class: 'proc-bottom' }, [
              h('span', { class: 'proc-user' }, p.user),
              h('span', { class: 'proc-cmd', title: p.cmd || p.name }, p.cmd || p.name),
            ]),
          ]),
        );
      }
    });
  }

  private async scanLarge(): Promise<void> {
    const minMB = Number(this.lfMin.value) || 100;
    const top = Number(this.lfTop.value) || 20;
    this.lfBtn.disabled = true;
    this.lfBtn.textContent = '扫描中…';
    clear(this.lfRes);
    this.lfRes.append(h('div', { class: 'tempty' }, '正在扫描，大目录可能需要几十秒…'));
    try {
      const files = await api.scanLargeFiles(this.termId, this.lfPaths.value, minMB, top);
      clear(this.lfRes);
      if (files.length === 0) {
        this.lfRes.append(h('div', { class: 'tempty' }, '没有找到符合条件的文件'));
        return;
      }
      for (const f of files) {
        this.lfRes.append(
          h('div', { class: 'lf-item' }, [
            h('span', { class: 'lf-size' }, fmtBytes(f.size)),
            h('span', { class: 'lf-path', title: f.path }, f.path),
          ]),
        );
      }
    } catch (e) {
      clear(this.lfRes);
      this.lfRes.append(h('div', { class: 'tempty error' }, String(e)));
    } finally {
      this.lfBtn.disabled = false;
      this.lfBtn.textContent = '扫描大文件';
    }
  }
  private renderProcs(info: SysInfo): void {
    const procs = (info.procs ?? []).filter((p) => p.cpu > 0).slice(0, 10);
    this.setText('procHint', procs.length > 0 ? `${procs.length} 个进程` : '');
    const hosts = this.el.querySelectorAll('[data-ref="procs"]');
    hosts.forEach((host) => {
      clear(host as HTMLElement);
      if (procs.length === 0) {
        host.append(h('div', { class: 'tempty' }, '没有采集到进程数据'));
        return;
      }
      for (const p of procs) {
        host.append(
          h('div', { class: 'proc-row' }, [
            h('div', { class: 'proc-top' }, [
              h('span', { class: 'proc-pid' }, String(p.pid)),
              h('span', { class: 'proc-name' }, p.name),
              h('div', { class: 'proc-metrics' }, [
                h('span', { class: 'proc-cpu' }, [h('b', null, `${p.cpu.toFixed(1)}%`), h('i', null, 'CPU')]),
                h('span', { class: 'proc-mem' }, [h('b', null, `${p.mem.toFixed(1)}%`), h('i', null, 'MEM')]),
              ]),
            ]),
            h('div', { class: 'proc-bottom' }, [
              h('span', { class: 'proc-user' }, p.user),
              h('span', { class: 'proc-cmd', title: p.cmd || p.name }, p.cmd || p.name),
            ]),
          ]),
        );
      }
    });
  }

  private showMessage(msg: string): void {
    for (const p of Object.values(this.panels)) if (p) p.style.display = 'none';
    this.message.style.display = '';
    this.message.textContent = msg;
  }

  private drawSparks(): void {
    const values = this.history.map((p) =>
      this.series === '1' ? p.l1 : this.series === '5' ? p.l5 : p.l15,
    );
    this.el.querySelectorAll('[data-ref="spark"]').forEach((host) => {
      clear(host as HTMLElement);
      const w = 300;
      const hgt = 64;
      const max = Math.max(1, ...values) * 1.15;

      const svg = document.createElementNS(SVG_NS, 'svg');
      svg.setAttribute('viewBox', `0 0 ${w} ${hgt}`);
      svg.setAttribute('preserveAspectRatio', 'none');
      svg.setAttribute('class', 'spark-svg');

      const pts = values.map((v, i) => {
        const x = values.length <= 1 ? 0 : (i / (values.length - 1)) * w;
        const y = hgt - (v / max) * (hgt - 6) - 3;
        return `${x.toFixed(1)},${y.toFixed(1)}`;
      });

      if (values.length > 1) {
        const area = document.createElementNS(SVG_NS, 'polygon');
        area.setAttribute('points', `0,${hgt} ${pts.join(' ')} ${w},${hgt}`);
        area.setAttribute('fill', 'rgba(91,157,255,0.16)');
        svg.append(area);
      }

      const line = document.createElementNS(SVG_NS, 'polyline');
      line.setAttribute('points', pts.join(' '));
      line.setAttribute('fill', 'none');
      line.setAttribute('stroke', ACCENT.cpu);
      line.setAttribute('stroke-width', '1.6');
      line.setAttribute('vector-effect', 'non-scaling-stroke');
      svg.append(line);

      host.append(svg);
    });

    // 处理器页：用户态 / 内核态双线
    this.el.querySelectorAll('[data-ref="cpuchart"]').forEach((host) => {
      clear(host as HTMLElement);
      const w = 320;
      const hgt = 96;
      const pts = this.history;

      const svg = document.createElementNS(SVG_NS, 'svg');
      svg.setAttribute('viewBox', `0 0 ${w} ${hgt}`);
      svg.setAttribute('preserveAspectRatio', 'none');
      svg.setAttribute('class', 'spark-svg');

      for (const y of [0.25, 0.5, 0.75]) {
        const gl = document.createElementNS(SVG_NS, 'line');
        gl.setAttribute('x1', '0');
        gl.setAttribute('x2', String(w));
        gl.setAttribute('y1', String(hgt * y));
        gl.setAttribute('y2', String(hgt * y));
        gl.setAttribute('stroke', 'rgba(255,255,255,0.06)');
        gl.setAttribute('stroke-width', '1');
        gl.setAttribute('vector-effect', 'non-scaling-stroke');
        svg.append(gl);
      }

      const line = (key: 'user' | 'sys', color: string): void => {
        if (pts.length < 2) return;
        const str = pts
          .map((p, i) => {
            const x = (i / (pts.length - 1)) * w;
            const v = Math.max(0, Math.min(100, key === 'user' ? p.user : p.sys));
            const y = hgt - (v / 100) * (hgt - 4) - 2;
            return `${x.toFixed(1)},${y.toFixed(1)}`;
          })
          .join(' ');
        const pl = document.createElementNS(SVG_NS, 'polyline');
        pl.setAttribute('points', str);
        pl.setAttribute('fill', 'none');
        pl.setAttribute('stroke', color);
        pl.setAttribute('stroke-width', '1.6');
        pl.setAttribute('stroke-linejoin', 'round');
        pl.setAttribute('vector-effect', 'non-scaling-stroke');
        svg.append(pl);
      };

      if (this.showSys) line('sys', ACCENT.mem);
      if (this.showUser) line('user', ACCENT.cpu);

      if (pts.length < 2) {
        host.append(h('div', { class: 'tempty' }, '正在采集数据…'));
        return;
      }
      host.append(svg);
    });
  }

  private renderParts(info: SysInfo): void {
    const hosts = this.el.querySelectorAll('[data-ref="parts"]');
    const parts = info.parts ?? [];
    hosts.forEach((host) => {
      clear(host as HTMLElement);
      if (parts.length === 0) {
        host.append(h('div', { class: 'tempty' }, '没有可用的分区信息'));
        return;
      }
      for (const p of parts) {
        const color = usageColor(p.percent, ACCENT.disk);
        host.append(
          h('div', { class: 'trow' }, [
            h('div', { class: 'trow-top' }, [
              h('span', { class: 'trow-name' }, p.mount),
              h('span', { class: 'trow-pct', style: `color:${color}` }, `${p.percent.toFixed(0)}%`),
            ]),
            h('div', { class: 'tbar' }, [
              h('div', { class: 'tfill', style: `width:${Math.min(100, p.percent)}%;background:${color}` }),
            ]),
            h('div', { class: 'tv-sub' }, `${fmtBytes(p.used)} / ${fmtBytes(p.total)}`),
          ]),
        );
      }
    });
  }

  private visibleNets(info: SysInfo): Array<{ name: string; ip: string; rxRate: number; txRate: number }> {
    const nets = info.net ?? [];
    return this.hideDocker ? nets.filter((n) => !DOCKER_NET.test(n.name)) : nets;
  }

  private renderNet(info: SysInfo): void {
    const hosts = this.el.querySelectorAll('[data-ref="net"]');
    const nets = this.visibleNets(info);
    const hidden = (info.net ?? []).length - nets.length;
    hosts.forEach((host) => {
      clear(host as HTMLElement);
      if (nets.length === 0) {
        host.append(h('div', { class: 'tempty' }, '没有检测到网卡'));
        return;
      }
      for (const n of nets) {
        host.append(
          h('div', { class: 'tnet' }, [
            h('div', { class: 'tnet-main' }, [
              h('span', { class: 'trow-name' }, n.name),
              h('span', { class: 'tnet-ip' }, n.ip || '无 IPv4'),
            ]),
            h('div', { class: 'tnet-rates' }, [
              h('span', { class: 'tn-rate down' }, `↓ ${fmtRate(n.rxRate)}`),
              h('span', { class: 'tn-rate up' }, `↑ ${fmtRate(n.txRate)}`),
            ]),
          ]),
        );
      }
      if (hidden > 0) {
        host.append(h('div', { class: 'tempty' }, `已隐藏 ${hidden} 个容器虚拟网卡`));
      }
    });
  }

  private visibleRoutes(info: SysInfo): Route[] {
    const routes = info.routes ?? [];
    if (!this.hideDocker) return routes;
    return routes.filter((r) => !DOCKER_NET.test(r.dev || ''));
  }

  private renderRoutes(info: SysInfo): void {
    const routes = this.visibleRoutes(info);
    const def = routes.find((r) => r.dest === 'default');
    this.setText(
      'routeHint',
      def ? `${routes.length} 条路由 · 默认出口 ${def.dev || '—'} → ${def.gateway || '—'}` : `${routes.length} 条路由`,
    );

    const hosts = this.el.querySelectorAll('[data-ref="routes"]');
    hosts.forEach((host) => {
      clear(host as HTMLElement);
      if (routes.length === 0) {
        host.append(h('div', { class: 'tempty' }, '没有读到路由表'));
        return;
      }
      for (const r of routes) {
        const isDefault = r.dest === 'default';
        host.append(
          h('div', { class: `troute${isDefault ? ' def' : ''}` }, [
            h('div', { class: 'troute-line1' }, [
              h('span', { class: 'troute-dest' }, isDefault ? 'default（默认路由）' : r.dest),
              r.metric ? h('span', { class: 'troute-metric' }, `metric ${r.metric}`) : null,
            ]),
            h('div', { class: 'troute-line2' }, [
              h('span', null, r.gateway ? `via ${r.gateway}` : '直连'),
              h('span', { class: 'troute-dev' }, r.dev ? `dev ${r.dev}` : ''),
              r.src ? h('span', null, `src ${r.src}`) : null,
            ]),
          ]),
        );
      }
    });
  }
}
