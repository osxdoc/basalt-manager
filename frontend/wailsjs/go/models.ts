export namespace main {
	
	export class TuneVariant {
	    expertCache: number;
	    param?: string;
	    value?: string;
	    label?: string;
	    points: TunePoint[];
	    seconds: number;
	    scoreTps?: number;
	    error?: string;
	    noBudget?: boolean;
	    noVision?: boolean;
	    freeRamGib?: number;
	    ssdGib?: number;
	    ramTight?: boolean;
	
	    static createFrom(source: any = {}) {
	        return new TuneVariant(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.expertCache = source["expertCache"];
	        this.param = source["param"];
	        this.value = source["value"];
	        this.label = source["label"];
	        this.points = this.convertValues(source["points"], TunePoint);
	        this.seconds = source["seconds"];
	        this.scoreTps = source["scoreTps"];
	        this.error = source["error"];
	        this.noBudget = source["noBudget"];
	        this.noVision = source["noVision"];
	        this.freeRamGib = source["freeRamGib"];
	        this.ssdGib = source["ssdGib"];
	        this.ramTight = source["ramTight"];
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
	export class TunePoint {
	    promptTokens: number;
	    readTps: number;
	    writeTps: number;
	
	    static createFrom(source: any = {}) {
	        return new TunePoint(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.promptTokens = source["promptTokens"];
	        this.readTps = source["readTps"];
	        this.writeTps = source["writeTps"];
	    }
	}
	export class Measurement {
	    at: string;
	    version: string;
	    mode?: string;
	    maxContext: number;
	    slots: number;
	    vision: boolean;
	    expertCache: number;
	    poolWorkers?: number;
	    prefillCpuShare?: number;
	    adaptSwaps?: number;
	    points: TunePoint[];
	    variants: TuneVariant[];
	    ramShortGib?: number;
	    withVisionTps?: number;
	    withoutVisionTps?: number;
	
	    static createFrom(source: any = {}) {
	        return new Measurement(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.at = source["at"];
	        this.version = source["version"];
	        this.mode = source["mode"];
	        this.maxContext = source["maxContext"];
	        this.slots = source["slots"];
	        this.vision = source["vision"];
	        this.expertCache = source["expertCache"];
	        this.poolWorkers = source["poolWorkers"];
	        this.prefillCpuShare = source["prefillCpuShare"];
	        this.adaptSwaps = source["adaptSwaps"];
	        this.points = this.convertValues(source["points"], TunePoint);
	        this.variants = this.convertValues(source["variants"], TuneVariant);
	        this.ramShortGib = source["ramShortGib"];
	        this.withVisionTps = source["withVisionTps"];
	        this.withoutVisionTps = source["withoutVisionTps"];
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
	export class ConfigDiffEntry {
	    key: string;
	    flag: string;
	    scope: string;
	    basaltDefault: string;
	    effective: string;
	    source: string;
	    reason: string;
	
	    static createFrom(source: any = {}) {
	        return new ConfigDiffEntry(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.key = source["key"];
	        this.flag = source["flag"];
	        this.scope = source["scope"];
	        this.basaltDefault = source["basaltDefault"];
	        this.effective = source["effective"];
	        this.source = source["source"];
	        this.reason = source["reason"];
	    }
	}
	export class AutoInfo {
	    fileName: string;
	    maxContext: number;
	    slots: number;
	    vision: boolean;
	    speedMode: string;
	    learnProfile: boolean;
	    canVision: boolean;
	    canMultiSlot: boolean;
	    canSpeedMode: boolean;
	    canMaxSpeedMode: boolean;
	    canLearnProfile: boolean;
	    maxContextCap: number;
	    largerThanRam: boolean;
	    tightRam: boolean;
	    hasLearned: boolean;
	    contextHint?: string;
	    slotsHint?: string;
	    visionHint?: string;
	    speedHint?: string;
	    contextTip?: string;
	    slotsTip?: string;
	    visionTip?: string;
	    speedTip?: string;
	    planWarning?: string;
	    planChecking?: boolean;
	    warnings?: string[];
	    items: string[];
	    diff?: ConfigDiffEntry[];
	    startCommand?: string;
	    directCommand?: string;
	    error?: string;
	    measurement?: Measurement;
	    stale: boolean;
	
	    static createFrom(source: any = {}) {
	        return new AutoInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.fileName = source["fileName"];
	        this.maxContext = source["maxContext"];
	        this.slots = source["slots"];
	        this.vision = source["vision"];
	        this.speedMode = source["speedMode"];
	        this.learnProfile = source["learnProfile"];
	        this.canVision = source["canVision"];
	        this.canMultiSlot = source["canMultiSlot"];
	        this.canSpeedMode = source["canSpeedMode"];
	        this.canMaxSpeedMode = source["canMaxSpeedMode"];
	        this.canLearnProfile = source["canLearnProfile"];
	        this.maxContextCap = source["maxContextCap"];
	        this.largerThanRam = source["largerThanRam"];
	        this.tightRam = source["tightRam"];
	        this.hasLearned = source["hasLearned"];
	        this.contextHint = source["contextHint"];
	        this.slotsHint = source["slotsHint"];
	        this.visionHint = source["visionHint"];
	        this.speedHint = source["speedHint"];
	        this.contextTip = source["contextTip"];
	        this.slotsTip = source["slotsTip"];
	        this.visionTip = source["visionTip"];
	        this.speedTip = source["speedTip"];
	        this.planWarning = source["planWarning"];
	        this.planChecking = source["planChecking"];
	        this.warnings = source["warnings"];
	        this.items = source["items"];
	        this.diff = this.convertValues(source["diff"], ConfigDiffEntry);
	        this.startCommand = source["startCommand"];
	        this.directCommand = source["directCommand"];
	        this.error = source["error"];
	        this.measurement = this.convertValues(source["measurement"], Measurement);
	        this.stale = source["stale"];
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
	export class BackgroundApp {
	    id: string;
	    name: string;
	    gpuMib: number;
	    ramMib: number;
	    processes: number;
	    end: boolean;
	    note?: string;
	
	    static createFrom(source: any = {}) {
	        return new BackgroundApp(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.name = source["name"];
	        this.gpuMib = source["gpuMib"];
	        this.ramMib = source["ramMib"];
	        this.processes = source["processes"];
	        this.end = source["end"];
	        this.note = source["note"];
	    }
	}
	export class BenchOptions {
	    tests: string;
	    prefillDepths: string;
	    reps: number;
	    seed: string;
	    community: boolean;
	    submitter: string;
	    notes?: string;
	    communityDir: string;
	
	    static createFrom(source: any = {}) {
	        return new BenchOptions(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.tests = source["tests"];
	        this.prefillDepths = source["prefillDepths"];
	        this.reps = source["reps"];
	        this.seed = source["seed"];
	        this.community = source["community"];
	        this.submitter = source["submitter"];
	        this.notes = source["notes"];
	        this.communityDir = source["communityDir"];
	    }
	}
	export class CatalogItem {
	    id: string;
	    name: string;
	    type: string;
	    maxContext: number;
	    ctxLabel: string;
	    input: string[];
	    maxGpus: number;
	    expertsInRam: boolean;
	    pack: string;
	    packs?: string[];
	    repoId: string;
	    guide: string;
	    sizeGb: number;
	    sizeLabel: string;
	    defaultFile: string;
	    versionCount: number;
	    note: string;
	    fitText: string;
	    fitLevel: string;
	    installed: boolean;
	
	    static createFrom(source: any = {}) {
	        return new CatalogItem(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.name = source["name"];
	        this.type = source["type"];
	        this.maxContext = source["maxContext"];
	        this.ctxLabel = source["ctxLabel"];
	        this.input = source["input"];
	        this.maxGpus = source["maxGpus"];
	        this.expertsInRam = source["expertsInRam"];
	        this.pack = source["pack"];
	        this.packs = source["packs"];
	        this.repoId = source["repoId"];
	        this.guide = source["guide"];
	        this.sizeGb = source["sizeGb"];
	        this.sizeLabel = source["sizeLabel"];
	        this.defaultFile = source["defaultFile"];
	        this.versionCount = source["versionCount"];
	        this.note = source["note"];
	        this.fitText = source["fitText"];
	        this.fitLevel = source["fitLevel"];
	        this.installed = source["installed"];
	    }
	}
	export class ContextLimitInfo {
	    starts: number;
	    fits: number;
	
	    static createFrom(source: any = {}) {
	        return new ContextLimitInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.starts = source["starts"];
	        this.fits = source["fits"];
	    }
	}
	export class ModelPlanSummary {
	    verdict: string;
	    why?: string;
	    vramExperts: number;
	    vramExpertsFull?: number;
	    totalExperts: number;
	    expertTotalBytes?: number;
	    vramShare: number;
	    hostExperts: number;
	    cardUsedMib: number;
	    cardTotalMib: number;
	    hostTotalGib: number;
	    hostAvailableGib?: number;
	    largestContext?: Record<string, ContextLimitInfo>;
	
	    static createFrom(source: any = {}) {
	        return new ModelPlanSummary(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.verdict = source["verdict"];
	        this.why = source["why"];
	        this.vramExperts = source["vramExperts"];
	        this.vramExpertsFull = source["vramExpertsFull"];
	        this.totalExperts = source["totalExperts"];
	        this.expertTotalBytes = source["expertTotalBytes"];
	        this.vramShare = source["vramShare"];
	        this.hostExperts = source["hostExperts"];
	        this.cardUsedMib = source["cardUsedMib"];
	        this.cardTotalMib = source["cardTotalMib"];
	        this.hostTotalGib = source["hostTotalGib"];
	        this.hostAvailableGib = source["hostAvailableGib"];
	        this.largestContext = this.convertValues(source["largestContext"], ContextLimitInfo, true);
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
	export class LocalModel {
	    path: string;
	    fileName: string;
	    alias: string;
	    sizeGb: number;
	    partsCount?: number;
	    arch: string;
	    modelName: string;
	    specDefault: number;
	    dense?: boolean;
	    drafterTooBig?: boolean;
	    supportedKv?: string[];
	    defaultKv?: string;
	    supportsPle: boolean;
	    supportsDrafterChoice: boolean;
	    supportsVision: boolean;
	    supportsMultiSlot: boolean;
	    supportsNvfp4Kv: boolean;
	    supportsAdaptive: boolean;
	    supportsProfileSave: boolean;
	    supportsRelaxedDraft: boolean;
	    supportsLossyRouting: boolean;
	    maxContextCap: number;
	    planSummary?: ModelPlanSummary;
	    planRaw?: Record<string, any>;
	
	    static createFrom(source: any = {}) {
	        return new LocalModel(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.path = source["path"];
	        this.fileName = source["fileName"];
	        this.alias = source["alias"];
	        this.sizeGb = source["sizeGb"];
	        this.partsCount = source["partsCount"];
	        this.arch = source["arch"];
	        this.modelName = source["modelName"];
	        this.specDefault = source["specDefault"];
	        this.dense = source["dense"];
	        this.drafterTooBig = source["drafterTooBig"];
	        this.supportedKv = source["supportedKv"];
	        this.defaultKv = source["defaultKv"];
	        this.supportsPle = source["supportsPle"];
	        this.supportsDrafterChoice = source["supportsDrafterChoice"];
	        this.supportsVision = source["supportsVision"];
	        this.supportsMultiSlot = source["supportsMultiSlot"];
	        this.supportsNvfp4Kv = source["supportsNvfp4Kv"];
	        this.supportsAdaptive = source["supportsAdaptive"];
	        this.supportsProfileSave = source["supportsProfileSave"];
	        this.supportsRelaxedDraft = source["supportsRelaxedDraft"];
	        this.supportsLossyRouting = source["supportsLossyRouting"];
	        this.maxContextCap = source["maxContextCap"];
	        this.planSummary = this.convertValues(source["planSummary"], ModelPlanSummary);
	        this.planRaw = source["planRaw"];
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
	export class CatalogRefreshResult {
	    catalog: CatalogItem[];
	    localModels: LocalModel[];
	    online: boolean;
	    error?: string;
	
	    static createFrom(source: any = {}) {
	        return new CatalogRefreshResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.catalog = this.convertValues(source["catalog"], CatalogItem);
	        this.localModels = this.convertValues(source["localModels"], LocalModel);
	        this.online = source["online"];
	        this.error = source["error"];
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
	
	export class ConfigPreview {
	    json: string;
	    cliArgs: string[];
	    executable: string;
	    startCommand: string;
	    directCommand: string;
	    diff: ConfigDiffEntry[];
	
	    static createFrom(source: any = {}) {
	        return new ConfigPreview(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.json = source["json"];
	        this.cliArgs = source["cliArgs"];
	        this.executable = source["executable"];
	        this.startCommand = source["startCommand"];
	        this.directCommand = source["directCommand"];
	        this.diff = this.convertValues(source["diff"], ConfigDiffEntry);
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
	export class ConfigProfileSummary {
	    name: string;
	    path: string;
	    isDefault: boolean;
	    modelCount: number;
	    updatedAt: string;
	
	    static createFrom(source: any = {}) {
	        return new ConfigProfileSummary(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.path = source["path"];
	        this.isDefault = source["isDefault"];
	        this.modelCount = source["modelCount"];
	        this.updatedAt = source["updatedAt"];
	    }
	}
	
	export class EndAppsResult {
	    ended: string[];
	    failed: string[];
	    gpuFreedMib: number;
	    ramFreedGb: number;
	
	    static createFrom(source: any = {}) {
	        return new EndAppsResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.ended = source["ended"];
	        this.failed = source["failed"];
	        this.gpuFreedMib = source["gpuFreedMib"];
	        this.ramFreedGb = source["ramFreedGb"];
	    }
	}
	export class GPUInfo {
	    name: string;
	    freeMib: number;
	    totalMib: number;
	    usedMib: number;
	    tempC: number;
	    powerW: string;
	    utilPct: number;
	    hasNvidia: boolean;
	
	    static createFrom(source: any = {}) {
	        return new GPUInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.freeMib = source["freeMib"];
	        this.totalMib = source["totalMib"];
	        this.usedMib = source["usedMib"];
	        this.tempC = source["tempC"];
	        this.powerW = source["powerW"];
	        this.utilPct = source["utilPct"];
	        this.hasNvidia = source["hasNvidia"];
	    }
	}
	export class HFFile {
	    path: string;
	    fileName: string;
	    sizeBytes: number;
	    sizeLabel: string;
	    partNum?: number;
	    partsCount?: number;
	    groupSizeBytes?: number;
	    groupSizeLabel?: string;
	    installed: boolean;
	
	    static createFrom(source: any = {}) {
	        return new HFFile(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.path = source["path"];
	        this.fileName = source["fileName"];
	        this.sizeBytes = source["sizeBytes"];
	        this.sizeLabel = source["sizeLabel"];
	        this.partNum = source["partNum"];
	        this.partsCount = source["partsCount"];
	        this.groupSizeBytes = source["groupSizeBytes"];
	        this.groupSizeLabel = source["groupSizeLabel"];
	        this.installed = source["installed"];
	    }
	}
	export class HFRepoSummary {
	    repoId: string;
	    author: string;
	    name: string;
	    downloads: number;
	    likes: number;
	    lastModified: string;
	    basaltCount: number;
	    versionCount: number;
	    minSizeBytes?: number;
	    maxSizeBytes?: number;
	    sizeLabel?: string;
	    url: string;
	
	    static createFrom(source: any = {}) {
	        return new HFRepoSummary(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.repoId = source["repoId"];
	        this.author = source["author"];
	        this.name = source["name"];
	        this.downloads = source["downloads"];
	        this.likes = source["likes"];
	        this.lastModified = source["lastModified"];
	        this.basaltCount = source["basaltCount"];
	        this.versionCount = source["versionCount"];
	        this.minSizeBytes = source["minSizeBytes"];
	        this.maxSizeBytes = source["maxSizeBytes"];
	        this.sizeLabel = source["sizeLabel"];
	        this.url = source["url"];
	    }
	}
	export class HardwareInfo {
	    gpu: GPUInfo;
	    gpus?: GPUInfo[];
	    ramFreeGb: number;
	    ramTotalGb: number;
	    ramUsedGb: number;
	    cpuCores?: number;
	    cpuLogical?: number;
	
	    static createFrom(source: any = {}) {
	        return new HardwareInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.gpu = this.convertValues(source["gpu"], GPUInfo);
	        this.gpus = this.convertValues(source["gpus"], GPUInfo);
	        this.ramFreeGb = source["ramFreeGb"];
	        this.ramTotalGb = source["ramTotalGb"];
	        this.ramUsedGb = source["ramUsedGb"];
	        this.cpuCores = source["cpuCores"];
	        this.cpuLogical = source["cpuLogical"];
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
	export class ServerTelemetry {
	    running: boolean;
	    port: number;
	    webPort?: number;
	    apiKey: string;
	    healthState: string;
	    activeModel: string;
	    loadedModels?: string[];
	    loadPercent: number;
	    tokensPerS: number;
	    phase: string;
	    promptTokens: number;
	    maxContext: number;
	
	    static createFrom(source: any = {}) {
	        return new ServerTelemetry(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.running = source["running"];
	        this.port = source["port"];
	        this.webPort = source["webPort"];
	        this.apiKey = source["apiKey"];
	        this.healthState = source["healthState"];
	        this.activeModel = source["activeModel"];
	        this.loadedModels = source["loadedModels"];
	        this.loadPercent = source["loadPercent"];
	        this.tokensPerS = source["tokensPerS"];
	        this.phase = source["phase"];
	        this.promptTokens = source["promptTokens"];
	        this.maxContext = source["maxContext"];
	    }
	}
	export class ModelOverride {
	    alias?: string;
	    maxContext?: number;
	    kv?: string;
	    slots?: number;
	    vision?: string;
	    ple?: string;
	    drafter?: string;
	    spec?: string;
	    gpu?: string;
	    gpuMode?: string;
	    gpuShare?: string;
	    stallSeconds?: string;
	    idleUnload?: number;
	    temperature?: string;
	    reasoningEffort?: string;
	    speedMode?: string;
	    learnProfile?: boolean;
	
	    static createFrom(source: any = {}) {
	        return new ModelOverride(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.alias = source["alias"];
	        this.maxContext = source["maxContext"];
	        this.kv = source["kv"];
	        this.slots = source["slots"];
	        this.vision = source["vision"];
	        this.ple = source["ple"];
	        this.drafter = source["drafter"];
	        this.spec = source["spec"];
	        this.gpu = source["gpu"];
	        this.gpuMode = source["gpuMode"];
	        this.gpuShare = source["gpuShare"];
	        this.stallSeconds = source["stallSeconds"];
	        this.idleUnload = source["idleUnload"];
	        this.temperature = source["temperature"];
	        this.reasoningEffort = source["reasoningEffort"];
	        this.speedMode = source["speedMode"];
	        this.learnProfile = source["learnProfile"];
	    }
	}
	export class ServerConfigForm {
	    selectedModelPaths: string[];
	    preset: string;
	    pins?: string[];
	    maxContext: number;
	    kv: string;
	    slots: number;
	    vision: string;
	    ple: string;
	    drafter: string;
	    vramReserveMib: number;
	    ramReserveMib: number;
	    cacheRamMib: number;
	    cacheDiskMib: number;
	    port: number;
	    idleUnload: number;
	    apiKey: string;
	    extraFlags: string;
	    lan: boolean;
	    openBrowser: boolean;
	    lazy: boolean;
	    vramElastic: boolean;
	    debug: boolean;
	    gpu?: string;
	    gpuMode?: string;
	    gpuShare?: string;
	    peerReserveMib?: string;
	    peerExclusive?: boolean;
	    peerAdaptSwaps?: string;
	    noPromptSplit?: boolean;
	    poolWorkers?: string;
	    poolAffinity?: string;
	    reasoningEffort?: string;
	    terse?: boolean;
	    reasoningBudgetTokens?: string;
	    reasoningWrapUp?: string;
	    thinkingLoopTokens?: string;
	    thinkingMaxCodeblocks?: string;
	    thinkingTemperature?: string;
	    answerRoom?: string;
	    scriptFilter?: string;
	    forceCallOnReopen?: boolean;
	    grammar?: string;
	    gbnfGrammar?: string;
	    moreSamplers?: string;
	    temperature?: string;
	    topP?: string;
	    topK?: string;
	    minP?: string;
	    presencePenalty?: string;
	    frequencyPenalty?: string;
	    repetitionPenalty?: string;
	    penaltyLastN?: string;
	    seed?: string;
	    tfs?: string;
	    typical?: string;
	    topA?: string;
	    xtcThreshold?: string;
	    xtcProbability?: string;
	    dynatempMin?: string;
	    dynatempMax?: string;
	    dynatempExponent?: string;
	    smoothingFactor?: string;
	    smoothingCurve?: string;
	    kvPool?: string;
	    kvResident?: string;
	    kvDisk?: string;
	    ropeScaling?: string;
	    ropeScale?: string;
	    ropeFreqBase?: string;
	    ropeFreqScale?: string;
	    yarnOrigCtx?: string;
	    yarnExtFactor?: string;
	    yarnAttnFactor?: string;
	    yarnBetaFast?: string;
	    yarnBetaSlow?: string;
	    expertMode?: string;
	    residentBudgetGib?: string;
	    expertCache?: string;
	    vramSegmentMib?: string;
	    expertProfile?: string;
	    expertProfileSave?: string;
	    expertProfileSaveEvery?: string;
	    sharedExpertArena?: string;
	    pleRowCache?: string;
	    pleInflight?: string;
	    adaptEvery?: string;
	    adaptSwaps?: string;
	    adaptDecay?: string;
	    prefill?: string;
	    prefillCpuShare?: string;
	    shortRead?: string;
	    noPromptSkip?: boolean;
	    spec?: string;
	    suffixDraft?: string;
	    mtpMaxT?: string;
	    mtpWindow?: string;
	    dmtpWeights?: string;
	    draftExperts?: string;
	    draftVocab?: string;
	    relaxedDrafting?: string;
	    routeTailSkip?: string;
	    routePrior?: string;
	    convIdleSeconds?: string;
	    convCacheEviction?: string;
	    convCacheParkMode?: string;
	    convCachePageLock?: string;
	    convCacheSlots?: string;
	    convCacheMinFreeMib?: string;
	    convCacheMinTokens?: string;
	    convCachePrefaultMib?: string;
	    convCacheDiskQueueMib?: string;
	    convCacheDiskMinTokens?: string;
	    convCacheDir?: string;
	    promptCache?: string;
	    checkpointPoolMib?: string;
	    promptCacheEvery?: string;
	    lateEditCheckpoint?: boolean;
	    promptCacheRoot?: string;
	    turnToken?: string;
	    tailRoleToken?: string;
	    visionExe?: string;
	    mediaCache?: boolean;
	    visionCacheMib?: string;
	    videoMaxTokens?: string;
	    imageUrlHosts?: string;
	    imageDirs?: string;
	    imageRemoteOnly?: boolean;
	    healthLoading?: string;
	    fitMaxTokens?: boolean;
	    poolSpread?: boolean;
	    maxLoadedModels?: string;
	    maxQueue?: string;
	    queueTimeout?: string;
	    webHost?: string;
	    webPort?: string;
	    apiKeyFile?: string;
	    allowedHosts?: string;
	    corsOrigins?: string;
	    sessionHeaders?: string;
	    maxPayloadMib?: string;
	    minFreeVramMib?: string;
	    stallSeconds?: string;
	    requestLines?: boolean;
	    logColors?: string;
	    idleSleep?: string;
	    modelCacheMib?: string;
	    totalsFile?: string;
	    totalsReset?: boolean;
	    costIn?: string;
	    costOut?: string;
	    costCacheWrite?: string;
	    costCacheHit?: string;
	    adapter?: string;
	    adapterScale?: string;
	    adapterLayers?: string;
	    adapterMode?: string;
	    adapterDecodeOnly?: boolean;
	    gapWarnings?: string;
	    traceRing?: string;
	    traceDir?: string;
	    traceGapMs?: string;
	    decodeTiming?: boolean;
	    profile?: boolean;
	    waitStats?: boolean;
	    reproducible?: boolean;
	    draftLog?: string;
	    modelOverrides?: Record<string, ModelOverride>;
	
	    static createFrom(source: any = {}) {
	        return new ServerConfigForm(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.selectedModelPaths = source["selectedModelPaths"];
	        this.preset = source["preset"];
	        this.pins = source["pins"];
	        this.maxContext = source["maxContext"];
	        this.kv = source["kv"];
	        this.slots = source["slots"];
	        this.vision = source["vision"];
	        this.ple = source["ple"];
	        this.drafter = source["drafter"];
	        this.vramReserveMib = source["vramReserveMib"];
	        this.ramReserveMib = source["ramReserveMib"];
	        this.cacheRamMib = source["cacheRamMib"];
	        this.cacheDiskMib = source["cacheDiskMib"];
	        this.port = source["port"];
	        this.idleUnload = source["idleUnload"];
	        this.apiKey = source["apiKey"];
	        this.extraFlags = source["extraFlags"];
	        this.lan = source["lan"];
	        this.openBrowser = source["openBrowser"];
	        this.lazy = source["lazy"];
	        this.vramElastic = source["vramElastic"];
	        this.debug = source["debug"];
	        this.gpu = source["gpu"];
	        this.gpuMode = source["gpuMode"];
	        this.gpuShare = source["gpuShare"];
	        this.peerReserveMib = source["peerReserveMib"];
	        this.peerExclusive = source["peerExclusive"];
	        this.peerAdaptSwaps = source["peerAdaptSwaps"];
	        this.noPromptSplit = source["noPromptSplit"];
	        this.poolWorkers = source["poolWorkers"];
	        this.poolAffinity = source["poolAffinity"];
	        this.reasoningEffort = source["reasoningEffort"];
	        this.terse = source["terse"];
	        this.reasoningBudgetTokens = source["reasoningBudgetTokens"];
	        this.reasoningWrapUp = source["reasoningWrapUp"];
	        this.thinkingLoopTokens = source["thinkingLoopTokens"];
	        this.thinkingMaxCodeblocks = source["thinkingMaxCodeblocks"];
	        this.thinkingTemperature = source["thinkingTemperature"];
	        this.answerRoom = source["answerRoom"];
	        this.scriptFilter = source["scriptFilter"];
	        this.forceCallOnReopen = source["forceCallOnReopen"];
	        this.grammar = source["grammar"];
	        this.gbnfGrammar = source["gbnfGrammar"];
	        this.moreSamplers = source["moreSamplers"];
	        this.temperature = source["temperature"];
	        this.topP = source["topP"];
	        this.topK = source["topK"];
	        this.minP = source["minP"];
	        this.presencePenalty = source["presencePenalty"];
	        this.frequencyPenalty = source["frequencyPenalty"];
	        this.repetitionPenalty = source["repetitionPenalty"];
	        this.penaltyLastN = source["penaltyLastN"];
	        this.seed = source["seed"];
	        this.tfs = source["tfs"];
	        this.typical = source["typical"];
	        this.topA = source["topA"];
	        this.xtcThreshold = source["xtcThreshold"];
	        this.xtcProbability = source["xtcProbability"];
	        this.dynatempMin = source["dynatempMin"];
	        this.dynatempMax = source["dynatempMax"];
	        this.dynatempExponent = source["dynatempExponent"];
	        this.smoothingFactor = source["smoothingFactor"];
	        this.smoothingCurve = source["smoothingCurve"];
	        this.kvPool = source["kvPool"];
	        this.kvResident = source["kvResident"];
	        this.kvDisk = source["kvDisk"];
	        this.ropeScaling = source["ropeScaling"];
	        this.ropeScale = source["ropeScale"];
	        this.ropeFreqBase = source["ropeFreqBase"];
	        this.ropeFreqScale = source["ropeFreqScale"];
	        this.yarnOrigCtx = source["yarnOrigCtx"];
	        this.yarnExtFactor = source["yarnExtFactor"];
	        this.yarnAttnFactor = source["yarnAttnFactor"];
	        this.yarnBetaFast = source["yarnBetaFast"];
	        this.yarnBetaSlow = source["yarnBetaSlow"];
	        this.expertMode = source["expertMode"];
	        this.residentBudgetGib = source["residentBudgetGib"];
	        this.expertCache = source["expertCache"];
	        this.vramSegmentMib = source["vramSegmentMib"];
	        this.expertProfile = source["expertProfile"];
	        this.expertProfileSave = source["expertProfileSave"];
	        this.expertProfileSaveEvery = source["expertProfileSaveEvery"];
	        this.sharedExpertArena = source["sharedExpertArena"];
	        this.pleRowCache = source["pleRowCache"];
	        this.pleInflight = source["pleInflight"];
	        this.adaptEvery = source["adaptEvery"];
	        this.adaptSwaps = source["adaptSwaps"];
	        this.adaptDecay = source["adaptDecay"];
	        this.prefill = source["prefill"];
	        this.prefillCpuShare = source["prefillCpuShare"];
	        this.shortRead = source["shortRead"];
	        this.noPromptSkip = source["noPromptSkip"];
	        this.spec = source["spec"];
	        this.suffixDraft = source["suffixDraft"];
	        this.mtpMaxT = source["mtpMaxT"];
	        this.mtpWindow = source["mtpWindow"];
	        this.dmtpWeights = source["dmtpWeights"];
	        this.draftExperts = source["draftExperts"];
	        this.draftVocab = source["draftVocab"];
	        this.relaxedDrafting = source["relaxedDrafting"];
	        this.routeTailSkip = source["routeTailSkip"];
	        this.routePrior = source["routePrior"];
	        this.convIdleSeconds = source["convIdleSeconds"];
	        this.convCacheEviction = source["convCacheEviction"];
	        this.convCacheParkMode = source["convCacheParkMode"];
	        this.convCachePageLock = source["convCachePageLock"];
	        this.convCacheSlots = source["convCacheSlots"];
	        this.convCacheMinFreeMib = source["convCacheMinFreeMib"];
	        this.convCacheMinTokens = source["convCacheMinTokens"];
	        this.convCachePrefaultMib = source["convCachePrefaultMib"];
	        this.convCacheDiskQueueMib = source["convCacheDiskQueueMib"];
	        this.convCacheDiskMinTokens = source["convCacheDiskMinTokens"];
	        this.convCacheDir = source["convCacheDir"];
	        this.promptCache = source["promptCache"];
	        this.checkpointPoolMib = source["checkpointPoolMib"];
	        this.promptCacheEvery = source["promptCacheEvery"];
	        this.lateEditCheckpoint = source["lateEditCheckpoint"];
	        this.promptCacheRoot = source["promptCacheRoot"];
	        this.turnToken = source["turnToken"];
	        this.tailRoleToken = source["tailRoleToken"];
	        this.visionExe = source["visionExe"];
	        this.mediaCache = source["mediaCache"];
	        this.visionCacheMib = source["visionCacheMib"];
	        this.videoMaxTokens = source["videoMaxTokens"];
	        this.imageUrlHosts = source["imageUrlHosts"];
	        this.imageDirs = source["imageDirs"];
	        this.imageRemoteOnly = source["imageRemoteOnly"];
	        this.healthLoading = source["healthLoading"];
	        this.fitMaxTokens = source["fitMaxTokens"];
	        this.poolSpread = source["poolSpread"];
	        this.maxLoadedModels = source["maxLoadedModels"];
	        this.maxQueue = source["maxQueue"];
	        this.queueTimeout = source["queueTimeout"];
	        this.webHost = source["webHost"];
	        this.webPort = source["webPort"];
	        this.apiKeyFile = source["apiKeyFile"];
	        this.allowedHosts = source["allowedHosts"];
	        this.corsOrigins = source["corsOrigins"];
	        this.sessionHeaders = source["sessionHeaders"];
	        this.maxPayloadMib = source["maxPayloadMib"];
	        this.minFreeVramMib = source["minFreeVramMib"];
	        this.stallSeconds = source["stallSeconds"];
	        this.requestLines = source["requestLines"];
	        this.logColors = source["logColors"];
	        this.idleSleep = source["idleSleep"];
	        this.modelCacheMib = source["modelCacheMib"];
	        this.totalsFile = source["totalsFile"];
	        this.totalsReset = source["totalsReset"];
	        this.costIn = source["costIn"];
	        this.costOut = source["costOut"];
	        this.costCacheWrite = source["costCacheWrite"];
	        this.costCacheHit = source["costCacheHit"];
	        this.adapter = source["adapter"];
	        this.adapterScale = source["adapterScale"];
	        this.adapterLayers = source["adapterLayers"];
	        this.adapterMode = source["adapterMode"];
	        this.adapterDecodeOnly = source["adapterDecodeOnly"];
	        this.gapWarnings = source["gapWarnings"];
	        this.traceRing = source["traceRing"];
	        this.traceDir = source["traceDir"];
	        this.traceGapMs = source["traceGapMs"];
	        this.decodeTiming = source["decodeTiming"];
	        this.profile = source["profile"];
	        this.waitStats = source["waitStats"];
	        this.reproducible = source["reproducible"];
	        this.draftLog = source["draftLog"];
	        this.modelOverrides = this.convertValues(source["modelOverrides"], ModelOverride, true);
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
	export class InitialBundle {
	    appVersion: string;
	    basaltDir: string;
	    modelsDir: string;
	    installedVersion: string;
	    hasBasalt: boolean;
	    hasProbe: boolean;
	    hasUvLock: boolean;
	    webuiProxyPort: number;
	    savedForm?: ServerConfigForm;
	    profiles: ConfigProfileSummary[];
	    probeOverrides: Record<string, any>;
	    hardware: HardwareInfo;
	    server: ServerTelemetry;
	    localModels: LocalModel[];
	    catalog: CatalogItem[];
	
	    static createFrom(source: any = {}) {
	        return new InitialBundle(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.appVersion = source["appVersion"];
	        this.basaltDir = source["basaltDir"];
	        this.modelsDir = source["modelsDir"];
	        this.installedVersion = source["installedVersion"];
	        this.hasBasalt = source["hasBasalt"];
	        this.hasProbe = source["hasProbe"];
	        this.hasUvLock = source["hasUvLock"];
	        this.webuiProxyPort = source["webuiProxyPort"];
	        this.savedForm = this.convertValues(source["savedForm"], ServerConfigForm);
	        this.profiles = this.convertValues(source["profiles"], ConfigProfileSummary);
	        this.probeOverrides = source["probeOverrides"];
	        this.hardware = this.convertValues(source["hardware"], HardwareInfo);
	        this.server = this.convertValues(source["server"], ServerTelemetry);
	        this.localModels = this.convertValues(source["localModels"], LocalModel);
	        this.catalog = this.convertValues(source["catalog"], CatalogItem);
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
	
	export class ReleaseAsset {
	    name: string;
	    size: number;
	    browser_download_url: string;
	
	    static createFrom(source: any = {}) {
	        return new ReleaseAsset(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.size = source["size"];
	        this.browser_download_url = source["browser_download_url"];
	    }
	}
	export class ManagerReleaseInfo {
	    tagName: string;
	    name: string;
	    body: string;
	    publishedAt: string;
	    htmlUrl: string;
	    exeAsset?: ReleaseAsset;
	    checksumsAsset?: ReleaseAsset;
	    installedVersion: string;
	    isNewer: boolean;
	    error?: string;
	
	    static createFrom(source: any = {}) {
	        return new ManagerReleaseInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.tagName = source["tagName"];
	        this.name = source["name"];
	        this.body = source["body"];
	        this.publishedAt = source["publishedAt"];
	        this.htmlUrl = source["htmlUrl"];
	        this.exeAsset = this.convertValues(source["exeAsset"], ReleaseAsset);
	        this.checksumsAsset = this.convertValues(source["checksumsAsset"], ReleaseAsset);
	        this.installedVersion = source["installedVersion"];
	        this.isNewer = source["isNewer"];
	        this.error = source["error"];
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
	
	
	
	export class PreflightItem {
	    level: string;
	    title: string;
	    detail: string;
	
	    static createFrom(source: any = {}) {
	        return new PreflightItem(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.level = source["level"];
	        this.title = source["title"];
	        this.detail = source["detail"];
	    }
	}
	export class PreflightReport {
	    hasErrors: boolean;
	    items: PreflightItem[];
	
	    static createFrom(source: any = {}) {
	        return new PreflightReport(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.hasErrors = source["hasErrors"];
	        this.items = this.convertValues(source["items"], PreflightItem);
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
	
	export class ReleaseInfo {
	    tagName: string;
	    name: string;
	    body: string;
	    publishedAt: string;
	    htmlUrl: string;
	    asset?: ReleaseAsset;
	    manifestAsset?: ReleaseAsset;
	    installedVersion: string;
	    isNewer: boolean;
	    error?: string;
	
	    static createFrom(source: any = {}) {
	        return new ReleaseInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.tagName = source["tagName"];
	        this.name = source["name"];
	        this.body = source["body"];
	        this.publishedAt = source["publishedAt"];
	        this.htmlUrl = source["htmlUrl"];
	        this.asset = this.convertValues(source["asset"], ReleaseAsset);
	        this.manifestAsset = this.convertValues(source["manifestAsset"], ReleaseAsset);
	        this.installedVersion = source["installedVersion"];
	        this.isNewer = source["isNewer"];
	        this.error = source["error"];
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
	
	
	export class SetupIssue {
	    id: string;
	    title: string;
	    detail: string;
	    action: string;
	    link: string;
	
	    static createFrom(source: any = {}) {
	        return new SetupIssue(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.title = source["title"];
	        this.detail = source["detail"];
	        this.action = source["action"];
	        this.link = source["link"];
	    }
	}
	

}

