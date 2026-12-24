import { VideoRenderer } from "./webgl_renderer.js";
import { FESFStreamClient } from "./fesf_stream.js";
import { FESAAudioClient } from "./fesa_audio.js";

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

const TILE_PREFS_KEY = "fogcast.monitor.tilePrefs.v1";

let globalPaused = false;
let metersAll = false;
let listeningTile = null;
let focusedTile = null;
let tiles = [];
let pollTimer = null;
let telemetryTimer = null;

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
    saveTilePref(tile.name, nextState);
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
  tile.dockCore.textContent = tile.core.textContent;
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

function applyAspectAndFilter(tile) {
  const aspect = aspectSelect.value;
  const filter = filterSelect.value;
  tile.screen.classList.remove("aspect-4-3", "aspect-16-9", "aspect-native", "aspect-fill");
  tile.screen.classList.add("aspect-" + aspect);
  if (aspect === "native" && tile.videoStats.width > 0 && tile.videoStats.height > 0) {
    tile.screen.style.aspectRatio = tile.videoStats.width + " / " + tile.videoStats.height;
  } else {
    tile.screen.style.aspectRatio = "";
  }
  tile.screen.classList.remove("filter-pixelated", "filter-smooth");
  tile.screen.classList.add("filter-" + filter);
  tile.renderer.setFilter(filter);
}

function setFocus(tile) {
  if (focusedTile === tile) {
    tile = null;
  }
  if (focusedTile) {
    focusedTile.card.classList.remove("focused");
    focusedTile.focusBtn.textContent = "Focus";
    focusedTile = null;
  }
  if (tile) {
    focusedTile = tile;
    tile.card.classList.add("focused");
    tile.focusBtn.textContent = "Unfocus";
    focusBackdrop.hidden = false;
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
    if (!tile.disposed && !isPaused(tile) && !tile.videoUnsupported && modeSelect.value === "mjpeg") {
      updateTileVideo(tile, true);
    }
  }, delay);
}

async function probeMjpegUnsupported(tile) {
  if (tile.disposed || isPaused(tile) || modeSelect.value !== "mjpeg") return;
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
    modeSelect.value !== "mjpeg" ||
    abort.signal.aborted
  );
  try {
    const resp = await fetch("/api/v1/session/frame" + query({ target: tile.name, source: src, format: "raw" }), {
      cache: "no-store",
      signal: abort.signal,
    });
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
  tile.snapLink.href = "/api/v1/session/frame" + query({ target: tile.name, source: src, format: "png" });
  tile.mkvLink.href = "/api/v1/session/av/stream" + query({ target: tile.name, source: src, format: "mkv", fps: fps });
}

function updateTileVideo(tile, forceRetry) {
  if (tile.disposed) return;
  const mode = modeSelect.value;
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
    const url = "/api/v1/session/stream" + query({ target: tile.name, format: "raw", source: src, fps: fps });
    if (forceRetry || !tile.fesf.running || tile.fesf.url !== url) {
      tile.fesf.resetStats();
      tile.videoStats = {};
      tile.fesf.restart(url);
    }
  } else {
    tile.fesf.stop();
    tile.canvas.hidden = true;
    tile.img.hidden = false;
    tile.overlay.textContent = "Connecting...";
    tile.overlay.hidden = false;
    const params = { target: tile.name, format: "mjpeg", source: src, fps: fps };
    if (forceRetry) {
      params.r = String(tile.streamGen);
    }
    tile.img.src = "/api/v1/session/stream" + query(params);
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
      parts.push(vs.width + "x" + vs.height);
    }
    if (vs.source) parts.push(vs.source);
    if (vs.fps > 0) parts.push(vs.fps.toFixed(1) + " fps");
    if (vs.bytesPerSec > 0) parts.push(formatRate(vs.bytesPerSec));
    if (vs.droppedFrames > 0) parts.push("vdrop " + vs.droppedFrames);
    parts.push(tile.renderer.backend);
  } else {
    parts.push("mjpeg");
    if (tile.mjpegRes) parts.push(tile.mjpegRes);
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

function buildTile(name, initialState, hasExplicitPref) {
  const card = document.createElement("section");
  card.className = "tile";

  const head = document.createElement("div");
  head.className = "tile-head";
  const title = document.createElement("span");
  title.className = "tile-name";
  title.textContent = name || "default";
  const core = document.createElement("span");
  core.className = "tile-core";
  const badge = document.createElement("span");
  badge.className = "badge";
  badge.textContent = "checking";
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
  head.appendChild(title);
  head.appendChild(core);
  head.appendChild(badge);
  head.appendChild(reduceBtn);
  head.appendChild(hideBtn);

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
  const dockExpandBtn = document.createElement("button");
  dockExpandBtn.type = "button";
  dockExpandBtn.textContent = "Expand";
  const dockHideBtn = document.createElement("button");
  dockHideBtn.type = "button";
  dockHideBtn.textContent = "Hide";
  dockPill.appendChild(dockName);
  dockPill.appendChild(dockCore);
  dockPill.appendChild(dockBadge);
  dockPill.appendChild(dockExpandBtn);
  dockPill.appendChild(dockHideBtn);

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
  const spacer = document.createElement("span");
  spacer.className = "spacer";
  const snapLink = document.createElement("a");
  snapLink.className = "btn";
  snapLink.target = "_blank";
  snapLink.rel = "noopener";
  snapLink.textContent = "PNG";
  const mkvLink = document.createElement("a");
  mkvLink.className = "btn";
  mkvLink.textContent = "MKV";

  foot.appendChild(pauseBtn);
  foot.appendChild(listenBtn);
  foot.appendChild(metersBtn);
  foot.appendChild(focusBtn);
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
  const tile = {
    name,
    disposed: false,
    viewState: initialState || "full",
    hasExplicitPref: Boolean(hasExplicitPref),
    paused: false,
    quietJob: "",
    heldAudioMode: null,
    wasOffline: false,
    streamFailed: false,
    videoUnsupported: false,
    unsupportedCore: "",
    lastCoreKey: "",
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
    dockPill,
    dockCore,
    dockBadge,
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
      if (aspectSelect.value === "native") {
        tile.screen.style.aspectRatio = hdr.width + " / " + hdr.height;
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

  tile.audio = new FESAAudioClient("/api/v1/session/audio/stream" + query({ target: name, format: "fesa" }), {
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
      if (aspectSelect.value === "native") {
        tile.screen.style.aspectRatio = img.naturalWidth + " / " + img.naturalHeight;
      }
    }
  });
  img.addEventListener("error", () => {
    if (tile.disposed) return;
    if (!tile.videoUnsupported) {
      probeMjpegUnsupported(tile);
    }
  });

  screen.addEventListener("click", () => setFocus(tile));
  focusBtn.addEventListener("click", () => setFocus(tile));
  reduceBtn.addEventListener("click", () => setTileViewState(tile, "minimized", true));
  hideBtn.addEventListener("click", () => setTileViewState(tile, "hidden", true));
  dockExpandBtn.addEventListener("click", () => setTileViewState(tile, "full", true));
  dockHideBtn.addEventListener("click", () => setTileViewState(tile, "hidden", true));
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

  if (tile.viewState === "full") {
    updateTileVideo(tile, false);
    if (metersAll) {
      applyTileAudioMode(tile, "meters");
    } else {
      updateTileAudioButtons(tile);
    }
  } else {
    updateTileLinks(tile);
    updateTileAudioButtons(tile);
  }
  return tile;
}

function pollTileStatus(tile) {
  if (tile.disposed || tile.viewState === "hidden") return;
  fetch("/api/v1/status" + query({ target: tile.name }), { cache: "no-store" })
    .then((resp) => {
      if (!resp.ok) throw new Error("HTTP " + resp.status);
      return resp.json();
    })
    .then((data) => {
      if (tile.disposed) return;
      setTileQuiet(tile, data && data.quiet_job ? String(data.quiet_job) : "");
      const st = data && data.state ? String(data.state) : "unknown";
      tile.badge.textContent = st;
      tile.badge.className = "badge " + (st === "active" ? "active" : (st === "idle" ? "idle" : ""));
      const metaParts = [];
      if (data && data.core) metaParts.push(typeof data.core === "object" ? (data.core.id || "") : String(data.core));
      if (data && data.game_id) metaParts.push(String(data.game_id));
      const coreName = metaParts.filter(Boolean).join(" · ");
      tile.core.textContent = coreName;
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
  tiles.forEach((tile) => {
    tile.disposed = true;
    clearMjpegRetry(tile);
    tile.fesf.stop();
    tile.audio.stop();
    tile.img.removeAttribute("src");
    tile.renderer.dispose();
  });
  tiles = [];
  grid.textContent = "";
  dock.textContent = "";
  dock.hidden = true;
  showAllBtn.hidden = true;
}

function loadTargets() {
  cleanupTiles();
  if (pollTimer) {
    clearInterval(pollTimer);
    pollTimer = null;
  }
  const prefs = loadTilePrefs();
  fetch("/api/v1/targets", { cache: "no-store" })
    .then((resp) => {
      if (!resp.ok) throw new Error("HTTP " + resp.status);
      return resp.json();
    })
    .then((data) => {
      const list = (data && Array.isArray(data.targets)) ? data.targets.filter((t) => t && t.enabled) : [];
      const names = list.length ? list.map((t) => String(t.name || "")).filter(Boolean) : [""];
      names.forEach((name) => {
        const hasPref = Object.prototype.hasOwnProperty.call(prefs, name);
        const tile = buildTile(name, hasPref ? prefs[name] : "full", hasPref);
        tiles.push(tile);
      });
      syncLayout();
      pollStatuses();
      pollTimer = setInterval(pollStatuses, 3000);
    })
    .catch((err) => {
      targetCount.textContent = "0 kits";
      const note = document.createElement("div");
      note.className = "note";
      note.textContent = "Failed to load targets: " + (err && err.message ? err.message : "error");
      grid.appendChild(note);
    });
}

modeSelect.addEventListener("change", () => tiles.forEach((t) => { if (t.viewState === "full") updateTileVideo(t, true); }));
srcSelect.addEventListener("change", () => tiles.forEach((t) => { if (t.viewState === "full") updateTileVideo(t, true); }));
fpsSelect.addEventListener("change", () => tiles.forEach((t) => { if (t.viewState === "full") updateTileVideo(t, false); }));
aspectSelect.addEventListener("change", () => tiles.forEach((t) => applyAspectAndFilter(t)));
filterSelect.addEventListener("change", () => tiles.forEach((t) => applyAspectAndFilter(t)));
layoutSelect.addEventListener("change", () => {
  grid.classList.toggle("layout-compact", layoutSelect.value === "compact");
  grid.classList.toggle("layout-grid", layoutSelect.value !== "compact");
});
volumeRange.addEventListener("input", () => {
  const pct = Number(volumeRange.value);
  volumeVal.textContent = pct + "%";
  tiles.forEach((t) => t.audio.setVolume(pct / 100));
});
metersAllBtn.addEventListener("click", () => {
  metersAll = !metersAll;
  metersAllBtn.textContent = metersAll ? "Meters All: On" : "Meters All: Off";
  metersAllBtn.classList.toggle("is-on", metersAll);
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
      saveTilePref(t.name, "full");
    }
  });
});
refreshBtn.addEventListener("click", loadTargets);
focusBackdrop.addEventListener("click", () => setFocus(null));
window.addEventListener("keydown", (ev) => {
  if (ev.key === "Escape" && focusedTile) {
    setFocus(null);
  }
});
window.addEventListener("pagehide", cleanupTiles);

telemetryTimer = setInterval(() => {
  tiles.forEach(renderTileTelemetry);
}, 150);

loadTargets();
