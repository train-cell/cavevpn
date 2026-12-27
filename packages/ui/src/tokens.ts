/**
 * The single source of colours, sizes and times. `scripts/write-tokens.mjs`
 * turns this file into `styles/tokens.css`, and the tests check the contrast of
 * every pair that appears on the screen.
 */
export type ThemeName = "dark" | "light" | "high-contrast";

export interface Palette {
  /** Behind the globe. */
  canvas: string;
  rail: string;
  list: string;
  /** Pages with cards and tables. */
  surface: string;
  /** Panels, dialogs and the drawer. */
  raised: string;
  hover: string;
  selected: string;
  /** Divider between areas. Decorative, no contrast requirement. */
  line: string;
  /** Edge of fields and switches. At least 3:1. */
  control: string;
  text: string;
  text2: string;
  accent: string;
  accentHover: string;
  accentPressed: string;
  onAccent: string;
  ok: string;
  wait: string;
  bad: string;
  /** Quiet backgrounds of messages. */
  okSoft: string;
  waitSoft: string;
  badSoft: string;
  focus: string;
  rx: string;
  tx: string;
}

export const PALETTE: Record<ThemeName, Palette> = {
  dark: {
    canvas: "#071424",
    rail: "#091A2D",
    list: "#0D2136",
    surface: "#0B1C2F",
    raised: "#132D44",
    hover: "#17334D",
    selected: "#1B3D5E",
    line: "#21405C",
    control: "#7893AD",
    text: "#F1F7FD",
    text2: "#B4C7DC",
    accent: "#87B9FF",
    accentHover: "#A6CBFF",
    accentPressed: "#6FA8F7",
    onAccent: "#071424",
    ok: "#62E4C0",
    wait: "#FFD18A",
    bad: "#FF9B99",
    okSoft: "#0F3A3D",
    waitSoft: "#3A3322",
    badSoft: "#40272F",
    focus: "#D6E7FF",
    rx: "#4F9BF0",
    tx: "#C98A2B",
  },
  light: {
    canvas: "#F3F7FA",
    rail: "#E7EEF4",
    list: "#FFFFFF",
    surface: "#F3F7FA",
    raised: "#FFFFFF",
    hover: "#EDF3F8",
    selected: "#DEEAF8",
    line: "#D3DFE9",
    control: "#6D8599",
    text: "#10263A",
    text2: "#455F74",
    accent: "#1453AD",
    accentHover: "#0F448F",
    accentPressed: "#0B3672",
    onAccent: "#FFFFFF",
    ok: "#006B58",
    wait: "#835000",
    bad: "#AE282A",
    okSoft: "#DDF1EC",
    waitSoft: "#FBEFD9",
    badSoft: "#FBE6E5",
    focus: "#0A3A80",
    rx: "#1F6FD0",
    tx: "#B4690E",
  },
  "high-contrast": {
    canvas: "#000000",
    rail: "#000000",
    list: "#000000",
    surface: "#000000",
    raised: "#0A0A0A",
    hover: "#1F1F1F",
    selected: "#002B57",
    line: "#FFFFFF",
    control: "#FFFFFF",
    text: "#FFFFFF",
    text2: "#E8EEF5",
    accent: "#8CC8FF",
    accentHover: "#B7DCFF",
    accentPressed: "#6DB6FA",
    onAccent: "#000000",
    ok: "#6BFFCE",
    wait: "#FFE066",
    bad: "#FFA3A3",
    okSoft: "#00251B",
    waitSoft: "#2A2400",
    badSoft: "#330A0A",
    focus: "#FFFF00",
    rx: "#7CC0FF",
    tx: "#FFC14D",
  },
};

/** Colours of the map. They never carry the state of the connection. */
export interface MapPalette {
  sea: string;
  seaEdge: string;
  land: string;
  landWithExit: string;
  landSelected: string;
  landHover: string;
  coast: string;
  border: string;
  graticule: string;
  halo: string;
  label: string;
  labelHalo: string;
}

export const MAP_PALETTE: Record<ThemeName, MapPalette> = {
  dark: {
    sea: "#0E2B49",
    seaEdge: "#081B31",
    land: "#3A6272",
    landWithExit: "#4F8490",
    landSelected: "#7FB4C9",
    landHover: "#5C8F9E",
    coast: "#A9CBD6",
    border: "#1C3E50",
    graticule: "#2C557C",
    halo: "#4D86B8",
    label: "#F1F7FD",
    labelHalo: "#0B2238",
  },
  light: {
    sea: "#C8DCEC",
    seaEdge: "#AFC9DE",
    land: "#F4F3EA",
    landWithExit: "#CFE3DC",
    landSelected: "#9CC4DE",
    landHover: "#DDE7E4",
    coast: "#4E7488",
    border: "#9DB0B4",
    graticule: "#A6C3D9",
    halo: "#8FB4D1",
    label: "#10263A",
    labelHalo: "#FFFFFF",
  },
  "high-contrast": {
    sea: "#000000",
    seaEdge: "#000000",
    land: "#2B2B2B",
    landWithExit: "#4A4A4A",
    landSelected: "#005A9E",
    landHover: "#5C5C5C",
    coast: "#FFFFFF",
    border: "#BDBDBD",
    graticule: "#3D3D3D",
    halo: "#FFFFFF",
    label: "#FFFFFF",
    labelHalo: "#000000",
  },
};

export const SPACE = [4, 8, 12, 16, 20, 24, 32, 48] as const;

export const RADIUS = { field: 8, row: 12, dialog: 16, panel: 20 } as const;

/** size / line height / weight */
export const TYPE = {
  title: [24, 32, 600],
  screen: [20, 28, 600],
  exit: [18, 26, 600],
  body: [14, 21, 400],
  label: [13, 18, 500],
  small: [12, 18, 400],
} as const;

/** Milliseconds. */
export const MOTION = { hover: 100, select: 140, drawer: 220, cameraMin: 300, cameraMax: 700 } as const;

const kebab = (name: string): string => name.replace(/[A-Z0-9]/g, (c) => `-${c.toLowerCase()}`);

export function tokensCss(): string {
  const block = (palette: Palette): string =>
    Object.entries(palette)
      .map(([name, value]) => `  --cv-${kebab(name)}: ${value};`)
      .join("\n");
  const scheme = { dark: "dark", light: "light", "high-contrast": "dark" } as const;
  const themes = (Object.keys(PALETTE) as ThemeName[]).map(
    (name) => `:root[data-theme="${name}"] {\n  color-scheme: ${scheme[name]};\n${block(PALETTE[name])}\n}`,
  );
  const shared = [
    ...SPACE.map((px, i) => `  --cv-space-${i + 1}: ${px}px;`),
    ...Object.entries(RADIUS).map(([name, px]) => `  --cv-radius-${name}: ${px}px;`),
    ...Object.entries(TYPE).map(([name, [size, line, weight]]) => `  --cv-type-${name}: ${weight} ${size / 16}rem/${line / 16}rem var(--cv-font);`),
    ...Object.entries(MOTION).map(([name, ms]) => `  --cv-time-${kebab(name)}: ${ms}ms;`),
  ];
  return [
    "/* Written by packages/ui/scripts/write-tokens.mjs from src/tokens.ts. */",
    `:root {\n  --cv-font: "Inter", system-ui, "Segoe UI", "Noto Sans", sans-serif;\n  --cv-mono: ui-monospace, "SF Mono", "Cascadia Mono", Consolas, "DejaVu Sans Mono", monospace;\n  --cv-ease: cubic-bezier(0.22, 0.8, 0.3, 1);\n${shared.join("\n")}\n}`,
    ...themes,
    "",
  ].join("\n\n");
}
