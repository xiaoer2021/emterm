// 程序入口：先把本地数据准备好，再加载主程序。
//
// 主程序（main.ts 等）很多设置是在模块顶层读 localStorage 的（工具面板宽度、AI 权限…），
// 那些代码在 import 的时候就已经执行完了。所以「把历次版本散落在各个数据目录里的数据合并进来」
// 这件事必须发生在主程序加载之前，否则合并来得太晚，界面会按默认值布局。
//
// 合并规则（后端 App.LocalData 实现，见 localstore.go）：
//   - 只认我们自己的键前缀 emterm.，与 exe 文件名、数据目录无关；
//   - 界面设置只认最后一次在用的那份数据，旧目录里早已收掉 / 改掉的设置不会被翻出来；
//   - AI 历史、命令历史是追加型数据，所有目录的全部保留。
//
// 任何一步出错都不影响启动：拿不到旧数据就按一份全新的数据正常打开。

/** 旧版 AI 会话历史的键前缀（v0.4.16 及以前），数据搬走后删除。 */
const LEGACY_AI_PREFIX = 'emterm.ai.history.';

/** v2 AI 会话历史的键前缀，完整键名 = 前缀 + 设备（user@host:port）+ 对话 ID。 */
const AI_PREFIX = 'emterm.ai.v2.';

/** 一段对话的键名。 */
function aiKey(device: string, chatID: string): string {
  return `${AI_PREFIX}${device}.${chatID}`;
}

interface ChatSnapshot {
  id: string;
  title?: string;
  messages: unknown[];
  promptHistory?: string[];
  updatedAt?: number;
  todos?: unknown[];
}

interface LocalData {
  /** 键 → 文本内容：普通设置 + 已是新键名的 AI 历史 */
  values?: Record<string, string>;
  /** 旧版 AI 历史，逐条原样带回（每条 = 设备 + 同一个保存会话下的多段对话） */
  legacy?: Array<{ device: string; json: string }>;
}

/** 对话只增不减：已有的取更长的；
 *  没有记录时间的新数据碰到已有的时，用记录时间更新的那个。 */
function better(existing: string | null, next: string): boolean {
  if (existing === null) return true;
  return next.length > existing.length;
}

/** 把后端合并好的本地数据写进 localStorage。返回本次新写入的对话段数（用来提示用户）。 */
export async function mergeLocalData(): Promise<number> {
  // 开发模式 / 冒烟测试下可能没有后端绑定
  const app = (window as unknown as { go?: { main?: { App?: { LocalData?: () => Promise<LocalData> } } } }).go
    ?.main?.App;
  if (!app?.LocalData) return 0;

  let data: LocalData;
  try {
    data = await app.LocalData();
  } catch {
    return 0;
  }
  if (!data || typeof data !== 'object') return 0;

  // 普通设置：只补本目录还没有的键（本目录已有的值是用户现在正在用的，不能被覆盖）
  for (const [key, text] of Object.entries(data.values ?? {})) {
    if (!key.startsWith('emterm.') || typeof text !== 'string') continue;
    if (key.startsWith(AI_PREFIX)) {
      // 已经是新键名的 AI 历史（上次启动搬过来的）
      if (better(localStorage.getItem(key), text)) localStorage.setItem(key, text);
      continue;
    }
    if (localStorage.getItem(key) === null) localStorage.setItem(key, text);
  }

  // 旧版 AI 历史：同一个保存会话在不同目录里是各自独立发生的对话（对话 ID 不重复），
  // 所以全部按对话 ID 去重，拆成每段对话一个键
  let imported = 0;
  for (const item of data.legacy ?? []) {
    let arr: unknown;
    try {
      arr = JSON.parse(item.json);
    } catch {
      continue;
    }
    if (!Array.isArray(arr)) continue;
    for (const raw of arr) {
      if (!raw || typeof raw !== 'object') continue;
      const chat = raw as ChatSnapshot;
      if (typeof chat.id !== 'string' || !Array.isArray(chat.messages)) continue;
      // 空白的「新对话」不搬
      if (!chat.messages.length && !chat.todos?.length && !chat.promptHistory?.length) continue;
      const key = aiKey(item.device, chat.id);
      const text = JSON.stringify(chat);
      if (better(localStorage.getItem(key), text)) {
        localStorage.setItem(key, text);
        imported++;
      }
    }
  }

  // 数据都搬到新键名下了，旧键删掉（以后前端不再读写它们）
  const stale: string[] = [];
  for (let i = 0; i < localStorage.length; i++) {
    const k = localStorage.key(i);
    if (k && k.startsWith(LEGACY_AI_PREFIX)) stale.push(k);
  }
  for (const k of stale) localStorage.removeItem(k);
  return imported;
}

const imported = await mergeLocalData();
if (imported > 0) {
  // 让主程序启动后提示用户一声「旧历史找回来了」
  (window as unknown as { __emtermImported?: number }).__emtermImported = imported;
}

await import('./main');
