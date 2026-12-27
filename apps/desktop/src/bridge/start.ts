import type { Bridge } from "@cavevpn/contracts";
import { createTauriBridge } from "./tauri";

/** What a release starts with. A demo build puts another file in this place. */
export interface Start {
  bridge: Bridge;
  /** A strip above the window. Only the demo build has one. */
  Banner: (() => React.ReactNode) | null;
}

export const start = (): Start => ({ bridge: createTauriBridge(), Banner: null });
