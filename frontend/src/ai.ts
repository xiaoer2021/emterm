import { api, type AIArtifact, type AIExec, type AIFileMode, type AIPermission, type AITodo, type Settings } from './api';
import { askRunPermission } from './cmd-run';
import { clear, fmtSize, h } from './dom';
import { modalOpen, openModal } from './modal';
import { renderMarkdown } from './markdown';

/** 后端发来的写操作授权请求（ai:confirm）。 */
interface AIConfirmRequest {
  id: string;
  termId: string;
  title: string;
  summary: string;
  cmds: string[];
}

export interface AIMessage {
  role: 'user' | 'ai';
  text: string;
  /** AI 这一轮实际执行过的只读命令（含被拒绝的），用来展示「它到底看了什么」。 */
  execs?: AIExec[];
  /** AI 这一轮保存/写入的文件（本机产出与远程写入），用于文件卡片展示和另存为下载。 */
  artifacts?: AIArtifact[];
}

interface ChatSnapshot {
  id: string;
  title: string;
  messages: AIMessage[];
  promptHistory: string[];
  /** 最后一次使用的时间戳（毫秒），旧数据可能没有 */
  updatedAt?: number;
  /** 这个会话里 AI 最近一次归纳的 Todo（跟随会话保存，重连 / 重启后还在） */
  todos?: AITodo[];
}

function newID(): string {
  return crypto.randomUUID?.() ?? `ai-${Date.now()}-${Math.random().toString(36).slice(2)}`;
}

/** 一段独立的 AI 会话；标题在第一条提问时自动生成。 */
export class AIChatState {
  id: string;
  title = '新对话';
  messages: AIMessage[] = [];
  promptHistory: string[] = [];
  updatedAt = Date.now();
  busy = false;
  /** AI 最近一次归纳的 Todo：跟着会话走，切换会话 / 重连后还能看到 */
  todos: AITodo[] = [];
  private listeners = new Set<() => void>();

  constructor(id?: string) {
    this.id = id ?? newID();
  }

  subscribe(fn: () => void): () => void {
    this.listeners.add(fn);
    return () => this.listeners.delete(fn);
  }

  notify(): void {
    for (const fn of this.listeners) fn();
  }

  add(role: AIMessage['role'], text: string, execs?: AIExec[], artifacts?: AIArtifact[]): void {
    if (role === 'user' && this.title === '新对话') {
      this.title = text.replace(/\s+/g, ' ').trim().slice(0, 24) || '新对话';
    }
    this.messages.push({ role, text, execs, artifacts });
    this.updatedAt = Date.now();
    this.notify();
  }

  setLast(text: string, execs?: AIExec[], artifacts?: AIArtifact[]): void {
    if (!this.messages.length) return;
    const last = this.messages[this.messages.length - 1];
    last.text = text;
    last.execs = execs?.length ? execs : undefined;
    last.artifacts = artifacts?.length ? artifacts : undefined;
    this.updatedAt = Date.now();
    this.notify();
  }

  pushHistory(prompt: string): void {
    this.promptHistory.push(prompt);
  }

  toJSON(): ChatSnapshot {
    // 命令输出可能很长，存历史时裁一下，别把 localStorage 撑爆
    const messages = this.messages.map((m) => {
      if (!m.execs?.length) return m;
      return {
        ...m,
        execs: m.execs.map((e) => ({
          ...e,
          output: e.output.length > 2000 ? `${e.output.slice(0, 2000)}\n…` : e.output,
        })),
      };
    });
    return {
      id: this.id,
      title: this.title,
      messages,
      promptHistory: this.promptHistory,
      updatedAt: this.updatedAt,
      todos: this.todos.length ? this.todos : undefined,
    };
  }

  static fromJSON(data: ChatSnapshot): AIChatState {
    const s = new AIChatState(data.id);
    s.title = data.title || '新对话';
    s.messages = Array.isArray(data.messages) ? data.messages : [];
    s.promptHistory = Array.isArray(data.promptHistory) ? data.promptHistory : [];
    s.updatedAt = typeof data.updatedAt === 'number' ? data.updatedAt : 0;
    s.todos = Array.isArray(data.todos) ? data.todos.filter((t) => !!t && typeof t.text === 'string') : [];
    return s;
  }
}

/** 一段还没有任何内容的空白会话：不落盘，也不该在标签栏里重复出现。 */
function isBlankChat(s: AIChatState): boolean {
  return s.messages.length === 0 && s.todos.length === 0 && s.promptHistory.length === 0;
}

/** 历史会话列表里的「最后使用」：完整日期 + 时间。 */
function formatUsedAt(ts: number): string {
  if (!ts) return '时间未记录';
  const d = new Date(ts);
  const p = (n: number): string => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`;
}

/** AI 会话历史在 localStorage 里的键前缀；完整键名 = 前缀 + 设备（user@host:port）+ 对话 ID。 */
const AI_HISTORY_PREFIX = 'emterm.ai.v2.';

/** 一段对话的键名。设备是 user@host:port，与 exe 文件名、数据目录都无关，只跟「连的是哪台机器」走。 */
function aiHistoryKey(device: string, chatID: string): string {
  return `${AI_HISTORY_PREFIX}${device}.${chatID}`;
}

/** 从键名里拆出设备与对话 ID；对话 ID 是 36 位的 UUID，从末尾定位不会有歧义。 */
function splitAIHistoryKey(key: string): { device: string; chatID: string } | null {
  if (!key.startsWith(AI_HISTORY_PREFIX)) return null;
  const rest = key.slice(AI_HISTORY_PREFIX.length);
  const chatID = rest.slice(-36);
  if (rest.length < 37 || rest[rest.length - 37] !== '.' || !/^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$/.test(chatID)) {
    return null;
  }
  return { device: rest.slice(0, -37), chatID };
}

/** 每个终端标签持有多段 AI 会话，侧边栏与 Ctrl+Space 弹窗共享当前那段。
 *  历史按「设备 + 对话 ID」逐条存：同一台机器的对话都在这里，换 exe 文件名、升级、改数据目录都不受影响。 */
export class AIStore {
  sessions: AIChatState[] = [];
  activeId = '';
  private listeners = new Set<() => void>();
  private device: string;

  /** device 是这台设备的标识（user@host:port）；同一台设备的所有对话都归在它下面。 */
  constructor(device: string) {
    this.device = device;
    for (let i = 0; i < localStorage.length; i++) {
      const key = localStorage.key(i);
      if (!key) continue;
      const parsed = splitAIHistoryKey(key);
      if (!parsed || parsed.device !== device) continue;
      try {
        const data: unknown = JSON.parse(localStorage.getItem(key) ?? 'null');
        if (!data || typeof data !== 'object' || !Array.isArray((data as ChatSnapshot).messages)) continue;
        this.sessions.push(AIChatState.fromJSON(data as ChatSnapshot));
      } catch {
        /* 坏数据跳过 */
      }
    }
    // 新的在前；没记录时间的排最后
    this.sessions.sort((a, b) => (b.updatedAt || 0) - (a.updatedAt || 0));
    // 旧版本可能留下空的「新对话」记录，读进来时丢掉，标签栏只保留真正用过的会话
    this.sessions = this.sessions.filter((s) => !isBlankChat(s));
    if (!this.sessions.length) this.sessions = [new AIChatState()];
    this.activeId = this.sessions[0].id;
  }

  get active(): AIChatState {
    return this.sessions.find((s) => s.id === this.activeId) ?? this.sessions[0];
  }

  subscribe(fn: () => void): () => void {
    this.listeners.add(fn);
    return () => this.listeners.delete(fn);
  }

  /** 把一段对话写进 localStorage（键 = 前缀 + 设备 + 对话 ID）。
   *  还没有任何内容的新对话不落盘，免得 localStorage 里堆一堆空会话。 */
  private save(s: AIChatState): void {
    try {
      const key = aiHistoryKey(this.device, s.id);
      if (!s.messages.length && !s.todos.length && !s.promptHistory.length) {
        localStorage.removeItem(key);
        return;
      }
      localStorage.setItem(key, JSON.stringify(s.toJSON()));
    } catch {
      /* ignore quota */
    }
  }

  /** 保存当前对话并通知订阅者。每段对话各存各的键，互不覆盖。 */
  notify(save = true): void {
    if (save) this.save(this.active);
    for (const fn of this.listeners) fn();
  }

  newSession(): void {
    // 已经有一段空白会话就复用它并置顶，避免点「＋」/ 按 Ctrl+Space 堆出多个空白「新对话」
    const blank = this.sessions.find((s) => isBlankChat(s));
    if (blank) {
      this.sessions = [blank, ...this.sessions.filter((s) => s !== blank)];
      this.activeId = blank.id;
      this.notify(false);
      return;
    }
    const s = new AIChatState();
    this.sessions.unshift(s);
    this.activeId = s.id;
    this.notify();
  }

  select(id: string): void {
    if (this.activeId === id) return;
    this.activeId = id;
    this.notify(false);
  }

  closeSession(id: string): void {
    if (this.sessions.length === 1) {
      this.sessions = [new AIChatState()];
      this.activeId = this.sessions[0].id;
    } else {
      const i = this.sessions.findIndex((s) => s.id === id);
      if (i < 0) return;
      this.sessions.splice(i, 1);
      if (this.activeId === id) {
        this.activeId = this.sessions[Math.max(0, i - 1)].id;
      }
    }
    try {
      localStorage.removeItem(aiHistoryKey(this.device, id));
    } catch {
      /* ignore */
    }
    this.notify();
  }
}

const QUICK_PROMPTS = [
  '帮我安装一下 Docker',
  '看看磁盘空间都被谁占了',
  'Nginx 502 怎么排查',
  '查一下最近登录失败的 IP',
  '防火墙放通 8080 端口',
  '哪个进程占 CPU 最高',
  'Docker 容器起不来怎么办',
  'MySQL 连接数满了怎么处理',
  'SSL 证书还有多久过期',
  '找一下超过 500MB 的大文件',
  '系统负载高怎么定位',
  '给我一份日常巡检命令',
];

/** 当前连接的会话，显示在 AI 输入框上方：备注 + IP。 */
export interface AISessionInfo {
  /** 备注名 */
  name: string;
  /** 主机地址（IP 或域名） */
  host: string;
  /** user@host:port，用作悬浮提示 */
  addr?: string;
  online?: boolean;
}

export interface AIPanelOptions {
  store: AIStore;
  /** 当前终端 ID，AI 要在这个会话里执行只读命令 */
  termId: string;
  getSettings: () => Settings;
  saveSettings: (next: Settings) => Promise<void>;
  /** 当前终端的会话信息、目录和最近输出 */
  context: () => string;
  /** 当前连接的会话（备注 + IP），显示在输入框上方 */
  session?: () => AISessionInfo;
  /** 把代码块内容填进当前终端，不自动回车 */
  sendToTerminal: (text: string) => void;
  /** 运行命令：先弹权限确认，同意后逐条写进终端执行；返回是否真的开始运行 */
  runCommands: (cmds: string[], meta: { title: string; summary: string }) => Promise<boolean>;
  /** AI 归纳出 Todo 时通知（同步到会话状态与其他 AI 面板） */
  onTodos?: (todos: AITodo[]) => void;
  /** 面板创建时的初始 Todo（切换会话或重新打开弹窗时沿用） */
  initialTodos?: AITodo[];
  toast: (message: string, kind?: 'info' | 'ok' | 'error') => void;
  openConfig: () => void;
  onClose?: () => void;
  dialogMode?: boolean;
}

/** AI 四档权限：每次询问 / 自动接收编辑（默认）/ 计划模式 / 完全访问。 */
export const AI_PERMISSIONS: Array<{ value: AIPermission; label: string; hint: string }> = [
  {
    value: 'ask',
    label: '每次询问',
    hint: 'AI 请求执行任何命令或写文件前，都会先弹授权框等你点允许',
  },
  {
    value: 'auto',
    label: '自动接收编辑（默认）',
    hint: '查看和编辑类操作（含 2>&1 等描述符重定向）直接执行；删除、清空、卸载、安装、启停服务等真正风险操作才会先弹授权框',
  },
  {
    value: 'plan',
    label: '计划模式',
    hint: '只输出方案和 Todo，不在设备上执行任何操作',
  },
  {
    value: 'full',
    label: '完全访问',
    hint: '查看、编辑、删除、安装等所有操作直接执行，不再弹授权框',
  },
];

const PERM_KEY = 'emterm.ai.permission';
const LEGACY_ALLOW_KEY = 'emterm.ai.allowExec';

function normalizePermission(raw: string | null): AIPermission {
  if (raw === 'ask' || raw === 'auto' || raw === 'plan' || raw === 'full') return raw;
  return 'auto';
}

// AI 权限每次打开都是「自动接收编辑」，不记住上次选的档位。
// 权限决定 AI 能不能直接在设备上执行命令，不该因为上次选过就一直放开 / 一直锁着。
// 运行期间用户临时切的档位只在这次运行里有效（所有 AI 面板共用），重启后回到默认。
const DEFAULT_PERMISSION: AIPermission = 'auto';
let currentPermission: AIPermission = DEFAULT_PERMISSION;

// 清掉历次版本存下来的权限档位，免得旧值一直留在数据里
for (const k of [PERM_KEY, LEGACY_ALLOW_KEY]) {
  try {
    if (localStorage.getItem(k) !== null) localStorage.removeItem(k);
  } catch {
    /* ignore */
  }
}

/** AI 这一轮看过的命令：默认收起，点开能看到真实输出。 */
const EXEC_KIND_LABEL: Record<string, string> = {
  read: '查看',
  edit: '编辑',
  risk: '风险',
  write: '写入',
  save: '保存',
};

/** 文件卡片左侧的图标：用内联 SVG，跟随主题文字颜色，不依赖字体或图片资源。 */
const FILE_ICON_SVG =
  '<svg viewBox="0 0 24 24" width="22" height="22" fill="none" stroke="currentColor" stroke-width="1.6" '
  + 'stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">'
  + '<path d="M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8z"/>'
  + '<path d="M14 3v5h5"/><path d="M9 13h6M9 17h4"/></svg>';

/** 渲染 AI 产出文件卡片：左侧图标 + 文件名，下方大小与用途，右侧居中的按钮。
 * 本机文件本来就在这台电脑上，按钮是「打开」（默认程序直接打开）；服务器文件是「下载」（另存为）。 */
function renderArtifacts(
  artifacts: AIArtifact[],
  onOpen: (a: AIArtifact, btn: HTMLButtonElement) => void,
  onSave: (a: AIArtifact, btn: HTMLButtonElement) => void,
): HTMLElement {
  const cards = artifacts.map((a) => {
    const btn = h(
      'button',
      a.remote
        ? {
            class: 'ai-file-btn ai-file-dl',
            title: '下载到本机（另存为，完成后打开所在文件夹）',
            onclick: () => onSave(a, btn),
          }
        : {
            class: 'ai-file-btn ai-file-open',
            title: `用默认程序打开：${a.path || a.name}`,
            onclick: () => onOpen(a, btn),
          },
      a.remote ? '下载' : '打开',
    ) as HTMLButtonElement;
    const meta: HTMLElement[] = [h('span', { class: 'ai-file-size' }, fmtSize(a.size))];
    if (a.desc) meta.push(h('span', { class: 'ai-file-desc', title: a.desc }, a.desc));
    const location = a.remote ? '服务器' : '本机';
    return h('div', { class: 'ai-file' }, [
      h('div', { class: 'ai-file-main' }, [
        h('span', { class: 'ai-file-ico', html: FILE_ICON_SVG, title: location }),
        h('div', { class: 'ai-file-info' }, [
          h('div', { class: 'ai-file-name', title: a.path || a.name }, a.name),
          h('div', { class: 'ai-file-meta' }, meta),
        ]),
      ]),
      h('div', { class: 'ai-file-side' }, [btn]),
    ]);
  });
  return h('div', { class: 'ai-files' }, cards);
}

function renderExecs(execs: AIExec[]): HTMLElement {
  const kindCounts: Record<string, number> = {};
  let deniedCount = 0;
  let failCount = 0;
  const rows = execs.map((e) => {
    const ran = !e.denied;
    const kind = EXEC_KIND_LABEL[e.kind ?? ''] ?? (ran ? '执行' : '操作');
    kindCounts[kind] = (kindCounts[kind] ?? 0) + 1;
    if (!ran) deniedCount++;
    const failed = !!e.err;
    if (ran && failed) failCount++;
    const badgeText = ran ? (failed ? '失败' : '成功') : '未执行';
    const head = h('summary', { class: 'ai-exec-head' }, [
      h('span', { class: `ai-exec-kind kind-${e.kind ?? 'exec'}` }, kind),
      h('span', { class: `ai-exec-badge${ran ? (failed ? ' fail' : ' ok') : ' deny'}` }, badgeText),
      h('code', { class: 'ai-exec-cmd' }, e.cmd),
    ]);
    const body: HTMLElement[] = [];
    if (e.denied) body.push(h('div', { class: 'ai-exec-note' }, `没有执行：${e.denied}`));
    if (e.output) body.push(h('pre', { class: 'ai-exec-out' }, e.output.trimEnd()));
    if (e.err) body.push(h('div', { class: 'ai-exec-note' }, e.err));
    return h('details', { class: 'ai-exec' }, [head, ...body]);
  });
  const meta: HTMLElement[] = [];
  for (const [label, n] of Object.entries(kindCounts)) {
    meta.push(h('span', { class: 'ai-exec-meta-item' }, `${label} ${n}`));
  }
  if (deniedCount > 0) meta.push(h('span', { class: 'ai-exec-meta-item deny' }, `未执行 ${deniedCount}`));
  if (failCount > 0) meta.push(h('span', { class: 'ai-exec-meta-item fail' }, `失败 ${failCount}`));
  // 整组默认收起：命令多的时候不会把上面的结论挤出屏幕，点标题再展开看每条命令和真实输出
  return h('details', { class: 'ai-exec-group' }, [
    h('summary', { class: 'ai-exec-title' }, [
      h('span', { class: 'ai-exec-summary' }, `AI 实际操作了 ${execs.length} 条`),
      meta.length ? h('span', { class: 'ai-exec-meta' }, meta) : null,
    ]),
    h('div', { class: 'ai-exec-list' }, rows),
  ]);
}

/** 所有存活的 AI 面板共享事件监听，避免多个标签互相覆盖。 */
const livePanels = new Set<AIPanel>();
let execBusBound = false;

function bindExecBus(panel: AIPanel): void {
  livePanels.add(panel);
  if (execBusBound) return;
  try {
    window.runtime?.EventsOn?.('ai:exec', (...args) => {
      const cmd = String(args[0] ?? '').trim();
      for (const p of livePanels) p.hintExec(cmd);
    });
    // 这次 AI 处理已经结束：Todo 里不该再有转圈的步骤
    window.runtime?.EventsOn?.('ai:todo-done', (...args) => {
      const termId = String((args[0] as { termId?: string } | undefined)?.termId ?? '');
      for (const p of livePanels) {
        if (!termId || p.ownsTerm(termId)) p.markTodoIdle();
      }
    });
    // AI 请求执行写操作：只有对应终端的那个面板出来弹授权框
    window.runtime?.EventsOn?.('ai:confirm', (...args) => {
      const req = (args[0] ?? null) as AIConfirmRequest | null;
      if (!req?.id || !Array.isArray(req.cmds) || !req.cmds.length) return;
      const owner = [...livePanels].find((p) => p.ownsTerm(req.termId));
      if (!owner) {
        // 找不到对应 AI 面板（比如弹窗已关闭或工具面板切走）时也必须弹框，
        // 不能静默拒绝，否则用户看到的就是「压根没有弹窗」。
        void showStandaloneConfirm(req);
        return;
      }
      void owner.handleConfirm(req);
    });
    execBusBound = true;
  } catch {
    /* 非 Wails 环境（smoke 测试）忽略 */
  }
}

/** 没有对应 AI 面板时的兜底授权弹框：弹窗里直接回给后端。 */
async function showStandaloneConfirm(req: AIConfirmRequest): Promise<void> {
  const allow = await askRunPermission({
    commands: req.cmds,
    title: req.title || 'AI 请求执行操作',
    summary: req.summary,
  });
  try {
    await api.aiConfirm(req.id, allow);
  } catch {
    /* 后端已经超时放弃，忽略 */
  }
}

/** AI 对话视图：侧边栏有会话管理，弹窗只有搜索栏和结果卡片。 */
export class AIPanel {
  readonly el: HTMLElement;

  private opts: AIPanelOptions;
  private input: HTMLTextAreaElement;
  private log: HTMLElement;
  private logWrap: HTMLElement;
  private backBottomBtn: HTMLButtonElement;
  private stickBottom = true;
  private sendBtn: HTMLButtonElement;
  private modelSel: HTMLSelectElement;
  private withContext: HTMLInputElement;
  private permSel: HTMLSelectElement;
  private permission: AIPermission = currentPermission;
  private targetEl: HTMLElement;
  private targetName: HTMLElement;
  private targetHost: HTMLElement;
  private histEl: HTMLElement | null = null;
  private histBtn: HTMLButtonElement | null = null;
  private historyView: HTMLElement;
  private historyOpen = false;
  private histQuery = '';
  private stopping = false;
  private unsubStore: () => void;
  private unsubChat: () => void;
  private activeChatID = '';
  private historyAt = 0;
  private todoOpen = false;
  private todoFloat: HTMLElement;
  private todoHead: HTMLButtonElement;
  private todoSummary: HTMLElement;
  private todoList: HTMLElement;

  constructor(opts: AIPanelOptions) {
    this.opts = opts;

    this.input = h('textarea', {
      class: 'ai-input',
      rows: '2',
      spellcheck: 'false',
      placeholder: '输入你要 AI 帮忙处理的事…  Enter 发送 / Shift+Enter 换行',
      onkeydown: (e) => this.onInputKey(e as KeyboardEvent),
    }) as HTMLTextAreaElement;
    this.input.addEventListener('input', () => this.updateSendButton());

    this.withContext = h('input', {
      type: 'checkbox',
      checked: true,
      title: '附带会话信息、远程当前目录、选中文本和最近终端输出',
    }) as HTMLInputElement;

    // 四档权限：每次询问 / 自动接收编辑（默认）/ 计划模式 / 完全访问
    this.permSel = h('select', {
      class: 'ai-perm-sel',
      title: 'AI 权限：决定哪些操作直接执行、哪些先弹授权框',
    }) as HTMLSelectElement;
    for (const p of AI_PERMISSIONS) {
      this.permSel.append(h('option', { value: p.value }, p.label));
    }
    // 浏览器可能自动恢复上次的表单值 / 自动填充，这类非用户操作也会触发 change。
    // 权限等级决定 AI 能不能直接在设备上执行命令，绝不能被这种「幽灵事件」改掉：
    // 只有用户亲手改了下拉框才生效。
    this.permSel.autocomplete = 'off';
    this.permission = currentPermission;
    this.permSel.value = this.permission;
    this.applyPermTitle();
    this.permSel.addEventListener('change', (e) => {
      const next = normalizePermission(this.permSel.value);
      if (!e.isTrusted || next === this.permission) {
        this.permSel.value = this.permission;
        return;
      }
      // 所有 AI 面板（侧栏、Ctrl+Space 弹窗）共用同一个档位
      currentPermission = next;
      this.permission = next;
      this.applyPermTitle();
      for (const other of livePanels) {
        if (other !== this) other.syncPermission();
      }
      this.opts.toast(`AI 权限已切换为「${AI_PERMISSIONS.find((p) => p.value === this.permission)?.label ?? this.permission}」`, 'ok');
    });

    this.modelSel = h('select', { class: 'ai-model-sel', title: '切换模型' }) as HTMLSelectElement;
    this.modelSel.addEventListener('change', () => {
      const next = { ...this.opts.getSettings(), aiModel: this.modelSel.value };
      void this.opts.saveSettings(next);
      this.opts.toast(`已切换到 ${this.modelSel.value}`, 'ok');
    });

    this.sendBtn = h('button', {
      class: 'ai-send-btn',
      type: 'button',
      title: '发送（Enter）',
      'aria-label': '发送',
      onclick: () => this.onSendClick(),
    }, [
      h('span', {
        class: 'ai-send-icon',
        'aria-hidden': 'true',
        html: '<svg viewBox="0 0 24 24" width="15" height="15" fill="currentColor" aria-hidden="true"><path d="M12 2 4.6 20.1a.6.6 0 0 0 .82.78L12 18.2l6.58 2.68a.6.6 0 0 0 .82-.78z"/></svg>',
      }),
      h('span', { class: 'ai-stop-icon', 'aria-hidden': 'true' }),
    ]) as HTMLButtonElement;

    // 输入框上方的悬浮 Todo：默认收起只显示进度摘要，点开看完整步骤
    this.todoSummary = h('span', { class: 'todo-summary' });
    this.todoHead = h('button', {
      class: 'ai-todo-head',
      type: 'button',
      title: '展开 Todo 列表',
      'aria-expanded': 'false',
      onclick: () => this.toggleTodo(),
    }, [
      h('span', {
        class: 'ai-todo-caret',
        'aria-hidden': 'true',
        html: '<svg viewBox="0 0 24 24" width="12" height="12" fill="none" stroke="currentColor" stroke-width="2.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M5.5 8.5 12 15l6.5-6.5"/></svg>',
      }),
      h('span', { class: 'ai-todo-label' }, 'Todo'),
      this.todoSummary,
    ]) as HTMLButtonElement;
    this.todoList = h('div', { class: 'todo-list ai-todo-list' });
    this.todoFloat = h('div', { class: 'ai-todo-float', hidden: true }, [this.todoHead, this.todoList]);

    // 输入框上方那一条「当前会话」：备注 + IP，像悬浮工具栏一样贴着输入框
    this.targetName = h('span', { class: 'ai-target-name' });
    this.targetHost = h('span', { class: 'ai-target-host' });
    this.targetEl = h('div', { class: 'ai-target' }, [
      h('span', { class: 'ai-target-dot' }),
      h('span', { class: 'ai-target-label' }, '当前会话'),
      this.targetName,
      this.targetHost,
    ]);

    // Ctrl+Space 弹窗复刻旧搜索框：只有输入框和右侧发送，没有配置/模型/上下文开关
    const bar: HTMLElement[] = opts.dialogMode
      ? [this.permSel]
      : [
          h('label', { class: 'ai-ctx-label' }, [this.withContext, h('span', null, '附带终端上下文')]),
          this.permSel,
          h('div', { class: 'spacer' }),
          this.modelSel,
          h('button', {
            class: 'btn ai-cfg-toggle',
            title: '配置 AI 模型地址',
            onclick: () => this.opts.openConfig(),
          }, '配置'),
        ];
    if (!opts.dialogMode && opts.onClose) {
      bar.push(h('button', { class: 'btn icon', title: '关闭', onclick: opts.onClose }, '✕'));
    }

    this.log = h('div', { class: `ai-log${opts.dialogMode ? ' palette-list' : ''}` });
    this.backBottomBtn = h('button', {
      class: 'ai-back-bottom',
      type: 'button',
      title: '回到底部',
      onclick: () => {
        this.stickBottom = true;
        this.log.scrollTo({ top: this.log.scrollHeight, behavior: 'smooth' });
        window.setTimeout(() => this.updateBackBottom(), 260);
      },
    }, [
      h('span', {
        class: 'ai-back-icon',
        'aria-hidden': 'true',
        html: '<svg viewBox="0 0 24 24" width="20" height="20" fill="none" stroke="currentColor" stroke-width="2.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M5.5 8.5 12 15l6.5-6.5"/></svg>',
      }),
    ]) as HTMLButtonElement;
    this.log.addEventListener('scroll', () => {
      const dist = this.log.scrollHeight - this.log.scrollTop - this.log.clientHeight;
      this.stickBottom = dist <= 36;
      this.updateBackBottom();
    });
    this.logWrap = h('div', { class: 'ai-log-wrap' }, [this.log, this.backBottomBtn]);
    this.historyView = h('div', { class: 'ai-history-view' });
    const children: HTMLElement[] = [];
    if (!opts.dialogMode) {
      children.push(this.buildHeader());
    }
    children.push(
      this.targetEl,
      h('div', { class: 'ai-compose' }, [
        this.todoFloat,
        h('div', { class: 'ai-query' }, [
          h('div', { class: 'ai-input-wrap' }, [this.input, this.sendBtn]),
          h('div', { class: 'ai-query-bar' }, bar),
        ]),
      ]),
      this.logWrap,
      this.historyView,
    );
    this.el = h('div', { class: `ai-pane${opts.dialogMode ? ' dialog-mode' : ''}` }, children);

    this.unsubStore = opts.store.subscribe(() => this.onStoreChange());
    this.unsubChat = opts.store.active.subscribe(() => this.render());
    this.activeChatID = opts.store.active.id;
    this.historyAt = opts.store.active.promptHistory.length;
    this.bindExecEvents();
    this.refreshModels();
    this.setTodos(opts.initialTodos ?? []);
    this.render();
  }

  private get todos(): AITodo[] {
    return this.opts.store.active.todos;
  }

  /** 更新 AI 归纳的 Todo：悬浮列表默认收起只显示进度，点开显示全部步骤。
   *  Todo 跟着当前 AI 会话保存，切换会话、断开重连、重启软件后还在。 */
  setTodos(todos: AITodo[]): void {
    this.opts.store.active.todos = Array.isArray(todos) ? todos.filter((t) => !!t && typeof t.text === 'string') : [];
    if (!this.todos.length) this.todoOpen = false;
    this.opts.store.notify();
    this.renderTodos();
  }

  /** 后端通知这次 AI 处理已经结束：即使 Todo 没变化，转圈也必须停下来。 */
  markTodoIdle(): void {
    const state = this.opts.store.active;
    // 兜底：后端已经落实过状态，这里再保险一次，列表里不该残留「进行中」
    if (state.busy || !state.todos.some((t) => t.status === 'doing')) return;
    state.todos = state.todos.map((t) => (t.status === 'doing' ? { ...t, status: 'pending' } : t));
    this.opts.store.notify();
    this.renderTodos();
  }

  private toggleTodo(): void {
    if (!this.todos.length) return;
    this.todoOpen = !this.todoOpen;
    this.applyTodoOpen();
  }

  private applyTodoOpen(): void {
    this.todoFloat.classList.toggle('open', this.todoOpen);
    this.todoFloat.dataset.open = this.todoOpen ? 'true' : 'false';
    this.todoHead.setAttribute('aria-expanded', this.todoOpen ? 'true' : 'false');
    this.todoHead.title = this.todoOpen ? '收起 Todo 列表' : '展开 Todo 列表';
  }

  private renderTodos(): void {
    if (!this.todoList) return;
    clear(this.todoList);
    const todos = this.todos;
    if (!todos.length) {
      this.todoFloat.hidden = true;
      this.todoSummary.textContent = '';
      this.todoSummary.title = '';
      this.applyTodoOpen();
      return;
    }
    this.todoFloat.hidden = false;
    // AI 已经不在处理时，「进行中」的步骤不再转圈（显示成未完成），避免一直加载的假象
    const running = this.opts.store.active.busy;
    this.todoFloat.classList.toggle('idle', !running);
    const counts = { done: 0, failed: 0, doing: 0, pending: 0 } as Record<string, number>;
    const statusOf = (t: AITodo): string => (['done', 'failed', 'doing'].includes(t.status) ? t.status : 'pending');
    for (const t of todos) {
      const st = statusOf(t);
      counts[st] = (counts[st] ?? 0) + 1;
    }
    const parts = [`${counts.done}/${todos.length} 完成`];
    if (counts.doing) parts.push(running ? `进行中 ${counts.doing}` : `未完成 ${counts.doing}`);
    if (counts.pending) parts.push(`待处理 ${counts.pending}`);
    if (counts.failed) parts.push(`失败 ${counts.failed}`);
    const summary = parts.join(' · ');
    this.todoSummary.textContent = summary;
    this.todoSummary.title = summary;
    const icons: Record<string, string> = { pending: '○', doing: '◐', done: '✓', failed: '✕' };
    const labels: Record<string, string> = { pending: '待处理', doing: '进行中', done: '成功', failed: '失败' };
    todos.forEach((t, i) => {
      const st = statusOf(t);
      this.todoList.append(h('div', { class: `todo-row ${st}`, 'data-status': st }, [
        h('span', { class: 'todo-step' }, String(i + 1)),
        h('span', { class: 'todo-icon' }, icons[st] ?? '○'),
        h('div', { class: 'todo-main' }, [
          h('div', { class: 'todo-text' }, t.text),
          h('div', { class: 'todo-state' }, st === 'doing' && !running ? '未完成' : (labels[st] ?? st)),
        ]),
      ]));
    });
    this.applyTodoOpen();
  }

  /** 后端每执行一条只读命令就发 ai:exec，把「正在思考」改成「正在执行 xxx」。 */
  private bindExecEvents(): void {
    bindExecBus(this);
  }

  /** 这个面板是不是在管某个终端（ai:confirm 用来找该谁弹框）。 */
  ownsTerm(termId: string): boolean {
    return !!termId && this.opts.termId === termId;
  }

  /** AI 想执行写操作：弹权限框，把用户的选择回给后端。 */
  async handleConfirm(req: AIConfirmRequest): Promise<void> {
    const state = this.opts.store.active;
    const setWait = (text: string): void => {
      if (!state.busy) return;
      const last = state.messages[state.messages.length - 1];
      if (last?.role !== 'ai') return;
      last.text = text;
      state.notify();
    };
    setWait(`AI 想执行 ${req.cmds.length} 条命令，等你授权…`);

    const info = this.opts.session?.();
    const host = info
      ? (info.addr ? `${info.name}（${info.addr}）` : info.name)
      : undefined;
    const allow = await askRunPermission({
      commands: req.cmds,
      title: req.title || state.title,
      summary: req.summary,
      host,
    });

    setWait('AI 正在思考…');
    try {
      await api.aiConfirm(req.id, allow);
    } catch {
      /* 后端已经超时放弃，忽略 */
    }
  }

  /** 供 ai:exec 事件调用：只在等回答时改写最后一条气泡。 */
  hintExec(cmd: string): void {
    const state = this.opts.store.active;
    if (!state.busy || !cmd) return;
    const last = state.messages[state.messages.length - 1];
    if (last?.role !== 'ai') return;
    last.text = `AI 正在思考…（执行 ${cmd}）`;
    state.notify();
  }

  focus(): void {
    this.refreshModels();
    this.renderTarget();
    this.input.focus();
  }

  dispose(): void {
    this.unsubStore();
    this.unsubChat();
    livePanels.delete(this);
  }

  private applyPermTitle(): void {
    const p = AI_PERMISSIONS.find((x) => x.value === this.permission);
    this.permSel.title = p ? `${p.label}：${p.hint}` : 'AI 权限';
    this.permSel.classList.toggle('plan', this.permission === 'plan');
    this.permSel.classList.toggle('full', this.permission === 'full');
  }

  /** 别的面板改了权限档位，这里跟着变。 */
  private syncPermission(): void {
    if (this.permission === currentPermission) return;
    this.permission = currentPermission;
    this.permSel.value = currentPermission;
    this.applyPermTitle();
  }

  private updateBackBottom(): void {
    const dist = this.log.scrollHeight - this.log.scrollTop - this.log.clientHeight;
    const show = dist > 48;
    this.backBottomBtn.classList.toggle('show', show);
  }

  /** 历史会话：点右上角按钮把 AI 会话区切换成内嵌历史列表，再点条目打开。 */
  private toggleHistory(): void {
    if (this.historyOpen) {
      this.closeHistory();
      return;
    }
    this.historyOpen = true;
    this.el.classList.add('history-open');
    this.histBtn?.classList.add('active');
    this.renderHistory();
    this.updateSendButton();
  }

  private closeHistory(): void {
    if (!this.historyOpen) return;
    this.historyOpen = false;
    this.el.classList.remove('history-open');
    this.histBtn?.classList.remove('active');
    this.input.focus();
    this.render();
  }

  /** 绘制内嵌历史列表：显示最后使用日期+时间，点一条直接打开该会话。 */
  private renderHistory(): void {
    const store = this.opts.store;
    clear(this.historyView);
    const search = h('input', {
      class: 'input ai-hist-search',
      placeholder: '搜索历史会话…',
      autocomplete: 'off',
    }) as HTMLInputElement;
    search.value = this.histQuery;
    const list = h('div', { class: 'ai-hist-list' });
    const paint = (): void => {
      clear(list);
      const q = this.histQuery.trim().toLowerCase();
      const items = store.sessions
        .filter((x) => {
          if (!q) return true;
          if (x.title.toLowerCase().includes(q)) return true;
          return x.messages.some((msg) => msg.text.toLowerCase().includes(q));
        })
        .slice()
        .sort((a, b) => (b.updatedAt || 0) - (a.updatedAt || 0));
      if (!items.length) {
        list.append(h('div', { class: 'ai-hist-empty' }, q ? '没有匹配的历史会话' : '还没有历史会话'));
        return;
      }
      for (const item of items) {
        const last = item.messages.filter((msg) => msg.role === 'ai' && !msg.text.startsWith('AI 正在')).pop()
          ?? item.messages[item.messages.length - 1];
        const preview = (last?.text ?? '').replace(/\s+/g, ' ').replace(/[`#*>]/g, '').trim();
        list.append(h('button', {
          class: `ai-hist-item${item.id === store.active.id ? ' active' : ''}`,
          type: 'button',
          onclick: () => {
            this.historyOpen = false;
            this.el.classList.remove('history-open');
            this.histBtn?.classList.remove('active');
            store.select(item.id);
            this.input.focus();
            this.render();
          },
        }, [
          h('div', { class: 'ai-hist-top' }, [
            h('span', { class: 'ai-hist-title' }, item.title || '新对话'),
            h('span', { class: 'ai-hist-count' }, `${item.messages.length} 条消息`),
            h('span', { class: 'ai-hist-when', title: '最后使用时间' }, formatUsedAt(item.updatedAt)),
          ]),
          h('div', { class: 'ai-hist-preview' }, preview ? (preview.length > 90 ? `${preview.slice(0, 90)}…` : preview) : '还没有消息'),
        ]));
      }
    };
    search.addEventListener('input', () => {
      this.histQuery = search.value;
      paint();
    });
    paint();
    this.historyView.append(
      h('div', { class: 'ai-hist-bar' }, [
        h('button', {
          class: 'btn ai-hist-back',
          title: '返回当前对话',
          onclick: () => this.closeHistory(),
        }, '← 返回对话'),
        h('div', { class: 'ai-hist-heading' }, '历史会话'),
      ]),
      h('div', { class: 'ai-hist-tip' }, '点一条即可打开那段对话；对话按「连接的设备」分别保存在本机，换版本、改程序名都不会丢。'),
      search,
      list,
    );
    window.setTimeout(() => search.focus(), 20);
  }

  private buildHeader(): HTMLElement {
    this.histEl = h('div', { class: 'ai-sess-list' });
    this.histBtn = h('button', {
      class: 'btn ai-sess-hist',
      title: '历史会话：查看并快速回到之前的对话',
      onclick: () => this.toggleHistory(),
    }, '历史会话') as HTMLButtonElement;
    return h('div', { class: 'ai-head' }, [
      this.histEl,
      h('button', {
        class: 'btn icon ai-sess-add',
        title: '新建 AI 会话',
        onclick: () => {
          this.opts.store.newSession();
          if (this.historyOpen) this.closeHistory();
        },
      }, '＋'),
      this.histBtn,
    ]);
  }

  private refreshModels(): void {
    const s = this.opts.getSettings();
    const list = (s.aiModels || s.aiModel || 'gpt-4o-mini')
      .split(/[,，\n]/)
      .map((x) => x.trim())
      .filter(Boolean);
    if (!list.includes(s.aiModel)) list.unshift(s.aiModel || 'gpt-4o-mini');
    clear(this.modelSel);
    for (const m of list) {
      this.modelSel.append(h('option', { value: m }, m));
    }
    this.modelSel.value = s.aiModel || list[0];
  }

  private onStoreChange(): void {
    const active = this.opts.store.active;
    if (active.id !== this.activeChatID) {
      this.unsubChat();
      this.unsubChat = active.subscribe(() => this.render());
      this.activeChatID = active.id;
      this.historyAt = active.promptHistory.length;
    }
    this.render();
  }

  private onInputKey(e: KeyboardEvent): void {
    if (e.key === 'Enter' && !e.shiftKey) {
      e.preventDefault();
      e.stopPropagation();
      void this.submit();
      return;
    }
    const hist = this.opts.store.active.promptHistory;
    if ((e.key === 'ArrowUp' || e.key === 'ArrowDown') && this.input.value === '' && hist.length) {
      e.preventDefault();
      this.historyAt = Math.max(0, Math.min(hist.length, this.historyAt + (e.key === 'ArrowUp' ? -1 : 1)));
      this.input.value = hist[this.historyAt] ?? '';
    }
  }

  private renderHeader(): void {
    if (!this.histEl) return;
    const store = this.opts.store;
    clear(this.histEl);
    for (const s of store.sessions) {
      this.histEl.append(h('div', { class: `ai-sess${s.id === store.active.id ? ' active' : ''}` }, [
        h('button', {
          class: 'ai-sess-name',
          title: s.title,
          onclick: () => {
            store.select(s.id);
            if (this.historyOpen) this.closeHistory();
          },
        }, s.title || '新对话'),
        h('button', {
          class: 'ai-sess-x',
          title: '关闭会话',
          onclick: (e) => {
            e.stopPropagation();
            if (store.sessions.length === 1) {
              this.opts.toast('已关闭会话，自动新建一个空白会话', 'info');
            }
            store.closeSession(s.id);
          },
        }, '×'),
      ]));
    }
  }

  /** 刷新输入框上方的「当前会话」：备注 + IP，备注和 IP 相同时不重复。 */
  private renderTarget(): void {
    const info = this.opts.session?.();
    if (!info) {
      this.targetEl.hidden = true;
      return;
    }
    const name = info.name.trim() || '未命名会话';
    const host = info.host.trim();
    this.targetEl.hidden = false;
    this.targetName.textContent = name;
    this.targetHost.textContent = host;
    this.targetHost.hidden = !host || host === name;
    this.targetEl.classList.toggle('offline', info.online === false);
    this.targetEl.title = info.addr
      ? `AI 正在针对这个会话作答：${name}（${info.addr}）`
      : `AI 正在针对这个会话作答：${name}`;
  }

  private render(): void {
    this.renderTarget();
    this.renderHeader();
    this.updateSendButton();
    // Todo 跟着当前会话走：切换会话、处理开始/结束时都同步刷新
    this.renderTodos();
    if (this.historyOpen) {
      this.renderHistory();
      return;
    }
    const state = this.opts.store.active;
    const keepTop = this.log.scrollTop;
    const wasStick = this.stickBottom;
    clear(this.log);
    if (this.opts.dialogMode && !this.opts.getSettings().aiEndpoint) {
      this.log.append(h('div', { class: 'ai-cfg-hint-row' },
        '还没有配置 AI。请到右侧栏 AI 页签点「配置」，填好模型地址后再回来提问。'));
      this.updateBackBottom();
      return;
    }
    if (!state.messages.length) {
      if (!this.opts.dialogMode) {
        const quick = h('div', { class: 'ai-quick' }, QUICK_PROMPTS.map((q) =>
          h('button', { class: 'ai-quick-item', onclick: () => void this.submit(q) }, q),
        ));
        this.log.append(h('div', { class: 'ai-empty' }, [
          h('div', { class: 'ai-empty-title' }, 'AI 运维助手'),
          h('div', { class: 'ai-empty-hint' }, '点一个快捷问题，或直接输入你要处理的事项。'),
          quick,
        ]));
      }
      this.updateBackBottom();
      return;
    }
    for (const msg of state.messages) {
      let content: HTMLElement;
      if (msg.role === 'user') {
        content = h('div', { class: 'ai-user-text' }, msg.text);
      } else if (msg.text.startsWith('AI 正在思考') || msg.text.startsWith('AI 想执行')) {
        content = h('div', { class: 'ai-waiting' }, [
          h('span', { class: 'ai-spinner', 'aria-hidden': 'true' }),
          h('span', { class: 'ai-waiting-text' }, msg.text),
        ]);
      } else if (msg.text.startsWith('调用失败：')) {
        content = h('div', { class: 'ai-error' }, msg.text);
      } else {
        // 旧历史里可能残留后端没清干净的 [[exec: …]] 标记，渲染前再兜一次底
        const clean = msg.text
          .replace(/\[\[(?:exec|write|save|todo):[^\n]*?\]\]/g, '')
          .replace(/\n{3,}/g, '\n\n')
          .trim();
        const ranCmds = (msg.execs ?? [])
          .filter((e) => !e.denied)
          .map((e) => (e.cmd || '').trim())
          .filter(Boolean);
        // 弹窗里复制 / 发送后立刻收起，别挡着终端；侧边栏保持打开
        content = renderMarkdown(clean, {
          onSend: (code) => this.opts.sendToTerminal(code),
          onRun: (cmds) => {
            const busy = this.opts.runCommands(cmds, { title: state.title, summary: msg.text });
            if (this.opts.dialogMode) {
              // 用户同意并开始运行后收起弹窗，好让终端露出来；取消就留在原地
              void busy.then((started) => {
                if (started) this.opts.onClose?.();
              });
            }
          },
          // 后端这一轮已经执行过的命令不再提供「运行」按钮，避免重复执行
          isRan: (cmd) => ranCmds.includes(cmd.trim()),
          onAction: this.opts.dialogMode ? () => this.opts.onClose?.() : undefined,
        });
      }
      const bubble = h('div', { class: `ai-bubble ${msg.role}` }, [content]);
      const children: HTMLElement[] = [bubble];
      if (msg.role === 'ai' && msg.artifacts?.length && !msg.text.startsWith('调用失败：')) {
        children.push(renderArtifacts(
          msg.artifacts,
          (a, btn) => void this.openArtifact(a, btn),
          (a, btn) => void this.saveArtifact(a, btn),
        ));
      }
      if (msg.role === 'ai' && msg.execs?.length && !msg.text.startsWith('调用失败：')) {
        children.push(renderExecs(msg.execs));
      }
      this.log.append(h('div', { class: `ai-msg ${msg.role}` }, [
        h('div', { class: 'ai-role' }, msg.role === 'user' ? '我' : 'AI'),
        ...children,
      ]));
    }
    window.requestAnimationFrame(() => {
      this.log.scrollTop = wasStick ? this.log.scrollHeight : keepTop;
      this.updateBackBottom();
    });
  }

  /** 输入框右侧按钮：空闲时发送，AI 处理中切成停止。 */
  private onSendClick(): void {
    if (this.opts.store.active.busy) {
      void this.stopCurrent();
      return;
    }
    void this.submit();
  }

  /** 发送按钮状态：没输入内容时置灰，输入后高亮；处理中显示停止图标。 */
  private updateSendButton(): void {
    const busy = this.opts.store.active.busy;
    const stopping = busy && this.stopping;
    const hasText = this.input.value.trim().length > 0;
    this.sendBtn.classList.toggle('busy', busy);
    this.sendBtn.classList.toggle('ready', !busy && hasText);
    this.sendBtn.disabled = stopping || (!busy && !hasText);
    this.sendBtn.title = stopping ? '正在停止…' : busy ? '停止当前 AI 处理' : '发送（Enter）';
    this.sendBtn.setAttribute('aria-label', stopping ? '正在停止' : busy ? '停止' : '发送');
  }

  /** 停止当前会话正在进行的 AI 请求。 */
  private async stopCurrent(): Promise<void> {
    const state = this.opts.store.active;
    if (!state.busy || this.stopping) return;
    this.stopping = true;
    this.sendBtn.disabled = true;
    this.sendBtn.title = '正在停止…';
    const last = state.messages[state.messages.length - 1];
    if (last?.role === 'ai' && last.text.startsWith('AI ')) {
      last.text = '正在停止当前处理…';
      state.notify();
    }
    try {
      await api.aiStop(this.opts.termId);
    } catch {
      /* 后端可能已经结束，忽略 */
    }
  }

  /** 本机文件卡片上的「打开」：用系统默认程序直接打开文件，不再另存一份。 */
  private async openArtifact(a: AIArtifact, btn: HTMLButtonElement): Promise<void> {
    if (btn.disabled) return;
    btn.disabled = true;
    try {
      await api.openArtifact(a.path);
    } catch (e) {
      this.opts.toast(`打开失败：${String(e)}`, 'error');
    } finally {
      btn.disabled = false;
    }
  }

  /** 文件卡片上的「下载」：弹系统另存为，让用户自己选位置；保存完成后后端自动打开所在文件夹。 */
  private async saveArtifact(a: AIArtifact, btn: HTMLButtonElement): Promise<void> {
    if (btn.disabled) return;
    btn.disabled = true;
    try {
      const dest = await api.saveArtifact(this.opts.termId, a.remote, a.path, a.name);
      if (dest) this.opts.toast(`已另存为：${dest}`, 'ok');
    } catch (e) {
      this.opts.toast(`${a.remote ? '下载' : '另存'}失败：${String(e)}`, 'error');
    } finally {
      btn.disabled = false;
    }
  }

  private async submit(preset?: string): Promise<void> {
    const state = this.opts.store.active;
    if (state.busy) return;
    if (preset !== undefined) this.input.value = preset;
    const prompt = this.input.value.trim();
    if (!prompt) {
      this.opts.toast('先输入要让 AI 处理的事项', 'info');
      this.input.focus();
      return;
    }
    if (this.opts.dialogMode && !this.opts.getSettings().aiEndpoint) {
      this.opts.toast('请先在右侧 AI 页签点「配置」填写模型地址', 'error');
      this.render();
      return;
    }
    const context = this.opts.dialogMode || this.withContext.checked ? this.opts.context() : '';
    // 同一段会话里的最近几轮问答带给后端，追问才接得上上文（新会话自然就是空的）
    const history = state.messages
      .filter((m) =>
        !m.text.startsWith('AI 正在思考')
        && !m.text.startsWith('AI 想执行')
        && !m.text.startsWith('调用失败：'),
      )
      .slice(-12)
      .map((m) => ({ role: m.role === 'user' ? 'user' : 'assistant', content: m.text }));
    state.pushHistory(prompt);
    this.historyAt = state.promptHistory.length;
    this.input.value = '';
    this.stickBottom = true;
    state.add('user', prompt);
    state.add('ai', 'AI 正在思考…');
    state.busy = true;
    this.stopping = false;
    this.updateSendButton();
    state.notify();

    try {
      const reply = await api.aiChat(this.opts.termId, prompt, context, this.permission, history);
      state.setLast(reply.content, reply.execs, reply.artifacts);
      if (Array.isArray(reply.todos) && reply.todos.length) {
        this.setTodos(reply.todos);
        this.opts.onTodos?.(reply.todos);
      }
    } catch (e) {
      state.setLast(this.stopping ? '已停止当前处理。' : `调用失败：${String(e)}`);
    } finally {
      state.busy = false;
      this.stopping = false;
      this.updateSendButton();
      state.notify();
      // 处理已结束：转圈必须停下来（后端已落实状态，这里兜底刷新）
      this.markTodoIdle();
      this.input.focus();
    }
  }
}

/* ---------------- 模型配置弹窗 ---------------- */

function configFields(current: Settings): {
  body: HTMLElement;
  next: () => Settings;
  status: HTMLElement;
} {
  const endpoint = h('input', {
    class: 'ai-field-input',
    placeholder: 'https://api.openai.com/v1  或完整 /v1/chat/completions 地址',
    value: current.aiEndpoint ?? '',
    spellcheck: 'false',
  }) as HTMLInputElement;
  const model = h('input', {
    class: 'ai-field-input',
    placeholder: 'gpt-4o-mini',
    value: current.aiModel || 'gpt-4o-mini',
    spellcheck: 'false',
  }) as HTMLInputElement;
  const modelPick = h('select', { class: 'ai-model-pick', title: '识别到的模型' }) as HTMLSelectElement;
  const detectBtn = h('button', {
    class: 'btn',
    title: '从模型地址拉取可用模型列表',
  }, '自动识别') as HTMLButtonElement;
  let modelList = (current.aiModels || current.aiModel || 'gpt-4o-mini')
    .split(/[,，\n]/)
    .map((x) => x.trim())
    .filter(Boolean);
  const setPickOptions = (list: string[]): void => {
    clear(modelPick);
    for (const m of list) modelPick.append(h('option', { value: m }, m));
    modelPick.value = list.includes(model.value) ? model.value : (list[0] ?? '');
  };
  setPickOptions(modelList);
  modelPick.addEventListener('change', () => {
    model.value = modelPick.value;
  });
  detectBtn.addEventListener('click', () => void (async () => {
    detectBtn.disabled = true;
    detectBtn.textContent = '识别中…';
    try {
      const list = await api.aiModels(endpoint.value, key.value);
      modelList = list;
      setPickOptions(list);
      model.value = list.includes(model.value) ? model.value : list[0];
      status.textContent = `识别到 ${list.length} 个模型`;
      status.className = 'ai-cfg-status ok';
    } catch (e) {
      status.textContent = String(e);
      status.className = 'ai-cfg-status error';
    } finally {
      detectBtn.disabled = false;
      detectBtn.textContent = '自动识别';
    }
  })());
  const key = h('input', {
    class: 'ai-field-input',
    type: 'password',
    placeholder: '留空表示接口不需要 Key',
    value: current.aiKey ?? '',
  }) as HTMLInputElement;
  const lines = h('input', {
    class: 'ai-field-input',
    type: 'number',
    min: '0',
    max: '500',
    value: String(current.aiContextLines || 40),
  }) as HTMLInputElement;
  const fileMode = h('select', { class: 'ai-field-input', title: 'AI 生成文件的默认保存位置' }, [
    h('option', { value: 'auto' }, '智能判断（推荐）：交付物默认放本机，脚本写服务器'),
    h('option', { value: 'local' }, '总是本机（文档\\EmTerm）'),
    h('option', { value: 'remote' }, '总是服务器'),
  ]) as HTMLSelectElement;
  fileMode.value = current.aiFileMode === 'local' || current.aiFileMode === 'remote' ? current.aiFileMode : 'auto';
  const status = h('span', { class: 'ai-cfg-status' });

  const row = (label: string, input: HTMLElement, extra?: HTMLElement): HTMLElement =>
    h('label', { class: 'ai-field' }, [
      h('span', { class: 'ai-field-label' }, label),
      input,
      ...(extra ? [extra] : []),
    ]);

  const body = h('div', { class: 'ai-config' }, [
    row('模型地址（OpenAI 兼容）', endpoint),
    h('div', { class: 'ai-field-row' }, [
      row('当前模型', model),
      row('附带最近行数', lines),
    ]),
    row('识别到的模型', h('div', { class: 'ai-model-row' }, [modelPick, detectBtn])),
    row('API Key', h('div', { class: 'ai-key-row' }, [
      key,
      h('button', {
        class: 'btn icon',
        title: '显示 / 隐藏 Key',
        onclick: () => { key.type = key.type === 'password' ? 'text' : 'password'; },
      }, '👁'),
    ])),
    row('AI 生成文件位置', fileMode),
    h('div', { class: 'ai-config-hint' }, 'Key 存在本机加密配置里；地址支持省略 /v1/chat/completions。'),
    h('div', { class: 'ai-config-hint' }, '本机文件默认保存到「文档\\EmTerm」，每个产出都会在对话里显示文件卡片，本机文件点「打开」用默认程序直接打开；服务器文件点「下载」另存到本机后会自动打开所在文件夹。'),
    status,
  ]);

  return {
    body,
    status,
    next: () => {
      const n = Number(lines.value);
      const m = model.value.trim() || 'gpt-4o-mini';
      const list = modelList.slice();
      if (!list.includes(m)) list.unshift(m);
      return {
        ...current,
        aiEndpoint: endpoint.value.trim(),
        aiModel: m,
        aiModels: list.join(','),
        aiKey: key.value.trim(),
        aiContextLines: Number.isFinite(n) ? Math.max(0, Math.min(500, n)) : 40,
        aiFileMode: (fileMode.value === 'local' || fileMode.value === 'remote' ? fileMode.value : 'auto') as AIFileMode,
      };
    },
  };
}

export interface AIConfigOptions {
  getSettings: () => Settings;
  saveSettings: (next: Settings) => Promise<void>;
  toast: (message: string, kind?: 'info' | 'ok' | 'error') => void;
}

/** 配置默认收起，点「配置」才弹出这个弹窗。 */
export function openAIConfig(opts: AIConfigOptions): void {
  const f = configFields(opts.getSettings());
  const setStatus = (text: string, kind = ''): void => {
    f.status.textContent = text;
    f.status.className = `ai-cfg-status ${kind}`.trim();
  };
  const save = async (): Promise<Settings | null> => {
    try {
      const next = f.next();
      await opts.saveSettings(next);
      setStatus('已保存', 'ok');
      return next;
    } catch (e) {
      setStatus(`保存失败：${String(e)}`, 'error');
      return null;
    }
  };
  const test = h('button', {
    class: 'btn',
    onclick: () => void (async () => {
      if (!await save()) return;
      setStatus('测试中…');
      try {
        setStatus(await api.aiTest(), 'ok');
      } catch (e) {
        setStatus(String(e), 'error');
      }
    })(),
  }, '测试连接');
  const ok = h('button', {
    class: 'btn primary',
    onclick: () => void (async () => {
      if (!await save()) return;
      handle.close();
    })(),
  }, '保存');
  const cancel = h('button', { class: 'btn', onclick: () => handle.close() }, '取消');
  const handle = openModal({
    title: 'AI 模型配置',
    body: f.body,
    footer: [cancel, test, ok],
    width: 540,
  });
}

/* ---------------- Ctrl+Space 弹窗 ---------------- */

let dialog: { overlay: HTMLElement; panel: AIPanel } | null = null;

export function isAIDialogOpen(): boolean {
  return dialog !== null;
}

/** 把最新的 Todo 同步给当前打开的 Ctrl+Space 弹窗。 */
export function setAIDialogTodos(todos: AITodo[]): void {
  dialog?.panel.setTodos(todos);
}

/** 后端通知 AI 处理已结束：让弹窗里的转圈停下来。 */
export function markAIDialogTodoIdle(): void {
  dialog?.panel.markTodoIdle();
}

/** 复刻旧搜索窗口：默认只有搜索栏，发送后下方出现问答卡片。 */
export function openAIDialog(opts: AIPanelOptions): void {
  if (dialog) {
    dialog.panel.focus();
    return;
  }
  // Ctrl+Space 每次都从空白会话开始；之前的对话仍在侧边栏的会话列表里，不怕找不回
  if (opts.store.active.messages.length > 0) {
    opts.store.newSession();
  }
  const overlay = h('div', { class: 'palette-overlay ai-dialog-overlay' });
  let panel: AIPanel;
  const close = (): void => {
    if (!overlay.isConnected) return;
    overlay.remove();
    document.removeEventListener('keydown', onKey, true);
    panel?.dispose();
    dialog = null;
  };
  const onKey = (e: KeyboardEvent): void => {
    if (e.key !== 'Escape') return;
    // 有模态框（如权限授权框、配置弹窗）盖在上面时，Esc 只交给模态框处理，不要顺手关掉 AI 弹窗
    if (modalOpen()) return;
    e.preventDefault();
    e.stopPropagation();
    close();
  };
  panel = new AIPanel({ ...opts, dialogMode: true, onClose: close, initialTodos: opts.initialTodos ?? [] });
  overlay.append(h('div', { class: 'palette ai-dialog' }, [panel.el]));
  overlay.addEventListener('mousedown', (e) => {
    if (e.target === overlay && !modalOpen()) close();
  });
  document.addEventListener('keydown', onKey, true);
  document.body.append(overlay);
  dialog = { overlay, panel };
  window.setTimeout(() => panel.focus(), 20);
}
