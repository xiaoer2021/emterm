import { api, type FileEntry, type XferItem } from './api';
import { clear, fmtSize, fmtTime, h } from './dom';
import { confirmDialog, contextMenu, openModal, promptText, toast, type MenuItem, type ModalHandle } from './modal';
import { allItems, clearFinished } from './xfer';

type Side = 'local' | 'remote';

interface SideSpec {
  side: Side;
  title: string;
  list: (p: string) => Promise<FileEntry[]>;
  home: () => Promise<string>;
  /** 打开窗口时默认进入的目录 */
  start?: () => Promise<string>;
  mkdir: (p: string) => Promise<void>;
  remove: (e: FileEntry) => Promise<void>;
  rename: (e: FileEntry, newName: string) => Promise<void>;
  join: (dir: string, name: string) => string;
  dirname: (p: string) => string;
}

/** 右键"复制"暂存的文件，粘贴到另一侧即触发传输 */
let clip: { side: Side; paths: string[] } | null = null;

const isMac = navigator.platform.toLowerCase().includes('mac');

function joinLocal(dir: string, name: string): string {
  if (dir.endsWith('\\') || dir.endsWith('/')) return dir + name;
  return `${dir}\\${name}`;
}

function dirnameLocal(p: string): string {
  const trimmed = p.replace(/[\\/]+$/, '');
  if (/^[A-Za-z]:$/.test(trimmed)) return `${trimmed}\\`;
  const i = Math.max(trimmed.lastIndexOf('\\'), trimmed.lastIndexOf('/'));
  if (i < 0) return p;
  if (i === 2 && /^[A-Za-z]:/.test(trimmed)) return trimmed.slice(0, 3);
  return trimmed.slice(0, i);
}

function joinRemote(dir: string, name: string): string {
  return dir.endsWith('/') ? dir + name : `${dir}/${name}`;
}

function dirnameRemote(p: string): string {
  if (p === '/') return '/';
  const trimmed = p.replace(/\/+$/, '');
  const i = trimmed.lastIndexOf('/');
  return i <= 0 ? '/' : trimmed.slice(0, i);
}

function baseName(p: string): string {
  const parts = p.split(/[\\/]+/).filter(Boolean);
  return parts.length > 0 ? parts[parts.length - 1] : p;
}

const ICON_UP =
  '<svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 19V5"/><path d="M5 12l7-7 7 7"/></svg>';
const ICON_DOWN =
  '<svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 5v14"/><path d="M19 12l-7 7-7-7"/></svg>';

class FilePane {
  el: HTMLElement;
  path = '';
  dragPaths: string[] = [];

  private spec: SideSpec;
  private headEl: HTMLElement;
  private listEl: HTMLElement;
  private pathEl: HTMLInputElement;
  private statusEl: HTMLElement;
  private titleEl: HTMLElement;
  private entries: FileEntry[] = [];
  private sel = new Set<string>();
  private anchor = -1;
  private win: TransferWindow;
  private loading = false;
  private flashSet = new Set<string>();
  private flashTimer = 0;

  constructor(spec: SideSpec, win: TransferWindow) {
    this.spec = spec;
    this.win = win;

    this.pathEl = h('input', { class: 'input path-input', spellcheck: 'false' }) as HTMLInputElement;
    this.pathEl.addEventListener('keydown', (e) => {
      if (e.key === 'Enter') void this.load(this.pathEl.value.trim());
    });

    this.listEl = h('div', { class: 'xpane-list' });
    this.statusEl = h('div', { class: 'xpane-status' }, '加载中…');
    this.titleEl = h('span', { class: 'xpane-title' }, spec.title);

    this.headEl = h('div', { class: 'xpane-head' }, [
      this.titleEl,
      h('div', { class: 'spacer' }),
      h('span', { class: 'xpane-hint' }, '单击多选 · 双击传输'),
    ]);

    const navEl = h('div', { class: 'xpane-nav' }, [
      h('button', { class: 'linkbtn', title: '返回上一级目录', onclick: () => void this.load(this.spec.dirname(this.path)) }, '↑ 返回上一级'),
      h('button', { class: 'linkbtn', title: '刷新当前目录', onclick: () => void this.load(this.path) }, '刷新'),
    ]);

    this.el = h('section', { class: `xpane ${spec.side}` }, [
      this.headEl,
      h('div', { class: 'xpane-path' }, [this.pathEl]),
      navEl,
      this.listEl,
      this.statusEl,
    ]);

    this.el.addEventListener('mousedown', () => this.win.setActivePane(this.spec.side));
    this.bindDrop();
    this.bindBackgroundMenu();
  }

  private bindDrop(): void {
    const list = this.listEl;
    list.addEventListener('dragover', (e) => {
      const drag = this.win.currentDrag();
      if (!drag || drag.side === this.spec.side) return;
      e.preventDefault();
      list.classList.add('drop');
      const row = (e.target as HTMLElement).closest('.ftile.dir') as HTMLElement | null;
      list.querySelectorAll('.ftile.dragover').forEach((x) => x.classList.remove('dragover'));
      if (row) row.classList.add('dragover');
    });
    list.addEventListener('dragleave', (e) => {
      if (list.contains(e.relatedTarget as Node)) return;
      list.classList.remove('drop');
    });
    list.addEventListener('drop', (e) => {
      e.preventDefault();
      list.classList.remove('drop');
      list.querySelectorAll('.ftile.dragover').forEach((x) => x.classList.remove('dragover'));
      const row = (e.target as HTMLElement).closest('.ftile.dir') as HTMLElement | null;
      const target = row?.dataset.path || this.path;
      this.win.handleDrop(this.spec.side, target);
    });
  }

  private bindBackgroundMenu(): void {
    this.listEl.addEventListener('click', (e) => {
      if ((e.target as HTMLElement).closest('.ftile')) return;
      if (this.sel.size === 0) return;
      this.sel.clear();
      this.render();
    });
    this.listEl.addEventListener('contextmenu', (e) => {
      if ((e.target as HTMLElement).closest('.ftile')) return;
      e.preventDefault();
      const items: MenuItem[] = [];
      if (clip && clip.side !== this.spec.side) {
        items.push({ label: `粘贴（${clip.paths.length} 项）`, onClick: () => this.win.pasteInto(this.spec.side) });
        items.push('sep');
      }
      items.push({ label: '新建目录…', onClick: () => void this.mkdir() });
      items.push({ label: '刷新', onClick: () => void this.load(this.path) });
      items.push({ label: '全部选中', onClick: () => this.selectAll() });
      contextMenu(e.clientX, e.clientY, items);
    });
  }

  async init(): Promise<void> {
    try {
      const dir = this.spec.start ? await this.spec.start() : await this.spec.home();
      await this.load(dir);
    } catch (e) {
      this.error(String(e));
    }
  }

  async load(dir: string): Promise<void> {
    if (this.loading) return;
    if (!dir) return;
    this.loading = true;
    this.statusEl.textContent = '加载中…';
    try {
      const list = await this.spec.list(dir);
      this.entries = list;
      this.path = dir;
      this.pathEl.value = dir;
      this.sel.clear();
      this.anchor = -1;
      this.render();
    } catch (e) {
      this.error(String(e));
    } finally {
      this.loading = false;
    }
  }

  /** 传输完成后高亮新文件并滚动到可见位置 */
  flash(names: string[]): void {
    if (names.length === 0) return;
    this.flashSet = new Set(names);
    this.applyFlash();
    window.clearTimeout(this.flashTimer);
    this.flashTimer = window.setTimeout(() => {
      this.flashSet.clear();
      this.listEl.querySelectorAll('.ftile.flash').forEach((el) => el.classList.remove('flash'));
    }, 2200);
  }

  private applyFlash(): void {
    if (this.flashSet.size === 0) return;
    const tiles = this.listEl.querySelectorAll<HTMLElement>('.ftile');
    for (const tile of Array.from(tiles)) {
      if (this.flashSet.has(tile.dataset.name || '')) {
        tile.classList.add('flash');
        tile.scrollIntoView({ block: 'nearest' });
      }
    }
  }

  selectionCount(): number {
    return this.sel.size;
  }

  selectAll(): void {
    this.sel.clear();
    for (const e of this.entries) this.sel.add(e.path);
    this.anchor = 0;
    this.render();
  }

  selected(): FileEntry[] {
    return this.entries.filter((e) => this.sel.has(e.path));
  }

  selectedPaths(): string[] {
    return this.selected().map((e) => e.path);
  }

  selectPaths(paths: string[]): void {
    this.sel = new Set(paths);
    this.render();
  }

  private error(msg: string): void {
    clear(this.listEl);
    this.listEl.append(h('div', { class: 'xpane-empty error' }, msg));
    this.statusEl.textContent = '加载失败';
    this.entries = [];
  }

  private render(): void {
    clear(this.listEl);
    if (this.entries.length === 0) {
      this.listEl.append(h('div', { class: 'xpane-empty' }, '这个目录是空的'));
    }
    this.entries.forEach((e, idx) => this.listEl.append(this.tile(e, idx)));
    this.updateStatus();
    this.applyFlash();
    this.win.selectionChanged(this.spec.side);
  }

  private updateStatus(): void {
    const n = this.sel.size;
    this.statusEl.textContent = `${this.entries.length} 项${n > 0 ? ` · 已选 ${n} 项` : ''}`;
  }

  private icon(e: FileEntry): HTMLElement {
    const box = h('div', { class: 'ftile-icon' });
    box.innerHTML = e.isDir
      ? '<svg viewBox="0 0 24 24" width="40" height="40" aria-hidden="true">' +
        '<path class="fo-back" d="M2.5 6.8A2.3 2.3 0 0 1 4.8 4.5h4.1c.6 0 1.2.3 1.6.7l1.2 1.2h7.5a2.3 2.3 0 0 1 2.3 2.3v8.5a2.3 2.3 0 0 1-2.3 2.3H4.8a2.3 2.3 0 0 1-2.3-2.3z"/>' +
        '<path class="fo-front" d="M2.5 9.4h19v7.8a2.3 2.3 0 0 1-2.3 2.3H4.8a2.3 2.3 0 0 1-2.3-2.3z"/>' +
        '</svg>'
      : '<svg viewBox="0 0 24 24" width="36" height="36" aria-hidden="true">' +
        '<path class="fi-back" d="M6.2 2.5h7.1l4.9 4.9v14.1a1 1 0 0 1-1 1H6.2a1 1 0 0 1-1-1V3.5a1 1 0 0 1 1-1z"/>' +
        '<path class="fi-front" d="M13.3 2.5l4.9 4.9h-4.9z"/>' +
        '</svg>';
    return box;
  }

  private toggleOne(e: FileEntry, idx: number): void {
    if (this.sel.has(e.path)) this.sel.delete(e.path);
    else this.sel.add(e.path);
    this.anchor = idx;
    this.render();
  }

  private tile(e: FileEntry, idx: number): HTMLElement {
    const checked = this.sel.has(e.path);
    const check = h('span', {
      class: `ftile-check${checked ? ' on' : ''}`,
      title: '选择',
      role: 'checkbox',
      'aria-checked': checked ? 'true' : 'false',
    });
    check.addEventListener('mousedown', (ev) => {
      ev.preventDefault();
      ev.stopPropagation();
    });
    check.addEventListener('click', (ev) => {
      ev.stopPropagation();
      this.toggleOne(e, idx);
    });

    const el = h(
      'div',
      {
        class: `ftile${e.isDir ? ' dir' : ''}${checked ? ' sel' : ''}`,
        'data-path': e.path,
        'data-name': e.name,
        draggable: 'true',
        title: `${e.name}\n${e.isDir ? '文件夹' : fmtSize(e.size)} · ${fmtTime(e.modTime)}`,
      },
      [this.icon(e), h('div', { class: 'ftile-name' }, e.name), check],
    );

    el.addEventListener('click', (ev) => {
      const me = ev as MouseEvent;
      if (me.shiftKey && this.anchor >= 0) {
        const [a, b] = [Math.min(this.anchor, idx), Math.max(this.anchor, idx)];
        for (let i = a; i <= b; i++) this.sel.add(this.entries[i].path);
        this.anchor = idx;
      } else if (this.sel.has(e.path)) {
        this.sel.delete(e.path);
        this.anchor = idx;
      } else {
        this.sel.add(e.path);
        this.anchor = idx;
      }
      this.render();
    });

    el.addEventListener('dblclick', () => {
      if (e.isDir) void this.load(e.path);
      else this.win.transferFrom(this.spec.side, [e.path]);
    });

    el.addEventListener('dragstart', (ev) => {
      const paths = this.sel.has(e.path) ? this.selectedPaths() : [e.path];
      this.win.setDrag(this.spec.side, paths);
      if (!this.sel.has(e.path)) {
        this.sel.clear();
        this.sel.add(e.path);
        this.render();
      }
      (ev as DragEvent).dataTransfer?.setData('text/plain', paths.join('\n'));
      if ((ev as DragEvent).dataTransfer) (ev as DragEvent).dataTransfer!.effectAllowed = 'copy';
    });
    el.addEventListener('dragend', () => this.win.clearDrag());

    el.addEventListener('contextmenu', (ev) => {
      ev.preventDefault();
      ev.stopPropagation();
      this.win.setActivePane(this.spec.side);
      if (!this.sel.has(e.path)) {
        this.sel.clear();
        this.sel.add(e.path);
        this.anchor = idx;
        this.render();
      }
      const items: MenuItem[] = [];

      if (!e.isDir) {
        items.push({
          label: this.spec.side === 'local' ? '上传到远程' : '下载到本机',
          onClick: () => this.win.transferFrom(this.spec.side, this.selectedPaths()),
        });
      } else {
        items.push({ label: '进入', onClick: () => void this.load(e.path) });
        items.push({
          label: this.spec.side === 'local' ? '整个文件夹上传' : '整个文件夹下载',
          onClick: () => this.win.transferFrom(this.spec.side, this.selectedPaths()),
        });
      }
      items.push('sep');
      items.push({
        label: `复制${this.sel.size > 1 ? ` ${this.sel.size} 项` : ''}`,
        onClick: () => this.copySelection(),
      });
      if (clip && clip.side !== this.spec.side) {
        items.push({ label: `粘贴到当前目录（${clip.paths.length} 项）`, onClick: () => this.win.pasteInto(this.spec.side) });
      }
      items.push('sep');
      items.push({ label: '重命名…', onClick: () => void this.rename(e) });
      items.push({ label: '删除', danger: true, onClick: () => void this.remove(e) });
      items.push('sep');
      items.push({ label: '复制路径', onClick: () => void navigator.clipboard.writeText(e.path) });
      if (this.spec.side === 'remote' && e.isDir) {
        items.push({
          label: '在终端里 cd 过去',
          onClick: () => void api.write(this.win.termIdValue(), `cd '${e.path.replace(/'/g, `'\\''`)}'\r`),
        });
      }
      contextMenu((ev as MouseEvent).clientX, (ev as MouseEvent).clientY, items);
    });

    return el;
  }

  copySelection(): void {
    const paths = this.selectedPaths();
    if (paths.length === 0) return;
    clip = { side: this.spec.side, paths };
    toast(`已复制 ${paths.length} 项，切换到另一侧右键粘贴或按 Ctrl+V`, 'info', 4000);
  }

  cancelFlash(): void {
    window.clearTimeout(this.flashTimer);
    this.flashSet.clear();
  }

  private async mkdir(): Promise<void> {
    const name = await promptText('新建目录', '目录名称', '', '新建目录');
    if (!name) return;
    try {
      await this.spec.mkdir(this.spec.join(this.path, name));
      await this.load(this.path);
      this.flash([name]);
    } catch (e) {
      toast(String(e), 'error');
    }
  }

  private async rename(e: FileEntry): Promise<void> {
    const name = await promptText('重命名', '新名称', e.name);
    if (!name || name === e.name) return;
    try {
      await this.spec.rename(e, name);
      await this.load(this.path);
      this.flash([name]);
    } catch (err) {
      toast(String(err), 'error');
    }
  }

  private async remove(e: FileEntry): Promise<void> {
    const ok = await confirmDialog(
      '删除',
      `确定删除「${e.name}」？${e.isDir ? '\n（只支持删除空文件夹）' : ''}`,
      { danger: true, okText: '删除' },
    );
    if (!ok) return;
    try {
      await this.spec.remove(e);
      await this.load(this.path);
    } catch (err) {
      toast(String(err), 'error');
    }
  }
}

export class TransferWindow {
  private termId: string;
  private title: string;
  private handle: ModalHandle | null = null;
  private local!: FilePane;
  private remote!: FilePane;
  private queueEl!: HTMLElement;
  private drag: { side: Side; paths: string[] } | null = null;
  private unsubscribe: (() => void) | null = null;
  private isOpen = false;
  private upBtn!: HTMLButtonElement;
  private downBtn!: HTMLButtonElement;
  private activePane: Side = 'local';
  private pending = new Map<Side, { dir: string; names: string[] }>();
  private keyHandler: ((e: KeyboardEvent) => void) | null = null;

  constructor(termId: string, title: string) {
    this.termId = termId;
    this.title = title;
  }

  termIdValue(): string {
    return this.termId;
  }

  setActivePane(side: Side): void {
    this.activePane = side;
  }

  currentDrag(): { side: Side; paths: string[] } | null {
    return this.drag;
  }

  setDrag(side: Side, paths: string[]): void {
    this.drag = { side, paths };
  }

  clearDrag(): void {
    this.drag = null;
  }

  selectionChanged(side: Side): void {
    if (!this.upBtn || !this.downBtn) return;
    const up = this.local.selectionCount();
    const down = this.remote.selectionCount();
    this.upBtn.disabled = up === 0;
    this.downBtn.disabled = down === 0;
    this.upBtn.querySelector('.tbtn-count')!.textContent = up > 0 ? `${up} 项` : '';
    this.downBtn.querySelector('.tbtn-count')!.textContent = down > 0 ? `${down} 项` : '';
    void side;
  }

  async open(): Promise<void> {
    const localSpec: SideSpec = {
      side: 'local',
      title: '本机',
      list: (p) => api.localList(p),
      home: () => api.localHome(),
      start: () => api.localDownloads(),
      mkdir: (p) => api.localMkdir(p),
      remove: (e) => api.localRemove(e.path, e.isDir),
      rename: async (e, name) => api.localRename(e.path, joinLocal(dirnameLocal(e.path), name)),
      join: joinLocal,
      dirname: dirnameLocal,
    };

    const remoteSpec: SideSpec = {
      side: 'remote',
      title: '远程',
      list: (p) => api.sftpList(this.termId, p),
      home: () => api.sftpHome(this.termId),
      start: () => Promise.resolve('/'),
      mkdir: (p) => api.sftpMkdir(this.termId, p),
      remove: (e) => api.sftpRemove(this.termId, e.path, e.isDir),
      rename: async (e, name) => api.sftpRename(this.termId, e.path, joinRemote(dirnameRemote(e.path), name)),
      join: joinRemote,
      dirname: dirnameRemote,
    };

    this.local = new FilePane(localSpec, this);
    this.remote = new FilePane(remoteSpec, this);

    const mkBtn = (dir: 'up' | 'down'): HTMLButtonElement => {
      const btn = h('button', { class: `tbtn ${dir}` }) as HTMLButtonElement;
      btn.innerHTML = `${dir === 'up' ? ICON_UP : ICON_DOWN}<span class="tbtn-label">${dir === 'up' ? '上传' : '下载'}</span><span class="tbtn-count"></span>`;
      btn.disabled = true;
      return btn;
    };

    this.upBtn = mkBtn('up');
    this.upBtn.title = '把选中的本机文件上传到远程当前目录';
    this.upBtn.addEventListener('click', () => {
      const paths = this.local.selectedPaths();
      if (paths.length === 0) return;
      void api.uploadPaths(this.termId, paths, this.remote.path).catch((e) => toast(String(e), 'error'));
      this.remember('remote', this.remote.path, paths);
    });

    this.downBtn = mkBtn('down');
    this.downBtn.title = '把选中的远程文件下载到本机当前目录';
    this.downBtn.addEventListener('click', () => {
      const paths = this.remote.selectedPaths();
      if (paths.length === 0) return;
      void api.downloadPaths(this.termId, paths, this.local.path).catch((e) => toast(String(e), 'error'));
      this.remember('local', this.local.path, paths);
    });

    this.queueEl = h('div', { class: 'queue-list' });

    const body = h('div', { class: 'xfer' }, [
      h('div', { class: 'xfer-panes' }, [
        this.local.el,
        h('div', { class: 'xfer-buttons' }, [this.upBtn, this.downBtn]),
        this.remote.el,
      ]),
      h('div', { class: 'xfer-queue' }, [
        h('div', { class: 'xfer-queue-head' }, [
          h('span', { class: 'xpane-title' }, '传输队列'),
          h('div', { class: 'spacer' }),
          h('button', {
            class: 'btn',
            onclick: () => {
              clearFinished();
            },
          }, '清空已完成'),
        ]),
        this.queueEl,
      ]),
    ]);

    this.handle = openModal({
      title: `文件传输 · ${this.title}`,
      body,
      width: 1080,
      bodyClass: 'xfer-body',
      onClose: () => {
        this.isOpen = false;
        this.unsubscribe?.();
        this.unsubscribe = null;
        if (this.keyHandler) document.removeEventListener('keydown', this.keyHandler, true);
        this.keyHandler = null;
        this.local.cancelFlash();
        this.remote.cancelFlash();
        closeTransferWindow(this);
      },
    });
    this.isOpen = true;

    this.keyHandler = (e: KeyboardEvent) => {
      const t = e.target as HTMLElement | null;
      if (t && (t.tagName === 'INPUT' || t.tagName === 'TEXTAREA')) return;
      const mod = isMac ? e.metaKey : e.ctrlKey;
      if (!mod) return;
      const k = e.key.toLowerCase();
      if (k === 'c') {
        e.preventDefault();
        (this.activePane === 'local' ? this.local : this.remote).copySelection();
      } else if (k === 'v') {
        e.preventDefault();
        this.pasteInto(this.activePane);
      } else if (k === 'a') {
        e.preventDefault();
        (this.activePane === 'local' ? this.local : this.remote).selectAll();
      }
    };
    document.addEventListener('keydown', this.keyHandler, true);

    this.unsubscribe = subscribeRerender(this.renderQueue.bind(this));
    this.renderQueue();
    await Promise.all([this.local.init(), this.remote.init()]);
    this.selectionChanged('local');
  }

  private remember(side: Side, dir: string, paths: string[]): void {
    this.pending.set(side, { dir, names: paths.map(baseName) });
  }

  pasteInto(side: Side): void {
    if (!clip || clip.side === side) return;
    const pane = side === 'local' ? this.local : this.remote;
    void (side === 'remote'
      ? api.uploadPaths(this.termId, clip.paths, pane.path)
      : api.downloadPaths(this.termId, clip.paths, pane.path)
    ).catch((e) => toast(String(e), 'error'));
    this.remember(side, pane.path, clip.paths);
  }

  private renderQueue(): void {
    if (!this.queueEl || !this.isOpen) return;
    clear(this.queueEl);
    const items = allItems();
    if (items.length === 0) {
      this.queueEl.append(h('div', { class: 'xpane-empty' }, '还没有传输任务。双击文件、拖拽，或选中后点上/下载。'));
      return;
    }
    for (const it of [...items].reverse()) {
      this.queueEl.append(this.queueRow(it));
    }
  }

  private queueRow(it: XferItem): HTMLElement {
    const pct = it.status === 'done' ? 100 : it.total > 0 ? Math.min(100, Math.floor((it.done / it.total) * 100)) : 0;
    const statusText =
      it.status === 'queued' ? '排队中'
      : it.status === 'running' ? `${pct}%`
      : it.status === 'done' ? '完成'
      : '失败';
    return h('div', { class: `qrow ${it.status}`, title: it.error || '' }, [
      h('span', { class: 'qdir' }, it.direction === 'up' ? '↑' : '↓'),
      h('span', { class: 'qname' }, it.name),
      h('div', { class: 'qbar' }, [
        h('div', { class: 'qfill', style: `width:${it.status === 'error' ? 100 : pct}%` }),
      ]),
      h('span', { class: 'qstatus' }, statusText),
      it.status === 'error' ? h('span', { class: 'qerr', title: it.error }, '查看原因') : null,
    ]);
  }

  /** 传输完成后刷新两侧，并把刚传完的文件高亮出来 */
  refresh(): void {
    if (!this.isOpen) return;
    const flashLocal = this.pending.get('local');
    const flashRemote = this.pending.get('remote');
    this.pending.clear();

    void this.local.load(this.local.path).then(() => {
      if (flashLocal && this.local.path === flashLocal.dir) this.local.flash(flashLocal.names);
    });
    void this.remote.load(this.remote.path).then(() => {
      if (flashRemote && this.remote.path === flashRemote.dir) this.remote.flash(flashRemote.names);
    });
  }

  close(): void {
    this.handle?.close();
  }

  transferFrom(side: Side, paths: string[]): void {
    if (paths.length === 0) return;
    if (side === 'local') {
      void api.uploadPaths(this.termId, paths, this.remote.path).catch((e) => toast(String(e), 'error'));
      this.remember('remote', this.remote.path, paths);
    } else {
      void api.downloadPaths(this.termId, paths, this.local.path).catch((e) => toast(String(e), 'error'));
      this.remember('local', this.local.path, paths);
    }
  }

  handleDrop(target: Side, targetDir: string): void {
    const drag = this.drag;
    this.drag = null;
    if (!drag || drag.side === target || drag.paths.length === 0) return;
    if (target === 'remote') {
      void api.uploadPaths(this.termId, drag.paths, targetDir).catch((e) => toast(String(e), 'error'));
      this.remember('remote', targetDir, drag.paths);
    } else {
      void api.downloadPaths(this.termId, drag.paths, targetDir).catch((e) => toast(String(e), 'error'));
      this.remember('local', targetDir, drag.paths);
    }
  }
}

/* 单例 + 订阅转发 */
let currentWindow: TransferWindow | null = null;

function closeTransferWindow(w: TransferWindow): void {
  if (currentWindow === w) currentWindow = null;
}

const rerenderHooks: Array<() => void> = [];

function subscribeRerender(fn: () => void): () => void {
  rerenderHooks.push(fn);
  return () => {
    const i = rerenderHooks.indexOf(fn);
    if (i >= 0) rerenderHooks.splice(i, 1);
  };
}

export function notifyTransferChange(): void {
  for (const fn of rerenderHooks) fn();
}

export function openTransfer(termId: string, title: string): void {
  if (currentWindow) {
    currentWindow.refresh();
    return;
  }
  const w = new TransferWindow(termId, title);
  currentWindow = w;
  void w.open();
}

export function activeTransferWindow(): TransferWindow | null {
  return currentWindow;
}

export function closeActiveTransfer(): void {
  currentWindow?.close();
}
