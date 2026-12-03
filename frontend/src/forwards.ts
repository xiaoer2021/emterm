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

/** 常用服务预设：点一下就填好本机端口和目标端口 */
export const FORWARD_PRESETS: Array<{ name: string; port: number }> = [
  { name: 'MySQL', port: 3306 },
  { name: 'Redis', port: 6379 },
  { name: 'PostgreSQL', port: 5432 },
  { name: '内网 Web', port: 80 },
  { name: 'MongoDB', port: 27017 },
];

export function forwardsDialog(termId: string, sessionIn: SessionView): void {
  const session = sessionIn;
  const rules = session.forwards ?? [];
  const listEl = h('div', { class: 'fwd-list' });

  /* ---------- 新建规则 ---------- */
  const typeSel = h('select', { class: 'input' }) as HTMLSelectElement;
  typeSel.append(
    h('option', { value: 'local' }, '本地转发（服务器端口 → 本机）'),
    h('option', { value: 'remote' }, '远程转发（本机端口 → 服务器那侧）'),
    h('option', { value: 'socks' }, 'SOCKS5 代理'),
  );

  const listenPort = h('input', { class: 'input', type: 'number', min: '1', max: '65535' }) as HTMLInputElement;
  listenPort.value = '13306';
  const destHost = h('input', {
    class: 'input',
    placeholder: '127.0.0.1 = 服务器自己',
  }) as HTMLInputElement;
  const destPort = h('input', { class: 'input', type: 'number', min: '1', max: '65535' }) as HTMLInputElement;
  destPort.value = '3306';

  const destBox = h('div', { class: 'fwd-fields' }, [
    h('label', { class: 'fwd-field' }, [h('span', null, '目标地址（服务器侧解析）'), destHost]),
    h('label', { class: 'fwd-field narrow' }, [h('span', null, '目标端口'), destPort]),
  ]);

  const presetBar = h('div', { class: 'fwd-presets' });
  for (const p of FORWARD_PRESETS) {
    presetBar.append(
      h('button', {
        class: 'chip',
        title: `本机 ${p.port + 10000} → 服务器 127.0.0.1:${p.port}`,
        onclick: () => {
          typeSel.value = 'local';
          listenPort.value = String(p.port + 10000);
          destHost.value = '127.0.0.1';
          destPort.value = String(p.port);
          syncType();
        },
      }, p.name),
    );
  }

  const syncType = (): void => {
    destBox.classList.toggle('hidden', typeSel.value === 'socks');
    listenPort.placeholder = typeSel.value === 'socks' ? '本机 SOCKS 端口，如 1080' : '本机端口';
  };
  typeSel.addEventListener('change', syncType);

  const addBtn = h('button', { class: 'btn primary', onclick: () => void addRule() }, '添加并启动');

  const addRule = async (): Promise<void> => {
    const rule: ForwardRule = {
      type: typeSel.value as ForwardRule['type'],
      listenHost: '127.0.0.1',
      listenPort: Number(listenPort.value) || 0,
      destHost: destHost.value.trim() || '127.0.0.1',
      destPort: Number(destPort.value) || 0,
      enabled: true,
    };
    if (!rule.listenPort) {
      toast('请填写本机端口', 'error');
      return;
    }
    addBtn.disabled = true;
    try {
      const updated = await api.addForward(session.id, rule);
      session.forwards = updated.forwards ?? [];
      rules.splice(0, rules.length, ...(updated.forwards ?? []));
      await render();
      try {
        await api.startForward(termId, rule);
        await render();
        toast(`已启动：${forwardLabel(rule)}`, 'ok');
      } catch (e) {
        toast(`规则已保存，但启动失败：${String(e)}`, 'error', 7000);
      }
    } catch (e) {
      toast(String(e), 'error');
    } finally {
      addBtn.disabled = false;
    }
  };

  const form = h('div', { class: 'fwd-form' }, [
    h('div', { class: 'fwd-form-row' }, [
      h('label', { class: 'fwd-field' }, [h('span', null, '类型'), typeSel]),
      h('label', { class: 'fwd-field narrow' }, [h('span', null, '本机端口（你电脑）'), listenPort]),
    ]),
    destBox,
    presetBar,
    h('div', { class: 'fwd-form-actions' }, [addBtn]),
  ]);

  const help = h('div', { class: 'fwd-help' }, [
    h('div', { class: 'fwd-help-title' }, '怎么填'),
    h('div', { class: 'fwd-help-line' }, '· 本机端口：在你自己的电脑上开的端口，比如 13306。'),
    h('div', { class: 'fwd-help-line' }, '· 目标地址：由这台服务器去连的地址，不是你的电脑。填 127.0.0.1 就是服务器自己；填 192.168.1.5 就是服务器所在内网的某台机器。'),
    h('div', { class: 'fwd-help-line strong' }, '例子：服务器上的 MySQL 只监听 127.0.0.1:3306（只有服务器本机能连），就填 本机 13306 → 127.0.0.1:3306，然后本机用 Navicat 连 127.0.0.1:13306。'),
    h('div', { class: 'fwd-help-line dim' }, '流量走当前这条 SSH 连接，服务器防火墙不用改；远程转发方向相反，SOCKS5 是本机开一个代理端口。'),
  ]);

  const body = h('div', {}, [help, h('div', { class: 'fwd-sep' }), listEl, form]);

  const render = async (): Promise<void> => {
    clear(listEl);
    if (rules.length === 0) {
      listEl.append(h('div', { class: 'hint' }, '还没有转发规则，用下面的表单加一条试试。'));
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
    width: 580,
  });
  syncType();
  void render();
}
