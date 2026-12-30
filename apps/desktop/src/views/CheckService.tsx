import type { ReactElement } from "react";
import { useAgent, useText } from "../app";
import { texts } from "../lib/text";

const T = texts({
  on: ["Όσο είσαι συνδεδεμένος μέσω εξόδου, η υπηρεσία ελέγχου που έχεις ορίσει ερωτάται όταν ανοίγει η σύνδεση και μετά περίπου κάθε 5 λεπτά, ή κάθε 30 με τον τύπο Ταινία. Βλέπει τη δημόσια IP της εξόδου.", "While you are connected through an exit, the check service you have set is asked when the connection opens and then about every 5 minutes, or every 30 with the type Movie. It sees the public IP of the exit."],
  off: ["Η δημόσια IP δεν ελέγχεται, γιατί δεν έχεις ορίσει υπηρεσία ελέγχου. Ορίζεται στις Ρυθμίσεις, στο πεδίο «Υπηρεσία ελέγχου δημόσιας IP», και θα βλέπει την IP της εξόδου.", "The public IP is not checked, because you have set no check service. You set one in Settings, under “Public IP check service”, and it will see the IP of the exit."],
});

/** Whether somebody is asked for the public address. Null while the service has not said it. */
export const useCheckService = (): boolean | null => useAgent((s) => (s.service.data ? Boolean(s.service.data.preferences.exitIpVerifierUrl) : null));

/** Who is asked for the public address, how often, and what they see. */
export function CheckService(): ReactElement | null {
  const t = useText(T);
  const set = useCheckService();
  return set === null ? null : <p className="cv-field__hint">{t(set ? "on" : "off")}</p>;
}
