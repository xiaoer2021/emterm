import { loadRules, rainbowOn, ruleSgr } from './hl-rules';

const R = '\x1b[0m';

// CSI（颜色/光标）和 OSC（标题/超链接）序列
const TOKEN = /(\x1b\[[0-9;?]*[a-zA-Z]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\))/g;

interface Compiled {
  re: RegExp | null;
  colors: string[];
  key: string;
}

let cached: Compiled | null = null;
let rainbowEnabled = rainbowOn();

/** 规则改了以后调用：下次渲染重新编译 */
export function invalidateHighlight(): void {
  cached = null;
  rainbowEnabled = rainbowOn();
}

function compile(): Compiled {
  const rules = loadRules().filter((r) => r.enabled && r.id !== 'rainbow' && r.pattern.trim());
  const key = rules.map((r) => `${r.id}\u0001${r.color}\u0001${r.bold}\u0001${r.pattern}`).join('\u0002');
  if (cached && cached.key === key) return cached;

  const usable = rules.filter((r) => {
    try {
      new RegExp(r.pattern);
      return true;
    } catch {
      return false;
    }
  });

  if (usable.length === 0) {
    cached = { re: null, colors: [], key };
    return cached;
  }
  try {
    cached = {
      re: new RegExp(usable.map((r) => `(${r.pattern})`).join('|'), 'gi'),
      colors: usable.map((r) => ruleSgr(r)),
      key,
    };
  } catch {
    cached = { re: null, colors: [], key };
  }
  return cached;
}

const RAINBOW = ['38;5;75', '38;5;176', '38;5;179', '38;5;114', '38;5;117', '38;5;141'];

function rainbow(text: string): string {
  if (!rainbowEnabled || text.length > 4096) return text;
  let out = '';
  let depth = 0;
  for (let i = 0; i < text.length; i++) {
    const ch = text[i];
    if (ch === '\x1b') {
      const m = /^\x1b\[[0-9;?]*[a-zA-Z]/.exec(text.slice(i, i + 24));
      if (m) {
        out += m[0];
        i += m[0].length - 1;
        continue;
      }
    }
    if (ch === '(' || ch === '[' || ch === '{') {
      out += `\x1b[${RAINBOW[depth % RAINBOW.length]}m${ch}\x1b[39m`;
      depth += 1;
      continue;
    }
    if (ch === ')' || ch === ']' || ch === '}') {
      depth = Math.max(0, depth - 1);
      out += `\x1b[${RAINBOW[depth % RAINBOW.length]}m${ch}\x1b[39m`;
      continue;
    }
    out += ch;
  }
  return out;
}

function colorizePlain(text: string): string {
  const c = compile();
  if (!c.re) return rainbow(text);
  const painted = text.replace(c.re, (m, ...args) => {
    for (let i = 0; i < c.colors.length; i++) {
      if (args[i]) return `\x1b[${c.colors[i]}m${m}${R}`;
    }
    return m;
  });
  return rainbow(painted);
}

function isResetSgr(seq: string): boolean {
  if (!seq.startsWith('\x1b[') || !seq.endsWith('m')) return false;
  const params = seq.slice(2, -1);
  if (params === '') return true;
  return params.split(';').every((p) => p === '' || p === '0');
}

/**
 * 给命令输出加语法色。
 * 只处理「本来没有颜色」的片段：命令自己带的 SGR（ls --color、systemctl 等）原样保留，
 * 避免我们把它的颜色冲掉。
 */
export function colorize(text: string): string {
  if (!text) return text;
  let out = '';
  let inColor = false;
  let last = 0;
  TOKEN.lastIndex = 0;

  let m: RegExpExecArray | null = TOKEN.exec(text);
  while (m) {
    const plain = text.slice(last, m.index);
    if (plain) out += inColor ? plain : colorizePlain(plain);
    out += m[0];

    if (m[0].startsWith('\x1b[') && m[0].endsWith('m')) {
      inColor = !isResetSgr(m[0]);
    }

    last = m.index + m[0].length;
    m = TOKEN.exec(text);
  }

  const tail = text.slice(last);
  if (tail) out += inColor ? tail : colorizePlain(tail);
  return out;
}
