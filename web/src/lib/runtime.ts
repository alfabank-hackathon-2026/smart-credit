export const storagePrefix = "smart-credit:";

export const localDemoAccounts = import.meta.env?.VITE_LOCAL_DEMO_LOGIN === "true" &&
  typeof window !== "undefined" && ["localhost", "127.0.0.1", "[::1]"].includes(window.location.hostname);
