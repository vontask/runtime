import {defineConfig} from "@playwright/test";

/** Runs against the real server that `test/e2e` starts. It cannot run alone. */
export default defineConfig({
    testDir: "tests/live",
    outputDir: process.env["LIVE_OUTPUT"] ?? "../.data/playwright-live",
    reporter: [["list"]],
    timeout: 120_000,
    expect: {timeout: 15_000},
    use: {
        actionTimeout: 20_000,
        baseURL: process.env["LIVE_ADDRESS"],
        viewport: {width: 1440, height: 900},
        locale: "en-AU",
        timezoneId: "Australia/Brisbane",
        screenshot: "only-on-failure",
    },
});
