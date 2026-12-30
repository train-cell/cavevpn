import { useState, type ReactElement } from "react";
import { Copy } from "lucide-react";
import { IconButton } from "@cavevpn/ui";
import { useText } from "../app";
import { texts } from "../lib/text";

const T = texts({
  copy: ["Αντιγραφή εντολής", "Copy command"],
  copied: ["Η εντολή αντιγράφηκε.", "The command was copied."],
  copyKey: ["Αντιγραφή δημόσιου κλειδιού", "Copy public key"],
  copiedKey: ["Το δημόσιο κλειδί αντιγράφηκε.", "The public key was copied."],
  notCopied: ["Η αντιγραφή δεν έγινε. Επίλεξε το κείμενο και αντέγραψέ το.", "Nothing was copied. Select the text and copy it."],
});

/** How the copy went is told beside the text. A toast would be behind the dialog, where nobody sees or hears it. */
export function Copyable({ text, isKey = false }: { text: string; isKey?: boolean }): ReactElement {
  const t = useText(T);
  const [end, setEnd] = useState<"copied" | "copiedKey" | "notCopied" | null>(null);
  return (
    <div>
      <div className="command">
        <code>{text}</code>
        <IconButton label={t(isKey ? "copyKey" : "copy")} icon={<Copy size={18} aria-hidden="true" />} onClick={() => void navigator.clipboard.writeText(text).then(() => setEnd(isKey ? "copiedKey" : "copied"), () => setEnd("notCopied"))} />
      </div>
      <p role="status" className="cv-field__hint">
        {end ? t(end) : null}
      </p>
    </div>
  );
}
