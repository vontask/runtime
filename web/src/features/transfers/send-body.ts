import {ApiError, readFailure} from "@/api/client";

interface BodyRequest {
    readonly address: string;
    readonly body: Blob;
    readonly headers?: Readonly<Record<string, string>>;
    readonly report: (done: number) => void;
    readonly signal: AbortSignal;
}

function readBody(text: string): unknown {
    try {
        return JSON.parse(text);
    } catch {
        return undefined;
    }
}

/** Uses `XMLHttpRequest`, because `fetch` does not report how much of a body has been sent. */
export function sendBody<Result>({address, body, headers = {}, report, signal}: BodyRequest): Promise<Result> {
    return new Promise((resolve, reject) => {
        const request = new XMLHttpRequest();

        function cancel(): void {
            request.abort();
        }

        request.open("PUT", address);
        request.setRequestHeader("Content-Type", "application/octet-stream");

        for (const [name, value] of Object.entries(headers)) {
            request.setRequestHeader(name, value);
        }

        request.upload.onprogress = event => report(event.loaded);

        request.onload = () => {
            const answer: unknown = readBody(request.responseText);

            if (request.status === 200) {
                resolve(answer as Result);
            } else {
                reject(readFailure(answer, request.status));
            }
        };

        request.onerror = () => reject(new ApiError("unreachable", "The upload was interrupted.", 0));
        request.onabort = () => reject(signal.reason as Error);
        request.onloadend = () => signal.removeEventListener("abort", cancel);

        signal.throwIfAborted();
        signal.addEventListener("abort", cancel, {once: true});

        request.send(body);
    });
}
