import { fileURLToPath } from "node:url";
import { defineConfig } from "astro/config";
import starlight from "@astrojs/starlight";
import starlightOpenAPI, { openAPISidebarGroups } from "starlight-openapi";
import { writeSchema } from "./scripts/schema.mjs";
import { buildSidebar } from "./src/sidebar.mjs";

const apiGroup = openAPISidebarGroups[0];

export default defineConfig({
    site: "https://vontask.com",
    base: "/docs/runtime",
    trailingSlash: "never",
    build: { format: "directory" },
    devToolbar: { enabled: false },
    vite: {
        build: { assetsInlineLimit: 0 },
        resolve: {
            alias: [
                {
                    find: /^@astrojs\/starlight\/components\/StarlightPage\.astro$/,
                    replacement: fileURLToPath(new URL("./src/components/StarlightPage.astro", import.meta.url)),
                },
            ],
        },
    },
    integrations: [
        starlight({
            title: "Runtime",
            credits: false,
            customCss: ["./src/styles/custom.css"],
            expressiveCode: {
                themes: ["min-dark", "min-light"],
                shiki: {
                    langAlias: {
                        "runtime-config": "yaml",
                        cli: "bash",
                        api: "http",
                    },
                },
            },
            components: {
                Hero: "./src/components/Hero.astro",
                Header: "./src/components/Header.astro",
                SiteTitle: "./src/components/SiteTitle.astro",
                MobileMenuFooter: "./src/components/MobileMenuFooter.astro",
                Banner: "./src/components/Banner.astro",
                PageTitle: "./src/components/PageTitle.astro",
                ThemeSelect: "./src/components/ThemeSelect.astro",
                Search: "./src/components/Search.astro",
                Sidebar: "./src/components/Sidebar.astro",
            },
            plugins: [
                starlightOpenAPI([
                    {
                        base: "reference/api",
                        schema: writeSchema(),
                        sidebar: {
                            label: "API",
                            collapsed: false,
                            group: apiGroup,
                            operations: { badges: true, labels: "summary", sort: "document" },
                            tags: { sort: "document" },
                        },
                    },
                ]),
            ],
            sidebar: buildSidebar(apiGroup),
        }),
    ],
});
