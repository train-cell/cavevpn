import type { ReactElement } from "react";
import type { Exit } from "@cavevpn/contracts";
import { SelectField } from "@cavevpn/ui";
import { useText } from "../app";
import { texts } from "../lib/text";

const T = texts({
  label: ["Τύπος δημόσιας IP (προαιρετικά)", "Kind of public IP (optional)"],
  none: ["Δεν ξέρω", "I do not know"],
  dedicated: ["Μόνο δική μου", "Only mine"],
  fixed: ["Σταθερή", "Fixed"],
  shared: ["Κοινή με άλλους", "Shared with others"],
  noneText: ["Το σημειώνεις εσύ. Η εφαρμογή δεν μπορεί να το διαπιστώσει.", "You note it yourself. The app cannot find it out."],
  dedicatedText: ["Δεν τη χρησιμοποιεί κανείς άλλος, οπότε όποιος ιστότοπος τη βλέπει μπορεί να τη συνδέσει με εσένα.", "Nobody else uses it, so every site that sees it can link it to you."],
  fixedText: ["Δεν αλλάζει, οπότε ένας ιστότοπος μπορεί να σε αναγνωρίσει από αυτήν και την επόμενη φορά.", "It does not change, so a site can recognize you by it the next time too."],
  sharedText: ["Τη χρησιμοποιούν και άλλοι. Μόνη της δεν δείχνει εσένα, αλλά ένας ιστότοπος μπορεί να την έχει αποκλείσει εξαιτίας τους.", "Others use it too. By itself it does not point to you, but a site may have blocked it because of them."],
  noted: ["Δική σου σημείωση για την IP: {kind}", "Your own note about the IP: {kind}"],
});

export type AddressKind = NonNullable<Exit["addressKind"]>;
const KINDS = ["dedicated", "fixed", "shared"] as const satisfies readonly AddressKind[];

/** What a person knows about the address from their contract. Nothing is decided by it. */
export function AddressKindField({ value, onChange }: { value: AddressKind | null; onChange: (next: AddressKind | null) => void }): ReactElement {
  const t = useText(T);
  return (
    <SelectField label={t("label")} hint={t(`${value ?? "none"}Text`)} value={value ?? ""} onChange={(e) => onChange(KINDS.find((kind) => kind === e.target.value) ?? null)}>
      <option value="">{t("none")}</option>
      {KINDS.map((kind) => (
        <option key={kind} value={kind}>
          {t(kind)}
        </option>
      ))}
    </SelectField>
  );
}

export function AddressKindNote({ kind }: { kind: AddressKind }): ReactElement {
  const t = useText(T);
  return (
    <p className="cv-field__hint">
      {t("noted", { kind: t(kind) })}. {t(`${kind}Text`)}
    </p>
  );
}
