import {
  BufferAttribute,
  BufferGeometry,
  Color,
  DataTexture,
  GLSL3,
  InstancedBufferGeometry,
  InstancedInterleavedBuffer,
  InterleavedBufferAttribute,
  LinearFilter,
  LinearMipmapLinearFilter,
  Matrix3,
  Mesh,
  OrthographicCamera,
  RawShaderMaterial,
  RedFormat,
  RepeatWrapping,
  Scene,
  SRGBColorSpace,
  Texture,
  UnsignedByteType,
  Vector2,
  WebGLRenderer,
} from "three";
import { LAKE_SLOT, NEUTRAL_SLOT, type GeoPack } from "@cavevpn/atlas";
import type { MapPalette } from "@cavevpn/ui";
import type { CameraController } from "./CameraController";
import { LAND } from "./land";

const HEAD = /* glsl */ `precision highp float; precision highp int;
uniform mat3 uTurn; uniform vec2 uScale; uniform float uLight;`;

/**
 * Light from the upper left, fixed to the view, with enough ambient on the far
 * side to read every coast. The air scatters some of it back along the rim.
 */
const LIGHT = /* glsl */ `const vec3 SUN = vec3(-0.5012, 0.6215, 0.6014);
float light(vec3 n) { float d = max(dot(n, SUN), 0.0); return mix(1.0, 0.6 + 0.52 * smoothstep(-0.05, 1.0, d), uLight); }
float air(vec3 n) { float rim = 1.0 - n.z; return rim * rim * rim * (0.3 + 0.7 * max(dot(n, SUN), 0.0)) * 0.6 * uLight; }`;

const oceanVertex = /* glsl */ `${HEAD}
in vec3 position; out vec2 vAt;
void main() { vAt = position.xy / uScale; gl_Position = vec4(position.xy, 0.0, 1.0); }`;

const oceanFragment = /* glsl */ `${HEAD}
uniform vec3 uSea, uSeaEdge, uGrid, uHalo; uniform float uPixel;
in vec2 vAt; out vec4 colour;
${LIGHT}
float line(float v, float step) { float d = abs(fract(v / step - 0.5) - 0.5) * step; float w = fwidth(v); return 1.0 - smoothstep(0.35 * w, 1.15 * w, d); }
void main() {
  float r = length(vAt);
  float edge = clamp((1.0 - r) / uPixel + 0.5, 0.0, 1.0);
  float out1 = clamp((r - 1.0) / (uPixel * 11.0), 0.0, 1.0);
  float halo = r > 1.0 ? pow(1.0 - out1, 2.6) * 0.42 : 0.42;
  vec3 n = vec3(vAt, sqrt(max(0.0, 1.0 - r * r)));
  vec3 w = transpose(uTurn) * n;
  float lat = degrees(asin(clamp(w.y, -1.0, 1.0)));
  float lon = degrees(atan(w.x, w.z));
  float grid = line(lat, 15.0);
  if (abs(lat) < 75.5) { float seam = fwidth(lon); if (seam < 20.0) grid = max(grid, line(lon, 15.0)); }
  vec3 sea = mix(uSeaEdge, uSea, smoothstep(0.0, 0.85, n.z)) * light(n);
  // The sun lies on the water as one soft patch.
  sea += uHalo * pow(max(dot(n, normalize(SUN + vec3(0.0, 0.0, 1.0))), 0.0), 36.0) * 0.16 * uLight;
  sea = mix(sea, uGrid, grid * 0.5 * smoothstep(0.05, 0.4, n.z));
  sea = mix(sea, uHalo, air(n));
  float a = max(edge, halo * step(1.0, r));
  colour = vec4(mix(uHalo, sea, edge) * a, a);
}`;

const landVertex = /* glsl */ `${HEAD}
in vec4 place; out vec3 vView; out vec2 vMap; flat out int vSlot;
void main() {
  float lon = place.x * 3.14159265359; float lat = place.y * 1.57079632679;
  vView = uTurn * vec3(cos(lat) * sin(lon), sin(lat), cos(lat) * cos(lon));
  vMap = vec2(place.x * 0.5 + 0.5, 0.5 - place.y * 0.5);
  vSlot = int(place.z * 32767.0 + 0.5);
  gl_Position = vec4(vView.xy * uScale, 0.0, 1.0);
}`;

const landFragment = /* glsl */ `${HEAD}
uniform sampler2D uStates, uRelief; uniform float uReliefOn, uLevel; uniform vec3 uLand[4]; uniform vec3 uSea, uSeaEdge, uHalo;
in vec3 vView; in vec2 vMap; flat in int vSlot; out vec4 colour;
${LIGHT}
void main() {
  if (vView.z < 0.0) discard;
  vec3 n = normalize(vView);
  vec3 base;
  if (vSlot == ${LAKE_SLOT}) base = mix(uSeaEdge, uSea, smoothstep(0.0, 0.85, n.z));
  else {
    int state = int(texelFetch(uStates, ivec2(vSlot, 0), 0).r * 255.0 + 0.5);
    base = uLand[state];
    float shade = texture(uRelief, vMap).r - uLevel;
    base *= 1.0 + shade * 0.85 * uReliefOn;
  }
  colour = vec4(mix(base * light(n), uHalo, air(n)), 1.0);
}`;

const lineVertex = /* glsl */ `${HEAD}
uniform vec2 uView; uniform vec4 uWidths;
in vec3 position; in vec4 start; in vec4 finish;
out float vSide; out float vFace; out float vAlong; flat out int vClass;
vec3 onSphere(vec2 p) { float lon = p.x * 3.14159265359; float lat = p.y * 1.57079632679; return uTurn * vec3(cos(lat) * sin(lon), sin(lat), cos(lat) * cos(lon)); }
void main() {
  int kind = int(floor(start.z * 32767.0 + 0.5));
  vClass = kind;
  if (kind < 0) { gl_Position = vec4(2.0, 2.0, 2.0, 1.0); return; }
  vec3 a = onSphere(start.xy); vec3 b = onSphere(finish.xy);
  vec2 pa = a.xy * uScale * uView * 0.5; vec2 pb = b.xy * uScale * uView * 0.5;
  vec2 dir = pb - pa; float len = length(dir); dir = len > 0.0001 ? dir / len : vec2(1.0, 0.0);
  float width = uWidths[kind] * 0.5 + 0.7;
  vec2 at = mix(pa, pb, position.x) + vec2(-dir.y, dir.x) * position.y * width;
  vSide = position.y * width; vFace = mix(a.z, b.z, position.x); vAlong = position.x * len;
  gl_Position = vec4(at / (uView * 0.5), 0.0, 1.0);
}`;

const lineFragment = /* glsl */ `${HEAD}
uniform vec3 uCoast, uBorder; uniform vec4 uWidths; uniform float uDensity;
in float vSide; in float vFace; in float vAlong; flat in int vClass; out vec4 colour;
void main() {
  if (vFace < 0.0) discard;
  float half_ = uWidths[vClass] * 0.5;
  float a = clamp(half_ + 0.5 - abs(vSide), 0.0, 1.0) * smoothstep(0.0, 0.18, vFace);
  if (vClass == 2 && mod(vAlong, 7.0 * uDensity) > 4.0 * uDensity) discard;
  a *= vClass == 0 ? 0.72 : 0.8;
  colour = vec4((vClass == 0 ? uCoast : uBorder) * a, a);
}`;

/** The grey of level ground in the relief. Counted from here, the plains have just the colour of the palette. */
const LEVEL = 200 / 255;

const paint = (hex: string): Color => new Color().setStyle(hex, SRGBColorSpace).convertLinearToSRGB();

/**
 * Draws the globe. The positions go to the graphics card as the file has them,
 * and turning the Earth changes one matrix. One draw for the sea, one for all
 * land and one for all lines, only when something asks for a frame.
 */
export class GlobeRenderer {
  private readonly renderer: WebGLRenderer;
  private readonly scene = new Scene();
  private readonly camera = new OrthographicCamera();
  private readonly states = new DataTexture(new Uint8Array(256), 256, 1, RedFormat, UnsignedByteType);
  private relief: Texture = new DataTexture(new Uint8Array([128]), 1, 1, RedFormat, UnsignedByteType);
  private readonly turn = new Matrix3();
  private readonly shared;
  private readonly materials: RawShaderMaterial[] = [];
  private readonly geometries: BufferGeometry[] = [];
  private land: Mesh | null = null;
  private lines: Mesh | null = null;
  private pack: GeoPack | null = null;
  private slots = new Map<string, number>();
  private reliefFrom = 0;
  private disposed = false;

  constructor(canvas: HTMLCanvasElement, palette: MapPalette) {
    this.renderer = new WebGLRenderer({ canvas, antialias: true, alpha: true, depth: false, stencil: false, powerPreference: "low-power" });
    this.renderer.setClearColor(0, 0);
    this.renderer.sortObjects = false;
    this.states.needsUpdate = true;
    this.relief.needsUpdate = true;
    this.shared = {
      uTurn: { value: this.turn },
      uScale: { value: new Vector2(1, 1) },
      uView: { value: new Vector2(1, 1) },
      uPixel: { value: 0.01 },
      uDensity: { value: 1 },
      uLight: { value: 1 },
      uSea: { value: new Color() },
      uSeaEdge: { value: new Color() },
      uGrid: { value: new Color() },
      uHalo: { value: new Color() },
      uCoast: { value: new Color() },
      uBorder: { value: new Color() },
      uLand: { value: [new Color(), new Color(), new Color(), new Color()] },
      uStates: { value: this.states },
      uRelief: { value: this.relief },
      uReliefOn: { value: 0 },
      uLevel: { value: LEVEL },
      uWidths: { value: [1, 0.8, 0.8, 0] },
    };
    this.setPalette(palette);
    const quad = new BufferGeometry();
    quad.setAttribute("position", new BufferAttribute(new Float32Array([-1, -1, 0, 3, -1, 0, -1, 3, 0]), 3));
    this.geometries.push(quad);
    this.add(quad, oceanVertex, oceanFragment);
  }

  private add(geometry: BufferGeometry, vertexShader: string, fragmentShader: string): Mesh {
    const material = new RawShaderMaterial({ glslVersion: GLSL3, vertexShader, fragmentShader, uniforms: this.shared, transparent: true, premultipliedAlpha: true, depthTest: false, depthWrite: false });
    // The projection happens in the shader, so nothing here can be culled by position.
    material.side = 2;
    const mesh = new Mesh(geometry, material);
    mesh.frustumCulled = false;
    mesh.matrixAutoUpdate = false;
    this.materials.push(material);
    this.scene.add(mesh);
    return mesh;
  }

  setPalette(palette: MapPalette): void {
    const u = this.shared;
    u.uSea.value.copy(paint(palette.sea));
    u.uSeaEdge.value.copy(paint(palette.seaEdge));
    u.uGrid.value.copy(paint(palette.graticule));
    u.uHalo.value.copy(paint(palette.halo));
    u.uCoast.value.copy(paint(palette.coast));
    u.uBorder.value.copy(paint(palette.border));
    [palette.land, palette.landWithExit, palette.landHover, palette.landSelected].forEach((hex, i) => u.uLand.value[i]!.copy(paint(hex)));
    // Flat areas for people who asked for more contrast. Pale colours turn grey in a deep shade.
    u.uLight.value = palette.sea === "#000000" ? 0 : u.uSea.value.g > 0.5 ? 0.6 : 1;
    // In the dark the land may shine a little. Pale land has no room for that: every country would turn white.
    u.uLevel.value = u.uLight.value === 1 ? LEVEL - 0.13 : LEVEL;
  }

  /** Shows new geometry and frees the one before it. */
  setGeometry(pack: GeoPack): void {
    if (this.disposed) return;
    this.pack = pack;
    this.slots = new Map(pack.codes.map((code, slot) => [code, slot]));
    const land = new BufferGeometry();
    land.setAttribute("place", new BufferAttribute(pack.meshPoints, 4, true));
    land.setIndex(new BufferAttribute(pack.meshIndex, 1));
    const lines = new InstancedBufferGeometry();
    lines.setAttribute("position", new BufferAttribute(new Float32Array([0, -1, 0, 1, -1, 0, 0, 1, 0, 1, 1, 0]), 3));
    lines.setIndex([0, 1, 2, 2, 1, 3]);
    const points = new InstancedInterleavedBuffer(pack.linePoints, 4, 1);
    lines.setAttribute("start", new InterleavedBufferAttribute(points, 4, 0, true));
    lines.setAttribute("finish", new InterleavedBufferAttribute(points, 4, 4, true));
    lines.instanceCount = pack.linePoints.length / 4 - 1;
    if (this.land && this.lines) {
      for (const old of [this.land.geometry, this.lines.geometry]) {
        old.dispose();
        this.geometries.splice(this.geometries.indexOf(old), 1);
      }
      this.land.geometry = land;
      this.lines.geometry = lines;
    } else {
      this.land = this.add(land, landVertex, landFragment);
      this.lines = this.add(lines, lineVertex, lineFragment);
    }
    this.geometries.push(land, lines);
  }

  /** The hills appear softly, because they arrive after the outline. */
  setRelief(image: ImageBitmap, now: number): void {
    if (this.disposed) {
      image.close();
      return;
    }
    this.relief.dispose();
    const texture = new Texture(image);
    texture.format = RedFormat;
    texture.flipY = false;
    texture.unpackAlignment = 1;
    texture.wrapS = RepeatWrapping;
    texture.minFilter = LinearMipmapLinearFilter;
    texture.magFilter = LinearFilter;
    texture.needsUpdate = true;
    texture.onUpdate = () => image.close();
    this.relief = texture;
    this.shared.uRelief.value = texture;
    this.reliefFrom = now;
  }

  /** Paints countries by code. Everything else goes back to plain land. */
  setLand(paintings: ReadonlyMap<string, number>): void {
    const data = this.states.image.data as Uint8Array;
    data.fill(LAND.plain);
    for (const [code, state] of paintings) {
      const slot = this.slots.get(code);
      if (slot !== undefined && slot < NEUTRAL_SLOT) data[slot] = state;
    }
    this.states.needsUpdate = true;
  }

  get hasGeometry(): boolean {
    return this.pack !== null;
  }

  /** True while the picture still changes by itself. */
  render(camera: CameraController, ratio: number, now: number, still: boolean): boolean {
    const { width, height } = camera.frame;
    const size = this.renderer.getSize(new Vector2());
    if (size.x !== width || size.y !== height || this.renderer.getPixelRatio() !== ratio) {
      this.renderer.setPixelRatio(ratio);
      this.renderer.setSize(width, height, false);
    }
    const m = camera.matrix();
    this.turn.set(m[0]!, m[1]!, m[2]!, m[3]!, m[4]!, m[5]!, m[6]!, m[7]!, m[8]!);
    const r = camera.radius;
    const u = this.shared;
    u.uScale.value.set((2 * r) / width, (2 * r) / height);
    u.uView.value.set(width * ratio, height * ratio);
    u.uPixel.value = 1 / r;
    u.uDensity.value = ratio;
    const detail = Math.min(1.5, 0.85 + camera.zoom * 0.08) * ratio;
    u.uWidths.value = [detail, detail * 0.8, detail * 0.8, 0];
    const fade = this.reliefFrom ? (still ? 1 : Math.min(1, (now - this.reliefFrom) / 260)) : 0;
    u.uReliefOn.value = fade;
    this.renderer.render(this.scene, this.camera);
    return this.reliefFrom > 0 && fade < 1;
  }

  /** Frees everything on the graphics card, including the context itself. */
  dispose(): void {
    if (this.disposed) return;
    this.disposed = true;
    for (const geometry of this.geometries) geometry.dispose();
    for (const material of this.materials) material.dispose();
    this.states.dispose();
    this.relief.dispose();
    this.scene.clear();
    this.renderer.dispose();
    // A context that is already gone cannot be given back.
    if (!this.renderer.getContext().isContextLost()) this.renderer.forceContextLoss();
  }
}
