import type { XferItem } from './api';

const items = new Map<string, XferItem>();
const order: string[] = [];
const subs: Array<() => void> = [];
const MAX_ITEMS = 300;

function notify(): void {
  for (const fn of subs) fn();
}

function push(it: XferItem): void {
  if (!items.has(it.id)) {
    order.push(it.id);
    if (order.length > MAX_ITEMS) {
      const old = order.shift();
      if (old) items.delete(old);
    }
  }
  items.set(it.id, it);
}

export function ingestQueue(list: XferItem[]): void {
  for (const it of list) push({ ...it, status: it.status || 'queued' });
  notify();
}

export function ingestItem(it: XferItem): void {
  const prev = items.get(it.id);
  push(prev && it.status === 'running' ? { ...prev, ...it, status: 'running' } : it);
  notify();
}

export function subscribe(fn: () => void): void {
  subs.push(fn);
}

export function allItems(): XferItem[] {
  return order.map((id) => items.get(id)).filter((x): x is XferItem => !!x);
}

export function activeItem(): XferItem | null {
  const all = allItems();
  for (let i = all.length - 1; i >= 0; i--) {
    if (all[i].status === 'running' || all[i].status === 'queued') return all[i];
  }
  return null;
}

export function clearFinished(): void {
  for (const id of [...order]) {
    const it = items.get(id);
    if (it && (it.status === 'done' || it.status === 'error')) {
      items.delete(id);
      const i = order.indexOf(id);
      if (i >= 0) order.splice(i, 1);
    }
  }
  notify();
}
