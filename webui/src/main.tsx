import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { App } from "./app/app";
import { lockPortrait } from "./lib/phone";
import "./index.css";
import { installOverlayScrollbars } from "./app/overlay-scrollbar";

installOverlayScrollbars();
lockPortrait();

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <App />
  </StrictMode>,
);
