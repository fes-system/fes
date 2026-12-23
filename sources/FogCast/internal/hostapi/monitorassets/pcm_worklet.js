class FesPCMPlayerProcessor extends AudioWorkletProcessor {
  constructor() {
    super();
    this.capFrames = Math.ceil(sampleRate * 0.25);
    this.left = new Float32Array(this.capFrames);
    this.right = new Float32Array(this.capFrames);
    this.readIdx = 0;
    this.writeIdx = 0;
    this.available = 0;
    this.prebufferFrames = Math.ceil(sampleRate * 0.04);
    this.maxFrames = Math.ceil(sampleRate * 0.16);
    this.primed = false;
    this.gain = 0.8;

    this.port.onmessage = (event) => {
      const msg = event.data;
      if (!msg) return;
      if (msg.type === "clear") {
        this.readIdx = 0;
        this.writeIdx = 0;
        this.available = 0;
        this.primed = false;
        return;
      }
      if (msg.type === "gain") {
        this.gain = Math.max(0, Math.min(1, Number(msg.value) || 0));
        return;
      }
      if (msg.type === "pcm" && msg.left && msg.right) {
        const l = msg.left;
        const r = msg.right;
        const frames = Math.min(l.length, r.length);
        for (let i = 0; i < frames; i++) {
          this.left[this.writeIdx] = l[i];
          this.right[this.writeIdx] = r[i];
          this.writeIdx = (this.writeIdx + 1) % this.capFrames;
          if (this.available < this.capFrames) {
            this.available += 1;
          } else {
            this.readIdx = (this.readIdx + 1) % this.capFrames;
          }
        }
        // Trim excess drift if network delivered a burst.
        if (this.available > this.maxFrames) {
          const drop = this.available - this.prebufferFrames;
          this.readIdx = (this.readIdx + drop) % this.capFrames;
          this.available -= drop;
        }
      }
    };
  }

  process(_inputs, outputs) {
    const out = outputs[0];
    if (!out || out.length === 0) return true;
    const outL = out[0];
    const outR = out[1] || out[0];
    const n = outL.length;

    if (!this.primed) {
      if (this.available >= this.prebufferFrames) {
        this.primed = true;
      } else {
        outL.fill(0);
        if (outR !== outL) outR.fill(0);
        return true;
      }
    }

    const g = this.gain;
    for (let i = 0; i < n; i++) {
      if (this.available > 0) {
        outL[i] = this.left[this.readIdx] * g;
        if (outR !== outL) outR[i] = this.right[this.readIdx] * g;
        this.readIdx = (this.readIdx + 1) % this.capFrames;
        this.available -= 1;
      } else {
        outL[i] = 0;
        if (outR !== outL) outR[i] = 0;
        this.primed = false;
      }
    }
    return true;
  }
}

registerProcessor("fes-pcm-player", FesPCMPlayerProcessor);
