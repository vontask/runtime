import type {ReactElement} from "react";

const PATHS = {
    overview: "M2.500 3.500h11M2.500 8h7M2.500 12.500h4",
    group: "M2 4h4l1.500 2H14v7H2z",
    application: "M3 3h10v10H3zM3 6h10",
    root: "M8 2.500 13.500 8 8 13.500 2.500 8z",
    loop: "M3 7.500A5 5 0 0 1 12 5M12.500 2v3.500H9M13 8.500A5 5 0 0 1 4 11M3.500 14v-3.500H7",
    draft: "M3 13l.7-3L10.500 3.200l2.300 2.300L6 12.300zM9 4.700 11.300 7",
    deployment: "M8 13V3M4 7l4-4 4 4M3 13.500h10",
    workflow: "M2.500 3.500h4v3h-4zM9.500 3.500h4v3h-4zM2.500 9.500h4v3h-4zM9.500 9.500h4v3h-4zM6.500 5h3M4.500 6.500v3M11.500 6.500v3",
    instance: "M2.500 3h11v4h-11zM2.500 9h11v4h-11zM5 5h.01M5 11h.01",
    agent: "M3 3h10v7H3zM6 13.500h4M8 10v3.500",
    capacity: "M2.500 13.500v-5h3v5zM6.500 13.500v-11h3v11zM10.500 13.500v-8h3v8z",
    secret: "M4 7h8v6H4zM5.500 7V5a2.500 2.500 0 0 1 5 0v2M8 9.500v1.500",
    activity: "M2 8h3l2-5 2.500 10L11.500 8H14",
    settings: "M2 5h6M12 5h2M2 11h2M8 11h6M10 3v4M6 9v4",
    environment: "M8 2 14 5 8 8 2 5zM2 8l6 3 6-3M2 11l6 3 6-3",
    member: "M8 8a2.500 2.500 0 1 0 0-5 2.500 2.500 0 0 0 0 5zM3 13.500c.5-2.500 2.500-3.500 5-3.500s4.500 1 5 3.500",
    token: "M6 10a3 3 0 1 1 2.100-.9L13.500 14M10.500 11l1.500-1.500",
    revision: "M8 2.500v3M8 10.500v3M8 10.500a2.500 2.500 0 1 0 0-5 2.500 2.500 0 0 0 0 5z",
    release: "M8 2 13.500 5v6L8 14l-5.500-3V5zM2.500 5 8 8l5.500-3M8 8v6",
    file: "M4 2h5l3 3v9H4zM9 2v3h3",
    asset: "M2.500 3h11v3h-11zM3.500 6v7h9V6M6.500 8.500h3",
    transfer: "M5 13V3M2 6l3-3 3 3M11 3v10M8 10l3 3 3-3",
    template: "M2.500 2.500h11v11h-11zM2.500 6.500h11M6.500 6.500v7",
    database: "M3 4c0-1 2.200-1.700 5-1.700S13 3 13 4s-2.200 1.700-5 1.700S3 5 3 4zM3 4v8c0 1 2.200 1.700 5 1.700s5-.700 5-1.700V4M3 8c0 1 2.200 1.700 5 1.700S13 9 13 8",
    patch: "M4 2v12M4 5h5a3 3 0 0 1 3 3v1M10 7.500 12 9.500l2-2",
    exclusion: "M8 14A6 6 0 1 0 8 2a6 6 0 0 0 0 12zM4 12 12 4",
    variable: "M5 2.500C2.500 5 2.500 11 5 13.500M11 2.500c2.500 2.500 2.500 8.500 0 11M6 6l4 4M10 6l-4 4",
    workload: "M2.500 4 6 8l-3.500 4M8 12h5.500",
    search: "M7 12A5 5 0 1 0 7 2a5 5 0 0 0 0 10zM10.500 10.500 14 14",
    add: "M8 3v10M3 8h10",
    close: "M4 4l8 8M12 4l-8 8",
    check: "M3 8.500 6.500 12 13 4.500",
    down: "M4 6l4 4 4-4",
    up: "M4 10l4-4 4 4",
    right: "M6 4l4 4-4 4",
    left: "M10 4 6 8l4 4",
    dash: "M3.500 8h9",
    tree: "M3 2.500v9.500h4M3 6.500h4M9 5h4.500v3H9zM9 10.500h4.500v3H9z",
    panel: "M2.500 3h11v10h-11zM6.500 3v10",
    plugin: "M6 2.500v3M10 2.500v3M4 5.500h8v3a4 4 0 0 1-8 0zM8 12.500v2",
    console: "M2.500 3h11v10h-11zM5 6l2 2-2 2M8.500 10.500h2.500",
    folder: "M2 4h4l1.500 2H14v7H2z",
    "folder-open": "M2 12.500V3.500h4l1.500 2h5v2M2 12.500l2-5h10.500l-2 5z",
    "file-data": "M6 2.5C4 2.5 5 7 2.5 8 5 9 4 13.5 6 13.5M10 2.5c2 0 1 4.5 3.5 5.5C11 9 12 13.5 10 13.5",
    "file-settings": "M4 2h5l3 3v9H4zM9 2v3h3M6 8h4M6 11h4",
    "file-text": "M3 3.500h10M3 6.500h10M3 9.500h10M3 12.500h6",
    "file-image": "M2.500 3h11v10h-11zM2.500 11l3-3 2.500 2.500 2-2 3.500 3.500M10.500 5.500h.01",
    more: "M3.500 8h.01M8 8h.01M12.500 8h.01",
    menu: "M2.500 4.500h11M2.500 8h11M2.500 11.500h11",
    start: "M5 3v10l8-5z",
    hold: "M5 3v10M11 3v10",
    stop: "M4 4h8v8H4z",
    "run-hooks": "M9 2 4 9h4l-1 5 5-7H8z",
    restart: "M13 8a5 5 0 1 1-1.500-3.500M13 2v3h-3",
    remove: "M3 4.500h10M6 4.500V3h4v1.500M4.500 4.500 5 13.500h6l.5-9M7 7v4M9 7v4",
    copy: "M5.500 5.500h8v8h-8zM10.500 5.500v-3h-8v8h3",
    revert: "M3 6h6.500a3.500 3.500 0 0 1 0 7H6M5.500 3 2.500 6l3 3",
    light: "M8 11a3 3 0 1 0 0-6 3 3 0 0 0 0 6zM8 1.500v1M8 13.500v1M1.500 8h1M13.500 8h1M3.400 3.400l.7.7M11.900 11.900l.7.7M3.400 12.600l.7-.7M11.900 4.100l.7-.7",
    dark: "M13 9.500A5.500 5.500 0 1 1 6.500 3a4.500 4.500 0 0 0 6.500 6.500z",
    leave: "M9 3H3v10h6M7 8h7M11.500 5.500 14 8l-2.500 2.500",
    reveal: "M1.500 8S4 3.500 8 3.500 14.500 8 14.500 8 12 12.500 8 12.500 1.500 8 1.500 8zM8 10a2 2 0 1 0 0-4 2 2 0 0 0 0 4z",
    lock: "M4 7h8v6H4zM5.500 7V5a2.500 2.500 0 0 1 5 0v2",
    download: "M8 2.500v8M4.500 7 8 10.500 11.500 7M3 13.500h10",
    archive: "M4 2h5l3 3v9H4zM9 2v3h3M7 7h.01M7 9h.01M7 11h2",
    link: "M6.500 9.500l3-3M7 4.500 8.500 3A2.500 2.500 0 0 1 13 7.500L11.500 9M9 11.500 7.500 13A2.500 2.500 0 0 1 3 8.500L4.500 7",
    warning: "M8 2.500 14.500 13.500h-13zM8 6.500v3M8 11.500h.01",
} as const;

export type IconName = keyof typeof PATHS;

interface IconProps {
    readonly name: IconName;
    readonly size?: number;
    readonly className?: string;
}

export function Icon({name, size = 16, className}: IconProps): ReactElement {
    return (
        <svg
            aria-hidden="true"
            viewBox="0 0 16 16"
            width={size}
            height={size}
            fill="none"
            stroke="currentColor"
            strokeWidth="1.4"
            strokeLinecap="square"
            className={`shrink-0 ${className ?? ""}`}
        >
            <path d={PATHS[name]} />
        </svg>
    );
}
