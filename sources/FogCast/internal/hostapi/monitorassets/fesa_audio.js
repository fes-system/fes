const HEADER_BYTES = 32;
const MAX_AUDIO_CHUNK_BYTES = 48000 * 4;
const WORKLET_URL = "/monitor/assets/pcm_worklet.js";

let sharedAudioCtx = null;
let workletLoadPromise = null;
let workletReady = false;

function ensureAudioContext() {
  if (!sharedAudioCtx) {
    const Ctor = window.AudioContext || window.webkitAudioContext;
    if (!Ctor) return null;
    sharedAudioCtx = new Ctor({ sampleRate: 48000, latencyHint: "interactive" });
  }
  if (sharedAudioCtx.state === "suspended") {
    sharedAudioCtx.resume().catch(() => {});
  }
  return sharedAudioCtx;
}

async function ensureWorklet(ctx) {
  if (!ctx || !ctx.audioWorklet) return false;
  if (workletReady) return true;
  if (!workletLoadPromise) {
    workletLoadPromise = ctx.audioWorklet.addModule(WORKLET_URL)
      .then(() => {
        workletReady = true;
        return true;
      })
      .catch(() => false);
  }
  return workletLoadPromise;
}

class AudioByteBuffer {
  constructor(initialCap = 128 * 1024) {
    this.buf = new Uint8Array(initialCap);
    this.start = 0;
    this.end = 0;
  }

  get length() {
    return this.end - this.start;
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

export function parseFESAHeader(view) {
  if (view.byteLength < HEADER_BYTES) return null;
  if (view[0] !== 0x46 || view[1] !== 0x45 || view[2] !== 0x53 || view[3] !== 0x41) {
    throw new Error("invalid FESA magic");
  }
  const dv = new DataView(view.buffer, view.byteOffset, HEADER_BYTES);
  const version = view[4];
  const format = view[5];
  const channels = view[6];
  if (version !== 1) throw new Error("unsupported FESA version");
  if (format !== 1) throw new Error("unsupported FESA sample format");
  const sampleRate = dv.getUint32(8, true);
  const sequence = dv.getUint32(12, true);
  const monoNS = dv.getBigUint64(16, true);
  const payloadBytes = dv.getUint32(24, true);
  const firstSequence = dv.getUint32(28, true);
  if (sampleRate === 0 || channels === 0 || payloadBytes === 0 || payloadBytes > MAX_AUDIO_CHUNK_BYTES) {
    throw new Error("invalid FESA geometry");
  }
  if (payloadBytes % (channels * 2) !== 0) {
    throw new Error("FESA payload size mismatch");
  }
  return { sampleRate, channels, sequence, firstSequence, monoNS, payloadBytes };
}

function levelToNorm(amp) {
  if (amp <= 0.0001) return 0;
  const db = 20 * Math.log10(amp);
  return Math.max(0, Math.min(1, (db + 60) / 60));
}

export class FESAAudioClient {
  constructor(url, { headers, onTelemetry, onState }) {
    this.url = url;
    this.headers = headers && Object.keys(headers).length ? headers : null;
    this.onTelemetry = onTelemetry;
    this.onState = onState;
    this.mode = "off"; // "off" | "meters" | "listen"
    this.volume = 0.8;
    this.abort = null;
    this.retryTimer = null;
    this.retryDelayMs = 1500;
    this.gen = 0;

    this.workletNode = null;
    this.fallbackGain = null;
    this.fallbackNextTime = 0;
    this.useWorklet = false;

    this.resetStats();
  }

  resetStats() {
    this.audioSource = "";
    this.lastSeq = 0;
    this.hasSeq = false;
    this.lostBlocks = 0;
    this.lastMonoNS = 0n;
    this.peakHoldL = 0;
    this.peakHoldR = 0;
    this.lastStereoAt = 0;
    this.lastSignalAt = 0;
    this.channelMode = "silent";
    this.sampleRate = 48000;
    this.channels = 2;
  }

  setVolume(val) {
    this.volume = Math.max(0, Math.min(1, Number(val) || 0));
    if (this.workletNode) {
      this.workletNode.port.postMessage({ type: "gain", value: this.volume });
    }
    if (this.fallbackGain) {
      this.fallbackGain.gain.value = this.volume;
    }
  }

  async setMode(nextMode) {
    if (nextMode === this.mode) return;
    const prev = this.mode;
    this.mode = nextMode;

    if (nextMode === "off") {
      this.stop();
      return;
    }
    if (nextMode === "listen") {
      await this._enablePlayback();
    } else {
      this._disablePlayback();
    }
    if (prev === "off") {
      this.retryDelayMs = 1500;
      this._connect();
    }
  }

  async _enablePlayback() {
    const ctx = ensureAudioContext();
    if (!ctx) return;
    const ok = await ensureWorklet(ctx);
    if (this.mode !== "listen") return;
    this._disablePlayback();
    if (ok) {
      try {
        const node = new AudioWorkletNode(ctx, "fes-pcm-player", {
          numberOfInputs: 0,
          numberOfOutputs: 1,
          outputChannelCount: [2],
        });
        node.port.postMessage({ type: "gain", value: this.volume });
        node.connect(ctx.destination);
        this.workletNode = node;
        this.useWorklet = true;
        return;
      } catch (_) {
        // Fall through to scheduled AudioBufferSourceNode fallback.
      }
    }
    this.useWorklet = false;
    const gain = ctx.createGain();
    gain.gain.value = this.volume;
    gain.connect(ctx.destination);
    this.fallbackGain = gain;
    this.fallbackNextTime = ctx.currentTime + 0.05;
  }

  _disablePlayback() {
    if (this.workletNode) {
      try {
        this.workletNode.port.postMessage({ type: "clear" });
        this.workletNode.disconnect();
      } catch (_) {}
      this.workletNode = null;
    }
    if (this.fallbackGain) {
      try {
        this.fallbackGain.disconnect();
      } catch (_) {}
      this.fallbackGain = null;
    }
    this.fallbackNextTime = 0;
    this.useWorklet = false;
  }

  stop() {
    this.gen += 1;
    if (this.retryTimer) {
      clearTimeout(this.retryTimer);
      this.retryTimer = null;
    }
    if (this.abort) {
      this.abort.abort();
      this.abort = null;
    }
    this._disablePlayback();
    this.mode = "off";
    if (this.onState) this.onState("off", "");
  }

  _pushPlayback(left, right, sampleRate) {
    if (this.mode !== "listen") return;
    if (this.useWorklet && this.workletNode) {
      this.workletNode.port.postMessage(
        { type: "pcm", left, right },
        [left.buffer, right.buffer]
      );
      return;
    }
    if (!this.fallbackGain || !sharedAudioCtx) return;
    const ctx = sharedAudioCtx;
    const buf = ctx.createBuffer(2, left.length, sampleRate);
    buf.copyToChannel(left, 0);
    buf.copyToChannel(right, 1);
    const src = ctx.createBufferSource();
    src.buffer = buf;
    src.connect(this.fallbackGain);

    const now = ctx.currentTime;
    if (this.fallbackNextTime < now + 0.01 || this.fallbackNextTime > now + 0.25) {
      this.fallbackNextTime = now + 0.05;
    }
    src.start(this.fallbackNextTime);
    this.fallbackNextTime += buf.duration;
  }

  _scheduleReconnect(gen, reason) {
    if (this.mode === "off" || gen !== this.gen) return;
    if (this.onState) this.onState("reconnecting", reason);
    const delay = this.retryDelayMs;
    this.retryDelayMs = Math.min(delay * 2, 15000);
    this.retryTimer = setTimeout(() => {
      this.retryTimer = null;
      if (this.mode !== "off" && gen === this.gen) {
        this._connect();
      }
    }, delay);
  }

  async _connect() {
    const gen = ++this.gen;
    const abort = new AbortController();
    this.abort = abort;
    const acc = new AudioByteBuffer();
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
          this._disablePlayback();
          this.mode = "off";
          if (this.retryTimer) {
            clearTimeout(this.retryTimer);
            this.retryTimer = null;
          }
          if (this.onState) this.onState("unsupported", "Audio capture unsupported");
          return;
        }
        throw new Error(errCode ? ("HTTP " + resp.status + " " + errCode) : ("HTTP " + resp.status));
      }
      this.audioSource = resp.headers.get("X-FES-Audio-Source") || "";
      this.retryDelayMs = 1500;
      if (this.onState) this.onState("live", "");
      const reader = resp.body.getReader();

      while (this.mode !== "off" && gen === this.gen) {
        const { done, value } = await reader.read();
        if (done) break;
        if (!value || value.byteLength === 0) continue;
        acc.append(value);

        while (acc.length >= HEADER_BYTES) {
          const cur = acc.view();
          const hdr = parseFESAHeader(cur);
          const totalBytes = HEADER_BYTES + hdr.payloadBytes;
          if (cur.byteLength < totalBytes) break;

          // Match RawAudioStreamHeader.Follows (sequence numbers skip 0).
          const first = hdr.firstSequence === 0 ? hdr.sequence : hdr.firstSequence;
          if (this.hasSeq) {
            let want = (this.lastSeq + 1) >>> 0;
            if (want === 0) want = 1;
            if (first !== want) {
              const delta = (first - want) >>> 0;
              this.lostBlocks += delta < 100000 ? delta : 1;
            }
          }
          this.lastSeq = hdr.sequence;
          this.hasSeq = true;
          this.lastMonoNS = hdr.monoNS;
          this.sampleRate = hdr.sampleRate;
          this.channels = hdr.channels;

          const frames = hdr.payloadBytes / (hdr.channels * 2);
          const dv = new DataView(cur.buffer, cur.byteOffset + HEADER_BYTES, hdr.payloadBytes);
          const needPlayback = this.mode === "listen";
          const left = needPlayback ? new Float32Array(frames) : null;
          const right = needPlayback ? new Float32Array(frames) : null;

          let peakL = 0;
          let peakR = 0;
          let sumSqL = 0;
          let sumSqR = 0;
          let maxDiff = 0;
          const stride = hdr.channels * 2;
          for (let i = 0; i < frames; i++) {
            const off = i * stride;
            const sL = dv.getInt16(off, true) / 32768;
            const sR = hdr.channels >= 2 ? dv.getInt16(off + 2, true) / 32768 : sL;
            const aL = Math.abs(sL);
            const aR = Math.abs(sR);
            if (aL > peakL) peakL = aL;
            if (aR > peakR) peakR = aR;
            sumSqL += sL * sL;
            sumSqR += sR * sR;
            const diff = Math.abs(sL - sR);
            if (diff > maxDiff) maxDiff = diff;
            if (needPlayback) {
              left[i] = sL;
              right[i] = sR;
            }
          }

          if (needPlayback) {
            this._pushPlayback(left, right, hdr.sampleRate);
          }

          const now = performance.now();
          if (peakL >= 0.0005 || peakR >= 0.0005) {
            this.lastSignalAt = now;
          }
          if (hdr.channels >= 2 && maxDiff > 0.001) {
            this.lastStereoAt = now;
          }

          if (now - this.lastSignalAt > 500) {
            this.channelMode = "silent";
          } else if (now - this.lastStereoAt < 1500) {
            this.channelMode = "stereo";
          } else {
            this.channelMode = "mono";
          }

          const normL = levelToNorm(peakL);
          const normR = levelToNorm(peakR);
          this.peakHoldL = Math.max(normL, this.peakHoldL * 0.94);
          this.peakHoldR = Math.max(normR, this.peakHoldR * 0.94);

          if (this.onTelemetry) {
            this.onTelemetry({
              source: this.audioSource,
              sampleRate: hdr.sampleRate,
              channels: hdr.channels,
              lostBlocks: this.lostBlocks,
              monoNS: this.lastMonoNS,
              levelL: normL,
              levelR: normR,
              rmsL: levelToNorm(Math.sqrt(sumSqL / frames)),
              rmsR: levelToNorm(Math.sqrt(sumSqR / frames)),
              peakHoldL: this.peakHoldL,
              peakHoldR: this.peakHoldR,
              channelMode: this.channelMode,
              playbackBackend: this.mode === "listen" ? (this.useWorklet ? "worklet" : "buffer") : "none",
            });
          }

          acc.consume(totalBytes);
        }
      }
      if (this.mode !== "off" && gen === this.gen) {
        this._scheduleReconnect(gen, "stream ended");
      }
    } catch (err) {
      if (abort.signal.aborted || this.mode === "off" || gen !== this.gen) return;
      this._scheduleReconnect(gen, err && err.message ? err.message : "error");
    }
  }
}
