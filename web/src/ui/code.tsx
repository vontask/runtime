import {lazy, Suspense} from "react";
import type {ReactElement} from "react";

import type {EditorProps} from "./code-view";
import "./code.css";

export type {CodeHandle, EditorProps, PositionStore} from "./code-view";

const CodeEditor = lazy(() => import("./code-view"));

export function CodeView(props: EditorProps): ReactElement {
    const {value, fill = false, onChange} = props;
    const writable: boolean = onChange !== undefined;

    const frame: string = writable
        ? "inset-ring inset-ring-edge focus-within:inset-ring-2 focus-within:inset-ring-here [&_.cm-content]:min-h-56"
        : "inset-ring inset-ring-rule";

    // The inset ring would lie beneath the editor's own background, so the editor leaves room for it.
    return (
        <div
            data-code-pane=""
            className={`code-pane overflow-hidden ${fill ? "h-full" : `rounded-sm p-0.5 [&_.cm-editor]:max-h-[68dvh] ${frame}`}`}
        >
            <Suspense
                fallback={(
                    <pre className={`overflow-auto p-3 font-mono text-code whitespace-pre-wrap ${fill ? "h-full" : "max-h-[68dvh]"}`}>
                        {value}
                    </pre>
                )}
            >
                <CodeEditor {...props} />
            </Suspense>
        </div>
    );
}
