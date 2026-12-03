import type { ForwardRule, SessionView } from './api';
import { api } from './api';
import { clear, h } from './dom';
import { openModal, toast } from './modal';

export function ruleKey(r: ForwardRule): string {
  return `${r.type}:${r.listenHost}:${r.listenPort}`;
}

export function forwardLabel(r: ForwardRule): string {
  const listen = `${r.listenHost || '127.0.0.1'}:${r.listenPort}`;
  if (r.type === 'socks') return `SOCKS5  ${listen}`;
  const dest = `${r.destHost}:${r.destPort}`;
  return r.type === 'local' ? `本地  ${listen} → ${dest}` : `远程  ${listen} → ${dest}`;
}

export function forwardsDialog(termId: string, session: SessionView): void {
  const rules = session.forwards ?? [];
  const listEl = h('div', { class: 'fwd-list' });
  const hint = h('div', { class: 'hint' }, '规则在编辑会话里维护；这里控制当前连接的启停。');

  const body = h('div', {}, [listEl, hint]);

  const render = async (): Promise<void> => {
    clear(listEl);
    if (rules.length === 0) {
      listEl.append(h('div', { class: 'hint' }, '该会话没有配置端口转发。编辑会话可添加。'));
      return;
    }
    let running: Set<string>;
    try {
      running = new Set((await api.runningForwards(termId)).map((f) => f.key));
    } catch (e) {
      toast(String(e), 'error');
      return;
    }
    for (const r of rules) {
      const key = ruleKey(r);
      const isUp = running.has(key);
      const btn = h('button', {
        class: `btn ${isUp ? '' : 'primary'}`,
        onclick: async () => {
          btn.disabled = true;
          try {
            if (isUp) await api.stopForward(termId, key);
            else await api.startForward(termId, r);
            await render();
          } catch (e) {
            toast(String(e), 'error');
          } finally {
            btn.disabled = false;
          }
        },
      }, isUp ? '停止' : '启动');

      listEl.append(
        h('div', { class: 'fwd-row' }, [
          h('span', { class: `badge ${isUp ? 'on' : 'off'}` }, isUp ? '运行中' : '未运行'),
          h('span', { class: 'fwd-label' }, forwardLabel(r)),
          h('div', { class: 'spacer' }),
          btn,
        ]),
      );
    }
  };

  const close = h('button', { class: 'btn', onclick: () => handle.close() }, '关闭');
  const handle = openModal({
    title: `端口转发 · ${session.name}`,
    body,
    footer: [close],
    width: 560,
  });
  void render();
}
