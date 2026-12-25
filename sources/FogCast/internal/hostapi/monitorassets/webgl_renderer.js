const VERT_SRC = `#version 300 es
in vec2 aPos;
uniform int uRot;
out vec2 vUV;
void main() {
  float u = (aPos.x + 1.0) * 0.5;
  float v = (1.0 - aPos.y) * 0.5;
  if (uRot == 1) {
    vUV = vec2(v, 1.0 - u);
  } else if (uRot == 3) {
    vUV = vec2(1.0 - v, u);
  } else {
    vUV = vec2(u, v);
  }
  gl_Position = vec4(aPos, 0.0, 1.0);
}`;

const FRAG_SRC = `#version 300 es
precision mediump float;
in vec2 vUV;
uniform sampler2D uTex;
out vec4 outColor;
void main() {
  outColor = texture(uTex, vUV);
}`;

function compileShader(gl, type, source) {
  const shader = gl.createShader(type);
  if (!shader) return null;
  gl.shaderSource(shader, source);
  gl.compileShader(shader);
  if (!gl.getShaderParameter(shader, gl.COMPILE_STATUS)) {
    gl.deleteShader(shader);
    return null;
  }
  return shader;
}

export class VideoRenderer {
  constructor(canvas) {
    this.canvas = canvas;
    this.width = 0;
    this.height = 0;
    this.filter = "pixelated";
    this.rotation = 0;
    this.gl = null;
    this.program = null;
    this.texture = null;
    this.buffer = null;
    this.rotLoc = null;
    this.ctx2d = null;
    this.imageData = null;
    this.scratchCanvas = null;
    this.scratchCtx = null;
    this.disposed = false;
    this._initGL();
  }

  _initGL() {
    let gl = null;
    try {
      gl = this.canvas.getContext("webgl2", {
        alpha: false,
        antialias: false,
        depth: false,
        stencil: false,
        preserveDrawingBuffer: false,
        powerPreference: "low-power",
      });
    } catch (_) {
      gl = null;
    }
    if (!gl) {
      this.ctx2d = this.canvas.getContext("2d", { alpha: false });
      return;
    }
    const vs = compileShader(gl, gl.VERTEX_SHADER, VERT_SRC);
    const fs = compileShader(gl, gl.FRAGMENT_SHADER, FRAG_SRC);
    if (!vs || !fs) {
      if (vs) gl.deleteShader(vs);
      if (fs) gl.deleteShader(fs);
      this.ctx2d = this.canvas.getContext("2d", { alpha: false });
      return;
    }
    const program = gl.createProgram();
    gl.attachShader(program, vs);
    gl.attachShader(program, fs);
    gl.linkProgram(program);
    gl.deleteShader(vs);
    gl.deleteShader(fs);
    if (!gl.getProgramParameter(program, gl.LINK_STATUS)) {
      gl.deleteProgram(program);
      this.ctx2d = this.canvas.getContext("2d", { alpha: false });
      return;
    }

    const buffer = gl.createBuffer();
    gl.bindBuffer(gl.ARRAY_BUFFER, buffer);
    gl.bufferData(gl.ARRAY_BUFFER, new Float32Array([-1, -1, 1, -1, -1, 1, 1, 1]), gl.STATIC_DRAW);
    const loc = gl.getAttribLocation(program, "aPos");
    gl.enableVertexAttribArray(loc);
    gl.vertexAttribPointer(loc, 2, gl.FLOAT, false, 0, 0);

    const texture = gl.createTexture();
    gl.bindTexture(gl.TEXTURE_2D, texture);
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_S, gl.CLAMP_TO_EDGE);
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_T, gl.CLAMP_TO_EDGE);
    const glFilter = this.filter === "smooth" ? gl.LINEAR : gl.NEAREST;
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MIN_FILTER, glFilter);
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MAG_FILTER, glFilter);
    gl.pixelStorei(gl.UNPACK_ALIGNMENT, 1);

    gl.useProgram(program);
    gl.uniform1i(gl.getUniformLocation(program, "uTex"), 0);
    const rotLoc = gl.getUniformLocation(program, "uRot");
    gl.uniform1i(rotLoc, 0);

    this.gl = gl;
    this.program = program;
    this.buffer = buffer;
    this.texture = texture;
    this.rotLoc = rotLoc;
  }

  get backend() {
    return this.gl ? "webgl2" : (this.ctx2d ? "2d" : "none");
  }

  setFilter(mode) {
    this.filter = mode === "smooth" ? "smooth" : "pixelated";
    if (!this.gl || !this.texture) {
      if (this.ctx2d && this.imageData && this.width > 0 && this.height > 0 && (this.rotation === 90 || this.rotation === 270)) {
        this._draw2D();
      }
      return;
    }
    const gl = this.gl;
    const f = this.filter === "smooth" ? gl.LINEAR : gl.NEAREST;
    gl.bindTexture(gl.TEXTURE_2D, this.texture);
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MIN_FILTER, f);
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MAG_FILTER, f);
  }

  setRotation(deg) {
    const next = deg === 90 ? 90 : (deg === 270 ? 270 : 0);
    if (this.rotation === next) return;
    this.rotation = next;
    if (this.disposed || this.width <= 0 || this.height <= 0) return;
    if (this.gl && !this.gl.isContextLost()) {
      this._drawGL();
    } else if (this.ctx2d && this.imageData) {
      this._draw2D();
    }
  }

  _drawGL() {
    const gl = this.gl;
    const swapped = this.rotation === 90 || this.rotation === 270;
    const outW = swapped ? this.height : this.width;
    const outH = swapped ? this.width : this.height;
    if (this.canvas.width !== outW || this.canvas.height !== outH) {
      this.canvas.width = outW;
      this.canvas.height = outH;
    }
    gl.viewport(0, 0, outW, outH);
    gl.useProgram(this.program);
    const rotCode = this.rotation === 90 ? 1 : (this.rotation === 270 ? 3 : 0);
    gl.uniform1i(this.rotLoc, rotCode);
    gl.bindTexture(gl.TEXTURE_2D, this.texture);
    gl.drawArrays(gl.TRIANGLE_STRIP, 0, 4);
  }

  _draw2D() {
    const w = this.width;
    const h = this.height;
    if (this.rotation === 0) {
      if (this.canvas.width !== w || this.canvas.height !== h) {
        this.canvas.width = w;
        this.canvas.height = h;
      }
      this.ctx2d.putImageData(this.imageData, 0, 0);
      return;
    }
    if (!this.scratchCanvas) {
      this.scratchCanvas = document.createElement("canvas");
      this.scratchCtx = this.scratchCanvas.getContext("2d", { alpha: false });
    }
    if (!this.scratchCtx) return;
    if (this.scratchCanvas.width !== w || this.scratchCanvas.height !== h) {
      this.scratchCanvas.width = w;
      this.scratchCanvas.height = h;
    }
    this.scratchCtx.putImageData(this.imageData, 0, 0);
    if (this.canvas.width !== h || this.canvas.height !== w) {
      this.canvas.width = h;
      this.canvas.height = w;
    }
    const ctx = this.ctx2d;
    ctx.save();
    ctx.imageSmoothingEnabled = this.filter === "smooth";
    if (this.rotation === 90) {
      ctx.translate(h, 0);
      ctx.rotate(Math.PI / 2);
    } else {
      ctx.translate(0, w);
      ctx.rotate(-Math.PI / 2);
    }
    ctx.drawImage(this.scratchCanvas, 0, 0);
    ctx.restore();
  }

  renderRGB24(width, height, pixels) {
    if (this.disposed || width <= 0 || height <= 0) return;
    const expected = width * height * 3;
    if (pixels.byteLength < expected) return;

    if (this.gl) {
      const gl = this.gl;
      if (gl.isContextLost()) {
        return;
      }
      const texResized = width !== this.width || height !== this.height;
      if (texResized) {
        this.width = width;
        this.height = height;
      }
      gl.bindTexture(gl.TEXTURE_2D, this.texture);
      gl.pixelStorei(gl.UNPACK_ALIGNMENT, 1);
      if (texResized) {
        gl.texImage2D(gl.TEXTURE_2D, 0, gl.RGB8, width, height, 0, gl.RGB, gl.UNSIGNED_BYTE, pixels);
      } else {
        gl.texSubImage2D(gl.TEXTURE_2D, 0, 0, 0, width, height, gl.RGB, gl.UNSIGNED_BYTE, pixels);
      }
      this._drawGL();
      return;
    }

    if (!this.ctx2d) return;
    if (width !== this.width || height !== this.height || !this.imageData) {
      this.width = width;
      this.height = height;
      this.imageData = this.ctx2d.createImageData(width, height);
    }
    const dst = this.imageData.data;
    const count = width * height;
    for (let i = 0, s = 0, d = 0; i < count; i++, s += 3, d += 4) {
      dst[d] = pixels[s];
      dst[d + 1] = pixels[s + 1];
      dst[d + 2] = pixels[s + 2];
      dst[d + 3] = 255;
    }
    this._draw2D();
  }

  clear() {
    if (this.disposed) return;
    if (this.gl && !this.gl.isContextLost()) {
      this.gl.clearColor(0, 0, 0, 1);
      this.gl.clear(this.gl.COLOR_BUFFER_BIT);
    } else if (this.ctx2d) {
      this.ctx2d.fillStyle = "#000";
      this.ctx2d.fillRect(0, 0, this.canvas.width, this.canvas.height);
    }
  }

  dispose() {
    if (this.disposed) return;
    this.disposed = true;
    if (this.gl) {
      if (this.texture) this.gl.deleteTexture(this.texture);
      if (this.buffer) this.gl.deleteBuffer(this.buffer);
      if (this.program) this.gl.deleteProgram(this.program);
      this.texture = null;
      this.buffer = null;
      this.program = null;
      this.rotLoc = null;
      this.gl = null;
    }
    this.ctx2d = null;
    this.imageData = null;
    this.scratchCanvas = null;
    this.scratchCtx = null;
  }
}
