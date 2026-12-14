import { api, onEvent, type UpdateInfo, type UpdateProgress } from './api';
import { clear, h } from './dom';
import { openModal, toast, type ModalHandle } from './modal';

/**
 * 版本更新面板：检查 → 展示更新说明 → 后台下载（标题栏显示进度）→ 提示重启。
 * 下载完成后关掉窗口就会自动替换并重启；面板里的「立即重启」只是不想关窗口时的快捷方式。
 */

function fmtSize(n: number): string {
  if (!n || n <= 0) return '';
  const units = ['B', 'KB', 'MB', 'GB'];
  let v = n;
  let i = 0;
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i++;
  }
  return `${v.toFixed(v >= 100 ? 0 : 1)} ${units[i]}`;
}

/** Release 说明是 Markdown，做轻量排版：标题 / 项目符号 / 去粗体反引号 */
function renderNotes(notes: string): HTMLElement {
  const box = h('div', { class: 'upd-notes' });
  const text = (notes || '').trim();
  if (!text) {
    box.append(h('div', { class: 'upd-empty' }, '这个版本没有写更新说明'));
    return box;
  }
  for (const raw of text.split('\n')) {
    const line = raw.replace(/\r$/, '');
    if (!line.trim()) continue;
    if (/^#{1,6}\s/.test(line)) {
      box.append(h('div', { class: 'upd-notes-h' }, line.replace(/^#{1,6}\s*/, '')));
      continue;
    }
    const bullet = /^\s*[-*+]\s+/.test(line);
    const body = line
      .replace(/^\s*[-*+]\s+/, '')
      .replace(/\*\*(.+?)\*\*/g, '$1')
      .replace(/`([^`]+)`/g, '$1');
    box.append(h('div', { class: bullet ? 'upd-notes-li' : 'upd-notes-p' }, body));
  }
  return box;
}

/* ---------- 忽略某个版本 ---------- */

const SKIP_KEY = 'emterm.update.skip';

function skippedVersion(): string {
  try {
    return localStorage.getItem(SKIP_KEY) || '';
  } catch {
    return '';
  }
}

function setSkipped(version: string): void {
  try {
    localStorage.setItem(SKIP_KEY, version);
  } catch {
    /* ignore */
  }
}

/** 被忽略的版本对「标题栏红点」不算更新（手动打开面板仍能看到） */
function dotInfo(info: UpdateInfo): UpdateInfo {
  if (info.hasUpdate && info.latest && skippedVersion() === info.latest) {
    return { ...info, hasUpdate: false };
  }
  return info;
}

type UpdateListener = (info: UpdateInfo | null) => void;
const listeners: UpdateListener[] = [];
let lastInfo: UpdateInfo | null = null;

/** 订阅「是否有新版本」，标题栏那个小红点靠它来决定亮不亮 */
export function onUpdateState(cb: UpdateListener): void {
  listeners.push(cb);
  cb(lastInfo);
}

function emit(raw: UpdateInfo | null): void {
  const info = raw ? dotInfo(raw) : null;
  lastInfo = info;
  for (const cb of listeners) cb(info);
}

/* ---------- 下载状态：面板关掉也继续下 ---------- */

export type DownloadStage = 'idle' | 'downloading' | 'ready' | 'error';

export interface DownloadState {
  stage: DownloadStage;
  pct: number;
  latest: string;
  /** 下载好的 exe 路径，点「立即重启」时才用 */
  path: string;
  message: string;
}

let dl: DownloadState = { stage: 'idle', pct: 0, latest: '', path: '', message: '' };
const dlListeners: Array<(s: DownloadState) => void> = [];

export function onDownloadState(cb: (s: DownloadState) => void): void {
  dlListeners.push(cb);
  cb(dl);
}

function setDl(patch: Partial<DownloadState>): void {
  dl = { ...dl, ...patch };
  for (const cb of dlListeners) cb(dl);
}

/** 开始后台下载：进度显示在标题栏版本号旁边，面板可以关掉 */
export function beginDownload(info: UpdateInfo): void {
  if (dl.stage === 'downloading') return;
  setDl({ stage: 'downloading', pct: 0, latest: info.latest, path: '', message: '' });

  const off = onEvent<UpdateProgress>('update:progress', (p) => {
    const pct = p.total > 0 ? Math.min(100, Math.floor((p.done / p.total) * 100)) : 0;
    setDl({ pct });
  });

  void api
    .downloadUpdate(info.assetUrl, info.size)
    .then((path) => {
      off();
      setDl({ stage: 'ready', pct: 100, path, message: '' });
      toast(`v${info.latest} 已下载完成：直接关窗口就会升级，或点标题栏的版本号立即重启`, 'ok', 9000);
    })
    .catch((e) => {
      off();
      const msg = String(e instanceof Error ? e.message : e);
      setDl({ stage: 'error', message: msg });
      toast(`下载失败：${msg}`, 'error', 8000);
    });
}

/** 用户点「立即重启」才会替换程序 */
export function restartToApply(): void {
  if (!dl.path) {
    // 以前这里静默 return，用户只看到「点了没反应」
    toast('没有可用的更新文件，请重新下载', 'error', 8000);
    setDl({ stage: 'error', message: '更新文件路径丢了，请重新下载' });
    return;
  }
  toast('正在退出并替换程序，稍等几秒会自动打开新版本…', 'info', 6000);
  api.applyUpdate(dl.path).catch((e) => {
    const msg = String(e instanceof Error ? e.message : e);
    toast(`重启失败：${msg}`, 'error', 12000);
    setDl({ stage: 'error', message: `重启失败：${msg}` });
  });
}

/* ---------- 面板 ---------- */

let opening = false;
let currentHandle: ModalHandle | null = null;
/** 面板开着时，下载状态变化要实时刷新它 */
let refreshDialog: () => void = () => undefined;

/** 比较两个版本号：a 比 b 新返回 1，相等 0，更旧 -1 */
function cmpVersion(a: string, b: string): number {
  const parse = (v: string): number[] => {
    const clean = (v || '').trim().replace(/^v/i, '').split(/[-+]/)[0];
    return clean.split('.').map((x) => Number.parseInt(x, 10) || 0);
  };
  const x = parse(a);
  const y = parse(b);
  for (let i = 0; i < Math.max(x.length, y.length); i++) {
    const p = x[i] ?? 0;
    const q = y[i] ?? 0;
    if (p !== q) return p > q ? 1 : -1;
  }
  return 0;
}

export function openUpdateDialog(): void {
  if (opening || currentHandle) {
    currentHandle?.el.classList.add('pulse');
    setTimeout(() => currentHandle?.el.classList.remove('pulse'), 400);
    return;
  }
  opening = true;

  const subtitle = h('div', { class: 'upd-sub' }, '正在获取版本信息…');
  const stage = h('div', { class: 'upd-stage' });
  const footer = h('div', { class: 'upd-foot' });
  const body = h('div', { class: 'upd' }, [subtitle, stage]);

  const close = (): void => currentHandle?.close();

  const setFooter = (btns: HTMLElement[]): void => {
    clear(footer);
    for (const b of btns) footer.append(b);
  };

  const closeBtn = (text = '关闭', primary = false): HTMLElement =>
    h('button', { class: `btn${primary ? ' primary' : ''}`, onclick: close }, text);

  const bgBtn = (): HTMLElement =>
    h('button', {
      class: 'btn primary',
      title: '关掉窗口，下载继续；进度显示在标题栏版本号旁边',
      onclick: () => {
        close();
        toast('后台下载中，进度看标题栏版本号旁边', 'info', 4000);
      },
    }, '后台更新');

  const spinner = (text: string): HTMLElement =>
    h('div', { class: 'upd-loading' }, [h('div', { class: 'spinner' }), h('span', null, text)]);

  const progressBox = (): HTMLElement =>
    h('div', { class: 'upd-inline-progress' }, [
      h('div', { class: 'upd-inline-head' }, [
        h('span', { class: 'upd-inline-title' }, `正在下载 v${dl.latest}`),
        h('span', { class: 'upd-inline-pct' }, dl.pct > 0 ? `${dl.pct}%` : ''),
      ]),
      h('div', { class: 'upd-bar' }, [(() => {
        const f = h('div', { class: 'upd-fill' });
        f.style.width = `${dl.pct}%`;
        return f;
      })()]),
      h('div', { class: 'upd-progress-label' }, dl.pct > 0 ? '下载中，可以关掉窗口去干活，标题栏会显示进度' : '正在连接…'),
    ]);

  const notesBlock = (info: UpdateInfo | null): HTMLElement[] => {
    if (!info?.notes) return [];
    return [
      h('div', { class: 'upd-head' }, [
        h('span', { class: 'upd-head-title' }, '本次更新内容'),
        h('span', { class: 'upd-head-time' }, info.publishedAt || ''),
      ]),
      renderNotes(info.notes),
    ];
  };

  const renderDownload = (info: UpdateInfo | null): void => {
    clear(stage);
    if (dl.stage === 'downloading') {
      stage.append(progressBox(), ...notesBlock(info));
      setFooter([bgBtn(), closeBtn('关闭')]);
      return;
    }
    if (dl.stage === 'ready') {
      stage.append(
        h('div', { class: 'upd-ready' }, [
          h('div', { class: 'upd-ready-title' }, `v${dl.latest} 已下载完成`),
          h('div', { class: 'upd-ready-sub' }, '关掉窗口就会自动升级，也可以现在重启；重启会断开当前所有会话。'),
        ]),
        ...notesBlock(info),
      );
      setFooter([
        closeBtn('稍后重启'),
        h('button', {
          class: 'btn primary',
          onclick: (e) => {
            // 点完立刻给反馈并禁掉，避免「点半天」触发一堆收尾进程
            const btn = e.currentTarget as HTMLButtonElement;
            btn.disabled = true;
            btn.textContent = '正在重启…';
            restartToApply();
            window.setTimeout(() => {
              if (!btn.isConnected) return;
              btn.disabled = false;
              btn.textContent = '立即重启';
            }, 8000);
          },
        }, '立即重启'),
      ]);
      return;
    }
    if (dl.stage === 'error') {
      stage.append(
        h('div', { class: 'upd-error' },
          dl.message.startsWith('重启失败') ? dl.message : `下载失败：${dl.message}`),
        h('div', { class: 'upd-progress-label' }, '已自动重试过（断点续传 + HTTP/1.1）。公司网络/代理经常掐断大文件，也可以直接用浏览器下载。'),
      );
      if (info) {
        const size = fmtSize(info.size);
        setFooter([
          closeBtn('关闭'),
          h('button', {
            class: 'btn',
            onclick: () => {
              const url = lastInfo?.pageUrl || 'https://github.com/xiaoer2021/emterm/releases/latest';
              window.runtime.BrowserOpenURL?.(url);
            },
          }, '用浏览器下载'),
          h('button', { class: 'btn primary', onclick: () => beginDownload(info) }, size ? `重新下载（${size}）` : '重新下载'),
        ]);
      } else {
        setFooter([closeBtn('关闭', true)]);
      }
      return;
    }
  };

  const showInfo = (info: UpdateInfo): void => {
    const skipped = !!(info.latest && skippedVersion() === info.latest);
    const ahead = !!(info.latest && cmpVersion(info.current, info.latest) > 0);
    subtitle.textContent = info.latest
      ? `当前 v${info.current} · 最新 v${info.latest}${skipped && info.hasUpdate ? ' · 已忽略' : ''}`
      : `当前 v${info.current}`;

    if (dl.stage !== 'idle') {
      renderDownload(info);
      return;
    }

    clear(stage);

    if (info.error) {
      stage.append(h('div', { class: 'upd-error' }, info.error));
      setFooter([closeBtn('关闭', true)]);
      return;
    }

    if (!info.hasUpdate) {
      const hasNotes = !ahead && !!info.notes && !info.notes.startsWith('（GitHub 接口暂时不可用');
      stage.append(
        h('div', { class: `upd-ok${hasNotes ? ' compact' : ''}` }, [
          h('div', { class: 'upd-ok-title' }, ahead ? '当前版本比线上发布更新' : '已是最新版本'),
          h(
            'div',
            { class: 'upd-ok-sub' },
            ahead
              ? `本地 v${info.current}，GitHub 上最新的发布还是 v${info.latest}`
              : info.latest
                ? cmpVersion(info.current, info.latest) === 0
                  ? `当前 v${info.latest}`
                  : `线上最新 v${info.latest}（本地 v${info.current}，这一版没有找到可用的安装包）`
                : '',
          ),
        ]),
      );
      if (hasNotes) {
        stage.append(
          h('div', { class: 'upd-head' }, [
            h('span', { class: 'upd-head-title' }, `v${info.latest || info.current} 更新说明`),
            h('span', { class: 'upd-head-time' }, info.publishedAt || ''),
          ]),
          renderNotes(info.notes),
        );
      }
      setFooter([closeBtn('关闭', true)]);
      return;
    }

    stage.append(...notesBlock(info));

    const size = fmtSize(info.size);
    const startBtn = h('button', {
      class: 'btn primary',
      onclick: () => {
        beginDownload(info);
        renderDownload(info);
      },
    }, size ? `立即更新（${size}）` : '立即更新');

    const ignoreBtn = h('button', {
      class: 'btn',
      title: '这次不更新，标题栏也不再亮红点',
      onclick: () => {
        setSkipped(info.latest);
        emit(info);
        close();
        toast(`已忽略 v${info.latest}，之后不再提示（可在「关于 → 检查更新」里查看）`, 'info', 5000);
      },
    }, '忽略本次更新');

    setFooter([ignoreBtn, startBtn]);
  };

  const handle = openModal({
    title: '版本更新',
    body,
    footer: [footer],
    width: 560,
    bodyClass: 'upd-body',
    onClose: () => {
      currentHandle = null;
      opening = false;
      refreshDialog = () => undefined;
    },
  });
  currentHandle = handle;

  refreshDialog = () => {
    if (!currentHandle) return;
    if (dl.stage === 'downloading') {
      const fill = stage.querySelector('.upd-fill') as HTMLElement | null;
      const pct = stage.querySelector('.upd-inline-pct') as HTMLElement | null;
      const label = stage.querySelector('.upd-progress-label') as HTMLElement | null;
      if (fill) fill.style.width = `${dl.pct}%`;
      if (pct) pct.textContent = dl.pct > 0 ? `${dl.pct}%` : '';
      if (label) label.textContent = dl.pct > 0 ? '下载中，可以关掉窗口去干活，标题栏会显示进度' : '正在连接…';
      return;
    }
    renderDownload(lastInfo);
  };
  onDownloadState(() => {
    if (currentHandle) refreshDialog();
  });

  // 已经下好（或正在下）：先按记住的状态立刻渲染，别让用户点开就干等一次网络检查；
  // 后台照常复查，万一线上又发了新版再纠正。
  // 注意只看下载状态：被「忽略」过的版本 hasUpdate 是 false，但文件确实已经下好了。
  const cached = lastInfo;
  const instant = !!(cached && (dl.stage === 'ready' || dl.stage === 'downloading'));
  if (instant) {
    showInfo(cached!);
  } else {
    subtitle.textContent = '正在检查新版本…';
    stage.append(spinner('正在检查新版本…'));
    setFooter([closeBtn('关闭')]);
  }

  void api
    .checkUpdate()
    .then((info) => {
      emit(info.error ? null : info);
      // 之前下载的是另一个版本（例如已经重启过 / 线上又发了新版），旧的"待重启"状态就不作数了
      if (dl.stage === 'ready' && info.latest && info.latest !== dl.latest) {
        setDl({ stage: 'idle', pct: 0, latest: '', path: '', message: '' });
      }
      showInfo(info);
    })
    .catch((e) => {
      emit(null);
      subtitle.textContent = '检查更新失败';
      clear(stage);
      stage.append(h('div', { class: 'upd-error' }, `检查更新失败：${String(e)}`));
      setFooter([closeBtn('关闭', true)]);
    });
}

/**
 * 启动时静默检查：不弹窗、不下载，只在标题栏版本号后面点亮一个红点。
 * 用户点红点才进面板看更新说明并决定要不要更。
 */
export function autoCheckUpdate(): void {
  let tries = 0;
  const run = (): void => {
    tries += 1;
    void api
      .checkUpdate()
      .then((info) => {
        if (info.error) {
          // 网络抖动 / 限流都很常见：失败就退避重试几次，别等用户去点才亮红点
          if (tries < 4) setTimeout(run, 6000 * tries);
          return;
        }
        emit(info);
      })
      .catch(() => {
        if (tries < 4) setTimeout(run, 6000 * tries);
      });
  };
  setTimeout(run, 1500);

  // 切回窗口时再复查一次（10 分钟内不重复）
  let last = Date.now();
  window.addEventListener('focus', () => {
    if (Date.now() - last < 10 * 60 * 1000) return;
    last = Date.now();
    tries = 0;
    run();
  });
}

/** 手动再查一次（红点消失后想复查） */
export function refreshUpdateState(): void {
  void api
    .checkUpdate()
    .then((info) => emit(info.error ? null : info))
    .catch(() => emit(null));
}

/** 设置里手动触发：总是打开面板（包括「已是最新」） */
export function checkUpdateManually(): void {
  openUpdateDialog();
}
