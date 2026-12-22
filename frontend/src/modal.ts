import { h } from './dom';

export interface ModalHandle {
  el: HTMLElement;
  close: () => void;
}

export interface ModalOptions {
  title: string;
  body: HTMLElement;
  footer?: HTMLElement[];
  width?: number;
  bodyClass?: string;
  /** 点遮罩是否关闭，默认 true；需要用户明确选择的弹窗（如权限授权）应传 false */
  dismissOnOverlay?: boolean;
  /** 按 Esc 是否关闭，默认 true */
  dismissOnEsc?: boolean;
  /** 标题栏右上角是否显示 ✕，默认 true */
  showCloseBtn?: boolean;
  onClose?: () => void;
}

/** 当前打开的弹窗栈：只有最顶层的弹窗响应 Esc，避免一次按键关掉多层。 */
const modalStack: Array<{ close: () => void }> = [];
let openCount = 0;

export function openModal(o: ModalOptions): ModalHandle {
  const overlay = h('div', { class: 'overlay' });
  const closeBtn = o.showCloseBtn === false
    ? null
    : h('button', { class: 'btn icon', title: '关闭', onclick: () => close() }, '✕');

  const modal = h('div', { class: 'modal', style: `width:${o.width ?? 520}px` }, [
    h('div', { class: 'modal-head' }, [h('span', { class: 'modal-title' }, o.title), closeBtn]),
    h('div', { class: `modal-body${o.bodyClass ? ` ${o.bodyClass}` : ''}` }, [o.body]),
    o.footer ? h('div', { class: 'modal-foot' }, o.footer) : null,
  ]);

  let entry: { close: () => void };

  function onKey(e: KeyboardEvent): void {
    if (e.key !== 'Escape') return;
    if (modalStack[modalStack.length - 1] !== entry) return;
    e.preventDefault();
    e.stopPropagation();
    // 顶层弹窗明确不响应 Esc 时，也不让下面的 AI 弹窗 / 面板借机关闭
    e.stopImmediatePropagation();
    if (o.dismissOnEsc !== false) close();
  }

  function close(): void {
    if (!overlay.isConnected) return;
    overlay.remove();
    const i = modalStack.indexOf(entry);
    if (i >= 0) modalStack.splice(i, 1);
    openCount = Math.max(0, openCount - 1);
    document.removeEventListener('keydown', onKey, true);
    o.onClose?.();
  }
  entry = { close };

  if (o.dismissOnOverlay !== false) {
    overlay.addEventListener('mousedown', (e) => {
      if (e.target === overlay) close();
    });
  }
  document.addEventListener('keydown', onKey, true);

  overlay.append(modal);
  document.body.append(overlay);
  modalStack.push(entry);
  openCount++;

  const first = modal.querySelector<HTMLElement>('input, textarea, select, button.btn.primary');
  if (first) window.setTimeout(() => first.focus(), 30);

  return { el: modal, close };
}

export function modalOpen(): boolean {
  return openCount > 0;
}

export function confirmDialog(
  title: string,
  message: string,
  opts?: { okText?: string; danger?: boolean },
): Promise<boolean> {
  return new Promise((resolve) => {
    let done = false;
    const finish = (v: boolean): void => {
      if (done) return;
      done = true;
      handle.close();
      resolve(v);
    };
    const body = h('div', { class: 'confirm-text' }, message);
    const cancel = h('button', { class: 'btn', onclick: () => finish(false) }, '取消');
    const ok = h(
      'button',
      {
        class: `btn ${opts?.danger ? 'danger' : 'primary'}`,
        onclick: () => finish(true),
      },
      opts?.okText ?? '确定',
    );
    const handle = openModal({ title, body, footer: [cancel, ok], width: 420, onClose: () => finish(false) });
  });
}

export function promptText(
  title: string,
  label: string,
  value = '',
  placeholder = '',
): Promise<string | null> {
  return new Promise((resolve) => {
    let done = false;
    const input = h('input', { class: 'input', value, placeholder });
    const finish = (v: string | null): void => {
      if (done) return;
      done = true;
      handle.close();
      resolve(v);
    };
    input.addEventListener('keydown', (e) => {
      if (e.key === 'Enter') finish(input.value.trim());
    });
    const body = h('div', { class: 'field' }, [h('label', null, label), input]);
    const cancel = h('button', { class: 'btn', onclick: () => finish(null) }, '取消');
    const ok = h('button', { class: 'btn primary', onclick: () => finish(input.value.trim()) }, '确定');
    const handle = openModal({ title, body, footer: [cancel, ok], width: 420, onClose: () => finish(null) });
    window.setTimeout(() => {
      input.focus();
      input.select();
    }, 40);
  });
}

const TOAST_ICON: Record<string, string> = {
  info: 'i',
  ok: '✓',
  error: '!',
};

export function toast(message: string, kind: 'info' | 'ok' | 'error' = 'info', ms = 3200): void {
  let host = document.getElementById('toasts');
  if (!host) {
    host = h('div', { id: 'toasts' });
    document.body.append(host);
  }
  const el = h('div', { class: `toast ${kind}`, role: 'status' }, [
    h('span', { class: 'toast-ico' }, TOAST_ICON[kind] ?? 'i'),
    h('span', { class: 'toast-msg' }, message),
  ]);
  el.addEventListener('click', () => dismiss());
  host.append(el);

  let closed = false;
  const dismiss = (): void => {
    if (closed) return;
    closed = true;
    el.classList.add('leaving');
    window.setTimeout(() => el.remove(), 220);
  };
  window.setTimeout(dismiss, ms);
}

export type MenuItem =
  | 'sep'
  | {
      label: string;
      onClick?: () => void;
      danger?: boolean;
      disabled?: boolean;
      /** 二级菜单：鼠标移上去就展开 */
      submenu?: MenuItem[];
    };

export function contextMenu(x: number, y: number, items: MenuItem[]): void {
  document.querySelectorAll('.menu').forEach((m) => m.remove());
  const submenus: HTMLElement[] = [];

  const build = (list: MenuItem[], depth: number): HTMLElement => {
    const menu = h('div', { class: `menu${depth > 0 ? ' submenu' : ''}` });
    for (const it of list) {
      if (it === 'sep') {
        menu.append(h('div', { class: 'menu-sep' }));
        continue;
      }
      const hasSub = !!it.submenu && it.submenu.length > 0;
      const el = h(
        'div',
        {
          class: `menu-item${it.danger ? ' danger' : ''}${it.disabled ? ' disabled' : ''}${hasSub ? ' has-sub' : ''}`,
          onclick: () => {
            if (it.disabled) return;
            if (hasSub) {
              openSub(el, it.submenu!, depth + 1);
              return;
            }
            closeAll();
            it.onClick?.();
          },
        },
        hasSub ? [h('span', null, it.label), h('span', { class: 'menu-caret' }, '›')] : it.label,
      );
      if (hasSub) el.addEventListener('mouseenter', () => openSub(el, it.submenu!, depth + 1));
      menu.append(el);
    }
    return menu;
  };

  const closeSubsFrom = (depth: number): void => {
    while (submenus.length > depth) {
      submenus.pop()?.remove();
    }
  };

  const openSub = (anchor: HTMLElement, list: MenuItem[], depth: number): void => {
    closeSubsFrom(depth - 1);
    const sub = build(list, depth);
    document.body.append(sub);
    submenus.push(sub);
    const r = anchor.getBoundingClientRect();
    sub.style.left = `${Math.round(r.right - 4)}px`;
    sub.style.top = `${Math.round(r.top - 4)}px`;
    const sr = sub.getBoundingClientRect();
    if (sr.right > window.innerWidth - 6) sub.style.left = `${Math.round(r.left - sr.width + 4)}px`;
    if (sr.bottom > window.innerHeight - 6) sub.style.top = `${Math.round(window.innerHeight - sr.height - 6)}px`;
  };

  const closeAll = (): void => {
    document.querySelectorAll('.menu').forEach((m) => m.remove());
    submenus.length = 0;
  };

  const menu = build(items, 0);
  menu.style.left = `${x}px`;
  menu.style.top = `${y}px`;
  document.body.append(menu);
  const rect = menu.getBoundingClientRect();
  if (rect.right > window.innerWidth - 6) menu.style.left = `${x - rect.width}px`;
  if (rect.bottom > window.innerHeight - 6) menu.style.top = `${y - rect.height}px`;

  const off = (): void => {
    closeAll();
    document.removeEventListener('mousedown', onDoc, true);
    window.removeEventListener('blur', off);
  };
  const onDoc = (e: MouseEvent): void => {
    const t = e.target as Node;
    if (menu.contains(t)) return;
    if (submenus.some((m) => m.contains(t))) return;
    off();
  };
  window.setTimeout(() => {
    document.addEventListener('mousedown', onDoc, true);
    window.addEventListener('blur', off);
  }, 0);
}
