import RFB from '@novnc/novnc';

import { h } from './dom';

/**
 * 图形桌面视图：用内嵌的 noVNC 连到后端那条「SSH 隧道 + 本机回环 WebSocket」上。
 *
 * 用户侧不需要装任何 VNC 客户端——noVNC 是纯前端实现，已经打进 exe；
 * 远程那头的 VNC 服务由会话设置里指定的端口/启动命令负责。
 */

export interface DesktopOptions {
  id: string;
  /** 后端给的回环 ws 地址，带一次性令牌 */
  url: string;
  name: string;
  /** 隧道在远程那头连的地址（可能是某块网卡的 IP） */
  host: string;
  port: number;
  password: string;
  /** 用户在这里补填密码后，顺手存回会话 */
  onSavePassword?: (password: string) => void;
  /** 状态栏文字变化（分辨率、已连接等） */
  onStatus: (text: string) => void;
  /** 全屏/退出全屏 */
  onToggleFullscreen: () => void;
  /**
   * 画面还没出来连接就断了（远程服务自己退了）：交给外层自动修一次，用户不用点。
   * 返回 true 表示外层接下了，本视图就当已经交接、不再弹自己的错误提示。
   */
  onAutoRepair?: (reason: string) => void;
  /** 点「诊断并修复」：把失败原因交给外层，先关掉标签再弹诊断 */
  onReprepare?: (reason: string) => void;
  /** 点「断开」：交给外层关标签 */
  onClose: () => void;
}

type DeskState = 'connecting' | 'connected' | 'error' | 'closed' | 'needpass';

/**
 * 等待远程确认的时间。
 *
 * GNOME 自带的屏幕共享（gnome-remote-desktop）默认是 prompt 认证：连上去时会在**那台机器上**
 * 弹一个「Do you want to share your desktop?」，没人点就一直不发送画面。
 * 后端会在打开桌面时判断它是否处于「连上就崩」的状态，能修的直接修好，
 * 但仍可能碰上要人工确认的机器，所以时间要给够。
 */
const CONFIRM_HINT_MS = 6000;
const CONNECT_TIMEOUT_MS = 90000;

const ICON_MONITOR =
  '<svg viewBox="0 0 16 16" width="26" height="26" fill="none" stroke="currentColor" ' +
  'stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round">' +
  '<rect x="1.8" y="2.6" width="12.4" height="8.6" rx="1.2"/><path d="M5.6 13.4h4.8M8 11.2v2.2"/></svg>';

function errText(e: unknown): string {
  if (e instanceof Error) return e.message;
  return String(e || '未知原因');
}

export class DesktopView {
  readonly el: HTMLElement;

  private stage: HTMLElement;
  private hud: HTMLElement;
  private hudTitle: HTMLElement;
  private hudSub: HTMLElement;
  private hudBtn: HTMLButtonElement;
  private pwdWrap: HTMLElement;
  private pwdInput: HTMLInputElement;
  private bar: HTMLElement;
  private resEl: HTMLElement;
  private scaleBtn: HTMLButtonElement;

  private rfb: RFB | null = null;
  private state: DeskState = 'connecting';
  private scale = true;
  private disposed = false;
  private timer = 0;
  private hintTimer = 0;

  private password: string;
  /** 这一轮是否已经把密码送给服务端（送过还要就是密码不对） */
  private sentPassword = false;
  /** 密码框提交后是重连（认证失败）还是继续握手（服务端要密码） */
  private needReconnect = false;
  /** HUD 上的按钮是「重试」还是「重新打开桌面」 */
  private retryWithPrepare = false;
  /** 最近一次失败的原因，交给诊断弹窗做开头说明 */
  private lastFail = '';
  /** 这一轮是否真的收到过画面（收到过再断就是真断了，不该自动去修远程） */
  private everConnected = false;
  /** 本轮是否已经自动修过一次，避免失败时反复触发 */
  private autoRepairFired = false;

  constructor(private readonly opts: DesktopOptions) {
    this.password = opts.password || '';

    this.stage = h('div', { class: 'desk-stage' });
    this.hudTitle = h('div', { class: 'desk-hud-title' }, '正在连接图形桌面');
    this.hudSub = h('div', { class: 'desk-hud-sub' }, this.targetText());
    this.pwdInput = h('input', {
      class: 'input desk-pwd-input',
      type: 'password',
      placeholder: 'VNC 密码',
      onkeydown: (e: Event) => {
        if ((e as KeyboardEvent).key === 'Enter') this.submitPassword();
      },
    }) as HTMLInputElement;
    this.pwdWrap = h('div', { class: 'desk-pwd hidden' }, [this.pwdInput]);
    this.hudBtn = h('button', {
      class: 'btn primary desk-hud-btn',
      onclick: () => this.onHudAction(),
    }, '重试') as HTMLButtonElement;
    this.hud = h('div', { class: 'desk-hud' }, [
      h('div', { class: 'desk-hud-icon', html: ICON_MONITOR }),
      this.hudTitle,
      this.hudSub,
      this.pwdWrap,
      this.hudBtn,
    ]);

    this.resEl = h('span', { class: 'desk-res' }, '');
    this.scaleBtn = h('button', {
      class: 'desk-btn',
      title: '按窗口大小缩放画面',
      onclick: () => this.setScale(!this.scale),
    }, '适应窗口') as HTMLButtonElement;
    this.bar = h('div', { class: 'desk-bar' }, [
      this.resEl,
      this.scaleBtn,
      h('button', {
        class: 'desk-btn',
        title: '往远程发 Ctrl+Alt+Del（锁屏/任务管理器）',
        onclick: () => this.rfb?.sendCtrlAltDel(),
      }, 'Ctrl+Alt+Del'),
      h('button', {
        class: 'desk-btn',
        title: '全屏显示（F11 也可）',
        onclick: () => this.opts.onToggleFullscreen(),
      }, '全屏'),
      h('button', { class: 'desk-btn', title: '重新连接', onclick: () => this.reconnect() }, '重连'),
      h('button', {
        class: 'desk-btn danger',
        title: '断开这个桌面',
        onclick: () => this.opts.onClose(),
      }, '断开'),
    ]);

    this.el = h('div', { class: 'term-pane desk-pane' }, [this.stage, this.hud, this.bar]);
    this.setState('connecting');
    this.connect();
  }

  private targetText(): string {
    return `${this.opts.host || '127.0.0.1'}:${this.opts.port}（SSH 隧道）`;
  }

  /* ---------------- 连接 ---------------- */

  private connect(): void {
    this.sentPassword = false;
    this.needReconnect = false;
    this.retryWithPrepare = false;
    this.everConnected = false;
    this.setState('connecting');
    const credentials = this.password ? { password: this.password } : {};
    try {
      this.rfb = new RFB(this.stage, this.opts.url, { credentials, shared: true });
    } catch (e) {
      this.fail(`无法初始化 VNC 客户端：${errText(e)}`);
      return;
    }
    const rfb = this.rfb;
    rfb.scaleViewport = this.scale;
    rfb.clipViewport = false;
    rfb.dragViewport = !this.scale;
    rfb.focusOnClick = true;
    rfb.background = '#000';
    rfb.qualityLevel = 6;
    rfb.compressionLevel = 3;

    rfb.addEventListener('connect', () => {
      if (this.disposed) return;
      this.clearTimer();
      this.everConnected = true;
      this.setState('connected');
      this.updateRes();
      this.opts.onStatus(`桌面 · ${this.opts.name} · ${rfb.width}×${rfb.height}`);
    });

    rfb.addEventListener('desktopname', () => {
      if (this.state === 'connected') {
        this.opts.onStatus(`桌面 · ${this.opts.name} · ${rfb.width}×${rfb.height}`);
      }
    });

    rfb.addEventListener('clipboard', (e: Event) => {
      const text = (e as Event & { detail?: { text?: string } }).detail?.text ?? '';
      if (text) void navigator.clipboard.writeText(text).catch(() => undefined);
    });

    // 服务端要密码：没填就当场问，填过还问说明不对
    rfb.addEventListener('credentialsrequired', () => {
      if (this.disposed) return;
      if (this.password && !this.sentPassword) {
        this.sentPassword = true;
        // 服务端在等回应，直接补发，不必重连
        rfb.sendCredentials({ password: this.password });
        return;
      }
      this.askPassword(
        this.sentPassword ? '密码不正确，重新输入一次' : '这台机器的 VNC 开了密码，填一下就能进',
        false,
      );
    });

    rfb.addEventListener('securityfailure', (e: Event) => {
      if (this.disposed) return;
      const reason = (e as Event & { detail?: { reason?: string } }).detail?.reason;
      this.askPassword(
        reason ? `认证没通过：${reason}` : 'VNC 密码不对，重新输入一次',
        true,
      );
    });

    rfb.addEventListener('disconnect', (e: Event) => {
      if (this.disposed) return;
      // 已经在等密码时，断开是认证失败的正常结果，别再盖一层「连接中断」
      if (this.state === 'error' || this.state === 'needpass') return;
      const d = (e as Event & { detail?: { clean?: boolean; reason?: string } }).detail;
      const reason = (d?.reason || '').trim();
      const msg = reason
        ? `连接断开了：${reason}`
        : d?.clean
          ? '桌面已断开'
          : '和远程桌面的连接中断了（远程 VNC 服务退出）';

      // 一帧画面都没见到就被掐断：几乎都是远程那个服务自己退了（GNOME 自带共享
      // 会在开始抓屏时崩溃）。这种重连一百次也一样，直接交给外层自动修一次，
      // 用户不用点任何按钮。
      if (!this.everConnected && !this.autoRepairFired && this.opts.onAutoRepair) {
        this.autoRepairFired = true;
        this.clearTimer();
        this.setState('connecting');
        this.hudSub.textContent = '远程的桌面服务刚连上就退出了，正在自动诊断并修复…';
        this.hudSub.classList.add('waiting');
        this.opts.onAutoRepair(msg);
        return;
      }

      this.fail(msg, true);
    });

    this.startTimers();
  }

  private startTimers(): void {
    this.clearTimer();
    // 6 秒还没画面：多半是远程在等人点确认，先把话说清楚，别让人以为卡死了
    this.hintTimer = window.setTimeout(() => {
      if (this.state !== 'connecting') return;
      this.hudSub.textContent =
        '如果那台机器弹出了「Do you want to share your desktop?」，请在那边的屏幕上点 Accept —— 点完画面马上出来';
      this.hudSub.classList.add('waiting');
    }, CONFIRM_HINT_MS);

    this.timer = window.setTimeout(() => {
      if (this.state === 'connecting') {
        this.fail(
          `${CONNECT_TIMEOUT_MS / 1000} 秒内没有收到画面。\n` +
            '两种常见原因：① 那台机器弹了「是否共享桌面」，没人点 Accept；' +
            '② VNC 服务一抓屏就退出了（GNOME 自带共享在部分机器上会这样，本端只能看到连接被关掉）。\n' +
            '点下面的「诊断并修复」，我去远程查清楚，必要时换一种不依赖它的抓屏方式。',
          true,
        );
      }
    }, CONNECT_TIMEOUT_MS);
  }

  private updateRes(): void {
    if (!this.rfb) return;
    this.resEl.textContent = `${this.rfb.width}×${this.rfb.height}`;
  }

  reconnect(): void {
    this.teardown();
    this.connect();
  }

  private teardown(): void {
    this.clearTimer();
    if (this.rfb) {
      // noVNC 里 disconnected 是永久状态，再 disconnect 一次只会刷一条
      // "Tried changing state of a disconnected RFB object" 的错误日志
      const rfb = this.rfb as unknown as { _rfbConnectionState?: string; disconnect: () => void };
      if (rfb._rfbConnectionState !== 'disconnected') {
        try {
          rfb.disconnect();
        } catch {
          /* ignore */
        }
      }
      this.rfb = null;
    }
    this.stage.replaceChildren();
  }

  private clearTimer(): void {
    if (this.timer) {
      window.clearTimeout(this.timer);
      this.timer = 0;
    }
    if (this.hintTimer) {
      window.clearTimeout(this.hintTimer);
      this.hintTimer = 0;
    }
  }

  /* ---------------- 状态 ---------------- */

  private setState(s: DeskState): void {
    this.state = s;
    this.hud.classList.toggle('hidden', s === 'connected');
    this.el.dataset.state = s;
    if (s === 'connecting') {
      this.hudTitle.textContent = '正在连接图形桌面';
      this.hudSub.textContent = this.targetText();
      this.hudSub.classList.remove('waiting');
      this.hudBtn.textContent = '取消';
      this.hudBtn.classList.remove('hidden');
      this.hud.classList.remove('error');
      this.pwdWrap.classList.add('hidden');
      this.opts.onStatus(`正在打开 ${this.opts.name} 的图形桌面…`);
    }
    if (s === 'needpass') {
      this.hud.classList.remove('error');
      this.hudBtn.textContent = '连接';
      this.hudBtn.classList.remove('hidden');
      this.pwdWrap.classList.remove('hidden');
      this.opts.onStatus('桌面需要 VNC 密码');
    }
  }

  private askPassword(message: string, needReconnect: boolean): void {
    this.clearTimer();
    if (this.disposed) return;
    this.setState('needpass');
    this.needReconnect = needReconnect;
    this.hudTitle.textContent = '需要 VNC 密码';
    this.hudSub.textContent = message;
    this.hudSub.classList.remove('waiting');
    this.pwdInput.value = '';
    window.setTimeout(() => this.pwdInput.focus(), 30);
  }

  private onHudAction(): void {
    if (this.state === 'needpass') {
      this.submitPassword();
      return;
    }
    if (this.state === 'error') {
      // 卡在「等确认」上的，重连一百次也没用——得让后端去改远程的认证方式
      if (this.retryWithPrepare && this.opts.onReprepare) {
        this.retryWithPrepare = false;
        this.opts.onReprepare(this.lastFail);
        return;
      }
      this.reconnect();
      return;
    }
    this.opts.onClose();
  }

  private submitPassword(): void {
    const pw = this.pwdInput.value;
    if (!pw) {
      this.hudSub.textContent = '先填一下密码——就是远程「屏幕共享」里设的那个';
      return;
    }
    this.password = pw;
    this.opts.onSavePassword?.(pw);
    this.pwdWrap.classList.add('hidden');
    if (this.needReconnect || !this.rfb) {
      this.reconnect();
      return;
    }
    this.sentPassword = true;
    this.setState('connecting');
    this.hudSub.textContent = '正在验证密码…';
    this.rfb.sendCredentials({ password: pw });
    this.startTimers();
  }

  private fail(message: string, allowReprepare = false): void {
    this.clearTimer();
    if (this.disposed) return;
    this.state = 'error';
    this.lastFail = message;
    this.hud.classList.remove('hidden');
    this.hud.classList.add('error');
    this.hudTitle.textContent = '桌面没有连上';
    this.hudSub.textContent = message;
    this.hudSub.classList.remove('waiting');
    this.pwdWrap.classList.add('hidden');
    this.retryWithPrepare = allowReprepare && !!this.opts.onReprepare;
    this.hudBtn.textContent = this.retryWithPrepare ? '诊断并修复' : '重试';
    this.hudBtn.classList.remove('hidden');
    this.el.dataset.state = 'error';
    this.opts.onStatus(`桌面未连接 · ${message}`);
  }

  setScale(on: boolean): void {
    this.scale = on;
    this.scaleBtn.classList.toggle('on', on);
    this.scaleBtn.textContent = on ? '适应窗口' : '原始大小';
    if (this.rfb) {
      this.rfb.scaleViewport = on;
      this.rfb.dragViewport = !on;
    }
  }

  /** 窗口尺寸变了，noVNC 自己会重新缩放，这里只是让它立刻重算一次 */
  refit(): void {
    if (!this.rfb) return;
    this.rfb.scaleViewport = this.scale;
  }

  focus(): void {
    if (this.state === 'needpass') {
      this.pwdInput.focus();
      return;
    }
    this.rfb?.focus();
  }

  statusText(): string {
    if (this.state === 'connected' && this.rfb) return `${this.rfb.width}×${this.rfb.height}`;
    if (this.state === 'connecting') return '连接中…';
    if (this.state === 'needpass') return '等密码';
    return '未连接';
  }

  dispose(): void {
    this.disposed = true;
    this.teardown();
    this.el.remove();
  }
}
