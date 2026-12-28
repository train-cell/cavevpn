import type { ApiError, CommandMap, EventMap, StreamEvent } from "./types";

export type Command = keyof CommandMap;
export type RequestOf<C extends Command> = CommandMap[C]["request"];
export type ResponseOf<C extends Command> = CommandMap[C]["response"];

export type AgentEvent = {
  [E in keyof EventMap]: Omit<StreamEvent, "event" | "data"> & { event: E; data: EventMap[E] };
}[keyof EventMap];

export type LinkState = "connecting" | "ready" | "unreachable" | "incompatible";

/** Errors always arrive as an ApiError. Text for people is added by the UI. */
export class AgentError extends Error {
  constructor(readonly detail: ApiError) {
    super(detail.reasonCode);
  }
}

/**
 * Everything the web view can do. The desktop shell implements it with Tauri
 * commands. The shell adds requestId, expectedRevision and idempotencyKey.
 */
export interface Bridge {
  readonly kind: "tauri" | "demo";
  call<C extends Command>(command: C, payload: RequestOf<C>): Promise<ResponseOf<C>>;
  onEvent(listener: (event: AgentEvent) => void): () => void;
  onLink(listener: (state: LinkState) => void): () => void;
  /** Opens the native picker, sends the file to the agent and returns only the draft. Null when cancelled. */
  importExitFile(format: "wireguard" | "cavevpn-exit" | "gateway-invite"): Promise<ResponseOf<"exits.inspect"> | null>;
  /** Opens the native save dialog. False when cancelled. */
  saveDiagnostics(previewId: string): Promise<boolean>;
  /** Opens an allowlisted documentation page in the default browser. */
  openHelp(topic: HelpTopic): Promise<void>;
  setTrayText(text: { state: string; exit: string | null; action: string; open: string; quit: string }): Promise<void>;
  onTrayAction(listener: () => void): () => void;
  onWindowBlur(listener: () => void): () => void;
}

export type HelpTopic = "getting-started" | "recovery" | "gateway" | "exit-server" | "privacy" | "wireguard-apps";

/** Commands the web view may not send itself. The shell refuses them. */
export const SHELL_ONLY_COMMANDS = ["exits.inspect", "diagnostics.save"] as const satisfies readonly Command[];
