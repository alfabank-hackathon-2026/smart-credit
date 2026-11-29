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
import { ErrorNote } from "./components/ui";
import { SessionProvider } from "./auth/session";

import { activeScenario, demoBase } from "./demo/scenarios";

async function mount() {
  const [, root, id] = window.location.pathname.split("/");
  const previous: Record<string, string> = { offer: "apply", sign: "apply", funded: "apply" };
  if (root === "demo" && Object.hasOwn(previous, id)) {
    window.location.replace("/demo/" + previous[id] + "/start");
    return;
  }
  if (activeScenario) {
    const { enterScenario } = await import("./mock/server");
    try {
      const target = await enterScenario(activeScenario, window.location.pathname.slice(demoBase.length), window.location.hash);
      if (target) window.history.replaceState(null, "", demoBase + target);
    } catch (error) {
      createRoot(document.getElementById("root")!).render(
        <main className="page"><h1>Приглашение от агентства</h1><ErrorNote error={error} /></main>,
      );
      return;
    }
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
