import { h } from './dom';
import { openModal } from './modal';
import type { TermView } from './terminal';

/**
 * AI 给出的命令在真正执行前先过一道「权限授权」：
 * 弹窗里写清这次要做的事、要跑哪些命令、每条可能影响什么、卡住会怎样，
 * 用户点「允许运行」才逐条写进终端执行。批量安装不再需要一行行点。
 */

export interface RunRequest {
  /** 要执行的命令，按顺序 */
  commands: string[];
  /** 本次事项（AI 会话标题 / 用户问题） */
  title?: string;
  /** AI 给出的说明文字，用来回答「解决什么问题」 */
  summary?: string;
  /** 当前会话：备注 + 地址 */
  host?: string;
}

interface Risk {
  level: 'high' | 'warn' | 'info';
  text: string;
}

/** 按命令逐条判断影响，只挑最关键的几条给用户看。 */
export function analyzeRisks(cmds: string[]): Risk[] {
  const items: { risk: Risk; first: number }[] = [];
  const at = (idx: number[]): string => {
    const list = idx.map((i) => String(i + 1));
    const shown = list.length > 4 ? `${list.slice(0, 4).join('、')} 等 ${list.length}` : list.join('、');
    return `第 ${shown} 条`;
  };
  const add = (level: Risk['level'], re: RegExp, text: string): void => {
    const idx: number[] = [];
    cmds.forEach((c, i) => {
      if (re.test(c.replace(/\s+/g, ' '))) idx.push(i);
    });
    if (idx.length) items.push({ risk: { level, text: `${at(idx)}：${text}` }, first: idx[0] ?? 0 });
  };

  add('high', /(^|\s)(mkfs|fdisk|parted|wipefs)(\s|$)|dd\s+if=|dd\s+of=\/dev\//, '磁盘/分区操作，写错会丢数据');
  add('high', /(^|\s)(reboot|shutdown|poweroff|init\s+[06])(\s|$)/, '重启或关机，当前 SSH 会话会断开');
  add('high', /\brm\s+(-[a-zA-Z]*[rf][a-zA-Z]*\s+)+(?!\/dev\/null)/, '删除文件/目录，删除后无法恢复');
  add('high', /(iptables|firewall-cmd|ufw)\s/, '改防火墙规则，可能把自己连接挡在外面');
  add('high', /(curl|wget)[^|]*\|\s*(sudo\s+)?(sh|bash|zsh)\b/, '下载并直接执行远程脚本，内容无法预先审查');
  add('warn', /\bsudo\b/, '以 root 权限执行，影响范围是整台机器');
  add('warn', /\b(systemctl|service)\s+(restart|stop|reload|disable|enable|start)/, '启停或重载服务，依赖它的业务会短暂中断');
  add('warn', /\b(apt-get|apt|yum|dnf|apk|zypper|pacman)\s+[^|;]*(install|remove|purge|upgrade|dist-upgrade|-S\b)/, '安装/卸载软件包，会改动系统依赖');
  add('warn', /\b(docker|podman)\s+(rm|rmi|stop|kill|prune|system prune)/, '删除或停止容器/镜像，服务可能中断');
  add('warn', /\b(kill|pkill|killall)\s/, '终止进程，可能中断业务或连接');
  add('warn', /\b(chmod|chown|chgrp)\s/, '修改权限或属主，配置可能因此失效');
  add('warn', /(>>?\s*(?!&[0-9-]|\/?dev\/(?:null|stdout|stderr|tty)\b)(?=[^\s>])\S|(^|\s)tee\s)/, '写入或覆盖文件，原内容可能被替换');
  add('warn', /\b(useradd|userdel|usermod|passwd|chpasswd)\b/, '变更系统账号或密码');
  add('info', /\b(mv|cp)\s/, '复制或移动文件，目标已存在会被覆盖');

  if (!items.length) {
    items.push({ risk: { level: 'info', text: '都是常规查看/安装类操作，但仍会直接改动远端系统' }, first: 0 });
  }
  const rank = { high: 0, warn: 1, info: 2 };
  items.sort((a, b) => rank[a.risk.level] - rank[b.risk.level] || a.first - b.first);
  return items.slice(0, 8).map((x) => x.risk);
}

/** 从 AI 回复里抽出说明文字：去掉代码块和标记，压成一段。 */
function summaryText(raw?: string): string {
  if (!raw) return '';
  const flat = raw
    .replace(/```[\s\S]*?```/g, ' ')
    .replace(/\[\[exec:[^\]]*\]\]/g, ' ')
    .replace(/[#>*`]/g, ' ')
    .replace(/\s+/g, ' ')
    .trim();
  // 代码块前那句「下面这样配置：」剥掉，读起来更像一句人话
  let out = flat;
  for (let i = 0; i < 3 && /：\s*$/.test(out); i++) {
    const next = out.replace(/[^。！？!?]*：\s*$/, '').trim();
    if (!next) break;
    out = next;
  }
  return out.length > 360 ? `${out.slice(0, 360)}…` : out;
}

/** 权限授权弹窗；返回用户是否同意运行。 */
export function askRunPermission(req: RunRequest & { commands: string[] }): Promise<boolean> {
  const cmds = req.commands;
  const risks = analyzeRisks(cmds);
  const danger = risks.some((r) => r.level === 'high');

  const goal = (req.title || '').trim() || '未命名事项';
  const desc = summaryText(req.summary);

  const body = h('div', { class: 'cmd-perm' }, [
    h('div', { class: 'cmd-perm-head' }, [
      h('div', { class: 'cmd-perm-goal' }, [
        h('span', { class: 'cmd-perm-label' }, '本次事项'),
        h('div', { class: 'cmd-perm-goal-text' }, goal),
      ]),
      req.host
        ? h('div', { class: 'cmd-perm-host', title: '命令会在这个会话里执行' }, req.host)
        : null,
    ]),
    desc
      ? h('div', { class: 'cmd-perm-sec' }, [
          h('div', { class: 'cmd-perm-label' }, '解决什么问题'),
          h('div', { class: 'cmd-perm-desc' }, desc),
        ])
      : null,
    h('div', { class: 'cmd-perm-sec' }, [
      h('div', { class: 'cmd-perm-label' }, `要执行 ${cmds.length} 条命令`),
      h('ol', { class: 'cmd-perm-cmds' }, cmds.map((c) =>
        h('li', { class: 'cmd-perm-cmd' }, [h('code', null, c)]),
      )),
    ]),
    h('div', { class: 'cmd-perm-sec' }, [
      h('div', { class: 'cmd-perm-label' }, '会导致什么'),
      h('ul', { class: 'cmd-perm-risks' }, risks.map((r) =>
        h('li', { class: `cmd-perm-risk ${r.level}` }, r.text),
      )),
    ]),
    h('div', { class: 'cmd-perm-note' },
      '同意后命令会逐条写进当前终端并回车执行，输出照常显示在终端里；'
      + '运行中可以点终端右下角的「停止」中断后续命令。'
      + '超过 30 秒没有选择会自动拒绝，不会执行任何命令。'),
  ]);

  return new Promise((resolve) => {
    let done = false;
    let timer = 0;
    const finish = (v: boolean): void => {
      if (done) return;
      done = true;
      if (timer) window.clearInterval(timer);
      handle.close();
      resolve(v);
    };
    let left = 30;
    const cancel = h('button', { class: 'btn', onclick: () => finish(false) }, '取消（30s）');
    const tick = (): void => {
      cancel.textContent = `取消（${left}s）`;
    };
    timer = window.setInterval(() => {
      left -= 1;
      if (left <= 0) {
        finish(false);
        return;
      }
      tick();
    }, 1000);
    const ok = h('button', {
      class: `btn ${danger ? 'danger' : 'primary'}`,
      onclick: () => finish(true),
    }, `允许运行（${cmds.length} 条）`);
    const handle = openModal({
      title: danger ? '⚠ 运行命令确认（含高风险操作）' : '运行命令确认',
      body,
      footer: [cancel, ok],
      width: 560,
      onClose: () => finish(false),
    });
    // Ctrl+Space 面板的遮罩是 z-index 420，权限框必须压在它上面才看得见
    const overlay = handle.el.parentElement;
    if (overlay) overlay.style.zIndex = '460';
  });
}

/* ---------------- 批量逐条运行 ---------------- */

function runBar(view: TermView, total: number): {
  el: HTMLElement;
  set: (text: string, kind?: 'run' | 'stuck' | 'done') => void;
  stop: (fn: () => void) => void;
  remove: (delay: number) => void;
} {
  const dot = h('span', { class: 'run-bar-dot' });
  const text = h('span', { class: 'run-bar-text' }, `准备运行 ${total} 条命令…`);
  const stopBtn = h('button', { class: 'btn icon run-bar-stop', title: '停止运行后续命令' }, '■');
  const el = h('div', { class: 'run-bar' }, [dot, text, stopBtn]);
  view.el.append(el);
  return {
    el,
    set: (t, kind = 'run') => {
      text.textContent = t;
      el.className = `run-bar ${kind}`;
    },
    stop: (fn) => stopBtn.addEventListener('click', fn, { once: true }),
    remove: (delay) => {
      window.setTimeout(() => {
        el.classList.add('leaving');
        window.setTimeout(() => el.remove(), 220);
      }, delay);
    },
  };
}

/** 弹权限框 → 同意后逐条运行。返回是否真的开始运行。 */
export async function confirmAndRun(view: TermView, req: RunRequest): Promise<boolean> {
  const commands = req.commands.map((c) => c.replace(/\s+$/, '')).filter((c) => c.trim());
  if (!commands.length || view.disposedNow()) return false;

  const allowed = await askRunPermission({ ...req, commands });
  if (!allowed) return false;

  const bar = runBar(view, commands.length);
  const cancel = view.runScript(commands, {
    onProgress: (i, total, cmd) => {
      bar.set(`运行中 ${i + 1}/${total} · ${cmd}`);
    },
    onStuck: (i, total, cmd, why) => {
      bar.set(`第 ${i + 1}/${total} 条停住了：${cmd}（${why}）`, 'stuck');
      bar.remove(9000);
    },
    onDone: (ran, stuck) => {
      if (!stuck) {
        bar.set(`已完成 ${ran}/${commands.length} 条命令`, 'done');
        bar.remove(4000);
      }
    },
  });
  bar.stop(() => {
    cancel();
    bar.set('已停止，剩下的命令没有执行', 'stuck');
    bar.remove(4000);
  });
  return true;
}
