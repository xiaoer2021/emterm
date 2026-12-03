import { api, onEvent, type UpdateInfo, type UpdateProgress } from './api';
import { clear, h } from './dom';
import { openModal, toast, type ModalHandle } from './modal';

/**
 * 版本更新面板：检查 → 展示更新说明 → 下载（带进度）→ 替换并重启。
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

let opening = false;
let currentHandle: ModalHandle | null = null;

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

  const setFooter = (btns: HTMLElement[]): void => {
    clear(footer);
    for (const b of btns) footer.append(b);
  };

  const closeBtn = (text = '稍后再说', primary = false): HTMLElement =>
    h('button', {
      class: `btn${primary ? ' primary' : ''}`,
      onclick: () => handle.close(),
    }, text);

  const spinner = (text: string): HTMLElement =>
    h('div', { class: 'upd-loading' }, [h('div', { class: 'spinner' }), h('span', null, text)]);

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

function showInfo(info: UpdateInfo): void {
  const skipped = !!(info.latest && skippedVersion() === info.latest);
  const ahead = !!(info.latest && cmpVersion(info.current, info.latest) > 0);
  subtitle.textContent = info.latest
    ? `当前 v${info.current} · 最新 v${info.latest}${skipped && info.hasUpdate ? ' · 已忽略' : ''}`
    : `当前 v${info.current}`;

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
              ? `当前 v${info.latest}`
              : '',
        ),
      ]),
    );
    // 本地版本更新时，不把线上旧版本的说明当成"当前版本说明"展示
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

    stage.append(
      h('div', { class: 'upd-head' }, [
        h('span', { class: 'upd-head-title' }, '本次更新内容'),
        h('span', { class: 'upd-head-time' }, info.publishedAt || ''),
      ]),
      renderNotes(info.notes),
    );

    const size = fmtSize(info.size);
    const startBtn = h('button', {
      class: 'btn primary',
      onclick: () => void startDownload(info),
    }, size ? `立即更新（${size}）` : '立即更新');

    const ignoreBtn = h('button', {
      class: 'btn',
      title: '这次不更新，标题栏也不再亮红点',
      onclick: () => {
        setSkipped(info.latest);
        emit(info);
        handle.close();
        toast(`已忽略 v${info.latest}，之后不再提示（可在「关于 → 检查更新」里查看）`, 'info', 5000);
      },
    }, '忽略本次更新');

    setFooter([ignoreBtn, startBtn]);
  };

  const startDownload = async (info: UpdateInfo): Promise<void> => {
    // 不清空面板：更新说明继续留着，进度条插在说明上面（副标题下面）
    const pctText = h('span', { class: 'upd-inline-pct' }, '0%');
    const fill = h('div', { class: 'upd-fill' });
    const label = h('div', { class: 'upd-progress-label' }, '正在连接…');
    const box = h('div', { class: 'upd-inline-progress' }, [
      h('div', { class: 'upd-inline-head' }, [
        h('span', { class: 'upd-inline-title' }, `正在下载 v${info.latest}`),
        pctText,
      ]),
      h('div', { class: 'upd-bar' }, [fill]),
      label,
    ]);
    stage.prepend(box);
    // 立即更新按钮变成「下载中…」并禁用，避免重复点击
    const dlBtn = footer.querySelector('.btn.primary') as HTMLButtonElement | null;
    if (dlBtn) {
      dlBtn.disabled = true;
      dlBtn.textContent = '下载中…';
    }
    setFooter([closeBtn('关闭')]);

    const off = onEvent<UpdateProgress>('update:progress', (p) => {
      const pct = p.total > 0 ? Math.min(100, Math.floor((p.done / p.total) * 100)) : 0;
      fill.style.width = `${pct}%`;
      pctText.textContent = p.total > 0 ? `${pct}%` : '';
      label.textContent =
        p.total > 0
          ? `${fmtSize(p.done)} / ${fmtSize(p.total)}`
          : `已下载 ${fmtSize(p.done)}`;
    });

    try {
      const path = await api.downloadUpdate();
      off();
      clear(stage);
      stage.append(
        h('div', { class: 'upd-ok' }, [
          h('div', { class: 'upd-ok-title' }, '下载完成，正在重启'),
          h('div', { class: 'upd-ok-sub' }, '程序会自己替换成新版本，几秒后重新打开'),
        ]),
      );
      setFooter([]);
      await api.applyUpdate(path);
    } catch (e) {
      off();
      clear(stage);
      stage.append(h('div', { class: 'upd-error' }, String(e instanceof Error ? e.message : e)));
      setFooter([closeBtn('关闭', true)]);
    }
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
    },
  });
  currentHandle = handle;

  subtitle.textContent = '正在检查新版本…';
  stage.append(spinner('正在检查新版本…'));
  setFooter([closeBtn('关闭')]);

  void api
    .checkUpdate()
    .then((info) => {
      emit(info.error ? null : info);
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
