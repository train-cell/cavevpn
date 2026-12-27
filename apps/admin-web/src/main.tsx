import "@fontsource/inter/greek-400.css";
import "@fontsource/inter/greek-600.css";
import "@fontsource/inter/latin-400.css";
import "@fontsource/inter/latin-600.css";
import React from "react";
import { createRoot } from "react-dom/client";
import { AdminApp } from "./App";

const el = document.getElementById("root");
if (el) {
  createRoot(el).render(
    <React.StrictMode>
      <AdminApp />
    </React.StrictMode>
  );
}
