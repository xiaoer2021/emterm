// 命令库汇总：补全时按前缀匹配，右侧显示说明
import { CORE } from './cmd/core';
import { NET } from './cmd/net';
import { SVC } from './cmd/svc';
import { DB } from './cmd/db';
import { MISC } from './cmd/misc';

export const COMMAND_LIST: [string, string][] = [...CORE, ...NET, ...SVC, ...DB, ...MISC];

const DESC = new Map<string, string>();
for (const [cmd, desc] of COMMAND_LIST) {
  if (!DESC.has(cmd)) DESC.set(cmd, desc);
}

export const COMMANDS: string[] = [...DESC.keys()];

export function describe(cmd: string): string {
  return DESC.get(cmd) ?? '';
}
