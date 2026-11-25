import { defineConfig } from "@playwright/test";
export default defineConfig({
  testDir: "e2e",
  workers: 1,
  use: {
    baseURL: process.env.BRIGHTFLOW_TEST_URL,
    channel: process.env.BRIGHTFLOW_BROWSER_CHANNEL || undefined,
  },
});
