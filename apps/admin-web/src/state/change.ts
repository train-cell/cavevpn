import { Refusal, UNREACHABLE } from "../api/client";
import type { Change, ChangeRequest, Policy, Preview } from "../api/types";
import type { Live } from "./live";
import { createStore, type Store } from "./store";

export interface Proposal {
  /** What the person wants, as a sentence for the head of the dialog. */
  title: string;
  request: ChangeRequest;
  preview: Preview | null;
  step: "asking" | "review" | "applying";
  error: Refusal | null;
}

export interface ChangeState {
  proposal: Proposal | null;
  /** The change that waits for its confirmation, from whichever window it came. */
  waiting: { change: Change; endsAt: number } | null;
  settling: "keep" | "undo" | null;
  error: Refusal | null;
  /** How the last change of this window ended. */
  news: Change | null;
  password: { resolve: (given: boolean) => void } | null;
}

const asRefusal = (error: unknown): Refusal => (error instanceof Refusal ? error : new Refusal("INTERNAL", "", 0));

/**
 * One change at a time: see it, agree, try it, keep it. The gateway counts the
 * time and goes back by itself. This window only shows what the gateway says,
 * so closing it changes nothing.
 */
export class Changes {
  readonly store: Store<ChangeState> = createStore<ChangeState>({ proposal: null, waiting: null, settling: null, error: null, news: null, password: null });
  private mine = "";
  private done: (() => void) | null = null;

  constructor(private readonly live: Live) {
    live.store.subscribe(() => this.follow());
  }

  /** Asks the gateway what a change would do. Nothing happens yet. */
  async propose(title: string, request: ChangeRequest, done?: () => void): Promise<void> {
    const proposal: Proposal = { title, request, preview: null, step: "asking", error: null };
    this.done = done ?? null;
    this.store.set({ proposal, news: null });
    try {
      const { revision } = await this.live.client.read<Policy>("/v1/policy");
      const preview = await this.live.client.write<Preview>("POST", "/v1/changes/preview", request, { ifMatch: revision });
      if (this.store.get().proposal === proposal) this.store.set({ proposal: { ...proposal, preview, step: "review" } });
    } catch (error) {
      if (this.live.over(error)) return this.store.set({ proposal: null });
      if (this.store.get().proposal === proposal) this.store.set({ proposal: { ...proposal, step: "review", error: asRefusal(error) } });
    }
  }

  cancel(): void {
    if (this.store.get().proposal?.step !== "applying") this.store.set({ proposal: null });
  }

  retry(): void {
    const p = this.store.get().proposal;
    if (p) void this.propose(p.title, p.request, this.done ?? undefined);
  }

  async apply(): Promise<void> {
    const p = this.store.get().proposal;
    if (!p?.preview || p.step === "applying") return;
    const { preview } = p;
    this.store.set({ proposal: { ...p, step: "applying", error: null } });
    this.mine = preview.changeId;
    try {
      const change = await this.critical(() => this.live.client.write<Change>("POST", `/v1/changes/${preview.changeId}/apply`));
      this.show(change);
      this.store.set({ proposal: null });
      if (change.stage === "waiting" || change.stage === "confirmed") this.done?.();
      await this.live.refresh("status", "policy", "exits");
    } catch (error) {
      if (this.live.over(error)) return this.store.set({ proposal: null });
      this.store.set({ proposal: { ...p, error: error instanceof Cancelled ? null : asRefusal(error) } });
    }
  }

  async settle(how: "keep" | "undo"): Promise<void> {
    const w = this.store.get().waiting;
    if (!w || this.store.get().settling) return;
    this.store.set({ settling: how, error: null });
    this.mine = w.change.preview.changeId;
    try {
      this.show(await this.live.client.write<Change>("POST", `/v1/changes/${this.mine}/${how === "keep" ? "confirm" : "rollback"}`, undefined, { tries: 8 }));
    } catch (error) {
      if (!this.live.over(error)) this.store.set({ error: asRefusal(error) });
    }
    this.store.set({ settling: null });
    await this.live.refresh("status", "policy", "exits");
  }

  dismiss(): void {
    this.store.set({ news: null });
  }

  /**
   * Runs something the gateway asks the password for. The question comes only
   * when it is needed, and the action goes on after the right answer.
   */
  async critical<T>(run: () => Promise<T>): Promise<T> {
    for (;;) {
      try {
        return await run();
      } catch (error) {
        if (!(error instanceof Refusal) || error.detail !== "password-again") throw error;
        const given = await new Promise<boolean>((resolve) => this.store.set({ password: { resolve } }));
        this.store.set({ password: null });
        if (!given) throw new Cancelled();
      }
    }
  }

  private follow(): void {
    const { status, phase } = this.live.store.get();
    if (phase !== "signed-in") {
      this.store.get().password?.resolve(false);
      if (this.store.get().proposal || this.store.get().waiting || this.store.get().news) this.store.set({ proposal: null, waiting: null, news: null, error: null });
      return;
    }
    if (status.data?.change && status.data !== this.seen) {
      this.seen = status.data;
      this.show(status.data.change);
    }
  }
  private seen: unknown = null;

  private show(change: Change): void {
    if (change.stage === "waiting") {
      // The gateway says how much is left, so a wrong clock here does not matter.
      return this.store.set({ waiting: { change, endsAt: performance.now() + change.remainingMs } });
    }
    const id = change.preview.changeId;
    const had = this.store.get().waiting?.change.preview.changeId === id;
    if (had) this.store.set({ waiting: null, error: null });
    if ((had || id === this.mine) && (change.stage === "confirmed" || change.stage === "rolled-back" || change.stage === "failed")) {
      this.mine = "";
      this.store.set({ news: change });
    }
  }
}

/** The person closed the question for the password. That is no error. */
export class Cancelled extends Error {}

export const lost = (error: Refusal | null): boolean => error?.code === UNREACHABLE;
