import { clear, h } from './dom';
import { openModal, toast } from './modal';
import { loadRules, resetRules, saveRules, type HlRule } from './hl-rules';
import { invalidateHighlight } from './highlight';

/** 输出高亮规则设置：开关、正则、颜色都可以改 */
export function openHighlightSettings(): void {
  let rules: HlRule[] = loadRules();
  const list = h('div', { class: 'hl-list' });

  const row = (r: HlRule): HTMLElement => {
    const chk = h('input', { type: 'checkbox', title: '启用' }) as HTMLInputElement;
    chk.checked = r.enabled;
    chk.addEventListener('change', () => {
      r.enabled = chk.checked;
    });

    const color = h('input', { type: 'color', class: 'hl-color', value: r.color }) as HTMLInputElement;
    color.addEventListener('input', () => {
      r.color = color.value;
    });
    const swatch = h('span', {
      class: 'hl-swatch',
      style: `background:${r.color}`,
      title: '点击修改颜色',
    });
    swatch.append(color);
    chk.addEventListener('change', () => swatch.classList.toggle('off', !chk.checked));

    const bold = h('input', { type: 'checkbox', title: '加粗' }) as HTMLInputElement;
    bold.checked = r.bold;
    bold.addEventListener('change', () => {
      r.bold = bold.checked;
    });

    const pat = h('input', { class: 'input hl-pattern', spellcheck: 'false' }) as HTMLInputElement;
    if (r.id === 'rainbow') {
      pat.value = '内置规则：按 ()[]{} 的嵌套层级自动着色';
      pat.disabled = true;
    } else {
      pat.value = r.pattern;
      pat.addEventListener('input', () => {
        r.pattern = pat.value;
        let ok = true;
        try {
          new RegExp(pat.value);
        } catch {
          ok = false;
        }
        pat.classList.toggle('bad', !ok);
      });
    }

    return h('div', { class: `hl-row${r.enabled ? '' : ' off'}` }, [
      h('div', { class: 'hl-top' }, [
        chk,
        swatch,
        h('span', { class: 'hl-name' }, r.name),
        h('div', { class: 'spacer' }),
        h('label', { class: 'hl-bold' }, [bold, h('span', null, '粗')]),
      ]),
      r.id === 'rainbow' ? null : pat,
    ]);
  };

  const paint = (): void => {
    clear(list);
    for (const r of rules) list.append(row(r));
  };

  const reset = h('button', {
    class: 'btn',
    onclick: () => {
      rules = resetRules();
      paint();
      toast('已恢复默认规则，记得点保存', 'info');
    },
  }, '恢复默认');

  const cancel = h('button', { class: 'btn', onclick: () => handle.close() }, '取消');

  const save = h('button', {
    class: 'btn primary',
    onclick: () => {
      saveRules(rules);
      invalidateHighlight();
      handle.close();
      toast('高亮规则已保存，新输出立即生效', 'info');
    },
  }, '保存并应用');

  const body = h('div', { class: 'hl-body' }, [
    h('div', { class: 'hl-hint' }, '正则按顺序匹配，越靠前优先级越高；只给命令没有自己上色的文本着色。'),
    list,
  ]);

  const handle = openModal({
    title: '输出高亮规则',
    body,
    footer: [reset, h('div', { class: 'spacer' }), cancel, save],
    width: 640,
    bodyClass: 'hl-modal-body',
  });

  paint();
}
