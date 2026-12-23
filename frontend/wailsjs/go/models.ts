export namespace main {
	
	export class AIArtifact {
	    name: string;
	    path: string;
	    desc: string;
	    size: number;
	    remote: boolean;
	
	    static createFrom(source: any = {}) {
	        return new AIArtifact(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.path = source["path"];
	        this.desc = source["desc"];
	        this.size = source["size"];
	        this.remote = source["remote"];
	    }
	}
	export class AIExec {
	    cmd: string;
	    output: string;
	    err: string;
	    denied: string;
	    kind?: string;
	
	    static createFrom(source: any = {}) {
	        return new AIExec(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.cmd = source["cmd"];
	        this.output = source["output"];
	        this.err = source["err"];
	        this.denied = source["denied"];
	        this.kind = source["kind"];
	    }
	}
	export class AIHistoryTurn {
	    role: string;
	    content: string;
	
	    static createFrom(source: any = {}) {
	        return new AIHistoryTurn(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.role = source["role"];
	        this.content = source["content"];
	    }
	}
	export class AITodo {
	    status: string;
	    text: string;
	
	    static createFrom(source: any = {}) {
	        return new AITodo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.status = source["status"];
	        this.text = source["text"];
	    }
	}
	export class AIReply {
	    content: string;
	    execs: AIExec[];
	    todos: AITodo[];
	    artifacts?: AIArtifact[];
	
	    static createFrom(source: any = {}) {
	        return new AIReply(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.content = source["content"];
	        this.execs = this.convertValues(source["execs"], AIExec);
	        this.todos = this.convertValues(source["todos"], AITodo);
	        this.artifacts = this.convertValues(source["artifacts"], AIArtifact);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	
	export class AppInfo {
	    version: string;
	    configPath: string;
	    knownHostsPath: string;
	    bootError: string;
	    dataPath: string;
	
	    static createFrom(source: any = {}) {
	        return new AppInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.version = source["version"];
	        this.configPath = source["configPath"];
	        this.knownHostsPath = source["knownHostsPath"];
	        this.bootError = source["bootError"];
	        this.dataPath = source["dataPath"];
	    }
	}
	export class ConfigExportResult {
	    path: string;
	    canceled: boolean;
	    sessions: number;
	    localKeys: number;
	    size: number;
	    warnings?: string[];
	
	    static createFrom(source: any = {}) {
	        return new ConfigExportResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.path = source["path"];
	        this.canceled = source["canceled"];
	        this.sessions = source["sessions"];
	        this.localKeys = source["localKeys"];
	        this.size = source["size"];
	        this.warnings = source["warnings"];
	    }
	}
	export class ConfigImportResult {
	    path: string;
	    canceled: boolean;
	    sessions: number;
	    localData?: Record<string, string>;
	    warnings?: string[];
	
	    static createFrom(source: any = {}) {
	        return new ConfigImportResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.path = source["path"];
	        this.canceled = source["canceled"];
	        this.sessions = source["sessions"];
	        this.localData = source["localData"];
	        this.warnings = source["warnings"];
	    }
	}
	export class ConnectResult {
	    ok: boolean;
	    termId: string;
	    needTrust: boolean;
	    host: string;
	    fingerprint: string;
	    message: string;
	
	    static createFrom(source: any = {}) {
	        return new ConnectResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.ok = source["ok"];
	        this.termId = source["termId"];
	        this.needTrust = source["needTrust"];
	        this.host = source["host"];
	        this.fingerprint = source["fingerprint"];
	        this.message = source["message"];
	    }
	}
	export class Container {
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
	
	    static createFrom(source: any = {}) {
	        return new Container(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.name = source["name"];
	        this.image = source["image"];
	        this.state = source["state"];
	        this.status = source["status"];
	        this.ports = source["ports"];
	        this.cpu = source["cpu"];
	        this.memUsed = source["memUsed"];
	        this.memLimit = source["memLimit"];
	        this.memPct = source["memPct"];
	    }
	}
	export class DesktopInfo {
	    id: string;
	    url: string;
	    host: string;
	    port: number;
	    note: string;
	    title: string;
	    pass: string;
	
	    static createFrom(source: any = {}) {
	        return new DesktopInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.url = source["url"];
	        this.host = source["host"];
	        this.port = source["port"];
	        this.note = source["note"];
	        this.title = source["title"];
	        this.pass = source["pass"];
	    }
	}
	export class DropResult {
	    dir: string;
	    count: number;
	    names: string[];
	    total: number;
	    note: string;
	
	    static createFrom(source: any = {}) {
	        return new DropResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.dir = source["dir"];
	        this.count = source["count"];
	        this.names = source["names"];
	        this.total = source["total"];
	        this.note = source["note"];
	    }
	}
	export class IptRule {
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
	
	    static createFrom(source: any = {}) {
	        return new IptRule(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.chain = source["chain"];
	        this.target = source["target"];
	        this.proto = source["proto"];
	        this.src = source["src"];
	        this.dst = source["dst"];
	        this.dport = source["dport"];
	        this.sport = source["sport"];
	        this.inIf = source["inIf"];
	        this.outIf = source["outIf"];
	        this.state = source["state"];
	        this.note = source["note"];
	        this.raw = source["raw"];
	    }
	}
	export class FirewallInfo {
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
	
	    static createFrom(source: any = {}) {
	        return new FirewallInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.hasFirewalld = source["hasFirewalld"];
	        this.active = source["active"];
	        this.enabled = source["enabled"];
	        this.version = source["version"];
	        this.zone = source["zone"];
	        this.target = source["target"];
	        this.interfaces = source["interfaces"];
	        this.sources = source["sources"];
	        this.services = source["services"];
	        this.ports = source["ports"];
	        this.richRules = source["richRules"];
	        this.hasUfw = source["hasUfw"];
	        this.ufwStatus = source["ufwStatus"];
	        this.iptables = source["iptables"];
	        this.rules = this.convertValues(source["rules"], IptRule);
	        this.nft = source["nft"];
	        this.message = source["message"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class ImportCandidate {
	    key: string;
	    source: string;
	    sourceLabel: string;
	    sourcePath: string;
	    name: string;
	    host: string;
	    port: number;
	    user: string;
	    auth: string;
	    keyPath: string;
	    status: string;
	    note: string;
	
	    static createFrom(source: any = {}) {
	        return new ImportCandidate(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.key = source["key"];
	        this.source = source["source"];
	        this.sourceLabel = source["sourceLabel"];
	        this.sourcePath = source["sourcePath"];
	        this.name = source["name"];
	        this.host = source["host"];
	        this.port = source["port"];
	        this.user = source["user"];
	        this.auth = source["auth"];
	        this.keyPath = source["keyPath"];
	        this.status = source["status"];
	        this.note = source["note"];
	    }
	}
	export class ImportResult {
	    imported: number;
	    skipped: number;
	    errors: string[];
	
	    static createFrom(source: any = {}) {
	        return new ImportResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.imported = source["imported"];
	        this.skipped = source["skipped"];
	        this.errors = source["errors"];
	    }
	}
	export class ImportScanOptions {
	    auto: boolean;
	    paths: string[];
	
	    static createFrom(source: any = {}) {
	        return new ImportScanOptions(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.auto = source["auto"];
	        this.paths = source["paths"];
	    }
	}
	export class ImportScanResult {
	    candidates: ImportCandidate[];
	    scanned: string[];
	    warnings: string[];
	
	    static createFrom(source: any = {}) {
	        return new ImportScanResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.candidates = this.convertValues(source["candidates"], ImportCandidate);
	        this.scanned = source["scanned"];
	        this.warnings = source["warnings"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	
	export class K8sPod {
	    name: string;
	    namespace: string;
	    ready: string;
	    status: string;
	    restarts: string;
	    age: string;
	    node: string;
	
	    static createFrom(source: any = {}) {
	        return new K8sPod(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.namespace = source["namespace"];
	        this.ready = source["ready"];
	        this.status = source["status"];
	        this.restarts = source["restarts"];
	        this.age = source["age"];
	        this.node = source["node"];
	    }
	}
	export class K8sNode {
	    name: string;
	    status: string;
	    roles: string;
	    version: string;
	    ip: string;
	
	    static createFrom(source: any = {}) {
	        return new K8sNode(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.status = source["status"];
	        this.roles = source["roles"];
	        this.version = source["version"];
	        this.ip = source["ip"];
	    }
	}
	export class K8sInfo {
	    available: boolean;
	    command: string;
	    message: string;
	    nodes: K8sNode[];
	    pods: K8sPod[];
	
	    static createFrom(source: any = {}) {
	        return new K8sInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.available = source["available"];
	        this.command = source["command"];
	        this.message = source["message"];
	        this.nodes = this.convertValues(source["nodes"], K8sNode);
	        this.pods = this.convertValues(source["pods"], K8sPod);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	
	
	export class LargeFile {
	    size: number;
	    path: string;
	
	    static createFrom(source: any = {}) {
	        return new LargeFile(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.size = source["size"];
	        this.path = source["path"];
	    }
	}
	export class LegacyAIHistory {
	    device: string;
	    json: string;
	
	    static createFrom(source: any = {}) {
	        return new LegacyAIHistory(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.device = source["device"];
	        this.json = source["json"];
	    }
	}
	export class LocalData {
	    values: Record<string, string>;
	    legacy: LegacyAIHistory[];
	    sources: number;
	    rewritten: number;
	
	    static createFrom(source: any = {}) {
	        return new LocalData(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.values = source["values"];
	        this.legacy = this.convertValues(source["legacy"], LegacyAIHistory);
	        this.sources = source["sources"];
	        this.rewritten = source["rewritten"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class LogEntry {
	    time: string;
	    unit: string;
	    level: string;
	    category: string;
	    message: string;
	    raw: string;
	
	    static createFrom(source: any = {}) {
	        return new LogEntry(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.time = source["time"];
	        this.unit = source["unit"];
	        this.level = source["level"];
	        this.category = source["category"];
	        this.message = source["message"];
	        this.raw = source["raw"];
	    }
	}
	export class LogGroup {
	    category: string;
	    level: string;
	    sample: string;
	    count: number;
	    first: string;
	    last: string;
	    raw: string;
	
	    static createFrom(source: any = {}) {
	        return new LogGroup(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.category = source["category"];
	        this.level = source["level"];
	        this.sample = source["sample"];
	        this.count = source["count"];
	        this.first = source["first"];
	        this.last = source["last"];
	        this.raw = source["raw"];
	    }
	}
	export class LogInsight {
	    key: string;
	    level: string;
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
	
	    static createFrom(source: any = {}) {
	        return new LogInsight(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.key = source["key"];
	        this.level = source["level"];
	        this.kind = source["kind"];
	        this.cat = source["cat"];
	        this.title = source["title"];
	        this.meaning = source["meaning"];
	        this.impact = source["impact"];
	        this.advice = source["advice"];
	        this.count = source["count"];
	        this.sample = source["sample"];
	        this.time = source["time"];
	        this.unit = source["unit"];
	        this.span = source["span"];
	        this.context = source["context"];
	    }
	}
	export class LogIssue {
	    key: string;
	    level: string;
	    category: string;
	    message: string;
	    sample: string;
	    count: number;
	    first: string;
	    last: string;
	    unit: string;
	    cause: string;
	    advice: string;
	
	    static createFrom(source: any = {}) {
	        return new LogIssue(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.key = source["key"];
	        this.level = source["level"];
	        this.category = source["category"];
	        this.message = source["message"];
	        this.sample = source["sample"];
	        this.count = source["count"];
	        this.first = source["first"];
	        this.last = source["last"];
	        this.unit = source["unit"];
	        this.cause = source["cause"];
	        this.advice = source["advice"];
	    }
	}
	export class LogResult {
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
	
	    static createFrom(source: any = {}) {
	        return new LogResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.source = source["source"];
	        this.hours = source["hours"];
	        this.scanned = source["scanned"];
	        this.entries = this.convertValues(source["entries"], LogEntry);
	        this.groups = this.convertValues(source["groups"], LogGroup);
	        this.issues = this.convertValues(source["issues"], LogIssue);
	        this.summary = source["summary"];
	        this.insights = this.convertValues(source["insights"], LogInsight);
	        this.counts = source["counts"];
	        this.total = source["total"];
	        this.message = source["message"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class NginxInfo {
	    installed: boolean;
	    active: boolean;
	    enabled: boolean;
	    version: string;
	    testOk: boolean;
	    testMsg: string;
	    configs: string[];
	    confPath: string;
	    prefix: string;
	    listening: string[];
	    errorTail: string;
	    siteCount: number;
	    message: string;
	
	    static createFrom(source: any = {}) {
	        return new NginxInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.installed = source["installed"];
	        this.active = source["active"];
	        this.enabled = source["enabled"];
	        this.version = source["version"];
	        this.testOk = source["testOk"];
	        this.testMsg = source["testMsg"];
	        this.configs = source["configs"];
	        this.confPath = source["confPath"];
	        this.prefix = source["prefix"];
	        this.listening = source["listening"];
	        this.errorTail = source["errorTail"];
	        this.siteCount = source["siteCount"];
	        this.message = source["message"];
	    }
	}
	export class NginxSaveResult {
	    testOk: boolean;
	    testMsg: string;
	    reloadMsg: string;
	    backup: string;
	
	    static createFrom(source: any = {}) {
	        return new NginxSaveResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.testOk = source["testOk"];
	        this.testMsg = source["testMsg"];
	        this.reloadMsg = source["reloadMsg"];
	        this.backup = source["backup"];
	    }
	}
	export class PortCheck {
	    port: number;
	    listening: boolean;
	    process: string;
	    firewalld: string[];
	    services: string[];
	    blockedBy: string[];
	    allowedBy: string[];
	    note: string;
	
	    static createFrom(source: any = {}) {
	        return new PortCheck(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.port = source["port"];
	        this.listening = source["listening"];
	        this.process = source["process"];
	        this.firewalld = source["firewalld"];
	        this.services = source["services"];
	        this.blockedBy = source["blockedBy"];
	        this.allowedBy = source["allowedBy"];
	        this.note = source["note"];
	    }
	}
	export class PrepareResult {
	    ok: boolean;
	    port: number;
	    session: string;
	    hint: string;
	    log: string;
	    pass: string;
	    method: string;
	
	    static createFrom(source: any = {}) {
	        return new PrepareResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.ok = source["ok"];
	        this.port = source["port"];
	        this.session = source["session"];
	        this.hint = source["hint"];
	        this.log = source["log"];
	        this.pass = source["pass"];
	        this.method = source["method"];
	    }
	}
	export class ProcInfo {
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
	
	    static createFrom(source: any = {}) {
	        return new ProcInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.pid = source["pid"];
	        this.ppid = source["ppid"];
	        this.user = source["user"];
	        this.cpu = source["cpu"];
	        this.mem = source["mem"];
	        this.rss = source["rss"];
	        this.state = source["state"];
	        this.etimes = source["etimes"];
	        this.kind = source["kind"];
	        this.name = source["name"];
	        this.cmd = source["cmd"];
	        this.exe = source["exe"];
	    }
	}
	export class ProcResult {
	    root: boolean;
	    items: ProcInfo[];
	    note: string;
	
	    static createFrom(source: any = {}) {
	        return new ProcResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.root = source["root"];
	        this.items = this.convertValues(source["items"], ProcInfo);
	        this.note = source["note"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class RouteEntry {
	    table: string;
	    dst: string;
	    via: string;
	    dev: string;
	    src: string;
	    proto: string;
	    scope: string;
	    kind: string;
	
	    static createFrom(source: any = {}) {
	        return new RouteEntry(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.table = source["table"];
	        this.dst = source["dst"];
	        this.via = source["via"];
	        this.dev = source["dev"];
	        this.src = source["src"];
	        this.proto = source["proto"];
	        this.scope = source["scope"];
	        this.kind = source["kind"];
	    }
	}
	export class RouteRule {
	    prio: string;
	    from: string;
	    to: string;
	    table: string;
	    mark: string;
	    raw: string;
	
	    static createFrom(source: any = {}) {
	        return new RouteRule(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.prio = source["prio"];
	        this.from = source["from"];
	        this.to = source["to"];
	        this.table = source["table"];
	        this.mark = source["mark"];
	        this.raw = source["raw"];
	    }
	}
	export class RouteTable {
	    name: string;
	    id: string;
	    routes: RouteEntry[];
	    kind: string;
	
	    static createFrom(source: any = {}) {
	        return new RouteTable(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.id = source["id"];
	        this.routes = this.convertValues(source["routes"], RouteEntry);
	        this.kind = source["kind"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class RouteInfo {
	    tables: RouteTable[];
	    rules: RouteRule[];
	    persisted: boolean;
	    hints: string[];
	    message: string;
	
	    static createFrom(source: any = {}) {
	        return new RouteInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.tables = this.convertValues(source["tables"], RouteTable);
	        this.rules = this.convertValues(source["rules"], RouteRule);
	        this.persisted = source["persisted"];
	        this.hints = source["hints"];
	        this.message = source["message"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	
	
	export class ServiceStatus {
	    name: string;
	    state: string;
	    version: string;
	
	    static createFrom(source: any = {}) {
	        return new ServiceStatus(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.state = source["state"];
	        this.version = source["version"];
	    }
	}
	export class UpdateInfo {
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
	
	    static createFrom(source: any = {}) {
	        return new UpdateInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.current = source["current"];
	        this.latest = source["latest"];
	        this.hasUpdate = source["hasUpdate"];
	        this.notes = source["notes"];
	        this.publishedAt = source["publishedAt"];
	        this.pageUrl = source["pageUrl"];
	        this.assetUrl = source["assetUrl"];
	        this.assetName = source["assetName"];
	        this.size = source["size"];
	        this.error = source["error"];
	    }
	}
	export class WindowBounds {
	    x: number;
	    y: number;
	    w: number;
	    h: number;
	
	    static createFrom(source: any = {}) {
	        return new WindowBounds(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.x = source["x"];
	        this.y = source["y"];
	        this.w = source["w"];
	        this.h = source["h"];
	    }
	}
	export class WindowHint {
	    w: number;
	    h: number;
	
	    static createFrom(source: any = {}) {
	        return new WindowHint(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.w = source["w"];
	        this.h = source["h"];
	    }
	}

}

export namespace sshx {
	
	export class FileEntry {
	    name: string;
	    path: string;
	    size: number;
	    mode: string;
	    isDir: boolean;
	    isLink: boolean;
	    modTime: number;
	
	    static createFrom(source: any = {}) {
	        return new FileEntry(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.path = source["path"];
	        this.size = source["size"];
	        this.mode = source["mode"];
	        this.isDir = source["isDir"];
	        this.isLink = source["isLink"];
	        this.modTime = source["modTime"];
	    }
	}
	export class ForwardInfo {
	    key: string;
	    rule: store.Forward;
	    listenAt: string;
	
	    static createFrom(source: any = {}) {
	        return new ForwardInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.key = source["key"];
	        this.rule = this.convertValues(source["rule"], store.Forward);
	        this.listenAt = source["listenAt"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}

}

export namespace store {
	
	export class Forward {
	    type: string;
	    listenHost: string;
	    listenPort: number;
	    destHost: string;
	    destPort: number;
	    enabled: boolean;
	
	    static createFrom(source: any = {}) {
	        return new Forward(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.type = source["type"];
	        this.listenHost = source["listenHost"];
	        this.listenPort = source["listenPort"];
	        this.destHost = source["destHost"];
	        this.destPort = source["destPort"];
	        this.enabled = source["enabled"];
	    }
	}
	export class SessionInput {
	    id: string;
	    kind: string;
	    name: string;
	    group: string;
	    host: string;
	    port: number;
	    user: string;
	    auth: string;
	    password: string;
	    keyPath: string;
	    keyPass: string;
	    color: string;
	    forwards: Forward[];
	    vncHost: string;
	    vncPort: number;
	    vncPass: string;
	    clearVncPass: boolean;
	    vncAuto: string;
	
	    static createFrom(source: any = {}) {
	        return new SessionInput(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.kind = source["kind"];
	        this.name = source["name"];
	        this.group = source["group"];
	        this.host = source["host"];
	        this.port = source["port"];
	        this.user = source["user"];
	        this.auth = source["auth"];
	        this.password = source["password"];
	        this.keyPath = source["keyPath"];
	        this.keyPass = source["keyPass"];
	        this.color = source["color"];
	        this.forwards = this.convertValues(source["forwards"], Forward);
	        this.vncHost = source["vncHost"];
	        this.vncPort = source["vncPort"];
	        this.vncPass = source["vncPass"];
	        this.clearVncPass = source["clearVncPass"];
	        this.vncAuto = source["vncAuto"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class SessionView {
	    id: string;
	    kind: string;
	    name: string;
	    group: string;
	    host: string;
	    port: number;
	    user: string;
	    auth: string;
	    keyPath: string;
	    color: string;
	    hasPassword: boolean;
	    hasKeyPass: boolean;
	    forwards: Forward[];
	    vncHost: string;
	    vncPort: number;
	    hasVncPass: boolean;
	    vncAuto: string;
	    createdAt: number;
	    updatedAt: number;
	
	    static createFrom(source: any = {}) {
	        return new SessionView(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.kind = source["kind"];
	        this.name = source["name"];
	        this.group = source["group"];
	        this.host = source["host"];
	        this.port = source["port"];
	        this.user = source["user"];
	        this.auth = source["auth"];
	        this.keyPath = source["keyPath"];
	        this.color = source["color"];
	        this.hasPassword = source["hasPassword"];
	        this.hasKeyPass = source["hasKeyPass"];
	        this.forwards = this.convertValues(source["forwards"], Forward);
	        this.vncHost = source["vncHost"];
	        this.vncPort = source["vncPort"];
	        this.hasVncPass = source["hasVncPass"];
	        this.vncAuto = source["vncAuto"];
	        this.createdAt = source["createdAt"];
	        this.updatedAt = source["updatedAt"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class Settings {
	    fontFamily: string;
	    fontSize: number;
	    fontWeight: number;
	    lineHeight: number;
	    theme: string;
	    scrollback: number;
	    copyOnSelect: boolean;
	    rightClickPaste: boolean;
	    cursorStyle: string;
	    cursorBlink: boolean;
	    padding: number;
	    confirmClose: boolean;
	    connectTimeout: number;
	    keepAlive: number;
	    disableHighlight: boolean;
	    disableEnglishInput: boolean;
	    disableLineNumbers: boolean;
	    disableRestoreTabs: boolean;
	    disableAutoDesktop: boolean;
	    disableUpdateCheck: boolean;
	    disableAutoColor: boolean;
	    aiEndpoint: string;
	    aiModel: string;
	    aiModels: string;
	    aiKey: string;
	    aiContextLines: number;
	    aiFileMode: string;
	
	    static createFrom(source: any = {}) {
	        return new Settings(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.fontFamily = source["fontFamily"];
	        this.fontSize = source["fontSize"];
	        this.fontWeight = source["fontWeight"];
	        this.lineHeight = source["lineHeight"];
	        this.theme = source["theme"];
	        this.scrollback = source["scrollback"];
	        this.copyOnSelect = source["copyOnSelect"];
	        this.rightClickPaste = source["rightClickPaste"];
	        this.cursorStyle = source["cursorStyle"];
	        this.cursorBlink = source["cursorBlink"];
	        this.padding = source["padding"];
	        this.confirmClose = source["confirmClose"];
	        this.connectTimeout = source["connectTimeout"];
	        this.keepAlive = source["keepAlive"];
	        this.disableHighlight = source["disableHighlight"];
	        this.disableEnglishInput = source["disableEnglishInput"];
	        this.disableLineNumbers = source["disableLineNumbers"];
	        this.disableRestoreTabs = source["disableRestoreTabs"];
	        this.disableAutoDesktop = source["disableAutoDesktop"];
	        this.disableUpdateCheck = source["disableUpdateCheck"];
	        this.disableAutoColor = source["disableAutoColor"];
	        this.aiEndpoint = source["aiEndpoint"];
	        this.aiModel = source["aiModel"];
	        this.aiModels = source["aiModels"];
	        this.aiKey = source["aiKey"];
	        this.aiContextLines = source["aiContextLines"];
	        this.aiFileMode = source["aiFileMode"];
	    }
	}

}

