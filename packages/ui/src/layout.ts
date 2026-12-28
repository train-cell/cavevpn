/** Sizes of the main window in logical pixels. */
export interface LayoutSpec {
  rail: number;
  list: number;
  /** Below 1000px the list becomes a surface that slides in. */
  listInDrawer: boolean;
}

export const BAR_HEIGHT = 64;
export const DOCK_HEIGHT = 192;

export function computeLayout(width: number): LayoutSpec {
  if (width >= 1200) return { rail: 72, list: 360, listInDrawer: false };
  if (width >= 1000) return { rail: 64, list: 304, listInDrawer: false };
  return { rail: 64, list: 320, listInDrawer: true };
}

/** 90% of the free height or 82% of the free width, whichever is smaller. */
export function globeDiameter(width: number, height: number): number {
  return Math.max(120, Math.round(Math.min(height * 0.9, width * 0.82)));
}
