import { Button, cx, useToast } from "@cavevpn/ui";
import { Copy } from "lucide-react";
import { useId, useMemo, type ReactElement, type ReactNode } from "react";
import { qr } from "../api/qr";
import { useText } from "../text/text";

/** A part of a page with its name. */
export function Section({ title, about, actions, children, wide }: { title: string; about?: ReactNode; actions?: ReactNode; children: ReactNode; wide?: boolean }): ReactElement {
  const id = useId();
  return (
    <section className={cx("gw-section", wide && "gw-section--wide")} aria-labelledby={id}>
      <div className="gw-section__head">
        <h2 id={id}>{title}</h2>
        {about ? <p>{about}</p> : null}
        {actions ? <div className="gw-row">{actions}</div> : null}
      </div>
      <div className="gw-section__body">{children}</div>
    </section>
  );
}

export function Pairs({ items }: { items: readonly (readonly [name: string, value: ReactNode] | null | false)[] }): ReactElement {
  return (
    <dl className="gw-pairs">
      {items.map((item) =>
        item ? (
          <div key={item[0]}>
            <dt>{item[0]}</dt>
            <dd>{item[1]}</dd>
          </div>
        ) : null,
      )}
    </dl>
  );
}

const text = {
  copy: ["Αντιγραφή", "Copy"],
  copied: ["Αντιγράφηκε", "Copied"],
  failed: ["Η αντιγραφή δεν έγινε. Επίλεξε το κείμενο με το χέρι.", "It was not copied. Select the text by hand."],
} as const;

/** Text for another place: a command, a key, an invitation. */
/** Dark on light in every theme, with the border that a camera needs. */
export function QrCode({ value, label, small }: { value: string; label: string; small?: boolean }): ReactElement {
  const { size, path } = useMemo(() => {
    const rows = qr(value);
    return { size: rows.length + 8, path: rows.flatMap((row, y) => row.flatMap((dark, x) => (dark ? [`M${x + 4} ${y + 4}h1v1h-1z`] : []))).join("") };
  }, [value]);
  return (
    <svg className={cx("gw-qr", small && "gw-qr--small")} role="img" aria-label={label} viewBox={`0 0 ${size} ${size}`} shapeRendering="crispEdges">
      <rect width={size} height={size} fill="#fff" />
      <path d={path} fill="#000" />
    </svg>
  );
}

export function CopyText({ value, label, tall }: { value: string; label: string; tall?: boolean }): ReactElement {
  const say = useText(text);
  const toast = useToast();
  return (
    <div className="gw-copy">
      <code className={cx("gw-copy__text", tall && "gw-copy__text--tall")} tabIndex={tall ? 0 : undefined} aria-label={tall ? label : undefined} role={tall ? "group" : undefined}>
        {value}
      </code>
      <Button
        icon={<Copy size={16} aria-hidden="true" />}
        aria-label={`${say("copy")}: ${label}`}
        onClick={() => {
          navigator.clipboard.writeText(value).then(
            () => toast(say("copied")),
            () => toast(say("failed")),
          );
        }}
      >
        {say("copy")}
      </Button>
    </div>
  );
}
