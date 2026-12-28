import "@cavevpn/ui/styles.css";
import "./styles/fonts.css";
import "./styles/app.css";
import { createRoot } from "react-dom/client";
import { start } from "#start";
import { AppContext, type App } from "./app";
import { Actions } from "./state/actions";
import { createAgent } from "./state/agent";
import { createUi } from "./state/ui";
import { AppShell } from "./shell/AppShell";

const { bridge, Banner } = start();
const agent = createAgent(bridge);
const app: App = { agent, ui: createUi(), actions: new Actions(agent) };
agent.start();

const root = document.getElementById("root");
if (!root) throw new Error("no root element");
createRoot(root).render(
  <AppContext value={app}>
    <AppShell banner={Banner ? <Banner /> : null} />
  </AppContext>,
);
