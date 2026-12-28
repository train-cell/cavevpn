// Local Inter Greek + Latin font weights (OFL-1.1, zero CDN requests)
import "@fontsource/inter/greek-400.css";
import "@fontsource/inter/greek-500.css";
import "@fontsource/inter/greek-600.css";
import "@fontsource/inter/latin-400.css";
import "@fontsource/inter/latin-500.css";
import "@fontsource/inter/latin-600.css";
import "./styles.css";

import React from "react";
import { createRoot } from "react-dom/client";
import { App } from "./App";

const rootEl = document.getElementById("root");
if (rootEl) {
  createRoot(rootEl).render(
    <React.StrictMode>
      <App />
    </React.StrictMode>
  );
}
