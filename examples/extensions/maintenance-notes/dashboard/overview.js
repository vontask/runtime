import {applyDefaultStyles, connect} from "./runtime-extension.js";
import {applyTheme, decodeBackendResponse, formatDate, scopeFor} from "./notes-api.js";

const client = await connect();
applyDefaultStyles();
applyTheme(client);

const scope = scopeFor(client.context);
const stats = document.querySelector("#stats");
const latest = document.querySelector("#latest");
const status = document.querySelector("#status");
const scopeLabel = document.querySelector("#scope-label");
const refreshButton = document.querySelector("#refresh");
const openButton = document.querySelector("#open");

scopeLabel.textContent = `${scope.kind} · ${scope.name}`;

function renderRow(label, value) {
    const term = document.createElement("dt");
    term.textContent = label;
    const detail = document.createElement("dd");
    detail.textContent = String(value);
    const group = document.createElement("div");
    group.append(term, detail);
    stats.append(group);
}

async function load() {
    const query = `?scopeKind=${encodeURIComponent(scope.kind)}&scopeId=${encodeURIComponent(scope.id)}`;
    const result = await client.backend(`GET /summary${query}`);
    const summary = decodeBackendResponse(result);

    stats.replaceChildren();
    renderRow("Total", summary?.total ?? 0);
    renderRow("Info", summary?.bySeverity?.info ?? 0);
    renderRow("Warnings", summary?.bySeverity?.warn ?? 0);
    renderRow("Critical", summary?.bySeverity?.critical ?? 0);

    if (summary?.latest) {
        latest.textContent = `Latest: ${summary.latest.title} · ${summary.latest.severity} · ${formatDate(summary.latest.updatedAt)}`;
    } else {
        latest.textContent = "No notes recorded for this scope yet.";
    }
}

refreshButton.addEventListener("click", () => {
    status.textContent = "";
    load().catch(error => {
        status.textContent = error instanceof Error ? error.message : "The summary could not be loaded.";
    });
});

openButton.addEventListener("click", () => {
    try {
        client.navigate("/instances");
    } catch (error) {
        status.textContent = error instanceof Error ? error.message : "Navigation was refused.";
    }
});

await load();
