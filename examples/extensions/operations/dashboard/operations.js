import {applyDefaultStyles, connect, ExtensionError} from "./runtime-extension.js";
import {applyTheme, decodeBackendResponse, formatTime} from "./bridge.js";

const client = await connect();
applyDefaultStyles();
applyTheme(client);

const cards = document.querySelector("#cards");
const events = document.querySelector("#events");
const status = document.querySelector("#status");
const scopeLabel = document.querySelector("#scope-label");
const statusURL = document.querySelector("#status-url");
const tokenState = document.querySelector("#token-state");
const lastCheck = document.querySelector("#last-check");
const runCheckButton = document.querySelector("#run-check");
const acknowledgeButton = document.querySelector("#acknowledge");
const openInstancesButton = document.querySelector("#open-instances");

scopeLabel.textContent = `${client.context.scope.kind} · ${client.context.scope.name}`;

function renderCard(label, value, tone) {
    const card = document.createElement("div");
    card.className = `card${tone ? ` card-${tone}` : ""}`;
    const term = document.createElement("dt");
    term.textContent = label;
    const detail = document.createElement("dd");
    detail.textContent = String(value);
    card.append(term, detail);
    cards.append(card);
}

function renderEvents(items) {
    events.replaceChildren();
    if (items.length === 0) {
        const empty = document.createElement("li");
        empty.className = "empty";
        empty.textContent = "No workspace events have been delivered to this activation yet.";
        events.append(empty);
        return;
    }

    for (const item of items) {
        const entry = document.createElement("li");
        entry.className = `event${item.alert ? " event-alert" : ""}`;

        const pill = document.createElement("span");
        pill.className = "pill";
        pill.textContent = item.type;

        const detail = document.createElement("span");
        detail.textContent = [item.state, item.resource].filter(Boolean).join(" · ") || "No state reported";

        const when = document.createElement("time");
        when.dateTime = item.at ?? "";
        when.textContent = formatTime(item.at);

        entry.append(pill, detail, when);
        events.append(entry);
    }
}

async function load() {
    const [statusResult, configResult] = await Promise.all([
        client.backend("GET /status"),
        client.backend("GET /config"),
    ]);

    const view = decodeBackendResponse(statusResult);
    const config = decodeBackendResponse(configResult);

    cards.replaceChildren();
    renderCard("Checks", view.counters.checks);
    renderCard("Failed checks", view.counters.failedChecks, view.counters.failedChecks > 0 ? "failed" : "ok");
    renderCard("Events seen", view.counters.events);
    renderCard("Open alerts", view.counters.alerts, view.counters.alerts > 0 ? "alert" : "ok");

    statusURL.textContent = config.statusURL;
    tokenState.textContent = config.apiTokenConfigured ? "Configured for this activation" : "Not set yet";
    if (view.lastCheck) {
        lastCheck.textContent = `${view.lastCheck.summary} · ${formatTime(view.lastCheck.at)}`;
    } else {
        lastCheck.textContent = "No check has run yet. The schedule runs every 15 minutes.";
    }

    renderEvents(view.events ?? []);
}

function report(error, fallback) {
    if (error instanceof ExtensionError && error.code === "cancelled") {
        return;
    }

    status.textContent = error instanceof Error ? error.message : fallback;
}

runCheckButton.addEventListener("click", async () => {
    runCheckButton.disabled = true;
    status.textContent = "Checking…";
    try {
        const result = await client.backend("POST /check");
        const record = decodeBackendResponse(result);
        status.textContent = `Check ${record.check} succeeded: ${record.summary}`;
        client.toast("success", "The status endpoint answered successfully.");
        await load();
    } catch (error) {
        report(error, "The status check failed.");
        await load().catch(() => {});
    } finally {
        runCheckButton.disabled = false;
    }
});

acknowledgeButton.addEventListener("click", async () => {
    acknowledgeButton.disabled = true;
    try {
        await client.backend("POST /acknowledge");
        status.textContent = "Alerts acknowledged.";
        await load();
    } catch (error) {
        report(error, "Alerts could not be acknowledged.");
    } finally {
        acknowledgeButton.disabled = false;
    }
});

openInstancesButton.addEventListener("click", () => {
    try {
        client.navigate("/instances");
    } catch (error) {
        report(error, "Navigation was refused.");
    }
});

await load();
status.textContent = `Connected as ${client.context.packageId} ${client.context.version}`;
