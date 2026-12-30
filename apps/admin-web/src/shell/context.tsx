import { Alert, Button, Skeleton } from "@cavevpn/ui";
import { createContext, useContext, useEffect, useState, type ReactElement, type ReactNode } from "react";
import { UNREACHABLE, type Refusal } from "../api/client";
import type { Changes } from "../state/change";
import type { Live, Read, Thing, Things } from "../state/live";
import { useStore } from "../state/store";
import { explain } from "../text/reasons";
import { useFormat, useLang, useText } from "../text/text";

export interface Tools {
  live: Live;
  changes: Changes;
  go: (view: string) => void;
  /** The code of this computer, when it is a device of this gateway itself. */
  self?: string;
  own?: OwnKey;
}

/** The app can change the key of its own computer without anybody carrying a text from one screen to the other. */
export interface OwnKey {
  /** The computer is connected through this gateway now, on the key that would end. */
  inUse: boolean;
  /**
   * Makes a key for the invitation, has it approved and takes it into use. The
   * answer says why it did not work, in words for the person. The old key then
   * goes on working.
   */
  change: (invite: string, approve: (publicKey: string, fingerprint: string) => Promise<void>) => Promise<{ title: string; next: string } | null>;
}
export const ToolsContext = createContext<Tools | null>(null);
export const useTools = (): Tools => useContext(ToolsContext)!;

/** One thing the gateway knows, kept fresh for as long as the screen is open. */
export function useThing<K extends Thing>(thing: K): Read<Things[K]> {
  const { live } = useTools();
  useEffect(() => live.want(thing), [live, thing]);
  return useStore(live.store, (state) => state[thing]) as Read<Things[K]>;
}

/** The time, for texts such as "3 minutes ago". Stands still while nobody looks. */
export function useNow(every = 1000): number {
  const { live } = useTools();
  const [now, set] = useState(live.now);
  useEffect(() => {
    const timer = setInterval(() => document.visibilityState === "visible" && set(live.now()), every);
    return () => clearInterval(timer);
  }, [every, live]);
  return now;
}

const text = {
  again: ["Δοκίμασε ξανά", "Try again"],
  old: ["Παλιά στοιχεία, από τις {at}", "Old data, from {at}"],
  loading: ["Φορτώνει", "Loading"],
} as const;

/** A refusal in words, next to what caused it. */
export function Problem({ error, onRetry }: { error: Refusal | null | undefined; onRetry?: () => void }): ReactElement | null {
  const lang = useLang();
  const say = useText(text);
  if (!error) return null;
  const { title, next } = explain(error, lang);
  return (
    <Alert tone={error.code === UNREACHABLE ? "wait" : "bad"} title={title} live="alert" actions={onRetry ? <Button onClick={onRetry}>{say("again")}</Button> : undefined}>
      {next ? <p>{next}</p> : null}
    </Alert>
  );
}

/**
 * Shows a thing, the wait for it, or why it is missing. When a newer answer
 * failed, the older one stays with its time and says that it is old.
 */
export function Shown<K extends Thing>({ thing, rows = 3, children }: { thing: K; rows?: number; children: (data: Things[K]) => ReactNode }): ReactElement {
  const { live } = useTools();
  const lang = useLang();
  const { data, error, at } = useThing(thing);
  const say = useText(text);
  const f = useFormat();
  const why = error ? explain(error, lang) : null;
  return (
    <>
      {why ? (
        <Alert tone="wait" live="status" title={data ? say("old", { at: f.time(at) }) : why.title} actions={<Button onClick={() => void live.load(thing)}>{say("again")}</Button>}>
          <p>{data ? why.title : why.next}</p>
        </Alert>
      ) : null}
      {data ? children(data) : why ? null : <Skeleton rows={rows} label={say("loading")} />}
    </>
  );
}
