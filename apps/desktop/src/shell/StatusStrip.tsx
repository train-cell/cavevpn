import { useEffect, useState, type ReactElement } from "react";
import { Circle, CircleDashed, Filter, Hourglass, House, Lock, PanelRightOpen, Pause, ShieldCheck, ShieldQuestion, TriangleAlert, type LucideIcon } from "lucide-react";
import type { Snapshot } from "@cavevpn/contracts";
import { Button } from "@cavevpn/ui";
import { useAgent, useApp, useLang, useText, useUi } from "../app";
import { clock } from "../lib/clock";
import { formatClock } from "../lib/format";
import { texts } from "../lib/text";
import { lastProof } from "../state/connection";
import { statusOf, type Status, type StatusTone } from "../state/status";

const T = texts({
  state: ["Κατάσταση προστασίας", "Protection state"],
  details: ["Λεπτομέρειες", "Details"],
  checkedAt: ["Έλεγχος στις {time}", "Checked at {time}"],
});

const SHAPES: Record<StatusTone, LucideIcon> = {
  neutral: Circle,
  info: Filter,
  ok: ShieldCheck,
  wait: Hourglass,
  warn: TriangleAlert,
  blocked: Lock,
  error: ShieldQuestion,
  unknown: CircleDashed,
};

/** Every tone has its own shape, so the colour is never the only sign. */
export function StatusIcon({ tone, state, size = 20 }: { tone: StatusTone; state?: Snapshot["state"] | undefined; size?: number }): ReactElement {
  const Shape = tone === "ok" && state === "HOME_ACTIVE" ? House : state === "PAUSED" && tone === "warn" ? Pause : SHAPES[tone];
  return <Shape className={`status-icon status-icon--${tone}`} size={size} aria-hidden="true" />;
}

/** Proof runs out without any event, so whoever shows it looks again at that moment. */
export function useProofClock(): number {
  const snapshot = useAgent((s) => s.snapshot);
  const [, again] = useState(0);
  const now = clock().now();
  useEffect(() => {
    const ends = (snapshot?.evidence ?? []).flatMap((e) => (e.status === "pass" && e.expiresAt ? [Date.parse(e.expiresAt)] : [])).filter((end) => end >= now);
    if (!ends.length) return undefined;
    return clock().after(Math.min(...ends) - now + 50, () => again((n) => n + 1));
  }, [snapshot, now]);
  return now;
}

export function useStatus(): Status {
  const lang = useLang();
  const { link, snapshot } = useAgent((s) => ({ link: s.link, snapshot: s.snapshot }));
  const now = useProofClock();
  return statusOf({ link, snapshot }, now, lang);
}

export function StatusStrip(): ReactElement {
  const app = useApp();
  const t = useText(T);
  const status = useStatus();
  const state = useAgent((s) => s.snapshot?.state);
  const open = useUi((s) => s.details);
  const lang = useLang();
  const proof = useAgent((s) => (status.tone === "ok" && s.snapshot ? lastProof(s.snapshot) : null));
  return (
    <div className="strip">
      <div className="strip__state" role="status" aria-label={t("state")} data-tone={status.tone} data-testid="status">
        <StatusIcon tone={status.tone} state={status.confirmed ? state : undefined} />
        <div>
          <p className="strip__title">{status.title}</p>
          {status.detail ? <p className="strip__detail">{status.detail}</p> : null}
        </div>
      </div>
      {/* Outside of the live region: a new check every few seconds is not news. */}
      {proof ? <p className="strip__proof cv-num">{t("checkedAt", { time: formatClock(proof, lang) })}</p> : null}
      <Button variant="quiet" icon={<PanelRightOpen size={18} aria-hidden="true" />} aria-expanded={open} onClick={() => app.ui.set((s) => ({ details: !s.details }))}>
        {t("details")}
      </Button>
    </div>
  );
}
