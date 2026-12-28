import { useState, type ReactElement } from "react";
import { Alert, Segmented } from "@cavevpn/ui";
import { useText } from "../app";
import { RECOVERY, SYSTEMS, systemOf, type System } from "../lib/commands";
import { texts } from "../lib/text";
import { CommandLine, Group } from "./parts";

const T = texts({
  title: ["Αν η εφαρμογή δεν ανοίγει", "If the app does not open"],
  text: ["Δύο εντολές σε τερματικό, σε αυτόν τον υπολογιστή. Δουλεύουν χωρίς Internet και χωρίς την εφαρμογή. Κράτησέ τες κάπου που θα τις βρεις.", "Two commands in a terminal, on this computer. They work without the Internet and without the app. Keep them somewhere you will find them."],
  system: ["Λειτουργικό", "System"],
  macos: ["macOS", "macOS"],
  linux: ["Linux", "Linux"],
  windows: ["Windows", "Windows"],
  "open.macos": ["Άνοιξε το Τερματικό. Θα ζητηθεί ο κωδικός σου σε αυτόν τον υπολογιστή.", "Open Terminal. It asks for your password on this computer."],
  "open.linux": ["Άνοιξε ένα τερματικό. Θα ζητηθεί ο κωδικός σου σε αυτόν τον υπολογιστή.", "Open a terminal. It asks for your password on this computer."],
  "open.windows": ["Κάνε δεξί κλικ στο κουμπί Έναρξη και άνοιξε το Terminal ως διαχειριστής.", "Right-click the Start button and open Terminal as administrator."],
  inspect: ["Δες τι ισχύει", "See what is on"],
  inspectText: ["Δείχνει ποιες ρυθμίσεις του Cave VPN είναι ενεργές. Δεν αλλάζει τίποτα.", "Shows which Cave VPN settings are active. It changes nothing."],
  restore: ["Αναίρεσε τις ρυθμίσεις του Cave VPN", "Undo the settings of Cave VPN"],
  warn: ["Μετά η κίνηση θα βγαίνει χωρίς VPN", "Afterwards traffic will leave without the VPN"],
  warnText: ["Η εντολή ρωτά πριν αλλάξει οτιδήποτε. Αναιρεί μόνο ρυθμίσεις του Cave VPN και αφήνει όπως είναι όσες έβαλαν άλλα προγράμματα.", "The command asks before it changes anything. It undoes only the settings of Cave VPN and leaves those of other programs as they are."],
});

/** Made from fixed text only, so it can be read while nothing else works. */
export function RecoveryCommands(): ReactElement {
  const t = useText(T);
  const [system, setSystem] = useState<System>(() => systemOf(navigator.userAgent));
  return (
    <Group title={t("title")} text={t("text")}>
      <div className="box">
        <div className="row row--between">
          <span aria-hidden="true">{t("system")}</span>
          <Segmented<System> label={t("system")} name="system" value={system} onChange={setSystem} choices={SYSTEMS.map((value) => ({ value, label: t(value) }))} />
        </div>
        <p className="cv-muted">{t(`open.${system}`)}</p>
        <ol className="guide">
          <li>
            <h3>{t("inspect")}</h3>
            <p className="cv-muted">{t("inspectText")}</p>
            <CommandLine text={RECOVERY[system].inspect} />
          </li>
          <li>
            <h3>{t("restore")}</h3>
            <Alert tone="wait" title={t("warn")}>
              {t("warnText")}
            </Alert>
            <CommandLine text={RECOVERY[system].restore} />
          </li>
        </ol>
      </div>
    </Group>
  );
}
