import {applyDefaultStyles, connect, ExtensionError} from "./runtime-extension.js";
import {appendNote, applyTheme, decodeBackendResponse} from "./notes-api.js";

const client = await connect();
applyDefaultStyles();
applyTheme(client);

const workspaceId = client.context.workspaceId;
const addButton = document.querySelector("#add-note");
const status = document.querySelector("#status");
const list = document.querySelector("#notes");
const titleInput = document.querySelector("#title");
const bodyInput = document.querySelector("#body");
const severityInput = document.querySelector("#severity");
const scopeKindInput = document.querySelector("#scope-kind");
const scopeIdInput = document.querySelector("#scope-id");
const filterInput = document.querySelector("#filter-severity");
const instanceOptions = document.querySelector("#instance-options");
const refreshButton = document.querySelector("#refresh");
const workspaceName = document.querySelector("#workspace-name");

workspaceName.textContent = `Notes for ${client.context.scope.name}. Scope identifier is the workspace for whole-workspace notes, or the group, application or instance name.`;

if (client.context.scope.kind === "workspace") {
    scopeIdInput.value = client.context.scope.id;
}

function setStatus(message) {
    status.textContent = message;
}

async function loadInstances() {
    try {
        const result = await client.backend("GET /instances");
        const page = decodeBackendResponse(result);
        for (const item of page?.items ?? []) {
            const option = document.createElement("option");
            option.value = item.id;
            option.label = item.name;
            instanceOptions.append(option);
        }
    } catch (error) {
        if (!(error instanceof ExtensionError && error.code === "cancelled")) {
            setStatus("Instance suggestions are unavailable.");
        }
    }
}

async function loadNotes() {
    const severity = filterInput.value;
    const query = severity.length > 0 ? `?severity=${encodeURIComponent(severity)}` : "";
    const result = await client.backend(`GET /notes${query}`);
    const page = decodeBackendResponse(result);

    list.replaceChildren();
    if ((page?.items ?? []).length === 0) {
        const empty = document.createElement("p");
        empty.className = "empty";
        empty.textContent = "No maintenance notes match this view.";
        list.append(empty);
        return;
    }

    for (const note of page.items) {
        appendNote(list, note, async (target, button) => {
            button.disabled = true;
            try {
                await client.backend(`DELETE /notes/${encodeURIComponent(target.id)}`);
                setStatus("Note deleted.");
                await loadNotes();
            } catch (error) {
                button.disabled = false;
                setStatus(error instanceof Error ? error.message : "The note could not be deleted.");
            }
        });
    }
}

function clearFields() {
    titleInput.value = "";
    bodyInput.value = "";
    severityInput.value = "info";
    if (client.context.scope.kind === "workspace") {
        scopeIdInput.value = client.context.scope.id;
    }
}

addButton.addEventListener("click", async () => {
    const payload = {
        title: titleInput.value.trim(),
        body: bodyInput.value.trim(),
        severity: severityInput.value,
        scopeKind: scopeKindInput.value,
        scopeId: scopeIdInput.value.trim(),
    };

    if (payload.title.length === 0 || payload.body.length === 0 || payload.scopeId.length === 0) {
        setStatus("Title, note and scope identifier are required.");
        return;
    }

    try {
        await client.backend("POST /notes", {params: payload});
        clearFields();
        setStatus("Note added.");
        await loadNotes();
    } catch (error) {
        setStatus(error instanceof Error ? error.message : "The note could not be saved.");
    }
});

filterInput.addEventListener("change", () => {
    loadNotes().catch(error => setStatus(error instanceof Error ? error.message : "Notes could not be loaded."));
});

refreshButton.addEventListener("click", () => {
    loadNotes().catch(error => setStatus(error instanceof Error ? error.message : "Notes could not be loaded."));
});

document.addEventListener("visibilitychange", () => {
    if (document.visibilityState === "visible") {
        loadNotes().catch(() => {});
    }
});

await Promise.all([loadNotes(), loadInstances()]);
setStatus(`Signed in as ${client.context.locale} workspace ${workspaceId}.`);
