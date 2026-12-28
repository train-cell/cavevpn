import { invoke, isTauri } from "@tauri-apps/api/core";
import { listen } from "@tauri-apps/api/event";
import { AgentError, type AgentEvent, type Bridge, type Command, type LinkState, type RequestOf, type ResponseOf } from "@cavevpn/contracts";
import { apiError, toApiError } from "./errors";

const LINKS: readonly LinkState[] = ["connecting", "ready", "unreachable", "incompatible"];

/** The agent answers within two seconds. A little more covers the shell. */
const ANSWER_LIMIT = 6000;
/** Native pickers, and the import that follows, wait for the person. */
const NO_LIMIT = 0;

async function ask<T>(name: string, args: Record<string, unknown>, limit = ANSWER_LIMIT): Promise<T> {
  if (!isTauri()) throw new AgentError(apiError("AGENT_UNREACHABLE"));
  let timer = 0;
  try {
    const answer = invoke<T>(name, args);
    if (!limit) return await answer;
    return await Promise.race([
      answer,
      new Promise<never>((_, reject) => {
        timer = window.setTimeout(() => reject(new AgentError(apiError("TIMEOUT"))), limit);
      }),
    ]);
  } catch (cause) {
    throw new AgentError(toApiError(cause));
  } finally {
    window.clearTimeout(timer);
  }
}

/** Subscribes at once and still unsubscribes when that is asked before the answer. */
function on<T>(name: string, handle: (payload: T) => void): () => void {
  if (!isTauri()) return () => undefined;
  let active = true;
  const stop = listen<T>(name, (event) => {
    if (active) handle(event.payload);
  });
  return () => {
    active = false;
    void stop.then((off) => off()).catch(() => undefined);
  };
}

export function createTauriBridge(): Bridge {
  return {
    kind: "tauri",
    call: <C extends Command>(command: C, payload: RequestOf<C>) => ask<ResponseOf<C>>("agent_call", { command, payload }),
    onEvent: (listener) => on<AgentEvent>("agent://event", listener),
    onLink: (listener) => {
      const off = on<LinkState>("agent://link", (state) => {
        // Anything unexpected means that nothing is confirmed.
        listener(LINKS.includes(state) ? state : "unreachable");
      });
      if (!isTauri()) queueMicrotask(() => listener("unreachable"));
      return off;
    },
    importExitFile: (format) => ask("import_exit_file", { format }, NO_LIMIT),
    saveDiagnostics: (previewId) => ask("save_diagnostics", { previewId }, NO_LIMIT),
    openHelp: (topic) => ask("open_help", { topic }),
    setTrayText: (text) => ask("set_tray_text", { text }),
    onTrayAction: (listener) => on("tray://action", () => listener()),
    onWindowBlur: (listener) => on("window://blur", () => listener()),
  };
}
