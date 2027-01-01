import {useEffect, useRef, useState} from "react";
import type {ReactElement} from "react";

import type {ExtensionContext, ToastLevel} from "../../../../../sdk/dashboard/src/protocol";
import {MIN_FRAME_HEIGHT} from "../../../../../sdk/dashboard/src/protocol";
import {buttonClass, Spinner} from "@/ui/button";
import {Icon} from "@/ui/icon";
import {useToast} from "@/ui/toast";

import {FrameBridge} from "./frame-bridge";
import type {FrameFailure} from "./frame-bridge";
import type {FrameRequestHandler} from "./frame-request";

export interface PluginFrameProps {
    /** The package entry URL, such as `/extensions/<digest>/dashboard/overview.html`. */
    readonly src: string;
    /** Accessible name for the frame and heading for its failure cards. */
    readonly title: string;
    /** The activation context sent to the frame when the bridge opens. */
    readonly context: ExtensionContext;
    /** Executes validated requests through the activation's request endpoint. */
    readonly request: FrameRequestHandler;
    /** Where the error and degraded cards link, normally the plugin's management page. */
    readonly managementHref: string;
    /** When set, the plugin is degraded and its frame is not loaded. */
    readonly degradedReason?: string | undefined;
    /** Navigates the dashboard. Defaults to assigning `window.location`. */
    readonly onNavigate?: ((path: string) => void) | undefined;
}

type FrameState =
    | {readonly kind: "loading"}
    | {readonly kind: "ready"}
    | {readonly kind: "failed"; readonly detail: string}
    | {readonly kind: "degraded"; readonly detail: string};

const LOADING_HEIGHT = 220;

interface FrameNoticeProps {
    readonly title: string;
    readonly detail: string;
    readonly managementHref: string;
    readonly degraded: boolean;
}

function FrameNotice({title, detail, managementHref, degraded}: FrameNoticeProps): ReactElement {
    const heading: string = degraded ? `${title} is unavailable` : `${title} did not load`;

    return (
        <div
            role="alert"
            data-frame-state={degraded ? "degraded" : "failed"}
            className="flex min-h-55 items-start gap-3 rounded-md border border-rule bg-sheet p-5"
        >
            <span className="mt-0.5 flex size-8 shrink-0 items-center justify-center rounded-sm bg-warn-wash text-warn">
                <Icon name="warning" size={18} />
            </span>
            <div className="min-w-0">
                <p className="font-semibold">{heading}</p>
                <p className="mt-1 max-w-xl text-ink-soft">{detail}</p>
                <a className={`${buttonClass("plain", true)} mt-4`} href={managementHref}>
                    <Icon name="settings" />
                    Manage plugin
                </a>
            </div>
        </div>
    );
}

function FrameLoading({title}: {readonly title: string}): ReactElement {
    return (
        <div className="flex min-h-55 flex-col justify-center gap-4 p-6">
            <div className="flex items-center gap-2 text-ink-soft">
                <Spinner />
                <span role="status">Loading {title}…</span>
            </div>
            <div aria-hidden="true" className="flex max-w-md animate-breathe flex-col gap-2.5">
                <span className="h-2.5 w-3/5 rounded-xs bg-rule" />
                <span className="h-2.5 w-4/5 rounded-xs bg-rule" />
                <span className="h-2.5 w-2/5 rounded-xs bg-rule" />
            </div>
        </div>
    );
}

/**
 * Shows one dashboard part of a plugin inside a sandboxed frame with an opaque origin. The surrounding page keeps
 * its flow through loading, failure and degraded states, and the frame never blocks it.
 */
export function PluginFrame(props: PluginFrameProps): ReactElement {
    const {src, title, context, request, managementHref, degradedReason, onNavigate} = props;
    const announce = useToast();
    const frameRef = useRef<HTMLIFrameElement>(null);
    const requestRef = useRef<FrameRequestHandler>(request);
    const navigateRef = useRef<((path: string) => void) | undefined>(onNavigate);
    const [state, setState] = useState<FrameState>({kind: "loading"});
    const [height, setHeight] = useState<number>(LOADING_HEIGHT);

    useEffect(() => {
        requestRef.current = request;
    }, [request]);

    useEffect(() => {
        navigateRef.current = onNavigate;
    }, [onNavigate]);

    useEffect(() => {
        if (degradedReason !== undefined) {
            return;
        }

        const frame: HTMLIFrameElement | null = frameRef.current;

        if (frame === null) {
            return;
        }

        setState({kind: "loading"});
        setHeight(LOADING_HEIGHT);

        function fail(failure: FrameFailure): void {
            if (failure.code === "ready_timeout") {
                setState({
                    kind: "failed",
                    detail: "The plugin did not answer in time. The rest of the page is unaffected.",
                });
            } else {
                setState({
                    kind: "degraded",
                    detail: "The plugin frame stopped responding. Reload the page to try again.",
                });
            }
        }

        const bridge: FrameBridge = new FrameBridge(frame, {
            context,
            request: (incoming, signal) => requestRef.current(incoming, signal),
            onReady: () => {
                setState({kind: "ready"});
            },
            onResize: (nextHeight: number) => {
                setHeight(previous => previous === nextHeight ? previous : nextHeight);
            },
            onNavigate: (path: string) => {
                const handler = navigateRef.current;

                if (handler !== undefined) {
                    handler(path);
                } else {
                    window.location.assign(path);
                }
            },
            onToast: (level: ToastLevel, text: string) => {
                announce(text, level === "warning" || level === "error");
            },
            onFailure: fail,
        });

        bridge.start(src);

        return () => {
            bridge.close();
        };
    }, [src, context, degradedReason, announce]);

    if (degradedReason !== undefined) {
        return (
            <FrameNotice
                title={title}
                detail={degradedReason}
                managementHref={managementHref}
                degraded
            />
        );
    }

    if (state.kind === "failed" || state.kind === "degraded") {
        return (
            <FrameNotice
                title={title}
                detail={state.detail}
                managementHref={managementHref}
                degraded={state.kind === "degraded"}
            />
        );
    }

    const ready: boolean = state.kind === "ready";

    const panelClass: string = "relative overflow-hidden rounded-md border border-rule bg-sheet "
        + "focus-within:outline focus-within:outline-2 focus-within:outline-offset-2 focus-within:outline-here";

    const frameClass: string = ready
        ? "block h-full w-full border-0"
        : "pointer-events-none absolute inset-0 h-full w-full border-0 opacity-0";

    return (
        <div
            data-frame-state={state.kind}
            className={panelClass}
            style={ready ? {height} : {minHeight: LOADING_HEIGHT}}
        >
            <iframe
                ref={frameRef}
                sandbox="allow-scripts"
                referrerPolicy="no-referrer"
                title={title}
                className={frameClass}
                style={ready ? undefined : {minHeight: MIN_FRAME_HEIGHT}}
                tabIndex={ready ? undefined : -1}
                aria-hidden={ready ? undefined : true}
            />
            {!ready && <FrameLoading title={title} />}
        </div>
    );
}
