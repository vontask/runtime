/** Helpers shared by the operations status page. */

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

export function applyTheme(client) {
    const root = document.documentElement;
    const update = theme => {
        root.dataset.theme = theme.mode;
    };

    update(client.theme);
    client.onTheme(update);
}

export function formatTime(value) {
    if (!value) {
        return "Unknown time";
    }

    const parsed = new Date(value);
    if (Number.isNaN(parsed.getTime())) {
        return value;
    }

    return parsed.toLocaleString(undefined, {dateStyle: "medium", timeStyle: "short"});
}
