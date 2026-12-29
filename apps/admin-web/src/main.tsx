import "@cavevpn/ui/styles.css";
import "./styles/fonts.css";
import "./styles/panel.css";
import "./styles/page.css";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { browserTransport } from "./api/browser";
import { AdminPanel } from "./shell/Panel";
import { startLook } from "./state/look";

const look = startLook();
createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <AdminPanel transport={browserTransport()} look={look} />
  </StrictMode>,
);
