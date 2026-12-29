import { Fragment, useCallback, useEffect, useState, type ReactElement } from "react";
import type { ResponseOf } from "@cavevpn/contracts";
import { reasonText, type Lang } from "@cavevpn/ui";
import { useAgent, useApp, useLang, usePending, useText } from "../app";
import { clock } from "../lib/clock";
import { texts } from "../lib/text";
import { withNames } from "../state/advice";

const T = texts({
  waiting: ["Περιμένω και το μοντέλο αυτού του υπολογιστή. Όσα γράφονται πάνω ισχύουν ήδη.", "The model on this computer is still writing. What is written above holds already."],
  from: ["Από το μοντέλο «{model}» σε αυτόν τον υπολογιστή. Μπορεί να κάνει λάθος.", "From the model “{model}” on this computer. It may be wrong."],
  someModel: ["χωρίς όνομα", "without a name"],
  gone: ["δεν υπάρχει πια", "no longer exists"],
});

type Answer = ResponseOf<"advice.ask">;
export interface Advice {
  /** The text, only while it is about what holds now. */
  text: Answer | null;
  /** There was a text, and what it was about has changed since. */
  old: boolean;
  asking: boolean;
  ask: () => Promise<void>;
  drop: () => void;
}

/**
 * Asks for one explanation. "about" says what it is about: when that changes,
 * the text is about a moment that has passed, and it goes away.
 */
export function useAdvice(topic: "state" | "exits", about: string, profileId: string | null = null): Advice {
  const app = useApp();
  const lang = useLang();
  const [got, setGot] = useState<{ about: string; lang: Lang; answer: Answer } | null>(null);
  const name = `advice:${topic}`;
  const asking = usePending(name);
  const ask = useCallback(async () => {
    setGot(null);
    const result = await app.actions.call(name, "advice.ask", { topic, language: lang, ...(profileId ? { profileId } : {}) });
    if (result.ok) setGot({ about, lang, answer: result.value });
  }, [app, name, topic, lang, about, profileId]);
  const drop = useCallback(() => {
    setGot(null);
    app.actions.forget(name);
  }, [app, name]);
  const fresh = got !== null && got.about === about && got.lang === lang;
  return { text: fresh ? got.answer : null, old: got !== null && !fresh, asking, ask, drop };
}

/** The answer comes within a minute. After this long nobody waits for it any more. */
const LATEST = 90_000;

function Words({ text, exitIds }: { text: string; exitIds: readonly string[] }): ReactElement {
  const t = useText(T);
  const exits = useAgent((s) => s.exits.data) ?? [];
  return (
    <p className="advice__text">
      {withNames(text, exitIds, exits, t("gone")).map((piece, i) => (
        <Fragment key={i}>
          {piece.text}
          {piece.name === undefined ? null : <strong className="advice__name"> ({piece.name})</strong>}
        </Fragment>
      ))}
    </p>
  );
}

/**
 * The text of the rules, and below it the one of the model when there is one.
 * Both are only text. Nothing here can be pressed, and nothing here changes
 * what is selected.
 */
export function AdviceText({ advice }: { advice: Answer }): ReactElement {
  const t = useText(T);
  const lang = useLang();
  const answer = useAgent((s) => s.answers[advice.adviceId] ?? null);
  const [late, setLate] = useState(false);
  const open = advice.waiting && answer === null;
  useEffect(() => (open ? clock().after(LATEST, () => setLate(true)) : undefined), [open]);
  const why = answer ? (answer.text === null ? answer.reasonCode : null) : late ? "MODEL_TOO_SLOW" : advice.reasonCode;
  // Without a model there is nothing to say about one. Other codes are part of the rules already.
  const reason = why?.startsWith("MODEL_") && why !== "MODEL_OFF" ? reasonText(why, lang) : null;
  return (
    <div className="advice">
      <div className="advice__rules">
        {advice.rules.split("\n").map((line, i) => (
          <Words key={i} text={line} exitIds={advice.exitIds} />
        ))}
      </div>
      {answer?.text ? (
        <div className="advice__model">
          <p className="advice__from">{t("from", { model: answer.model ?? t("someModel") })}</p>
          <Words text={answer.text} exitIds={advice.exitIds} />
        </div>
      ) : open && !late ? (
        <p className="advice__from">{t("waiting")}</p>
      ) : reason ? (
        <p className="advice__from">{[reason.title, reason.next].filter(Boolean).join(". ")}</p>
      ) : null}
    </div>
  );
}
