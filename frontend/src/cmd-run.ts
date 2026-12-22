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

interface ShellSeg {
  words: string[];
  /** 这一段里有没有把输出重定向到真正的文件（>/dev/null、2>&1 不算） */
  redirToFile: boolean;
}

/**
 * 按 shell 习惯把命令拆成若干段：引号里的 > ; | 都只是普通字符，
 * 真正的重定向单独识别并排除目标文件名，避免把 awk 'NR>1' 这类写法误判成写文件。
 */
function splitShellSegments(cmd: string): ShellSeg[] {
  const segs: ShellSeg[] = [];
  let cur: ShellSeg = { words: [], redirToFile: false };
  let word = '';
  let wordStarted = false;
  let quote = '';
  let i = 0;

  const pushWord = (): void => {
    if (!wordStarted) return;
    cur.words.push(word);
    word = '';
    wordStarted = false;
  };
  const endSeg = (): void => {
    pushWord();
    if (cur.words.length || cur.redirToFile) segs.push(cur);
    cur = { words: [], redirToFile: false };
  };
  const skipSpaces = (): void => {
    while (i < cmd.length && (cmd[i] === ' ' || cmd[i] === '\t' || cmd[i] === '\r')) i++;
  };
  const readTarget = (): string => {
    skipSpaces();
    let target = '';
    let q = '';
    while (i < cmd.length) {
      const c = cmd[i];
      if (q) {
        if (c === q) { q = ''; i++; continue; }
        if (c === '\\' && q === '"' && i + 1 < cmd.length) { target += cmd[i + 1]; i += 2; continue; }
        target += c; i++; continue;
      }
      if (c === "'" || c === '"') { q = c; i++; continue; }
      if (c === '\\' && i + 1 < cmd.length) { target += cmd[i + 1]; i += 2; continue; }
      if (/[\s;|&]/.test(c)) break;
      target += c; i++;
    }
    return target;
  };
  const redirect = (): void => {
    // 紧跟重定向的数字是文件描述符（2>/dev/null），不是命令参数
    if (wordStarted && /^\d+$/.test(word)) {
      word = '';
      wordStarted = false;
    }
    pushWord();
    i++;
    if (cmd[i] === '>') i++;
    skipSpaces();
    if (cmd[i] === '&') {
      i++;
      while (i < cmd.length && /[0-9-]/.test(cmd[i])) i++;
      return;
    }
    const target = readTarget();
    if (!/^\/?dev\/(null|stdout|stderr|tty)$/i.test(target)) cur.redirToFile = true;
  };

  while (i < cmd.length) {
    const c = cmd[i];
    if (quote) {
      if (c === '\\' && quote === '"' && i + 1 < cmd.length) {
        word += cmd[i + 1]; wordStarted = true; i += 2; continue;
      }
      if (c === quote) { quote = ''; i++; continue; }
      word += c; wordStarted = true; i++; continue;
    }
    if (c === "'" || c === '"') { quote = c; wordStarted = true; i++; continue; }
    if (c === '\\' && i + 1 < cmd.length) { word += cmd[i + 1]; wordStarted = true; i += 2; continue; }
    if (c === ' ' || c === '\t' || c === '\r') { pushWord(); i++; continue; }
    if (c === '\n' || c === ';') { endSeg(); i++; continue; }
    if (c === '|') { endSeg(); i += cmd[i + 1] === '|' ? 2 : 1; continue; }
    if (c === '&') {
      if (cmd[i + 1] === '>') { i++; redirect(); continue; }
      endSeg();
      i += cmd[i + 1] === '&' ? 2 : 1;
      continue;
    }
    if (c === '>') { redirect(); continue; }
    word += c;
    wordStarted = true;
    i++;
  }
  endSeg();
  return segs;
}

const SUDO_ARG_OPTS = new Set(['-u', '-g', '-C', '-p', '-h', '-r', '-t', '-U']);

/** 取这一段的真实命令名（跳过 sudo、环境变量赋值和脚本路径）。 */
function parseHead(words: string[]): { head: string; args: string[]; sudo: boolean } {
  let i = 0;
  let sudo = false;
  while (i < words.length) {
    const w = words[i];
    if (/^[A-Za-z_][A-Za-z0-9_]*=/.test(w)) { i++; continue; }
    if (w === 'sudo') {
      sudo = true;
      i++;
      while (i < words.length && words[i].startsWith('-')) {
        const opt = words[i];
        i++;
        if (SUDO_ARG_OPTS.has(opt)) i++;
      }
      continue;
    }
    break;
  }
  const raw = words[i] || '';
  return { head: raw.slice(raw.lastIndexOf('/') + 1), args: words.slice(i + 1), sudo };
}

const READ_ONLY_HEADS = new Set([
  'cat', 'head', 'tail', 'less', 'more', 'ls', 'stat', 'du', 'df', 'free', 'uptime',
  'uname', 'id', 'whoami', 'who', 'w', 'last', 'lastb', 'cal', 'ps', 'ss', 'netstat',
  'nproc', 'lscpu', 'lspci', 'lsusb', 'lsblk', 'blkid', 'lsmod', 'dmesg',
  'grep', 'egrep', 'fgrep', 'wc', 'cut', 'paste', 'column', 'rev', 'tr',
  'basename', 'dirname', 'realpath', 'readlink',
  'md5sum', 'sha1sum', 'sha256sum', 'sha512sum', 'cksum', 'base64',
  'getent', 'dig', 'nslookup', 'ping', 'traceroute', 'systemd-analyze', 'lsattr',
  'cd', 'pwd', 'echo', 'printf', 'true', 'false', 'test', '[', 'sleep',
  'which', 'type', 'whereis', 'jq', 'diff', 'cmp', 'comm', 'strings', 'od', 'hexdump',
  'nl', 'fold', 'fmt', 'expand', 'unexpand', 'seq', 'lsb_release', 'arch',
  'pidof', 'pgrep', 'pstree', 'vmstat', 'iostat', 'mpstat', 'lsns',
  'findmnt', 'lslocks', 'getenforce', 'sestatus', 'groups', 'users', 'logname', 'tty',
]);

const INTERPRETERS = new Set([
  'sh', 'bash', 'zsh', 'dash', 'ksh', 'fish', 'csh', 'tcsh',
  'python', 'python2', 'python3', 'perl', 'ruby', 'node', 'nodejs', 'php', 'lua',
]);

const CURL_WRITE_FLAGS = new Set([
  '-X', '--request', '-d', '--data', '--data-raw', '--data-binary', '--data-urlencode',
  '--json', '-o', '--output', '-O', '--remote-name', '--remote-name-all',
  '-J', '--remote-header-name', '-T', '--upload-file', '-F', '--form',
  '-c', '--cookie-jar', '-K', '--config',
]);

function inList(v: string, list: string[]): boolean {
  return list.includes(v);
}

function isVersionOnlyArgs(head: string, args: string[]): boolean {
  if (!args.length) return false;
  return args.every((a) => {
    if (a === '-v' && (head === 'node' || head === 'nodejs')) return true;
    return inList(a, ['-version', '--version', '-V', 'version', '--help', '-help', 'help']);
  });
}

function firewallCmdReadOnly(args: string[]): boolean {
  if (!args.length) return false;
  return args.every((a) =>
    a === '--state' || a === '--permanent'
    || /^--(zone=|list-|get-|query-|info-)/.test(a));
}

function iptablesReadOnly(args: string[]): boolean {
  const mut = ['-A', '-I', '-D', '-R', '-F', '-X', '-P', '-N', '-E', '-Z',
    '--append', '--insert', '--delete', '--flush', '--policy',
    '--new-chain', '--delete-chain', '--zero'];
  let list = false;
  for (const a of args) {
    if (inList(a, mut) || ['--append', '--insert', '--delete', '--flush', '--new-chain', '--policy', '--zero']
      .some((p) => a.startsWith(p))) return false;
    if (inList(a, ['-L', '--list', '-S', '--list-rules'])
      || (a.startsWith('-') && !a.startsWith('--') && /[LS]/.test(a.slice(1)))) list = true;
  }
  return list;
}

function awkReadOnly(args: string[]): boolean {
  return !args.some((a) => a.includes('system(') || a.includes('|') || a.includes('getline'));
}

function sedReadOnly(args: string[]): boolean {
  return !args.some((a) => a === '-i' || a.startsWith('-i') || a === '--in-place' || a.startsWith('--in-place='));
}

function curlReadOnly(args: string[]): boolean {
  return !args.some((a) => CURL_WRITE_FLAGS.has(a));
}

function findReadOnly(args: string[]): boolean {
  return !args.some((a) => inList(a, ['-delete', '-exec', '-execdir', '-ok', '-okdir', '-fprint', '-fprintf', '-fls']));
}

function systemctlReadOnly(args: string[]): boolean {
  return inList(args[0] || '', ['status', 'is-active', 'is-enabled', 'is-failed', 'show',
    'list-units', 'list-unit-files', 'list-timers', 'list-sockets', 'cat', 'help']);
}

function containerReadOnly(args: string[]): boolean {
  if (!args.length) return false;
  let sub = args[0];
  if (inList(sub, ['container', 'image', 'volume', 'network', 'compose'])) {
    if (args.length < 2) return false;
    sub = args[1];
  }
  if (sub === 'system') return args.length >= 2 && inList(args[1], ['df', 'info', 'events']);
  return inList(sub, ['ps', 'ls', 'list', 'images', 'logs', 'inspect', 'version',
    'info', 'top', 'port', 'df', 'du', 'events', 'diff', 'history', 'stats']);
}

function nginxReadOnly(args: string[]): boolean {
  return args.length > 0 && args.every((a) => inList(a, ['-t', '-T', '-v', '-V']));
}

function opensslReadOnly(args: string[]): boolean {
  if (!args.length || !inList(args[0], ['x509', 'version', 's_client', 'ciphers', 'verify', 'list'])) return false;
  return !args.some((a) => inList(a, ['-out', '-keyout', '-signkey', '-CAcreateserial', '-extfile']));
}

function packageReadOnly(args: string[]): boolean {
  if (args.length === 1 && inList(args[0], ['-v', '-V', '--version', '-version', 'version'])) return true;
  const sub = args.find((a) => !a.startsWith('-')) || '';
  return inList(sub, ['list', 'search', 'show', 'policy', 'info', 'depends', 'rdepends',
    'madison', 'version', 'help', 'query']);
}

function ipReadOnly(args: string[]): boolean {
  const sub = args.find((a) => !a.startsWith('-')) || '';
  if (!inList(sub, ['addr', 'address', 'a', 'route', 'r', 'neigh', 'n', 'link', 'l',
    'maddr', 'mroute', 'tunnel', 'rule', 'mrule', 'mq'])) return false;
  return !args.some((a) => inList(a, ['add', 'del', 'delete', 'set', 'change', 'replace',
    'flush', 'append', 'prepend', 'save', 'restore', 'up', 'down']));
}

function dpkgReadOnly(args: string[]): boolean {
  if (!args.length) return false;
  const a = args[0];
  return inList(a, ['-l', '--list', '-s', '--status', '-L', '-S', '--get-selections'])
    || a.startsWith('--list') || a.startsWith('--status')
    || a.startsWith('-l') || a.startsWith('-s') || a.startsWith('-L') || a.startsWith('-S');
}

function rpmReadOnly(args: string[]): boolean {
  if (!args.length) return false;
  const a = args[0];
  return inList(a, ['-qa', '-q', '-qi', '-ql', '-qf', '-qR', '--query', '-V', '--verify'])
    || a.startsWith('-q') || a.startsWith('--query') || a.startsWith('--verify') || a.startsWith('-V');
}

/** 这一段是不是纯查看，不会改动系统。 */
function isReadOnlySegment(seg: ShellSeg): boolean {
  if (seg.redirToFile) return false;
  const { head, args } = parseHead(seg.words);
  if (!head) return false;
  switch (head) {
    case 'firewall-cmd': return firewallCmdReadOnly(args);
    case 'ufw': return inList(args[0] || '', ['status', 'version', '--version']);
    case 'iptables':
    case 'ip6tables': return iptablesReadOnly(args);
    case 'nft': return args[0] === 'list';
    case 'awk':
    case 'gawk':
    case 'mawk': return awkReadOnly(args);
    case 'sed': return sedReadOnly(args);
    case 'curl': return curlReadOnly(args);
    case 'find': return findReadOnly(args);
    case 'systemctl': return systemctlReadOnly(args);
    case 'service': return args[1] === 'status';
    case 'docker':
    case 'podman': return containerReadOnly(args);
    case 'nginx': return nginxReadOnly(args);
    case 'openssl': return opensslReadOnly(args);
    case 'journalctl': return !args.some((a) =>
      a.startsWith('--vacuum') || a.startsWith('--rotate') || a.startsWith('--flush') || a.startsWith('--sync'));
    case 'certbot': return args[0] === 'certificates';
    case 'ip': return ipReadOnly(args);
    case 'hostnamectl': return !args.length || inList(args[0], ['status', 'show']);
    case 'timedatectl': return !args.length || inList(args[0], ['status', 'show', 'list-timezones']);
    case 'hostname': return args.every((a) => inList(a, ['-s', '--short', '-f', '--fqdn', '--long',
      '-i', '--ip-address', '-I', '--all-ip-addresses', '-d', '--domain', '-A', '--all-fqdns',
      '-y', '--yp', '--nis', '-a', '--alias']));
    case 'date': return !args.some((a) => a === '-s' || a.startsWith('--set'));
    case 'mount': return !args.some((a) => a === '-a' || a === '--all' || a.includes('remount') || a.startsWith('/'));
    case 'crontab': return args[0] === '-l';
    case 'getfacl': return !args.some((a) => inList(a, ['-m', '--modify', '-x', '--remove']));
    case 'dpkg': return dpkgReadOnly(args);
    case 'rpm': return rpmReadOnly(args);
    case 'apt': case 'apt-get': case 'yum': case 'dnf': case 'apk': case 'zypper':
    case 'pacman': case 'pip': case 'pip3': case 'npm': case 'yarn': case 'pnpm':
    case 'gem': case 'composer': case 'snap': case 'flatpak':
      return packageReadOnly(args);
    case 'apt-cache': return true;
    default:
      if (INTERPRETERS.has(head)) return isVersionOnlyArgs(head, args);
      return READ_ONLY_HEADS.has(head);
  }
}

/** 单条命令的影响判断：按解析出来的真实命令、参数和重定向判断，避免正则误伤参数/引号。 */
function inspectCommand(cmd: string): Risk[] {
  const segs = splitShellSegments(cmd);
  const findings: Risk[] = [];
  const add = (level: Risk['level'], text: string): void => {
    if (!findings.some((f) => f.level === level && f.text === text)) findings.push({ level, text });
  };
  let allReadOnly = segs.length > 0;
  const parsed = segs.map((seg) => ({ seg, h: parseHead(seg.words), readOnly: isReadOnlySegment(seg) }));

  // 下载后直接管道给 shell 执行：内容无法预先审查
  for (let i = 0; i < parsed.length - 1; i++) {
    const head = parsed[i].h.head;
    if (head !== 'curl' && head !== 'wget') continue;
    const next = parsed[i + 1].h.head;
    if (inList(next, ['sh', 'bash', 'zsh'])) add('high', '下载并直接执行远程脚本，内容无法预先审查');
  }

  for (const item of parsed) {
    const { seg, h, readOnly } = item;
    const { head, args, sudo } = h;
    if (!readOnly) allReadOnly = false;
    if (seg.redirToFile) add('warn', '写入或覆盖文件，原内容可能被替换');
    if (sudo) {
      if (readOnly && !seg.redirToFile) add('info', '用 sudo 提权做只读查看，不会改配置');
      else add('warn', '以 root 权限执行，影响范围是整台机器');
    }
    if (!head) continue;

    if (/^mkfs(\.|$)/.test(head) || inList(head, ['fdisk', 'parted', 'sfdisk', 'gdisk', 'sgdisk', 'wipefs', 'dd'])) {
      add('high', '磁盘/分区操作，写错会丢数据');
    } else if (inList(head, ['reboot', 'shutdown', 'poweroff', 'halt'])
      || (head === 'init' && inList(args[0] || '', ['0', '6']))) {
      add('high', '重启或关机，当前 SSH 会话会断开');
    } else if (inList(head, ['rm', 'rmdir', 'unlink', 'shred'])) {
      add('high', '删除文件/目录，删除后无法恢复');
    } else if (inList(head, ['iptables', 'ip6tables', 'firewall-cmd', 'ufw', 'nft'])) {
      if (readOnly) add('info', '只读查看防火墙规则，不会修改规则');
      else add('high', '改防火墙规则，可能把自己连接挡在外面');
    } else if (inList(head, ['useradd', 'userdel', 'usermod', 'passwd', 'chpasswd', 'gpasswd',
      'visudo', 'groupadd', 'groupmod', 'groupdel'])) {
      add('warn', '变更系统账号、用户组或密码');
    } else if (inList(head, ['systemctl', 'service'])) {
      if (!readOnly) add('warn', '启停或重载服务，依赖它的业务会短暂中断');
    } else if (inList(head, ['apt', 'apt-get', 'yum', 'dnf', 'apk', 'zypper', 'pacman',
      'pip', 'pip3', 'npm', 'yarn', 'pnpm', 'gem', 'composer', 'snap', 'flatpak'])) {
      if (!readOnly) add('warn', '安装/卸载/升级软件包，会改动系统依赖');
    } else if (inList(head, ['docker', 'podman'])) {
      if (!readOnly) add('warn', '会改动、停止或删除容器/镜像，相关服务可能中断');
    } else if (inList(head, ['kill', 'pkill', 'killall', 'xkill'])) {
      add('warn', '终止进程，可能中断业务或连接');
    } else if (inList(head, ['chmod', 'chown', 'chgrp', 'setfacl', 'setcap', 'chattr'])) {
      add('warn', '修改权限或属主，配置可能因此失效');
    } else if (head === 'tee') {
      if (!args.every((a) => /^\/dev\/(null|stdout|stderr)$/i.test(a))) add('warn', '写入或覆盖文件，原内容可能被替换');
    } else if (head === 'sed') {
      if (!readOnly) add('warn', '原地修改文件内容，原内容可能被替换');
    } else if (head === 'curl') {
      if (!readOnly) add('warn', '向远程发送数据或写文件，可能改动远程或本地内容');
    } else if (head === 'wget') {
      add('warn', '下载文件到本地，可能覆盖同名文件');
    } else if (head === 'nginx') {
      if (!readOnly) add('warn', '重载或修改 nginx 配置，服务可能短暂中断');
    } else if (inList(head, ['mv', 'cp'])) {
      add('info', '复制或移动文件，目标已存在会被覆盖');
    } else if (inList(head, ['mkdir', 'touch', 'ln', 'install'])) {
      add('info', '会新建或改动文件/目录');
    } else if (INTERPRETERS.has(head) && !readOnly) {
      add('warn', '执行脚本或代码，可能改动系统');
    } else if (head === 'git' && !readOnly) {
      add('warn', '会改动仓库或远端，可能影响已提交的内容');
    }
  }

  if (!findings.length) {
    findings.push({
      level: 'info',
      text: allReadOnly
        ? '全部是只读查看命令，不会修改服务器配置或文件'
        : '未识别到明显的高风险操作，只有点「允许运行」后才会执行',
    });
  }
  return findings;
}

/** 按命令逐条判断影响，只挑最关键的几条给用户看。 */
export function analyzeRisks(cmds: string[]): Risk[] {
  const at = (idx: number[]): string => {
    const list = idx.map((i) => String(i + 1));
    const shown = list.length > 4 ? `${list.slice(0, 4).join('、')} 等 ${list.length}` : list.join('、');
    return `第 ${shown} 条`;
  };
  const groups = new Map<string, { level: Risk['level']; text: string; idx: number[] }>();
  cmds.forEach((cmd, i) => {
    for (const f of inspectCommand(cmd.trim())) {
      const key = `${f.level}\u0000${f.text}`;
      const g = groups.get(key) ?? { level: f.level, text: f.text, idx: [] };
      g.idx.push(i);
      groups.set(key, g);
    }
  });
  const rank = { high: 0, warn: 1, info: 2 };
  const items = [...groups.values()].map((g) => ({
    risk: { level: g.level, text: `${at(g.idx)}：${g.text}` },
    first: g.idx[0] ?? 0,
  }));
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
      h('div', { class: 'cmd-perm-label' }, '命令影响说明'),
      h('ul', { class: 'cmd-perm-risks' }, risks.map((r) =>
        h('li', { class: `cmd-perm-risk ${r.level}` }, r.text),
      )),
    ]),
    h('div', { class: 'cmd-perm-note' },
      '现在还没有执行任何命令，不会改动服务器。点「允许运行」后命令才会逐条写进当前终端并回车执行，输出照常显示在终端里；'
      + '运行中可以点终端右下角的「停止」中断后续命令。'
      + '必须点「允许运行」或「取消」选择；点弹窗外或按 Esc 不会关闭本窗口。'
      + '切到别的窗口时倒计时会暂停，回来后重新从 30 秒开始；一直不选择会在倒计时结束后自动拒绝。'),
  ]);

  return new Promise((resolve) => {
    let done = false;
    let timer = 0;
    let left = 30;
    let paused = false;
    const finish = (v: boolean): void => {
      if (done) return;
      done = true;
      if (timer) window.clearInterval(timer);
      window.removeEventListener('blur', onBlur);
      window.removeEventListener('focus', onFocus);
      document.removeEventListener('visibilitychange', onVisibility);
      handle.close();
      resolve(v);
    };
    const cancel = h('button', { class: 'btn', onclick: () => finish(false) }, '取消（30s）');
    const tick = (): void => {
      cancel.textContent = paused ? '取消（已暂停）' : `取消（${left}s）`;
    };
    const start = (): void => {
      if (timer) window.clearInterval(timer);
      left = 30;
      paused = false;
      tick();
      timer = window.setInterval(() => {
        if (paused) return;
        left -= 1;
        if (left <= 0) {
          finish(false);
          return;
        }
        tick();
      }, 1000);
    };
    const pause = (): void => {
      if (done || paused) return;
      paused = true;
      tick();
    };
    const resume = (): void => {
      if (done) return;
      if (document.hidden) {
        pause();
        return;
      }
      // 回来时重置为完整 30 秒，不会刚切回来就因剩余秒数太少被自动拒绝
      start();
    };
    const onBlur = (): void => pause();
    const onFocus = (): void => resume();
    const onVisibility = (): void => {
      if (document.hidden) pause();
      else resume();
    };
    const ok = h('button', {
      class: `btn ${danger ? 'danger' : 'primary'}`,
      onclick: () => finish(true),
    }, `允许运行（${cmds.length} 条）`);
    const handle = openModal({
      title: danger ? '⚠ 运行命令确认（含高风险操作）' : '运行命令确认',
      body,
      footer: [cancel, ok],
      width: 560,
      // 授权必须由用户明确点按钮决定：点遮罩、按 Esc、点 ✕ 都不能当成拒绝
      dismissOnOverlay: false,
      dismissOnEsc: false,
      showCloseBtn: false,
      onClose: () => finish(false),
    });
    // Ctrl+Space 面板的遮罩是 z-index 420，权限框必须压在它上面才看得见
    const overlay = handle.el.parentElement;
    if (overlay) {
      overlay.style.zIndex = '460';
      // 点到弹窗外时抖一下，提示必须点按钮选择
      overlay.addEventListener('mousedown', (e) => {
        if (e.target !== overlay) return;
        handle.el.classList.remove('modal-shake');
        void handle.el.offsetWidth;
        handle.el.classList.add('modal-shake');
      });
    }
    start();
    window.addEventListener('blur', onBlur);
    window.addEventListener('focus', onFocus);
    document.addEventListener('visibilitychange', onVisibility);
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
