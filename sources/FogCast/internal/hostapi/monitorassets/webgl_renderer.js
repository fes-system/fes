const VERT_SRC = `#version 300 es
in vec2 aPos;
out vec2 vUV;
void main() {
  vUV = vec2((aPos.x + 1.0) * 0.5, (1.0 - aPos.y) * 0.5);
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
    this.gl = null;
    this.program = null;
    this.texture = null;
    this.buffer = null;
    this.ctx2d = null;
    this.imageData = null;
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

    this.gl = gl;
    this.program = program;
    this.buffer = buffer;
    this.texture = texture;
  }

  get backend() {
    return this.gl ? "webgl2" : (this.ctx2d ? "2d" : "none");
  }

  setFilter(mode) {
    this.filter = mode === "smooth" ? "smooth" : "pixelated";
    if (!this.gl || !this.texture) return;
    const gl = this.gl;
    const f = this.filter === "smooth" ? gl.LINEAR : gl.NEAREST;
    gl.bindTexture(gl.TEXTURE_2D, this.texture);
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MIN_FILTER, f);
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MAG_FILTER, f);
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
      const resized = width !== this.width || height !== this.height;
      if (resized) {
        this.width = width;
        this.height = height;
        this.canvas.width = width;
        this.canvas.height = height;
        gl.viewport(0, 0, width, height);
      }
      gl.bindTexture(gl.TEXTURE_2D, this.texture);
      gl.pixelStorei(gl.UNPACK_ALIGNMENT, 1);
      if (resized) {
        gl.texImage2D(gl.TEXTURE_2D, 0, gl.RGB8, width, height, 0, gl.RGB, gl.UNSIGNED_BYTE, pixels);
      } else {
        gl.texSubImage2D(gl.TEXTURE_2D, 0, 0, 0, width, height, gl.RGB, gl.UNSIGNED_BYTE, pixels);
      }
      gl.useProgram(this.program);
      gl.drawArrays(gl.TRIANGLE_STRIP, 0, 4);
      return;
    }

    if (!this.ctx2d) return;
    if (width !== this.width || height !== this.height || !this.imageData) {
      this.width = width;
      this.height = height;
      this.canvas.width = width;
      this.canvas.height = height;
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
    this.ctx2d.putImageData(this.imageData, 0, 0);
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
      this.gl = null;
    }
    this.ctx2d = null;
    this.imageData = null;
  }
}
