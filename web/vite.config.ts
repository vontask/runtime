import {fileURLToPath} from "node:url";

import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import {defineConfig} from "vitest/config";

const server = process.env["RUNTIME_SERVER_URL"] ?? "http://127.0.0.1:8080";

export default defineConfig({
    plugins: [react(), tailwindcss()],
    resolve: {
        alias: {
            "@": fileURLToPath(new URL("./src", import.meta.url)),
        },
    },
    server: {
        proxy: {
            "/api": {target: server, changeOrigin: false},
        },
    },
    build: {
        target: "es2023",
        rolldownOptions: {
            output: {
                codeSplitting: {
                    groups: [
                        {name: "editor", test: /node_modules[\\/].*(codemirror|lezer)/},
                        {name: "vendor", test: /node_modules/},
                    ],
                },
            },
        },
    },
    test: {
        environment: "jsdom",
        include: ["tests/unit/**/*.test.{ts,tsx}"],
        setupFiles: ["tests/unit/setup.ts"],
        css: true,
    },
});
