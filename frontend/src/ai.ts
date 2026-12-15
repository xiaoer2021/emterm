import { api, type AIExec, type Settings } from './api';
import { askRunPermission } from './cmd-run';
import { clear, h } from './dom';
import { openModal } from './modal';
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
}

interface ChatSnapshot {
  id: string;
  title: string;
  messages: AIMessage[];
  promptHistory: string[];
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
  busy = false;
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

  add(role: AIMessage['role'], text: string, execs?: AIExec[]): void {
    if (role === 'user' && this.title === '新对话') {
      this.title = text.replace(/\s+/g, ' ').trim().slice(0, 24) || '新对话';
    }
    this.messages.push({ role, text, execs });
    this.notify();
  }

  setLast(text: string, execs?: AIExec[]): void {
    if (!this.messages.length) return;
    const last = this.messages[this.messages.length - 1];
    last.text = text;
    last.execs = execs?.length ? execs : undefined;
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
    return { id: this.id, title: this.title, messages, promptHistory: this.promptHistory };
  }

  static fromJSON(data: ChatSnapshot): AIChatState {
    const s = new AIChatState(data.id);
    s.title = data.title || '新对话';
    s.messages = Array.isArray(data.messages) ? data.messages : [];
    s.promptHistory = Array.isArray(data.promptHistory) ? data.promptHistory : [];
    return s;
  }
}

/** 每个终端标签持有多段 AI 会话，侧边栏与 Ctrl+Space 弹窗共享当前那段。 */
export class AIStore {
  sessions: AIChatState[] = [];
  activeId = '';
  private listeners = new Set<() => void>();
  private key: string;

  constructor(key: string) {
    this.key = key;
    try {
      const raw = localStorage.getItem(key);
      const arr: unknown = raw ? JSON.parse(raw) : [];
      if (Array.isArray(arr) && arr.length) {
        this.sessions = arr
          .filter((x): x is ChatSnapshot => !!x && typeof x === 'object' && Array.isArray((x as ChatSnapshot).messages))
          .map((x) => AIChatState.fromJSON(x));
      }
    } catch {
      /* ignore bad history */
    }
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

  notify(save = true): void {
    if (save) {
      try {
        localStorage.setItem(this.key, JSON.stringify(this.sessions.map((s) => s.toJSON())));
      } catch {
        /* ignore quota */
      }
    }
    for (const fn of this.listeners) fn();
  }

  newSession(): void {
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
  toast: (message: string, kind?: 'info' | 'ok' | 'error') => void;
  openConfig: () => void;
  onClose?: () => void;
  dialogMode?: boolean;
}

/** 允许 AI 执行命令的偏好：默认开启；查看类命令直接执行，写操作每次都弹框确认。 */
const ALLOW_EXEC_KEY = 'emterm.ai.allowExec';
function loadAllowExec(): boolean {
  try {
    return localStorage.getItem(ALLOW_EXEC_KEY) !== '0';
  } catch {
    return true;
  }
}
function saveAllowExec(on: boolean): void {
  try {
    localStorage.setItem(ALLOW_EXEC_KEY, on ? '1' : '0');
  } catch {
    /* ignore quota */
  }
}

/** AI 这一轮看过的命令：默认收起，点开能看到真实输出。 */
function renderExecs(execs: AIExec[]): HTMLElement {
  const rows = execs.map((e) => {
    const ran = !e.denied;
    const head = h('summary', { class: 'ai-exec-head' }, [
      h('span', { class: `ai-exec-badge${ran ? ' ok' : ' deny'}` }, ran ? '已执行' : '未执行'),
      h('code', { class: 'ai-exec-cmd' }, e.cmd),
    ]);
    const body: HTMLElement[] = [];
    if (e.denied) body.push(h('div', { class: 'ai-exec-note' }, `没有执行：${e.denied}`));
    if (e.output) body.push(h('pre', { class: 'ai-exec-out' }, e.output.trimEnd()));
    if (e.err) body.push(h('div', { class: 'ai-exec-note' }, e.err));
    return h('details', { class: 'ai-exec' }, [head, ...body]);
  });
  return h('div', { class: 'ai-exec-list' }, [
    h('div', { class: 'ai-exec-title' }, `AI 实际查看了 ${execs.length} 条命令`),
    ...rows,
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
    // AI 请求执行写操作：只有对应终端的那个面板出来弹授权框
    window.runtime?.EventsOn?.('ai:confirm', (...args) => {
      const req = (args[0] ?? null) as AIConfirmRequest | null;
      if (!req?.id || !Array.isArray(req.cmds) || !req.cmds.length) return;
      const owner = [...livePanels].find((p) => p.ownsTerm(req.termId));
      if (!owner) {
        // 没有面板能确认，直接拒绝，别让后端白等
        void api.aiConfirm(req.id, false).catch(() => undefined);
        return;
      }
      void owner.handleConfirm(req);
    });
    execBusBound = true;
  } catch {
    /* 非 Wails 环境（smoke 测试）忽略 */
  }
}

/** AI 对话视图：侧边栏有会话管理，弹窗只有搜索栏和结果卡片。 */
export class AIPanel {
  readonly el: HTMLElement;

  private opts: AIPanelOptions;
  private input: HTMLTextAreaElement;
  private log: HTMLElement;
  private sendBtn: HTMLButtonElement;
  private modelSel: HTMLSelectElement;
  private withContext: HTMLInputElement;
  private allowExec: HTMLInputElement;
  private targetEl: HTMLElement;
  private targetName: HTMLElement;
  private targetHost: HTMLElement;
  private histEl: HTMLElement | null = null;
  private unsubStore: () => void;
  private unsubChat: () => void;
  private activeChatID = '';
  private historyAt = 0;

  constructor(opts: AIPanelOptions) {
    this.opts = opts;

    this.input = h('textarea', {
      class: 'ai-input',
      rows: '2',
      spellcheck: 'false',
      placeholder: '输入你要 AI 帮忙处理的事…  Enter 发送 / Shift+Enter 换行',
      onkeydown: (e) => this.onInputKey(e as KeyboardEvent),
    }) as HTMLTextAreaElement;

    this.withContext = h('input', {
      type: 'checkbox',
      checked: true,
      title: '附带会话信息、远程当前目录、选中文本和最近终端输出',
    }) as HTMLInputElement;

    // 勾上之后 AI 才能在会话里执行命令：查看类直接跑，写操作每次弹框征得同意
    this.allowExec = h('input', {
      type: 'checkbox',
      checked: loadAllowExec(),
      title: '允许 AI 在当前会话执行命令：查看类（cat/df/systemctl status/openssl x509）直接执行，'
        + '新建/写入/删除/安装/启停服务会先弹授权框，你点「允许运行」才执行',
    }) as HTMLInputElement;
    this.allowExec.addEventListener('change', () => saveAllowExec(this.allowExec.checked));

    this.modelSel = h('select', { class: 'ai-model-sel', title: '切换模型' }) as HTMLSelectElement;
    this.modelSel.addEventListener('change', () => {
      const next = { ...this.opts.getSettings(), aiModel: this.modelSel.value };
      void this.opts.saveSettings(next);
      this.opts.toast(`已切换到 ${this.modelSel.value}`, 'ok');
    });

    this.sendBtn = h('button', {
      class: 'btn primary ai-send',
      onclick: () => void this.submit(),
    }, '发送') as HTMLButtonElement;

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
    const execLabel = h('label', {
      class: 'ai-ctx-label ai-exec-label',
      title: '允许 AI 在当前会话执行命令：查看类直接执行，写入/删除/重启/安装会先弹授权框',
    }, [this.allowExec, h('span', null, opts.dialogMode ? '允许 AI 执行' : '允许 AI 执行命令')]);

    const bar: HTMLElement[] = opts.dialogMode
      ? [execLabel, h('div', { class: 'spacer' }), this.sendBtn]
      : [
          h('label', { class: 'ai-ctx-label' }, [this.withContext, h('span', null, '附带终端上下文')]),
          execLabel,
          h('div', { class: 'spacer' }),
          this.modelSel,
          h('button', {
            class: 'btn ai-cfg-toggle',
            title: '配置 AI 模型地址',
            onclick: () => this.opts.openConfig(),
          }, '配置'),
          this.sendBtn,
        ];
    if (!opts.dialogMode && opts.onClose) {
      bar.push(h('button', { class: 'btn icon', title: '关闭', onclick: opts.onClose }, '✕'));
    }

    this.log = h('div', { class: `ai-log${opts.dialogMode ? ' palette-list' : ''}` });
    const children: HTMLElement[] = [];
    if (!opts.dialogMode) {
      children.push(this.buildHeader());
    }
    children.push(
      this.targetEl,
      h('div', { class: 'ai-query' }, [
        this.input,
        h('div', { class: 'ai-query-bar' }, bar),
      ]),
      this.log,
    );
    this.el = h('div', { class: `ai-pane${opts.dialogMode ? ' dialog-mode' : ''}` }, children);

    this.unsubStore = opts.store.subscribe(() => this.onStoreChange());
    this.unsubChat = opts.store.active.subscribe(() => this.render());
    this.activeChatID = opts.store.active.id;
    this.historyAt = opts.store.active.promptHistory.length;
    this.bindExecEvents();
    this.refreshModels();
    this.render();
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

  private buildHeader(): HTMLElement {
    this.histEl = h('div', { class: 'ai-sess-list' });
    return h('div', { class: 'ai-head' }, [
      this.histEl,
      h('button', {
        class: 'btn icon ai-sess-add',
        title: '新建 AI 会话',
        onclick: () => this.opts.store.newSession(),
      }, '＋'),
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
          onclick: () => store.select(s.id),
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
    const state = this.opts.store.active;
    clear(this.log);
    if (this.opts.dialogMode && !this.opts.getSettings().aiEndpoint) {
      this.log.append(h('div', { class: 'ai-cfg-hint-row' },
        '还没有配置 AI。请到右侧栏 AI 页签点「配置」，填好模型地址后再回来提问。'));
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
          .replace(/\[\[exec:[\s\S]*?\]\]/g, '')
          .replace(/\n{3,}/g, '\n\n')
          .trim();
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
          onAction: this.opts.dialogMode ? () => this.opts.onClose?.() : undefined,
        });
      }
      const bubble = h('div', { class: `ai-bubble ${msg.role}` }, [content]);
      const children: HTMLElement[] = [bubble];
      if (msg.role === 'ai' && msg.execs?.length && !msg.text.startsWith('调用失败：')) {
        children.push(renderExecs(msg.execs));
      }
      this.log.append(h('div', { class: `ai-msg ${msg.role}` }, [
        h('div', { class: 'ai-role' }, msg.role === 'user' ? '我' : 'AI'),
        ...children,
      ]));
    }
    window.requestAnimationFrame(() => {
      this.log.scrollTop = this.log.scrollHeight;
    });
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
    state.add('user', prompt);
    state.add('ai', 'AI 正在思考…');
    state.busy = true;
    this.sendBtn.disabled = true;
    this.sendBtn.textContent = '思考中';
    state.notify();

    try {
      const reply = await api.aiChat(this.opts.termId, prompt, context, this.allowExec.checked, history);
      state.setLast(reply.content, reply.execs);
    } catch (e) {
      state.setLast(`调用失败：${String(e)}`);
    } finally {
      state.busy = false;
      this.sendBtn.disabled = false;
      this.sendBtn.textContent = '发送';
      state.notify();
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
    h('div', { class: 'ai-config-hint' }, 'Key 存在本机加密配置里；地址支持省略 /v1/chat/completions。'),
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
    if (e.key === 'Escape') {
      e.preventDefault();
      e.stopPropagation();
      close();
    }
  };
  panel = new AIPanel({ ...opts, dialogMode: true, onClose: close });
  overlay.append(h('div', { class: 'palette ai-dialog' }, [panel.el]));
  overlay.addEventListener('mousedown', (e) => {
    if (e.target === overlay) close();
  });
  document.addEventListener('keydown', onKey, true);
  document.body.append(overlay);
  dialog = { overlay, panel };
  window.setTimeout(() => panel.focus(), 20);
}
