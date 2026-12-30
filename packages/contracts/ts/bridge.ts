import type { ApiError, CommandMap, EventMap, StreamEvent } from "./types";

export type Command = keyof CommandMap;
export type RequestOf<C extends Command> = CommandMap[C]["request"];
export type ResponseOf<C extends Command> = CommandMap[C]["response"];

export type AgentEvent = {
  [E in keyof EventMap]: Omit<StreamEvent, "event" | "data"> & { event: E; data: EventMap[E] };
}[keyof EventMap];

/** "denied": the service runs, but this account may not use it yet. */
export type LinkState = "connecting" | "ready" | "unreachable" | "incompatible" | "denied";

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
  /** `command` is what an administrator runs once to let this account in. Only with "denied". */
  onLink(listener: (state: LinkState, command?: string | null) => void): () => void;
  /** Opens the native picker, sends the file to the agent and returns only the draft. Null when cancelled. With an exit the draft says what is another one there. */
  importExitFile(format: "wireguard" | "cavevpn-exit" | "gateway-invite", replaceExitId?: string): Promise<ResponseOf<"exits.inspect"> | null>;
  /** The same for what a person typed, in the form of a file. It holds a private key, so nobody keeps it or writes it down. */
  inspectExitText(format: "wireguard" | "cavevpn-exit", text: string, replaceExitId?: string): Promise<ResponseOf<"exits.inspect">>;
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
