const HEADER_BYTES = 32;
const MAX_DISPLAY_FRAME_BYTES = 1280 * 720 * 3;
const SOURCE_NAMES = {
  1: "raw",
  2: "display",
  3: "menu",
};

class ByteAccumulator {
  constructor(initialCap = 256 * 1024) {
    this.buf = new Uint8Array(initialCap);
    this.start = 0;
    this.end = 0;
  }

  get length() {
    return this.end - this.start;
  }

  clear() {
    this.start = 0;
    this.end = 0;
  }

  append(chunk) {
    const needed = this.length + chunk.byteLength;
    if (this.start > 0 && needed <= this.buf.byteLength) {
      this.buf.copyWithin(0, this.start, this.end);
      this.end = this.length;
      this.start = 0;
    } else if (needed > this.buf.byteLength) {
      let cap = this.buf.byteLength;
      while (cap < needed) cap *= 2;
      const next = new Uint8Array(cap);
      next.set(this.buf.subarray(this.start, this.end), 0);
      this.end = this.length;
      this.start = 0;
      this.buf = next;
    }
    this.buf.set(chunk, this.end);
    this.end += chunk.byteLength;
  }

  view() {
    return this.buf.subarray(this.start, this.end);
  }

  consume(n) {
    this.start += n;
    if (this.start >= this.end) {
      this.start = 0;
      this.end = 0;
    }
  }
}

export function parseFESFHeader(view) {
  if (view.byteLength < HEADER_BYTES) return null;
  if (view[0] !== 0x46 || view[1] !== 0x45 || view[2] !== 0x53 || view[3] !== 0x46) {
    throw new Error("invalid FESF magic");
  }
  const dv = new DataView(view.buffer, view.byteOffset, HEADER_BYTES);
  const width = dv.getUint16(4, true);
  const height = dv.getUint16(6, true);
  const pixelFormat = view[8];
  const srcCode = view[9];
  if (width === 0 || height === 0) {
    throw new Error("invalid FESF dimensions");
  }
  if (pixelFormat !== 1) {
    throw new Error("unsupported FESF pixel format");
  }
  const source = SOURCE_NAMES[srcCode];
  if (!source) {
    throw new Error("unsupported FESF source");
  }
  const sequence = dv.getUint32(12, true);
  const monoNS = dv.getBigUint64(16, true);
  const payloadBytes = dv.getUint32(24, true);
  const expected = width * height * 3;
  if (expected > MAX_DISPLAY_FRAME_BYTES || payloadBytes !== expected) {
    throw new Error("FESF payload size mismatch");
  }
  return { width, height, source, sequence, monoNS, payloadBytes };
}

export class FESFStreamClient {
  constructor(url, { headers, onFrame, onStats, onState }) {
    this.url = url;
    this.headers = headers && Object.keys(headers).length ? headers : null;
    this.onFrame = onFrame;
    this.onStats = onStats;
    this.onState = onState;
    this.abort = null;
    this.retryTimer = null;
    this.retryDelayMs = 1500;
    this.running = false;
    this.gen = 0;

    this.resetStats();
  }

  resetStats() {
    this.windowStart = performance.now();
    this.windowFrames = 0;
    this.windowBytes = 0;
    this.fps = 0;
    this.bytesPerSec = 0;
    this.width = 0;
    this.height = 0;
    this.source = "";
    this.lastSeq = 0;
    this.hasSeq = false;
    this.droppedFrames = 0;
    this.lastMonoNS = 0n;
    this.totalFrames = 0;
  }

  start() {
    if (this.running) return;
    this.running = true;
    this.retryDelayMs = 1500;
    this._connect();
  }

  stop() {
    this.running = false;
    this.gen += 1;
    if (this.retryTimer) {
      clearTimeout(this.retryTimer);
      this.retryTimer = null;
    }
    if (this.abort) {
      this.abort.abort();
      this.abort = null;
    }
  }

  restart(url, headers) {
    this.stop();
    if (url !== undefined) this.url = url;
    if (headers !== undefined) {
      this.headers = headers && Object.keys(headers).length ? headers : null;
    }
    this.start();
  }

  _scheduleReconnect(gen, reason) {
    if (!this.running || gen !== this.gen) return;
    if (this.onState) this.onState("reconnecting", reason);
    const delay = this.retryDelayMs;
    this.retryDelayMs = Math.min(delay * 2, 15000);
    this.retryTimer = setTimeout(() => {
      this.retryTimer = null;
      if (this.running && gen === this.gen) {
        this._connect();
      }
    }, delay);
  }

  async _connect() {
    const gen = ++this.gen;
    const abort = new AbortController();
    this.abort = abort;
    const acc = new ByteAccumulator();
    if (this.onState) this.onState("connecting", "");

    try {
      const fetchOpts = {
        cache: "no-store",
        signal: abort.signal,
      };
      if (this.headers) fetchOpts.headers = this.headers;
      const resp = await fetch(this.url, fetchOpts);
      if (!resp.ok || !resp.body) {
        let errCode = "";
        try {
          const payload = await resp.json();
          errCode = payload && payload.error && payload.error.code ? String(payload.error.code) : "";
        } catch (_) {}
        if (errCode === "UNSUPPORTED_OPERATION" || resp.status === 422 || resp.status === 501) {
          this.running = false;
          if (this.retryTimer) {
            clearTimeout(this.retryTimer);
            this.retryTimer = null;
          }
          if (this.onState) this.onState("unsupported", "Capture unsupported on this kit");
          return;
        }
        throw new Error(errCode ? ("HTTP " + resp.status + " " + errCode) : ("HTTP " + resp.status));
      }
      this.retryDelayMs = 1500;
      if (this.onState) this.onState("live", "");
      const reader = resp.body.getReader();

      while (this.running && gen === this.gen) {
        const { done, value } = await reader.read();
        if (done) break;
        if (!value || value.byteLength === 0) continue;
        acc.append(value);

        while (acc.length >= HEADER_BYTES) {
          const cur = acc.view();
          const hdr = parseFESFHeader(cur);
          const totalBytes = HEADER_BYTES + hdr.payloadBytes;
          if (cur.byteLength < totalBytes) break;

          const pixels = cur.subarray(HEADER_BYTES, totalBytes);
          const now = performance.now();
          this.totalFrames += 1;
          this.windowFrames += 1;
          this.windowBytes += totalBytes;
          this.width = hdr.width;
          this.height = hdr.height;
          this.source = hdr.source;
          this.lastMonoNS = hdr.monoNS;

          if (this.hasSeq && hdr.sequence !== this.lastSeq) {
            const delta = (hdr.sequence - this.lastSeq) >>> 0;
            if (delta > 1 && delta < 0x80000000) {
              this.droppedFrames += delta - 1;
            }
          }
          this.lastSeq = hdr.sequence;
          this.hasSeq = true;

          const elapsed = now - this.windowStart;
          if (elapsed >= 1000) {
            this.fps = (this.windowFrames * 1000) / elapsed;
            this.bytesPerSec = (this.windowBytes * 1000) / elapsed;
            this.windowFrames = 0;
            this.windowBytes = 0;
            this.windowStart = now;
          }

          if (this.onFrame) this.onFrame(hdr, pixels);
          if (this.onStats) {
            this.onStats({
              width: this.width,
              height: this.height,
              source: this.source,
              fps: this.fps,
              bytesPerSec: this.bytesPerSec,
              sequence: this.lastSeq,
              droppedFrames: this.droppedFrames,
              monoNS: this.lastMonoNS,
              totalFrames: this.totalFrames,
            });
          }

          acc.consume(totalBytes);
        }
      }
      if (this.running && gen === this.gen) {
        this._scheduleReconnect(gen, "stream ended");
      }
    } catch (err) {
      if (abort.signal.aborted || !this.running || gen !== this.gen) return;
      this._scheduleReconnect(gen, err && err.message ? err.message : "error");
    }
  }
}
