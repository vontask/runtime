import {lazy, Suspense} from "react";
import type {ComponentProps, ReactElement} from "react";

const CodeEditor = lazy(() => import("./code-view"));

export function CodeView(props: ComponentProps<typeof CodeEditor>): ReactElement {
    const writable: boolean = props.onChange !== undefined;

    return (
        <div
            className={`max-h-[68dvh] overflow-auto rounded-sm ${writable ? "bg-raised inset-ring inset-ring-edge focus-within:inset-ring-2 focus-within:inset-ring-here [&_.cm-content]:min-h-56" : "bg-sunk"}`}
        >
            <Suspense fallback={<pre className="p-3 font-mono text-code whitespace-pre-wrap text-ink-soft">{props.value}</pre>}>
                <CodeEditor {...props} />
            </Suspense>
        </div>
    );
}
