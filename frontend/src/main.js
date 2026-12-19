import "./style.css";
import { ADVANCED_SECTIONS, DEFAULT_ADVANCED_FORM, isAdvancedFieldModified } from "./optionsSchema.js";
import {
  CancelDownload, CancelTune, CheckForUpdates, ChooseBasaltDir, ChooseModelsDir, DownloadModel, GetAutoInfo,
  GetInitialBundle, OpenExternalURL, OpenModelsDir, PreviewConfig, RunPipRequirements, SaveFormState,
  ScanLocalModels, SetMonitorPort, StartBasaltUpdate, StartServer, StartTune, StopServer,
} from "../wailsjs/go/main/App";
import { fieldPaused, fieldReduced, paintField, pauseField, setField, TIERS } from "./field.js";
import { EventsOn } from "../wailsjs/runtime/runtime";

// One screen: pick a model, start it, connect to it. Everything else is worked
// out by the backend (autoconfig.go) and only shown on request.

// ------------------------------------------------------------------ State
const state = {
  view: "model", // model | add | settings | live
  liveTab: "dashboard",
  ready: false,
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
  tune: null,
  tuneDone: "", // file name of the model whose test run just finished
  models: [],
  catalog: [],
  showAll: false,
  download: null,
  release: null,
  checking: false,
  update: null,
  hardware: null,
  version: "",
  basaltDir: "",
  modelsDir: "",
  proxyPort: 0,
  query: "",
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
  { key: "kv", flag: "--kv", label: "KV cache format", type: "select", options: ["auto", "int8", "fp8", "nvfp4", "fp16", "f32", "k8v5", "k8v4"].map((v) => [v, v]), hint: "Format of the context memory. Smaller formats need less room on the card." },
  { key: "ple", flag: "--ple-io", label: "PLE-IO (n-gram table)", type: "select", options: [["auto", "auto"], ["ram", "ram"], ["direct", "direct (SSD)"]], hint: "Where the n-gram table is kept." },
  { key: "drafter", flag: "--drafter", label: "Drafter", type: "select", options: ["auto", "dflash2", "mtp", "dmtp", "off"].map((v) => [v, v]), hint: "Speculative writing. Changes only the speed, not the answers." },
  { key: "vramReserveMib", flag: "--vram-reserve-mib", label: "VRAM reserve (MiB)", type: "number", hint: "Free room on the graphics card for Windows and other programs." },
  { key: "ramReserveMib", flag: "--ram-reserve-mib", label: "RAM reserve (MiB)", type: "number", hint: "System memory that stays free for Windows." },
  { key: "cacheRamMib", flag: "--conversation-cache-mib", label: "Conversation cache RAM (MiB)", type: "number", hint: "System memory for parked conversations." },
  { key: "cacheDiskMib", flag: "--conversation-cache-disk-mib", label: "Conversation cache disk (MiB)", type: "number", hint: "SSD space for saved conversations." },
].map((f) => ({ ...f, base: true }));

const PLAIN_FIELDS = [
  { key: "port", flag: "--port", label: "Port", type: "number", def: 8080, hint: "Address of the server: 127.0.0.1 and this port." },
  { key: "apiKey", flag: "--api-key", label: "API key", type: "text", def: "", secret: true, hint: "Generated automatically when the server can be reached from the home network." },
  { key: "extraFlags", flag: "", label: "Extra CLI flags", type: "text", def: "", hint: "Appended directly to basalt.exe serve." },
  { key: "debug", flag: "--debug", label: "Debug", type: "checkbox", def: false, hint: "More detailed messages in the log." },
].map((f) => ({ ...f, plain: true }));

const ALL_FIELDS = [...BASE_FIELDS, ...PLAIN_FIELDS, ...ADVANCED_SECTIONS.flatMap((s) => s.fields)];

// Short notes for the catalog; models without one show the fit text.
const NOTES = {
  "Qwen4-35B-A3B": "Fast all-rounder, understands pictures and videos.",
  "Qwen4-35B-A3B-STQ": "Qwen in a smaller pack. Fits almost completely on a 16 GB card.",
  "Qwen4-35B-A3B-Unbound": "Qwen without built-in refusals.",
  "Qwen4-35B-A3B-Abliterated": "Qwen without built-in refusals, otherwise unchanged.",
  "Gemma-4-26B-A4B": "Fast, understands pictures.",
  "Gemma-4-12B": "Small, text only.",
  "Inkling-2-Mini": "For coding and tools, understands pictures.",
  "Qwen3.8-Flash-Next": "Large, understands pictures and videos.",
  "Mistral-5-Nano": "Large, understands pictures.",
  "Muse-Glimmer-1.5-30B": "Fast, understands pictures and videos.",
};

// ------------------------------------------------------------------ Helpers
const $ = (sel) => document.querySelector(sel);
const esc = (s) => String(s ?? "").replaceAll("&", "&amp;").replaceAll("<", "&lt;").replaceAll(">", "&gt;").replaceAll('"', "&quot;");
const num = (n) => Math.round(n).toLocaleString("en-US");
const gb = (n) => `${Math.round(n)} GB`;
const modelAt = (path) => state.models.find((m) => m.path === path);
const overrideOf = (m) => state.form.modelOverrides?.[m.fileName] || {};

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

function ask({ title, text = "", list = [], pre = "", ok = "OK", cancel = "Cancel" }) {
  const d = $("#dialog");
  d.innerHTML = `<h2>${esc(title)}</h2>${text ? `<p>${esc(text)}</p>` : ""}${list.length ? `<ul>${list.map((l) => `<li>${esc(l)}</li>`).join("")}</ul>` : ""}${pre ? `<pre>${esc(pre)}</pre>` : ""}
    <div class="actions">${cancel ? `<button class="btn" value="no">${esc(cancel)}</button>` : ""}<button class="btn primary" value="yes">${esc(ok)}</button></div>`;
  return new Promise((resolve) => {
    d.onclick = (e) => { const b = e.target.closest("button"); if (b) d.close(b.value); };
    d.onclose = () => resolve(d.returnValue === "yes");
    d.returnValue = "";
    d.showModal();
  });
}

// Resolves to the new key, "" for none, or null when cancelled.
function askKey() {
  const d = $("#dialog");
  d.innerHTML = `<h2>API key</h2><p>Programs have to send this key. ${state.form.lan ? "If you leave the field empty, the manager generates a new one at the next start." : "If you leave the field empty, no key is needed on this PC."}</p>
    <label class="muted" for="key-input">Key</label><input id="key-input" class="field mono" type="text" autocomplete="off" spellcheck="false" value="${esc(currentKey())}"><p id="key-error" class="error" role="alert"></p>
    <div class="actions"><button class="btn" value="new" style="margin-right:auto">Generate new</button><button class="btn" value="no">Cancel</button><button class="btn primary" value="yes">Save</button></div>`;
  const input = $("#key-input");
  return new Promise((resolve) => {
    let result = null;
    const save = () => {
      const v = input.value.trim();
      if (/[^\x21-\x7e]/.test(v)) { $("#key-error").textContent = "Please use only plain letters, digits and symbols, without spaces."; return; }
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

async function copy(what, text) {
  try {
    await navigator.clipboard.writeText(text);
    state.copied = what;
    render();
    setTimeout(() => { if (state.copied === what) { state.copied = ""; render(); } }, 1600);
  } catch (err) {
    toast(`Copying did not work: ${err}`);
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

const STEPS = ["loading the model", "short text", "long text", "very long text"];

function statusText(m, phase, info) {
  if (phase === "testing") return `Test run: ${STEPS[state.tune.phase] || STEPS[0]}. No model can be used until it is done.`;
  if (phase === "stopping") return "Stopping …";
  if (phase === "loading") {
    const p = state.server.loadPercent;
    return p > 0 && p < 100 ? `Loading, ${Math.round(p)}%` : "Loading …";
  }
  if (phase === "running") return "Running.";
  if (state.failure) return "Could not start.";
  const other = modelAt(state.running);
  if (other && state.server.running) return `Starting this stops ${displayName(other)}.`;
  const pts = info?.measurement?.points || [];
  if (pts.length) {
    const first = pts[0], last = pts[pts.length - 1];
    const read = last.promptTokens > 20000 ? ` It reads a text of ${num(last.promptTokens)} tokens in ${readTime(last)}.` : "";
    return `Writes about ${num(first.writeTps)} tokens per second on your PC.${read}`;
  }
  if (info?.largerThanRam) return "Larger than your system memory. It reads a lot from the SSD and therefore answers more slowly.";
  return "A test run shows how fast it is on your PC.";
}

function readTime(p) {
  const s = p.promptTokens / p.readTps;
  if (s < 90) return Math.round(s) <= 1 ? "1 second" : `${Math.round(s)} seconds`;
  return `${num(s / 60)} minutes`;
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
  const share = (n) => { const p = n / total * 100; return n && p < 1 ? "under 1%" : `${Math.round(p)}%`; };
  return `<div class="legend" title="Where the model's experts are held. VRAM is fastest, the SSD is slowest.">${[["vram", "VRAM"], ["ram", "RAM"], ["ssd", "SSD"]].map(([k, l]) =>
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

function sideHTML() {
  const models = state.models.map((m) => {
    const phase = phaseOf(m);
    const label = { running: "running", loading: "loading", testing: "test", stopping: "stopping" }[phase] || "";
    return `<button class="model" data-act="pick" data-arg="${esc(m.path)}" aria-current="${state.view === "model" && m.path === state.selected}">
      <span>${esc(displayName(m))}<small>${gb(m.sizeGb)}</small></span>${label ? `<span class="state">${label}</span>` : ""}</button>`;
  }).join("");
  return `${models}
    <button data-act="view" data-arg="add" aria-current="${state.view === "add"}"><svg aria-hidden="true" width="18" height="18" viewBox="0 0 18 18" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round"><path d="M9 3v12M3 9h12"/></svg>Add model</button>`;
}

const gbExact = (n) => n.toLocaleString("en-US", { minimumFractionDigits: 1, maximumFractionDigits: 1 });
function meterHTML(label, used, total) {
  const pct = Math.min(100, Math.max(0, used / total * 100));
  return `<div class="meter"><div><span>${label}</span><span class="num">${gbExact(used)} / ${num(total)} GB</span></div><div class="bar"><i style="width:${pct.toFixed(1)}%"></i></div></div>`;
}

// Memory and speed, visible in every view.
function metersHTML() {
  const hw = state.hardware, s = state.server;
  if (!hw) return "";
  const gpus = (hw.gpus?.length ? hw.gpus : [hw.gpu]).filter((g) => g?.totalMib > 0);
  let html = gpus.map((g, i) => meterHTML(gpus.length > 1 ? `GPU memory ${i + 1}` : "GPU memory", g.usedMib / 1024, g.totalMib / 1024)).join("");
  if (hw.ramTotalGb > 0) html += meterHTML("RAM", hw.ramUsedGb, hw.ramTotalGb);
  if (s.running && (s.healthState === "ready" || s.healthState === "busy")) {
    const mode = engineMode(), prompt = state.activity?.promptTokens || s.promptTokens;
    const now = mode === "read" ? `reading${prompt ? ` ${num(prompt)} tokens` : ""}` : mode === "write" ? "writing" : state.lastSpeed || state.lastRead ? "waiting" : "ready";
    const speed = (label, v) => `<div><span>${label}</span><span class="num">${v > 0 ? `${num(v)} tokens/s` : "not yet"}</span></div>`;
    html += `<div class="speed"><div><span>Model</span><span class="num">${now}</span></div>${speed("Writing", state.lastSpeed)}${speed("Reading", state.lastRead)}${state.activity ? `<div><span>SSD reads</span><span class="num">${num(state.activity.diskReadMb || 0)} MB/s</span></div>` : ""}</div>`;
  }
  return html;
}

const footHTML = () => `<button data-act="view" data-arg="settings" aria-current="${state.view === "settings"}">Settings${state.release?.isNewer ? `<span class="state">Update</span>` : ""}</button>`;

function choiceHTML(key, label, options, value, disabled, note = "") {
  return `<div class="choice" role="group" aria-label="${esc(label)}"><span>${esc(label)}${note ? `<small>${esc(note)}</small>` : ""}</span><div class="seg">${options.map(([v, text]) =>
    `<button data-act="choose" data-arg="${key}:${v}" aria-pressed="${String(v) === String(value)}" ${disabled ? "disabled" : ""}>${esc(text)}</button>`).join("")}</div></div>`;
}

// The key the running server accepts, or the one the next start will use.
const currentKey = () => state.form.apiKey || (state.server.running && !state.dirty ? state.server.apiKey : "") || "";

// Who can reach the server and with which key; on the model page and in the settings.
function accessHTML(disabled) {
  const lan = Boolean(state.form.lan), key = currentKey();
  const copyBtn = (act, what) => `<button class="btn" data-act="${act}">${state.copied === what ? "Copied" : "Copy"}</button>`;
  const none = state.form.apiKeyFile ? "from file" : lan ? "generated at start" : "none";
  return `${choiceHTML("lan", "Reachable from", [["0", "This PC only"], ["1", "Home network"]], lan ? "1" : "0", disabled, lan ? "Binds to 0.0.0.0" : "Binds to 127.0.0.1")}
    <div class="key"><span>API key${key && state.showKey ? "" : `<small>${key ? "set" : none}</small>`}</span>
      <div class="actions">${key ? `<button class="btn" data-act="showKey" aria-pressed="${state.showKey}">${state.showKey ? "Hide" : "Show"}</button>${copyBtn("copyKey", "key")}` : ""}<button class="btn" data-act="changeKey" ${disabled ? "disabled" : ""}>${key ? "Change" : "Set"}</button></div>${key && state.showKey ? `<div class="mono">${esc(key)}</div>` : ""}</div>`;
}

function contextOptions(info) {
  const cap = info.maxContextCap > 0 ? info.maxContextCap : 1048576;
  const steps = [65536, 131072, 262144, 1048576].filter((v) => v <= cap);
  if (!steps.includes(info.maxContext)) steps.push(info.maxContext);
  return steps.sort((a, b) => a - b).map((v) => [v, v >= 1048576 ? "1M" : `${Math.round(v / 1024)}K`]);
}

function autoPanelHTML(m, phase, info) {
  const testing = phase === "testing", t = state.tune;
  const ms = info.measurement;
  let title = "Set up automatically";
  let text = "Worked out for your hardware. A test run finds out whether it can go faster.";
  if (testing) {
    title = t.variants > 1 ? `Test run, setting ${t.variant} of ${t.variants}` : "Test run";
    text = t.variants > 1 ? "The manager tries several settings and keeps the fastest." : "The manager measures how fast the model reads and writes.";
  } else if (info.error) {
    text = info.error;
  } else if (state.tuneDone === m.fileName && ms) {
    text = ms.variants.length < 2 ? "Test run finished."
      : state.tuneChanged ? "Test run finished. A faster setting was found and saved."
      : "Test run finished. No other setting was reliably faster.";
  } else if (ms && info.stale) {
    text = "Worked out for your hardware. The last test run used other settings.";
  } else if (ms) {
    text = "Matched to your hardware and measured on your PC.";
  }
  const busy = phase === "loading" || phase === "stopping" || (state.tune?.active && !testing);
  return `<section class="panel"><h2>${esc(title)}</h2><p aria-live="polite">${esc(text)}</p>
    <div class="actions"><button class="link strong" data-act="tune" ${busy ? "disabled" : ""}>${testing ? "Cancel test run" : ms ? "Test again" : "Start test run"}</button>
    <button class="link" data-act="details">Details</button></div></section>`;
}

function variantText(v) {
  const name = v.expertCache ? `Test run with at most ${num(v.expertCache)} experts on the card` : "Test run with the default split";
  if (v.error) return `${name}: did not run`;
  const last = v.points[v.points.length - 1];
  return `${name}: reads ${num(last.readTps)} and writes ${num(last.writeTps)} tokens per second with a text of ${num(last.promptTokens)} tokens`;
}

function modelHTML() {
  const m = modelAt(state.selected);
  if (!state.ready) return "";
  if (!m) {
    return `<div class="page"><div class="head"><h1>No model yet</h1><p class="lede">Download one, or choose the folder with your models in the settings.</p></div>
      <div class="actions"><button class="btn primary" data-act="view" data-arg="add">Add model</button><button class="btn" data-act="view" data-arg="settings">Settings</button><button class="btn outline" data-act="log">Show log</button></div></div>`;
  }
  const info = state.auto[m.path];
  const phase = phaseOf(m);
  const busy = phase === "loading" || phase === "testing";
  const label = { running: "Stop", loading: "Cancel", testing: "Cancel", stopping: "Stopping" }[phase] || "Start";
  const f = phase === "idle" ? state.failure : null;
  const fix = !f ? "" : f.action === "port" ? `<button class="btn primary" data-act="fixPort">Start with port ${f.port}</button>`
    : f.action === "smaller" ? `<button class="btn primary" data-act="fixSmaller">Start with less memory</button>` : "";

  return `<div class="stage"><div class="col">
    <header class="head"><h1>${esc(displayName(m))}</h1><p class="lede" aria-live="polite">${esc(statusText(m, phase, info))}</p></header>
    ${f ? `<section class="problem" role="alert"><p><strong>${esc(f.title)}</strong> ${esc(f.detail)}</p><div class="actions">${fix}<button class="btn outline" data-act="copyLog">${state.copied === "log" ? "Copied" : "Copy log"}</button></div></section>` : ""}
    ${phase === "running" ? `<section class="connect" aria-label="Connect">
      <div class="row"><span>Address</span><span class="mono">${esc(address())}</span><button class="btn" data-act="copyAddr">${state.copied === "addr" ? "Copied" : "Copy"}</button></div>
      ${state.lanAddress ? `<div class="row"><span>Home network</span><span class="mono">${esc(state.lanAddress)}</span><button class="btn" data-act="copyLan">${state.copied === "lan" ? "Copied" : "Copy"}</button></div>` : ""}</section>` : ""}
    <section class="choices" aria-label="Access">${accessHTML(busy || phase === "stopping")}</section>
    ${info && !info.maxContext ? `<p class="lede">${esc(info.error)}</p>` : info ? `<section class="choices" aria-label="Settings for this model">
      ${choiceHTML("maxContext", "Context", contextOptions(info), info.maxContext, busy)}
      ${info.canMultiSlot ? choiceHTML("slots", "Parallel conversations", [...new Set([1, 2, 4, info.slots])].sort((a, b) => a - b).map((v) => [v, v]), info.slots, busy) : ""}
      ${info.canVision ? choiceHTML("vision", "Understand pictures", [["off", "Off"], ["dynamic", "On"]], info.vision ? "dynamic" : "off", busy) : ""}
      ${phase === "running" && state.dirty ? `<div class="restart"><span>Takes effect after a restart.</span><button class="btn primary" data-act="restart">Restart</button></div>` : ""}
    </section>${autoPanelHTML(m, phase, info)}` : ""}
  </div>
  <div class="aside"><div class="columns"><canvas id="field" aria-hidden="true"></canvas>
    <button class="power ${phase === "running" ? "on" : phase === "idle" ? "" : "busy"}" data-act="power" ${phase === "stopping" || (state.tune?.active && phase !== "testing") ? "disabled" : ""}>${label}</button></div>
    ${phase === "running" ? `${legendHTML()}<div class="actions"><button class="btn primary" data-act="chat">Open chat</button><button class="btn outline" data-act="view" data-arg="live">Live view</button></div>` : ""}
    <div class="actions links">${fieldReduced() ? "" : `<button class="link" data-act="pauseField">${fieldPaused() ? "Resume animation" : "Pause animation"}</button>`}<button class="link" data-act="log">Show log</button></div></div></div>`;
}

function addHTML() {
  const hw = state.hardware;
  const good = state.catalog.filter((c) => c.repoId && (c.fitLevel === "ideal" || c.fitLevel === "tight"));
  const rest = state.catalog.filter((c) => !good.includes(c));
  const d = state.download;
  const row = (c) => {
    const active = d?.active && d.repoId === c.repoId && d.fileName === c.defaultFile;
    const button = c.installed ? `<span class="size">Installed</span>`
      : active ? `<button class="btn load" data-act="cancelDownload">Cancel</button>`
      : c.repoId && c.defaultFile ? `<button class="btn primary load" data-act="download" data-arg="${esc(c.id)}" ${d?.active ? "disabled" : ""}>Download</button>`
      : c.pack ? `<button class="btn load" data-act="open" data-arg="${esc(c.pack)}">Website</button>` : "";
    return `<li><div class="text"><div class="name">${esc(c.name)}</div><div class="muted">${esc(String(good.includes(c) ? NOTES[c.id] || c.fitText : c.fitText).replaceAll(">= ", "at least "))}</div>
      ${active ? `<div class="bar"><i style="width:${d.percent || 0}%"></i></div><div class="muted">${Math.round(d.percent || 0)}%${d.speedMbs ? `, ${num(d.speedMbs)} MB/s` : ""}${d.etaSeconds ? `, about ${num(Math.max(1, d.etaSeconds / 60))} min left` : ""}</div>` : ""}</div>
      <span class="size">${c.sizeGb ? gb(c.sizeGb) : ""}</span>${button}</li>`;
  };
  return `<div class="page"><header class="head"><h1>Add model</h1><p class="lede">These models run on your PC${hw?.gpu?.name && hw.gpu.totalMib ? ` with ${esc(hw.gpu.name.replace(/NVIDIA |GeForce /g, ""))}, ${Math.round(hw.gpu.totalMib / 1024)} GB, and ${Math.round(hw.ramTotalGb)} GB of usable system memory` : ""}.</p></header>
    <ul class="rows">${(state.showAll ? [...good, ...rest] : good).map(row).join("")}</ul>
    <button class="link strong" style="align-self:flex-start" data-act="showAll">${state.showAll ? "Show only models that fit" : "Also show models that do not fit well"}</button></div>`;
}

const switchHTML = (key, label, note, on) => `<div class="row"><div class="text"><div class="name">${esc(label)}</div><div class="muted">${esc(note)}</div></div>
  <button class="switch" role="switch" aria-checked="${on}" aria-label="${esc(label)}" data-act="toggle" data-arg="${key}"><span><i></i></span></button></div>`;

function updateRow() {
  const r = state.release, u = state.update;
  let note = "Updates keep your models and settings.";
  let button = `<button class="btn" data-act="checkUpdate" ${state.checking ? "disabled" : ""}>${state.checking ? "Checking …" : "Check for updates"}</button>`;
  if (u?.active) {
    note = `${u.stage} ${Math.round(u.percent || 0)}%`;
    button = "";
  } else if (u?.error) note = `Update failed: ${u.error}`;
  else if (r?.error) note = `Could not check for updates: ${r.error}`;
  else if (r?.isNewer && r.asset) {
    note = `${r.tagName} is available.`;
    button = `<button class="link" data-act="open" data-arg="${esc(r.htmlUrl)}">What's new?</button><button class="btn primary" data-act="update">Update</button>`;
  } else if (r && state.checked) note = "You have the latest version.";
  return `<div class="row"><div class="text"><div class="name">${esc(/basalt/i.test(state.version) ? state.version : `Basalt ${state.version}`)}</div><div class="muted">${esc(note)}</div></div>${button}</div>`;
}

function fieldIsSet(f) {
  if (f.base) return (state.form.pins || []).includes(f.key);
  if (f.plain) return String(state.form[f.key] ?? "") !== String(f.def);
  return isAdvancedFieldModified(f, state.form[f.key]);
}
function fieldValue(f) {
  if (!fieldIsSet(f)) return "automatic";
  if (f.secret) return "set";
  const v = state.form[f.key];
  return f.type === "checkbox" ? (v ? "on" : "off") : String(v);
}

function editorHTML(f) {
  const v = fieldIsSet(f) ? state.form[f.key] : f.base ? "" : state.form[f.key];
  const id = `edit-${f.key}`;
  let input;
  if (f.type === "select") input = `<select id="${id}" class="field">${f.options.map(([o, l]) => `<option value="${esc(o)}" ${String(v ?? "") === String(o) ? "selected" : ""}>${esc(l)}</option>`).join("")}</select>`;
  else if (f.type === "checkbox") input = `<select id="${id}" class="field"><option value="1" ${v ? "selected" : ""}>on</option><option value="" ${v ? "" : "selected"}>off</option></select>`;
  else input = `<input id="${id}" class="field" type="${f.type === "number" ? "number" : f.secret ? "password" : "text"}" value="${esc(v)}" placeholder="${esc(f.placeholder || "")}">`;
  return `<div class="editor"><label class="muted" for="${id}">${esc(f.hint || "")} ${f.flag ? `<span class="mono">${esc(f.flag)}</span>` : ""}</label>
    <div class="actions">${input}<button class="btn primary" data-act="apply" data-arg="${f.key}">Apply</button><button class="btn" data-act="edit" data-arg="">Cancel</button></div></div>`;
}

function optionsHTML() {
  const q = state.query.trim().toLowerCase();
  const list = ALL_FIELDS.filter((f) => f.key === state.editing || (q ? `${f.label} ${f.flag} ${f.key}`.toLowerCase().includes(q) : fieldIsSet(f)));
  if (!list.length) return `<p class="muted">${q ? "No option with this name." : "You have not set anything yourself. Everything is automatic."}</p>`;
  return `<ul class="options">${list.map((f) => `<li><div class="option"><span class="name">${esc(f.label)}</span><span class="value">${esc(fieldValue(f))}</span>
    <button class="link" data-act="edit" data-arg="${f.key}">Change</button>
    <button class="link" data-act="reset" data-arg="${f.key}" ${fieldIsSet(f) ? "" : "disabled"}>Reset</button></div>${state.editing === f.key ? editorHTML(f) : ""}</li>`).join("")}</ul>`;
}

// The search field is static so typing never loses its place; #options redraws.
function settingsHTML() {
  return `<div class="page"><h1>Settings</h1><div class="rows">
    <section class="choices access" aria-label="Access">${accessHTML(false)}<p class="muted">Applies to all models from the next start.</p></section>
    ${switchHTML("idle", "Free graphics memory when idle", "After 10 minutes without a request, for example for gaming.", state.form.idleUnload > 0)}
    <div class="row"><div class="text"><div class="name">Models folder</div><div class="muted">${esc(state.modelsDir)}</div></div><button class="link" data-act="openModels">Open</button><button class="btn" data-act="modelsDir">Change</button></div>
    <div class="row"><div class="text"><div class="name">Basalt folder</div><div class="muted">${esc(state.basaltDir)}</div></div><button class="btn" data-act="basaltDir">Change</button></div>
    ${updateRow()}</div></div>`;
}

const EXPERT_SHELL = `<section class="expert page"><h2>For experts</h2><label for="opt-search" class="muted">Search for any Basalt option to change it. Without a search you only see what you set yourself. Changes apply to all models from the next start.</label>
  <input id="opt-search" class="field" type="text" placeholder="Search options, for example temperature" autocomplete="off"><div id="options"></div>
  <button class="link strong" style="align-self:flex-start" data-act="preview">Show finished configuration</button></section>`;

// ------------------------------------------------------------------ Rendering
const drawn = new Map();

// Replaces an area only when its markup changed, and keeps the keyboard focus.
function draw(sel, html) {
  if (drawn.get(sel) === html) return;
  drawn.set(sel, html);
  const el = $(sel);
  const a = document.activeElement;
  const had = el.contains(a) && a.dataset?.act ? [a.dataset.act, a.dataset.arg || ""] : null;
  el.innerHTML = html;
  if (had) [...el.querySelectorAll("[data-act]")].find((b) => b.dataset.act === had[0] && (b.dataset.arg || "") === had[1])?.focus();
}

function render() {
  const live = state.view === "live";
  $("#main").hidden = live;
  $("#live").hidden = !live;
  draw("#models", sideHTML());
  draw("#meters", metersHTML());
  draw("#foot", footHTML());
  if (live) {
    draw("#live-tabs", [["dashboard", "Load"], ["monitor", "Requests"]].map(([v, l]) => `<button data-act="liveTab" data-arg="${v}" aria-pressed="${state.liveTab === v}">${l}</button>`).join(""));
    return;
  }
  draw("#view", state.view === "add" ? addHTML() : state.view === "settings" ? settingsHTML() : modelHTML());
  const shown = state.view === "model" && modelAt(state.selected);
  if (shown) { setField(fieldState(shown)); paintField(); }
  $("#expert").hidden = state.view !== "settings";
  if (state.view === "settings" && !document.activeElement?.id?.startsWith("edit-")) draw("#options", optionsHTML());
  const log = state.view === "model" && state.logOpen; // the log takes the page's place, so the page never grows
  $("#log").hidden = !log;
  $("#view").hidden = log;
  draw("#log-head", `<h2>Log</h2><button class="btn" data-act="copyLog">${state.copied === "log" ? "Copied" : "Copy"}</button><button class="btn primary" data-act="log">Close</button>`);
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
    if (!state.failure) state.failure = { title: "Cannot start.", detail: String(err), action: "" };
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
  const cur = { maxContext: info.maxContext, slots: info.slots, vision: info.vision ? "dynamic" : "off", ...overrideOf(m), ...changes };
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
    const m = modelAt(state.selected);
    await setChoice(m, { [key]: key === "vision" ? raw : Number(raw) });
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
    const ok = await ask({
      title: "Start a test run?",
      text: `The manager loads ${displayName(m)} several times, reads short and very long texts, and only switches to another setting if it is faster in a second check too. Depending on the model this takes from a few minutes to more than half an hour.${other ? "\n\nThe running model is stopped for this." : ""}`,
      ok: "Start test run",
    });
    if (!ok) return;
    state.failure = null;
    state.tuneDone = "";
    state.tune = { active: true, fileName: m.fileName, variant: 1, variants: 1, phase: 0 };
    state.running = "";
    render();
    try {
      await StartTune(formFor(m.path));
    } catch (err) {
      state.tune = null;
      toast(String(err));
      render();
    }
  },
  details() {
    const info = state.auto[state.selected];
    const lines = [...info.items, ...(info.measurement?.variants || []).map(variantText)];
    ask({ title: "How this model is set up", list: lines, ok: "Close", cancel: "" });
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
  cancelDownload: () => CancelDownload(),
  async toggle(key) {
    if (key === "idle") state.form.idleUnload = state.form.idleUnload > 0 ? 0 : 600;
    if (state.server.running) state.dirty = true;
    render();
    await saveForm();
  },
  openModels: () => OpenModelsDir(),
  async modelsDir() {
    const dir = await ChooseModelsDir();
    if (dir) { state.modelsDir = dir; setModels(await ScanLocalModels()); }
  },
  async basaltDir() {
    const dir = await ChooseBasaltDir();
    if (dir) await loadBundle();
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
    if (!(await ask({ title: `Update to ${r.tagName}?`, text: `This downloads ${num(r.asset.size / 1e6)} MB. Your models and settings are kept.${state.server.running ? "\n\nThe running model is stopped for this." : ""}`, ok: "Update" }))) return;
    if (state.server.running) await stopModel();
    try { await StartBasaltUpdate(); } catch (err) { toast(String(err)); }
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
    if (f.base) state.form.pins = [...new Set([...(state.form.pins || []), key])];
    await settingChanged(key);
  },
  async reset(key) {
    const f = ALL_FIELDS.find((x) => x.key === key);
    if (f.base) state.form.pins = (state.form.pins || []).filter((p) => p !== key);
    else state.form[key] = f.plain ? f.def : DEFAULT_ADVANCED_FORM[key];
    await settingChanged(key);
  },
  async preview() {
    if (!state.selected) return;
    try {
      const form = formFor(state.selected);
      const p = await PreviewConfig(form);
      await ask({ title: `Configuration for ${displayName(modelAt(state.selected))}`, pre: p.json, ok: "Close", cancel: "" });
    } catch (err) {
      toast(String(err));
    }
  },
};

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
  });
  EventsOn("tune:progress", async (t) => {
    state.tune = t.active ? t : null;
    if (t.done) {
      state.tuneDone = t.fileName;
      state.tuneChanged = t.changed;
      state.auto = {};
    }
    if (t.error) state.failure = { title: "The test run did not work.", detail: t.error, action: "" };
    render();
    if (!t.active) refreshAuto();
  });
  EventsOn("download:progress", (p) => {
    state.download = p;
    if (p.done) toast("The model has been downloaded.");
    else if (p.error) toast(`Download failed: ${p.error}`);
    render();
  });
  EventsOn("update:progress", async (p) => {
    state.update = p;
    render();
    if (!p.done) return;
    state.release = null;
    toast(`Basalt is now at ${p.tag}.`);
    if (p.reqChanged && await ask({ title: "Update add-on packages?", text: "This Basalt version needs new Python packages for its tools.", ok: "Update", cancel: "Later" })) RunPipRequirements();
  });
  EventsOn("version:updated", (v) => { state.version = v; refreshAuto(); });
  EventsOn("models:updated", setModels);
  EventsOn("catalog:updated", (c) => { state.catalog = c || []; render(); });
  EventsOn("release:updated", (r) => { state.release = r; render(); });
}

// ------------------------------------------------------------------ Start
async function loadBundle() {
  const b = await GetInitialBundle();
  state.version = b.installedVersion;
  state.basaltDir = b.basaltDir;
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
  $("#app").innerHTML = `<div class="shell"><nav class="side" aria-label="Models"><div class="brand">${MARK}Basalt</div><div id="models"></div><div id="meters"></div><div id="foot"></div></nav>
    <main id="main" class="main"><div id="view"></div><div id="expert" hidden>${EXPERT_SHELL}</div>
      <section id="log" class="log"><div id="log-head" class="actions"></div><div id="log-box" class="log-box"></div></section></main>
    <section id="live" class="live" hidden><header><div id="live-tabs" class="seg"></div><button class="btn" data-act="view" data-arg="model">Back</button></header><iframe id="live-frame" title="Live view"></iframe></section></div>
    <dialog id="dialog"></dialog><div id="toast" class="toast" role="status" hidden></div>`;
  document.addEventListener("click", (e) => {
    const b = e.target.closest("[data-act]");
    if (b && !b.disabled) actions[b.dataset.act](b.dataset.arg ?? "");
  });
  $("#opt-search").addEventListener("input", (e) => { state.query = e.target.value; state.editing = ""; render(); });
  document.addEventListener("keydown", (e) => {
    if (e.key === "Enter" && e.target.id?.startsWith("edit-")) actions.apply(e.target.id.slice(5));
  });
  subscribe();
  render();
  try {
    await loadBundle();
  } catch (err) {
    state.ready = true;
    render();
    toast(`The manager could not be loaded: ${err}`);
  }
  const check = () => { if (!state.update?.active) CheckForUpdates().then((r) => { state.release = r; render(); }).catch(() => {}); };
  check();
  setInterval(check, 6 * 60 * 60 * 1000);
}

init();
