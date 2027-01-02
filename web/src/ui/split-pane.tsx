import {Dialog as Primitive} from "radix-ui";
import {useState} from "react";
import type {KeyboardEvent, PointerEvent, ReactElement, ReactNode} from "react";

import {usePreference} from "@/app/preference";

import {Button} from "./button";
import type {IconName} from "./icon";

interface PanelLimits {
    readonly initial: number;
    readonly minimum: number;
    readonly maximum: number;
}

export interface PanelState extends PanelLimits {
    readonly width: number;
    readonly open: boolean;
    /** Whether the panel covers the page, which is how a narrow window shows it. */
    readonly drawn: boolean;
    readonly toggle: () => void;
    readonly setWidth: (width: number) => void;
    readonly setDrawn: (drawn: boolean) => void;
}

/** Remembers the width of a side panel and whether it is open. The name has to be unique in the dashboard. */
export function usePanel(name: string, limits: PanelLimits): PanelState {
    const {initial, minimum, maximum} = limits;
    const [stored, storeWidth] = usePreference(`panel.${name}.width`);
    const [hidden, storeHidden] = usePreference(`panel.${name}.hidden`);
    const [drawn, setDrawn] = useState(false);
    const open: boolean = hidden !== "true";

    function clamp(width: number): number {
        return Math.round(Math.min(maximum, Math.max(minimum, width)));
    }

    return {
        ...limits,
        width: clamp(Number(stored ?? initial) || initial),
        open,
        drawn,
        toggle: () => storeHidden(open ? "true" : undefined),
        setWidth: width => storeWidth(String(clamp(width))),
        setDrawn,
    };
}

interface HandleProps {
    readonly label: string;
    readonly panel: PanelState;
    readonly side?: "left" | "right";
}

const STEP = 16;

/** The line between two areas. It can be dragged or moved with the arrow keys, and a double click resets it. */
export function ResizeHandle({label, panel, side = "left"}: HandleProps): ReactElement {
    const {width, initial, minimum, maximum, setWidth} = panel;
    const direction: number = side === "left" ? 1 : -1;

    function drag(event: PointerEvent<HTMLDivElement>): void {
        if (event.button !== 0) {
            return;
        }

        const handle: HTMLDivElement = event.currentTarget;
        const start: number = event.clientX;

        handle.setPointerCapture(event.pointerId);

        function move(moved: globalThis.PointerEvent): void {
            setWidth(width + (moved.clientX - start) * direction);
        }

        function finish(): void {
            handle.removeEventListener("pointermove", move);
            handle.removeEventListener("pointerup", finish);
            handle.removeEventListener("pointercancel", finish);
        }

        handle.addEventListener("pointermove", move);
        handle.addEventListener("pointerup", finish);
        handle.addEventListener("pointercancel", finish);
    }

    function press(event: KeyboardEvent): void {
        const widths: Readonly<Record<string, number>> = {
            ArrowLeft: width - STEP * direction,
            ArrowRight: width + STEP * direction,
            Home: minimum,
            End: maximum,
        };

        const next: number | undefined = widths[event.key];

        if (next !== undefined) {
            event.preventDefault();

            setWidth(next);
        }
    }

    return (
        <div
            role="separator"
            tabIndex={0}
            aria-label={label}
            aria-orientation="vertical"
            aria-valuenow={width}
            aria-valuemin={minimum}
            aria-valuemax={maximum}
            onPointerDown={drag}
            onKeyDown={press}
            onDoubleClick={() => setWidth(initial)}
            className="group/handle relative z-10 -mx-[3px] w-[7px] shrink-0 cursor-col-resize touch-none outline-none"
        >
            <span className="absolute inset-y-0 left-[3px] w-px bg-rule transition-colors group-hover/handle:bg-azure group-focus-visible/handle:w-0.5 group-focus-visible/handle:bg-azure group-active/handle:bg-azure" />
        </div>
    );
}

interface ToggleProps {
    /** Completes "Show" and "Hide", such as "applications". */
    readonly label: string;
    readonly panel: PanelState;
    readonly icon?: IconName;
}

/** Shows or hides a panel. In a narrow window it opens the panel over the page instead. */
export function PanelToggle({label, panel, icon = "panel"}: ToggleProps): ReactElement {
    return (
        <>
            <Button
                small
                tone="quiet"
                icon={icon}
                aria-label={`${panel.open ? "Hide" : "Show"} ${label}`}
                onClick={panel.toggle}
                className="max-md:hidden"
            />
            <Button
                small
                tone="quiet"
                icon={icon}
                aria-label={`Show ${label}`}
                onClick={() => panel.setDrawn(true)}
                className="md:hidden"
            />
        </>
    );
}

interface SplitProps {
    readonly label: string;
    readonly panel: PanelState;
    readonly pane: ReactNode;
    readonly side?: "left" | "right";
    readonly children: ReactNode;
}

/** A side panel beside the main content. Both fill the height and scroll by themselves. */
export function SplitPane({label, panel, pane, side = "left", children}: SplitProps): ReactElement {
    const {open, width, drawn, setDrawn} = panel;

    const beside: ReactElement | null = open
        ? (
            <section
                aria-label={label}
                className="hidden min-h-0 shrink-0 flex-col overflow-hidden bg-ground md:flex"
                style={{width: `${width}px`}}
            >
                {pane}
            </section>
        )
        : null;

    const handle: ReactElement | null = open
        ? (
            <div className="hidden md:flex">
                <ResizeHandle label={`Resize ${label.toLowerCase()}`} panel={panel} side={side} />
            </div>
        )
        : null;

    return (
        <div className="flex min-h-0 min-w-0 flex-1">
            {side === "left" && <>{beside}{handle}</>}
            <div className="flex min-h-0 min-w-0 flex-1 flex-col">{children}</div>
            {side === "right" && <>{handle}{beside}</>}
            <SideDrawer label={label} open={drawn} side={side} onChange={setDrawn}>{pane}</SideDrawer>
        </div>
    );
}

interface DrawerProps {
    readonly label: string;
    readonly open: boolean;
    readonly side?: "left" | "right";
    readonly trigger?: ReactElement;
    readonly children: ReactNode;
    readonly onChange: (open: boolean) => void;
}

/** A panel over the page, for windows that are too narrow to show it beside the content. */
export function SideDrawer({label, open, side = "left", trigger, children, onChange}: DrawerProps): ReactElement {
    return (
        <Primitive.Root open={open} onOpenChange={onChange}>
            {trigger !== undefined && <Primitive.Trigger asChild>{trigger}</Primitive.Trigger>}
            <Primitive.Portal>
                <Primitive.Overlay className="fixed inset-0 z-40 bg-veil" />
                <Primitive.Content
                    aria-describedby={undefined}
                    className={`fixed inset-y-0 z-50 flex flex-col bg-ground shadow-float outline-none ${side === "left" ? "left-0 w-[min(20rem,88vw)] data-[state=open]:animate-slide" : "right-0 w-full data-[state=open]:animate-rise sm:w-[28rem]"}`}
                >
                    <Primitive.Title className="sr-only">{label}</Primitive.Title>
                    {children}
                </Primitive.Content>
            </Primitive.Portal>
        </Primitive.Root>
    );
}
