import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { BrowserRouter } from "react-router-dom";
import "@fontsource/golos-text/400.css";
import "@fontsource/golos-text/500.css";
import "@fontsource/golos-text/600.css";
import "@fontsource/unbounded/500.css";
import "@fontsource/unbounded/700.css";
import "./styles.css";
import { App } from "./App";
import { SessionProvider } from "./auth/session";

import { activeScenario, demoBase } from "./demo/scenarios";

async function mount() {
  if (activeScenario) {
    const { enterScenario } = await import("./mock/server");
    const target = enterScenario(activeScenario, window.location.pathname.slice(demoBase.length));
    if (target) window.history.replaceState(null, "", demoBase + target);
  }
  createRoot(document.getElementById("root")!).render(
    <StrictMode>
      <BrowserRouter basename={demoBase || "/"}>
        <SessionProvider>
          <App />
        </SessionProvider>
      </BrowserRouter>
    </StrictMode>,
  );
}

void mount();
