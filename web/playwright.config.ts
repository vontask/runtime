import {defineConfig} from "@playwright/test";

const PORT = Number(process.env["VISUAL_PORT"] ?? 4173);
const workers = process.env["VISUAL_WORKERS"];

function workerCount(): number | undefined {
    if (workers === undefined) {
        return undefined;
    }

    const count = Number(workers);

    if (!Number.isInteger(count) || count < 1) {
        throw new Error(`VISUAL_WORKERS must be a positive integer, received ${workers}.`);
    }

    return count;
}

export default defineConfig({
    testDir: "tests/visual",
    outputDir: "../.data/playwright",
    fullyParallel: true,
    workers: workerCount(),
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
