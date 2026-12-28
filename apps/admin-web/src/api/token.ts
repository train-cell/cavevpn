import { pause } from "./client";

const KEY = "cave-panel-session";

const stored = (): string => {
  try {
    return sessionStorage.getItem(KEY) ?? "";
  } catch {
    return "";
  }
};

/**
 * The second secret of the session. A browser sends the cookie to every port of
 * localhost, so the gateway wants this one as well. It is kept where only pages
 * of this port can read it, and it ends with the tab.
 *
 * Another tab of the panel has the cookie and not the token. It asks the open
 * ones, which is possible only between pages of the same port.
 */
export class RequestToken {
  private value = stored();
  private asking = false;
  private readonly tabs = new BroadcastChannel(KEY);

  constructor() {
    this.tabs.onmessage = ({ data }: MessageEvent<unknown>) => {
      if (data === "?") {
        if (this.value) this.tabs.postMessage({ token: this.value });
        return;
      }
      const token = (data as { token?: unknown } | null)?.token;
      // A tab that was signed out stays signed out, whatever the others know.
      // Only one that goes on with a session, or asks for it, takes a new token.
      if (typeof token === "string" && (token === "" || this.value || this.asking)) this.keep(token);
    };
  }

  get(): string {
    return this.value;
  }

  /** A new sign-in, or none any more. Every tab of the panel follows. */
  set(token: string): void {
    this.keep(token);
    this.tabs.postMessage({ token });
  }

  /** Another token than the one that was refused, or "" when no tab has one. */
  async other(refused: string): Promise<string> {
    if (this.value === refused) {
      this.asking = true;
      this.tabs.postMessage("?");
      for (let left = 10; left > 0 && this.value === refused; left--) await pause(25);
      this.asking = false;
    }
    return this.value === refused ? "" : this.value;
  }

  /** Only for this tab: its session is over. */
  forget(): void {
    this.keep("");
  }

  private keep(token: string): void {
    this.value = token;
    try {
      if (token) sessionStorage.setItem(KEY, token);
      else sessionStorage.removeItem(KEY);
    } catch {
      // Without storage the session lasts until the page is loaded again.
    }
  }
}
