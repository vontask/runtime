/** Shared helpers for the maintenance-notes dashboard parts. */

export function decodeBackendResponse(response) {
    if (response === null || typeof response !== "object") {
        throw new Error("The backend returned an unexpected response.");
    }

    let text = "";
    if (typeof response.body === "string" && response.body.length > 0) {
        const binary = atob(response.body);
        const bytes = Uint8Array.from(binary, symbol => symbol.charCodeAt(0));
        text = new TextDecoder().decode(bytes);
    }

    let data = null;
    if (text.length > 0) {
        try {
            data = JSON.parse(text);
        } catch {
            throw new Error("The backend returned a response that is not JSON.");
        }
    }

    const status = Number(response.status ?? 0);
    if (status < 200 || status >= 300) {
        throw new Error(data?.message ?? `The backend answered with status ${status}.`);
    }

    return data;
}

export function scopeFor(context, fallback = "workspace") {
    if (context.instance !== undefined) {
        return {kind: "instance", id: context.instance.id, name: context.instance.name};
    }

    const kind = context.scope?.kind ?? fallback;
    return {kind, id: context.scope.id, name: context.scope.name};
}

export function applyTheme(client) {
    const root = document.documentElement;
    const update = theme => {
        root.dataset.theme = theme.mode;
    };

    update(client.theme);
    client.onTheme(update);
}

export function formatDate(value) {
    if (!value) {
        return "";
    }

    const parsed = new Date(value);
    if (Number.isNaN(parsed.getTime())) {
        return value;
    }

    return parsed.toLocaleString(undefined, {dateStyle: "medium", timeStyle: "short"});
}

export function severityLabel(value) {
    switch (value) {
        case "critical":
            return "Critical";
        case "warn":
            return "Warning";
        default:
            return "Info";
    }
}

export function appendNote(container, note, onDelete) {
    const article = document.createElement("article");
    article.className = `note note-${note.severity}`;

    const header = document.createElement("header");
    const title = document.createElement("h3");
    title.textContent = note.title;

    const badge = document.createElement("span");
    badge.className = `badge badge-${note.severity}`;
    badge.textContent = severityLabel(note.severity);

    header.append(title, badge);

    const body = document.createElement("p");
    body.textContent = note.body;

    const meta = document.createElement("footer");
    meta.textContent = `${note.author || "Unknown"} · ${formatDate(note.updatedAt)}`;

    if (onDelete) {
        const remove = document.createElement("button");
        remove.type = "button";
        remove.className = "note-delete";
        remove.textContent = "Delete";
        remove.setAttribute("aria-label", `Delete note ${note.title}`);
        remove.addEventListener("click", () => onDelete(note, remove));
        meta.append(" ", remove);
    }

    article.append(header, body, meta);

    container.append(article);
}
