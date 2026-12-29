import { VideoRenderer } from "./webgl_renderer.js";
import { FESFStreamClient } from "./fesf_stream.js";
import { FESAAudioClient } from "./fesa_audio.js";
import { resolveDisplayAspect, fitDisplayBox } from "./aspect.js";

const grid = document.getElementById("grid");
const dock = document.getElementById("dock");
const targetCount = document.getElementById("targetCount");
const focusBackdrop = document.getElementById("focusBackdrop");
const modeSelect = document.getElementById("modeSelect");
const srcSelect = document.getElementById("srcSelect");
const fpsSelect = document.getElementById("fpsSelect");
const aspectSelect = document.getElementById("aspectSelect");
const filterSelect = document.getElementById("filterSelect");
const layoutSelect = document.getElementById("layoutSelect");
const volumeRange = document.getElementById("volumeRange");
const volumeVal = document.getElementById("volumeVal");
const metersAllBtn = document.getElementById("metersAllBtn");
const pauseAllBtn = document.getElementById("pauseAllBtn");
const showAllBtn = document.getElementById("showAllBtn");
const refreshBtn = document.getElementById("refreshBtn");
const addDirectBtn = document.getElementById("addDirectBtn");
const directKitPanel = document.getElementById("directKitPanel");
const directKitForm = document.getElementById("directKitForm");
const directKitName = document.getElementById("directKitName");
const directKitUrl = document.getElementById("directKitUrl");
const directKitToken = document.getElementById("directKitToken");
const directKitCancelBtn = document.getElementById("directKitCancelBtn");
const directKitError = document.getElementById("directKitError");

const TILE_PREFS_KEY = "fogcast.monitor.tilePrefs.v1";
const SETTINGS_KEY = "fogcast.monitor.settings.v1";
const TILE_DISPLAY_PREFS_KEY = "fogcast.monitor.tileDisplay.v1";
const DIRECT_KITS_KEY = "fogcast.monitor.directKits.v1";
const TARGETS_POLL_INTERVAL_MS = 10000;

const VALID_MODES = new Set(["raw", "mjpeg"]);
const VALID_SOURCES = new Set(["auto", "raw", "display"]);
const VALID_FPS = new Set(["5", "10", "15", "20", "30"]);
const VALID_ASPECTS = new Set(["auto", "4-3", "native", "16-9", "fill"]);
const VALID_FILTERS = new Set(["pixelated", "smooth"]);
const VALID_LAYOUTS = new Set(["grid", "compact"]);
const ASPECT_CYCLE = ["", "auto", "4-3", "native", "16-9", "fill"];
const ROTATION_CYCLE = [0, 90, 270];

const screenToTile = new WeakMap();
const screenResizeObserver = typeof ResizeObserver === "function"
  ? new ResizeObserver((entries) => {
      for (const entry of entries) {
        const tile = screenToTile.get(entry.target);
        if (tile && !tile.disposed) {
          syncDisplayGeometry(tile);
        }
      }
    })
  : null;

let globalPaused = false;
let metersAll = false;
let listeningTile = null;
let focusedTile = null;
let tiles = [];
let pollTimer = null;
let targetsPollTimer = null;
let targetsFetchAbort = null;
let targetsFetchInFlight = false;
let targetsRequestGen = 0;
let lastEnabledTargetSet = null;
let pageDisposed = false;
let telemetryTimer = null;

function loadGlobalSettings() {
  try {
    const raw = window.localStorage.getItem(SETTINGS_KEY);
    if (!raw) return {};
    const parsed = JSON.parse(raw);
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) return {};
    return parsed;
  } catch (_) {
    return {};
  }
}

function saveGlobalSettings() {
  try {
    const payload = {
      mode: modeSelect.value,
      source: srcSelect.value,
      fps: fpsSelect.value,
      aspect: aspectSelect.value,
      filter: filterSelect.value,
      layout: layoutSelect.value,
      volume: Math.max(0, Math.min(100, Math.round(Number(volumeRange.value) || 0))),
      metersAll: Boolean(metersAll),
    };
    window.localStorage.setItem(SETTINGS_KEY, JSON.stringify(payload));
  } catch (_) {}
}

function restoreGlobalSettings() {
  const s = loadGlobalSettings();
  if (typeof s.mode === "string" && VALID_MODES.has(s.mode)) modeSelect.value = s.mode;
  if (typeof s.source === "string" && VALID_SOURCES.has(s.source)) srcSelect.value = s.source;
  if (typeof s.fps === "string" && VALID_FPS.has(s.fps)) fpsSelect.value = s.fps;
  if (typeof s.aspect === "string" && VALID_ASPECTS.has(s.aspect)) aspectSelect.value = s.aspect;
  if (typeof s.filter === "string" && VALID_FILTERS.has(s.filter)) filterSelect.value = s.filter;
  if (typeof s.layout === "string" && VALID_LAYOUTS.has(s.layout)) layoutSelect.value = s.layout;
  grid.classList.toggle("layout-compact", layoutSelect.value === "compact");
  grid.classList.toggle("layout-grid", layoutSelect.value !== "compact");
  if (typeof s.volume === "number" && Number.isFinite(s.volume)) {
    const pct = Math.max(0, Math.min(100, Math.round(s.volume)));
    volumeRange.value = String(pct);
    volumeVal.textContent = pct + "%";
  }
  if (typeof s.metersAll === "boolean") {
    metersAll = s.metersAll;
    metersAllBtn.textContent = metersAll ? "Meters All: On" : "Meters All: Off";
    metersAllBtn.classList.toggle("is-on", metersAll);
  }
}

function loadTileDisplayPrefs() {
  try {
    const raw = window.localStorage.getItem(TILE_DISPLAY_PREFS_KEY);
    if (!raw) return {};
    const parsed = JSON.parse(raw);
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) return {};
    const out = {};
    for (const key of Object.keys(parsed)) {
      const entry = parsed[key];
      if (!entry || typeof entry !== "object" || Array.isArray(entry)) continue;
      const aspect = (typeof entry.aspect === "string" && VALID_ASPECTS.has(entry.aspect)) ? entry.aspect : "";
      const rot = (entry.rot === 90 || entry.rot === 270) ? entry.rot : 0;
      if (aspect || rot) {
        out[key] = { aspect, rot };
      }
    }
    return out;
  } catch (_) {
    return {};
  }
}

function saveTileDisplayPref(name, aspect, rot) {
  try {
    const prefs = loadTileDisplayPrefs();
    const validAspect = (typeof aspect === "string" && VALID_ASPECTS.has(aspect)) ? aspect : "";
    const validRot = (rot === 90 || rot === 270) ? rot : 0;
    if (!validAspect && !validRot) {
      delete prefs[name];
    } else {
      prefs[name] = { aspect: validAspect, rot: validRot };
    }
    window.localStorage.setItem(TILE_DISPLAY_PREFS_KEY, JSON.stringify(prefs));
  } catch (_) {}
}

function aspectButtonLabel(aspect) {
  switch (aspect) {
    case "auto": return "Auto";
    case "4-3": return "4:3";
    case "native": return "1:1";
    case "16-9": return "16:9";
    case "fill": return "Fill";
    default: return "AR";
  }
}

function formatSnapshotFilename(targetName, coreName) {
  const clean = (s, maxLen) => String(s || "")
    .toLowerCase()
    .replace(/[^a-z0-9_-]+/g, "-")
    .replace(/^-+|-+$/g, "")
    .slice(0, maxLen);
  const pad = (n) => String(n).padStart(2, "0");
  const now = new Date();
  const stamp = now.getFullYear() + pad(now.getMonth() + 1) + pad(now.getDate()) +
    "-" + pad(now.getHours()) + pad(now.getMinutes()) + pad(now.getSeconds());
  const parts = [clean(targetName, 40) || "kit"];
  const corePart = clean(coreName, 40);
  if (corePart) parts.push(corePart);
  parts.push(stamp);
  return parts.join("-") + ".png";
}

function loadTilePrefs() {
  try {
    const raw = window.localStorage.getItem(TILE_PREFS_KEY);
    if (!raw) return {};
    const parsed = JSON.parse(raw);
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) return {};
    const out = {};
    for (const key of Object.keys(parsed)) {
      const v = parsed[key];
      if (v === "full" || v === "minimized" || v === "hidden") {
        out[key] = v;
      }
    }
    return out;
  } catch (_) {
    return {};
  }
}

function saveTilePref(name, state) {
  try {
    const prefs = loadTilePrefs();
    prefs[name] = state;
    window.localStorage.setItem(TILE_PREFS_KEY, JSON.stringify(prefs));
  } catch (_) {}
}

function clearTilePrefs() {
  try {
    window.localStorage.removeItem(TILE_PREFS_KEY);
  } catch (_) {}
}

function normalizeDirectBaseUrl(raw) {
  const trimmed = String(raw || "").trim();
  if (!trimmed) return "";
  let parsed;
  try {
    parsed = new URL(trimmed);
  } catch (_) {
    return "";
  }
  if (parsed.protocol !== "http:" && parsed.protocol !== "https:") return "";
  if (!parsed.host) return "";
  const path = parsed.pathname.replace(/\/+$/, "");
  return parsed.origin + path;
}

function directKit(id, name, baseUrl, token) {
  return { id, name, baseUrl, token };
}

function loadDirectKits() {
  try {
    const raw = window.localStorage.getItem(DIRECT_KITS_KEY);
    if (!raw) return [];
    const parsed = JSON.parse(raw);
    if (!Array.isArray(parsed)) return [];
    const out = [];
    for (const entry of parsed) {
      if (!entry || typeof entry !== "object") continue;
      const id = String(entry.id || "").trim();
      const baseUrl = normalizeDirectBaseUrl(entry.baseUrl);
      if (!id || !baseUrl) continue;
      const name = String(entry.name || "").trim() || new URL(baseUrl).host;
      out.push(directKit(id, name, baseUrl, String(entry.token || "").trim()));
    }
    return out;
  } catch (_) {
    return [];
  }
}

function saveDirectKits(list) {
  try {
    window.localStorage.setItem(DIRECT_KITS_KEY, JSON.stringify(list));
  } catch (_) {}
}

function tilePrefKey(tile) {
  return tile.prefKey;
}

function tileHeaders(tile) {
  if (tile.direct && tile.direct.token) {
    return { Authorization: "Bearer " + tile.direct.token };
  }
  return null;
}

function tileStatusUrl(tile) {
  if (tile.direct) return tile.direct.baseUrl + "/v1/status";
  return "/api/v1/status" + query({ target: tile.name });
}

function tileDisplayFrameUrl(tile, src, fmt) {
  if (tile.direct) {
    return tile.direct.baseUrl + "/v1/display/frame" + query({ source: src, format: fmt });
  }
  return "/api/v1/session/frame" + query({ target: tile.name, source: src, format: fmt });
}

function tileDisplayStreamUrl(tile, fmt, src, fps, forceRetry) {
  if (tile.direct) {
    const params = { format: fmt, source: src, fps: fps };
    if (forceRetry) params.r = String(tile.streamGen);
    return tile.direct.baseUrl + "/v1/display/stream" + query(params);
  }
  const params = { target: tile.name, format: fmt, source: src, fps: fps };
  if (forceRetry) params.r = String(tile.streamGen);
  return "/api/v1/session/stream" + query(params);
}

function tileAudioStreamUrl(tile) {
  if (tile.direct) {
    return tile.direct.baseUrl + "/v1/audio/stream" + query({ format: "fesa" });
  }
  return "/api/v1/session/audio/stream" + query({ target: tile.name, format: "fesa" });
}

function effectiveVideoMode(tile) {
  if (tile.direct && tile.direct.token) return "raw";
  return modeSelect.value;
}

function disposeTile(tile) {
  if (!tile || tile.disposed) return;
  if (document.fullscreenElement === tile.card && typeof document.exitFullscreen === "function") {
    document.exitFullscreen().catch(() => {});
  }
  if (focusedTile === tile) setFocus(null);
  if (listeningTile === tile) listeningTile = null;
  tile.disposed = true;
  clearMjpegRetry(tile);
  tile.fesf.stop();
  tile.audio.stop();
  tile.img.removeAttribute("src");
  tile.renderer.dispose();
  if (screenResizeObserver && tile.screen) {
    screenResizeObserver.unobserve(tile.screen);
  }
}

function removeDirectKitTile(tile) {
  if (!tile.direct) return;
  const remaining = loadDirectKits().filter((k) => k.id !== tile.direct.id);
  saveDirectKits(remaining);
  disposeTile(tile);
  tiles = tiles.filter((t) => t !== tile);
  syncLayout();
}

function reconcileChildren(container, desired) {
  for (let i = container.children.length - 1; i >= 0; i--) {
    const child = container.children[i];
    if (!desired.includes(child)) {
      container.removeChild(child);
    }
  }
  desired.forEach((node, idx) => {
    if (container.children[idx] !== node) {
      container.insertBefore(node, container.children[idx] || null);
    }
  });
}

function syncLayout() {
  const fullCards = [];
  const dockPills = [];
  let hiddenOrMin = 0;

  tiles.forEach((tile) => {
    if (tile.viewState === "full") {
      fullCards.push(tile.card);
    } else {
      hiddenOrMin += 1;
      const isHidden = tile.viewState === "hidden";
      tile.dockPill.classList.toggle("is-hidden", isHidden);
      tile.dockCore.hidden = isHidden;
      tile.dockBadge.hidden = isHidden;
      tile.dockLeaseBadge.hidden = isHidden || tile.leaseBadge.hidden;
      tile.dockHideBtn.hidden = isHidden;
      tile.dockExpandBtn.textContent = isHidden ? "Show" : "Expand";
      dockPills.push(tile.dockPill);
    }
  });

  reconcileChildren(grid, fullCards);
  reconcileChildren(dock, dockPills);
  dock.hidden = dockPills.length === 0;
  showAllBtn.hidden = hiddenOrMin === 0;

  const total = tiles.length;
  if (total === 0) {
    targetCount.textContent = "0 kits";
  } else if (hiddenOrMin > 0) {
    targetCount.textContent = fullCards.length + "/" + total + " kits";
  } else {
    targetCount.textContent = total === 1 ? "1 kit" : (total + " kits");
  }
}

function setTileViewState(tile, nextState, savePref) {
  if (tile.disposed) return;
  if (nextState !== "full" && nextState !== "minimized" && nextState !== "hidden") return;
  const prev = tile.viewState;
  if (savePref) {
    tile.hasExplicitPref = true;
    saveTilePref(tilePrefKey(tile), nextState);
  }
  if (prev === nextState) {
    syncLayout();
    return;
  }

  tile.viewState = nextState;
  if (nextState !== "full") {
    if (focusedTile === tile) setFocus(null);
    tile.streamGen += 1;
    tile.streamFailed = false;
    tile.fesf.stop();
    clearMjpegRetry(tile);
    tile.img.removeAttribute("src");
    tile.canvas.hidden = true;
    tile.img.hidden = true;
    tile.heldAudioMode = tile.quietJob ? "off" : null;
    if (listeningTile === tile) listeningTile = null;
    tile.audio.stop();
    updateTileAudioButtons(tile);
    syncLayout();
    return;
  }

  syncLayout();
  updateTileVideo(tile, true);
  if (metersAll && chosenAudioMode(tile) === "off" && !tile.quietJob) {
    applyTileAudioMode(tile, "meters");
  }
  if (prev === "hidden") {
    pollTileStatus(tile);
  }
}

function syncDockStatus(tile) {
  tile.dockBadge.textContent = tile.badge.textContent;
  tile.dockBadge.className = tile.badge.className;
  tile.dockLeaseBadge.textContent = tile.leaseBadge.textContent;
  tile.dockLeaseBadge.className = tile.leaseBadge.className;
  tile.dockLeaseBadge.title = tile.leaseBadge.title;
  tile.dockLeaseBadge.hidden = tile.viewState === "hidden" || tile.leaseBadge.hidden;
  tile.dockCore.textContent = tile.core.textContent;
}

function updateTileLeaseBadge(tile, conn) {
  const c = (conn && typeof conn === "object") ? conn : null;
  const state = c && c.state ? String(c.state) : "";
  const owner = c && c.owner ? String(c.owner) : "";
  const msg = c && c.message ? String(c.message) : "";
  const owned = Boolean(c && c.lease_owned);

  const connected = state === "connected" || state === "ready" || state === "active" || state === "connecting";
  if (state === "busy") {
    tile.leaseBadge.textContent = owner ? ("busy: " + owner) : "busy";
    tile.leaseBadge.className = "badge lease lease-busy";
    tile.leaseBadge.title = msg || (owner ? ("Kit lease held by " + owner) : "Kit is busy");
    tile.leaseBadge.hidden = false;
  } else if (state === "recovery-required") {
    tile.leaseBadge.textContent = "recovery";
    tile.leaseBadge.className = "badge lease error";
    tile.leaseBadge.title = msg || "Kit requires recovery";
    tile.leaseBadge.hidden = false;
  } else if (connected && owner && !owned) {
    tile.leaseBadge.textContent = "held: " + owner;
    tile.leaseBadge.className = "badge lease lease-busy";
    tile.leaseBadge.title = msg || ("Kit lease held by " + owner);
    tile.leaseBadge.hidden = false;
  } else if (connected && owned) {
    tile.leaseBadge.textContent = "leased";
    tile.leaseBadge.className = "badge lease lease-own";
    tile.leaseBadge.title = owner ? ("Lease owned by " + owner) : "Lease owned by this host";
    tile.leaseBadge.hidden = false;
  } else {
    tile.leaseBadge.hidden = true;
    tile.leaseBadge.textContent = "";
    tile.leaseBadge.title = "";
    tile.leaseBadge.className = "badge lease";
  }
}

function isPaused(tile) {
  return globalPaused || tile.paused || tile.quietJob !== "";
}

// A performance test on the kit pauses its streams until the test's job ends.
function setTileQuiet(tile, job) {
  if (job === tile.quietJob) return;
  tile.quietJob = job;
  if (tile.viewState !== "full") {
    if (job) {
      if (tile.heldAudioMode === null) tile.heldAudioMode = "off";
    } else {
      tile.heldAudioMode = null;
    }
    return;
  }
  if (job) {
    if (tile.heldAudioMode === null) tile.heldAudioMode = tile.audio.mode;
    tile.audio.setMode("off").then(() => updateTileAudioButtons(tile));
  } else {
    const mode = tile.heldAudioMode || "off";
    tile.heldAudioMode = null;
    setTileAudioMode(tile, mode);
  }
  updateTileVideo(tile, true);
}

// The audio mode the user chose, which a quiet tile holds until the job ends.
function chosenAudioMode(tile) {
  return tile.heldAudioMode === null ? tile.audio.mode : tile.heldAudioMode;
}

async function setTileAudioMode(tile, mode) {
  if (tile.quietJob) {
    tile.heldAudioMode = mode;
  } else {
    await tile.audio.setMode(mode);
  }
  updateTileAudioButtons(tile);
}

function query(params) {
  const out = [];
  for (const key of Object.keys(params)) {
    const val = params[key];
    if (val !== "" && val !== undefined && val !== null) {
      out.push(encodeURIComponent(key) + "=" + encodeURIComponent(String(val)));
    }
  }
  return out.length ? "?" + out.join("&") : "";
}

function formatRate(bps) {
  if (!bps || bps <= 0) return "";
  if (bps >= 1024 * 1024) return (bps / (1024 * 1024)).toFixed(1) + " MB/s";
  return Math.round(bps / 1024) + " KB/s";
}

function syncDisplayGeometry(tile) {
  const mode = tile.aspectOverride || aspectSelect.value;
  const rot = tile.rotation || 0;
  const swapped = rot === 90 || rot === 270;
  const srcW = modeSelect.value === "raw"
    ? (tile.lastFrameW || tile.videoStats.width || 0)
    : (tile.img.naturalWidth || tile.lastFrameW || 0);
  const srcH = modeSelect.value === "raw"
    ? (tile.lastFrameH || tile.videoStats.height || 0)
    : (tile.img.naturalHeight || tile.lastFrameH || 0);
  const srcType = modeSelect.value === "raw"
    ? (tile.lastFrameSource || tile.videoStats.source || "")
    : "";
  const resolved = tile.resolvedAspect || resolveDisplayAspect({
    mode,
    width: srcW,
    height: srcH,
    source: srcType,
    coreId: tile.lastCoreName,
    rotation: rot,
  });
  const sw = tile.screen.clientWidth;
  const sh = tile.screen.clientHeight;
  const box = fitDisplayBox(sw, sh, resolved.ratio, resolved.isFill);
  if (box) {
    tile.canvas.style.width = box.width + "px";
    tile.canvas.style.height = box.height + "px";
    tile.canvas.style.transform = "";
    if (swapped) {
      tile.img.style.width = box.height + "px";
      tile.img.style.height = box.width + "px";
      tile.img.style.transform = "translate(-50%, -50%) rotate(" + rot + "deg)";
    } else {
      tile.img.style.width = box.width + "px";
      tile.img.style.height = box.height + "px";
      tile.img.style.transform = "";
    }
  } else {
    tile.canvas.style.width = "";
    tile.canvas.style.height = "";
    tile.canvas.style.transform = "";
    tile.img.style.width = "";
    tile.img.style.height = "";
    tile.img.style.transform = "";
  }
}

function updateTileDisplayButtons(tile) {
  const resolvedLabel = tile.resolvedAspect && tile.resolvedAspect.label ? tile.resolvedAspect.label : "";
  tile.aspectBtn.textContent = aspectButtonLabel(tile.aspectOverride);
  tile.aspectBtn.classList.toggle("is-on", tile.aspectOverride !== "");
  if (tile.aspectOverride) {
    tile.aspectBtn.title = "Per-tile aspect: " + tile.aspectOverride +
      (resolvedLabel ? " (" + resolvedLabel + ")" : "") + " (click to cycle)";
  } else {
    tile.aspectBtn.title = "Per-tile aspect override (using global: " + aspectSelect.value +
      (resolvedLabel ? ", " + resolvedLabel : "") + ")";
  }
  tile.rotBtn.textContent = tile.rotation + "°";
  tile.rotBtn.classList.toggle("is-on", tile.rotation !== 0);
  tile.rotBtn.title = "Rotate display (" + tile.rotation + "° CW)";
}

function applyAspectAndFilter(tile) {
  const mode = tile.aspectOverride || aspectSelect.value;
  const filter = filterSelect.value;
  const rot = tile.rotation || 0;
  const swapped = rot === 90 || rot === 270;
  const srcW = modeSelect.value === "raw"
    ? (tile.lastFrameW || tile.videoStats.width || 0)
    : (tile.img.naturalWidth || tile.lastFrameW || 0);
  const srcH = modeSelect.value === "raw"
    ? (tile.lastFrameH || tile.videoStats.height || 0)
    : (tile.img.naturalHeight || tile.lastFrameH || 0);
  const srcType = modeSelect.value === "raw"
    ? (tile.lastFrameSource || tile.videoStats.source || "")
    : "";
  const resolved = resolveDisplayAspect({
    mode,
    width: srcW,
    height: srcH,
    source: srcType,
    coreId: tile.lastCoreName,
    rotation: rot,
  });
  tile.resolvedAspect = resolved;

  tile.screen.classList.remove("aspect-auto", "aspect-4-3", "aspect-16-9", "aspect-native", "aspect-fill", "rot-90", "rot-270");
  tile.screen.classList.add("aspect-" + mode);
  if (rot === 90) tile.screen.classList.add("rot-90");
  if (rot === 270) tile.screen.classList.add("rot-270");

  if (resolved.isFill) {
    tile.screen.style.aspectRatio = swapped ? "3 / 4" : "";
  } else {
    tile.screen.style.aspectRatio = resolved.darW + " / " + resolved.darH;
  }
  tile.screen.classList.remove("filter-pixelated", "filter-smooth");
  tile.screen.classList.add("filter-" + filter);
  tile.renderer.setFilter(filter);
  tile.renderer.setRotation(rot);
  updateTileDisplayButtons(tile);
  syncDisplayGeometry(tile);
  requestAnimationFrame(() => {
    if (!tile.disposed) syncDisplayGeometry(tile);
  });
}

function toggleFullscreen(tile) {
  if (!tile || tile.disposed) return;
  if (document.fullscreenElement === tile.card) {
    if (typeof document.exitFullscreen === "function") {
      document.exitFullscreen().catch(() => {});
    }
    return;
  }
  if (typeof tile.card.requestFullscreen === "function") {
    tile.card.requestFullscreen().catch(() => setFocus(tile));
    return;
  }
  setFocus(tile);
}

function setFocus(tile) {
  if (focusedTile === tile) {
    tile = null;
  }
  if (focusedTile) {
    const prev = focusedTile;
    prev.card.classList.remove("focused");
    prev.focusBtn.textContent = "Focus";
    focusedTile = null;
    requestAnimationFrame(() => { if (!prev.disposed) syncDisplayGeometry(prev); });
  }
  if (tile) {
    focusedTile = tile;
    tile.card.classList.add("focused");
    tile.focusBtn.textContent = "Unfocus";
    focusBackdrop.hidden = false;
    requestAnimationFrame(() => { if (!tile.disposed) syncDisplayGeometry(tile); });
  } else {
    focusBackdrop.hidden = true;
  }
}

function clearMjpegRetry(tile) {
  if (tile.mjpegRetryTimer) {
    clearTimeout(tile.mjpegRetryTimer);
    tile.mjpegRetryTimer = null;
  }
  if (tile.mjpegProbeAbort) {
    tile.mjpegProbeAbort.abort();
    tile.mjpegProbeAbort = null;
  }
}

function scheduleMjpegRetry(tile) {
  if (tile.disposed || isPaused(tile) || tile.videoUnsupported || modeSelect.value !== "mjpeg" || tile.mjpegRetryTimer) {
    return;
  }
  tile.streamFailed = true;
  const delay = tile.mjpegRetryDelayMs;
  tile.mjpegRetryDelayMs = Math.min(delay * 2, 15000);
  tile.overlay.textContent = "Reconnecting...";
  tile.overlay.hidden = false;
  tile.mjpegRetryTimer = setTimeout(() => {
    tile.mjpegRetryTimer = null;
    if (!tile.disposed && !isPaused(tile) && !tile.videoUnsupported && effectiveVideoMode(tile) === "mjpeg") {
      updateTileVideo(tile, true);
    }
  }, delay);
}

async function probeMjpegUnsupported(tile) {
  if (tile.disposed || isPaused(tile) || effectiveVideoMode(tile) !== "mjpeg") return;
  const gen = tile.streamGen;
  const src = srcSelect.value;
  if (tile.mjpegProbeAbort) {
    tile.mjpegProbeAbort.abort();
  }
  const abort = new AbortController();
  tile.mjpegProbeAbort = abort;
  const isStale = () => (
    tile.disposed ||
    gen !== tile.streamGen ||
    isPaused(tile) ||
    effectiveVideoMode(tile) !== "mjpeg" ||
    abort.signal.aborted
  );
  try {
    const fetchOpts = {
      cache: "no-store",
      signal: abort.signal,
    };
    const headers = tileHeaders(tile);
    if (headers) fetchOpts.headers = headers;
    const resp = await fetch(tileDisplayFrameUrl(tile, src, "raw"), fetchOpts);
    if (isStale()) return;
    if (resp.ok) {
      abort.abort();
      if (tile.mjpegProbeAbort === abort) tile.mjpegProbeAbort = null;
      scheduleMjpegRetry(tile);
      return;
    }
    let errCode = "";
    try {
      const payload = await resp.json();
      errCode = payload && payload.error && payload.error.code ? String(payload.error.code) : "";
    } catch (_) {}
    if (isStale()) return;
    if (errCode === "UNSUPPORTED_OPERATION" || resp.status === 422 || resp.status === 501) {
      tile.videoUnsupported = true;
      tile.unsupportedCore = tile.lastCoreKey;
      tile.streamFailed = false;
      clearMjpegRetry(tile);
      tile.img.removeAttribute("src");
      tile.img.hidden = true;
      tile.canvas.hidden = true;
      tile.overlay.textContent = "Capture unsupported on this kit";
      tile.overlay.hidden = false;
      tile.videoState = "unsupported";
      if (tile.viewState === "full" && !tile.hasExplicitPref) {
        setTileViewState(tile, "minimized", false);
      }
      return;
    }
  } catch (_) {
    if (isStale()) return;
  } finally {
    if (tile.mjpegProbeAbort === abort) tile.mjpegProbeAbort = null;
  }
  if (!isStale()) {
    scheduleMjpegRetry(tile);
  }
}

function updateTileLinks(tile) {
  const src = srcSelect.value;
  const fps = fpsSelect.value;
  tile.snapLink.href = tileDisplayFrameUrl(tile, src, "png");
  tile.snapLink.download = formatSnapshotFilename(tile.name, tile.lastCoreName);
  if (tile.direct) {
    tile.mkvLink.hidden = true;
    tile.mkvLink.removeAttribute("href");
  } else {
    tile.mkvLink.hidden = false;
    tile.mkvLink.href = "/api/v1/session/av/stream" + query({ target: tile.name, source: src, format: "mkv", fps: fps });
  }
}

function updateTileVideo(tile, forceRetry) {
  if (tile.disposed) return;
  const mode = effectiveVideoMode(tile);
  const src = srcSelect.value;
  const fps = fpsSelect.value;
  const active = !isPaused(tile);

  tile.streamGen += 1;
  clearMjpegRetry(tile);
  updateTileLinks(tile);
  tile.pauseBtn.textContent = tile.paused ? "Resume" : "Pause";
  applyAspectAndFilter(tile);

  if (forceRetry) {
    tile.videoUnsupported = false;
    tile.unsupportedCore = "";
  }
  if (!active) {
    tile.streamFailed = false;
    tile.fesf.stop();
    tile.img.removeAttribute("src");
    tile.canvas.hidden = true;
    tile.img.hidden = true;
    tile.overlay.textContent = tile.quietJob
      ? "Paused for a performance test until this job ends: " + tile.quietJob
      : "Paused";
    tile.overlay.hidden = false;
    tile.videoState = "paused";
    return;
  }
  if (tile.videoUnsupported) {
    tile.fesf.stop();
    tile.img.removeAttribute("src");
    tile.canvas.hidden = true;
    tile.img.hidden = true;
    tile.overlay.textContent = "Capture unsupported on this kit";
    tile.overlay.hidden = false;
    tile.videoState = "unsupported";
    return;
  }

  if (mode === "raw") {
    tile.img.removeAttribute("src");
    tile.img.hidden = true;
    tile.canvas.hidden = false;
    const url = tileDisplayStreamUrl(tile, "raw", src, fps, false);
    if (forceRetry || !tile.fesf.running || tile.fesf.url !== url) {
      tile.fesf.resetStats();
      tile.videoStats = {};
      tile.lastFrameW = 0;
      tile.lastFrameH = 0;
      tile.lastFrameSource = "";
      applyAspectAndFilter(tile);
      tile.fesf.restart(url, tileHeaders(tile));
    }
  } else {
    tile.fesf.stop();
    tile.canvas.hidden = true;
    tile.img.hidden = false;
    tile.lastFrameW = 0;
    tile.lastFrameH = 0;
    tile.lastFrameSource = "";
    applyAspectAndFilter(tile);
    tile.overlay.textContent = "Connecting...";
    tile.overlay.hidden = false;
    tile.img.src = tileDisplayStreamUrl(tile, "mjpeg", src, fps, forceRetry);
  }
}

function updateTileAudioButtons(tile) {
  const mode = chosenAudioMode(tile);
  tile.listenBtn.textContent = mode === "listen" ? "Mute" : "Listen";
  tile.listenBtn.classList.toggle("is-listen", mode === "listen");
  tile.metersBtn.textContent = mode === "meters" || mode === "listen" ? "Meters On" : "Meters";
  tile.metersBtn.classList.toggle("is-on", mode === "meters" || mode === "listen");
  if (tile.audio.mode === "off") {
    tile.audioBadge.textContent = "OFF";
    tile.audioBadge.className = "badge silent";
    tile.audioSrcBadge.hidden = true;
    tile.fillL.style.width = "0%";
    tile.fillR.style.width = "0%";
    tile.peakL.style.opacity = "0";
    tile.peakR.style.opacity = "0";
    tile.audioStats = null;
  }
}

async function applyTileAudioMode(tile, mode) {
  if (tile.disposed) return;
  if (tile.viewState !== "full" && mode !== "off") return;
  if (mode === "listen") {
    if (listeningTile && listeningTile !== tile) {
      const prev = listeningTile;
      listeningTile = null;
      await setTileAudioMode(prev, metersAll ? "meters" : "off");
    }
    listeningTile = tile;
  } else if (listeningTile === tile) {
    listeningTile = null;
  }
  await setTileAudioMode(tile, mode);
}

function renderTileTelemetry(tile) {
  if (tile.viewState !== "full") return;
  const parts = [];
  const vs = tile.videoStats || {};
  const as = tile.audioStats;

  if (tile.videoState === "unsupported") {
    parts.push("capture unsupported");
  } else if (modeSelect.value === "raw") {
    if (vs.width > 0 && vs.height > 0) {
      const arLabel = tile.resolvedAspect && tile.resolvedAspect.label ? tile.resolvedAspect.label : "";
      parts.push(arLabel ? (vs.width + "x" + vs.height + " (" + arLabel + ")") : (vs.width + "x" + vs.height));
    }
    if (vs.source) parts.push(vs.source);
    if (vs.fps > 0) parts.push(vs.fps.toFixed(1) + " fps");
    if (vs.bytesPerSec > 0) parts.push(formatRate(vs.bytesPerSec));
    if (vs.droppedFrames > 0) parts.push("vdrop " + vs.droppedFrames);
    parts.push(tile.renderer.backend);
  } else {
    parts.push("mjpeg");
    if (tile.mjpegRes) {
      const arLabel = tile.resolvedAspect && tile.resolvedAspect.label ? tile.resolvedAspect.label : "";
      parts.push(arLabel ? (tile.mjpegRes + " (" + arLabel + ")") : tile.mjpegRes);
    }
    if (fpsSelect.value) parts.push("target " + fpsSelect.value + " fps");
  }

  if (as) {
    if (as.lostBlocks > 0) parts.push("adrop " + as.lostBlocks);
    if (as.playbackBackend && as.playbackBackend !== "none") parts.push(as.playbackBackend);
    tile.fillL.style.width = Math.round(as.levelL * 100) + "%";
    tile.fillR.style.width = Math.round(as.levelR * 100) + "%";
    tile.peakL.style.left = Math.min(99, Math.round(as.peakHoldL * 100)) + "%";
    tile.peakR.style.left = Math.min(99, Math.round(as.peakHoldR * 100)) + "%";
    tile.peakL.style.opacity = as.peakHoldL > 0.02 ? "0.9" : "0";
    tile.peakR.style.opacity = as.peakHoldR > 0.02 ? "0.9" : "0";

    tile.audioBadge.textContent = as.channelMode.toUpperCase();
    tile.audioBadge.className = "badge " + as.channelMode;
    if (as.source) {
      tile.audioSrcBadge.textContent = as.source;
      tile.audioSrcBadge.hidden = false;
    } else {
      tile.audioSrcBadge.hidden = true;
    }

    if (vs.monoNS > 0n && as.monoNS > 0n) {
      const diffMS = Number(vs.monoNS - as.monoNS) / 1e6;
      if (Number.isFinite(diffMS) && Math.abs(diffMS) < 60000) {
        const sign = diffMS >= 0 ? "+" : "";
        parts.push("A/V " + sign + diffMS.toFixed(0) + "ms");
      }
    }
  }

  tile.telemetry.textContent = parts.length ? parts.join(" · ") : (tile.videoState || "idle");
}

function buildTile(name, initialState, hasExplicitPref, displayPref, directConfig) {
  const direct = directConfig || null;
  const prefKey = direct ? ("direct:" + direct.id) : name;
  const card = document.createElement("section");
  card.className = "tile";

  const head = document.createElement("div");
  head.className = "tile-head";
  const title = document.createElement("span");
  title.className = "tile-name";
  title.textContent = name || "default";
  if (direct) {
    title.title = direct.baseUrl;
  }
  const core = document.createElement("span");
  core.className = "tile-core";
  const badge = document.createElement("span");
  badge.className = "badge";
  badge.textContent = "checking";
  const leaseBadge = document.createElement("span");
  leaseBadge.className = "badge lease";
  leaseBadge.hidden = true;
  const directBadge = direct ? document.createElement("span") : null;
  if (directBadge) {
    directBadge.className = "badge direct-badge";
    directBadge.textContent = "direct";
    directBadge.title = direct.baseUrl;
  }
  const reduceBtn = document.createElement("button");
  reduceBtn.type = "button";
  reduceBtn.className = "head-btn";
  reduceBtn.textContent = "−";
  reduceBtn.title = "Reduce to status bar";
  reduceBtn.setAttribute("aria-label", "Reduce " + (name || "default"));
  const hideBtn = document.createElement("button");
  hideBtn.type = "button";
  hideBtn.className = "head-btn";
  hideBtn.textContent = "×";
  hideBtn.title = "Hide kit";
  hideBtn.setAttribute("aria-label", "Hide " + (name || "default"));
  const removeBtn = direct ? document.createElement("button") : null;
  if (removeBtn) {
    removeBtn.type = "button";
    removeBtn.className = "head-btn btn-danger";
    removeBtn.textContent = "Del";
    removeBtn.title = "Remove direct kit";
    removeBtn.setAttribute("aria-label", "Remove direct kit " + name);
  }
  head.appendChild(title);
  if (directBadge) head.appendChild(directBadge);
  head.appendChild(core);
  head.appendChild(badge);
  head.appendChild(leaseBadge);
  head.appendChild(reduceBtn);
  head.appendChild(hideBtn);
  if (removeBtn) head.appendChild(removeBtn);

  const dockPill = document.createElement("div");
  dockPill.className = "dock-pill";
  const dockName = document.createElement("span");
  dockName.className = "dock-name";
  dockName.textContent = name || "default";
  const dockCore = document.createElement("span");
  dockCore.className = "dock-core";
  const dockBadge = document.createElement("span");
  dockBadge.className = "badge";
  dockBadge.textContent = "checking";
  const dockLeaseBadge = document.createElement("span");
  dockLeaseBadge.className = "badge lease";
  dockLeaseBadge.hidden = true;
  const dockExpandBtn = document.createElement("button");
  dockExpandBtn.type = "button";
  dockExpandBtn.textContent = "Expand";
  const dockHideBtn = document.createElement("button");
  dockHideBtn.type = "button";
  dockHideBtn.textContent = "Hide";
  const dockRemoveBtn = direct ? document.createElement("button") : null;
  if (dockRemoveBtn) {
    dockRemoveBtn.type = "button";
    dockRemoveBtn.className = "btn-danger";
    dockRemoveBtn.textContent = "Remove";
  }
  dockPill.appendChild(dockName);
  dockPill.appendChild(dockCore);
  dockPill.appendChild(dockBadge);
  dockPill.appendChild(dockLeaseBadge);
  dockPill.appendChild(dockExpandBtn);
  dockPill.appendChild(dockHideBtn);
  if (dockRemoveBtn) dockPill.appendChild(dockRemoveBtn);

  const screen = document.createElement("div");
  screen.className = "screen aspect-" + aspectSelect.value + " filter-" + filterSelect.value;
  const canvas = document.createElement("canvas");
  const img = document.createElement("img");
  img.alt = (name || "default") + " live stream";
  img.hidden = true;
  const overlay = document.createElement("div");
  overlay.className = "overlay-msg";
  overlay.textContent = "Connecting...";
  screen.appendChild(canvas);
  screen.appendChild(img);
  screen.appendChild(overlay);

  const meters = document.createElement("div");
  meters.className = "meters";
  const metersTitle = document.createElement("span");
  metersTitle.className = "meter-lbl";
  metersTitle.textContent = "AF";
  const metersBars = document.createElement("div");
  metersBars.className = "meters-bars";

  function makeMeterRow(lbl) {
    const row = document.createElement("div");
    row.className = "meter-row";
    const label = document.createElement("span");
    label.className = "meter-lbl mono";
    label.textContent = lbl;
    const track = document.createElement("div");
    track.className = "meter-track";
    const fill = document.createElement("div");
    fill.className = "meter-fill";
    const peak = document.createElement("div");
    peak.className = "meter-peak";
    track.appendChild(fill);
    track.appendChild(peak);
    row.appendChild(label);
    row.appendChild(track);
    return { row, fill, peak };
  }

  const rowL = makeMeterRow("L");
  const rowR = makeMeterRow("R");
  metersBars.appendChild(rowL.row);
  metersBars.appendChild(rowR.row);

  const audioBadges = document.createElement("div");
  audioBadges.className = "audio-badges";
  const audioSrcBadge = document.createElement("span");
  audioSrcBadge.className = "badge src";
  audioSrcBadge.hidden = true;
  const audioBadge = document.createElement("span");
  audioBadge.className = "badge silent";
  audioBadge.textContent = "OFF";
  audioBadges.appendChild(audioSrcBadge);
  audioBadges.appendChild(audioBadge);

  meters.appendChild(metersTitle);
  meters.appendChild(metersBars);
  meters.appendChild(audioBadges);

  const foot = document.createElement("div");
  foot.className = "tile-foot";
  const pauseBtn = document.createElement("button");
  pauseBtn.type = "button";
  pauseBtn.textContent = "Pause";
  const listenBtn = document.createElement("button");
  listenBtn.type = "button";
  listenBtn.textContent = "Listen";
  const metersBtn = document.createElement("button");
  metersBtn.type = "button";
  metersBtn.textContent = "Meters";
  const focusBtn = document.createElement("button");
  focusBtn.type = "button";
  focusBtn.textContent = "Focus";
  const fsBtn = document.createElement("button");
  fsBtn.type = "button";
  fsBtn.textContent = "FS";
  fsBtn.title = "Fullscreen (double-click screen or press F)";
  const aspectBtn = document.createElement("button");
  aspectBtn.type = "button";
  aspectBtn.textContent = "AR";
  const rotBtn = document.createElement("button");
  rotBtn.type = "button";
  rotBtn.textContent = "0°";
  const spacer = document.createElement("span");
  spacer.className = "spacer";
  const snapLink = document.createElement("a");
  snapLink.className = "btn";
  snapLink.download = formatSnapshotFilename(name, "");
  snapLink.textContent = "PNG";
  const mkvLink = document.createElement("a");
  mkvLink.className = "btn";
  mkvLink.textContent = "MKV";

  foot.appendChild(pauseBtn);
  foot.appendChild(listenBtn);
  foot.appendChild(metersBtn);
  foot.appendChild(focusBtn);
  foot.appendChild(fsBtn);
  foot.appendChild(aspectBtn);
  foot.appendChild(rotBtn);
  foot.appendChild(spacer);
  foot.appendChild(snapLink);
  foot.appendChild(mkvLink);

  const telemetry = document.createElement("div");
  telemetry.className = "telemetry mono";
  telemetry.textContent = "waiting...";

  card.appendChild(head);
  card.appendChild(screen);
  card.appendChild(meters);
  card.appendChild(foot);
  card.appendChild(telemetry);

  const renderer = new VideoRenderer(canvas);
  const savedAspect = (displayPref && typeof displayPref.aspect === "string" && VALID_ASPECTS.has(displayPref.aspect)) ? displayPref.aspect : "";
  const savedRot = (displayPref && (displayPref.rot === 90 || displayPref.rot === 270)) ? displayPref.rot : 0;
  const tile = {
    name,
    prefKey,
    direct,
    disposed: false,
    viewState: initialState || "full",
    hasExplicitPref: Boolean(hasExplicitPref),
    aspectOverride: savedAspect,
    rotation: savedRot,
    lastFrameW: 0,
    lastFrameH: 0,
    lastFrameSource: "",
    resolvedAspect: null,
    paused: false,
    quietJob: "",
    heldAudioMode: null,
    wasOffline: false,
    streamFailed: false,
    videoUnsupported: false,
    unsupportedCore: "",
    lastCoreKey: "",
    lastCoreName: "",
    streamGen: 0,
    mjpegRetryTimer: null,
    mjpegProbeAbort: null,
    mjpegRetryDelayMs: 1500,
    mjpegRes: "",
    videoState: "connecting",
    videoStats: {},
    audioStats: null,
    card,
    core,
    badge,
    leaseBadge,
    dockPill,
    dockCore,
    dockBadge,
    dockLeaseBadge,
    dockExpandBtn,
    dockHideBtn,
    screen,
    canvas,
    img,
    overlay,
    fillL: rowL.fill,
    fillR: rowR.fill,
    peakL: rowL.peak,
    peakR: rowR.peak,
    audioBadge,
    audioSrcBadge,
    pauseBtn,
    listenBtn,
    metersBtn,
    focusBtn,
    fsBtn,
    aspectBtn,
    rotBtn,
    snapLink,
    mkvLink,
    telemetry,
    renderer,
    fesf: null,
    audio: null,
  };

  tile.fesf = new FESFStreamClient("", {
    onFrame: (hdr, pixels) => {
      if (tile.disposed) return;
      tile.renderer.renderRGB24(hdr.width, hdr.height, pixels);
      if (hdr.width !== tile.lastFrameW || hdr.height !== tile.lastFrameH || hdr.source !== tile.lastFrameSource) {
        tile.lastFrameW = hdr.width;
        tile.lastFrameH = hdr.height;
        tile.lastFrameSource = hdr.source;
        applyAspectAndFilter(tile);
      }
      tile.overlay.hidden = true;
      tile.streamFailed = false;
    },
    onStats: (stats) => {
      if (tile.disposed) return;
      tile.videoStats = stats;
    },
    onState: (state, reason) => {
      if (tile.disposed) return;
      tile.videoState = state;
      if (state === "live") {
        tile.streamFailed = false;
      } else if (state === "connecting") {
        tile.overlay.textContent = "Connecting...";
        tile.overlay.hidden = false;
      } else if (state === "reconnecting") {
        tile.streamFailed = true;
        tile.overlay.textContent = reason.endsWith(" KIT_STARTING")
          ? "Waiting for the kit's software to start..."
          : (reason ? "Reconnecting (" + reason + ")" : "Reconnecting...");
        tile.overlay.hidden = false;
      } else if (state === "unsupported") {
        tile.videoUnsupported = true;
        tile.unsupportedCore = tile.lastCoreKey;
        tile.streamFailed = false;
        tile.canvas.hidden = true;
        tile.overlay.textContent = reason || "Capture unsupported on this kit";
        tile.overlay.hidden = false;
        if (tile.viewState === "full" && !tile.hasExplicitPref) {
          setTileViewState(tile, "minimized", false);
        }
      }
    },
  });

  tile.audio = new FESAAudioClient(tileAudioStreamUrl(tile), {
    headers: tileHeaders(tile),
    onTelemetry: (stats) => {
      if (tile.disposed) return;
      tile.audioStats = stats;
    },
    onState: (state) => {
      if (tile.disposed) return;
      if (state === "reconnecting" && tile.audio.mode !== "off") {
        tile.audioBadge.textContent = "WAIT";
        tile.audioBadge.className = "badge mono";
      } else if (state === "unsupported") {
        if (listeningTile === tile) listeningTile = null;
        updateTileAudioButtons(tile);
        tile.audioBadge.textContent = "N/A";
        tile.audioBadge.className = "badge silent";
      }
    },
  });
  tile.audio.setVolume(Number(volumeRange.value) / 100);

  img.addEventListener("load", () => {
    if (tile.disposed) return;
    tile.streamFailed = false;
    tile.mjpegRetryDelayMs = 1500;
    tile.overlay.hidden = true;
    clearMjpegRetry(tile);
    if (img.naturalWidth > 0 && img.naturalHeight > 0) {
      tile.mjpegRes = img.naturalWidth + "x" + img.naturalHeight;
      if (img.naturalWidth !== tile.lastFrameW || img.naturalHeight !== tile.lastFrameH || tile.lastFrameSource !== "") {
        tile.lastFrameW = img.naturalWidth;
        tile.lastFrameH = img.naturalHeight;
        tile.lastFrameSource = "";
        applyAspectAndFilter(tile);
      } else {
        syncDisplayGeometry(tile);
      }
    }
  });
  img.addEventListener("error", () => {
    if (tile.disposed) return;
    if (!tile.videoUnsupported) {
      probeMjpegUnsupported(tile);
    }
  });

  screen.addEventListener("click", () => {
    if (document.fullscreenElement === tile.card) return;
    setFocus(tile);
  });
  screen.addEventListener("dblclick", (ev) => {
    ev.preventDefault();
    toggleFullscreen(tile);
  });
  focusBtn.addEventListener("click", () => setFocus(tile));
  fsBtn.addEventListener("click", () => toggleFullscreen(tile));
  aspectBtn.addEventListener("click", () => {
    const idx = ASPECT_CYCLE.indexOf(tile.aspectOverride);
    tile.aspectOverride = ASPECT_CYCLE[(idx + 1) % ASPECT_CYCLE.length];
    saveTileDisplayPref(tilePrefKey(tile), tile.aspectOverride, tile.rotation);
    applyAspectAndFilter(tile);
  });
  rotBtn.addEventListener("click", () => {
    const idx = ROTATION_CYCLE.indexOf(tile.rotation);
    tile.rotation = ROTATION_CYCLE[(idx + 1) % ROTATION_CYCLE.length];
    saveTileDisplayPref(tilePrefKey(tile), tile.aspectOverride, tile.rotation);
    applyAspectAndFilter(tile);
  });
  const refreshSnapFilename = () => {
    tile.snapLink.download = formatSnapshotFilename(tile.name, tile.lastCoreName);
  };
  snapLink.addEventListener("mousedown", refreshSnapFilename);
  snapLink.addEventListener("click", (ev) => {
    refreshSnapFilename();
    if (!tile.direct) return;
    ev.preventDefault();
    const fetchOpts = { cache: "no-store" };
    const headers = tileHeaders(tile);
    if (headers) fetchOpts.headers = headers;
    fetch(tileDisplayFrameUrl(tile, srcSelect.value, "png"), fetchOpts)
      .then((resp) => {
        if (!resp.ok) throw new Error("HTTP " + resp.status);
        return resp.blob();
      })
      .then((blob) => {
        const objUrl = URL.createObjectURL(blob);
        const a = document.createElement("a");
        a.href = objUrl;
        a.download = formatSnapshotFilename(tile.name, tile.lastCoreName);
        document.body.appendChild(a);
        a.click();
        a.remove();
        setTimeout(() => URL.revokeObjectURL(objUrl), 1000);
      })
      .catch(() => {});
  });
  reduceBtn.addEventListener("click", () => setTileViewState(tile, "minimized", true));
  hideBtn.addEventListener("click", () => setTileViewState(tile, "hidden", true));
  dockExpandBtn.addEventListener("click", () => setTileViewState(tile, "full", true));
  dockHideBtn.addEventListener("click", () => setTileViewState(tile, "hidden", true));
  if (removeBtn) removeBtn.addEventListener("click", () => removeDirectKitTile(tile));
  if (dockRemoveBtn) dockRemoveBtn.addEventListener("click", () => removeDirectKitTile(tile));
  pauseBtn.addEventListener("click", () => {
    tile.paused = !tile.paused;
    updateTileVideo(tile, false);
  });
  listenBtn.addEventListener("click", () => {
    const next = chosenAudioMode(tile) === "listen" ? (metersAll ? "meters" : "off") : "listen";
    applyTileAudioMode(tile, next);
  });
  metersBtn.addEventListener("click", () => {
    const next = chosenAudioMode(tile) === "off" ? "meters" : "off";
    applyTileAudioMode(tile, next);
  });

  if (screenResizeObserver) {
    screenToTile.set(screen, tile);
    screenResizeObserver.observe(screen);
  }
  if (tile.viewState === "full") {
    updateTileVideo(tile, false);
    if (metersAll) {
      applyTileAudioMode(tile, "meters");
    } else {
      updateTileAudioButtons(tile);
    }
  } else {
    applyAspectAndFilter(tile);
    updateTileLinks(tile);
    updateTileAudioButtons(tile);
  }
  return tile;
}

function pollTileStatus(tile) {
  if (tile.disposed || tile.viewState === "hidden") return;
  const fetchOpts = { cache: "no-store" };
  const headers = tileHeaders(tile);
  if (headers) fetchOpts.headers = headers;
  fetch(tileStatusUrl(tile), fetchOpts)
    .then(async (resp) => {
      const body = await resp.json().catch(() => null);
      if (!resp.ok) {
        const err = new Error("HTTP " + resp.status);
        err.connection = body && body.connection ? body.connection : null;
        throw err;
      }
      return body;
    })
    .then((data) => {
      if (tile.disposed) return;
      setTileQuiet(tile, data && data.quiet_job ? String(data.quiet_job) : "");
      const st = data && data.state ? String(data.state) : "unknown";
      tile.badge.textContent = st;
      tile.badge.className = "badge " + (st === "active" ? "active" : (st === "idle" ? "idle" : ""));
      const rawCore = data && (data.core || data.observed_core || data.expected_core || (data.core_package && data.core_package.core_id));
      const coreId = rawCore ? (typeof rawCore === "object" ? (rawCore.id || "") : String(rawCore)) : "";
      const metaParts = [];
      if (coreId) metaParts.push(coreId);
      if (data && data.game_id) metaParts.push(String(data.game_id));
      const coreName = metaParts.filter(Boolean).join(" · ");
      tile.core.textContent = coreName;
      const prevCoreName = tile.lastCoreName;
      tile.lastCoreName = coreId;
      if (tile.lastCoreName !== prevCoreName) {
        applyAspectAndFilter(tile);
      }
      updateTileLeaseBadge(tile, data && data.connection);
      syncDockStatus(tile);
      const nextCoreKey = st + "|" + coreName;
      const coreChanged = tile.lastCoreKey !== "" && tile.lastCoreKey !== nextCoreKey;
      tile.lastCoreKey = nextCoreKey;
      if (tile.videoUnsupported && coreChanged) {
        tile.videoUnsupported = false;
        tile.unsupportedCore = "";
        tile.mjpegRetryDelayMs = 1500;
        if (tile.viewState === "full" && !isPaused(tile)) {
          updateTileVideo(tile, true);
        }
      } else if (tile.viewState === "full" && !tile.videoUnsupported && (tile.wasOffline || tile.streamFailed) && !isPaused(tile)) {
        tile.wasOffline = false;
        tile.streamFailed = false;
        tile.mjpegRetryDelayMs = 1500;
        updateTileVideo(tile, true);
      } else {
        tile.wasOffline = false;
      }
    })
    .catch((err) => {
      if (tile.disposed) return;
      tile.wasOffline = true;
      tile.badge.textContent = "offline";
      tile.badge.className = "badge error";
      tile.core.textContent = err && err.message ? err.message : "unavailable";
      updateTileLeaseBadge(tile, err && err.connection);
      syncDockStatus(tile);
    });
}

function pollStatuses() {
  tiles.forEach((tile) => {
    if (tile.viewState !== "hidden") {
      pollTileStatus(tile);
    }
  });
}

function cleanupTiles() {
  setFocus(null);
  listeningTile = null;
  if (pollTimer) {
    clearInterval(pollTimer);
    pollTimer = null;
  }
  if (screenResizeObserver) {
    screenResizeObserver.disconnect();
  }
  tiles.forEach(disposeTile);
  tiles = [];
  grid.textContent = "";
  dock.textContent = "";
  dock.hidden = true;
  showAllBtn.hidden = true;
}

function extractEnabledTargetNames(data) {
  const list = (data && Array.isArray(data.targets)) ? data.targets.filter((t) => t && t.enabled) : [];
  const seen = new Set();
  const names = [];
  for (const t of list) {
    const name = String(t.name || "");
    if (name && !seen.has(name)) {
      seen.add(name);
      names.push(name);
    }
  }
  return names;
}

function sameTargetSet(prevSet, nextNames) {
  if (!prevSet) return false;
  if (prevSet.size !== nextNames.length) return false;
  for (const name of nextNames) {
    if (!prevSet.has(name)) return false;
  }
  return true;
}

function buildServerTile(name, prefs, displayPrefs) {
  const hasPref = Object.prototype.hasOwnProperty.call(prefs, name);
  const displayPref = Object.prototype.hasOwnProperty.call(displayPrefs, name) ? displayPrefs[name] : null;
  return buildTile(name, hasPref ? prefs[name] : "full", hasPref, displayPref, null);
}

function reconcileServerTargets(nextEnabledNames) {
  const prefs = loadTilePrefs();
  const displayPrefs = loadTileDisplayPrefs();
  const existingServerByName = new Map();
  const existingDirectTiles = [];
  for (const tile of tiles) {
    if (tile.direct) {
      existingDirectTiles.push(tile);
    } else if (!existingServerByName.has(tile.name)) {
      existingServerByName.set(tile.name, tile);
    }
  }

  const nextServerNames = nextEnabledNames.length
    ? nextEnabledNames
    : (existingDirectTiles.length ? [] : [""]);
  const nextServerTiles = [];
  const keptTiles = new Set();
  const addedTiles = [];

  for (const name of nextServerNames) {
    const existing = existingServerByName.get(name);
    if (existing) {
      nextServerTiles.push(existing);
      keptTiles.add(existing);
    } else {
      const tile = buildServerTile(name, prefs, displayPrefs);
      nextServerTiles.push(tile);
      addedTiles.push(tile);
    }
  }

  for (const tile of tiles) {
    if (!tile.direct && !keptTiles.has(tile)) {
      disposeTile(tile);
    }
  }

  tiles = nextServerTiles.concat(existingDirectTiles);
  lastEnabledTargetSet = new Set(nextEnabledNames);
  syncLayout();
  addedTiles.forEach((tile) => {
    if (tile.viewState !== "hidden") {
      pollTileStatus(tile);
    }
  });
  if (!pollTimer && tiles.length > 0) {
    pollTimer = setInterval(pollStatuses, 3000);
  }
}

function stopTargetsPolling() {
  if (targetsPollTimer) {
    clearInterval(targetsPollTimer);
    targetsPollTimer = null;
  }
  if (targetsFetchAbort) {
    targetsFetchAbort.abort();
    targetsFetchAbort = null;
  }
  targetsFetchInFlight = false;
}

function ensureTargetsPolling() {
  if (pageDisposed || targetsPollTimer) return;
  targetsPollTimer = setInterval(pollTargets, TARGETS_POLL_INTERVAL_MS);
}

function resetTargetsPolling() {
  if (targetsPollTimer) {
    clearInterval(targetsPollTimer);
    targetsPollTimer = null;
  }
  ensureTargetsPolling();
}

function pollTargets() {
  if (pageDisposed || targetsFetchInFlight) return;
  const gen = ++targetsRequestGen;
  const abort = typeof AbortController === "function" ? new AbortController() : null;
  targetsFetchAbort = abort;
  targetsFetchInFlight = true;
  const fetchOpts = { cache: "no-store" };
  if (abort) fetchOpts.signal = abort.signal;

  fetch("/api/v1/targets", fetchOpts)
    .then((resp) => {
      if (!resp.ok) throw new Error("HTTP " + resp.status);
      return resp.json();
    })
    .then((data) => {
      if (pageDisposed || gen !== targetsRequestGen) return;
      if (!data || !Array.isArray(data.targets)) return;
      const nextNames = extractEnabledTargetNames(data);
      if (sameTargetSet(lastEnabledTargetSet, nextNames)) return;
      reconcileServerTargets(nextNames);
    })
    .catch(() => {
      // Leave existing tiles running on transient target-poll failures.
    })
    .finally(() => {
      if (targetsFetchAbort === abort) {
        targetsFetchAbort = null;
      }
      if (gen === targetsRequestGen) {
        targetsFetchInFlight = false;
      }
    });
}

function startTelemetry() {
  if (pageDisposed || telemetryTimer) return;
  telemetryTimer = setInterval(() => {
    tiles.forEach(renderTileTelemetry);
  }, 150);
}

function cleanupMonitor() {
  pageDisposed = true;
  targetsRequestGen += 1;
  stopTargetsPolling();
  if (telemetryTimer) {
    clearInterval(telemetryTimer);
    telemetryTimer = null;
  }
  cleanupTiles();
}

function restoreMonitor(ev) {
  if (!ev || !ev.persisted) return;
  pageDisposed = false;
  startTelemetry();
  loadTargets();
}

function loadTargets() {
  if (pageDisposed) return;
  const gen = ++targetsRequestGen;
  if (targetsFetchAbort) {
    targetsFetchAbort.abort();
    targetsFetchAbort = null;
  }
  const abort = typeof AbortController === "function" ? new AbortController() : null;
  targetsFetchAbort = abort;
  targetsFetchInFlight = true;
  lastEnabledTargetSet = null;
  resetTargetsPolling();

  cleanupTiles();
  const prefs = loadTilePrefs();
  const displayPrefs = loadTileDisplayPrefs();
  const directKits = loadDirectKits();
  const appendDirectTiles = () => {
    directKits.forEach((kit) => {
      const key = "direct:" + kit.id;
      const hasPref = Object.prototype.hasOwnProperty.call(prefs, key);
      const displayPref = Object.prototype.hasOwnProperty.call(displayPrefs, key) ? displayPrefs[key] : null;
      const tile = buildTile(kit.name, hasPref ? prefs[key] : "full", hasPref, displayPref, kit);
      tiles.push(tile);
    });
  };
  const fetchOpts = { cache: "no-store" };
  if (abort) fetchOpts.signal = abort.signal;
  fetch("/api/v1/targets", fetchOpts)
    .then((resp) => {
      if (!resp.ok) throw new Error("HTTP " + resp.status);
      return resp.json();
    })
    .then((data) => {
      if (pageDisposed || gen !== targetsRequestGen) return;
      const enabledNames = extractEnabledTargetNames(data);
      lastEnabledTargetSet = new Set(enabledNames);
      const names = enabledNames.length ? enabledNames : (directKits.length ? [] : [""]);
      names.forEach((name) => {
        tiles.push(buildServerTile(name, prefs, displayPrefs));
      });
      appendDirectTiles();
      syncLayout();
      pollStatuses();
      pollTimer = setInterval(pollStatuses, 3000);
    })
    .catch((err) => {
      if (pageDisposed || gen !== targetsRequestGen) return;
      if (directKits.length) {
        appendDirectTiles();
        syncLayout();
        pollStatuses();
        pollTimer = setInterval(pollStatuses, 3000);
        return;
      }
      targetCount.textContent = "0 kits";
      const note = document.createElement("div");
      note.className = "note";
      note.textContent = "Failed to load targets: " + (err && err.message ? err.message : "error");
      grid.appendChild(note);
    })
    .finally(() => {
      if (targetsFetchAbort === abort) {
        targetsFetchAbort = null;
      }
      if (gen === targetsRequestGen) {
        targetsFetchInFlight = false;
      }
    });
}

modeSelect.addEventListener("change", () => {
  saveGlobalSettings();
  tiles.forEach((t) => { if (t.viewState === "full") updateTileVideo(t, true); });
});
srcSelect.addEventListener("change", () => {
  saveGlobalSettings();
  tiles.forEach((t) => { if (t.viewState === "full") updateTileVideo(t, true); });
});
fpsSelect.addEventListener("change", () => {
  saveGlobalSettings();
  tiles.forEach((t) => { if (t.viewState === "full") updateTileVideo(t, false); });
});
aspectSelect.addEventListener("change", () => {
  saveGlobalSettings();
  tiles.forEach((t) => applyAspectAndFilter(t));
});
filterSelect.addEventListener("change", () => {
  saveGlobalSettings();
  tiles.forEach((t) => applyAspectAndFilter(t));
});
layoutSelect.addEventListener("change", () => {
  saveGlobalSettings();
  grid.classList.toggle("layout-compact", layoutSelect.value === "compact");
  grid.classList.toggle("layout-grid", layoutSelect.value !== "compact");
  requestAnimationFrame(() => tiles.forEach(syncDisplayGeometry));
});
volumeRange.addEventListener("input", () => {
  const pct = Number(volumeRange.value);
  volumeVal.textContent = pct + "%";
  saveGlobalSettings();
  tiles.forEach((t) => t.audio.setVolume(pct / 100));
});
metersAllBtn.addEventListener("click", () => {
  metersAll = !metersAll;
  metersAllBtn.textContent = metersAll ? "Meters All: On" : "Meters All: Off";
  metersAllBtn.classList.toggle("is-on", metersAll);
  saveGlobalSettings();
  tiles.forEach((t) => {
    if (t.viewState !== "full") return;
    if (metersAll && chosenAudioMode(t) === "off") {
      applyTileAudioMode(t, "meters");
    } else if (!metersAll && chosenAudioMode(t) === "meters") {
      applyTileAudioMode(t, "off");
    }
  });
});
pauseAllBtn.addEventListener("click", () => {
  globalPaused = !globalPaused;
  pauseAllBtn.textContent = globalPaused ? "Resume All" : "Pause All";
  pauseAllBtn.classList.toggle("is-on", globalPaused);
  tiles.forEach((t) => { if (t.viewState === "full") updateTileVideo(t, false); });
});
showAllBtn.addEventListener("click", () => {
  clearTilePrefs();
  tiles.forEach((t) => {
    if (t.viewState !== "full") {
      setTileViewState(t, "full", true);
    } else {
      t.hasExplicitPref = true;
      saveTilePref(tilePrefKey(t), "full");
    }
  });
});
refreshBtn.addEventListener("click", loadTargets);
function showDirectKitError(msg) {
  directKitError.textContent = msg;
  directKitError.hidden = !msg;
}
function closeDirectKitPanel() {
  directKitPanel.hidden = true;
  directKitForm.reset();
  showDirectKitError("");
}
addDirectBtn.addEventListener("click", () => {
  const opening = directKitPanel.hidden;
  directKitPanel.hidden = !opening;
  showDirectKitError("");
  if (opening) directKitUrl.focus();
});
directKitCancelBtn.addEventListener("click", closeDirectKitPanel);
directKitForm.addEventListener("submit", (ev) => {
  ev.preventDefault();
  const baseUrl = normalizeDirectBaseUrl(directKitUrl.value);
  if (!baseUrl) {
    showDirectKitError("Enter a valid http:// or https:// base URL.");
    return;
  }
  const name = directKitName.value.trim() || new URL(baseUrl).host;
  const id = Date.now().toString(36) + "-" + Math.random().toString(36).slice(2, 8);
  const kit = directKit(id, name, baseUrl, directKitToken.value.trim());
  const list = loadDirectKits();
  list.push(kit);
  saveDirectKits(list);
  const tile = buildTile(kit.name, "full", false, null, kit);
  tiles.push(tile);
  syncLayout();
  pollTileStatus(tile);
  if (!pollTimer) {
    pollTimer = setInterval(pollStatuses, 3000);
  }
  closeDirectKitPanel();
});
focusBackdrop.addEventListener("click", () => setFocus(null));
window.addEventListener("keydown", (ev) => {
  if (ev.key === "Escape" && focusedTile) {
    setFocus(null);
    return;
  }
  if (ev.ctrlKey || ev.metaKey || ev.altKey) return;
  const tag = ev.target && ev.target.tagName ? ev.target.tagName.toUpperCase() : "";
  if (tag === "INPUT" || tag === "SELECT" || tag === "TEXTAREA" || tag === "BUTTON") return;
  if (ev.key === "f" || ev.key === "F") {
    if (document.fullscreenElement) {
      if (typeof document.exitFullscreen === "function") {
        document.exitFullscreen().catch(() => {});
      }
      return;
    }
    const visible = tiles.filter((t) => t.viewState === "full");
    const target = focusedTile || (visible.length === 1 ? visible[0] : null);
    if (target) {
      ev.preventDefault();
      toggleFullscreen(target);
    }
  }
});
document.addEventListener("fullscreenchange", () => {
  tiles.forEach((tile) => {
    const active = document.fullscreenElement === tile.card;
    tile.fsBtn.textContent = active ? "Exit FS" : "FS";
    tile.fsBtn.classList.toggle("is-on", active);
  });
  requestAnimationFrame(() => tiles.forEach(syncDisplayGeometry));
});
window.addEventListener("resize", () => {
  requestAnimationFrame(() => tiles.forEach(syncDisplayGeometry));
});
window.addEventListener("pagehide", cleanupMonitor);
window.addEventListener("pageshow", restoreMonitor);

startTelemetry();

restoreGlobalSettings();
loadTargets();
