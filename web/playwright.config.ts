import { readFileSync } from "node:fs";
import { defineConfig } from "@playwright/test";

const companies: { inn: string; number: number }[] = JSON.parse(readFileSync(new URL("../pkg/demodata/companies.json", import.meta.url), "utf8"));
const standCases = companies.map(company => company.inn + "=00000000-0000-4000-8000-" + String(company.number).padStart(12, "0")).join(",");
const demoURL = process.env.E2E_BASE ?? "http://localhost:5199";
const apiURL = process.env.E2E_API_BASE ?? "http://localhost:5200";
const reuseExistingServer = !process.env.CI;
const browserName = process.env.E2E_BROWSER === "webkit" ? "webkit" : "chromium";

export default defineConfig({
  testDir: "./e2e",
  timeout: 60_000,
  expect: { timeout: 10_000 },
  fullyParallel: false,
  workers: 1,
  retries: 0,
  reporter: [["list"]],
  use: {
    browserName,
    channel: browserName === "chromium" ? "chrome" : undefined,
    viewport: { width: 1440, height: 900 },
    trace: "retain-on-failure",
    screenshot: "only-on-failure",
  },
  projects: [
    { name: "demo", testIgnore: /live-.*\.spec\.ts$/, use: { baseURL: demoURL } },
    { name: "api", testMatch: /live-.*\.spec\.ts$/, use: { baseURL: apiURL } },
  ],
  webServer: [
    { command: "npm run dev:mock -- --port 5199 --strictPort", url: demoURL, reuseExistingServer, timeout: 60_000 },
    { command: "npm run dev -- --port 5200 --strictPort", env: { VITE_AGENT_SCENARIO_CASES: standCases }, url: apiURL, reuseExistingServer, timeout: 60_000 },
  ],
});
