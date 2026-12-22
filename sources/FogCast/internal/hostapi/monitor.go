package hostapi

import (
	"net/http"
)

const monitorCSP = "default-src 'self'; img-src 'self' data:; media-src 'self'; style-src 'unsafe-inline'; script-src 'unsafe-inline'"

const monitorHTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>FogCast Multi-Kit Monitor</title>
<style>
  :root { color-scheme: dark; }
  body { margin: 0; font-family: system-ui, sans-serif; background: #101216; color: #e6e9ef; }
  header { display: flex; flex-wrap: wrap; align-items: center; gap: 12px; padding: 12px 16px; background: #181c22; border-bottom: 1px solid #2b313c; }
  header h1 { margin: 0; font-size: 16px; font-weight: 600; margin-right: auto; }
  label { font-size: 13px; color: #aeb6c4; display: inline-flex; align-items: center; gap: 6px; }
  select, button, a.btn { background: #232832; color: #e6e9ef; border: 1px solid #3a4250; border-radius: 4px; padding: 5px 10px; font-size: 13px; text-decoration: none; cursor: pointer; }
  button:hover, a.btn:hover { background: #2d3442; }
  main { display: grid; grid-template-columns: repeat(auto-fit, minmax(420px, 1fr)); gap: 14px; padding: 14px; }
  .tile { background: #181c22; border: 1px solid #2b313c; border-radius: 6px; overflow: hidden; display: flex; flex-direction: column; }
  .tile-head { display: flex; align-items: center; gap: 8px; padding: 8px 12px; border-bottom: 1px solid #2b313c; }
  .tile-name { font-weight: 600; font-size: 14px; margin-right: auto; }
  .badge { font-size: 12px; padding: 2px 7px; border-radius: 10px; background: #2b313c; color: #d0d7e2; }
  .badge.active { background: #1e4d32; color: #a7f3c2; }
  .badge.idle { background: #243b55; color: #b8dcff; }
  .badge.error { background: #5a2222; color: #ffc2c2; }
  .screen { background: #000; aspect-ratio: 4 / 3; display: flex; align-items: center; justify-content: center; overflow: hidden; }
  .screen img { width: 100%; height: 100%; object-fit: contain; image-rendering: pixelated; }
  .screen .paused { color: #8c96a6; font-size: 13px; }
  .tile-foot { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; padding: 8px 12px; border-top: 1px solid #2b313c; }
  .meta { font-size: 12px; color: #9aa4b4; padding: 0 12px 8px; min-height: 16px; }
  audio { height: 28px; width: 220px; }
  .note { padding: 16px; color: #9aa4b4; font-size: 13px; }
</style>
</head>
<body>
<header>
  <h1>FogCast Multi-Kit Monitor</h1>
  <label>Source
    <select id="srcSelect">
      <option value="auto">auto</option>
      <option value="raw">raw</option>
      <option value="display">display</option>
    </select>
  </label>
  <label>FPS
    <select id="fpsSelect">
      <option value="5">5</option>
      <option value="10" selected>10</option>
      <option value="15">15</option>
      <option value="30">30</option>
    </select>
  </label>
  <button id="pauseAllBtn" type="button">Pause All</button>
  <button id="refreshBtn" type="button">Refresh Targets</button>
</header>
<main id="grid"></main>
<script>
(function () {
  const grid = document.getElementById("grid");
  const srcSelect = document.getElementById("srcSelect");
  const fpsSelect = document.getElementById("fpsSelect");
  const pauseAllBtn = document.getElementById("pauseAllBtn");
  const refreshBtn = document.getElementById("refreshBtn");

  let globalPaused = false;
  let tiles = [];
  let pollTimer = null;

  function query(params) {
    const out = [];
    for (const key of Object.keys(params)) {
      if (params[key] !== "") {
        out.push(encodeURIComponent(key) + "=" + encodeURIComponent(params[key]));
      }
    }
    return out.length ? "?" + out.join("&") : "";
  }

  function clearTileRetry(tile) {
    if (tile.retryTimer) {
      clearTimeout(tile.retryTimer);
      tile.retryTimer = null;
    }
  }

  function scheduleStreamRetry(tile) {
    if (tile.disposed || globalPaused || tile.paused || tile.retryTimer) {
      return;
    }
    tile.streamFailed = true;
    const delay = tile.retryDelayMs;
    tile.retryDelayMs = Math.min(delay * 2, 15000);
    tile.retryTimer = setTimeout(function () {
      tile.retryTimer = null;
      if (!tile.disposed && !globalPaused && !tile.paused) {
        updateTileMedia(tile, true);
      }
    }, delay);
  }

  function updateTileMedia(tile, forceRetry) {
    if (tile.disposed) {
      return;
    }
    const src = srcSelect.value;
    const fps = fpsSelect.value;
    const active = !globalPaused && !tile.paused;
    clearTileRetry(tile);
    tile.pauseBtn.textContent = tile.paused ? "Resume" : "Pause";
    tile.snapLink.href = "/api/v1/session/frame" + query({ target: tile.name, source: src, format: "png" });
    tile.mkvLink.href = "/api/v1/session/av/stream" + query({ target: tile.name, source: src, format: "mkv", fps: fps });
    if (active) {
      tile.pausedLabel.style.display = "none";
      tile.img.style.display = "block";
      const params = { target: tile.name, format: "mjpeg", source: src, fps: fps };
      if (forceRetry) {
        tile.streamGen += 1;
        params.r = String(tile.streamGen);
      }
      tile.img.src = "/api/v1/session/stream" + query(params);
    } else {
      tile.streamFailed = false;
      tile.img.removeAttribute("src");
      tile.img.style.display = "none";
      tile.pausedLabel.style.display = "block";
    }
  }

  function buildTile(name) {
    const card = document.createElement("section");
    card.className = "tile";

    const head = document.createElement("div");
    head.className = "tile-head";
    const title = document.createElement("span");
    title.className = "tile-name";
    title.textContent = name || "default";
    const badge = document.createElement("span");
    badge.className = "badge";
    badge.textContent = "checking";
    head.appendChild(title);
    head.appendChild(badge);

    const screen = document.createElement("div");
    screen.className = "screen";
    const img = document.createElement("img");
    img.alt = (name || "default") + " live stream";
    const pausedLabel = document.createElement("span");
    pausedLabel.className = "paused";
    pausedLabel.textContent = "Paused";
    pausedLabel.style.display = "none";
    screen.appendChild(img);
    screen.appendChild(pausedLabel);

    const foot = document.createElement("div");
    foot.className = "tile-foot";

    const pauseBtn = document.createElement("button");
    pauseBtn.type = "button";
    pauseBtn.textContent = "Pause";

    const audioBtn = document.createElement("button");
    audioBtn.type = "button";
    audioBtn.textContent = "Audio On";

    const audioWrap = document.createElement("span");

    const snapLink = document.createElement("a");
    snapLink.className = "btn";
    snapLink.target = "_blank";
    snapLink.rel = "noopener";
    snapLink.textContent = "PNG Snapshot";

    const mkvLink = document.createElement("a");
    mkvLink.className = "btn";
    mkvLink.textContent = "Record MKV";

    foot.appendChild(pauseBtn);
    foot.appendChild(audioBtn);
    foot.appendChild(snapLink);
    foot.appendChild(mkvLink);
    foot.appendChild(audioWrap);

    const meta = document.createElement("div");
    meta.className = "meta";

    card.appendChild(head);
    card.appendChild(screen);
    card.appendChild(foot);
    card.appendChild(meta);

    const tile = { name: name, disposed: false, paused: false, audioEl: null, retryTimer: null, retryDelayMs: 2000, streamFailed: false, wasOffline: false, streamGen: 0, badge: badge, meta: meta, img: img, pausedLabel: pausedLabel, pauseBtn: pauseBtn, audioBtn: audioBtn, audioWrap: audioWrap, snapLink: snapLink, mkvLink: mkvLink };

    img.addEventListener("load", function () {
      if (tile.disposed) {
        return;
      }
      tile.streamFailed = false;
      tile.retryDelayMs = 2000;
      clearTileRetry(tile);
    });
    img.addEventListener("error", function () {
      if (tile.disposed) {
        return;
      }
      scheduleStreamRetry(tile);
    });

    pauseBtn.addEventListener("click", function () {
      tile.paused = !tile.paused;
      updateTileMedia(tile, false);
    });

    audioBtn.addEventListener("click", function () {
      if (tile.audioEl) {
        tile.audioEl.pause();
        tile.audioEl.removeAttribute("src");
        tile.audioEl.load();
        tile.audioWrap.textContent = "";
        tile.audioEl = null;
        tile.audioBtn.textContent = "Audio On";
      } else {
        const audio = document.createElement("audio");
        audio.controls = true;
        audio.autoplay = true;
        audio.src = "/api/v1/session/audio/stream" + query({ target: tile.name, format: "wav" });
        tile.audioWrap.textContent = "";
        tile.audioWrap.appendChild(audio);
        tile.audioEl = audio;
        tile.audioBtn.textContent = "Audio Off";
      }
    });

    updateTileMedia(tile);
    return cardTile(card, tile);
  }

  function cardTile(card, tile) {
    return { card: card, tile: tile };
  }

  function pollStatuses() {
    tiles.forEach(function (tile) {
      fetch("/api/v1/status" + query({ target: tile.name }))
        .then(function (resp) {
          if (!resp.ok) {
            throw new Error("HTTP " + resp.status);
          }
          return resp.json();
        })
        .then(function (data) {
          if (tile.disposed) {
            return;
          }
          const st = data && data.state ? String(data.state) : "unknown";
          tile.badge.textContent = st;
          tile.badge.className = "badge " + (st === "active" ? "active" : (st === "idle" ? "idle" : ""));
          const parts = [];
          if (data && data.core) { parts.push("core: " + data.core); }
          if (data && data.game_id) { parts.push("game: " + data.game_id); }
          tile.meta.textContent = parts.join(" | ");
          if ((tile.wasOffline || tile.streamFailed) && !globalPaused && !tile.paused) {
            tile.wasOffline = false;
            tile.streamFailed = false;
            tile.retryDelayMs = 2000;
            updateTileMedia(tile, true);
          } else {
            tile.wasOffline = false;
          }
        })
        .catch(function (err) {
          if (tile.disposed) {
            return;
          }
          tile.wasOffline = true;
          tile.badge.textContent = "offline";
          tile.badge.className = "badge error";
          tile.meta.textContent = err && err.message ? err.message : "status unavailable";
        });
    });
  }

  function cleanupTiles() {
    tiles.forEach(function (tile) {
      tile.disposed = true;
      clearTileRetry(tile);
      tile.img.removeAttribute("src");
      if (tile.audioEl) {
        tile.audioEl.pause();
        tile.audioEl.removeAttribute("src");
        tile.audioEl.load();
      }
    });
    tiles = [];
    grid.textContent = "";
  }

  function loadTargets() {
    cleanupTiles();
    if (pollTimer) {
      clearInterval(pollTimer);
      pollTimer = null;
    }
    fetch("/api/v1/targets")
      .then(function (resp) {
        if (!resp.ok) {
          throw new Error("HTTP " + resp.status);
        }
        return resp.json();
      })
      .then(function (data) {
        const list = (data && Array.isArray(data.targets)) ? data.targets.filter(function (t) { return t && t.enabled; }) : [];
        const names = list.length ? list.map(function (t) { return String(t.name || ""); }).filter(Boolean) : [""];
        names.forEach(function (name) {
          const built = buildTile(name);
          tiles.push(built.tile);
          grid.appendChild(built.card);
        });
        pollStatuses();
        pollTimer = setInterval(pollStatuses, 3000);
      })
      .catch(function (err) {
        const note = document.createElement("div");
        note.className = "note";
        note.textContent = "Failed to load targets: " + (err && err.message ? err.message : "error");
        grid.appendChild(note);
      });
  }

  srcSelect.addEventListener("change", function () { tiles.forEach(function (t) { updateTileMedia(t, false); }); });
  fpsSelect.addEventListener("change", function () { tiles.forEach(function (t) { updateTileMedia(t, false); }); });
  pauseAllBtn.addEventListener("click", function () {
    globalPaused = !globalPaused;
    pauseAllBtn.textContent = globalPaused ? "Resume All" : "Pause All";
    tiles.forEach(function (t) { updateTileMedia(t, false); });
  });
  refreshBtn.addEventListener("click", loadTargets);

  loadTargets();
})();
</script>
</body>
</html>
`

// MonitorHandler serves the loopback-only multi-kit live monitoring page.
func MonitorHandler() http.Handler {
	return noStore(rejectUnexpectedHost(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", monitorCSP)
		_, _ = w.Write([]byte(monitorHTML))
	})))
}
