import type {Schema} from "../../src/api/client";

import {uuid} from "./fixtures";

export const AURORA_ID = uuid("theme-aurora");
export const EMBER_ID = uuid("theme-ember");
export const CUSTOM_ID = uuid("theme-custom");
export const STATUS_ID = uuid("plugin-status");
export const SHARED_ID = uuid("plugin-shared");
export const ACTIVATION_ID = uuid("activation-status");

export const AURORA_DIGEST = "a".repeat(64);
export const EMBER_DIGEST = "b".repeat(64);
export const CUSTOM_DIGEST = "c".repeat(64);

function preview(label: string, ground: string, sheet: string, ink: string, accent: string, rail: string): string {
    const svg = "<svg xmlns=\"http://www.w3.org/2000/svg\" viewBox=\"0 0 480 180\">"
        + `<rect width="480" height="180" fill="${ground}"/>`
        + `<rect width="64" height="180" fill="${rail}"/>`
        + `<rect x="64" y="0" width="416" height="180" rx="0" fill="${sheet}"/>`
        + `<rect x="84" y="26" width="120" height="14" rx="4" fill="${ink}"/>`
        + "<rect x=\"84\" y=\"56\" width=\"356\" height=\"1\" fill=\"#d5d9de\"/>"
        + `<rect x="84" y="72" width="180" height="10" rx="3" fill="${ink}" opacity="0.55"/>`
        + `<rect x="84" y="94" width="140" height="10" rx="3" fill="${ink}" opacity="0.35"/>`
        + `<rect x="84" y="128" width="88" height="28" rx="6" fill="${accent}"/>`
        + `<rect x="188" y="138" width="92" height="8" rx="3" fill="${accent}" opacity="0.7"/>`
        + `<text x="20" y="158" font-family="sans-serif" font-size="11" fill="${ink}" opacity="0.8">${label}</text>`
        + "</svg>";

    return "data:image/svg+xml," + encodeURIComponent(svg);
}

export const AURORA_LIGHT: Record<string, string> = {
    "--ground": "#f6f7f9",
    "--sheet": "#ffffff",
    "--raised": "#ffffff",
    "--sunk": "#eef0f3",
    "--hover": "#e6e9ee",
    "--rule": "#dfe3e8",
    "--edge": "#7b8490",
    "--ink": "#16181d",
    "--ink-soft": "#3f4754",
    "--ink-mute": "#5c6673",
    "--on-ink": "#ffffff",
    "--azure": "#007fff",
    "--mark": "#007fff",
    "--action": "#0066cc",
    "--action-hover": "#0055aa",
    "--on-action": "#ffffff",
    "--here": "#005fbf",
    "--here-wash": "#e3f1ff",
    "--warn": "#7a5200",
    "--warn-fill": "#c98a00",
    "--fail": "#b4232a",
    "--gain": "#1d7a45",
    "--rail": "#eef0f3",
    "--rail-lift": "#dfe4ea",
    "--rail-ink": "#16181d",
    "--rail-mute": "#56606d",
};

export const AURORA_DARK: Record<string, string> = {
    "--ground": "#121417",
    "--sheet": "#17191d",
    "--raised": "#21242a",
    "--sunk": "#1c1f24",
    "--hover": "#282c33",
    "--rule": "#30353d",
    "--edge": "#737d8a",
    "--ink": "#f1f3f5",
    "--ink-soft": "#cfd5dd",
    "--ink-mute": "#a2abb6",
    "--on-ink": "#16181d",
    "--azure": "#007fff",
    "--mark": "#007fff",
    "--action": "#3d9bff",
    "--action-hover": "#5aa9ff",
    "--on-action": "#08121f",
    "--here": "#74b8ff",
    "--here-wash": "#1b2d42",
    "--warn": "#f2c46b",
    "--warn-fill": "#e5b455",
    "--fail": "#ff9494",
    "--gain": "#7bd8a4",
    "--rail": "#0e1013",
    "--rail-lift": "#252930",
    "--rail-ink": "#f1f3f5",
    "--rail-mute": "#9aa3ae",
};

const EMBER_LIGHT: Record<string, string> = {
    ...AURORA_LIGHT,
    "--ground": "#faf8f5",
    "--sheet": "#fffdf9",
    "--sunk": "#f2eee8",
    "--rule": "#e5ded4",
    "--ink": "#1c1915",
    "--ink-soft": "#4b443b",
    "--ink-mute": "#6b6257",
    "--azure": "#8a3b12",
    "--mark": "#8a3b12",
    "--action": "#8a3b12",
    "--action-hover": "#6f2f0e",
    "--on-action": "#ffffff",
    "--here": "#7a3410",
    "--here-wash": "#f8e9df",
    "--rail": "#f2eee8",
    "--rail-lift": "#e6dfd5",
    "--rail-ink": "#1c1915",
    "--rail-mute": "#5f564b",
};

const EMBER_DARK: Record<string, string> = {
    ...AURORA_DARK,
    "--ground": "#151210",
    "--sheet": "#1b1714",
    "--raised": "#25201c",
    "--sunk": "#201b17",
    "--rule": "#352e28",
    "--ink": "#f6f1ea",
    "--ink-soft": "#d6cdc2",
    "--ink-mute": "#aa9f92",
    "--azure": "#ff9b63",
    "--mark": "#ff9b63",
    "--action": "#e8773c",
    "--action-hover": "#f28a52",
    "--on-action": "#1a0d04",
    "--here": "#ffad7d",
    "--here-wash": "#3a2418",
    "--rail": "#100d0b",
    "--rail-lift": "#2a2420",
    "--rail-ink": "#f6f1ea",
    "--rail-mute": "#a69b8f",
};

const CUSTOM_CSS = "/* Northwind custom theme */\n"
    + ":root[data-theme=\"dark\"] .runtime-brand-rule {\n    letter-spacing: 0.01em;\n}\n";

export const EXTENSION_THEMES: readonly Schema<"ExtensionTheme">[] = [
    {
        versionId: AURORA_ID,
        packageId: "acme/aurora",
        version: "1.2.0",
        digest: AURORA_DIGEST,
        name: "Aurora",
        description: "A calm cool-neutral theme with clear azure actions for day-to-day operations.",
        publisher: "Acme Design",
        light: AURORA_LIGHT,
        dark: AURORA_DARK,
        css: "/* Aurora */\n",
        cssUrl: `/extensions/${AURORA_DIGEST}/theme.css`,
        sourceCss: "/* Aurora */\n",
        previewUrl: preview("Aurora", "#f6f7f9", "#ffffff", "#16181d", "#0066cc", "#eef0f3"),
        assetCount: 2,
        active: true,
        custom: false,
        createdAt: "2026-11-20T03:00:00Z",
    },
    {
        versionId: EMBER_ID,
        packageId: "northwind/ember",
        version: "2.0.1",
        digest: EMBER_DIGEST,
        name: "Ember",
        description: "Warm, low-glare surfaces with an amber accent for long evenings on call.",
        publisher: "Northwind Studio",
        light: EMBER_LIGHT,
        dark: EMBER_DARK,
        css: "/* Ember */\n",
        cssUrl: `/extensions/${EMBER_DIGEST}/theme.css`,
        sourceCss: "/* Ember */\n",
        assetCount: 3,
        active: false,
        custom: false,
        createdAt: "2026-11-18T06:30:00Z",
    },
    {
        versionId: CUSTOM_ID,
        packageId: "local/custom-theme",
        version: "1.0.2",
        digest: CUSTOM_DIGEST,
        name: "Custom theme",
        description: "A theme created in the dashboard from custom CSS and tokens.",
        publisher: "Local",
        light: AURORA_LIGHT,
        dark: AURORA_DARK,
        css: CUSTOM_CSS,
        cssUrl: `/extensions/${CUSTOM_DIGEST}/theme.css`,
        sourceCss: CUSTOM_CSS,
        assetCount: 0,
        active: false,
        custom: true,
        createdAt: "2026-11-22T01:15:00Z",
    },
];

export const EXTENSION_ACTIVE_THEME: Schema<"ExtensionActiveTheme"> = {
    versionId: AURORA_ID,
    packageId: "acme/aurora",
    version: "1.2.0",
    digest: AURORA_DIGEST,
    revision: 7,
    light: AURORA_LIGHT,
    dark: AURORA_DARK,
    css: "/* Aurora */\n",
    cssUrl: `/extensions/${AURORA_DIGEST}/theme.css`,
};

export const EXTENSION_STATE: Schema<"ExtensionState"> = {
    enabled: true,
    effectiveEnabled: true,
    environmentDisabled: false,
    signaturesRequired: false,
    activeThemeVersionId: AURORA_ID,
    revision: 7,
    changedAt: "2026-11-22T02:00:00Z",
    changedBy: {kind: "user", id: uuid("mira"), name: "Mira Patel"},
};

function signature(signed: boolean, trusted: boolean, keyId?: string): Schema<"ExtensionSignatureInfo"> {
    return signed
        ? {
            signed: true,
            trusted,
            algorithm: "Ed25519",
            keyId: keyId ?? "9f2c41d7b3a86e50",
            publicKey: "MCowBQYDK2VwAyEAexamplepublickeyexamplepublickeyexamplepublickey",
            ...(trusted ? {publisherKeyId: uuid("publisher-key")} : {}),
        }
        : {signed: false, trusted: false};
}

const SERVER_MANIFEST: Schema<"ExtensionManifest"> = {
    api: "v0alpha1",
    id: "acme/server-status",
    name: "Server status",
    version: "1.2.0",
    kind: "plugin",
    runtime: ">=1.0.0 <2.0.0",
    publisher: {name: "Acme Pty Ltd", url: "https://example.com"},
    description: "Shows instance health on workspace and instance pages, and posts summary updates to a "
        + "status endpoint.",
    license: "MIT",
    dependencies: {"acme/shared": "^1.0.0"},
    dashboard: {
        entry: "dashboard/index.html",
        extensionPoints: [
            {
                id: "overview", type: "workspace.overview.widget", title: "Server status",
                entry: "dashboard/overview.html",
            },
        ],
    },
    requests: {permissions: ["instance.read"], outboundHosts: ["status.example.com"], events: ["deployment.*"]},
};

const SHARED_MANIFEST: Schema<"ExtensionManifest"> = {
    api: "v0alpha1",
    id: "acme/shared",
    name: "Shared helpers",
    version: "1.0.0",
    kind: "plugin",
    runtime: ">=1.0.0 <2.0.0",
    publisher: {name: "Acme Pty Ltd"},
    description: "Shared utilities other Acme plugins depend on.",
    license: "MIT",
};

const AURORA_MANIFEST: Schema<"ExtensionManifest"> = {
    api: "v0alpha1",
    id: "acme/aurora",
    name: "Aurora",
    version: "1.2.0",
    kind: "theme",
    runtime: ">=1.0.0 <2.0.0",
    publisher: {name: "Acme Design", url: "https://design.example.com"},
    description: "A calm cool-neutral theme with clear azure actions for day-to-day operations.",
    license: "CC-BY-4.0",
    theme: {tokens: {light: AURORA_LIGHT, dark: AURORA_DARK}, css: "theme.css", preview: "preview.svg"},
};

function compatible(runtimeRange: string): Schema<"ExtensionCompatibility"> {
    return {serverVersion: "1.5.0", development: false, runtimeRange, compatible: true, warnings: []};
}

export const EXTENSION_PACKAGES: readonly Schema<"ExtensionPackage">[] = [
    {
        id: "acme/server-status",
        publisher: "acme",
        name: "server-status",
        kind: "plugin",
        createdAt: "2026-11-20T04:00:00Z",
        versions: [
            {
                versionId: uuid("status-1-2"),
                packageId: "acme/server-status",
                version: "1.2.0",
                kind: "plugin",
                digest: "d".repeat(64),
                sizeBytes: 184_320,
                expandedBytes: 512_000,
                fileCount: 14,
                state: "installed",
                signature: signature(true, true),
                manifest: SERVER_MANIFEST,
                compatibility: compatible(SERVER_MANIFEST.runtime),
                createdBy: {kind: "user", id: uuid("mira"), name: "Mira Patel"},
                createdAt: "2026-11-20T04:00:00Z",
            },
            {
                versionId: uuid("status-1-1"),
                packageId: "acme/server-status",
                version: "1.1.0",
                kind: "plugin",
                digest: "e".repeat(64),
                sizeBytes: 162_000,
                expandedBytes: 480_000,
                fileCount: 12,
                state: "installed",
                signature: signature(true, true),
                manifest: {...SERVER_MANIFEST, version: "1.1.0"},
                compatibility: compatible(SERVER_MANIFEST.runtime),
                createdBy: {kind: "user", id: uuid("mira"), name: "Mira Patel"},
                createdAt: "2026-10-02T02:10:00Z",
            },
        ],
        dependants: [],
        usedBy: [
            {
                kind: "activation", id: ACTIVATION_ID, name: "active", version: "1.2.0",
                detail: "Workspace tidewater",
            },
        ],
    },
    {
        id: "acme/aurora",
        publisher: "acme",
        name: "aurora",
        kind: "theme",
        createdAt: "2026-11-20T03:00:00Z",
        versions: [
            {
                versionId: AURORA_ID,
                packageId: "acme/aurora",
                version: "1.2.0",
                kind: "theme",
                digest: AURORA_DIGEST,
                sizeBytes: 96_000,
                expandedBytes: 210_000,
                fileCount: 4,
                state: "installed",
                signature: signature(true, true),
                manifest: AURORA_MANIFEST,
                compatibility: compatible(AURORA_MANIFEST.runtime),
                createdBy: {kind: "user", id: uuid("mira"), name: "Mira Patel"},
                createdAt: "2026-11-20T03:00:00Z",
            },
        ],
        dependants: [],
        usedBy: [
            {
                kind: "active_theme", id: AURORA_ID, name: "acme/aurora@1.2.0", version: "1.2.0",
                detail: "The active theme cannot be removed.",
            },
        ],
    },
    {
        id: "acme/shared",
        publisher: "acme",
        name: "shared",
        kind: "plugin",
        createdAt: "2026-10-01T01:00:00Z",
        versions: [
            {
                versionId: SHARED_ID,
                packageId: "acme/shared",
                version: "1.0.0",
                kind: "plugin",
                digest: "f".repeat(64),
                sizeBytes: 42_000,
                expandedBytes: 110_000,
                fileCount: 6,
                state: "installed",
                signature: signature(true, false, "3c7e0a91d2b45f66"),
                manifest: SHARED_MANIFEST,
                compatibility: compatible(SHARED_MANIFEST.runtime),
                createdBy: {kind: "user", id: uuid("mira"), name: "Mira Patel"},
                createdAt: "2026-10-01T01:00:00Z",
            },
        ],
        dependants: [
            {packageId: "acme/server-status", version: "1.2.0", versionId: uuid("status-1-2"), range: "^1.0.0"},
        ],
        usedBy: [],
    },
];

export const EXTENSION_INSPECTION: Schema<"ExtensionInspection"> = {
    digest: "9a".repeat(32),
    sizeBytes: 2_310_000,
    expandedBytes: 7_940_000,
    fileCount: 38,
    manifest: {
        api: "v0alpha1",
        id: "northwind/backup-watch",
        name: "Backup watch",
        version: "0.4.0",
        kind: "plugin",
        runtime: ">=1.4.0 <2.0.0",
        publisher: {name: "Northwind Studio", url: "https://northwind.example"},
        description: "Watches backup runs, summarises failures in a workspace widget, and sends a digest to a "
            + "status page.",
        license: "Apache-2.0",
        dependencies: {"acme/shared": "^1.0.0"},
        backend: "backend/plugin.wasm",
        dashboard: {
            entry: "dashboard/index.html",
            extensionPoints: [
                {
                    id: "overview", type: "workspace.overview.widget", title: "Backup watch",
                    entry: "dashboard/overview.html",
                },
            ],
        },
        requests: {
            permissions: ["config.read", "backup.read", "backup.restore", "secret.read", "instance.control"],
            outboundHosts: ["status.northwind.example", "hooks.example.net"],
            events: ["backup.*", "deployment.failed"],
            schedules: [{name: "digest", cron: "0 7 * * *", timeZone: "Australia/Brisbane"}],
            storage: {bytes: 524_288},
            memoryBytes: 134_217_728,
            deadlineSeconds: 30,
        },
    },
    signature: signature(false, false),
    requests: {
        permissions: ["config.read", "backup.read", "backup.restore", "secret.read", "instance.control"],
        outboundHosts: ["status.northwind.example", "hooks.example.net"],
        events: ["backup.*", "deployment.failed"],
        schedules: [{name: "digest", cron: "0 7 * * *", timeZone: "Australia/Brisbane"}],
        storageBytes: 524_288,
        memoryBytes: 134_217_728,
        deadlineSeconds: 30,
    },
    compatibility: {
        serverVersion: "1.5.0",
        development: false,
        runtimeRange: ">=1.4.0 <2.0.0",
        compatible: true,
        warnings: [],
    },
    resolution: {packages: [{id: "acme/shared", version: "1.0.0"}, {id: "northwind/backup-watch", version: "0.4.0"}]},
    blockers: [],
    installable: true,
    requiresConfirmation: true,
    alreadyInstalled: false,
};

export const EXTENSION_INSPECTION_BLOCKED: Schema<"ExtensionInspection"> = {
    ...EXTENSION_INSPECTION,
    blockers: [
        {
            code: "dependency_conflict",
            message: "acme/shared ^2.0.0 conflicts with 1.0.0, which acme/server-status 1.2.0 requires.",
            field: "/dependencies/acme~1shared",
        },
    ],
    installable: false,
};

export const EXTENSION_VALIDATION_OK: Schema<"ExtensionThemeValidation"> = {
    valid: true,
    css: "/* Northwind custom theme */\n"
        + ":root[data-theme=\"dark\"] .runtime-brand-rule {\n    letter-spacing: 0.01em;\n}\n",
    problems: [],
};

export const EXTENSION_VALIDATION_BAD: Schema<"ExtensionThemeValidation"> = {
    valid: false,
    problems: [
        {line: 2, message: "@import is refused because a theme must not fetch remote stylesheets."},
        {line: 5, message: "The URL https://cdn.example.com/font.woff2 is not a file of this package."},
    ],
};

export const EXTENSION_KEYS: readonly Schema<"ExtensionPublisherKey">[] = [
    {
        id: uuid("publisher-key"),
        publisher: "acme",
        fingerprint: "9f2c41d7b3a86e50d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0c1d2e3f4a5b6c7",
        publicKey: "MCowBQYDK2VwAyEAexamplepublickeyexamplepublickeyexamplepublickey",
        label: "Acme release signing key",
        createdAt: "2026-09-14T04:20:00Z",
        revoked: false,
        author: {kind: "user", id: uuid("mira"), name: "Mira Patel"},
    },
    {
        id: uuid("publisher-key-old"),
        publisher: "northwind",
        fingerprint: "3c7e0a91d2b45f66a1b2c3d4e5f60718293a4b5c6d7e8f901a2b3c4d5e6f7081",
        publicKey: "MCowBQYDK2VwAyEAolderkeyolderkeyolderkeyolderkeyolderkeyolderkeyolderkey",
        label: "Northwind studio key (retired)",
        createdAt: "2026-05-02T01:00:00Z",
        revoked: true,
        revokedAt: "2026-11-01T00:00:00Z",
        author: {kind: "user", id: uuid("mira"), name: "Mira Patel"},
    },
];

export const EXTENSION_STATE_DISABLED: Schema<"ExtensionState"> = {
    ...EXTENSION_STATE,
    enabled: false,
    effectiveEnabled: false,
    activeThemeVersionId: undefined,
};
