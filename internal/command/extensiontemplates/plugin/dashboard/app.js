import {applyDefaultStyles, connect, ExtensionError} from "./runtime-extension.js";

const client = await connect();
applyDefaultStyles();

const root = document.documentElement;
root.dataset.theme = client.theme.mode;
client.onTheme(theme => {
    root.dataset.theme = theme.mode;
});

const scope = document.querySelector("#scope");
const summary = document.querySelector("#summary");
const refresh = document.querySelector("#refresh");

scope.textContent = `${client.context.scope.kind} · ${client.context.scope.name}`;

function decodeBody(response) {
    if (typeof response?.body !== "string" || response.body.length === 0) {
        return {};
    }

    const binary = atob(response.body);
    const bytes = Uint8Array.from(binary, symbol => symbol.charCodeAt(0));
    return JSON.parse(new TextDecoder().decode(bytes));
}

async function load() {
    summary.textContent = "Checking…";
    try {
        const response = await client.backend("GET /health");
        const body = decodeBody(response);
        summary.textContent = `Backend status: ${body.status ?? "unknown"}.`;
    } catch (error) {
        if (error instanceof ExtensionError && error.code === "cancelled") {
            return;
        }

        summary.textContent = error instanceof Error ? error.message : "The backend could not be reached.";
    }
}

refresh.addEventListener("click", load);

await load();
