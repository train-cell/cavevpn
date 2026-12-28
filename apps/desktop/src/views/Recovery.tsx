import { useState, type ReactElement } from "react";
import { ExternalLink, RefreshCw } from "lucide-react";
import type { RecoveryReport } from "@cavevpn/contracts";
import { Alert, Badge, Button, Checkbox, Table, reasonText, type Tone } from "@cavevpn/ui";
import { reload, useAgent, useApp, useLang, usePending, useReady, useText } from "../app";
import { formatDateTime } from "../lib/format";
import { texts } from "../lib/text";
import { stageName } from "../state/status";
import { FailureOf, Group, Loaded } from "./parts";
import { RecoveryCommands } from "./RecoveryCommands";

const T = texts({
  state: ["Τι βρήκε η υπηρεσία", "What the service found"],
  clean: ["Δεν υπάρχει τίποτα για επαναφορά", "There is nothing to restore"],
  cleanText: ["Οι ρυθμίσεις δικτύου είναι όπως πρέπει.", "The network settings are as they should be."],
  needed: ["Μια αλλαγή δεν ολοκληρώθηκε", "A change did not finish"],
  neededText: ["Η επαναφορά αγγίζει μόνο ρυθμίσεις που έβαλε το Cave VPN.", "Restoring touches only settings that Cave VPN made."],
  "guard.true": ["Ο αποκλεισμός διαρροών είναι ενεργός. Το Internet μπορεί να είναι κλειστό επίτηδες.", "The leak block is on. The Internet may be off on purpose."],
  "guard.false": ["Ο αποκλεισμός διαρροών δεν είναι ενεργός.", "The leak block is not on."],
  "guard.null": ["Δεν είναι γνωστό αν ο αποκλεισμός διαρροών είναι ενεργός.", "It is not known whether the leak block is on."],
  resources: ["Ρυθμίσεις του Cave VPN στο σύστημα", "Cave VPN settings on this system"],
  resource: ["Ρύθμιση", "Setting"],
  condition: ["Κατάσταση", "State"],
  advice: ["Πρόταση", "Advice"],
  include: ["Επιλογή", "Select"],
  "k.interface": ["Διεπαφή δικτύου", "Network interface"],
  "k.route": ["Διαδρομή", "Route"],
  "k.rule": ["Κανόνας δρομολόγησης", "Routing rule"],
  "k.dns": ["Ρύθμιση DNS", "DNS setting"],
  "k.firewall": ["Κανόνες firewall", "Firewall rules"],
  "k.process": ["Διεργασία", "Process"],
  "k.file": ["Αρχείο ρυθμίσεων", "Settings file"],
  "s.owned": ["Του Cave VPN", "Belongs to Cave VPN"],
  "s.changed-by-other": ["Την άλλαξε άλλο πρόγραμμα", "Changed by another program"],
  "s.missing": ["Λείπει", "Missing"],
  "a.restore": ["Επαναφορά", "Restore"],
  "a.keep": ["Να μείνει", "Keep"],
  "a.ask": ["Αποφασίζεις εσύ", "You decide"],
  pending: ["Αλλαγές στη μέση", "Unfinished changes"],
  started: ["Ξεκίνησε", "Started"],
  stage: ["Βήμα", "Step"],
  conflict: ["Υπάρχουν ρυθμίσεις που άλλαξε άλλο πρόγραμμα", "Another program has changed some settings"],
  conflictText: ["Αν τις επαναφέρεις, το άλλο πρόγραμμα μπορεί να σταματήσει να λειτουργεί.", "If you restore them, the other program may stop working."],
  override: ["Επαναφορά και αυτών", "Restore those as well"],
  restore: ["Επαναφορά επιλεγμένων", "Restore selected"],
  restoring: ["Επαναφορά…", "Restoring…"],
  again: ["Νέος έλεγχος", "Check again"],
  guide: ["Πλήρης οδηγός στο Internet", "Full guide on the Internet"],
});

const TONES: Record<RecoveryReport["ownedResources"][number]["state"], Tone> = { owned: "neutral", "changed-by-other": "wait", missing: "wait" };

export default function Recovery(): ReactElement {
  const app = useApp();
  const t = useText(T);
  return (
    <>
      <Loaded name="recovery">{(report) => <Report report={report} />}</Loaded>
      <RecoveryCommands />
      <div className="row">
        <Button icon={<ExternalLink size={16} aria-hidden="true" />} onClick={() => void app.actions.run("help", () => app.agent.bridge.openHelp("recovery"))}>
          {t("guide")}
        </Button>
      </div>
      <FailureOf name="help" />
    </>
  );
}

function Report({ report }: { report: RecoveryReport }): ReactElement {
  const app = useApp();
  const t = useText(T);
  const lang = useLang();
  const ready = useReady();
  const pending = usePending("recovery");
  const running = useAgent((s) => Object.values(s.operations).some((o) => o.type === "recovery-restore" && o.result === "pending"));
  const [chosen, setChosen] = useState<ReadonlySet<string>>(() => new Set(report.ownedResources.filter((r) => r.recommendedAction === "restore").map((r) => r.id)));
  const [override, setOverride] = useState(false);
  const conflicts = report.ownedResources.filter((r) => chosen.has(r.id) && r.state === "changed-by-other");
  const nothing = !report.needed && report.ownedResources.length === 0;
  return (
    <Group
      title={t("state")}
      actions={
        <Button disabled={!ready} icon={<RefreshCw size={16} aria-hidden="true" />} onClick={() => reload(app, "recovery")}>
          {t("again")}
        </Button>
      }
    >
      <Alert tone={report.needed ? "wait" : "neutral"} title={t(report.needed ? "needed" : "clean")}>
        <p>{t(report.needed ? "neededText" : "cleanText")}</p>
        <p>{t(`guard.${report.guardActive}` as "guard.true")}</p>
      </Alert>
      {report.pendingOperations.length ? (
        <Table caption={t("pending")} rows={report.pendingOperations} rowKey={(o) => o.operationId} columns={[{ key: "started", title: t("started"), header: true, cell: (o) => formatDateTime(o.startedAt, lang) }, { key: "stage", title: t("stage"), cell: (o) => stageName(o.stage, lang) }]} />
      ) : null}
      {nothing ? null : (
        <>
          <Table
            caption={t("resources")}
            rows={report.ownedResources}
            rowKey={(r) => r.id}
            columns={[
              {
                key: "include",
                title: t("include"),
                header: true,
                cell: (r) => (
                  <Checkbox
                    label={t(`k.${r.kind}`)}
                    hint={r.id}
                    checked={chosen.has(r.id)}
                    onChange={(on) =>
                      setChosen((old) => {
                        const next = new Set(old);
                        if (on) next.add(r.id);
                        else next.delete(r.id);
                        return next;
                      })
                    }
                  />
                ),
              },
              { key: "state", title: t("condition"), cell: (r) => <Badge tone={TONES[r.state]}>{t(`s.${r.state}`)}</Badge> },
              { key: "advice", title: t("advice"), cell: (r) => t(`a.${r.recommendedAction}`) },
            ]}
          />
          {conflicts.length ? (
            <Alert tone="wait" title={t("conflict")}>
              <p>{t("conflictText")}</p>
              <Checkbox label={t("override")} checked={override} onChange={setOverride} />
            </Alert>
          ) : null}
          {report.conflicts.map((code) => (
            <p key={code} className="cv-muted">
              {reasonText(code, lang).title}
            </p>
          ))}
          <FailureOf name="recovery" />
          <Button
            variant="primary"
            disabled={!ready || chosen.size === 0 || (conflicts.length > 0 && !override)}
            pending={pending || running ? t("restoring") : null}
            onClick={() => void app.actions.call("recovery", "recovery.restore", { resourceIds: [...chosen], overrideConflicts: override }).then((r) => r.ok && reload(app, "recovery"))}
          >
            {t("restore")}
          </Button>
        </>
      )}
    </Group>
  );
}
