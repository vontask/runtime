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
        // Building first means the suite never judges a bundle older than the source.
        command: "pnpm exec vite build --logLevel warn && "
            + `pnpm exec vite preview --host 127.0.0.1 --port ${PORT} --strictPort`,
        timeout: 180_000,
        url: `http://127.0.0.1:${PORT}`,
        reuseExistingServer: false,
    },
});
