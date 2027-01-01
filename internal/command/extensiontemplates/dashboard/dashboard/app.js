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

async function load() {
    summary.textContent = "Loading…";
    try {
        const page = await client.api("listInstances", {
            parameters: {workspaceId: client.context.workspaceId, limit: 10},
        });
        const count = Array.isArray(page?.items) ? page.items.length : 0;
        summary.textContent = `${count} ${count === 1 ? "instance" : "instances"} returned.`;
    } catch (error) {
        if (error instanceof ExtensionError && error.code === "cancelled") {
            return;
        }

        summary.textContent = error instanceof Error ? error.message : "The instances could not be loaded.";
    }
}

refresh.addEventListener("click", load);

await load();
