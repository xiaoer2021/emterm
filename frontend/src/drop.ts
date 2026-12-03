import { allItems } from './xfer';
import { h } from './dom';

/**
 * 把文件/目录从资源管理器直接拖进终端就上传。
 *
 * 两件事：
 * 1) 拖拽识别：Wails 提供真实路径（window.runtime.OnFileDrop + WebView2 additional objects），
 *    这里负责拦住「拖进网页就打开文件」的默认行为，并在落点面板上盖一层提示蒙层。
 * 2) 上传反馈：拖进来的那批文件对应的传输任务，用面板正中的圆环进度显示；完成后打勾
 *    「上传完成」，3 秒自动消失（不再弹底部 toast）。
 */

export interface TerminalDropOptions {
  /** 该终端这次上传的落点；空字符串 = 交给后端用远程主目录 */
  resolveDir: (termId: string) => string;
  /** 真正发起上传；成功/失败通过下面的 finishDropUpload / failDropUpload 反馈 */
  upload: (termId: string, paths: string[]) => Promise<void>;
  /** 只用于拖拽本身的提示（比如没拖到终端上），上传结果不走这里 */
  notify: (message: string, kind: 'info' | 'ok' | 'error', ms?: number) => void;
}

const ICON =
  '<svg viewBox="0 0 16 16" width="28" height="28" fill="none" stroke="currentColor" ' +
  'stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round">' +
  '<path d="M8 2.4v7.2M8 9.6 5.3 6.9M8 9.6l2.7-2.7"/><path d="M2.6 13h10.8"/></svg>';

const RING_R = 44;
const RING_C = 2 * Math.PI * RING_R;

let veil: HTMLElement | null = null;
let veilPane: HTMLElement | null = null;
let installed = false;

/* ---------------- 拖拽识别 ---------------- */

function isFileDrag(e: DragEvent): boolean {
  const types = e.dataTransfer?.types;
  return !!types && Array.from(types).includes('Files');
}

/** 光标下面是不是某个终端；返回它的 termId */
function termIdAt(x: number, y: number): string {
  const el = document.elementFromPoint(x, y) as HTMLElement | null;
  const host = el?.closest('[data-term]') as HTMLElement | null;
  return host?.dataset.term ?? '';
}

function paneOf(termId: string): HTMLElement | null {
  if (!termId) return null;
  const host = document.querySelector(`.term-host[data-term="${termId}"]`);
  return (host?.closest('.term-pane') as HTMLElement | null) ?? null;
}

function ensureVeil(): HTMLElement {
  if (veil) return veil;
  veil = h('div', { class: 'drop-veil' }, [
    h('div', { class: 'drop-veil-icon', html: ICON }),
    h('div', { class: 'drop-veil-title' }, '松开就上传'),
    h('div', { class: 'drop-veil-files' }, ''),
    h('div', { class: 'drop-veil-path' }, ''),
    h('div', { class: 'drop-veil-hint' }, '传到这台机器的当前目录，直接走 SFTP'),
  ]);
  return veil;
}

function showVeil(termId: string, dir: string, names?: string[]): void {
  const pane = paneOf(termId);
  if (!pane) {
    hideVeil();
    return;
  }
  const el = ensureVeil();
  const pathEl = el.querySelector('.drop-veil-path') as HTMLElement | null;
  if (pathEl) pathEl.textContent = dir || '远程主目录（~）';
  const filesEl = el.querySelector('.drop-veil-files') as HTMLElement | null;
  if (filesEl) {
    const list = (names || []).filter(Boolean);
    filesEl.textContent =
      list.length === 0
        ? ''
        : list.length <= 2
          ? list.join('、')
          : `${list.slice(0, 2).join('、')} 等 ${list.length} 个文件`;
    filesEl.classList.toggle('hidden', list.length === 0);
  }
  if (veilPane !== pane) {
    veilPane = pane;
    pane.append(el);
  }
}

function hideVeil(): void {
  if (veil) veil.remove();
  veilPane = null;
}

function errText(e: unknown): string {
  if (e instanceof Error) return e.message;
  return String(e || '未知原因');
}

/** Wails 靠 WebView2 的 additional objects 拿真实路径，太旧的运行时拿不到 */
function canResolvePaths(): boolean {
  const chrome = (window as unknown as {
    chrome?: { webview?: { postMessageWithAdditionalObjects?: unknown } };
  }).chrome;
  return !!chrome?.webview?.postMessageWithAdditionalObjects;
}

/* ---------------- 上传进度：面板正中的圆环 ---------------- */

interface DropJob {
  termId: string;
  ids: Set<string>;
  /** 每个任务的真实大小：任务完成后事件里的 total 会变成 1，所以先记下来 */
  seen: Map<string, number>;
  total: number;
  dir: string;
  note: string;
  label: string;
  pct: number;
  state: 'running' | 'done' | 'error';
  message: string;
}

let job: DropJob | null = null;
let hud: HTMLElement | null = null;
let hudTimer = 0;

function ensureHud(): HTMLElement {
  if (hud) return hud;
  hud = h('div', { class: 'drop-hud', 'data-state': 'running' }, [
    h('div', { class: 'drop-hud-ring' }, [
      h('div', {
        class: 'drop-hud-svg',
        html:
          `<svg viewBox="0 0 100 100"><circle class="drop-hud-track" cx="50" cy="50" r="${RING_R}"/>` +
          `<circle class="drop-hud-bar" cx="50" cy="50" r="${RING_R}"/></svg>`,
      }),
      h('div', { class: 'drop-hud-center' }, [h('span', { class: 'drop-hud-pct' }, '0%')]),
    ]),
    h('div', { class: 'drop-hud-title' }, '正在上传'),
    h('div', { class: 'drop-hud-sub' }, ''),
  ]);
  return hud;
}

function renderHud(): void {
  if (!job) return;
  const el = ensureHud();
  el.dataset.state = job.state;

  const bar = el.querySelector('.drop-hud-bar') as SVGCircleElement | null;
  const pct = el.querySelector('.drop-hud-pct') as HTMLElement | null;
  const title = el.querySelector('.drop-hud-title') as HTMLElement | null;
  const sub = el.querySelector('.drop-hud-sub') as HTMLElement | null;

  const p = job.state === 'done' ? 100 : job.pct;
  if (bar) {
    bar.style.strokeDasharray = String(RING_C);
    bar.style.strokeDashoffset = String(RING_C * (1 - p / 100));
  }
  if (pct) {
    pct.textContent = job.state === 'done' ? '✓' : job.state === 'error' ? '!' : `${Math.round(p)}%`;
  }
  if (title) {
    title.textContent =
      job.state === 'done' ? '上传完成' : job.state === 'error' ? '上传失败' : `正在上传 ${job.label}`;
  }
  if (sub) {
    sub.textContent =
      job.state === 'error' ? job.message : job.note || (job.dir ? `→ ${job.dir}` : '');
  }

  const pane = paneOf(job.termId);
  if (!pane) {
    el.remove();
    return;
  }
  if (el.parentElement !== pane) pane.append(el);
}

function scheduleHide(ms: number): void {
  if (hudTimer) window.clearTimeout(hudTimer);
  hudTimer = window.setTimeout(() => {
    hud?.remove();
    hud = null;
    job = null;
    hudTimer = 0;
  }, ms);
}

/** 开始一次「拖拽上传」，在终端正中显示 0% 的圆环 */
export function startDropUpload(termId: string, paths: string[], label: string): void {
  if (hudTimer) window.clearTimeout(hudTimer);
  hudTimer = 0;
  job = {
    termId,
    ids: new Set(paths.map((p) => `up|${p}`)),
    seen: new Map(),
    total: 0,
    dir: '',
    note: '',
    label,
    pct: 0,
    state: 'running',
    message: '',
  };
  renderHud();
}

/** 后端接活之后补上真实落点和总大小 */
export function setDropTarget(dir: string, total: number, note: string): void {
  if (!job) return;
  job.dir = dir || job.dir;
  job.note = note || job.note;
  if (total > 0) job.total = total;
  renderHud();
}

export function isDropJobItem(id: string): boolean {
  return !!job && job.ids.has(id);
}

/** 每次收到传输事件后刷新百分比 */
export function tickDropUpload(): void {
  if (!job || job.state !== 'running') return;
  let done = 0;
  let any = false;
  for (const it of allItems()) {
    if (!job.ids.has(it.id)) continue;
    any = true;
    if (it.total > 1) job.seen.set(it.id, it.total);
    if (it.status === 'done') done += job.seen.get(it.id) ?? 0;
    else if (it.status !== 'error') done += it.done;
  }
  if (!any) return;
  const total = job.total || [...job.seen.values()].reduce((a, b) => a + b, 0);
  if (total <= 0) return;
  // 100% 留给「上传完成」，避免进度先满但连接还在收尾
  const pct = Math.min(99, Math.max(0, Math.floor((done / total) * 100)));
  if (pct !== job.pct) {
    job.pct = pct;
    renderHud();
  }
}

/** 上传队列整体结束：有失败就红圈说明，否则打勾并在 3 秒后自动消失 */
export function finishDropUpload(): void {
  if (!job) return;
  let failed = 0;
  let msg = '';
  for (const it of allItems()) {
    if (!job.ids.has(it.id)) continue;
    if (it.status === 'error') {
      failed += 1;
      if (!msg) msg = it.error || `${it.name} 上传失败`;
    }
  }
  if (failed > 0) {
    failDropUpload(msg);
    return;
  }
  job.state = 'done';
  job.pct = 100;
  renderHud();
  scheduleHide(3000);
}

export function failDropUpload(message: string): void {
  if (!job) return;
  job.state = 'error';
  job.message = message;
  renderHud();
  scheduleHide(6000);
}

/* ---------------- 入口 ---------------- */

export function initTerminalDrop(o: TerminalDropOptions): void {
  if (installed) return;
  installed = true;

  const drop = (x: number, y: number, paths: string[]): void => {
    hideVeil();
    const termId = termIdAt(x, y);
    if (!termId) {
      o.notify('把文件拖到终端画面里才会自动上传', 'info', 4000);
      return;
    }
    const list = (paths || []).filter((p) => typeof p === 'string' && p.trim() !== '');
    if (list.length === 0) {
      o.notify('没识别到拖进来的文件，再拖一次试试', 'error', 4000);
      return;
    }
    void o.upload(termId, list).catch((e: unknown) => {
      o.notify(`上传失败：${errText(e)}`, 'error', 9000);
    });
  };

  // 拖拽过程中的视觉反馈（悬停到哪个终端、会传到哪个目录）
  window.addEventListener(
    'dragover',
    (e) => {
      if (!isFileDrag(e)) return;
      e.preventDefault();
      if (e.dataTransfer) e.dataTransfer.dropEffect = 'copy';
      const termId = termIdAt(e.clientX, e.clientY);
      if (!termId) {
        hideVeil();
        return;
      }
      const names: string[] = [];
      for (const it of Array.from(e.dataTransfer?.items ?? [])) {
        if (it.kind !== 'file') continue;
        const f = typeof it.getAsFile === 'function' ? it.getAsFile() : null;
        if (f?.name) names.push(f.name);
      }
      showVeil(termId, o.resolveDir(termId), names);
    },
    true,
  );

  window.addEventListener(
    'dragleave',
    (e) => {
      if (!isFileDrag(e)) return;
      // relatedTarget 为空 = 光标离开了整个窗口
      if (e.relatedTarget === null) {
        hideVeil();
        return;
      }
      if (!termIdAt(e.clientX, e.clientY)) hideVeil();
    },
    true,
  );

  window.addEventListener('dragend', () => hideVeil(), true);
  window.addEventListener('blur', () => hideVeil());

  const rt = window.runtime;

  // 浏览器原生 drop：即使不走 Wails 也把默认的「打开文件」拦住
  window.addEventListener(
    'drop',
    (e) => {
      if (!isFileDrag(e)) return;
      e.preventDefault();
      hideVeil();
      if (rt?.OnFileDrop) {
        // 真实路径由 Wails 回调送来；拿不到路径说明 WebView2 太旧，别静默失败
        if (!canResolvePaths()) {
          o.notify(
            '当前 WebView2 运行时太旧，读不到拖进来文件的路径（需要 113 以上）。升级「Microsoft Edge WebView2 Runtime」后再试',
            'error',
            10000,
          );
        }
        return;
      }
      const files = Array.from(e.dataTransfer?.files ?? []) as Array<File & { path?: string }>;
      const paths = files.map((f) => f.path ?? '').filter((p) => p !== '');
      drop(e.clientX, e.clientY, paths);
    },
    true,
  );

  if (rt?.OnFileDrop) {
    // useDropTarget = true：只有带 --wails-drop-target 的元素才收得到（终端面板在 CSS 里声明了）
    rt.OnFileDrop((x, y, paths) => drop(x, y, paths), true);
  }
}
