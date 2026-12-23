export interface ForwardRule {
  type: 'local' | 'remote' | 'socks';
  listenHost: string;
  listenPort: number;
  destHost: string;
  destPort: number;
  enabled: boolean;
}

export interface SessionView {
  id: string;
  /** ssh = 命令行终端；desktop = 直接看图形画面（VNC over SSH） */
  kind: 'ssh' | 'desktop';
  name: string;
  group: string;
  host: string;
  port: number;
  user: string;
  auth: 'password' | 'key';
  keyPath: string;
  color: string;
  hasPassword: boolean;
  hasKeyPass: boolean;
  forwards: ForwardRule[] | null;
  /** 图形桌面（VNC）端口，0 = 自动探测 5900-5910 */
  /** 隧道另一端要连的地址，空 = 自动探测实际监听地址 */
  vncHost: string;
  vncPort: number;
  hasVncPass: boolean;
  /** 端口没服务时自动执行的一行命令，空 = 不自动启动 */
  vncAuto: string;
  createdAt: number;
  updatedAt: number;
}

export interface SessionInput {
  id: string;
  kind: 'ssh' | 'desktop';
  name: string;
  group: string;
  host: string;
  port: number;
  user: string;
  auth: 'password' | 'key';
  password: string;
  keyPath: string;
  keyPass: string;
  color: string;
  forwards: ForwardRule[];
}

/** 从其它 SSH 客户端扫描出来的一条待导入会话 */
export interface ImportCandidate {
  key: string;
  /** ishellpro / xshell / mobaxterm / openssh / securecrt */
  source: string;
  sourceLabel: string;
  sourcePath: string;
  name: string;
  host: string;
  port: number;
  user: string;
  auth: 'password' | 'key';
  keyPath: string;
  /** new 可导入 / exists 已有相同会话 / duplicate 本次扫描内重复 / unsupported 非 SSH 或字段不完整 */
  status: 'new' | 'exists' | 'duplicate' | 'unsupported' | string;
  note: string;
}

export interface ImportScanOptions {
  /** 自动扫描本机已安装客户端（iShellPro / Xshell / MobaXterm / OpenSSH / SecureCRT） */
  auto: boolean;
  /** 额外手动指定的文件或文件夹 */
  paths: string[];
}

export interface ImportScanResult {
  candidates: ImportCandidate[];
  scanned: string[];
  warnings: string[];
}

export interface ImportResult {
  imported: number;
  skipped: number;
  errors: string[];
}

export interface Settings {
  fontFamily: string;
  fontSize: number;
  fontWeight: number;
  lineHeight: number;
  theme: string;
  scrollback: number;
  copyOnSelect: boolean;
  rightClickPaste: boolean;
  cursorStyle: 'block' | 'underline' | 'bar';
  cursorBlink: boolean;
  padding: number;
  confirmClose: boolean;
  connectTimeout: number;
  keepAlive: number;
  disableHighlight: boolean;
  disableEnglishInput: boolean;
  disableLineNumbers: boolean;
  disableRestoreTabs: boolean;
  disableUpdateCheck: boolean;
  disableAutoColor: boolean;
  aiEndpoint: string;
  aiModel: string;
  aiModels: string;
  aiKey: string;
  aiContextLines: number;
  /** AI 生成文件位置：auto 智能判断 / local 总是本机 / remote 总是服务器 */
  aiFileMode: AIFileMode;
}

export type AIFileMode = 'auto' | 'local' | 'remote';

/** AI 请求执行过的一条命令及结果；denied 非空表示没有执行。 */
export interface AIExec {
  cmd: string;
  output: string;
  err: string;
  denied: string;
  /** read / edit / risk / write */
  kind?: string;
}

export type AITodoStatus = 'pending' | 'doing' | 'done' | 'failed';

/** AI 归纳出来的一条任务步骤。 */
export interface AITodo {
  status: AITodoStatus | string;
  text: string;
}

/** 后端通过 ai:todo 事件推过来的 Todo 更新。 */
export interface AITodoEvent {
  termId: string;
  todos: AITodo[];
}

/** AI 四档权限：每次询问 / 自动接收编辑 / 计划模式 / 完全访问。 */
export type AIPermission = 'ask' | 'auto' | 'plan' | 'full';

/** 同一段会话里之前的一问一答，让 AI 接得上上下文。 */
export interface AIHistoryTurn {
  role: string;
  content: string;
}

/** AI 生成或写入的一个文件；remote=true 表示在服务器上，false 表示已保存到本机（文档\EmTerm）。 */
export interface AIArtifact {
  name: string;
  path: string;
  desc: string;
  size: number;
  remote: boolean;
}

/** AI 的最终回答 + 它实际执行/查看过的操作 + 归纳的 Todo + 生成的文件卡片。 */
export interface AIReply {
  content: string;
  execs: AIExec[];
  todos?: AITodo[];
  artifacts?: AIArtifact[];
}

export interface FileEntry {
  name: string;
  path: string;
  size: number;
  mode: string;
  isDir: boolean;
  isLink: boolean;
  modTime: number;
}

export interface ConnectResult {
  ok: boolean;
  termId: string;
  needTrust: boolean;
  host: string;
  fingerprint: string;
  message: string;
}

export interface ForwardInfo {
  key: string;
  rule: ForwardRule;
  listenAt: string;
}

export interface AppInfo {
  version: string;
  configPath: string;
  knownHostsPath: string;
  bootError: string;
  /** AI 历史、命令历史、界面布局等本地数据的目录 */
  dataPath?: string;
}

/** 导出配置备份的结果：Canceled 表示用户在保存对话框里点了取消。 */
export interface ConfigExportResult {
  path: string;
  canceled: boolean;
  sessions: number;
  localKeys: number;
  size: number;
  warnings?: string[];
}

/** 导入配置备份的结果：LocalData 是需要写回 localStorage 的全部本地数据。 */
export interface ConfigImportResult {
  path: string;
  canceled: boolean;
  sessions: number;
  localData?: Record<string, string>;
  warnings?: string[];
}

/** 后端从各个旧数据目录里合并出来的本地数据（localStorage）。 */
export interface LocalData {
  /** 键 → 文本内容；只含本程序的键（emterm. 前缀）：普通设置 + 已是新键名的 AI 历史 */
  values: Record<string, string>;
  /** 旧版 AI 历史，逐条原样带回（每条 = 设备 + 同一个保存会话下的多段对话） */
  legacy: Array<{ device: string; json: string }>;
  /** 合并了几个数据目录 */
  sources: number;
  /** 其中带回了多少个旧版 AI 历史键 */
  rewritten: number;
}

export interface XferItem {
  id: string;
  name: string;
  direction: 'up' | 'down';
  done: number;
  total: number;
  status: 'queued' | 'running' | 'done' | 'error';
  error: string;
}

/** 把文件拖进终端后，后端回的上传结果 */
export interface DropResult {
  dir: string;
  count: number;
  names: string[];
  total: number;
  note: string;
}

/** 打开图形桌面后后端给的通道信息 */
export interface DesktopInfo {
  id: string;
  /** 本机回环的 WebSocket 地址（带一次性令牌），直接交给 noVNC */
  url: string;
  /** 隧道在远程那头连的地址（可能是某块网卡的 IP，不是 127.0.0.1） */
  host: string;
  port: number;
  note: string;
  title: string;
  /**
   * 走 GNOME 自带远程桌面时，后端刚给它设上的 VNC 密码。
   * 有值就用它连，并顺手存进会话；空表示沿用会话里已存的那份。
   */
  pass: string;
}

/** 防火墙现状（firewalld / ufw / iptables） */
export interface FirewallInfo {
  hasFirewalld: boolean;
  active: boolean;
  enabled: boolean;
  version: string;
  zone: string;
  target: string;
  interfaces: string[];
  sources: string[];
  services: string[];
  ports: string[];
  richRules: string[];
  hasUfw: boolean;
  ufwStatus: string;
  iptables: string;
  rules: IptRule[];
  nft: string;
  message: string;
}

/** Nginx 面板信息 */
export interface NginxInfo {
  installed: boolean;
  active: boolean;
  enabled: boolean;
  version: string;
  testOk: boolean;
  testMsg: string;
  configs: string[];
  listening: string[];
  errorTail: string;
  siteCount: number;
  message: string;
}

/** 保存 nginx 配置后的检查结果 */
export interface NginxSaveResult {
  testOk: boolean;
  testMsg: string;
  reloadMsg: string;
  backup: string;
}

/** 一条进程 */
export interface ProcInfo {
  pid: number;
  ppid: number;
  user: string;
  cpu: number;
  mem: number;
  rss: number;
  state: string;
  etimes: number;
  kind: string;
  name: string;
  cmd: string;
  exe: string;
}

export interface ProcResult {
  root: boolean;
  items: ProcInfo[];
  note: string;
}

/** 路由表 / 策略 */
export interface RouteEntry {
  table: string;
  dst: string;
  via: string;
  dev: string;
  src: string;
  proto: string;
  scope: string;
  kind: 'default' | 'connected' | 'static' | 'system' | 'policy';
}

export interface RouteRule {
  prio: string;
  from: string;
  to: string;
  table: string;
  mark: string;
  raw: string;
}

export interface RouteTable {
  name: string;
  id: string;
  routes: RouteEntry[];
  kind?: 'main' | 'policy' | 'system';
}

export interface RouteInfo {
  tables: RouteTable[];
  rules: RouteRule[];
  persisted: boolean;
  hints: string[];
  message: string;
}

/** 一条具体报错 */
export interface LogIssue {
  key: string;
  level: 'err' | 'warn';
  category: string;
  message: string;
  sample: string;
  count: number;
  first: string;
  last: string;
  unit: string;
  cause: string;
  advice: string;
}

/** 一条人话结论 */
export interface LogInsight {
  key: string;
  level: 'bad' | 'warn' | 'info' | 'ok';
  kind: string;
  cat: string;
  title: string;
  meaning: string;
  impact: string;
  advice: string;
  count: number;
  sample: string;
  time: string;
  unit: string;
  span: string;
  context: string[];
}

/** 一条分类后的系统日志 */
export interface LogEntry {
  time: string;
  unit: string;
  level: 'err' | 'warn' | 'info';
  category: string;
  message: string;
  raw: string;
}

export interface LogResult {
  source: string;
  hours: number;
  scanned: number;
  entries: LogEntry[];
  groups: LogGroup[];
  issues: LogIssue[];
  summary: string[];
  insights: LogInsight[];
  counts: Record<string, number>;
  total: number;
  message: string;
}

/** 长得一样的一类日志（IP/端口/数字已归一化） */
export interface LogGroup {
  category: string;
  level: 'err' | 'warn' | 'info';
  sample: string;
  count: number;
  first: string;
  last: string;
  raw: string;
}

/** 端口体检结果 */
export interface PortCheck {
  port: number;
  listening: boolean;
  process: string;
  firewalld: string[];
  services: string[];
  blockedBy: string[];
  allowedBy: string[];
  note: string;
}

/** 解析后的 iptables 规则 */
export interface IptRule {
  chain: string;
  target: string;
  proto: string;
  src: string;
  dst: string;
  dport: string;
  sport: string;
  inIf: string;
  outIf: string;
  state: string;
  note: string;
  raw: string;
}

/** 「自动准备远程桌面」的结果：过程日志 + 是否就绪 */
export interface PrepareResult {  ok: boolean;
  port: number;
  session: string;
  hint: string;
  log: string;
  /** 改成密码模式时后端设上的密码，前端直接拿去连并存进会话 */
  pass: string;
  /** 这次用哪种方式把桌面弄起来的：grd（GNOME 自带）/ x11vnc / existing（本来就有服务在跑） */
  method: string;
}

export interface Partition {
  mount: string;
  device: string;
  total: number;
  used: number;
  avail: number;
  percent: number;
}

export interface ListenPort {
  proto: string;
  addr: string;
  port: number;
  proc: string;
  pid: number;
}

export interface LargeFile {
  size: number;
  path: string;
}

export interface Container {
  id: string;
  name: string;
  image: string;
  state: string;
  status: string;
  ports: string;
  cpu: number;
  memUsed: number;
  memLimit: number;
  memPct: number;
}

export interface ServiceStatus {
  name: string;
  state: string;
  version: string;
}

export interface K8sNode {
  name: string;
  status: string;
  roles: string;
  version: string;
  ip: string;
}

export interface K8sPod {
  name: string;
  namespace: string;
  ready: string;
  status: string;
  restarts: string;
  age: string;
  node: string;
}

export interface K8sInfo {
  available: boolean;
  command: string;
  message: string;
  nodes: K8sNode[] | null;
  pods: K8sPod[] | null;
}

export interface UpdateInfo {
  current: string;
  latest: string;
  hasUpdate: boolean;
  notes: string;
  publishedAt: string;
  pageUrl: string;
  assetUrl: string;
  assetName: string;
  size: number;
  error: string;
}

export interface UpdateProgress {
  done: number;
  total: number;
}

export interface NetIface {
  name: string;
  ip: string;
  rxRate: number;
  txRate: number;
}

export interface Route {
  dest: string;
  gateway: string;
  dev: string;
  src: string;
  proto: string;
  scope: string;
  metric: string;
}

export interface CoreStat {
  index: number;
  percent: number;
}

export interface ProcStat {
  pid: number;
  user: string;
  cpu: number;
  mem: number;
  name: string;
  cmd: string;
}

export interface SysInfo {
  supported: boolean;
  ready: boolean;
  message: string;
  hostname: string;
  ip: string;
  kernel: string;
  uptimeSec: number;
  cores: number;
  cpuPercent: number;
  cpuUser: number;
  cpuSys: number;
  cpuIoWait: number;
  cpuTemp: number;
  coreList: CoreStat[] | null;
  procs: ProcStat[] | null;
  memTotal: number;
  memUsed: number;
  memFree: number;
  memCached: number;
  memBuffers: number;
  memAvail: number;
  memProcs: ProcStat[] | null;
  swapTotal: number;
  swapUsed: number;
  load1: number;
  load5: number;
  load15: number;
  diskTotal: number;
  diskUsed: number;
  parts: Partition[] | null;
  net: NetIface[] | null;
  routes: Route[] | null;
  rxRate: number;
  txRate: number;
  gateway: string;
  listenPorts: ListenPort[] | null;
  connStates: Record<string, number> | null;
  connTotal: number;
  fdUsed: number;
  fdMax: number;
  ts: number;
}

export interface MonitorEvent {
  termId: string;
  info: SysInfo;
}

export interface TermDataEvent {
  termId: string;
  data: string;
}

export interface TermExitEvent {
  termId: string;
  reason: string;
  normal: boolean;
}

type GoApp = Record<string, (...args: unknown[]) => Promise<unknown>>;

function app(): GoApp {
  return window.go.main.App;
}

export const api = {
  info: () => app().Info() as Promise<AppInfo>,
  localData: () => app().LocalData() as Promise<LocalData>,
  openConfigDir: () => app().OpenConfigDir() as Promise<void>,
  /** 弹保存对话框，把全部配置和本地数据导出口令加密的 .emcfg 文件 */
  exportConfig: (password: string, localData: Record<string, string>) =>
    app().ExportConfig(password, localData) as Promise<ConfigExportResult>,
  /** 弹打开对话框，用备份密码解密 .emcfg 并还原全部配置；localStorage 由前端写回 */
  importConfig: (password: string) => app().ImportConfig(password) as Promise<ConfigImportResult>,
  takeAutoConnect: () => app().TakeAutoConnect() as Promise<string>,
  pickFile: (title: string) => app().PickFile(title) as Promise<string>,
  windowHint: () => app().WindowHint() as Promise<{ w: number; h: number }>,
  setWindowSize: (w: number, h: number) => app().SetWindowSize(w, h) as Promise<void>,
  saveWindowSize: () => app().SaveWindowSize() as Promise<void>,
  setEnglishInput: (on: boolean) => app().SetEnglishInput(on) as Promise<void>,
  windowBounds: () => app().WindowBounds() as Promise<{ x: number; y: number; w: number; h: number }>,
  setWindowBounds: (x: number, y: number, w: number, h: number) =>
    app().SetWindowBounds(x, y, w, h) as Promise<void>,

  listSessions: () => app().ListSessions() as Promise<SessionView[]>,
  saveSession: (s: SessionInput) => app().SaveSession(s) as Promise<SessionView>,
  duplicateSession: (id: string) => app().DuplicateSession(id) as Promise<SessionView>,
  addForward: (id: string, rule: ForwardRule) =>
    app().AddForward(id, rule) as Promise<SessionView>,
  deleteSession: (id: string) => app().DeleteSession(id) as Promise<void>,
  getSecret: (id: string, field: 'password' | 'keyPass' | 'vncPass') =>
    app().GetSecret(id, field) as Promise<string>,
  clearSecret: (id: string, field: 'password' | 'keyPass' | 'vncPass') =>
    app().ClearSecret(id, field) as Promise<void>,

  /** 只读扫描其它客户端的会话（自动扫描 / 手动指定路径） */
  scanImports: (opts: ImportScanOptions) => app().ScanImports(opts) as Promise<ImportScanResult>,
  chooseImportFile: () => app().ChooseImportFile() as Promise<string>,
  chooseImportDir: () => app().ChooseImportDir() as Promise<string>,
  /** 把选中的候选会话保存到 EmTerm（默认未分组，后端会再做一次校验与去重） */
  importSessions: (items: ImportCandidate[]) => app().ImportSessions(items) as Promise<ImportResult>,

  getSettings: () => app().GetSettings() as Promise<Settings>,
  saveSettings: (s: Settings) => app().SaveSettings(s) as Promise<void>,

  connect: (id: string, cols: number, rows: number) =>
    app().Connect(id, cols, rows) as Promise<ConnectResult>,
  openDesktop: (id: string) => app().OpenDesktop(id) as Promise<DesktopInfo>,
  closeDesktop: (id: string) => app().CloseDesktop(id) as Promise<void>,
  prepareDesktop: (id: string, allowInstall: boolean) =>
    app().PrepareDesktop(id, allowInstall) as Promise<PrepareResult>,
  trustHost: (host: string) => app().TrustHost(host) as Promise<void>,
  write: (termId: string, data: string) => app().Write(termId, data) as Promise<void>,
  resize: (termId: string, cols: number, rows: number) =>
    app().Resize(termId, cols, rows) as Promise<void>,
  disconnect: (termId: string) => app().Disconnect(termId) as Promise<void>,

  sftpHome: (termId: string) => app().SftpHome(termId) as Promise<string>,
  sftpList: (termId: string, dir: string) =>
    app().SftpList(termId, dir) as Promise<FileEntry[]>,
  sftpMkdir: (termId: string, p: string) => app().SftpMkdir(termId, p) as Promise<void>,
  sftpRemove: (termId: string, p: string, isDir: boolean) =>
    app().SftpRemove(termId, p, isDir) as Promise<void>,
  sftpRename: (termId: string, from: string, to: string) =>
    app().SftpRename(termId, from, to) as Promise<void>,

  localHome: () => app().LocalHome() as Promise<string>,
  localDownloads: () => app().LocalDownloads() as Promise<string>,
  localRoots: () => app().LocalRoots() as Promise<FileEntry[]>,
  localList: (dir: string) => app().LocalList(dir) as Promise<FileEntry[]>,
  localMkdir: (p: string) => app().LocalMkdir(p) as Promise<void>,
  localRemove: (p: string, isDir: boolean) => app().LocalRemove(p, isDir) as Promise<void>,
  localRename: (from: string, to: string) => app().LocalRename(from, to) as Promise<void>,

  uploadPaths: (termId: string, locals: string[], remoteDir: string) =>
    app().UploadPaths(termId, locals, remoteDir) as Promise<void>,
  downloadPaths: (termId: string, remotes: string[], localDir: string) =>
    app().DownloadPaths(termId, remotes, localDir) as Promise<void>,
  dropUpload: (termId: string, locals: string[], remoteDir: string) =>
    app().DropUpload(termId, locals, remoteDir) as Promise<DropResult>,

  startForward: (termId: string, rule: ForwardRule) =>
    app().StartForward(termId, rule) as Promise<ForwardInfo>,
  stopForward: (termId: string, key: string) =>
    app().StopForward(termId, key) as Promise<void>,
  runningForwards: (termId: string) => app().RunningForwards(termId) as Promise<ForwardInfo[]>,

  startMonitor: (termId: string) => app().StartMonitor(termId) as Promise<void>,
  stopMonitor: (termId: string) => app().StopMonitor(termId) as Promise<void>,
  scanLargeFiles: (termId: string, paths: string, minMB: number, top: number) =>
    app().ScanLargeFiles(termId, paths, minMB, top) as Promise<LargeFile[]>,
  dockerContainers: (termId: string) => app().DockerContainers(termId) as Promise<Container[]>,
  hostServices: (termId: string) => app().HostServices(termId) as Promise<ServiceStatus[]>,
  k8sOverview: (termId: string) => app().K8sOverview(termId) as Promise<K8sInfo>,
  firewallInfo: (termId: string) => app().FirewallInfo(termId) as Promise<FirewallInfo>,
  firewallAction: (termId: string, action: string, arg = '') =>
    app().FirewallAction(termId, action, arg) as Promise<string>,
  checkPort: (termId: string, port: number) => app().CheckPort(termId, port) as Promise<PortCheck>,
  allowService: (termId: string, name: string, remove: boolean) =>
    app().AllowService(termId, name, remove) as Promise<string>,
  nginxInfo: (termId: string) => app().NginxInfo(termId) as Promise<NginxInfo>,
  nginxConfig: (termId: string, path: string) => app().NginxConfig(termId, path) as Promise<string>,
  nginxSaveConfig: (termId: string, path: string, content: string) =>
    app().NginxSaveConfig(termId, path, content) as Promise<NginxSaveResult>,
  nginxBackup: (termId: string, path: string) => app().NginxBackup(termId, path) as Promise<string>,
  nginxDirs: (termId: string) => app().NginxDirs(termId) as Promise<string[]>,
  nginxCreateConfig: (termId: string, dir: string, name: string, content: string) =>
    app().NginxCreateConfig(termId, dir, name, content) as Promise<NginxSaveResult>,
  nginxAction: (termId: string, action: string) => app().NginxAction(termId, action) as Promise<string>,
  dockerService: (termId: string, action: string) => app().DockerService(termId, action) as Promise<string>,
  dockerContainer: (termId: string, id: string, action: string) =>
    app().DockerContainer(termId, id, action) as Promise<string>,
  dockerLogs: (termId: string, id: string, lines: number) => app().DockerLogs(termId, id, lines) as Promise<string>,
  procList: (termId: string) => app().ProcList(termId) as Promise<ProcResult>,
  procLogs: (termId: string, pid: number, lines: number) => app().ProcLogs(termId, String(pid), lines) as Promise<string>,
  procKill: (termId: string, pid: number, force: boolean) => app().ProcKill(termId, String(pid), force) as Promise<string>,
  procStart: (termId: string, cmd: string) => app().ProcStart(termId, cmd) as Promise<string>,
  routeInfo: (termId: string) => app().RouteInfo(termId) as Promise<RouteInfo>,
  routeAdd: (termId: string, dst: string, via: string, dev: string, table: string, persist: boolean) =>
    app().RouteAdd(termId, dst, via, dev, table, persist) as Promise<string>,
  routeDel: (termId: string, dst: string, via: string, dev: string, table: string) =>
    app().RouteDel(termId, dst, via, dev, table) as Promise<string>,
  ruleAdd: (termId: string, from: string, table: string, prio: string) =>
    app().RuleAdd(termId, from, table, prio) as Promise<string>,
  ruleDel: (termId: string, from: string, table: string, prio: string) =>
    app().RuleDel(termId, from, table, prio) as Promise<string>,
  logQuery: (termId: string, hours: number) => app().LogQuery(termId, hours) as Promise<LogResult>,
  logTail: (termId: string, target: string, lines: number) =>
    app().LogTail(termId, target, lines) as Promise<string>,

  checkUpdate: () => app().CheckUpdate() as Promise<UpdateInfo>,
  downloadUpdate: (assetUrl: string, size: number) =>
    app().DownloadUpdate(assetUrl, size) as Promise<string>,
  applyUpdate: (path: string) => app().ApplyUpdate(path) as Promise<void>,

  /** permission 是四档权限（ask / auto / plan / full）。history 是同一段会话里的最近问答。 */
  aiChat: (termId: string, prompt: string, context: string, permission: AIPermission, history: AIHistoryTurn[] = []) =>
    app().AiChat(termId, prompt, context, permission, history as never) as Promise<AIReply>,
  /** 停止指定终端正在处理的 AI 请求 */
  aiStop: (termId: string) => app().AiStop(termId) as Promise<void>,
  /** 回给后端：AI 请求的写操作是否放行 */
  aiConfirm: (id: string, allow: boolean) => app().AiConfirm(id, allow) as Promise<void>,
  aiTest: () => app().AiTest() as Promise<string>,
  aiModels: (endpoint: string, key: string) => app().AiModels(endpoint, key) as Promise<string[]>,
  /** 本机文件卡片点打开：用系统默认程序打开文件 */
  openArtifact: (path: string) => app().OpenAIArtifact(path) as Promise<void>,
  /** 文件卡片点下载：弹系统「另存为」，本机文件复制 / 服务器文件 SFTP 下载；返回目标路径，取消返回空串；保存后自动打开所在文件夹 */
  saveArtifact: (termId: string, remote: boolean, path: string, name: string) =>
    app().SaveAIArtifact(termId, remote, path, name) as Promise<string>,
};

declare global {
  interface Window {
    go: { main: { App: GoApp } };
    runtime: {
      EventsOn: (name: string, cb: (...data: never[]) => void) => void;
      EventsOff: (name: string) => void;
      /** Wails 的文件拖放：回调拿到落点坐标和真实文件路径 */
      OnFileDrop?: (
        cb: (x: number, y: number, paths: string[]) => void,
        useDropTarget?: boolean,
      ) => void;
      OnFileDropOff?: () => void;
      WindowMinimise?: () => void;
      WindowToggleMaximise?: () => void;
      WindowIsMaximised?: () => boolean;
      WindowFullscreen?: () => void;
      WindowUnfullscreen?: () => void;
      WindowIsFullscreen?: () => Promise<boolean>;
      BrowserOpenURL?: (url: string) => void;
      Quit?: () => void;
    };
  }
}

export function onEvent<T>(name: string, cb: (payload: T) => void): () => void {
  window.runtime.EventsOn(name, cb as (...data: never[]) => void);
  return () => window.runtime.EventsOff(name);
}
