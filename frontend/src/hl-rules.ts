export interface HlRule {
  id: string;
  name: string;
  pattern: string;
  color: string;
  bold: boolean;
  enabled: boolean;
}

const KEY = 'emterm.hl.rules.v1';

/** 默认高亮规则（顺序即匹配优先级） */
export const DEFAULT_RULES: HlRule[] = [
  {
    id: 'url',
    name: 'URL / URI',
    pattern: '(?:https?|ftp|file):\\/\\/[-A-Za-z0-9+&@#/%?=~_|!:,.;]*[-A-Za-z0-9+&@#/%=~_|]',
    color: '#5b9dff',
    bold: false,
    enabled: true,
  },
  {
    id: 'ipv4',
    name: 'IPv4',
    pattern:
      '\\b(?:(?:25[0-5]|2[0-4][0-9]|[01]?[0-9][0-9]?)\\.){3}(?:25[0-5]|2[0-4][0-9]|[01]?[0-9][0-9]?)\\b',
    color: '#7fb8ff',
    bold: false,
    enabled: true,
  },
  {
    id: 'ipv6',
    name: 'IPv6',
    pattern:
      '(?:[0-9a-fA-F]{1,4}:){7}[0-9a-fA-F]{1,4}|(?:[0-9a-fA-F]{1,4}:){1,7}:|(?:[0-9a-fA-F]{1,4}:){1,6}:[0-9a-fA-F]{1,4}',
    color: '#7fb8ff',
    bold: false,
    enabled: true,
  },
  {
    id: 'email',
    name: 'Email',
    pattern: '[a-zA-Z0-9._%+-]+@[a-zA-Z0-9.-]+\\.[a-zA-Z]{2,}',
    color: '#e0b96b',
    bold: false,
    enabled: true,
  },
  {
    id: 'iso-date',
    name: 'ISO Date (YYYY-MM-DD)',
    pattern: '\\b\\d{4}[-/](?:0[1-9]|1[0-2])[-/](?:0[1-9]|[12]\\d|3[01])\\b',
    color: '#7aa2c8',
    bold: false,
    enabled: true,
  },
  {
    id: 'unix-date',
    name: 'Unix Date (Mon Jan 01)',
    pattern:
      '(?:Mon|Tue|Wed|Thu|Fri|Sat|Sun)\\s+(?:Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec)\\s+(?:[0-2]?\\d|3[01])\\s+(?:[01]?\\d|2[0-3]):[0-5]\\d:[0-5]\\d\\s+\\d{4}',
    color: '#7aa2c8',
    bold: false,
    enabled: true,
  },
  {
    id: 'time',
    name: 'Time (HH:MM:SS)',
    pattern: '\\b(?:[01]?\\d|2[0-3]):[0-5]\\d(?::[0-5]\\d)?(?:\\.\\d+)?\\b',
    color: '#7aa2c8',
    bold: false,
    enabled: true,
  },
  {
    id: 'syslog-date',
    name: 'Syslog Date',
    pattern:
      '(?:Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec)\\s+(?:[0-2]?\\d|3[01])\\s+(?:[01]?\\d|2[0-3]):[0-5]\\d:[0-5]\\d',
    color: '#7aa2c8',
    bold: false,
    enabled: true,
  },
  {
    id: 'uuid',
    name: 'UUID',
    pattern: '[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}',
    color: '#c08ad8',
    bold: false,
    enabled: true,
  },
  {
    id: 'error',
    name: 'Error / Failed',
    pattern: '\\b(?:error|failed|failure|exception|fatal|critical)\\b',
    color: '#f07178',
    bold: true,
    enabled: true,
  },
  {
    id: 'warning',
    name: 'Warning',
    pattern: '\\b(?:warning|warn|caution)\\b',
    color: '#e6c07b',
    bold: false,
    enabled: true,
  },
  {
    id: 'info',
    name: 'Info',
    pattern: '\\binfo(?:rmation)?\\b',
    color: '#6cc4e8',
    bold: false,
    enabled: true,
  },
  {
    id: 'debug',
    name: 'Debug / Trace',
    pattern: '\\b(?:debug|trace|verbose)\\b',
    color: '#8b93a1',
    bold: false,
    enabled: true,
  },
  {
    id: 'success',
    name: 'Success / OK',
    pattern: '\\b(?:success|succeeded|ok|passed|done|complete|completed)\\b',
    color: '#7fd88f',
    bold: false,
    enabled: true,
  },
  {
    id: 'number',
    name: 'Number',
    pattern: '\\b\\d+(?:\\.\\d+)?\\b',
    color: '#d8b46b',
    bold: false,
    enabled: true,
  },
  {
    id: 'path',
    name: 'File Path',
    pattern:
      '(?<![\\w.@+-])(?!(?:\\d+(?:\\.\\d+)?[KMGTPE](?:i?B|i))\\/)(?:(?:~|\\.{1,2}|[A-Za-z0-9_][\\w.@+-]*)?\\/(?:[\\w.@+~-]+\\/)*[\\w.@+~-]+\\/?|[A-Za-z]:\\\\(?:[\\w.@+ -]+\\\\)*[\\w.@+ -]*)',
    color: '#6b9bd1',
    bold: false,
    enabled: true,
  },
  {
    id: 'memsize',
    name: 'Memory Size',
    pattern:
      '\\b\\d+(?:\\.\\d+)?\\s*[KMGTPE](?:i?B|i)(?:(?:\\s*\\/\\s*)\\d+(?:\\.\\d+)?\\s*[KMGTPE](?:i?B|i))?\\b',
    color: '#9fd88f',
    bold: false,
    enabled: true,
  },
  {
    id: 'table',
    name: 'Table Separators',
    pattern: '(?:\\+[-=]+)+(?:\\+)?|[-=]{3,}|[|│┃]|[┌┬┐├┼┤└┴┘─━]{2,}',
    color: '#5a6272',
    bold: false,
    enabled: true,
  },
  {
    id: 'mac',
    name: 'MAC Address',
    pattern: '(?:[0-9A-Fa-f]{2}[:-]){5}[0-9A-Fa-f]{2}',
    color: '#c58ad8',
    bold: false,
    enabled: true,
  },
  {
    id: 'rainbow',
    name: '彩虹括号（按嵌套层级着色）',
    pattern: '',
    color: '#5b9dff',
    bold: false,
    enabled: true,
  },
];

function isRule(v: unknown): v is HlRule {
  if (!v || typeof v !== 'object') return false;
  const r = v as Record<string, unknown>;
  return typeof r.id === 'string' && typeof r.name === 'string' && typeof r.pattern === 'string';
}

export function loadRules(): HlRule[] {
  try {
    const raw = localStorage.getItem(KEY);
    if (!raw) return DEFAULT_RULES.map((r) => ({ ...r }));
    const arr: unknown = JSON.parse(raw);
    if (!Array.isArray(arr)) return DEFAULT_RULES.map((r) => ({ ...r }));
    const saved = arr.filter(isRule);
    const byId = new Map(saved.map((r) => [r.id, r]));
    const merged = DEFAULT_RULES.map((d) => {
      const s = byId.get(d.id);
      return s
        ? {
            ...d,
            ...s,
            bold: typeof s.bold === 'boolean' ? s.bold : d.bold,
            color: typeof s.color === 'string' && s.color ? s.color : d.color,
          }
        : { ...d };
    });
    for (const s of saved) {
      if (!merged.some((m) => m.id === s.id)) merged.push(s);
    }
    return merged;
  } catch {
    return DEFAULT_RULES.map((r) => ({ ...r }));
  }
}

export function saveRules(rules: HlRule[]): void {
  try {
    localStorage.setItem(KEY, JSON.stringify(rules));
  } catch {
    /* ignore */
  }
}

export function resetRules(): HlRule[] {
  try {
    localStorage.removeItem(KEY);
  } catch {
    /* ignore */
  }
  return DEFAULT_RULES.map((r) => ({ ...r }));
}

export function rainbowOn(): boolean {
  return loadRules().some((r) => r.id === 'rainbow' && r.enabled);
}

/** #rrggbb → SGR 参数，如 1;38;2;240;113;120 */
export function ruleSgr(rule: HlRule): string {
  const m = /^#?([0-9a-f]{6})$/i.exec(rule.color || '');
  if (!m) return rule.bold ? '1;37' : '37';
  const n = parseInt(m[1], 16);
  const rgb = `${(n >> 16) & 255};${(n >> 8) & 255};${n & 255}`;
  return `${rule.bold ? '1;' : ''}38;2;${rgb}`;
}
