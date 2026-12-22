// The editor's live preview: the picture turned, flipped and straightened
// on a 2D canvas, then light and colour in a WebGL2 shader (so a slider
// moves the picture on the same frame), with the sharpening pass after
// it. The shader is imageops/src/adjust.rs line by line: the server's
// full-size render must look like this preview, and a browser test
// compares the two.
import { effectiveAdjust, frameSize, type Adjust, type Edit } from './editState'

const VERT = `#version 300 es
in vec2 pos; out vec2 uv;
void main() { uv = pos * 0.5 + 0.5; gl_Position = vec4(pos, 0.0, 1.0); }`

// Steps 1 to 8 of adjust.rs.
const COLOUR = `#version 300 es
precision highp float;
uniform sampler2D src; uniform float gain, gr, gb, sh, hl, k, sat;
in vec2 uv; out vec4 o;
float lin(float c) { return c <= 0.04045 ? c / 12.92 : pow((c + 0.055) / 1.055, 2.4); }
float srgb(float c) { return c <= 0.0031308 ? c * 12.92 : 1.055 * pow(c, 1.0 / 2.4) - 0.055; }
void main() {
  vec4 p = texture(src, uv);
  vec3 c = clamp(vec3(lin(p.r) * gr, lin(p.g) * gain, lin(p.b) * gb), 0.0, 1.0);
  c = vec3(srgb(c.r), srgb(c.g), srgb(c.b));
  float l = dot(c, vec3(0.2126, 0.7152, 0.0722));
  float d = 0.9 * sh * l * (1.0 - l) * (1.0 - l) + 0.9 * hl * l * l * (1.0 - l);
  c = ((c + d) - 0.5) * k + 0.5;
  float l2 = dot(c, vec3(0.2126, 0.7152, 0.0722));
  o = vec4(clamp(l2 + (c - l2) * sat, 0.0, 1.0), p.a);
}`

// One direction of the Gaussian blur the unsharp mask needs.
const BLUR = `#version 300 es
precision highp float;
uniform sampler2D src; uniform vec2 dir; uniform float sigma;
in vec2 uv; out vec4 o;
void main() {
  int r = int(ceil(sigma * 3.0));
  vec4 acc = vec4(0.0); float sum = 0.0;
  for (int i = -32; i <= 32; i++) {
    if (i < -r || i > r) continue;
    float w = exp(-float(i * i) / (2.0 * sigma * sigma));
    acc += w * texture(src, uv + dir * float(i)); sum += w;
  }
  o = acc / sum;
}`

// The picture plus amount times (picture - blurred).
const SHARPEN = `#version 300 es
precision highp float;
uniform sampler2D src; uniform sampler2D blurred; uniform float amount;
in vec2 uv; out vec4 o;
void main() {
  vec4 p = texture(src, uv); vec4 b = texture(blurred, uv);
  o = vec4(clamp(p.rgb + amount * (p.rgb - b.rgb), 0.0, 1.0), p.a);
}`

// colourUniforms are the shader's numbers for a set of sliders.
export function colourUniforms(a: Adjust) {
  const gain = 2 ** (a.exposure / 50)
  const t = a.warmth / 100
  return { gain, gr: gain * (1 + 0.2 * t), gb: gain * (1 - 0.2 * t), sh: a.shadows / 100, hl: a.highlights / 100, k: 1 + a.contrast / 100, sat: 1 + a.saturation / 100 }
}

// drawGeometry draws the source turned, flipped, straightened or angled at the
// frame's size (frameSize at this source's scale) onto a 2D canvas.
export function drawGeometry(src: CanvasImageSource & { width: number; height: number }, e: Edit, out: HTMLCanvasElement) {
  const [fw, fh] = frameSize(e, src.width, src.height)
  out.width = fw
  out.height = fh
  const g = out.getContext('2d')!
  g.save()
  g.clearRect(0, 0, fw, fh)
  // A turn by any angle keeps the corners in its fill (transparent
  // leaves the canvas clear), as imageops/src/ops.rs angle does.
  if (e.angle && !/^#[0-9a-f]{6}00$/i.test(e.angleFill)) {
    g.fillStyle = e.angleFill
    g.fillRect(0, 0, fw, fh)
  }
  g.imageSmoothingQuality = 'high'
  // Read backwards: the source is turned, then flipped, then straightened
  // or turned by an angle about the centre, as the server's operations
  // run (the editor sets only one of the two).
  g.translate(fw / 2, fh / 2)
  g.rotate((e.straighten + e.angle) * Math.PI / 180)
  g.scale(e.flipH ? -1 : 1, e.flipV ? -1 : 1)
  g.rotate(e.turns * Math.PI / 2)
  g.drawImage(src, -src.width / 2, -src.height / 2)
  g.restore()
}

type Program = { p: WebGLProgram; u: (name: string) => WebGLUniformLocation | null }

// Colourist runs the shaders on a WebGL2 canvas.
export class Colourist {
  private gl: WebGL2RenderingContext
  private colour: Program
  private blur: Program
  private sharp: Program
  private tex: WebGLTexture[] = []
  private fbo: WebGLFramebuffer[] = []
  private size = [0, 0]

  constructor(readonly canvas: HTMLCanvasElement) {
    const gl = canvas.getContext('webgl2', { premultipliedAlpha: false, preserveDrawingBuffer: true, antialias: false })
    if (!gl) throw new Error('webgl2')
    this.gl = gl
    const buf = gl.createBuffer()
    gl.bindBuffer(gl.ARRAY_BUFFER, buf)
    gl.bufferData(gl.ARRAY_BUFFER, new Float32Array([-1, -1, 1, -1, -1, 1, 1, 1]), gl.STATIC_DRAW)
    this.colour = this.program(COLOUR)
    this.blur = this.program(BLUR)
    this.sharp = this.program(SHARPEN)
    gl.pixelStorei(gl.UNPACK_FLIP_Y_WEBGL, true)
    gl.pixelStorei(gl.UNPACK_PREMULTIPLY_ALPHA_WEBGL, false)
    gl.pixelStorei(gl.UNPACK_COLORSPACE_CONVERSION_WEBGL, gl.NONE)
  }

  private program(frag: string): Program {
    const gl = this.gl
    const sh = (type: number, text: string) => {
      const s = gl.createShader(type)!
      gl.shaderSource(s, text)
      gl.compileShader(s)
      if (!gl.getShaderParameter(s, gl.COMPILE_STATUS)) throw new Error(gl.getShaderInfoLog(s) ?? 'shader')
      return s
    }
    const p = gl.createProgram()!
    gl.attachShader(p, sh(gl.VERTEX_SHADER, VERT))
    gl.attachShader(p, sh(gl.FRAGMENT_SHADER, frag))
    gl.linkProgram(p)
    const loc = gl.getAttribLocation(p, 'pos')
    gl.enableVertexAttribArray(loc)
    gl.vertexAttribPointer(loc, 2, gl.FLOAT, false, 0, 0)
    return { p, u: (n) => gl.getUniformLocation(p, n) }
  }

  // targets makes the textures the passes write, at w x h.
  private targets(w: number, h: number) {
    const gl = this.gl
    if (this.size[0] === w && this.size[1] === h) return
    this.tex.forEach((t) => gl.deleteTexture(t))
    this.fbo.forEach((f) => gl.deleteFramebuffer(f))
    this.tex = []
    this.fbo = []
    for (let i = 0; i < 4; i++) {
      const t = gl.createTexture()!
      gl.bindTexture(gl.TEXTURE_2D, t)
      gl.texImage2D(gl.TEXTURE_2D, 0, gl.RGBA8, w, h, 0, gl.RGBA, gl.UNSIGNED_BYTE, null)
      for (const [k, v] of [[gl.TEXTURE_MIN_FILTER, gl.NEAREST], [gl.TEXTURE_MAG_FILTER, gl.NEAREST], [gl.TEXTURE_WRAP_S, gl.CLAMP_TO_EDGE], [gl.TEXTURE_WRAP_T, gl.CLAMP_TO_EDGE]]) gl.texParameteri(gl.TEXTURE_2D, k, v)
      this.tex.push(t)
      if (i > 0) {
        const f = gl.createFramebuffer()!
        gl.bindFramebuffer(gl.FRAMEBUFFER, f)
        gl.framebufferTexture2D(gl.FRAMEBUFFER, gl.COLOR_ATTACHMENT0, gl.TEXTURE_2D, t, 0)
        this.fbo.push(f)
      }
    }
    this.size = [w, h]
  }

  private pass(prog: Program, into: WebGLFramebuffer | null, inputs: WebGLTexture[], set: (p: Program) => void) {
    const gl = this.gl
    gl.useProgram(prog.p)
    gl.bindFramebuffer(gl.FRAMEBUFFER, into)
    inputs.forEach((t, i) => {
      gl.activeTexture(gl.TEXTURE0 + i)
      gl.bindTexture(gl.TEXTURE_2D, t)
    })
    set(prog)
    gl.drawArrays(gl.TRIANGLE_STRIP, 0, 4)
  }

  // draw colours the geometry canvas onto this canvas.
  draw(geo: HTMLCanvasElement, a: Adjust) {
    const gl = this.gl
    const [w, h] = [geo.width, geo.height]
    this.canvas.width = w
    this.canvas.height = h
    gl.viewport(0, 0, w, h)
    this.targets(w, h)
    gl.bindTexture(gl.TEXTURE_2D, this.tex[0])
    gl.texImage2D(gl.TEXTURE_2D, 0, gl.RGBA8, gl.RGBA, gl.UNSIGNED_BYTE, geo)
    const u = colourUniforms(a)
    const sharpen = a.sharpness > 0
    // Uploaded flipped (UNPACK_FLIP_Y), so WebGL's bottom-left origin
    // draws it upright, through every pass.
    this.pass(this.colour, sharpen ? this.fbo[0] : null, [this.tex[0]], (p) => {
      gl.uniform1i(p.u('src'), 0)
      for (const [k, v] of Object.entries(u)) gl.uniform1f(p.u(k), v)
    })
    if (!sharpen) return
    const sigma = Math.max(Math.max(w, h) / 2000, 0.5)
    this.pass(this.blur, this.fbo[1], [this.tex[1]], (p) => {
      gl.uniform1i(p.u('src'), 0)
      gl.uniform2f(p.u('dir'), 1 / w, 0)
      gl.uniform1f(p.u('sigma'), sigma)
    })
    this.pass(this.blur, this.fbo[2], [this.tex[2]], (p) => {
      gl.uniform1i(p.u('src'), 0)
      gl.uniform2f(p.u('dir'), 0, 1 / h)
      gl.uniform1f(p.u('sigma'), sigma)
    })
    this.pass(this.sharp, null, [this.tex[1], this.tex[3]], (p) => {
      gl.uniform1i(p.u('src'), 0)
      gl.uniform1i(p.u('blurred'), 1)
      gl.uniform1f(p.u('amount'), a.sharpness / 100)
    })
  }
}

// cpuColour is the colour steps on the CPU, for a browser without
// WebGL2 (no sharpening there: the server still sharpens on save).
export function cpuColour(geo: HTMLCanvasElement, a: Adjust, out: HTMLCanvasElement) {
  const g = geo.getContext('2d')!
  const img = g.getImageData(0, 0, geo.width, geo.height)
  const u = colourUniforms(a)
  const lin = (c: number) => (c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4)
  const srgb = (c: number) => (c <= 0.0031308 ? c * 12.92 : 1.055 * c ** (1 / 2.4) - 0.055)
  const d = img.data
  for (let i = 0; i < d.length; i += 4) {
    const c = [0, 1, 2].map((j) => srgb(Math.min(1, Math.max(0, lin(d[i + j] / 255) * [u.gr, u.gain, u.gb][j]))))
    const l = 0.2126 * c[0] + 0.7152 * c[1] + 0.0722 * c[2]
    const dd = 0.9 * u.sh * l * (1 - l) * (1 - l) + 0.9 * u.hl * l * l * (1 - l)
    const o = c.map((v) => (v + dd - 0.5) * u.k + 0.5)
    const l2 = 0.2126 * o[0] + 0.7152 * o[1] + 0.0722 * o[2]
    for (let j = 0; j < 3; j++) d[i + j] = Math.round(Math.min(1, Math.max(0, l2 + (o[j] - l2) * u.sat)) * 255)
  }
  out.width = geo.width
  out.height = geo.height
  out.getContext('2d')!.putImageData(img, 0, 0)
}

// render draws an Edit's picture (geometry, then colour) into out, with a
// scratch canvas for the geometry; returns the frame's size.
export function render(src: ImageBitmap, e: Edit, geo: HTMLCanvasElement, colourist: Colourist): [number, number] {
  drawGeometry(src, e, geo)
  colourist.draw(geo, effectiveAdjust(e))
  return [geo.width, geo.height]
}
