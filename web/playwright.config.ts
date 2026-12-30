import {defineConfig} from "@playwright/test";

const PORT = 4173;

export default defineConfig({
    testDir: "tests/visual",
    outputDir: "../.data/playwright",
    fullyParallel: true,
    reporter: [["list"]],
    timeout: 45_000,
    use: {
        baseURL: `http://127.0.0.1:${PORT}`,
        locale: "en-AU",
        timezoneId: "Australia/Brisbane",
    },
    webServer: {
        command: `pnpm exec vite preview --host 127.0.0.1 --port ${PORT} --strictPort`,
        url: `http://127.0.0.1:${PORT}`,
        reuseExistingServer: false,
    },
});
