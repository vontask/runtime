import {act, render, screen} from "@testing-library/react";
import {afterEach, describe, expect, it, vi} from "vitest";

import {PluginFrame} from "@/features/extensions/frame/plugin-frame";
import type {FrameRequestHandler} from "@/features/extensions/frame/frame-request";
import {ToastProvider} from "@/ui/toast";
import type {ExtensionContext} from "../../../sdk/dashboard/src/protocol";

const context: ExtensionContext = {
    workspaceId: "workspace-1",
    scope: {kind: "instance", id: "instance-1", name: "Survival"},
    instance: {id: "instance-1", name: "Survival"},
    activationId: "activation-1",
    packageId: "acme/server-status",
    version: "1.0.0",
    permissions: ["instance.read"],
    locale: "en-AU",
};

const request: FrameRequestHandler = () => Promise.resolve({ok: true, result: null});

function renderFrame(overrides: {readonly degradedReason?: string} = {}): void {
    render(
        <ToastProvider>
            <PluginFrame
                src="https://runtime.example/extensions/abc/index.html"
                title="Server status"
                context={context}
                request={request}
                managementHref="/settings/extensions"
                degradedReason={overrides.degradedReason}
            />
        </ToastProvider>,
    );
}

afterEach(() => {
    vi.useRealTimers();
    document.documentElement.removeAttribute("data-theme");
    document.documentElement.removeAttribute("style");
});

describe("the sandboxed plugin frame", () => {
    it("renders a locked-down iframe with a title and a loading state", () => {
        renderFrame();

        const frame = screen.getByTitle("Server status");

        expect(frame.tagName).toBe("IFRAME");
        expect(frame.getAttribute("sandbox")).toBe("allow-scripts");
        expect(frame.hasAttribute("allow")).toBe(false);
        expect(frame.getAttribute("referrerpolicy")).toBe("no-referrer");
        expect(frame.getAttribute("src")).toBe("https://runtime.example/extensions/abc/index.html");
        expect(screen.getByRole("status")).toHaveTextContent("Loading Server status");
    });

    it("replaces a frame that misses the ready deadline with an error card linking to management", async () => {
        vi.useFakeTimers();
        renderFrame();

        await act(async () => {
            await vi.advanceTimersByTimeAsync(5_000);
        });

        const alert = screen.getByRole("alert");

        expect(alert).toHaveTextContent("Server status did not load");
        expect(screen.getByRole("link", {name: "Manage plugin"}).getAttribute("href")).toBe("/settings/extensions");
        expect(screen.queryByTitle("Server status")).toBeNull();
    });

    it("shows the degraded card with the management link instead of loading a frame", () => {
        renderFrame({degradedReason: "The plugin backend opened its failure circuit."});

        expect(screen.getByRole("alert")).toHaveTextContent("Server status is unavailable");
        expect(screen.getByRole("alert")).toHaveTextContent("failure circuit");
        expect(screen.getByRole("link", {name: "Manage plugin"}).getAttribute("href")).toBe("/settings/extensions");
        expect(screen.queryByTitle("Server status")).toBeNull();
    });
});
