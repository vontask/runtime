import {applyDefaultStyles, connect} from "./runtime-extension.js";
import {appendNote, applyTheme, decodeBackendResponse, scopeFor} from "./notes-api.js";

const client = await connect();
applyDefaultStyles();
applyTheme(client);

const scope = scopeFor(client.context);
const addButton = document.querySelector("#add-note");
const status = document.querySelector("#status");
const list = document.querySelector("#notes");
const titleInput = document.querySelector("#title");
const bodyInput = document.querySelector("#body");
const severityInput = document.querySelector("#severity");
const scopeName = document.querySelector("#scope-name");

scopeName.textContent = `${scope.kind} · ${scope.name}`;

function query() {
    return `scopeKind=${encodeURIComponent(scope.kind)}&scopeId=${encodeURIComponent(scope.id)}`;
}

async function load() {
    const result = await client.backend(`GET /notes?${query()}`);
    const page = decodeBackendResponse(result);

    list.replaceChildren();
    if ((page?.items ?? []).length === 0) {
        const empty = document.createElement("p");
        empty.className = "empty";
        empty.textContent = "No maintenance notes for this scope yet.";
        list.append(empty);
        return;
    }

    for (const note of page.items) {
        appendNote(list, note, async (target, button) => {
            button.disabled = true;
            try {
                await client.backend(`DELETE /notes/${encodeURIComponent(target.id)}`);
                status.textContent = "Note deleted.";
                await load();
            } catch (error) {
                button.disabled = false;
                status.textContent = error instanceof Error ? error.message : "The note could not be deleted.";
            }
        });
    }
}

addButton.addEventListener("click", async () => {
    const title = titleInput.value.trim();
    const body = bodyInput.value.trim();

    if (title.length === 0 || body.length === 0) {
        status.textContent = "Title and note are required.";
        return;
    }

    try {
        await client.backend("POST /notes", {
            params: {
                scopeKind: scope.kind,
                scopeId: scope.id,
                title,
                body,
                severity: severityInput.value,
            },
        });
        titleInput.value = "";
        bodyInput.value = "";
        severityInput.value = "info";
        status.textContent = "Note added.";
        await load();
    } catch (error) {
        status.textContent = error instanceof Error ? error.message : "The note could not be saved.";
    }
});

await load();
status.textContent = `${scope.kind} notes for ${scope.name}`;
