import type { Snapshot } from "./types";
export type * from "./types";
export * from "./bridge";

export type ConnState = Snapshot["state"];
export const SCHEMA_VERSION = 1 as const;
export const MAX_CONTROL_MESSAGE_BYTES = 64 * 1024;
export const MAX_PROFILE_IMPORT_BYTES = 1024 * 1024;
