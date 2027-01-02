import { readdirSync, readFileSync, existsSync } from "node:fs";
import { join, relative } from "node:path";
import { fileURLToPath } from "node:url";
import YAML from "yaml";

const docsRoot = fileURLToPath(new URL("./content/docs", import.meta.url));

/**
 * Groups in reading order, each with the directory of its pages. A group may also take single pages from other
 * directories, so that the sidebar can follow what readers look for while every address stays as it is.
 */
export const sections = [
    { directory: "getting-started", label: "Getting started" },
    { directory: "concepts", label: "Concepts" },
    { directory: "applications", label: "Running instances" },
    { directory: "configuration", label: "Configuration" },
    { directory: "deployment", label: "Deployments" },
    { directory: "loop", label: "Live changes (Loop)" },
    { directory: "fleet", label: "Machines and operations" },
    { directory: "security", label: "Access and security" },
    { directory: "integrations", label: "Integrations" },
    {
        label: "Plugins and themes",
        pages: [
            "security/plugins",
            "security/themes",
            "security/branding",
            "reference/extension-packages",
            "reference/extension-sdks",
        ],
    },
    { directory: "reference", label: "Reference" },
];

const movedPages = new Set(sections.flatMap((section) => section.pages ?? []));

const statusLabels = { experimental: "Experimental", planned: "Planned" };

function statusBadge(status) {
    if (status !== "experimental" && status !== "planned") {
        return undefined;
    }

    return {
        text: statusLabels[status],
        variant: "note",
        class: `status-badge status-${status}`,
    };
}

function readPage(file) {
    const source = readFileSync(file, "utf8");
    const match = /^---\r?\n([\s\S]*?)\r?\n---/.exec(source);

    if (!match) {
        throw new Error(`Page has no frontmatter: ${file}`);
    }

    const data = YAML.parse(match[1]) ?? {};

    return { title: data.title ?? file, order: Number(data.sidebar?.order ?? 100), ...data };
}

function scanDirectory(directory) {
    const entries = readdirSync(directory, { withFileTypes: true });
    const pages = [];
    const groups = [];

    for (const entry of entries) {
        const full = join(directory, entry.name);

        if (entry.isDirectory()) {
            if (entry.name === "api" && relative(docsRoot, full).replaceAll("\\", "/") === "reference/api") {
                continue;
            }

            const items = scanDirectory(full);

            if (items.length > 0) {
                groups.push({ label: groupLabel(entry.name), collapsed: true, items });
            }

            continue;
        }

        if (!entry.name.endsWith(".md") && !entry.name.endsWith(".mdx")) {
            continue;
        }

        const page = readPage(full);
        const slug = relative(docsRoot, full).replaceAll("\\", "/").replace(/\.(md|mdx)$/, "").replace(/\/index$/, "");

        if (movedPages.has(slug)) {
            continue;
        }

        pages.push({ page, slug, order: entry.name.startsWith("index.") ? -1 : page.order, isIndex: entry.name.startsWith("index.") });
    }

    const sorted = [...pages].sort((left, right) => left.order - right.order || left.page.title.localeCompare(right.page.title));

    return [...sorted.map(toLink), ...groups];
}

function toLink({ page, slug, isIndex }) {
    return {
        label: page.sidebar?.label ?? (isIndex ? "Overview" : page.title),
        slug: slug === "index" ? "" : slug,
        badge: statusBadge(page.status),
    };
}

function groupLabel(name) {
    return name
        .split("-")
        .map((part) => part.charAt(0).toUpperCase() + part.slice(1))
        .join(" ");
}

/** Sidebar groups built from the pages that exist, so a status badge cannot drift from the page's frontmatter. */
export function buildSidebar(apiGroup) {
    return sections.map((section) => {
        if (section.pages) {
            const items = section.pages.map((slug) => toLink({ page: readPage(join(docsRoot, `${slug}.md`)), slug }));

            return { label: section.label, collapsed: true, items };
        }

        const directory = join(docsRoot, section.directory);

        if (!existsSync(directory)) {
            return { label: section.label, items: [] };
        }

        const items = scanDirectory(directory);

        if (section.directory !== "reference") {
            return { label: section.label, collapsed: true, items };
        }

        const overview = items.filter((item) => !item.items && !item.badge && item.slug === "reference");
        const pages = items.filter((item) => !item.items && item.slug !== "reference");
        const groups = items.filter((item) => item.items);

        return { label: section.label, collapsed: true, items: [...overview, ...pages, apiGroup, ...groups] };
    }).filter((group) => group.items.length > 0);
}

export function existingCliDirectory() {
    return existsSync(join(docsRoot, "reference", "cli"));
}
