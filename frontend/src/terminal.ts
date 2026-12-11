import { Terminal, type FontWeight } from '@xterm/xterm';
import { FitAddon } from '@xterm/addon-fit';
import { WebglAddon } from '@xterm/addon-webgl';
import '@xterm/xterm/css/xterm.css';

import type { Settings } from './api';
import { h } from './dom';
import { addHistory, suggestAll } from './history';
import { describe } from './commands';
import { colorize } from './highlight';
import { themeByName } from './themes';

async function readClipboard(): Promise<string> {
  try {
    return await navigator.clipboard.readText();
  } catch {
    return '';
  }
}

function writeClipboard(text: string): void {
  void navigator.clipboard.writeText(text).catch(() => undefined);
}

/**
 * 解析 OSC 7 里的目录（shell 每次出提示符时上报）。
 * 形如 file://host/home/user 或 file:///home/user，非绝对路径一律不认。
 */
export function parseOsc7(payload: string): string {
  if (!payload.startsWith('file://')) return '';
  const rest = payload.slice('file://'.length);
  const slash = rest.indexOf('/');
  if (slash < 0) return '';
  const p = rest.slice(slash);
  if (!p.startsWith('/')) return '';
  try {
    return decodeURIComponent(p);
  } catch {
    return p;
  }
}

export interface TermViewOptions {
  termId: string;
  sessionId: string;
  name: string;
  settings: Settings;
  onFocusRequest?: () => void;
  onResize?: (cols: number, rows: number) => void;
  /** shell 上报了新的当前目录（OSC 7） */
  onCwd?: (dir: string) => void;
}

export class TermView {
  readonly termId: string;
  readonly sessionId: string;
  readonly el: HTMLElement;

  private term: Terminal;
  private fitAddon: FitAddon;
  private host: HTMLElement;
  private menu: HTMLElement;
  private decoder = new TextDecoder('utf-8');
  private settings: Settings;
  private disposed = false;
  private raf = 0;
  private line = '';
  private matches: string[] = [];
  private selIdx = 0;
  private gutter: HTMLElement | null = null;
  private lineNumbersOn = true;
  private gutterRaf = 0;
  private cwdDir = '';

  constructor(o: TermViewOptions) {
    this.termId = o.termId;
    this.sessionId = o.sessionId;
    this.settings = o.settings;

    this.host = h('div', { class: 'term-canvas' });
    this.menu = h('div', { class: 'completion-menu' });
    this.el = h('div', { class: 'term-host', 'data-term': o.termId }, [this.host, this.menu]);

    this.term = new Terminal({
      fontFamily: o.settings.fontFamily,
      fontSize: o.settings.fontSize,
      fontWeight: (o.settings.fontWeight || 400) as FontWeight,
      fontWeightBold: '700' as FontWeight,
      lineHeight: o.settings.lineHeight,
      scrollback: o.settings.scrollback,
      cursorBlink: o.settings.cursorBlink,
      cursorStyle: o.settings.cursorStyle,
      theme: themeByName(o.settings.theme).theme,
      allowProposedApi: true,
      allowTransparency: false,
      customGlyphs: true,
      macOptionIsMeta: true,
      smoothScrollDuration: 0,
      scrollOnUserInput: true,
      drawBoldTextInBrightColors: true,
    });
    this.fitAddon = new FitAddon();
    this.term.loadAddon(this.fitAddon);

    // shell 出提示符时用 OSC 7 上报当前目录，记下来当作「拖文件进终端」的落点
    try {
      this.term.parser.registerOscHandler(7, (data) => {
        const dir = parseOsc7(data);
        if (dir && dir !== this.cwdDir) {
          this.cwdDir = dir;
          o.onCwd?.(dir);
        }
        return true;
      });
    } catch {
      /* 老版本 xterm 没这个 API，退回主目录 */
    }

    this.term.onData((data) => {
      this.trackInput(data);
      void apiWrite(this.termId, data);
    });
    this.el.addEventListener('focusin', () => {
      if (!this.settings.disableEnglishInput) void apiEnglish(true);
    });
    this.el.addEventListener('focusout', (e) => {
      if (this.el.contains(e.relatedTarget as Node)) return;
      this.closeSuggestions();
      if (!this.settings.disableEnglishInput) void apiEnglish(false);
    });

    this.term.onResize(({ cols, rows }) => {
      void apiResize(this.termId, cols, rows);
      o.onResize?.(cols, rows);
    });
    this.term.onSelectionChange(() => {
      if (!this.settings.copyOnSelect) return;
      const sel = this.term.getSelection();
      if (sel) writeClipboard(sel);
    });

    this.term.attachCustomKeyEventHandler((e) => {
      if (e.type !== 'keydown') return true;
      if (e.ctrlKey && e.shiftKey && e.key.toLowerCase() === 'c') {
        const sel = this.term.getSelection();
        if (sel) writeClipboard(sel);
        return false;
      }
      if (e.ctrlKey && e.shiftKey && e.key.toLowerCase() === 'v') {
        void readClipboard().then((txt) => {
          if (txt) this.term.paste(txt);
        });
        return false;
      }
      // Windows Terminal 的习惯：有选中时 Ctrl+C 复制，否则照常发 SIGINT
      if (e.ctrlKey && !e.shiftKey && !e.altKey && e.key.toLowerCase() === 'c') {
        const sel = this.term.getSelection();
        if (sel) {
          writeClipboard(sel);
          this.term.clearSelection();
          return false;
        }
        return true;
      }
      if (e.ctrlKey && !e.shiftKey && !e.altKey && e.key.toLowerCase() === 'v') {
        void readClipboard().then((txt) => {
          if (txt) this.term.paste(txt);
        });
        return false;
      }
      return true;
    });

    this.host.addEventListener('contextmenu', (e) => {
      e.preventDefault();
      if (!this.settings.rightClickPaste) return;
      const sel = this.term.getSelection();
      if (sel) {
        writeClipboard(sel);
        this.term.clearSelection();
        return;
      }
      void readClipboard().then((txt) => {
        if (txt) this.term.paste(txt);
      });
    });
    this.host.addEventListener('mousedown', () => o.onFocusRequest?.());
  }

  mount(parent: HTMLElement): void {
    parent.append(this.el);
    this.term.open(this.host);
    this.setLineNumbers(!this.settings.disableLineNumbers);
    this.term.onScroll(() => this.updateGutter());
    try {
      const webgl = new WebglAddon();
      webgl.onContextLoss(() => {
        try {
          webgl.dispose();
        } catch {
          /* ignore */
        }
      });
      this.term.loadAddon(webgl);
    } catch {
      /* canvas renderer fallback */
    }
    this.refit();
  }

  setVisible(v: boolean): void {
    this.el.classList.toggle('active', v);
    if (v) this.refit();
  }

  /* ---------- 命令历史与补全 ---------- */

  private trackInput(data: string): void {
    if (data.includes('\x1b')) {
      this.line = '';
      this.closeSuggestions();
      return;
    }
    let touched = false;
    for (const ch of data) {
      if (ch === '\r' || ch === '\n') {
        if (this.line.trim()) addHistory(this.line);
        this.line = '';
        touched = true;
      } else if (ch === '\x7f' || ch === '\b') {
        this.line = this.line.slice(0, -1);
        touched = true;
      } else if (ch >= ' ') {
        this.line += ch;
        touched = true;
      }
    }
    if (touched) this.refreshSuggest();
  }

  private refreshSuggest(): void {
    const line = this.line;
    if (line.length < 2 || line !== line.trimStart()) {
      this.closeSuggestions();
      return;
    }
    const list = suggestAll(line);
    if (list.length === 0) {
      this.closeSuggestions();
      return;
    }
    this.matches = list;
    this.selIdx = 0;
    this.renderMenu();
  }

  private renderMenu(): void {
    this.menu.innerHTML = '';
    const prefixLen = this.line.length;

    for (let i = 0; i < this.matches.length; i++) {
      const cmd = this.matches[i];
      const desc = cmd === this.line ? '直接执行你输入的命令' : describe(cmd);
      const row = h('div', { class: `completion-row${i === this.selIdx ? ' sel' : ''}` }, [
        h('span', { class: 'cx-cmd' }, [
          h('span', { class: 'cx-pfx' }, cmd.slice(0, prefixLen)),
          h('span', { class: 'cx-rest' }, cmd.slice(prefixLen)),
        ]),
        desc ? h('span', { class: 'cx-desc' }, desc) : null,
      ]);
      row.addEventListener('mousedown', (e) => {
        e.preventDefault();
        e.stopPropagation();
        this.selIdx = i;
        this.acceptSuggestion();
      });
      this.menu.appendChild(row);
    }

    this.menu.style.display = 'block';
    this.positionMenu();
  }

  private positionMenu(): void {
    const ta = (this.term as unknown as { textarea?: HTMLTextAreaElement }).textarea;
    if (!ta) return;
    const hostRect = this.el.getBoundingClientRect();
    const r = ta.getBoundingClientRect();
    const lineH = r.height || this.settings.fontSize * this.settings.lineHeight;
    const w = this.menu.offsetWidth || 320;
    const hgt = this.menu.offsetHeight || 200;

    const left = Math.max(6, Math.min(r.left - hostRect.left, hostRect.width - w - 8));
    let top = r.top - hostRect.top + lineH + 4;
    if (top + hgt > hostRect.height - 8) {
      top = Math.max(6, r.top - hostRect.top - hgt - 4);
    }
    this.menu.style.left = `${left}px`;
    this.menu.style.top = `${top}px`;
  }

  closeSuggestions(): void {
    this.matches = [];
    this.selIdx = 0;
    this.menu.style.display = 'none';
  }

  hasSuggestions(): boolean {
    return this.matches.length > 0;
  }

  moveSuggestion(delta: number): void {
    if (!this.matches.length) return;
    this.selIdx = (this.selIdx + delta + this.matches.length) % this.matches.length;
    const rows = this.menu.querySelectorAll('.completion-row');
    rows.forEach((row, i) => row.classList.toggle('sel', i === this.selIdx));
    rows[this.selIdx]?.scrollIntoView({ block: 'nearest' });
  }

  acceptSuggestion(): void {
    const cmd = this.matches[this.selIdx];
    if (!cmd) return;
    const rest = cmd.slice(this.line.length);
    if (rest) {
      this.line += rest;
      void apiWrite(this.termId, rest);
    }
    this.closeSuggestions();
  }

  /** 回车：用选中的命令替换当前行并直接执行 */
  acceptSuggestionAndRun(): void {
    const cmd = this.matches[this.selIdx];
    if (!cmd) return;
    // 这条是真正执行掉的命令，先记进历史（否则从面板里选中的命令永远不进历史）
    addHistory(cmd);
    this.line = '';
    this.closeSuggestions();
    // \x15 = Ctrl+U，先清掉已经输入的前缀，再回车执行
    void apiWrite(this.termId, `\x15${cmd}\r`);
  }

  /** 终端里的 Tab：面板开着就采用，否则照常发给 shell。 */
  handleTab(): void {
    if (this.hasSuggestions()) {
      this.acceptSuggestion();
      return;
    }
    void apiWrite(this.termId, '\t');
  }

  focus(): void {
    this.term.focus();
  }

  clear(): void {
    this.term.clear();
  }

  write(bytes: Uint8Array): void {
    if (this.disposed) return;
    const text = this.decoder.decode(bytes, { stream: true });
    if (!text) return;
    this.term.write(this.settings.disableHighlight ? text : colorize(text));
    this.updateGutter();
  }

  /** 把一段文本填进终端输入（历史命令面板用） */
  insertText(text: string): void {
    if (this.disposed) return;
    void apiWrite(this.termId, text);
    this.term.focus();
  }

  writeText(text: string): void {
    if (this.disposed) return;
    this.term.write(text);
  }

  selection(): string {
    return this.term.getSelection();
  }

  /** shell 最近一次上报的远程目录；空字符串表示还没拿到 */
  currentDir(): string {
    return this.cwdDir;
  }

  /** 最近若干行终端输出（含 scrollback），给 AI 当上下文用 */
  tailLines(limit = 40): string {
    if (this.disposed || limit <= 0) return '';
    const buf = this.term.buffer.active;
    const from = Math.max(0, buf.length - limit);
    const out: string[] = [];
    for (let i = from; i < buf.length; i++) {
      const text = buf.getLine(i)?.translateToString(true)?.trimEnd() ?? '';
      if (text) out.push(text);
    }
    return out.join('\n');
  }

  size(): { cols: number; rows: number } {
    return { cols: this.term.cols, rows: this.term.rows };
  }

  applySettings(s: Settings): void {
    const themeChanged = s.theme !== this.settings.theme;
    this.settings = s;
    this.term.options.fontFamily = s.fontFamily;
    this.term.options.fontSize = s.fontSize;
    this.term.options.fontWeight = (s.fontWeight || 400) as FontWeight;
    this.term.options.lineHeight = s.lineHeight;
    this.term.options.scrollback = s.scrollback;
    this.term.options.cursorBlink = s.cursorBlink;
    this.term.options.cursorStyle = s.cursorStyle;
    if (themeChanged) this.term.options.theme = themeByName(s.theme).theme;
    this.refit();
  }

  refit(): void {
    if (this.disposed) return;
    if (this.raf) cancelAnimationFrame(this.raf);
    this.raf = requestAnimationFrame(() => {
      this.raf = 0;
      if (this.disposed) return;
      const rect = this.el.getBoundingClientRect();
      if (rect.width < 20 || rect.height < 20) return;
      try {
        this.fitAddon.fit();
      } catch {
        /* ignore */
      }
      this.updateGutter();
    });
  }

  /* ---------- 行号 ---------- */

  setLineNumbers(on: boolean): void {
    this.lineNumbersOn = on;
    this.el.classList.toggle('with-lines', on);
    if (on && !this.gutter) {
      this.gutter = h('div', { class: 'term-gutter' });
      this.el.insertBefore(this.gutter, this.host);
    }
    if (this.gutter) this.gutter.style.display = on ? '' : 'none';
    this.updateGutter();
    this.refit();
  }

  private updateGutter(): void {
    if (!this.lineNumbersOn || !this.gutter || this.disposed || this.gutterRaf) return;
    this.gutterRaf = requestAnimationFrame(() => {
      this.gutterRaf = 0;
      this.renderGutter();
    });
  }

  private renderGutter(): void {
    if (!this.gutter) return;
    const b = this.term.buffer.active;
    const rows = this.term.rows;
    if (!rows) return;
    const top = Math.max(0, b.viewportY);
    const screen = this.host.querySelector('.xterm-screen') as HTMLElement | null;
    const cellH = screen && screen.clientHeight > 0 ? screen.clientHeight / rows : 16;
    const g = this.gutter;
    g.style.fontFamily = this.settings.fontFamily;
    g.style.fontSize = `${Math.max(9, this.settings.fontSize - 3)}px`;

    if (g.childElementCount !== rows) {
      g.innerHTML = '';
      for (let i = 0; i < rows; i++) {
        const d = document.createElement('div');
        d.className = 'term-gutter-line';
        g.append(d);
      }
    }
    for (let i = 0; i < rows; i++) {
      const d = g.children[i] as HTMLElement;
      d.style.height = `${cellH}px`;
      d.style.lineHeight = `${cellH}px`;
      const n = String(top + i + 1);
      if (d.textContent !== n) d.textContent = n;
    }
  }

  dispose(): void {
    if (this.disposed) return;
    this.disposed = true;
    if (this.raf) cancelAnimationFrame(this.raf);
    if (this.gutterRaf) cancelAnimationFrame(this.gutterRaf);
    try {
      this.term.dispose();
    } catch {
      /* ignore */
    }
    this.el.remove();
  }
}

async function apiWrite(termId: string, data: string): Promise<void> {
  try {
    await window.go.main.App.Write(termId, data);
  } catch {
    /* session may be closed */
  }
}

async function apiResize(termId: string, cols: number, rows: number): Promise<void> {
  try {
    await window.go.main.App.Resize(termId, cols, rows);
  } catch {
    /* ignore */
  }
}

async function apiEnglish(on: boolean): Promise<void> {
  try {
    await window.go.main.App.SetEnglishInput(on);
  } catch {
    /* ignore */
  }
}

export function b64ToBytes(b64: string): Uint8Array {
  const bin = atob(b64);
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}
