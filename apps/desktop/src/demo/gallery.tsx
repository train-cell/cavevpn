import "@cavevpn/ui/styles.css";
import "../styles/fonts.css";
import "../styles/app.css";
import "./demo.css";
import { useState, type ReactElement, type ReactNode } from "react";
import { createRoot } from "react-dom/client";
import { Plus, Settings, Trash2 } from "lucide-react";
import type { Snapshot } from "@cavevpn/contracts";
import {
  Alert,
  Badge,
  Button,
  CaveScene,
  Checkbox,
  ChoiceCards,
  Drawer,
  EmptyState,
  Fingerprint,
  IconButton,
  Mark,
  Modal,
  PALETTE,
  STATE_LABELS,
  Segmented,
  SelectField,
  Skeleton,
  Switch,
  Table,
  TextArea,
  TextField,
  ToastProvider,
  contrastRatio,
  useToast,
  type Lang,
  type ThemeName,
} from "@cavevpn/ui";
import { StatusIcon } from "../shell/StatusStrip";
import { statusOf } from "../state/status";
import { SCENES, type SceneName } from "./data";
import { DEMO_START } from "./clock";

const query = new URLSearchParams(window.location.search);
const theme = (["dark", "light", "high-contrast"].includes(query.get("theme") ?? "") ? query.get("theme") : "dark") as ThemeName;
const lang: Lang = query.get("lang") === "en" ? "en" : "el";
document.documentElement.dataset["theme"] = theme;
document.documentElement.dataset["motion"] = "off";
document.documentElement.lang = lang;
const say = (el: string, en: string): string => (lang === "el" ? el : en);

function Part({ title, children }: { title: string; children: ReactNode }): ReactElement {
  return (
    <section>
      <h2>{title}</h2>
      <div className="grid">{children}</div>
    </section>
  );
}
const Cell = ({ name, children }: { name: string; children: ReactNode }): ReactElement => (
  <div className="cell" data-cell={name}>
    <p className="cv-muted">{name}</p>
    {children}
  </div>
);

function Gallery(): ReactElement {
  const [on, setOn] = useState(true);
  const [choice, setChoice] = useState<"a" | "b">("a");
  const [modal, setModal] = useState(false);
  const [drawer, setDrawer] = useState(false);
  const toast = useToast();
  const p = PALETTE[theme];
  const long = say("Εξαιρετικά μακρύ όνομα εξόδου για έλεγχο αναδίπλωσης σε ελληνικά", "An exceptionally long exit name that checks how text wraps in English");
  return (
    <main className="gallery">
      <h1>Cave VPN</h1>
      <Part title={say("Σήμα", "Mark")}>
        <Cell name="32 / 48 / 64">
          <div className="row">
            <Mark size={32} />
            <Mark size={48} />
            <Mark size={64} />
          </div>
        </Cell>
        {(["open", "empty", "closed"] as const).map((scene) => (
          <Cell key={scene} name={scene}>
            <CaveScene scene={scene} />
          </Cell>
        ))}
      </Part>
      <Part title={say("Χρώματα", "Colours")}>
        {(["text", "text2", "accent", "ok", "wait", "bad", "control", "focus"] as const).map((name) => (
          <Cell key={name} name={`${name} ${contrastRatio(p[name], p.canvas).toFixed(1)}:1`}>
            <svg className="swatch" width="100%" height="40" aria-hidden="true">
              <rect width="100%" height="40" fill={p[name]} />
            </svg>
          </Cell>
        ))}
      </Part>
      <Part title="Button">
        {(["primary", "secondary", "quiet", "danger"] as const).map((variant) => (
          <Cell key={variant} name={variant}>
            <div className="row">
              <Button variant={variant}>default</Button>
              <Button variant={variant} data-show="hover">
                hover
              </Button>
              <Button variant={variant} data-show="pressed">
                pressed
              </Button>
              <Button variant={variant} data-show="focus">
                focus
              </Button>
              <Button variant={variant} disabled>
                disabled
              </Button>
              <Button variant={variant} pending={say("Αποστολή…", "Sending…")}>
                pending
              </Button>
            </div>
          </Cell>
        ))}
        <Cell name="large, icon">
          <div className="row">
            <Button size="l" variant="primary" icon={<Plus size={18} aria-hidden="true" />} data-testid="focus-me">
              {say("Σύνδεση", "Connect")}
            </Button>
            <IconButton label={say("Ρυθμίσεις", "Settings")} icon={<Settings size={20} aria-hidden="true" />} />
            <IconButton label={say("Διαγραφή", "Delete")} disabled icon={<Trash2 size={20} aria-hidden="true" />} />
          </div>
        </Cell>
      </Part>
      <Part title="Field">
        <Cell name="default">
          <TextField label={say("Όνομα", "Name")} hint={say("Φαίνεται μόνο σε εσένα.", "Only you see it.")} defaultValue={long} />
        </Cell>
        <Cell name="error">
          <TextField label={say("Όνομα", "Name")} error={say("Γράψε ένα όνομα.", "Write a name.")} defaultValue="" />
        </Cell>
        <Cell name="focus">
          <TextField label={say("Όνομα", "Name")} data-show="focus" defaultValue="Cave" />
        </Cell>
        <Cell name="disabled">
          <TextField label={say("Όνομα", "Name")} disabled defaultValue="Cave" />
        </Cell>
        <Cell name="select">
          <SelectField label={say("Διάρκεια", "Duration")}>
            <option>{say("1 ώρα", "1 hour")}</option>
          </SelectField>
        </Cell>
        <Cell name="text area">
          <TextArea label={say("Κείμενο", "Text")} rows={3} />
        </Cell>
        <Cell name="switch">
          <Switch label={say("Ειδοποιήσεις", "Notifications")} hint={say("Μία για κάθε πρόβλημα.", "One for each problem.")} checked={on} onChange={setOn} />
          <Switch label="off" checked={false} onChange={() => undefined} />
          <Switch label="disabled" disabled checked={false} onChange={() => undefined} />
          <Switch label="pending" pending checked onChange={() => undefined} />
        </Cell>
        <Cell name="checkbox, segmented">
          <Checkbox label={say("Και τα υποονόματα", "Subdomains too")} checked={on} onChange={setOn} />
          <Segmented label="segmented" name="g-seg" value={choice} onChange={setChoice} choices={[{ value: "a", label: say("Όλες", "All") }, { value: "b", label: say("Διαθέσιμες", "Available") }]} />
        </Cell>
        <Cell name="cards">
          <ChoiceCards label="cards" name="g-cards" value={choice} onChange={setChoice} choices={[{ value: "a", label: say("Τοπικά φίλτρα", "Local filters"), detail: say("Η IP σου δεν αλλάζει.", "Your IP does not change.") }, { value: "b", label: say("Δικός μου server", "My own server"), detail: say("Η IP σου αλλάζει.", "Your IP changes.") }]} />
        </Cell>
      </Part>
      <Part title={say("Καταστάσεις", "States")}>
        {(Object.keys(STATE_LABELS.en) as Snapshot["state"][]).concat(["last-known"] as unknown as Snapshot["state"][]).map((name) => {
          const snapshot = SCENES[name as SceneName]();
          const status = statusOf({ link: (name as string) === "last-known" ? "connecting" : "ready", snapshot }, DEMO_START, lang);
          return (
            <Cell key={name} name={name}>
              <div className="strip__state">
                <StatusIcon tone={status.tone} state={status.confirmed ? snapshot.state : undefined} />
                <div>
                  <p className="strip__title">{status.title}</p>
                  {status.detail ? <p className="cv-muted">{status.detail}</p> : null}
                </div>
              </div>
            </Cell>
          );
        })}
      </Part>
      <Part title={say("Μηνύματα", "Messages")}>
        {(["neutral", "info", "ok", "wait", "bad"] as const).map((tone) => (
          <Cell key={tone} name={tone}>
            <Alert tone={tone} title={say("Τίτλος μηνύματος", "Message title")} actions={<Button>{say("Δοκιμή ξανά", "Try again")}</Button>}>
              {say("Τι σημαίνει και τι μπορείς να κάνεις.", "What it means and what you can do.")}
            </Alert>
            <Badge tone={tone}>{tone}</Badge>
          </Cell>
        ))}
        <Cell name="empty">
          <EmptyState compact title={say("Κανένα αγαπημένο ακόμη", "No favorites yet")}>
            {say("Πάτησε το αστέρι δίπλα σε μια έξοδο.", "Press the star next to an exit.")}
          </EmptyState>
        </Cell>
        <Cell name="loading">
          <Skeleton label={say("Φόρτωση", "Loading")} rows={3} />
        </Cell>
        <Cell name="fingerprint">
          <Fingerprint value="630D-CD29-66C4-3366-9112-5448" label={say("Αποτύπωμα", "Fingerprint")} />
        </Cell>
      </Part>
      <Part title={say("Επιφάνειες", "Surfaces")}>
        <Cell name="modal, drawer, toast">
          <div className="row">
            <Button onClick={() => setModal(true)}>Modal</Button>
            <Button onClick={() => setDrawer(true)}>Drawer</Button>
            <Button onClick={() => toast(say("Αποθηκεύτηκε.", "Saved."))}>Toast</Button>
          </div>
        </Cell>
        <Cell name="table">
          <Table caption={say("Κανόνες", "Rules")} rows={[{ id: "1", name: long, n: 1200 }]} rowKey={(r) => r.id} columns={[{ key: "name", title: say("Όνομα", "Name"), header: true, cell: (r) => r.name }, { key: "n", title: say("Πλήθος", "Count"), numeric: true, cell: (r) => r.n }]} />
        </Cell>
      </Part>
      <Modal open={modal} title="Modal" closeLabel={say("Κλείσιμο", "Close")} onClose={() => setModal(false)} footer={<Button variant="primary" onClick={() => setModal(false)}>OK</Button>}>
        <TextField label={say("Όνομα", "Name")} />
      </Modal>
      <Drawer open={drawer} className="details" title="Drawer" closeLabel={say("Κλείσιμο", "Close")} onClose={() => setDrawer(false)}>
        <p>{long}</p>
      </Drawer>
    </main>
  );
}

createRoot(document.getElementById("root")!).render(
  <ToastProvider>
    <Gallery />
  </ToastProvider>,
);
