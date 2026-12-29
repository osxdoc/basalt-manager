import "./style.css";
import { ADVANCED_SECTIONS, DEFAULT_ADVANCED_FORM, isAdvancedFieldModified } from "./optionsSchema.js";
import {
  CancelDownload, CancelTune, CheckForManagerUpdates, CheckForUpdates, ChooseBasaltDir, ChooseModelsDir, DeleteModel, DownloadModel, EndBackgroundApps, FetchHFFiles, GetAutoInfo, GetBackgroundApps,
  GetInitialBundle, OpenBasaltBinDir, OpenExternalURL, OpenModelsDir, PreviewConfig, RefreshCatalog, ReloadLocalModels, ResetModelTuning, RunPipRequirements, CheckSetup, SaveFormState,
  SearchHFBasaltModels, SetMonitorPort, StartBasaltUpdate, StartManagerUpdate, StartServer, StartTuneMode, StopServer,
} from "../wailsjs/go/main/App";
import { keptLogs, lang, switchLanguage, tr } from "./lang.js";
import { fieldPaused, fieldReduced, paintField, pauseField, setField, TIERS } from "./field.js";
import { EventsOn } from "../wailsjs/runtime/runtime";

// One screen: pick a model, start it, connect to it. Everything else is worked
// out by the backend (autoconfig.go) and only shown on request.

// ------------------------------------------------------------------ State
const state = {
  view: "model", // model | add | settings | live
  liveTab: "dashboard",
  ready: false,
  hasBasalt: true,
  setup: [],
  settingUp: false,
  selected: "", // path of the chosen model
  running: "", // path of the model the server was started with
  lastStarted: "",
  stopping: false,
  starting: false,
  dirty: false, // a choice changed while the model runs
  failure: null,
  auto: {}, // path -> AutoInfo
  logOpen: false,
  logs: [],
  copied: "",
  showKey: false,
  activity: null, // the engine's event stream, about one message a second
  lastSpeed: 0, // writing, tokens per second
  lastRead: 0, // reading, from the engine's summary of a request
  lanAddress: "", // as the engine prints it when it listens on the home network
  server: { running: false, port: 8080, healthState: "offline", loadPercent: 0, tokensPerS: 0, apiKey: "" },
  endingApps: false,
  tune: null,
  tuneDone: "", // file name of the model whose test run just finished
  models: [],
  catalog: [],
  addTab: "catalog", // catalog | hf
  hfQuery: "",
  hfSort: "downloads", // downloads | lastModified
  hfResults: [],
  hfLoaded: false,
  hfLoading: false,
  hfError: "",
  hfOpenRepo: "",
  hfDirectRepo: "",
  hfFiles: {}, // repoId -> { loading, error, files }
  hfRepoMeta: {}, // repoId -> { minSizeBytes, maxSizeBytes, sizeLabel, versionCount, basaltCount }
  catOpenId: "",
  reloadingModels: false,
  reloadingCatalog: false,
  showAll: false,
  download: null,
  release: null,
  checking: false,
  update: null,
  managerRelease: null,
  checkingManager: false,
  checkedManager: false,
  managerUpdate: null,
  hardware: null,
  appVersion: "",
  version: "",
  basaltDir: "",
  modelsDir: "",
  proxyPort: 0,
  query: "",
  expertCat: "",
  editing: "",
  form: {
    preset: "auto", pins: [], maxContext: 262144, kv: "auto", slots: 1, vision: "dynamic", ple: "auto", drafter: "auto",
    vramReserveMib: 768, ramReserveMib: 4096, cacheRamMib: 8192, cacheDiskMib: 32768, port: 8080, idleUnload: 0,
    apiKey: "", extraFlags: "", lan: false, openBrowser: false, lazy: false, vramElastic: false, debug: false,
    ...DEFAULT_ADVANCED_FORM, modelOverrides: {},
  },
};

// Base settings the backend normally works out. Changing one pins it.
const BASE_FIELDS = [
  { key: "kv", flag: "--kv", label: tr("KV cache format", "KV-Cache Format"), type: "select", options: ["auto", "int8", "fp8", "nvfp4", "fp16", "f32", "k8v5", "k8v4"].map((v) => [v, v]), hint: tr("Format of the context memory. Smaller formats need less room on the card.", "Format des Kontextspeichers. Kleinere Formate brauchen weniger Platz auf der Karte.") },
  { key: "ple", flag: "--ple-io", label: tr("PLE-IO (n-gram table)", "PLE-IO (n-gram Tabelle)"), type: "select", options: [["auto", "auto"], ["ram", "ram"], ["direct", "direct (SSD)"]], hint: tr("Where the n-gram table is kept.", "Wo die n-gram Tabelle liegt.") },
  { key: "drafter", flag: "--drafter", label: "Drafter", type: "select", options: ["auto", "dflash2", "mtp", "dmtp", "off"].map((v) => [v, v]), hint: tr("Speculative writing. Changes only the speed, not the answers.", "Spekulatives Schreiben. Ändert die Antworten nicht, nur das Tempo.") },
  { key: "vramReserveMib", flag: "--vram-reserve-mib", label: tr("VRAM reserve (MiB)", "VRAM-Reserve (MiB)"), type: "number", hint: tr("Free room on the graphics card for Windows and other programs.", "Freier Platz auf der Grafikkarte für Windows und andere Programme.") },
  { key: "ramReserveMib", flag: "--ram-reserve-mib", label: tr("RAM reserve (MiB)", "RAM-Reserve (MiB)"), type: "number", hint: tr("System memory that stays free for Windows.", "Arbeitsspeicher, der für Windows frei bleibt.") },
  { key: "cacheRamMib", flag: "--conversation-cache-mib", label: tr("Conversation cache RAM (MiB)", "Conv-Cache RAM (MiB)"), type: "number", hint: tr("System memory for parked conversations.", "Arbeitsspeicher für geparkte Gespräche.") },
  { key: "cacheDiskMib", flag: "--conversation-cache-disk-mib", label: tr("Conversation cache disk (MiB)", "Conv-Cache Disk (MiB)"), type: "number", hint: tr("SSD space for saved conversations.", "SSD-Platz für gespeicherte Gespräche.") },
].map((f) => ({ ...f, base: true }));

const PLAIN_FIELDS = [
  { key: "port", flag: "--port", label: "Port", type: "number", def: 8080, hint: tr("Address of the server: 127.0.0.1 and this port.", "Adresse des Servers: 127.0.0.1 und dieser Port.") },
  { key: "apiKey", flag: "--api-key", label: tr("API key", "API-Schlüssel"), type: "text", def: "", secret: true, hint: tr("Generated automatically when the server can be reached from the home network.", "Wird automatisch erzeugt, wenn der Server im Heimnetz erreichbar ist.") },
  { key: "extraFlags", flag: "", label: tr("Extra CLI flags", "Extra CLI-Flags"), type: "text", def: "", hint: tr("Appended directly to basalt.exe serve.", "Wird direkt an basalt.exe serve angehängt.") },
  { key: "debug", flag: "--debug", label: "Debug", type: "checkbox", def: false, hint: tr("More detailed messages in the log.", "Ausführlichere Meldungen im Protokoll.") },
].map((f) => ({ ...f, plain: true }));

const ALL_FIELDS = [...BASE_FIELDS, ...PLAIN_FIELDS, ...ADVANCED_SECTIONS.flatMap((s) => s.fields)];
const EXPERT_CATEGORIES = [
  { id: "base", label: tr("Base & startup", "Basis & Start"), fields: [...BASE_FIELDS, ...PLAIN_FIELDS] },
  ...ADVANCED_SECTIONS,
];
const isPinnable = (f) => Boolean(f.base) || f.key === "mediaCache";

// Short notes for the catalog; models without one show the fit text.
const NOTES = {
  "Qwen4-35B-A3B": tr("Fast all-rounder, understands pictures and videos.", "Schneller Allrounder, versteht Bilder und Videos."),
  "Qwen4-35B-A3B-STQ": tr("Qwen in a smaller pack. Fits almost completely on a 16 GB card.", "Qwen, kleiner gepackt. Passt fast ganz auf eine Karte mit 16 GB."),
  "Qwen4-35B-A3B-Unbound": tr("Qwen without built-in refusals.", "Qwen ohne eingebaute Ablehnungen."),
  "Qwen4-35B-A3B-Abliterated": tr("Qwen without built-in refusals, otherwise unchanged.", "Qwen ohne eingebaute Ablehnungen, sonst unverändert."),
  "Gemma-4-26B-A4B": tr("Fast, understands pictures.", "Schnell, versteht Bilder."),
  "Gemma-4-12B": tr("Small, text only.", "Klein, nur Text."),
  "Inkling-2-Mini": tr("For coding and tools, understands pictures.", "Für Programmieren und Werkzeuge, versteht Bilder."),
  "Qwen3.8-Flash-Next": tr("Large, understands pictures and videos.", "Groß, versteht Bilder und Videos."),
  "Mistral-5-Nano": tr("Large, understands pictures.", "Groß, versteht Bilder."),
  "Muse-Glimmer-1.5-30B-STQ": tr("Muse Glimmer in a smaller pack that fits on one card. Understands pictures and videos.", "Muse Glimmer, kleiner gepackt, passt auf eine Karte. Versteht Bilder und Videos."),
  "Muse-Glimmer-1.5-30B": tr("Fast, understands pictures and videos.", "Schnell, versteht Bilder und Videos."),
  "Hy4.1-flash": tr("Very large MoE with DFly2.1 drafter and pictures. Needs a lot of RAM.", "Sehr großes MoE mit DFly2.1-Drafter und Bildern. Braucht viel RAM."),
  "Hy4.1-flash-STQ": tr("Hy4.1-flash in smaller STQ-Trellis packs with pictures.", "Hy4.1-flash in kleineren STQ-Trellis-Packs mit Bildern."),
};

// ------------------------------------------------------------------ Helpers
const $ = (sel) => document.querySelector(sel);
const esc = (s) => String(s ?? "").replaceAll("&", "&amp;").replaceAll("<", "&lt;").replaceAll(">", "&gt;").replaceAll('"', "&quot;");
const tipAttr = (t) => (t ? ` data-tip="${esc(t)}"` : "");
const tipLabel = (text, tip) => (tip ? `<span class="tip-lbl"${tipAttr(tip)}>${esc(text)}</span>` : esc(text));
const num = (n) => Math.round(n).toLocaleString(tr("en-US", "de-DE"));
const gb = (n) => `${Math.round(n)} GB`;
const modelAt = (path) => state.models.find((m) => m.path === path);
const overrideOf = (m) => state.form.modelOverrides?.[m.fileName] || {};

function fmtDec(val, digits) {
  return Number(val).toLocaleString(tr("en-US", "de-DE"), { minimumFractionDigits: digits, maximumFractionDigits: digits });
}

function fmtBytes(bytes) {
  const b = Number(bytes) || 0;
  if (b <= 0) return "";
  if (b >= 100e9) return `${fmtDec(b / 1e9, 1)} GB`;
  if (b >= 1e9) return `${fmtDec(b / 1e9, 2)} GB`;
  if (b >= 1e6) return `${fmtDec(b / 1e6, 1)} MB`;
  return `${Math.max(1, Math.round(b / 1e3))} KB`;
}

const fmtGB = (gbVal) => `${fmtDec(gbVal, 1)} GB`;

function fmtSizeRange(minBytes, maxBytes) {
  const lo = Number(minBytes) || 0;
  const hi = Number(maxBytes) || 0;
  if (lo <= 0 && hi <= 0) return "";
  if (hi <= 0 || lo === hi) return fmtBytes(lo);
  if (lo <= 0) return fmtBytes(hi);
  if (lo >= 1e9 && hi >= 1e9) {
    const lo1 = fmtDec(lo / 1e9, 1);
    const hi1 = fmtDec(hi / 1e9, 1);
    if (lo1 === hi1) return `${fmtDec(lo / 1e9, 2)} – ${fmtDec(hi / 1e9, 2)} GB`;
    return `${lo1} – ${hi1} GB`;
  }
  return `${fmtBytes(lo)} – ${fmtBytes(hi)}`;
}

const fmtFileSize = (f) => (f?.sizeBytes > 0 ? fmtBytes(f.sizeBytes) : (f?.sizeLabel || ""));

function versionsLabel(verCount, basaltCount = 0) {
  const v = Number(verCount) || 0;
  const f = Number(basaltCount) || 0;
  if (v > 1 && f > v) return tr(`${v} versions (${f} files)`, `${v} Versionen (${f} Dateien)`);
  if (v === 1 && f > 1) return tr(`1 version (${f} parts)`, `1 Version (${f} Teile)`);
  if (v === 1) return tr("1 version", "1 Version");
  return tr(`${v} versions`, `${v} Versionen`);
}

function summarizeFilesList(files) {
  if (!Array.isArray(files) || !files.length) return { basaltCount: 0, versionCount: 0, minSizeBytes: 0, maxSizeBytes: 0, sizeLabel: "" };
  const groups = new Map();
  const inGroup = new Set();
  for (let i = 0; i < files.length; i++) {
    const f = files[i];
    if (f.partsCount > 1) {
      const m = /^(.+)-(\d{2,})\.basalt$/i.exec(f.fileName || "");
      const key = m ? m[1].toLowerCase() : `g-${f.fileName}`;
      if (!groups.has(key)) groups.set(key, f.groupSizeBytes || f.sizeBytes || 0);
      inGroup.add(i);
    }
  }
  const sizes = [...groups.values()];
  let verCount = groups.size;
  for (let i = 0; i < files.length; i++) {
    if (inGroup.has(i)) continue;
    verCount++;
    if (files[i].sizeBytes > 0) sizes.push(files[i].sizeBytes);
  }
  let minSizeBytes = 0;
  let maxSizeBytes = 0;
  for (const sz of sizes) {
    if (sz <= 0) continue;
    if (minSizeBytes === 0 || sz < minSizeBytes) minSizeBytes = sz;
    if (sz > maxSizeBytes) maxSizeBytes = sz;
  }
  return {
    basaltCount: files.length,
    versionCount: verCount,
    minSizeBytes,
    maxSizeBytes,
    sizeLabel: fmtSizeRange(minSizeBytes, maxSizeBytes),
  };
}

function displayName(m) {
  return String(m.alias || m.fileName).replace(/\.basalt$/i, "").replace(/[-_]+/g, " ");
}

let toastTimer;
function toast(msg) {
  const el = $("#toast");
  el.textContent = msg;
  el.hidden = false;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => { el.hidden = true; }, 4500);
}

let tipTarget = null;
let tipTimer = 0;
function hideTip() {
  clearTimeout(tipTimer);
  tipTimer = 0;
  tipTarget = null;
  const el = $("#tip");
  if (!el) return;
  el.classList.remove("show");
  el.hidden = true;
}
function placeTip(target) {
  const el = $("#tip");
  if (!el || !target || !target.isConnected) return hideTip();
  const text = target.dataset.tip;
  if (!text) return hideTip();
  el.textContent = text;
  el.hidden = false;
  const r = target.getBoundingClientRect();
  const tr = el.getBoundingClientRect();
  const left = Math.max(10, Math.min(window.innerWidth - tr.width - 10, r.left + r.width / 2 - tr.width / 2));
  const above = r.top - tr.height - 8;
  const top = above >= 8 ? above : Math.min(window.innerHeight - tr.height - 8, r.bottom + 8);
  el.style.left = `${Math.round(left)}px`;
  el.style.top = `${Math.round(Math.max(8, top))}px`;
  el.classList.add("show");
}
function syncTip() {
  if (!tipTarget) return;
  if (!tipTarget.isConnected || !tipTarget.dataset.tip) return hideTip();
  if (!$("#tip")?.hidden) placeTip(tipTarget);
}
function initTooltips() {
  document.addEventListener("pointerover", (e) => {
    const el = e.target.closest?.("[data-tip]");
    if (!el) { if (tipTarget) hideTip(); return; }
    if (el === tipTarget) return;
    clearTimeout(tipTimer);
    tipTarget = el;
    tipTimer = setTimeout(() => placeTip(el), 180);
  });
  document.addEventListener("pointerout", (e) => {
    if (tipTarget && !tipTarget.contains(e.relatedTarget)) hideTip();
  });
  document.addEventListener("focusin", (e) => {
    const el = e.target.matches?.(":focus-visible") ? e.target.closest("[data-tip]") : null;
    if (!el) return;
    clearTimeout(tipTimer);
    tipTarget = el;
    placeTip(el);
  });
  document.addEventListener("focusout", hideTip);
  document.addEventListener("pointerdown", hideTip);
  document.addEventListener("scroll", hideTip, { capture: true, passive: true });
  window.addEventListener("resize", hideTip);
  document.addEventListener("keydown", (e) => {
    if (e.key === "Escape") hideTip();
  });
}

function ask({ title, text = "", list = [], pre = "", ok = "OK", alt = "", cancel = tr("Cancel", "Abbrechen") }) {
  const d = $("#dialog");
  d.innerHTML = `<h2>${esc(title)}</h2>${text ? `<p>${esc(text)}</p>` : ""}${list.length ? `<ul>${list.map((l) => `<li>${esc(l)}</li>`).join("")}</ul>` : ""}${pre ? `<pre>${esc(pre)}</pre>` : ""}
    <div class="actions">${cancel ? `<button class="btn" value="no">${esc(cancel)}</button>` : ""}${alt ? `<button class="btn outline" value="alt">${esc(alt)}</button>` : ""}<button class="btn primary" value="yes">${esc(ok)}</button></div>`;
  return new Promise((resolve) => {
    d.onclick = (e) => { const b = e.target.closest("button"); if (b) d.close(b.value); };
    d.onclose = () => resolve(alt ? d.returnValue : d.returnValue === "yes");
    d.returnValue = "";
    d.showModal();
  });
}

// Resolves to the new key, "" for none, or null when cancelled.
function askKey() {
  const d = $("#dialog");
  d.innerHTML = `<h2>${tr("API key", "API-Schlüssel")}</h2><p>${tr("Programs have to send this key.", "Programme müssen diesen Schlüssel mitschicken.")} ${state.form.lan ? tr("If you leave the field empty, the manager generates a new one at the next start.", "Lässt du das Feld leer, erzeugt der Manager beim nächsten Start einen neuen.") : tr("If you leave the field empty, no key is needed on this PC.", "Lässt du das Feld leer, geht es auf diesem PC ohne Schlüssel.")}</p>
    <label class="muted" for="key-input">${tr("Key", "Schlüssel")}</label><input id="key-input" class="field mono" type="text" autocomplete="off" spellcheck="false" value="${esc(currentKey())}"><p id="key-error" class="error" role="alert"></p>
    <div class="actions"><button class="btn" value="new" style="margin-right:auto">${tr("Generate new", "Neuen erzeugen")}</button><button class="btn" value="no">${tr("Cancel", "Abbrechen")}</button><button class="btn primary" value="yes">${tr("Save", "Speichern")}</button></div>`;
  const input = $("#key-input");
  return new Promise((resolve) => {
    let result = null;
    const save = () => {
      const v = input.value.trim();
      if (/[^\x21-\x7e]/.test(v)) { $("#key-error").textContent = tr("Please use only plain letters, digits and symbols, without spaces.", "Bitte nur Buchstaben ohne Umlaute, Ziffern und Zeichen ohne Leerzeichen verwenden."); return; }
      result = v;
      d.close();
    };
    input.onkeydown = (e) => { if (e.key === "Enter") { e.preventDefault(); save(); } };
    d.onclick = (e) => {
      const b = e.target.closest("button");
      if (b?.value === "new") {
        input.value = `bslt-${[...crypto.getRandomValues(new Uint8Array(16))].map((x) => x.toString(16).padStart(2, "0")).join("")}`;
        input.select();
      } else if (b?.value === "yes") save();
      else if (b) d.close();
    };
    d.onclose = () => resolve(result);
    d.showModal();
    input.select();
  });
}

// Lets the user pick programs to end. Resolves to { end, keep }, or null when cancelled.
function askApps(apps) {
  const d = $("#dialog");
  const size = (a) => [a.gpuMib ? tr(`${num(a.gpuMib)} MiB graphics memory`, `${num(a.gpuMib)} MiB Grafikspeicher`) : "", `${num(a.ramMib)} MiB RAM`].filter(Boolean).join(", ");
  d.innerHTML = `<h2>${tr("End background apps", "Hintergrund-Apps beenden")}</h2><p>${tr("These programs run beside the clock or use graphics memory. Ended programs stay closed until you open them again or restart Windows. Save open work first.", "Diese Programme laufen neben der Uhr oder belegen Grafikspeicher. Beendete Programme bleiben zu, bis du sie wieder öffnest oder Windows neu startest. Speichere offene Arbeit vorher.")}</p>
    <div class="apps">${apps.map((a, i) => `<label><input type="checkbox" data-i="${i}" ${a.end ? "checked" : ""}><span>${esc(a.name)}${a.note ? `<small>${esc(a.note)}</small>` : ""}</span><span class="num">${size(a)}</span></label>`).join("")}</div>
    <p id="apps-sum" class="sum" aria-live="polite"></p>
    <div class="actions"><button class="btn" value="no">${tr("Cancel", "Abbrechen")}</button><button class="btn primary" value="yes">${tr("End", "Beenden")}</button></div>`;
  const chosen = (on) => apps.filter((_, i) => d.querySelector(`[data-i="${i}"]`).checked === on);
  const update = () => {
    const end = chosen(true);
    const gpu = end.reduce((n, a) => n + a.gpuMib, 0);
    $("#apps-sum").textContent = end.length ? tr(`${end.length} chosen, about ${num(gpu)} MiB of graphics memory.`, `${end.length} ausgewählt, rund ${num(gpu)} MiB Grafikspeicher.`) : tr("Nothing chosen.", "Nichts ausgewählt.");
    d.querySelector('[value="yes"]').disabled = !end.length;
  };
  update();
  return new Promise((resolve) => {
    let result = null;
    d.onchange = update;
    d.onclick = (e) => {
      const b = e.target.closest("button");
      if (b?.value === "yes") result = { end: chosen(true), keep: chosen(false) };
      if (b) d.close();
    };
    d.onclose = () => { d.onchange = null; resolve(result); };
    d.showModal();
  });
}

async function copy(what, text) {
  try {
    await navigator.clipboard.writeText(text);
    state.copied = what;
    render();
    setTimeout(() => { if (state.copied === what) { state.copied = ""; render(); } }, 1600);
  } catch (err) {
    toast(tr(`Copying did not work: ${err}`, `Kopieren hat nicht geklappt: ${err}`));
  }
}

const saveForm = () => SaveFormState({ ...state.form, selectedModelPaths: state.selected ? [state.selected] : [] }).catch((e) => toast(String(e)));
const formFor = (path) => ({ ...state.form, preset: "auto", selectedModelPaths: [path] });

async function refreshAuto(path = state.selected) {
  if (!path) return;
  try {
    state.auto[path] = await GetAutoInfo(formFor(path));
    render();
  } catch (err) {
    toast(String(err));
  }
}

// ------------------------------------------------------------------ Derived state
function phaseOf(m) {
  const s = state.server;
  if (state.tune?.active) return state.tune.fileName === m.fileName ? "testing" : "idle";
  if (state.running !== m.path) return "idle";
  if (state.stopping) return "stopping";
  if (s.running) return s.healthState === "ready" || s.healthState === "busy" ? "running" : "loading";
  return state.starting ? "loading" : "idle";
}

const STEPS = [tr("loading the model", "Modell wird geladen"), tr("short text", "kurzer Text"), tr("long text", "langer Text"), tr("very long text", "sehr langer Text")];

function statusText(m, phase, info) {
  if (phase === "testing") {
    const step = state.tune.stepLabel || STEPS[state.tune.phase] || STEPS[0];
    return tr(`Test run: ${step}. No model can be used until it is done.`, `Testlauf: ${step}. Solange ist kein Modell nutzbar.`);
  }
  if (phase === "stopping") return tr("Stopping …", "Wird beendet …");
  if (phase === "loading") {
    const p = state.server.loadPercent;
    return p > 0 && p < 100 ? tr(`Loading, ${Math.round(p)}%`, `Wird geladen, ${Math.round(p)} %`) : tr("Loading …", "Wird geladen …");
  }
  if (phase === "running") return tr("Running.", "Läuft.");
  if (state.failure) return tr("Could not start.", "Konnte nicht starten.");
  const other = modelAt(state.running);
  if (other && state.server.running) return tr(`Starting this stops ${displayName(other)}.`, `Beim Start wird ${displayName(other)} beendet.`);
  const pts = info?.measurement?.points || [];
  if (pts.length) {
    const first = pts[0], last = pts[pts.length - 1];
    const read = last.promptTokens > 20000 && last.readTps > 0 ? tr(` It reads a text of ${num(last.promptTokens)} tokens in ${readTime(last)}.`, ` Einen Text mit ${num(last.promptTokens)} Token liest es in ${readTime(last)}.`) : "";
    return tr(`Writes about ${num(first.writeTps)} tokens per second on your PC.${read}`, `Schreibt auf deinem PC rund ${num(first.writeTps)} Token pro Sekunde.${read}`);
  }
  if (info?.largerThanRam) return tr("Larger than your system memory. It reads a lot from the SSD and therefore answers more slowly.", "Größer als dein Arbeitsspeicher. Es liest viel von der SSD und antwortet deshalb langsamer.");
  return tr("A test run shows how fast it is on your PC.", "Wie schnell es auf deinem PC ist, zeigt ein Testlauf.");
}

function readTime(p) {
  const s = p.promptTokens / p.readTps;
  if (s < 90) return Math.round(s) <= 1 ? tr("1 second", "1 Sekunde") : tr(`${Math.round(s)} seconds`, `${Math.round(s)} Sekunden`);
  return tr(`${num(s / 60)} minutes`, `${num(s / 60)} Minuten`);
}

// What the engine does: from its event stream, or from the slower status poll.
function engineMode() {
  const a = state.activity, s = state.server;
  if (a && Date.now() - a.at < 4000) return a.state === "idle" ? "wait" : /^reading/.test(a.phase || a.state) ? "read" : "write";
  return s.healthState !== "busy" ? "wait" : /^reading/.test(s.phase) ? "read" : "write";
}

// Where the model's experts are held, or null when the engine does not say.
function splitOf() {
  const a = state.activity;
  if (!a) return null;
  if (a.inVram + a.inRam + a.onSsd > 0) return { vram: a.inVram, ram: a.inRam, ssd: a.onSsd };
  if (!a.tier?.length) return null;
  const count = (...t) => a.tier.filter((x) => t.includes(x)).length;
  return { vram: count(0, 1), ram: count(2), ssd: count(3) };
}

function legendHTML() {
  const split = splitOf();
  if (!split) return "";
  const total = split.vram + split.ram + split.ssd;
  const share = (n) => { const p = n / total * 100; return n && p < 1 ? tr("under 1%", "unter 1 %") : tr(`${Math.round(p)}%`, `${Math.round(p)} %`); };
  return `<div class="legend"${tipAttr(tr("Where the model's experts are held. VRAM is fastest, the SSD is slowest.", "Wo die Experten des Modells liegen. VRAM ist am schnellsten, die SSD am langsamsten."))}>${[["vram", "VRAM"], ["ram", "RAM"], ["ssd", "SSD"]].map(([k, l]) =>
    `<span><i style="background:rgb(${TIERS[k]})"></i>${l} <b>${share(split[k])}</b></span>`).join("")}</div>`;
}

// What the columns around the button show.
function fieldState(m) {
  const phase = phaseOf(m), t = state.tune;
  if (phase === "loading") return { mode: "progress", fraction: (state.server.loadPercent || 0) / 100 };
  if (phase === "testing") return { mode: "progress", fraction: ((t.variant - 1) * 4 + t.phase) / (t.variants * 4) };
  if (phase === "running") return { mode: engineMode(), speed: state.lastSpeed, routed: state.activity?.routed || null, tier: state.activity?.tier || null, split: splitOf() };
  return { mode: "idle" };
}

function address() {
  return `http://127.0.0.1:${state.server.port || state.form.port || 8080}/v1`;
}
function webURL(path = "") {
  const port = state.server.port || state.form.port || 8080;
  const web = state.server.webPort || parseInt(state.form.webPort, 10) || port;
  return `http://127.0.0.1:${web}/${path}`;
}

// ------------------------------------------------------------------ Views
const MARK = `<svg aria-hidden="true" width="34" height="33" viewBox="9 10 46 44"><polygon points="47.59,23.9 54.6,27.95 54.6,36.05 47.59,40.1 40.57,36.05 40.57,27.95" fill="#3A4550"/><polygon points="39.79,37.4 46.81,41.45 46.81,49.55 39.79,53.6 32.78,49.55 32.78,41.45" fill="#2C353E"/><polygon points="24.21,37.4 31.22,41.45 31.22,49.55 24.21,53.6 17.19,49.55 17.19,41.45" fill="#3A4550"/><polygon points="16.41,23.9 23.43,27.95 23.43,36.05 16.41,40.1 9.4,36.05 9.4,27.95" fill="#2C353E"/><polygon points="24.21,10.4 31.22,14.45 31.22,22.55 24.21,26.6 17.19,22.55 17.19,14.45" fill="#4A5764"/><polygon points="39.79,10.4 46.81,14.45 46.81,22.55 39.79,26.6 32.78,22.55 32.78,14.45" fill="#3A4550"/><polygon points="32,23.9 39.01,27.95 39.01,36.05 32,40.1 24.99,36.05 24.99,27.95" fill="#F2662B"/></svg>`;
const REFRESH_ICON = `<svg aria-hidden="true" width="16" height="16" viewBox="0 0 18 18" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><path d="M15 9a6 6 0 1 1-1.76-4.24L15 6.5"/><path d="M15 3v3.5h-3.5"/></svg>`;

function sideHTML() {
  const models = state.models.map((m) => {
    const phase = phaseOf(m);
    const label = { running: tr("running", "läuft"), loading: tr("loading", "lädt"), testing: tr("test", "Test"), stopping: tr("stopping", "stoppt") }[phase] || "";
    return `<button class="model" data-act="pick" data-arg="${esc(m.path)}" aria-current="${state.view === "model" && m.path === state.selected}">
      <span>${esc(displayName(m))}<small>${gb(m.sizeGb)}</small></span>${label ? `<span class="state">${label}</span>` : ""}</button>`;
  }).join("");
  const noBasalt = !state.hasBasalt;
  const addTip = noBasalt ? tipAttr(tr("Install Basalt or choose your Basalt folder first.", "Installiere zuerst Basalt oder wähle deinen Basalt-Ordner.")) : "";
  const dlPct = state.download?.active ? `<span class="state">${Math.round(state.download.percent || 0)}%</span>` : "";
  return `${models}
    <button data-act="view" data-arg="add" aria-current="${state.view === "add"}" ${noBasalt ? "disabled" : ""}${addTip}><svg aria-hidden="true" width="18" height="18" viewBox="0 0 18 18" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round"><path d="M9 3v12M3 9h12"/></svg>${tr("Add model", "Modell hinzufügen")}${dlPct}</button>`;
}

const gbExact = (n) => n.toLocaleString(tr("en-US", "de-DE"), { minimumFractionDigits: 1, maximumFractionDigits: 1 });
function meterHTML(label, used, total, tip = "") {
  const pct = Math.min(100, Math.max(0, used / total * 100));
  return `<div class="meter"><div><span>${tipLabel(label, tip)}</span><span class="num">${gbExact(used)} / ${num(total)} GB</span></div><div class="bar"><i style="width:${pct.toFixed(1)}%"></i></div></div>`;
}

// Memory, power and speed, visible in every view.
function metersHTML() {
  const hw = state.hardware, s = state.server;
  if (!hw) return "";
  const gpus = (hw.gpus?.length ? hw.gpus : [hw.gpu]).filter((g) => g?.totalMib > 0);
  const power = (g, n) => g.powerW ? `<div class="speed"><div><span>${tipLabel(tr("GPU power", "GPU-Leistung") + n, tr("Current electrical draw of the graphics card reported by nvidia-smi.", "Aktuelle Leistungsaufnahme der Grafikkarte laut nvidia-smi."))}</span><span class="num">${num(parseFloat(g.powerW))} W</span></div></div>` : "";
  let html = gpus.map((g, i) => {
    const n = gpus.length > 1 ? ` ${i + 1}` : "";
    return meterHTML(tr("GPU memory", "Grafikspeicher") + n, g.usedMib / 1024, g.totalMib / 1024, tr("Used and total graphics memory (VRAM). More free VRAM holds more model experts on the GPU.", "Belegter und gesamter Grafikspeicher (VRAM). Mehr freies VRAM hält mehr Modell-Experten auf der GPU.")) + power(g, n);
  }).join("");
  if (hw.ramTotalGb > 0) html += meterHTML(tr("RAM", "Arbeitsspeicher"), hw.ramUsedGb, hw.ramTotalGb, tr("Used and total system memory (RAM). Experts that do not fit in VRAM are kept here before falling back to the SSD.", "Belegter und gesamter Arbeitsspeicher (RAM). Experten, die nicht ins VRAM passen, liegen hier vor dem SSD-Fallback."));
  if (s.running && (s.healthState === "ready" || s.healthState === "busy")) {
    const mode = engineMode(), prompt = state.activity?.promptTokens || s.promptTokens;
    const now = mode === "read" ? tr(`reading${prompt ? ` ${num(prompt)} tokens` : ""}`, `liest${prompt ? ` ${num(prompt)} Token` : ""}`) : mode === "write" ? tr("writing", "schreibt") : state.lastSpeed || state.lastRead ? tr("waiting", "wartet") : tr("ready", "bereit");
    const speed = (label, v, tip) => `<div><span>${tipLabel(label, tip)}</span><span class="num">${v > 0 ? tr(`${num(v)} tokens/s`, `${num(v)} Token/s`) : tr("not yet", "noch offen")}</span></div>`;
    html += `<div class="speed"><div><span>${tr("Model", "Modell")}</span><span class="num">${now}</span></div>${speed(tr("Writing", "Schreiben"), state.lastSpeed, tr("Generation speed (tg) in tokens per second from the last reply.", "Schreibtempo (tg) in Token pro Sekunde aus der letzten Antwort."))}${speed(tr("Reading", "Lesen"), state.lastRead, tr("Prompt processing speed (pp) in tokens per second for the last text of 500+ tokens.", "Lesetempo (pp) in Token pro Sekunde beim letzten Text ab 500 Token."))}${state.activity ? `<div><span>${tipLabel(tr("SSD reads", "SSD liest"), tr("Data currently read from the SSD for spilled experts or the n-gram table. Lower is better.", "Aktuelle Leserate von der SSD für ausgelagerte Experten oder die n-Gramm-Tabelle. Niedriger ist besser."))}</span><span class="num">${num(state.activity.diskReadMb || 0)} MB/s</span></div>` : ""}</div>`;
  }
  return html;
}

const footHTML = () => {
  const hasUpdate = (state.hasBasalt && state.release?.isNewer) || Boolean(state.managerRelease?.isNewer && state.managerRelease?.exeAsset);
  return `<button data-act="endApps" ${state.endingApps || state.tune?.active ? "disabled" : ""}${tipAttr(tr("Shows programs that run in the background or use graphics memory. You choose which ones end.", "Zeigt Programme, die im Hintergrund laufen oder Grafikspeicher belegen. Du wählst aus, welche beendet werden."))}>${state.endingApps ? tr("Ending apps …", "Apps werden beendet …") : tr("End background apps", "Hintergrund-Apps beenden")}</button>
    <button data-act="view" data-arg="settings" aria-current="${state.view === "settings"}">${tr("Settings", "Einstellungen")}${hasUpdate ? `<span class="state">Update</span>` : ""}</button>`;
};

const segHTML = (key, options, value, disabled) => `<div class="seg">${options.map(([v, text, tip]) =>
  `<button data-act="choose" data-arg="${key}:${v}" aria-pressed="${String(v) === String(value)}" ${disabled ? "disabled" : ""}${tipAttr(tip)}>${esc(text)}</button>`).join("")}</div>`;

function choiceHTML(key, label, options, value, disabled, note = "", tip = "") {
  return `<div class="choice" role="group" aria-label="${esc(label)}"><span>${tipLabel(label, tip)}${note ? `<small>${esc(note)}</small>` : ""}</span>${segHTML(key, options, value, disabled)}</div>`;
}

// The key the running server accepts, or the one the next start will use.
const currentKey = () => state.form.apiKey || (state.server.running && !state.dirty ? state.server.apiKey : "") || "";

// Who can reach the server and with which key; on the model page and in the settings.
function accessHTML(disabled) {
  const lan = Boolean(state.form.lan), key = currentKey();
  const copyBtn = (act, what) => `<button class="btn" data-act="${act}">${state.copied === what ? tr("Copied", "Kopiert") : tr("Copy", "Kopieren")}</button>`;
  const none = state.form.apiKeyFile ? tr("from file", "aus Datei") : lan ? tr("generated at start", "wird beim Start erzeugt") : tr("none", "keiner");
  return `${choiceHTML("lan", tr("Reachable from", "Erreichbar für"), [
      ["0", tr("This PC only", "Nur dieser PC"), tr("Only apps on this PC can connect (127.0.0.1).", "Nur Programme auf diesem PC können sich verbinden (127.0.0.1).")],
      ["1", tr("Home network", "Heimnetz"), tr("Other devices in your local network can connect (0.0.0.0). An API key is generated automatically if none is set.", "Andere Geräte im lokalen Netzwerk können sich verbinden (0.0.0.0). Falls keiner gesetzt ist, wird automatisch ein API-Schlüssel erzeugt.")],
    ], lan ? "1" : "0", disabled, lan ? tr("Binds to 0.0.0.0", "Bindet auf 0.0.0.0") : tr("Binds to 127.0.0.1", "Bindet auf 127.0.0.1"), tr("Controls which network interfaces the API server listens on.", "Legt fest, auf welchen Netzwerkschnittstellen der API-Server lauscht."))}
    <div class="key"><span>${tipLabel(tr("API key", "API-Schlüssel"), tr("Optional Bearer token required by API clients. Automatically created when Home network is enabled without a key.", "Optionales Bearer-Token für API-Clients. Wird bei aktiviertem Heimnetz automatisch erzeugt, falls leer."))}${key && state.showKey ? "" : `<small>${key ? tr("set", "gesetzt") : none}</small>`}</span>
      <div class="actions">${key ? `<button class="btn" data-act="showKey" aria-pressed="${state.showKey}">${state.showKey ? tr("Hide", "Verbergen") : tr("Show", "Anzeigen")}</button>${copyBtn("copyKey", "key")}` : ""}<button class="btn" data-act="changeKey" ${disabled ? "disabled" : ""}>${key ? tr("Change", "Ändern") : tr("Set", "Festlegen")}</button></div>${key && state.showKey ? `<div class="mono">${esc(key)}</div>` : ""}</div>`;
}

function contextOptions(info) {
  const cap = info.maxContextCap > 0 ? info.maxContextCap : 1048576;
  const steps = [65536, 131072, 262144, 1048576].filter((v) => v <= cap);
  if (!steps.includes(info.maxContext)) steps.push(info.maxContext);
  return steps.sort((a, b) => a - b).map((v) => [v, v >= 1048576 ? "1M" : `${Math.round(v / 1024)}K`]);
}

function speedOptions(info) {
  const opts = [
    ["balanced", tr("Balanced", "Ausgewogen"), tr("Default quality and format. No extra routing or drafting shortcuts.", "Standardqualität und -format. Keine zusätzlichen Routing- oder Drafting-Abkürzungen.")],
    ["fast", tr("Fast", "Schnell"), tr("Uses compact nvfp4 KV (or gentle route-prior where supported) for higher speed and more VRAM room.", "Nutzt kompaktes nvfp4-KV (oder sanftes route-prior) für höheres Tempo und mehr freien VRAM.")],
  ];
  if (info.canMaxSpeedMode) opts.push(["max", tr("Maximum", "Maximum"), tr("Adds relaxed drafting / tail-skip or stronger route-prior for highest output speed with slight trade-offs.", "Aktiviert zusätzlich relaxed-drafting / tail-skip bzw. stärkeres route-prior für maximales Tempo.")]);
  return opts;
}

function autoPanelHTML(m, phase, info) {
  const testing = phase === "testing", t = state.tune;
  const ms = info.measurement;
  let title = tr("Set up automatically", "Automatisch eingestellt");
  let text = tr("Worked out for your hardware. A test run finds out whether it can go faster.", "Für deine Hardware berechnet. Ein Testlauf findet heraus, ob es noch schneller geht.");
  if (m.dense) text = tr("Worked out for your hardware. The whole model is always on the card, so a test run only measures its speed.", "Für deine Hardware berechnet. Das ganze Modell liegt immer auf der Karte, ein Testlauf misst deshalb nur das Tempo.");
  if (testing) {
    title = t.variants > 1 ? tr(`Test run, step ${t.variant} of ${t.variants}`, `Testlauf, Schritt ${t.variant} von ${t.variants}`) : tr("Test run", "Testlauf");
    text = t.variants > 1 ? tr("The manager tries several settings and keeps the fastest.", "Der Manager probiert mehrere Einstellungen aus und behält die schnellste.") : tr("The manager measures how fast the model reads and writes.", "Der Manager misst, wie schnell das Modell liest und schreibt.");
  } else if (info.error) {
    text = info.error;
  } else if (state.tuneDone === m.fileName && ms) {
    text = ms.variants.length < 2 ? tr("Test run finished.", "Testlauf fertig.")
      : state.tuneChanged ? tr("Test run finished. A faster setting was found and saved.", "Testlauf fertig. Eine schnellere Einstellung wurde gefunden und gespeichert.")
      : tr("Test run finished. No other setting was reliably faster.", "Testlauf fertig. Keine andere Einstellung war verlässlich schneller.");
  } else if (ms && info.stale) {
    text = tr("Worked out for your hardware. The last test run used other settings.", "Für deine Hardware berechnet. Der letzte Testlauf lief mit anderen Einstellungen.");
  } else if (ms) {
    text = tr("Matched to your hardware and measured on your PC.", "Passend zu deiner Hardware und auf deinem PC gemessen.");
  }
  const planWarnHTML = !testing && info.planWarning
    ? `<p class="warn-note plan-warn" role="alert">${esc(info.planWarning)}</p>`
    : "";
  const warnHTML = !testing && info.warnings?.length
    ? `<p class="warn-note">${esc(info.warnings[0])}${info.warnings.length > 1 ? ` (+${info.warnings.length - 1})` : ""}</p>`
    : "";
  const hint = !testing && !info.stale ? ramHint(ms) : "";
  const hintHTML = hint ? `<p>${esc(hint)}</p>` : "";
  const busy = phase === "loading" || phase === "stopping" || (state.tune?.active && !testing);
  const tuneTip = testing
    ? tr("Stops the running benchmark and restores normal operation.", "Bricht den laufenden Benchmark ab und kehrt zum Normalbetrieb zurück.")
    : m.dense ? tr("Measures how fast the model reads and writes on this PC.", "Misst, wie schnell das Modell auf diesem PC liest und schreibt.")
    : tr("Benchmarks settings on this PC (quick: threads, CPU share & swaps; full: expert-cache, stored RAM budget, pictures on or off). Only replaces a setting if it is at least 5% faster and wins a confirmation round.", "Misst Einstellungen auf diesem PC (schnell: Threads, CPU-Anteil & Swaps; voll: expert-cache, gespeichertes RAM-Budget, mit und ohne Bilder). Ersetzt einen Wert nur bei mind. 5 % Gewinn und bestätigter Rückrunde.");
  const detailsTip = tr("Shows every change and optimization compared to Basalt's defaults, the start command line, and measured speeds.", "Zeigt alle Änderungen und Optimierungen gegenüber den Basalt-Standardwerten, die Start-Befehlszeile und Messwerte.");
  const expertTip = tr("Open all Basalt expert settings, categories, and start command line.", "Alle Basalt-Experten-Einstellungen, Kategorien und die Start-Befehlszeile öffnen.");
  const profileTip = info.learnProfile
    ? tr("On: saves which experts stayed in VRAM (data/profiles/learned-*.prof) every 10 min and on exit, then starts with them next time. Great for similar recurring tasks; turn off if your topics change constantly.", "An: speichert alle 10 Min. und beim Beenden, welche Experten im VRAM lagen (data/profiles/learned-*.prof), und lädt sie beim nächsten Start. Ideal für ähnliche Themen; ausschalten bei stark wechselnden Aufgaben.")
    : tr("Off: each restart begins with Basalt's default expert profile and adapts live during your session. Turn on if you mostly work on similar topics so restarts start faster.", "Aus: Jeder Neustart beginnt mit dem Standard-Expertenprofil und passt sich live während der Sitzung an. Einschalten bei wiederkehrenden ähnlichen Themen für schnelleren Start.");
  const fixTip = tr("Removes old manual or legacy probe overrides that are throttling this model.", "Entfernt alte manuelle oder Probe-Einstellungen, die dieses Modell ausbremsen.");
  return `<section class="panel"><h2>${esc(title)}</h2><p aria-live="polite">${esc(text)}</p>${hintHTML}${planWarnHTML}${warnHTML}
    <div class="actions"><button class="link strong" data-act="tune" ${busy ? "disabled" : ""}${tipAttr(tuneTip)}>${testing ? tr("Cancel test run", "Testlauf abbrechen") : ms ? tr("Test again", "Neu testen") : tr("Start test run", "Testlauf starten")}</button>
    <button class="link" data-act="details"${tipAttr(detailsTip)}>Details</button><button class="link" data-act="openExpert"${tipAttr(expertTip)}>${tr("Expert", "Experten")}</button>${info.canLearnProfile ? `<button class="link" data-act="toggleLearnProfile" ${busy ? "disabled" : ""}${tipAttr(profileTip)}>${info.learnProfile ? tr("Expert profile: on", "Experten-Profil: an") : tr("Expert profile: off", "Experten-Profil: aus")}</button>` : ""}${!testing && info.warnings?.length ? `<button class="link strong" data-act="fixWarnings" ${busy ? "disabled" : ""}${tipAttr(fixTip)}>${tr("Clear bottlenecks", "Bremsen entfernen")}</button>` : ""}</div></section>`;
}

const gb1 = (n) => `${n.toLocaleString(tr("en-US", "de-DE"), { minimumFractionDigits: 1, maximumFractionDigits: 1 })} GB`;

// What the last long-text test found out about RAM. The manager never turns
// pictures off by itself, it only shows the difference.
function ramHint(ms) {
  const short = ms?.ramShortGib || 0;
  if (short <= 0) return "";
  const text = tr(`About ${gb1(short)} of RAM are missing to hold the whole model in memory.`, `Es fehlen etwa ${gb1(short)} RAM, damit das ganze Modell in den Arbeitsspeicher passt.`);
  if (!ms.withoutVisionTps) return text;
  return `${text} ${tr(`Without pictures it wrote ${num(ms.withoutVisionTps)} instead of ${num(ms.withVisionTps)} tokens per second. If you turn them off, run the long-text test again.`, `Ohne Bilder schrieb es ${num(ms.withoutVisionTps)} statt ${num(ms.withVisionTps)} Token pro Sekunde. Wenn du sie ausschaltest, starte den Langtext-Test noch einmal.`)}`;
}

function variantText(v, dense) {
  if (v.param && v.param !== "expert-cache") {
    const name = v.label || `${v.param} ${v.value || ""}`.trim();
    if (v.error) return tr(`${name}: did not run`, `${name}: lief nicht`);
    const unit = v.param === "prefill-cpu-share" ? tr("reads", "liest") : tr("writes", "schreibt");
    return `${name}: ${unit} ${num(v.scoreTps || 0)} ${tr("tokens/s", "Token/s")}`;
  }
  const name = v.noVision ? tr("Test run without pictures (comparison only)", "Testlauf ohne Bilder (nur zum Vergleich)")
    : v.noBudget ? tr("Test run without the stored RAM budget", "Testlauf ohne das gespeicherte RAM-Budget")
    : v.expertCache ? tr(`Test run with at most ${num(v.expertCache)} experts on the card`, `Testlauf mit höchstens ${num(v.expertCache)} Experten auf der Karte`) : dense ? tr("Test run with the current settings", "Testlauf mit den aktuellen Einstellungen")
    : tr("Test run with the default split", "Testlauf mit Standard-Aufteilung");
  if (v.error) return tr(`${name}: did not run`, `${name}: lief nicht`);
  const last = v.points?.[v.points.length - 1];
  if (!last) return name;
  const ram = v.freeRamGib ? tr(`, at least ${gb1(v.freeRamGib)} of RAM stayed free`, `, mindestens ${gb1(v.freeRamGib)} RAM blieben frei`) : "";
  const tight = v.ramTight && !v.noVision ? tr(" (too little, not used)", " (zu wenig, nicht übernommen)") : "";
  return tr(`${name}: reads ${num(last.readTps)} and writes ${num(last.writeTps)} tokens per second with a text of ${num(last.promptTokens)} tokens${ram}${tight}`, `${name}: liest ${num(last.readTps)} und schreibt ${num(last.writeTps)} Token pro Sekunde bei ${num(last.promptTokens)} Token Text${ram}${tight}`);
}

// Shown instead of an empty page when the exe does not sit in a Basalt folder.
function noBasaltHTML() {
  const u = state.update, r = state.release;
  const busy = Boolean(u?.active);
  const installLabel = r?.asset
    ? tr(`Install Basalt ${r.tagName} (${num(r.asset.size / 1e6)} MB)`, `Basalt ${r.tagName} hier installieren (${num(r.asset.size / 1e6)} MB)`)
    : tr("Install Basalt here", "Basalt hier installieren");
  const progressHTML = busy
    ? `<section class="panel"><p aria-live="polite"><strong>${esc(u.stage || tr("Installing Basalt …", "Installiere Basalt …"))}</strong> (${Math.round(u.percent || 0)}%)</p><div class="bar"><i style="width:${Math.round(u.percent || 0)}%"></i></div></section>`
    : "";
  const errorHTML = u?.error && !busy
    ? `<section class="problem" role="alert"><p><strong>${tr("Installation failed.", "Installation fehlgeschlagen.")}</strong> ${esc(u.error)}</p></section>`
    : "";
  return `<div class="page"><div class="head"><h1>${tr("Basalt not found", "Basalt nicht gefunden")}</h1><p class="lede">${tr(`The manager can download and install the latest Basalt engine directly into ${state.basaltDir}, or you can choose a folder where you already unpacked Basalt.`, `Der Manager kann die neueste Basalt-Engine direkt in ${state.basaltDir} herunterladen und installieren – oder du wählst einen Ordner, in den du Basalt bereits entpackt hast.`)}</p></div>
      ${progressHTML}${errorHTML}
      <div class="actions"><button class="btn primary" data-act="installBasalt" ${busy ? "disabled" : ""}>${busy ? tr("Installing …", "Wird installiert …") : esc(installLabel)}</button><button class="btn" data-act="basaltDir" ${busy ? "disabled" : ""}>${tr("Choose Basalt folder", "Basalt-Ordner wählen")}</button><button class="link" data-act="open" data-arg="https://github.com/jesdga95/basalt/releases/latest">${tr("GitHub releases", "GitHub-Releases")}</button><button class="link" data-act="log">${tr("Show log", "Protokoll anzeigen")}</button></div></div>`;
}

// What `basalt doctor` misses on this PC, shown before the user downloads a model.
const setupOpen = () => state.setup.length > 0 && !state.running && !state.starting;
function setupHTML() {
  const rows = state.setup.map((i) => `<div class="row"><div class="text"><div class="name">${esc(i.title)}</div><div class="muted">${esc(i.detail)}</div></div>${
    i.action === "python" ? `<button class="btn primary" data-act="setupPython" ${state.settingUp ? "disabled" : ""}>${state.settingUp ? tr("Setting up", "Richtet ein") : tr("Set up", "Einrichten")}</button>`
      : `${i.id === "cublas" ? `<button class="link" data-act="openBin">${tr("Open bin folder", "bin-Ordner öffnen")}</button>` : ""}${i.link ? `<button class="btn" data-act="open" data-arg="${esc(i.link)}">${tr("Open page", "Seite öffnen")}</button>` : ""}`}</div>`).join("");
  return `<div class="page"><div class="head"><h1>${tr("Almost ready", "Fast fertig")}</h1><p class="lede">${tr("Basalt still needs the following on this PC before it can run a model.", "Damit Basalt ein Modell starten kann, fehlt auf diesem PC noch Folgendes.")}</p></div>
      <div class="rows">${rows}</div>
      <div class="actions"><button class="btn primary" data-act="setupCheck" ${state.settingUp ? "disabled" : ""}>${tr("Check again", "Erneut prüfen")}</button><button class="btn outline" data-act="log">${tr("Show log", "Protokoll anzeigen")}</button><button class="link" data-act="setupSkip">${tr("Continue anyway", "Trotzdem weiter")}</button></div></div>`;
}
async function checkSetup() {
  try { state.setup = await CheckSetup() || []; } catch { state.setup = []; }
  render();
}

function modelHTML() {
  const m = modelAt(state.selected);
  if (!state.ready) return "";
  if (!m) {
    return `<div class="page"><div class="head"><h1>${tr("No model yet", "Noch kein Modell")}</h1><p class="lede">${tr("Download one, or choose the folder with your models in the settings.", "Lade eines herunter oder wähle in den Einstellungen den Ordner, in dem deine Modelle liegen.")}</p></div>
      <div class="actions"><button class="btn primary" data-act="view" data-arg="add">${tr("Add model", "Modell hinzufügen")}</button><button class="btn" data-act="view" data-arg="settings">${tr("Settings", "Einstellungen")}</button><button class="btn outline" data-act="log">${tr("Show log", "Protokoll anzeigen")}</button></div></div>`;
  }
  const info = state.auto[m.path];
  const phase = phaseOf(m);
  const busy = phase === "loading" || phase === "testing";
  const label = { running: tr("Stop", "Stoppen"), loading: tr("Cancel", "Abbrechen"), testing: tr("Cancel", "Abbrechen"), stopping: tr("Stopping", "Stoppt") }[phase] || tr("Start", "Starten");
  const f = phase === "idle" ? state.failure : null;
  const fix = !f ? "" : f.action === "port" ? `<button class="btn primary" data-act="fixPort">${tr("Start with port", "Mit Port")} ${f.port}${tr("", "starten")}</button>`
    : f.action === "smaller" ? `${f.shortMib ? `<button class="btn primary" data-act="endApps" ${state.endingApps ? "disabled" : ""}>${tr("End background apps", "Hintergrund-Apps beenden")}</button>` : ""}<button class="btn ${f.shortMib ? "outline" : "primary"}" data-act="fixSmaller">${tr("Start with less memory", "Mit weniger Speicher starten")}</button>` : "";

  return `<div class="stage"><div class="col">
    <header class="head"><h1>${esc(displayName(m))}</h1><p class="lede" aria-live="polite">${esc(statusText(m, phase, info))}</p></header>
    ${f ? `<section class="problem" role="alert"><p><strong>${esc(f.title)}</strong> ${esc(f.detail)}</p><div class="actions">${fix}<button class="btn outline" data-act="copyLog">${state.copied === "log" ? tr("Copied", "Kopiert") : tr("Copy log", "Protokoll kopieren")}</button></div></section>` : ""}
    ${phase === "running" ? `<section class="connect" aria-label="${tr("Connect", "Verbinden")}">
      <div class="row"><span>${tr("Address", "Adresse")}</span><span class="mono">${esc(address())}</span><button class="btn" data-act="copyAddr">${state.copied === "addr" ? tr("Copied", "Kopiert") : tr("Copy", "Kopieren")}</button></div>
      ${state.lanAddress ? `<div class="row"><span>${tr("Home network", "Im Heimnetz")}</span><span class="mono">${esc(state.lanAddress)}</span><button class="btn" data-act="copyLan">${state.copied === "lan" ? tr("Copied", "Kopiert") : tr("Copy", "Kopieren")}</button></div>` : ""}</section>` : ""}
    <section class="choices" aria-label="${tr("Access", "Zugriff")}">${accessHTML(busy || phase === "stopping")}</section>
    ${info && !info.maxContext ? `<p class="lede">${esc(info.error)}</p>` : info ? `<section class="choices" aria-label="${tr("Settings for this model", "Einstellungen für dieses Modell")}">
      ${choiceHTML("maxContext", tr("Context", "Kontext"), contextOptions(info), info.maxContext, busy, info.contextHint || "", info.contextTip || (m.dense ? tr("Maximum conversation length in tokens. The model and the context share the graphics memory.", "Maximale Gesprächslänge in Token. Modell und Kontext teilen sich den Grafikspeicher.") : tr("Maximum conversation length in tokens. Larger context needs more VRAM, leaving less room for model experts.", "Maximale Gesprächslänge in Token. Mehr Kontext braucht mehr VRAM und lässt weniger Platz für Modell-Experten.")))}
      ${info.canMultiSlot ? choiceHTML("slots", tr("Parallel conversations", "Gespräche gleichzeitig"), [...new Set([1, 2, 4, info.slots])].sort((a, b) => a - b).map((v) => [v, v]), info.slots, busy, info.slotsHint || "", info.slotsTip || tr("How many requests can run at the same time. More slots use extra VRAM and RAM.", "Wie viele Anfragen gleichzeitig laufen können. Mehr Slots belegen zusätzliches VRAM und RAM.")) : ""}
      ${info.canVision ? choiceHTML("vision", tr("Understand pictures", "Bilder verstehen"), [
          ["off", tr("Off", "Aus"), tr("Vision encoder stays unloaded to save memory.", "Bild-Encoder bleibt entladen, um Speicher zu sparen.")],
          ["dynamic", tr("On", "An"), tr("Loads the vision encoder on demand only when an image or video is sent.", "Lädt den Bild-Encoder dynamisch erst, wenn ein Bild oder Video gesendet wird.")],
        ], info.vision ? "dynamic" : "off", busy, info.visionHint || "", info.visionTip || tr("Enables reading images (and video where supported) via the dynamic encoder.", "Aktiviert das Verstehen von Bildern (und ggf. Videos) über den dynamischen Encoder.")) : ""}
      ${info.canSpeedMode ? choiceHTML("speedMode", tr("Speed", "Tempo"), speedOptions(info), info.speedMode || "balanced", busy, info.speedHint || "", info.speedTip || tr("Chooses the trade-off between maximum quality and higher speed using model-specific options.", "Wählt die Balance zwischen maximaler Qualität und höherem Tempo über modellspezifische Optionen.")) : ""}
      ${phase === "running" && state.dirty ? `<div class="restart"><span>${tr("Takes effect after a restart.", "Gilt erst nach einem Neustart.")}</span><button class="btn primary" data-act="restart">${tr("Restart", "Neu starten")}</button></div>` : ""}
    </section>${autoPanelHTML(m, phase, info)}` : ""}
  </div>
  <div class="aside"><div class="columns"><canvas id="field" aria-hidden="true"></canvas>
    <button class="power ${phase === "running" ? "on" : phase === "idle" ? "" : "busy"}" data-act="power" ${phase === "stopping" || (state.tune?.active && phase !== "testing") ? "disabled" : ""}${tipAttr(phase === "running" ? tr("Stops the Basalt server and frees VRAM and RAM.", "Stoppt den Basalt-Server und gibt VRAM und RAM wieder frei.") : phase === "loading" || phase === "testing" ? tr("Cancels the current start or test run.", "Bricht den aktuellen Start oder Testlauf ab.") : tr("Starts the Basalt server with this model and its active settings.", "Startet den Basalt-Server mit diesem Modell und den aktiven Einstellungen."))}>${label}</button></div>
    ${phase === "running" ? `${legendHTML()}<div class="actions"><button class="btn primary" data-act="chat"${tipAttr(tr("Opens Basalt's built-in chat page in your browser.", "Öffnet die eingebaute Basalt-Chatseite im Browser."))}>${tr("Open chat", "Chat öffnen")}</button><button class="btn outline" data-act="view" data-arg="live"${tipAttr(tr("Shows live GPU/expert utilization and recent API requests inside the manager.", "Zeigt Live-Auslastung, Experten-Verteilung und API-Anfragen direkt im Manager."))}>${tr("Live view", "Live-Ansicht")}</button></div>` : ""}
    <div class="actions links">${fieldReduced() ? "" : `<button class="link" data-act="pauseField"${tipAttr(tr("Pauses or resumes the CPU-drawn column animation around the button.", "Pausiert oder startet die CPU-gezeichnete Animation rund um den Button."))}>${fieldPaused() ? tr("Resume animation", "Animation fortsetzen") : tr("Pause animation", "Animation anhalten")}</button>`}<button class="link" data-act="log"${tipAttr(tr("Shows the live output and messages from basalt.exe.", "Zeigt die Live-Ausgaben und Meldungen von basalt.exe."))}>${tr("Show log", "Protokoll anzeigen")}</button><button class="link" data-act="deleteModel" ${phase === "idle" && !state.tune?.active ? "" : "disabled"}${tipAttr(tr("Deletes this model from the SSD. You are asked first.", "Löscht dieses Modell von der SSD. Du wirst vorher gefragt."))}>${tr("Delete model", "Modell löschen")}</button></div></div></div>`;
}

function downloadBarHTML(d) {
  const parts = [];
  if (d.totalBytes > 0) {
    parts.push(`${Math.round(d.percent || 0)}${tr("%", " %")}`);
    parts.push(`${fmtBytes(d.downloadedBytes || 0)} / ${fmtBytes(d.totalBytes)}`);
  } else if (d.downloadedBytes > 0) {
    parts.push(fmtBytes(d.downloadedBytes));
  } else if (d.status) {
    parts.push(d.status);
  }
  if (d.speedMbs > 0) parts.push(`${num(d.speedMbs)} MB/s`);
  if (d.etaSeconds > 0) parts.push(tr(`about ${num(Math.max(1, d.etaSeconds / 60))} min left`, `noch etwa ${num(Math.max(1, d.etaSeconds / 60))} Min.`));
  return `<div class="bar"><i style="width:${d.percent || 0}%"></i></div><div class="muted">${esc(parts.join(" · "))}</div>`;
}

function activeDownloadBannerHTML() {
  const d = state.download;
  if (!d?.active) return "";
  const totalTxt = d.totalBytes > 0 ? ` (${fmtBytes(d.totalBytes)})` : "";
  return `<section class="panel dl-banner"><p><strong>${tr("Downloading", "Download läuft")}:</strong> ${esc(d.fileName)}${esc(totalTxt)} · <span class="muted">${esc(d.repoId)}</span></p>${downloadBarHTML(d)}<div class="actions"><button class="link" data-act="cancelDownload">${tr("Cancel download", "Download abbrechen")}</button></div></section>`;
}

function hfFilesHTML(repoId, opts = {}) {
  const { recommendedFile = "", showRepoLink = false } = opts;
  const entry = state.hfFiles[repoId];
  if (!entry || entry.loading) return `<div class="hf-files"><p class="muted">${tr("Loading .basalt files …", "Lade .basalt-Dateien …")}</p></div>`;
  if (entry.error) return `<div class="hf-files"><p class="muted">${esc(entry.error)}</p></div>`;
  const files = entry.files || [];
  if (!files.length) return `<div class="hf-files"><p class="muted">${tr("No .basalt files found in this repository.", "Keine .basalt-Dateien in diesem Repository gefunden.")}</p></div>`;
  const summary = summarizeFilesList(files);
  const rangeTxt = files.length > 1 || files.some((f) => f.partsCount > 1) ? fmtSizeRange(summary.minSizeBytes, summary.maxSizeBytes) : "";
  const headInfo = [versionsLabel(summary.versionCount, summary.basaltCount), rangeTxt].filter(Boolean).join(" · ");
  const headHTML = `<div class="hf-files-head"><span class="muted">${esc(headInfo)}</span>${showRepoLink ? `<button class="link" data-act="open" data-arg="${esc(`https://huggingface.co/${repoId}`)}">Hugging Face</button>` : ""}</div>`;
  const d = state.download;
  return `<div class="hf-files">${headHTML}<ul>${files.map((f) => {
    const fileName = f.fileName || f.path.split("/").pop();
    const active = d?.active && d.repoId === repoId && d.fileName === fileName;
    const installed = f.installed || state.models.some((m) => m.fileName.toLowerCase() === fileName.toLowerCase());
    const isRec = recommendedFile && fileName.toLowerCase() === recommendedFile.toLowerCase();
    const partNote = f.partsCount > 1 ? `<div class="muted hf-part-note">${esc(tr(`Part ${f.partNum} of ${f.partsCount} · Total ${fmtBytes(f.groupSizeBytes)}`, `Teil ${f.partNum} von ${f.partsCount} · Gesamt ${fmtBytes(f.groupSizeBytes)}`))}</div>` : "";
    const button = installed ? `<span class="size">${tr("Installed", "Vorhanden")}</span>`
      : active ? `<button class="btn load" data-act="cancelDownload">${tr("Cancel", "Abbrechen")}</button>`
      : `<button class="btn primary load" data-act="downloadHF" data-arg="${esc(`${repoId}|${f.path}`)}" ${d?.active ? "disabled" : ""}>${tr("Download", "Laden")}</button>`;
    return `<li><div class="text"><div class="hf-file-row-top"><span class="mono">${esc(f.path)}</span>${isRec ? `<span class="hf-badge">${tr("Recommended", "Empfohlen")}</span>` : ""}</div>${partNote}${active ? downloadBarHTML(d) : ""}</div><span class="size">${esc(fmtFileSize(f))}</span>${button}</li>`;
  }).join("")}</ul></div>`;
}

function hfTabHTML() {
  const sortSeg = segHTML("hfSort", [["downloads", tr("Popular", "Beliebt")], ["lastModified", tr("Newest", "Neueste")]], state.hfSort, state.hfLoading);
  const directMeta = state.hfDirectRepo ? state.hfRepoMeta[state.hfDirectRepo] : null;
  const directSub = directMeta?.basaltCount
    ? [versionsLabel(directMeta.versionCount, directMeta.basaltCount), fmtSizeRange(directMeta.minSizeBytes, directMeta.maxSizeBytes)].filter(Boolean).join(" · ")
    : tr("Direct Hugging Face repository", "Direktes Hugging-Face-Repository");
  const directBlock = state.hfDirectRepo && !state.hfResults.some((r) => r.repoId.toLowerCase() === state.hfDirectRepo.toLowerCase())
    ? `<ul class="rows"><li class="hf-repo"><div class="hf-repo-head"><div class="text"><div class="name">${esc(state.hfDirectRepo)}</div><div class="muted">${esc(directSub)}</div></div><button class="link" data-act="open" data-arg="${esc(`https://huggingface.co/${state.hfDirectRepo}`)}">Hugging Face</button></div>${hfFilesHTML(state.hfDirectRepo)}</li></ul>`
    : "";
  const repoRow = (r) => {
    const open = state.hfOpenRepo === r.repoId;
    const cachedMeta = state.hfRepoMeta[r.repoId];
    const basaltCount = cachedMeta?.basaltCount || r.basaltCount || 0;
    const verCount = cachedMeta?.versionCount || r.versionCount || basaltCount;
    const minB = cachedMeta?.minSizeBytes || r.minSizeBytes || 0;
    const maxB = cachedMeta?.maxSizeBytes || r.maxSizeBytes || 0;
    const rangeTxt = fmtSizeRange(minB, maxB);
    const meta = [versionsLabel(verCount, basaltCount), r.downloads ? `${num(r.downloads)} ${tr("downloads", "Downloads")}` : "", r.likes ? `${num(r.likes)} ${tr("likes", "Likes")}` : ""].filter(Boolean).join(" · ");
    const sizeTip = rangeTxt
      ? (verCount > 1 ? tr("Download size range across available versions in this repository.", "Downloadgrößen-Spanne der verfügbaren Versionen in diesem Repository.") : tr("Total download size of this model.", "Gesamte Downloadgröße dieses Modells."))
      : tr("Loading file sizes from Hugging Face …", "Dateigrößen werden von Hugging Face geladen …");
    const sizeHTML = rangeTxt
      ? `<span class="hf-size"${tipAttr(sizeTip)}>${esc(rangeTxt)}</span>`
      : `<span class="hf-size loading"${tipAttr(sizeTip)}>…</span>`;
    const toggleLabel = open ? tr("Hide", "Ausblenden") : verCount > 1 ? tr("Versions", "Versionen") : tr("Files", "Dateien");
    return `<li class="hf-repo"><div class="hf-repo-head"><div class="text"><div class="name">${esc(r.repoId)}</div><div class="muted">${esc(meta)}</div></div>
      ${sizeHTML}
      <button class="link" data-act="open" data-arg="${esc(r.url)}">HF</button>
      <button class="btn" data-act="toggleHFRepo" data-arg="${esc(r.repoId)}">${toggleLabel}</button></div>
      ${open ? hfFilesHTML(r.repoId) : ""}</li>`;
  };
  let body = "";
  if (state.hfError) body = `<p class="muted">${esc(state.hfError)}</p>`;
  else if (state.hfLoading && !state.hfResults.length) body = `<p class="muted">${tr("Searching Hugging Face for .basalt models …", "Suche auf Hugging Face nach .basalt-Modellen …")}</p>`;
  else if (state.hfLoaded && !state.hfResults.length && !directBlock) body = `<p class="muted">${tr("No repositories with .basalt files found.", "Keine Repositories mit .basalt-Dateien gefunden.")}</p>`;
  else if (state.hfResults.length) body = `<ul class="rows">${state.hfResults.map(repoRow).join("")}</ul>`;

  return `<p class="lede">${tr("Search all Basalt models on Hugging Face, or paste a repository (owner/repo) or URL to load its files directly.", "Suche alle Basalt-Modelle auf Hugging Face oder füge ein Repository (Besitzer/Repo) bzw. eine URL ein, um die Dateien direkt zu laden.")}</p>
    <div class="panel hf-warn"><p class="warn-note">${tr("Third-party uploads: Hugging Face results are community models and are not vetted by Basalt or Basalt Manager. Only download packs from authors you trust — unofficial files may not load or may behave unexpectedly.", "Drittanbieter-Modelle: Die Hugging-Face-Suche zeigt Community-Uploads, die weder von Basalt noch vom Basalt Manager geprüft werden. Lade nur Packs von Autoren, denen du vertraust — inoffizielle Dateien starten möglicherweise nicht oder verhalten sich unerwartet.")}</p></div>
    <div class="hf-bar"><input id="hf-query" class="field" type="search" value="${esc(state.hfQuery)}" placeholder="${tr("Search (e.g. qwen4, mistral) or paste owner/repo / URL", "Suchen (z. B. qwen4, mistral) oder Besitzer/Repo / URL einfügen")}" autocomplete="off"><button class="btn primary" data-act="hfSearch" ${state.hfLoading ? "disabled" : ""}>${state.hfLoading ? tr("Searching …", "Suche …") : tr("Search", "Suchen")}</button></div>
    <div class="hf-tools">${sortSeg}<span class="muted">${state.hfResults.length ? tr(`${state.hfResults.length} repositories with .basalt files`, `${state.hfResults.length} Repositories mit .basalt-Dateien`) : ""}</span></div>
    ${directBlock}${body}`;
}

function addHTML() {
  const hw = state.hardware;
  const tabSeg = segHTML("addTab", [["catalog", tr("Recommended", "Empfohlen")], ["hf", "Hugging Face"]], state.addTab, false);
  const header = `<header class="head"><div class="head-row"><h1>${tr("Add model", "Modell hinzufügen")}</h1><div class="actions">${tabSeg}${state.addTab === "catalog" ? `<button class="btn" data-act="reloadCatalog" ${state.reloadingCatalog ? "disabled" : ""}>${state.reloadingCatalog ? tr("Refreshing …", "Wird aktualisiert …") : tr("Refresh list", "Liste aktualisieren")}</button>` : ""}</div></div></header>`;
  const dlBanner = activeDownloadBannerHTML();
  if (state.addTab === "hf") {
    return `<div class="page">${header}${dlBanner}${hfTabHTML()}</div>`;
  }
  const good = state.catalog.filter((c) => c.repoId && (c.fitLevel === "ideal" || c.fitLevel === "tight"));
  const rest = state.catalog.filter((c) => !good.includes(c));
  const d = state.download;
  const row = (c) => {
    const active = d?.active && d.repoId === c.repoId && d.fileName === c.defaultFile;
    const open = state.catOpenId === c.id;
    const cachedMeta = c.repoId ? state.hfRepoMeta[c.repoId] : null;
    const verCount = cachedMeta?.versionCount || c.versionCount || 0;
    const basaltCount = cachedMeta?.basaltCount || (c.packs?.length || 0);
    const metaParts = [];
    if (c.defaultFile) metaParts.push(c.defaultFile);
    if (verCount > 1) metaParts.push(versionsLabel(verCount, basaltCount));
    const rangeTxt = cachedMeta?.minSizeBytes > 0 ? fmtSizeRange(cachedMeta.minSizeBytes, cachedMeta.maxSizeBytes) : "";
    if (verCount > 1 && rangeTxt) metaParts.push(rangeTxt);
    const metaHTML = metaParts.length ? `<div class="muted cat-meta">${esc(metaParts.join(" · "))}</div>` : "";
    const versionsBtn = c.repoId
      ? `<button class="link cat-versions-btn" data-act="toggleCatalogRepo" data-arg="${esc(c.id)}"${tipAttr(tr("Show all .basalt versions and download sizes on Hugging Face.", "Alle .basalt-Versionen und Downloadgrößen auf Hugging Face anzeigen."))}>${open ? tr("Hide", "Ausblenden") : verCount > 1 ? tr(`${verCount} versions`, `${verCount} Versionen`) : tr("HF files", "HF-Dateien")}</button>`
      : "";
    const button = c.installed ? `<span class="size">${tr("Installed", "Vorhanden")}</span>`
      : active ? `<button class="btn load" data-act="cancelDownload">${tr("Cancel", "Abbrechen")}</button>`
      : c.repoId && c.defaultFile ? `<button class="btn primary load" data-act="download" data-arg="${esc(c.id)}" ${d?.active ? "disabled" : ""}>${tr("Download", "Laden")}</button>`
      : c.pack ? `<button class="btn load" data-act="open" data-arg="${esc(c.pack)}">${tr("Website", "Webseite")}</button>` : "";
    return `<li class="cat-item"><div class="cat-row-head"><div class="text"><div class="name">${esc(c.name)}</div><div class="muted">${esc(String(good.includes(c) ? NOTES[c.id] || c.fitText : c.fitText).replaceAll(">= ", tr("at least ", "mindestens ")))}</div>${metaHTML}${active ? downloadBarHTML(d) : ""}</div>
      <div class="cat-side">${versionsBtn}<span class="size">${c.sizeGb ? fmtGB(c.sizeGb) : ""}</span>${button}</div></div>
      ${open && c.repoId ? hfFilesHTML(c.repoId, { recommendedFile: c.defaultFile, showRepoLink: true }) : ""}</li>`;
  };
  return `<div class="page">${header}${dlBanner}<p class="lede">${tr("These models run on your PC", "Diese Modelle laufen auf deinem PC")}${hw?.gpu?.name && hw.gpu.totalMib ? tr(` with ${esc(hw.gpu.name.replace(/NVIDIA |GeForce /g, ""))}, ${Math.round(hw.gpu.totalMib / 1024)} GB, and ${Math.round(hw.ramTotalGb)} GB of usable system memory`, ` mit ${esc(hw.gpu.name.replace(/NVIDIA |GeForce /g, ""))}, ${Math.round(hw.gpu.totalMib / 1024)} GB, und ${Math.round(hw.ramTotalGb)} GB nutzbarem Arbeitsspeicher`) : ""}.</p>
    <ul class="rows">${(state.showAll ? [...good, ...rest] : good).map(row).join("")}</ul>
    <button class="link strong" style="align-self:flex-start" data-act="showAll">${state.showAll ? tr("Show only models that fit", "Nur passende zeigen") : tr("Also show models that do not fit well", "Auch Modelle zeigen, die nicht gut passen")}</button></div>`;
}

const switchHTML = (key, label, note, on, tip = "") => `<div class="row"><div class="text"><div class="name">${tipLabel(label, tip)}</div><div class="muted">${esc(note)}</div></div>
  <button class="switch" role="switch" aria-checked="${on}" aria-label="${esc(label)}" data-act="toggle" data-arg="${key}"${tipAttr(tip)}><span><i></i></span></button></div>`;

function updateRow() {
  const r = state.release, u = state.update;
  let note = tr("Updates keep your models and settings.", "Modelle und Einstellungen bleiben bei Updates erhalten.");
  let button = `<button class="btn" data-act="checkUpdate" ${state.checking ? "disabled" : ""}>${state.checking ? tr("Checking …", "Wird geprüft …") : tr("Check for updates", "Nach Updates suchen")}</button>`;
  if (u?.active) {
    note = tr(`${u.stage} ${Math.round(u.percent || 0)}%`, `${u.stage} ${Math.round(u.percent || 0)} %`);
    button = "";
  } else if (u?.error) {
    note = tr(`Update failed: ${u.error}`, `Update fehlgeschlagen: ${u.error}`);
    if (!state.hasBasalt) button = `<button class="btn primary" data-act="installBasalt">${tr("Install Basalt here", "Basalt hier installieren")}</button>`;
  } else if (!state.hasBasalt) {
    note = tr("Install Basalt into the manager folder or choose an existing folder.", "Installiere Basalt in den Manager-Ordner oder wähle einen vorhandenen Ordner.");
    button = `<button class="btn primary" data-act="installBasalt">${tr("Install Basalt here", "Basalt hier installieren")}</button>`;
  } else if (r?.error) note = tr(`Could not check for updates: ${r.error}`, `Updates konnten nicht geprüft werden: ${r.error}`);
  else if (r?.isNewer && r.asset) {
    note = tr(`${r.tagName} is available.`, `${r.tagName} ist verfügbar.`);
    button = `<button class="link" data-act="open" data-arg="${esc(r.htmlUrl)}">${tr("What's new?", "Was ist neu?")}</button><button class="btn primary" data-act="update">${tr("Update", "Aktualisieren")}</button>`;
  } else if (r && state.checked) note = tr("You have the latest version.", "Du hast die neueste Version.");
  return `<div class="row"><div class="text"><div class="name">${esc(/basalt/i.test(state.version) ? state.version : `Basalt ${state.version}`)}</div><div class="muted">${esc(note)}</div></div>${button}</div>`;
}

function managerUpdateRow() {
  const r = state.managerRelease, u = state.managerUpdate;
  let note = tr("Updates Basalt Manager and restarts it automatically.", "Aktualisiert den Basalt Manager und startet ihn automatisch neu.");
  let button = `<button class="btn" data-act="checkManagerUpdate" ${state.checkingManager ? "disabled" : ""}>${state.checkingManager ? tr("Checking …", "Wird geprüft …") : tr("Check for updates", "Nach Updates suchen")}</button>`;
  if (u?.active || u?.restarting) {
    note = tr(`${u.stage} ${Math.round(u.percent || 0)}%`, `${u.stage} ${Math.round(u.percent || 0)} %`);
    button = "";
  } else if (u?.error) note = tr(`Update failed: ${u.error}`, `Update fehlgeschlagen: ${u.error}`);
  else if (r?.error) note = tr(`Could not check for updates: ${r.error}`, `Updates konnten nicht geprüft werden: ${r.error}`);
  else if (r?.isNewer && r.exeAsset) {
    note = tr(`${r.tagName} is available.`, `${r.tagName} ist verfügbar.`);
    button = `<button class="link" data-act="open" data-arg="${esc(r.htmlUrl)}">${tr("What's new?", "Was ist neu?")}</button><button class="btn primary" data-act="updateManager">${tr("Update", "Aktualisieren")}</button>`;
  } else if (r && state.checkedManager) note = tr("You have the latest version.", "Du hast die neueste Version.");
  const title = state.appVersion ? `Basalt Manager v${state.appVersion}` : "Basalt Manager";
  return `<div class="row"><div class="text"><div class="name">${esc(title)}</div><div class="muted">${esc(note)}</div></div>${button}</div>`;
}

function fieldIsSet(f) {
  if (isPinnable(f)) return (state.form.pins || []).includes(f.key);
  if (f.plain) return String(state.form[f.key] ?? "") !== String(f.def);
  return isAdvancedFieldModified(f, state.form[f.key]);
}
function fieldAutoEffective(f) {
  const diff = state.auto[state.selected]?.diff;
  if (!diff?.length || !f.flag) return "";
  const hit = diff.find((d) => d.flag === f.flag || (f.flag === "--grammar" && d.flag === "--no-grammar"));
  return hit ? hit.effective : "";
}
function fieldValue(f) {
  if (!fieldIsSet(f)) {
    const autoVal = fieldAutoEffective(f);
    return autoVal ? `${tr("automatic", "automatisch")} (${autoVal})` : tr("automatic", "automatisch");
  }
  if (f.secret) return tr("set", "gesetzt");
  const v = state.form[f.key];
  return f.type === "checkbox" ? (v ? tr("on", "an") : tr("off", "aus")) : String(v);
}

function editorHTML(f) {
  let v = fieldIsSet(f) ? state.form[f.key] : f.base ? "" : state.form[f.key];
  if (!fieldIsSet(f) && f.key === "mediaCache") {
    v = Boolean(state.auto[state.selected]?.vision);
  }
  const id = `edit-${f.key}`;
  let input;
  if (f.type === "select") input = `<select id="${id}" class="field">${f.options.map(([o, l]) => `<option value="${esc(o)}" ${String(v ?? "") === String(o) ? "selected" : ""}>${esc(l)}</option>`).join("")}</select>`;
  else if (f.type === "checkbox") input = `<select id="${id}" class="field"><option value="1" ${v ? "selected" : ""}>${tr("on", "an")}</option><option value="" ${v ? "" : "selected"}>${tr("off", "aus")}</option></select>`;
  else input = `<input id="${id}" class="field" type="${f.type === "number" ? "number" : f.secret ? "password" : "text"}" value="${esc(v)}" placeholder="${esc(f.placeholder || "")}">`;
  return `<div class="editor"><label class="muted" for="${id}">${esc(f.hint || "")} ${f.flag ? `<span class="mono">${esc(f.flag)}</span>` : ""}</label>
    <div class="actions">${input}<button class="btn primary" data-act="apply" data-arg="${f.key}">${tr("Apply", "Übernehmen")}</button><button class="btn" data-act="edit" data-arg="">${tr("Cancel", "Abbrechen")}</button></div></div>`;
}

function activeExpertCat() {
  if (state.expertCat) return state.expertCat;
  return ALL_FIELDS.some(fieldIsSet) ? "modified" : "base";
}

function expertCatsHTML() {
  const q = state.query.trim();
  const active = q ? "" : activeExpertCat();
  const modTotal = ALL_FIELDS.filter(fieldIsSet).length;
  const pill = (id, label, count = 0) =>
    `<button class="cat-pill" data-act="expertCat" data-arg="${esc(id)}" aria-pressed="${active === id}">${esc(label)}${count > 0 ? `<span class="cat-count">${count}</span>` : ""}</button>`;
  const cats = EXPERT_CATEGORIES.map((c) => {
    const cnt = c.fields.filter(fieldIsSet).length;
    return pill(c.id, c.label, cnt);
  }).join("");
  return `${pill("modified", tr("Modified", "Geändert"), modTotal)}${cats}${pill("all", tr("All", "Alle"), 0)}`;
}

function optionsHTML() {
  const q = state.query.trim().toLowerCase();
  const cat = activeExpertCat();
  let list;
  if (q) {
    list = ALL_FIELDS.filter((f) => f.key === state.editing || `${f.label} ${f.flag} ${f.key} ${f.hint || ""}`.toLowerCase().includes(q));
  } else if (cat === "modified") {
    list = ALL_FIELDS.filter((f) => f.key === state.editing || fieldIsSet(f));
  } else if (cat === "all") {
    list = ALL_FIELDS;
  } else {
    const found = EXPERT_CATEGORIES.find((c) => c.id === cat);
    list = found ? found.fields : [];
  }
  if (!list.length) {
    return `<p class="muted">${q
      ? tr("No option with this name.", "Keine Option mit diesem Namen.")
      : tr("No expert options changed yet. Pick a category above or search for an option.", "Noch keine Experten-Optionen geändert. Wähle oben eine Kategorie oder suche nach einer Option.")}</p>`;
  }
  return `<ul class="options">${list.map((f) => {
    const isSet = fieldIsSet(f);
    const meta = [
      f.flag ? `<span class="mono">${esc(f.flag)}</span>` : "",
      f.badge ? `<span class="opt-badge">${esc(f.badge)}</span>` : "",
    ].filter(Boolean).join(" ");
    return `<li><div class="option"><div class="name"><div>${tipLabel(f.label, [f.hint, f.flag].filter(Boolean).join(" · "))}</div>${meta ? `<div class="option-meta">${meta}</div>` : ""}</div><span class="value${isSet ? " set" : ""}">${esc(fieldValue(f))}</span>
    <button class="link" data-act="edit" data-arg="${f.key}">${tr("Change", "Ändern")}</button>
    <button class="link" data-act="reset" data-arg="${f.key}" ${isSet ? "" : "disabled"}>${tr("Reset", "Zurücksetzen")}</button></div>${state.editing === f.key ? editorHTML(f) : ""}</li>`;
  }).join("")}</ul>`;
}

function expertFooterHTML() {
  const m = modelAt(state.selected);
  const info = m ? state.auto[m.path] : null;
  const cmdBox = m && info?.startCommand ? `<div class="cmd-box"><div class="cmd-head"><span>${tr("Start command", "Start-Befehl")} (${esc(displayName(m))})</span><button class="btn" data-act="copyStartCmd">${state.copied === "startCmd" ? tr("Copied", "Kopiert") : tr("Copy", "Kopieren")}</button></div><pre class="cmd-pre">${esc(info.startCommand)}</pre></div>` : "";
  const anySet = ALL_FIELDS.some(fieldIsSet);
  const disabled = !m ? "disabled" : "";
  return `${cmdBox}<div class="actions expert-actions">
    <button class="link strong" data-act="openInspector" data-arg="diff" ${disabled}${tipAttr(tr("Shows every optimization and change compared to Basalt's defaults.", "Zeigt jede Optimierung und Änderung gegenüber den Basalt-Standardwerten."))}>${tr("Changes & optimizations", "Abweichungen & Optimierungen")}</button>
    <button class="link strong" data-act="openInspector" data-arg="cmd" ${disabled}${tipAttr(tr("Shows the start command line, expanded direct CLI command, and gui_active.json.", "Zeigt die Start-Befehlszeile, den vollständigen direkten CLI-Befehl und gui_active.json."))}>${tr("Start command & config", "Start-Befehl & Konfiguration")}</button>
    ${anySet ? `<button class="link" data-act="resetAllExpert">${tr("Reset all expert options", "Alle Experten-Optionen zurücksetzen")}</button>` : ""}
  </div>`;
}

// The search field is static so typing never loses its place; #options redraws.
function settingsHTML() {
  return `<div class="page"><h1>${tr("Settings", "Einstellungen")}</h1><div class="rows">
    <section class="choices access" aria-label="${tr("Access", "Zugriff")}">${accessHTML(false)}<p class="muted">${tr("Applies to all models from the next start.", "Gilt für alle Modelle ab dem nächsten Start.")}</p></section>
    ${switchHTML("idle", tr("Free graphics memory when idle", "Grafikspeicher bei Pausen freigeben"), tr("After 10 minutes without a request, for example for gaming.", "Nach 10 Minuten ohne Anfrage, zum Beispiel zum Spielen."), state.form.idleUnload > 0, tr("Unloads model weights from VRAM after 10 minutes of inactivity. The next request reloads the model automatically.", "Entlädt die Modellgewichte nach 10 Minuten Inaktivität aus dem VRAM. Die nächste Anfrage lädt es automatisch neu."))}
    <div class="row"><div class="text"><div class="name">${tr("Language", "Sprache")}</div></div>${segHTML("lang", [["en", "English"], ["de", "Deutsch"]], lang, state.starting || state.stopping || state.tune?.active || state.update?.active || state.managerUpdate?.active)}</div>
    <div class="row"><div class="text"><div class="name">${tr("Models folder", "Modellordner")}</div><div class="muted">${esc(state.modelsDir)}</div></div><button class="link" data-act="reloadModels" ${state.reloadingModels ? "disabled" : ""}>${state.reloadingModels ? tr("Reloading …", "Lädt neu …") : tr("Reload", "Neu laden")}</button><button class="link" data-act="openModels">${tr("Open", "Öffnen")}</button><button class="btn" data-act="modelsDir">${tr("Change", "Ändern")}</button></div>
    <div class="row"><div class="text"><div class="name">${tr("Basalt folder", "Basalt-Ordner")}</div><div class="muted">${esc(state.basaltDir)}</div></div><button class="btn" data-act="basaltDir">${tr("Change", "Ändern")}</button></div>
    ${updateRow()}
    ${managerUpdateRow()}</div></div>`;
}

const EXPERT_SHELL = `<section class="expert page"><h2>${tr("For experts", "Für Experten")}</h2><label for="opt-search" class="muted">${tr("Browse by category or search any Basalt option. Changes apply to all models from the next start.", "Nach Kategorie blättern oder jede Basalt-Option per Suche ändern. Änderungen gelten für alle Modelle ab dem nächsten Start.")}</label>
  <input id="opt-search" class="field" type="text" placeholder="${tr("Search options, for example temperature", "Option suchen, zum Beispiel Temperature")}" autocomplete="off"><div id="expert-cats" class="cat-bar"></div><div id="options"></div><div id="expert-footer"></div></section>`;

// ------------------------------------------------------------------ Rendering
const drawn = new Map();

// Replaces an area only when its markup changed, and keeps the keyboard focus.
function draw(sel, html) {
  if (drawn.get(sel) === html) return;
  drawn.set(sel, html);
  const el = $(sel);
  const a = document.activeElement;
  const hadBtn = el.contains(a) && a.dataset?.act ? [a.dataset.act, a.dataset.arg || ""] : null;
  const hadInput = el.contains(a) && a.tagName === "INPUT" && a.id ? { id: a.id, value: a.value, start: a.selectionStart, end: a.selectionEnd } : null;
  el.innerHTML = html;
  if (hadInput) {
    const inp = el.querySelector(`#${CSS.escape(hadInput.id)}`);
    if (inp) {
      inp.value = hadInput.value;
      inp.focus();
      try { inp.setSelectionRange(hadInput.start, hadInput.end); } catch {}
    }
  } else if (hadBtn) {
    [...el.querySelectorAll("[data-act]")].find((b) => b.dataset.act === hadBtn[0] && (b.dataset.arg || "") === hadBtn[1])?.focus();
  }
}

function render() {
  const live = state.view === "live";
  $("#main").hidden = live;
  $("#live").hidden = !live;
  draw("#models", sideHTML());
  draw("#meters", metersHTML());
  draw("#foot", footHTML());
  const rb = $("#btn-reload-models");
  if (rb) {
    rb.disabled = state.reloadingModels || state.reloadingCatalog;
    rb.classList.toggle("spin", state.reloadingModels);
  }
  const bv = $("#brand-ver");
  if (bv) bv.textContent = state.appVersion ? `v${state.appVersion}` : "";
  if (live) {
    draw("#live-tabs", [["dashboard", tr("Load", "Auslastung")], ["monitor", tr("Requests", "Anfragen")]].map(([v, l]) => `<button data-act="liveTab" data-arg="${v}" aria-pressed="${state.liveTab === v}">${l}</button>`).join(""));
    return;
  }
  draw("#view", state.view === "settings" ? settingsHTML() : state.ready && !state.hasBasalt ? noBasaltHTML() : setupOpen() ? setupHTML() : state.view === "add" ? addHTML() : modelHTML());
  const shown = state.view === "model" && state.hasBasalt && !setupOpen() && modelAt(state.selected);
  if (shown) { setField(fieldState(shown)); paintField(); }
  $("#expert").hidden = state.view !== "settings";
  if (state.view === "settings") {
    draw("#expert-cats", expertCatsHTML());
    if (!document.activeElement?.id?.startsWith("edit-")) draw("#options", optionsHTML());
    draw("#expert-footer", expertFooterHTML());
  }
  const log = state.logOpen && state.view !== "live"; // the log takes the page's place, so the page never grows
  $("#log").hidden = !log;
  $("#view").hidden = log;
  draw("#log-head", `<h2>${tr("Log", "Protokoll")}</h2><button class="btn" data-act="copyLog">${state.copied === "log" ? tr("Copied", "Kopiert") : tr("Copy", "Kopieren")}</button><button class="btn primary" data-act="log">${tr("Close", "Schließen")}</button>`);
  syncTip();
}

function addLog(entry) {
  const net = /^\[server\] network\s+(http\S+)/.exec(entry.message);
  if (net) { state.lanAddress = net[1]; render(); }
  // [server] s1 done  pp=98824/10606c 5.1s 17285t/s  tg=57 264.7t/s ...
  const done = /\bdone\s+pp=(\d+)(?:\/(\d+)c)?\s+\S+\s+([\d.]+)t\/s\s+tg=(\d+)\s+([\d.]+)t\/s/.exec(entry.message);
  if (done) {
    if (Number(done[1]) >= 500) state.lastRead = Number(done[3]); // a few tokens say nothing about reading speed
    if (Number(done[4]) >= 5) state.lastSpeed = Number(done[5]);
    render();
  }
  state.logs.push(entry);
  if (state.logs.length > 3000) state.logs.splice(0, 500);
  const box = $("#log-box");
  const atEnd = box.scrollHeight - box.scrollTop - box.clientHeight < 40;
  const line = document.createElement("div");
  line.textContent = `${entry.timestamp}  ${entry.message}`;
  if (entry.level === "err" || entry.level === "warn") line.className = entry.level;
  box.append(line);
  while (box.childElementCount > 1500) box.firstElementChild.remove();
  if (atEnd) box.scrollTop = box.scrollHeight;
}

function loadLive() {
  const frame = $("#live-frame");
  const base = state.proxyPort > 0 ? `http://127.0.0.1:${state.proxyPort}/` : webURL();
  const url = base + (state.liveTab === "monitor" ? "api-monitor" : "");
  if (frame.getAttribute("src") !== url) frame.src = url;
}

// ------------------------------------------------------------------ Actions
async function startModel(path = state.selected) {
  state.failure = null;
  state.dirty = false;
  state.lastSpeed = 0;
  state.lastRead = 0;
  state.activity = null;
  state.lanAddress = "";
  if (state.server.running) await stopModel();
  state.running = path;
  state.lastStarted = path; // an automatic restart belongs to this model too
  state.starting = true;
  render();
  try {
    state.server = await StartServer(formFor(path));
    // a key may have been generated for the home network
    if (state.server.apiKey) state.form.apiKey = state.server.apiKey;
  } catch (err) {
    state.starting = false;
    state.running = "";
    if (!state.failure) state.failure = { title: tr("Cannot start.", "Start nicht möglich."), detail: String(err), action: "" };
  }
  render();
  refreshAuto(path);
}

async function stopModel() {
  state.stopping = true;
  state.starting = false;
  render();
  try {
    await StopServer();
    state.server = { ...state.server, running: false, healthState: "offline", loadPercent: 0 };
    state.running = "";
  } catch (err) {
    toast(String(err));
  }
  state.stopping = false;
  state.dirty = false;
  render();
}

async function setChoice(m, changes) {
  const info = state.auto[m.path];
  const cur = {
    maxContext: info.maxContext,
    slots: info.slots,
    vision: info.vision ? "dynamic" : "off",
    speedMode: info.speedMode || "balanced",
    learnProfile: Boolean(info.learnProfile),
    ...overrideOf(m),
    ...changes,
  };
  state.form.modelOverrides = { ...state.form.modelOverrides, [m.fileName]: cur };
  if (phaseOf(m) === "running") state.dirty = true;
  if (state.tuneDone === m.fileName) state.tuneDone = "";
  await saveForm();
  await refreshAuto(m.path);
}

const actions = {
  view(v) {
    state.view = v;
    state.logOpen = false;
    if (v === "live") loadLive();
    if (v === "settings") state.editing = "";
    render();
    $("#main").scrollTop = 0;
  },
  async pick(path) {
    if (path !== state.selected) { state.failure = null; state.tuneDone = ""; }
    state.selected = path;
    actions.view("model");
    saveForm();
    await refreshAuto(path);
  },
  async power() {
    const phase = phaseOf(modelAt(state.selected));
    if (phase === "testing") return CancelTune();
    if (phase === "running" || phase === "loading") return stopModel();
    return startModel();
  },
  restart: () => startModel(),
  async choose(arg) {
    const [key, raw] = arg.split(":");
    if (key === "lan") {
      if (state.form.lan === (raw === "1")) return;
      state.form.lan = raw === "1";
      return settingChanged(key);
    }
    if (key === "lang") return raw === lang ? undefined : switchLanguage(raw, state.logs);
    if (key === "addTab") {
      if (state.addTab === raw) return;
      state.addTab = raw;
      render();
      if (raw === "hf" && !state.hfLoaded && !state.hfLoading) await runHFSearch();
      return;
    }
    if (key === "hfSort") {
      if (state.hfSort === raw) return;
      state.hfSort = raw;
      render();
      await runHFSearch();
      return;
    }
    const m = modelAt(state.selected);
    const val = key === "vision" || key === "speedMode" ? raw : Number(raw);
    await setChoice(m, { [key]: val });
  },
  async toggleLearnProfile() {
    const m = modelAt(state.selected), info = state.auto[m.path];
    if (!m || !info) return;
    await setChoice(m, { learnProfile: !info.learnProfile });
  },
  async fixWarnings() {
    const m = modelAt(state.selected);
    if (!m) return;
    state.form.spec = "";
    state.form.residentBudgetGib = "";
    state.form.kvPool = "";
    await ResetModelTuning(m.fileName);
    if (state.server.running) state.dirty = true;
    await saveForm();
    await refreshAuto(m.path);
    toast(tr("Cleared old bottleneck settings for this model.", "Bremsende Alt-Einstellungen wurden entfernt."));
  },
  async fixPort() {
    state.form.port = state.failure.port;
    SetMonitorPort(state.form.port);
    await saveForm();
    await startModel();
  },
  async fixSmaller() {
    const m = modelAt(state.selected), info = state.auto[m.path];
    if (info.slots > 1) await setChoice(m, { slots: Math.max(1, Math.floor(info.slots / 2)) });
    else await setChoice(m, { maxContext: Math.max(16384, Math.floor(info.maxContext / 2)) });
    await startModel();
  },
  async tune() {
    const m = modelAt(state.selected);
    if (phaseOf(m) === "testing") return CancelTune();
    const other = state.server.running;
    const choice = await ask({
      title: tr("Start a test run?", "Testlauf starten?"),
      text: m.dense ? tr(`This model has no experts that could be divided between VRAM and RAM. It is always completely on the card, so the test only measures the speed.\n\nThe quick measurement uses Basalt's own benchmarks, the long-text test reads very long texts.${other ? "\n\nThe running model is stopped for this." : ""}`, `Dieses Modell hat keine Experten, die sich auf VRAM und RAM aufteilen ließen. Es liegt immer komplett auf der Karte, der Test misst deshalb nur das Tempo.\n\nDie Schnellmessung nutzt Basalts eigene Benchmarks, der Langtext-Test liest sehr lange Texte ein.${other ? "\n\nDas laufende Modell wird dafür beendet." : ""}`)
        : tr(`Quick tuning (~2–4 min) benchmarks CPU threads, prompt CPU share and adaptive swaps on real fixtures.\n\nLong-text test checks very long prompts, the VRAM expert split and the RAM: whether a stored RAM budget is still needed and what turning pictures off would bring (takes longer).${other ? "\n\nThe running model is stopped for this." : ""}`, `Schnell-Optimierung (~2–4 Min.) misst CPU-Threads, Prefill-Anteil und Adaptive Swaps auf echten Benchmarks.\n\nLangtext-Test prüft sehr lange Texte, die VRAM-Experten-Aufteilung und den RAM: ob ein gespeichertes RAM-Budget noch nötig ist und was es ohne Bilder brächte (dauert länger).${other ? "\n\nDas laufende Modell wird dafür beendet." : ""}`),
      ok: m.dense ? tr("Quick measurement", "Schnellmessung") : tr("Quick tuning", "Schnell-Optimierung"),
      alt: tr("Long-text test", "Langtext-Test"),
    });
    if (choice !== "yes" && choice !== "alt") return;
    const mode = choice === "alt" ? "full" : "quick";
    state.failure = null;
    state.tuneDone = "";
    state.tune = { active: true, fileName: m.fileName, mode, variant: 1, variants: 1, phase: 0, stepLabel: "" };
    state.running = "";
    render();
    try {
      await StartTuneMode(formFor(m.path), mode);
    } catch (err) {
      state.tune = null;
      toast(String(err));
      render();
    }
  },
  async details() {
    await openInspector("diff");
  },
  openInspector(tab) {
    openInspector(tab || "diff");
  },
  openExpert() {
    state.view = "settings";
    state.logOpen = false;
    state.editing = "";
    render();
    requestAnimationFrame(() => $("#expert")?.scrollIntoView({ behavior: "smooth", block: "start" }));
  },
  expertCat(catId) {
    state.query = "";
    const inp = $("#opt-search");
    if (inp) inp.value = "";
    state.expertCat = catId;
    state.editing = "";
    render();
  },
  copyStartCmd() {
    const cmd = state.auto[state.selected]?.startCommand || "";
    if (cmd) copy("startCmd", cmd);
  },
  async resetAllExpert() {
    const yes = await ask({
      title: tr("Reset all expert options?", "Alle Experten-Optionen zurücksetzen?"),
      text: tr("All custom expert options, pinned base settings, extra CLI flags and debug mode will return to automatic. Network access and API key stay unchanged.", "Alle eigenen Experten-Optionen, festgelegten Basiswerte, Extra-CLI-Flags und der Debug-Modus werden auf automatisch zurückgesetzt. Netzwerkzugriff und API-Schlüssel bleiben erhalten."),
      ok: tr("Reset all", "Alle zurücksetzen"),
    });
    if (!yes) return;
    state.form.pins = [];
    for (const sec of ADVANCED_SECTIONS) {
      for (const f of sec.fields) {
        state.form[f.key] = DEFAULT_ADVANCED_FORM[f.key];
      }
    }
    state.form.extraFlags = "";
    state.form.debug = false;
    state.expertCat = "";
    await settingChanged("expert");
    toast(tr("All expert options reset to automatic.", "Alle Experten-Optionen auf automatisch zurückgesetzt."));
  },
  async endApps() {
    if (state.endingApps) return;
    state.endingApps = true;
    try {
      const apps = await GetBackgroundApps();
      if (!apps.length) return toast(tr("No background apps found that could be ended.", "Keine Hintergrund-Apps gefunden, die sich beenden lassen."));
      const pick = await askApps(apps);
      if (!pick) return;
      render();
      const r = await EndBackgroundApps(pick.end.map((a) => a.id), pick.keep.map((a) => a.id));
      const freed = tr(`${num(r.gpuFreedMib)} MiB of graphics memory and ${gbExact(r.ramFreedGb)} GB of RAM are free again.`, `${num(r.gpuFreedMib)} MiB Grafikspeicher und ${gbExact(r.ramFreedGb)} GB Arbeitsspeicher sind wieder frei.`);
      if (r.failed.length) await ask({ title: tr("Some programs are still running", "Einige Programme laufen noch"), text: r.ended.length ? freed : "", list: r.failed, cancel: "" });
      else toast(freed);
      if (state.failure?.shortMib && r.gpuFreedMib >= state.failure.shortMib) state.failure = null;
    } catch (err) {
      toast(String(err));
    } finally {
      state.endingApps = false;
      render();
    }
  },
  async deleteModel() {
    const m = modelAt(state.selected);
    if (!m || phaseOf(m) !== "idle") return;
    const size = gbExact(m.sizeGb);
    const parts = m.partsCount > 1 ? tr(` in ${m.partsCount} files`, ` in ${m.partsCount} Dateien`) : "";
    const yes = await ask({
      title: tr(`Delete ${displayName(m)}?`, `${displayName(m)} löschen?`),
      text: tr(`${m.fileName}\n${size} GB${parts} will be deleted from the SSD for good, not moved to the recycle bin. The measured speeds and learned values for this model are removed too.\n\nTo use it again, you have to download it again.`, `${m.fileName}\n${size} GB${parts} werden endgültig von der SSD gelöscht, nicht in den Papierkorb verschoben. Auch die Messwerte und gelernten Werte zu diesem Modell werden entfernt.\n\nWillst du es wieder nutzen, musst du es neu herunterladen.`),
      ok: tr("Delete for good", "Endgültig löschen"),
    });
    if (!yes) return;
    try {
      await DeleteModel(m.path);
      toast(tr(`${displayName(m)} was deleted. ${size} GB are free again.`, `${displayName(m)} wurde gelöscht. ${size} GB sind wieder frei.`));
    } catch (err) {
      toast(String(err));
    }
    render();
  },
  pauseField() { pauseField(!fieldPaused()); render(); },
  log() { state.logOpen = !state.logOpen; render(); $("#log-box").scrollTop = 1e9; },
  copyLog: () => copy("log", state.logs.slice(-400).map((l) => `${l.timestamp} ${l.message}`).join("\n")),
  copyAddr: () => copy("addr", address()),
  copyLan: () => copy("lan", state.lanAddress),
  copyKey: () => copy("key", currentKey()),
  showKey() { state.showKey = !state.showKey; render(); },
  async changeKey() {
    const v = await askKey();
    if (v === null || v === state.form.apiKey) return;
    state.form.apiKey = v;
    await settingChanged("apiKey");
  },
  chat: () => OpenExternalURL(webURL()),
  open: (url) => OpenExternalURL(url),
  liveTab(t) { state.liveTab = t; loadLive(); render(); },
  showAll() { state.showAll = !state.showAll; render(); },
  async download(id) {
    const c = state.catalog.find((x) => x.id === id);
    try {
      await DownloadModel(c.repoId, c.defaultFile);
    } catch (err) {
      toast(String(err));
    }
  },
  async downloadHF(arg) {
    const sep = arg.indexOf("|");
    if (sep <= 0) return;
    const repoId = arg.slice(0, sep);
    const filePath = arg.slice(sep + 1);
    try {
      await DownloadModel(repoId, filePath);
    } catch (err) {
      toast(String(err));
    }
  },
  async hfSearch() {
    const input = $("#hf-query");
    if (input) state.hfQuery = input.value;
    const direct = parseHFRepoInput(state.hfQuery);
    if (direct) {
      state.hfDirectRepo = direct;
      state.hfOpenRepo = direct;
      render();
      await loadHFFiles(direct, true);
      return;
    }
    state.hfDirectRepo = "";
    await runHFSearch();
  },
  async toggleHFRepo(repoId) {
    if (state.hfOpenRepo === repoId) {
      state.hfOpenRepo = "";
      render();
      return;
    }
    state.hfOpenRepo = repoId;
    render();
    await loadHFFiles(repoId, false);
  },
  async toggleCatalogRepo(id) {
    if (state.catOpenId === id) {
      state.catOpenId = "";
      render();
      return;
    }
    const c = state.catalog.find((x) => x.id === id);
    if (!c?.repoId) return;
    state.catOpenId = id;
    render();
    await loadHFFiles(c.repoId, false);
  },
  cancelDownload: () => CancelDownload(),
  async toggle(key) {
    if (key === "idle") state.form.idleUnload = state.form.idleUnload > 0 ? 0 : 600;
    if (state.server.running) state.dirty = true;
    render();
    await saveForm();
  },
  openModels: () => OpenModelsDir(),
  async reloadModels() {
    if (state.reloadingModels) return;
    state.reloadingModels = true;
    render();
    try {
      const models = await ReloadLocalModels();
      state.auto = {};
      setModels(models);
      toast(models.length === 1
        ? tr("Found 1 local model.", "1 lokales Modell gefunden.")
        : tr(`Found ${models.length} local models.`, `${models.length} lokale Modelle gefunden.`));
    } catch (err) {
      toast(tr(`Could not reload models: ${err}`, `Modelle konnten nicht neu geladen werden: ${err}`));
    }
    state.reloadingModels = false;
    render();
  },
  async reloadCatalog() {
    if (state.reloadingCatalog) return;
    state.reloadingCatalog = true;
    render();
    try {
      const res = await RefreshCatalog();
      state.catalog = res.catalog || [];
      state.auto = {};
      setModels(res.localModels || []);
      if (res.online) {
        toast(tr(`Model list updated (${state.catalog.length} models).`, `Modellliste aktualisiert (${state.catalog.length} Modelle).`));
      } else {
        toast(tr("Could not reach GitHub; reloaded local list.", "GitHub nicht erreichbar; lokale Liste neu geladen."));
      }
    } catch (err) {
      toast(tr(`Could not refresh model list: ${err}`, `Modellliste konnte nicht aktualisiert werden: ${err}`));
    }
    state.reloadingCatalog = false;
    render();
  },
  async modelsDir() {
    const dir = await ChooseModelsDir();
    if (dir) { state.modelsDir = dir; setModels(await ReloadLocalModels()); }
  },
  openBin: () => OpenBasaltBinDir(),
  async installBasalt() {
    state.update = { active: true, stage: tr("Checking latest Basalt release …", "Suche neuestes Basalt-Release …"), percent: 1 };
    render();
    try {
      await StartBasaltUpdate();
    } catch (err) {
      state.update = { active: false, error: String(err) };
      render();
      toast(String(err));
    }
  },
  async setupPython() {
    state.settingUp = true;
    render();
    try { await RunPipRequirements(); } catch (err) { state.settingUp = false; render(); toast(String(err)); }
  },
  async setupCheck() {
    await checkSetup();
    toast(state.setup.length ? tr("Something is still missing.", "Es fehlt noch etwas.") : tr("Everything is there.", "Alles ist da."));
  },
  setupSkip() { state.setup = []; render(); },
  async basaltDir() {
    try {
      if (await ChooseBasaltDir()) { await loadBundle(); await checkSetup(); state.release = await CheckForUpdates(); render(); }
    } catch (err) {
      toast(String(err));
    }
  },
  async checkUpdate() {
    state.checking = true;
    render();
    try { state.release = await CheckForUpdates(); state.checked = true; } catch (err) { state.release = { error: String(err) }; }
    state.checking = false;
    render();
  },
  async update() {
    const r = state.release;
    if (!(await ask({ title: tr(`Update to ${r.tagName}?`, `Auf ${r.tagName} aktualisieren?`), text: tr(`This downloads ${num(r.asset.size / 1e6)} MB. Your models and settings are kept.${state.server.running ? "\n\nThe running model is stopped for this." : ""}`, `Es werden ${num(r.asset.size / 1e6)} MB geladen. Deine Modelle und Einstellungen bleiben erhalten.${state.server.running ? "\n\nDas laufende Modell wird dafür beendet." : ""}`), ok: tr("Update", "Aktualisieren") }))) return;
    if (state.server.running) await stopModel();
    try { await StartBasaltUpdate(); } catch (err) { toast(String(err)); }
  },
  async checkManagerUpdate() {
    state.checkingManager = true;
    render();
    try { state.managerRelease = await CheckForManagerUpdates(); state.checkedManager = true; } catch (err) { state.managerRelease = { error: String(err) }; }
    state.checkingManager = false;
    render();
  },
  async updateManager() {
    const r = state.managerRelease;
    if (!r?.exeAsset) return;
    if (!(await ask({
      title: tr(`Update Basalt Manager to ${r.tagName}?`, `Basalt Manager auf ${r.tagName} aktualisieren?`),
      text: tr(`This downloads ${num(r.exeAsset.size / 1e6)} MB, checks the SHA-256 hash and restarts Basalt Manager.${state.server.running ? "\n\nThe running model is stopped for this." : ""}`, `Es werden ${num(r.exeAsset.size / 1e6)} MB geladen, die SHA-256-Prüfsumme geprüft und der Basalt Manager neu gestartet.${state.server.running ? "\n\nDas laufende Modell wird dafür beendet." : ""}`),
      ok: tr("Update & restart", "Aktualisieren & neu starten"),
    }))) return;
    if (state.server.running) await stopModel();
    try { await StartManagerUpdate(); } catch (err) { toast(String(err)); }
  },
  edit(key) {
    state.editing = key;
    document.activeElement?.blur();
    render();
    $(`#edit-${key}`)?.focus();
  },
  async apply(key) {
    const f = ALL_FIELDS.find((x) => x.key === key);
    let v = $(`#edit-${key}`).value.trim();
    if (v === "" && f.type !== "select" && f.type !== "checkbox") return actions.reset(key);
    if (f.type === "checkbox") v = v === "1";
    else if ((f.base || f.plain) && f.type === "number") v = Math.max(0, parseInt(v, 10) || 0);
    state.form[key] = v;
    if (isPinnable(f)) state.form.pins = [...new Set([...(state.form.pins || []), key])];
    await settingChanged(key);
  },
  async reset(key) {
    const f = ALL_FIELDS.find((x) => x.key === key);
    if (isPinnable(f)) {
      state.form.pins = (state.form.pins || []).filter((p) => p !== key);
      if (f.key === "mediaCache") state.form.mediaCache = false;
    } else {
      state.form[key] = f.plain ? f.def : DEFAULT_ADVANCED_FORM[key];
    }
    await settingChanged(key);
  },
  async preview() {
    await openInspector("cmd");
  },
};

function srcLabel(src) {
  return {
    auto: tr("App optimization", "App-Optimierung"),
    learned: tr("Learned", "Gelernt"),
    user: tr("Manual", "Manuell"),
    fit: tr("Adapted", "Anpassung"),
  }[src] || src;
}

function scopeLabel(scope) {
  return {
    model: tr("model", "Modell"),
    engine: "engine",
    server: "server",
    cli: "CLI",
  }[scope] || scope;
}

async function openInspector(initialTab = "diff") {
  const m = modelAt(state.selected);
  if (!m) return;
  let p;
  try {
    p = await PreviewConfig(formFor(state.selected));
  } catch (err) {
    toast(String(err));
    return;
  }
  const info = state.auto[state.selected] || {};
  const diff = p.diff || [];
  let tab = initialTab;
  let filter = "all";
  let copiedKey = "";
  const d = $("#dialog");
  d.classList.add("wide");

  const copyInline = async (key, text) => {
    try {
      await navigator.clipboard.writeText(text);
      copiedKey = key;
      paint();
      setTimeout(() => { if (copiedKey === key && d.open) { copiedKey = ""; paint(); } }, 1600);
    } catch (err) {
      toast(tr(`Copying did not work: ${err}`, `Kopieren hat nicht geklappt: ${err}`));
    }
  };

  const paint = () => {
    const counts = { all: diff.length, auto: 0, learned: 0, user: 0, fit: 0 };
    for (const item of diff) {
      if (counts[item.source] !== undefined) counts[item.source]++;
    }
    const visible = filter === "all" ? diff : diff.filter((x) => x.source === filter);
    const filterPill = (id, label) =>
      `<button class="cat-pill" data-insp-filter="${id}" aria-pressed="${filter === id}">${esc(label)}<span class="cat-count">${counts[id]}</span></button>`;
    const diffHTML = `
      <div class="cat-bar diff-filters">
        ${filterPill("all", tr("All", "Alle"))}
        ${filterPill("auto", tr("App optimization", "App-Optimierung"))}
        ${filterPill("learned", tr("Learned", "Gelernt"))}
        ${filterPill("user", tr("Manual", "Manuell"))}
        ${counts.fit > 0 ? filterPill("fit", tr("Adapted", "Anpassung")) : ""}
      </div>
      <div class="diff-list">
        ${visible.length ? visible.map((x) => `<div class="diff-row">
          <div class="diff-top"><span class="mono">${esc(x.flag)}</span><span class="diff-scope">${esc(scopeLabel(x.scope))}</span><span class="badge-src src-${esc(x.source)}">${esc(srcLabel(x.source))}</span></div>
          <div class="diff-vals"><span class="def">${esc(x.basaltDefault)}</span><span class="arrow">→</span><span class="eff">${esc(x.effective)}</span></div>
          ${x.reason ? `<div class="diff-reason">${esc(x.reason)}</div>` : ""}
        </div>`).join("") : `<p class="muted">${tr("No entries in this filter.", "Keine Einträge in diesem Filter.")}</p>`}
        ${info.planWarning || info.warnings?.length ? `<div class="diff-extra"><h3>${tr("Warnings", "Hinweise")}</h3><ul>${info.planWarning ? `<li><strong>${esc(info.planWarning)}</strong></li>` : ""}${(info.warnings || []).map((w) => `<li>${esc(w)}</li>`).join("")}</ul></div>` : ""}
        ${info.measurement?.variants?.length ? `<div class="diff-extra"><h3>${tr("Last test run", "Letzter Testlauf")}</h3><ul>${info.measurement.variants.map((v) => `<li>${esc(variantText(v, m.dense))}</li>`).join("")}</ul></div>` : ""}
      </div>`;

    const copyBtn = (key) => `<button class="btn" data-insp-copy="${key}">${copiedKey === key ? tr("Copied", "Kopiert") : tr("Copy", "Kopieren")}</button>`;
    const maskedNote = p.directCommand?.includes("***")
      ? `<p class="muted cmd-note">${tr("The API key is masked as *** for security.", "Der API-Schlüssel ist aus Sicherheitsgründen als *** maskiert.")}</p>`
      : "";
    const cmdHTML = `<div class="diff-list cmd-sections">
      <div class="cmd-box"><div class="cmd-head"><span>${tr("Start command line (as launched by the app)", "Start-Befehlszeile (wie die App startet)")}</span>${copyBtn("start")}</div><pre class="cmd-pre">${esc(p.startCommand || "")}</pre></div>
      <div class="cmd-box"><div class="cmd-head"><span>${tr("Direct CLI command (all options expanded)", "Direkter CLI-Befehl (alle Optionen ausgeschrieben)")}</span>${copyBtn("direct")}</div><pre class="cmd-pre">${esc(p.directCommand || "")}</pre>${maskedNote}</div>
      <div class="cmd-box"><div class="cmd-head"><span>${tr("Configuration (gui_active.json)", "Konfiguration (gui_active.json)")}</span>${copyBtn("json")}</div><pre class="cmd-pre">${esc(p.json || "")}</pre></div>
    </div>`;

    d.innerHTML = `<div class="insp-head"><h2>${esc(displayName(m))}</h2>
      <div class="seg">
        <button data-insp-tab="diff" aria-pressed="${tab === "diff"}">${tr("Changes & optimizations", "Änderungen & Optimierungen")} (${diff.length})</button>
        <button data-insp-tab="cmd" aria-pressed="${tab === "cmd"}">${tr("Start command & JSON", "Start-Befehl & JSON")}</button>
      </div></div>
      ${tab === "diff" ? diffHTML : cmdHTML}
      <div class="actions">
        <button class="btn" value="expert" style="margin-right:auto">${tr("Expert settings", "Experten-Einstellungen")}</button>
        ${info.hasLearned ? `<button class="btn outline" value="resetLearned">${tr("Reset learned values", "Gelernte Werte zurücksetzen")}</button>` : ""}
        <button class="btn primary" value="close">${tr("Close", "Schließen")}</button>
      </div>`;
  };

  paint();
  const res = await new Promise((resolve) => {
    d.onclick = (e) => {
      const tabBtn = e.target.closest("[data-insp-tab]");
      if (tabBtn) { tab = tabBtn.dataset.inspTab; paint(); return; }
      const filtBtn = e.target.closest("[data-insp-filter]");
      if (filtBtn) { filter = filtBtn.dataset.inspFilter; paint(); return; }
      const cpBtn = e.target.closest("[data-insp-copy]");
      if (cpBtn) {
        const k = cpBtn.dataset.inspCopy;
        copyInline(k, k === "start" ? p.startCommand : k === "direct" ? p.directCommand : p.json);
        return;
      }
      const b = e.target.closest("button[value]");
      if (b) d.close(b.value);
    };
    d.onclose = () => {
      d.classList.remove("wide");
      d.onclick = null;
      resolve(d.returnValue);
    };
    d.returnValue = "";
    d.showModal();
  });

  if (res === "expert") {
    actions.openExpert();
  } else if (res === "resetLearned") {
    await ResetModelTuning(m.fileName);
    if (state.server.running) state.dirty = true;
    await refreshAuto(m.path);
    toast(tr("Learned values reset.", "Gelernte Werte zurückgesetzt."));
  }
}

function parseHFRepoInput(raw) {
  const s = String(raw || "").trim();
  if (!s || /\s/.test(s)) return "";
  const m = /huggingface\.co\/([A-Za-z0-9][A-Za-z0-9._-]*\/[A-Za-z0-9][A-Za-z0-9._-]*)/.exec(s);
  if (m) return m[1].replace(/\.git$/i, "");
  const clean = s.replace(/^\/+|\/+$/g, "").replace(/\.git$/i, "");
  return /^[A-Za-z0-9][A-Za-z0-9._-]*\/[A-Za-z0-9][A-Za-z0-9._-]*$/.test(clean) ? clean : "";
}

async function runHFSearch() {
  state.hfLoading = true;
  state.hfError = "";
  render();
  try {
    const results = (await SearchHFBasaltModels(state.hfQuery, state.hfSort)) || [];
    state.hfResults = results;
    const nextMeta = { ...state.hfRepoMeta };
    for (const r of results) {
      if (r.minSizeBytes > 0) {
        nextMeta[r.repoId] = {
          basaltCount: r.basaltCount,
          versionCount: r.versionCount || r.basaltCount,
          minSizeBytes: r.minSizeBytes,
          maxSizeBytes: r.maxSizeBytes,
          sizeLabel: r.sizeLabel || fmtSizeRange(r.minSizeBytes, r.maxSizeBytes),
        };
      }
    }
    state.hfRepoMeta = nextMeta;
    state.hfLoaded = true;
  } catch (err) {
    state.hfError = String(err);
  }
  state.hfLoading = false;
  render();
}

async function loadHFFiles(repoId, force = false) {
  if (!repoId) return;
  if (!force && state.hfFiles[repoId]?.files && !state.hfFiles[repoId]?.error) return;
  state.hfFiles = { ...state.hfFiles, [repoId]: { loading: true, error: "", files: [] } };
  render();
  try {
    const files = (await FetchHFFiles(repoId)) || [];
    state.hfFiles = { ...state.hfFiles, [repoId]: { loading: false, error: "", files } };
    if (files.length) {
      state.hfRepoMeta = { ...state.hfRepoMeta, [repoId]: summarizeFilesList(files) };
    }
  } catch (err) {
    state.hfFiles = { ...state.hfFiles, [repoId]: { loading: false, error: String(err), files: [] } };
  }
  render();
}

async function settingChanged(key) {
  state.editing = "";
  document.activeElement?.blur();
  if (key === "port") SetMonitorPort(state.form.port);
  if (state.server.running) state.dirty = true;
  render();
  await saveForm();
  refreshAuto();
}

// ------------------------------------------------------------------ Backend events
function setModels(models) {
  state.models = models || [];
  const installedSet = new Set(state.models.map((m) => String(m.fileName || "").toLowerCase()));
  const openCatRepo = state.catOpenId ? (state.catalog.find((c) => c.id === state.catOpenId)?.repoId || "") : "";
  const nextHFFiles = {};
  for (const [repoId, entry] of Object.entries(state.hfFiles)) {
    if (repoId === state.hfOpenRepo || repoId === state.hfDirectRepo || repoId === openCatRepo) {
      nextHFFiles[repoId] = entry?.files
        ? { ...entry, files: entry.files.map((f) => ({ ...f, installed: installedSet.has(String(f.fileName || f.path.split("/").pop()).toLowerCase()) })) }
        : entry;
    }
  }
  state.hfFiles = nextHFFiles;
  if (!modelAt(state.selected)) state.selected = state.models[0]?.path || "";
  render();
  refreshAuto();
}

function applyServer(tel) {
  const was = state.server.running;
  state.server = tel;
  if (tel.running) {
    state.starting = false;
    if (!state.running) { // started before this window opened
      const active = String(tel.activeModel || tel.loadedModels?.[0] || "").toLowerCase();
      state.running = state.models.find((m) => String(m.alias).toLowerCase() === active)?.path || state.lastStarted;
    }
    if (tel.tokensPerS > 0) state.lastSpeed = tel.tokensPerS;
  } else if (was && !state.stopping && !state.starting) {
    state.running = "";
    $("#live-frame").removeAttribute("src");
    if (state.view === "live") state.view = "model";
  }
  render();
}

function subscribe() {
  EventsOn("log", addLog);
  EventsOn("hw:update", (hw) => { state.hardware = hw; render(); });
  EventsOn("server:state", applyServer);
  EventsOn("server:telemetry", (tel) => { if (!state.starting || tel.running) applyServer(tel); });
  EventsOn("engine:activity", (a) => {
    state.activity = { ...a, at: Date.now() };
    if (a.tokensPerS > 0) state.lastSpeed = a.tokensPerS;
    render();
  });
  EventsOn("server:failed", (f) => {
    const path = state.running;
    state.failure = f;
    state.starting = false;
    state.running = "";
    if (path) state.selected = path;
    if (state.view === "live") state.view = "model";
    render();
    checkSetup();
  });
  EventsOn("aux:state", async (on) => {
    if (on || !state.settingUp) return;
    state.settingUp = false;
    await checkSetup();
    toast(state.setup.some((i) => i.id === "python") ? tr("That did not work. The log shows why.", "Das hat nicht geklappt. Das Protokoll zeigt den Grund.") : tr("The Python packages are set up.", "Die Python-Pakete sind eingerichtet."));
  });
  EventsOn("tune:progress", async (t) => {
    state.tune = t.active ? t : null;
    if (t.done) {
      state.tuneDone = t.fileName;
      state.tuneChanged = t.changed;
      state.auto = {};
    }
    if (t.error) state.failure = { title: tr("The test run did not work.", "Der Testlauf hat nicht geklappt."), detail: t.error, action: "" };
    render();
    if (!t.active) refreshAuto();
  });
  EventsOn("download:progress", (p) => {
    state.download = p;
    if (p.done) toast(tr("The model has been downloaded.", "Das Modell ist geladen."));
    else if (p.error) toast(tr(`Download failed: ${p.error}`, `Download fehlgeschlagen: ${p.error}`));
    render();
  });
  EventsOn("config:kept", (name) => toast(tr(`The config was changed outside the manager. Kept as configs\\${name}.`, `Die Konfiguration wurde außerhalb des Managers geändert. Kopie: configs\\${name}.`)));
  EventsOn("update:progress", async (p) => {
    state.update = p;
    render();
    if (!p.done) return;
    const wasFresh = !state.hasBasalt;
    state.release = null;
    await loadBundle();
    await checkSetup();
    toast(wasFresh
      ? tr(`Basalt ${p.tag} installed.`, `Basalt ${p.tag} wurde installiert.`)
      : tr(`Basalt is now at ${p.tag}.`, `Basalt ist jetzt auf ${p.tag}.`));
    if (!wasFresh && p.reqChanged && !state.setup.some((i) => i.id === "python") && await ask({ title: tr("Update add-on packages?", "Zusatzpakete aktualisieren?"), text: tr("This Basalt version needs new Python packages for its tools.", "Diese Basalt-Version braucht neue Python-Pakete für ihre Werkzeuge."), ok: tr("Update", "Aktualisieren"), cancel: tr("Later", "Später") })) {
      state.settingUp = true;
      render();
      try { await RunPipRequirements(); } catch (err) { state.settingUp = false; render(); toast(String(err)); }
    }
  });
  EventsOn("manager:update:progress", (p) => {
    state.managerUpdate = p;
    if (p.error) toast(tr(`Manager update failed: ${p.error}`, `Manager-Update fehlgeschlagen: ${p.error}`));
    else if (p.restarting) toast(tr(`Updated to ${p.tag}. Restarting …`, `Auf ${p.tag} aktualisiert. Neustart …`));
    render();
  });
  EventsOn("version:updated", (v) => { state.version = v; refreshAuto(); });
  EventsOn("auto:plan", (path) => { if (path === state.selected) refreshAuto(path); });
  EventsOn("models:updated", setModels);
  EventsOn("catalog:updated", (c) => { state.catalog = c || []; render(); });
  EventsOn("hf:repoSizes", (updates) => {
    if (!Array.isArray(updates) || !updates.length) return;
    const nextMeta = { ...state.hfRepoMeta };
    const nextFiles = { ...state.hfFiles };
    for (const u of updates) {
      if (!u?.repoId) continue;
      nextMeta[u.repoId] = {
        basaltCount: u.basaltCount || 0,
        versionCount: u.versionCount || u.basaltCount || 0,
        minSizeBytes: u.minSizeBytes || 0,
        maxSizeBytes: u.maxSizeBytes || 0,
        sizeLabel: u.sizeLabel || fmtSizeRange(u.minSizeBytes, u.maxSizeBytes),
      };
      if (Array.isArray(u.files) && u.files.length && !nextFiles[u.repoId]?.loading) {
        nextFiles[u.repoId] = { loading: false, error: "", files: u.files };
      }
    }
    state.hfRepoMeta = nextMeta;
    state.hfFiles = nextFiles;
    render();
  });
  EventsOn("release:updated", (r) => { state.release = r; render(); });
}

// ------------------------------------------------------------------ Start
async function loadBundle() {
  const b = await GetInitialBundle();
  state.appVersion = b.appVersion || "";
  state.version = b.installedVersion;
  state.basaltDir = b.basaltDir;
  state.hasBasalt = b.hasBasalt;
  state.modelsDir = b.modelsDir;
  state.proxyPort = b.webuiProxyPort || 0;
  state.hardware = b.hardware;
  state.models = b.localModels || [];
  state.catalog = b.catalog || [];
  if (b.savedForm) {
    const saved = b.savedForm;
    Object.assign(state.form, { ...DEFAULT_ADVANCED_FORM, ...saved, modelOverrides: saved.modelOverrides || {}, pins: saved.pins || [] });
    state.selected = saved.selectedModelPaths?.[0] || "";
    if (saved.preset !== "auto") { // first start after the old interface: keep what the chosen model used
      const m = modelAt(state.selected);
      if (m && !state.form.modelOverrides[m.fileName]) {
        state.form.modelOverrides = { ...state.form.modelOverrides, [m.fileName]: { maxContext: saved.maxContext, slots: saved.slots, vision: saved.vision === "off" ? "off" : "dynamic" } };
      }
      state.form.preset = "auto";
    }
    if (state.form.port !== 8080) SetMonitorPort(state.form.port);
  }
  if (!modelAt(state.selected)) state.selected = state.models[0]?.path || "";
  state.ready = true;
  applyServer(b.server);
  if (state.running) state.selected = state.running;
  render();
  await refreshAuto();
}

async function init() {
  $("#app").innerHTML = `<div class="shell"><nav class="side" aria-label="${tr("Models", "Modelle")}"><div class="brand">${MARK}<div class="brand-text"><span>Basalt</span><small id="brand-ver"></small></div><button class="icon-btn" id="btn-reload-models" data-act="reloadModels"${tipAttr(tr("Reload local models", "Lokale Modelle neu laden"))} aria-label="${tr("Reload local models", "Lokale Modelle neu laden")}">${REFRESH_ICON}</button></div><div id="models"></div><div id="meters"></div><div id="foot"></div></nav>
    <main id="main" class="main"><div id="view"></div><div id="expert" hidden>${EXPERT_SHELL}</div>
      <section id="log" class="log"><div id="log-head" class="actions"></div><div id="log-box" class="log-box"></div></section></main>
    <section id="live" class="live" hidden><header><div id="live-tabs" class="seg"></div><button class="btn" data-act="view" data-arg="model">${tr("Back", "Zurück")}</button></header><iframe id="live-frame" title="${tr("Live view", "Live-Ansicht")}"></iframe></section></div>
    <dialog id="dialog"></dialog><div id="toast" class="toast" role="status" hidden></div><div id="tip" class="tip" role="tooltip" hidden></div>`;
  initTooltips();
  document.addEventListener("click", (e) => {
    const b = e.target.closest("[data-act]");
    if (b && !b.disabled) actions[b.dataset.act](b.dataset.arg ?? "");
  });
  $("#opt-search").addEventListener("input", (e) => { state.query = e.target.value; state.editing = ""; render(); });
  document.addEventListener("input", (e) => {
    if (e.target.id === "hf-query") state.hfQuery = e.target.value;
  });
  document.addEventListener("keydown", (e) => {
    if (e.key === "Enter" && e.target.id?.startsWith("edit-")) actions.apply(e.target.id.slice(5));
    else if (e.key === "Enter" && e.target.id === "hf-query") { e.preventDefault(); actions.hfSearch(); }
  });
  subscribe();
  keptLogs().forEach(addLog);
  render();
  try {
    await loadBundle();
    if (!state.running) checkSetup();
  } catch (err) {
    state.ready = true;
    render();
    toast(tr(`The manager could not be loaded: ${err}`, `Der Manager konnte nicht geladen werden: ${err}`));
  }
  const check = () => {
    if (!state.update?.active) CheckForUpdates().then((r) => { state.release = r; render(); }).catch(() => {});
    if (!state.managerUpdate?.active) CheckForManagerUpdates().then((r) => { state.managerRelease = r; render(); }).catch(() => {});
  };
  check();
  setInterval(check, 6 * 60 * 60 * 1000);
}

init();
