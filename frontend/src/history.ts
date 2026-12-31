import { COMMANDS } from './commands';

const BASE = 'emterm.history';
const MAX = 800;

const BUILTIN = COMMANDS;

/** 当前历史的作用域（一般用 user@host），切换会话时由主程序调用 */
let scope = '';

let cache: string[] | null = null;

function key(): string {
  return scope ? `${BASE}.${scope}` : BASE;
}

export function setHistoryScope(next: string): void {
  const v = next.trim();
  if (v === scope) return;
  scope = v;
  cache = null;
}

export function historyScope(): string {
  return scope;
}

function load(): string[] {
  if (cache) return cache;
  try {
    const raw = localStorage.getItem(key());
    const arr: unknown = raw ? JSON.parse(raw) : [];
    cache = Array.isArray(arr) ? arr.filter((x): x is string => typeof x === 'string') : [];
  } catch {
    cache = [];
  }
  return cache;
}

function save(list: string[]): void {
  cache = list;
  try {
    localStorage.setItem(key(), JSON.stringify(list));
  } catch {
    /* 存储满了就只保留内存 */
  }
}

export function addHistory(cmd: string): void {
  const v = cmd.trim();
  if (v.length < 2 || v.startsWith('stty ') || v.startsWith('PS1=')) return;
  const list = load().filter((x) => x !== v);
  list.unshift(v);
  save(list.slice(0, MAX));
}

/** 这台设备最近用过的命令（新的在前） */
export function recentHistory(limit = 200): string[] {
  return load().slice(0, limit);
}

/** 匹配优先级：完全一致 > 同一命令带参数 > 只是开头相同 */
function score(cmd: string, prefix: string): number {
  if (cmd === prefix) return 0;
  if (cmd.startsWith(`${prefix} `)) return 1;
  if (cmd.startsWith(prefix)) return 2;
  return 9;
}

export function suggestAll(prefix: string, limit = 60): string[] {
  if (prefix.length < 2) return [];
  const seen = new Set<string>();
  const hits: string[] = [];

  const consider = (cmd: string): void => {
    if (seen.has(cmd)) return;
    if (!cmd.startsWith(prefix)) return;
    seen.add(cmd);
    hits.push(cmd);
  };

  for (const cmd of load()) consider(cmd);
  for (const cmd of BUILTIN) consider(cmd);

  // 历史命令和内置命令优先；只有完全没有匹配时，才把用户输入原文作为兜底项，
  // 这样输入了不存在的命令（如 catl）时补全面板仍在，回车/确认键只会补全或关闭面板，不会直接执行。
  const bare = /^[A-Za-z0-9_.:/-]+$/.test(prefix);
  if (hits.length === 0 && bare) {
    seen.add(prefix);
    hits.push(prefix);
  }

  hits.sort((a, b) => {
    const d = score(a, prefix) - score(b, prefix);
    if (d !== 0) return d;
    return a.length - b.length || a.localeCompare(b);
  });
  return hits.slice(0, limit);
}

export function historySize(): number {
  return load().length;
}

export function clearHistory(): void {
  save([]);
}
