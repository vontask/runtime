import type {ReactElement} from "react";

export function Mark({size = 26}: {readonly size?: number}): ReactElement {
    return (
        <svg aria-hidden="true" viewBox="0 0 32 32" width={size} height={size} fill="currentColor" className="shrink-0">
            <path d="M12 5h16l-3 5H9z" className="fill-mark" />
            <path d="M8 13.500h16l-3 5H5z" />
            <path d="M4 22h16l-3 5H1z" />
        </svg>
    );
}
