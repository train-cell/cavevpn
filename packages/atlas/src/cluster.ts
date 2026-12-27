import { angularDistance, type LonLat } from "./geo.ts";

export interface ClusterPoint {
  readonly id: string;
  readonly point: LonLat;
  /** Lower wins. The best member of a group stands for the group. */
  readonly priority: number;
}

export interface Cluster {
  readonly lead: ClusterPoint;
  readonly members: readonly ClusterPoint[];
  /** True when zooming can never separate the members. */
  readonly coincident: boolean;
}

/** Closer than this, two servers are in the same town and need a list. */
export const COINCIDENT_DEGREES = 0.05;

/**
 * Groups points that would be closer than `degrees` on the screen. The caller
 * turns pixels into degrees for the current zoom. Working on the sphere and not
 * on the screen keeps groups steady while the globe turns.
 */
export function clusterPoints(points: readonly ClusterPoint[], degrees: number): Cluster[] {
  const ordered = [...points].sort((a, b) => a.priority - b.priority || (a.id < b.id ? -1 : a.id > b.id ? 1 : 0));
  const size = Math.max(degrees, 0.01);
  const bands = new Map<number, { lead: ClusterPoint; members: ClusterPoint[] }[]>();
  const groups: { lead: ClusterPoint; members: ClusterPoint[] }[] = [];
  for (const point of ordered) {
    const band = Math.floor(point.point[1] / size);
    let home: { lead: ClusterPoint; members: ClusterPoint[] } | undefined;
    for (let b = band - 1; b <= band + 1 && !home; b++) {
      home = bands.get(b)?.find((g) => angularDistance(g.lead.point, point.point) <= degrees);
    }
    if (home) home.members.push(point);
    else {
      const group = { lead: point, members: [point] };
      groups.push(group);
      const list = bands.get(band);
      if (list) list.push(group);
      else bands.set(band, [group]);
    }
  }
  return groups.map((g) => ({
    ...g,
    coincident: g.members.length > 1 && g.members.every((m) => angularDistance(g.lead.point, m.point) <= COINCIDENT_DEGREES),
  }));
}
