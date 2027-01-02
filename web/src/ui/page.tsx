import {createContext, Fragment, use, useState} from "react";
import type {ReactElement, ReactNode} from "react";
import {createPortal} from "react-dom";

import {useBranding} from "@/features/branding/branding";

/** The end of the breadcrumbs in the top bar, which the shell provides and a detail page fills. */
export const CrumbSlot = createContext<HTMLElement | null>(null);

interface CrumbProps {
    readonly title: string;
    /** Links to what lies between the section and the page. */
    readonly crumbs: readonly ReactNode[];
}

/** Completes the breadcrumbs of a detail page, for the few pages that do not use `Page`. */
export function Crumbs({title, crumbs}: CrumbProps): ReactElement | null {
    const slot: HTMLElement | null = use(CrumbSlot);

    if (slot === null) {
        return null;
    }

    return createPortal(
        <>
            {crumbs.map((crumb, index) => (
                <Fragment key={index}>
                    <span aria-hidden="true" className="text-edge max-sm:hidden">/</span>
                    <span className="min-w-0 truncate text-ink-soft max-sm:hidden">{crumb}</span>
                </Fragment>
            ))}
            <span aria-hidden="true" className="text-edge max-sm:hidden">/</span>
            <span data-page-crumb aria-current="page" className="min-w-0 truncate font-medium">{title}</span>
        </>,
        slot,
    );
}

const ActionSlot = createContext<HTMLElement | null>(null);

/** Puts the actions of a panel beside the title of its page, for panels that something else wraps in a `Page`. */
export function PageActions({children}: {readonly children: ReactNode}): ReactElement | null {
    const slot: HTMLElement | null = use(ActionSlot);

    return slot === null ? null : createPortal(children, slot);
}

const SummarySlot = createContext<HTMLElement | null>(null);

/** Puts what sums up a panel under the title of its page, for panels that something else wraps in a `Page`. */
export function PageSummary({children}: {readonly children: ReactNode}): ReactElement | null {
    const slot: HTMLElement | null = use(SummarySlot);

    return slot === null ? null : createPortal(children, slot);
}

interface PageProps {
    readonly title: string;
    /** Sits above the title, usually the ancestors of what is being viewed. */
    readonly trail?: ReactNode;
    /** Makes this a detail page: the title ends the breadcrumbs in the top bar, after these links. */
    readonly crumbs?: readonly ReactNode[];
    readonly summary?: ReactNode;
    readonly actions?: ReactNode;
    readonly tabs?: ReactNode;
    /** Fits the page into the window, for content that scrolls by itself. */
    readonly fill?: boolean;
    /** Leaves only the tabs above the content in a narrow window, whose top bar already names the page. */
    readonly brief?: boolean;
    readonly children: ReactNode;
}

export function Page(props: PageProps): ReactElement {
    const {title, trail, crumbs, summary, actions, tabs, fill = false, brief = false, children} = props;
    const {applicationName} = useBranding();
    const [slot, setActionSlot] = useState<HTMLElement | null>(null);
    const [summarySlot, setSummarySlot] = useState<HTMLElement | null>(null);
    const inset: string = brief ? "pt-4 max-md:pt-1" : "pt-4";
    const shown: string = brief ? "max-md:hidden" : "";

    return (
        <div className={`px-4 sm:px-6 ${inset} ${fill ? "flex h-full min-h-120 flex-col pb-4 max-md:min-h-148" : "pb-16"}`}>
            <title>{`${title} · ${applicationName}`}</title>
            {(crumbs !== undefined || trail !== undefined) && <Crumbs title={title} crumbs={crumbs ?? []} />}
            <header>
                {trail !== undefined && <div className="mb-1 text-ink-mute">{trail}</div>}
                <div className="flex flex-wrap items-start justify-between gap-x-6 gap-y-3">
                    <div className="min-w-0">
                        <h1
                            className={`text-name font-semibold tracking-[-0.01em] break-words ${brief ? "max-md:sr-only" : ""}`}
                        >
                            {title}
                        </h1>
                        <div
                            ref={setSummarySlot}
                            className={`mt-0.5 max-w-3xl text-pretty text-ink-soft empty:hidden ${shown}`}
                        >
                            {summary}
                        </div>
                    </div>
                    <div
                        ref={setActionSlot}
                        className={`flex flex-wrap gap-2 empty:hidden ${shown}`}
                    >
                        {actions}
                    </div>
                </div>
                {tabs}
            </header>
            <div className={`${brief ? "mt-4 max-md:mt-2" : "mt-4"} ${fill ? "flex min-h-0 flex-1 flex-col" : ""}`}>
                <SummarySlot value={summarySlot}>
                    <ActionSlot value={slot}>{children}</ActionSlot>
                </SummarySlot>
            </div>
        </div>
    );
}

interface SectionProps {
    readonly title: string;
    readonly note?: ReactNode;
    readonly actions?: ReactNode;
    readonly children: ReactNode;
}

export function Section({title, note, actions, children}: SectionProps): ReactElement {
    return (
        <section className="mt-7 first:mt-0">
            <div className="mb-1.5 flex flex-wrap items-end justify-between gap-3">
                <div>
                    <h2 className="text-lead font-semibold">{title}</h2>
                    {note !== undefined && <p className="max-w-2xl text-pretty text-ink-mute">{note}</p>}
                </div>
                {actions !== undefined && <div className="flex gap-2">{actions}</div>}
            </div>
            {children}
        </section>
    );
}
