import {lazy, Suspense, useRef} from "react";
import type {PointerEvent, ReactElement, ReactNode} from "react";

import {CodeMenu} from "./code-menu";
import type {CodeHandle, EditorProps} from "./code-view";
import "./code.css";

export type {CodeHandle, EditorProps, PositionStore} from "./code-view";

const CodeEditor = lazy(() => import("./code-view"));

interface ViewProps extends Omit<EditorProps, "onReady"> {
    /** What can be done to the file, for the context menu below the commands of the editor. */
    readonly items?: ReactNode;
}

/** The menu would otherwise open while a finger selects text. */
function leaveTouch(event: PointerEvent): void {
    if (event.pointerType === "touch") {
        event.stopPropagation();
    }
}

export function CodeView({items, ...props}: ViewProps): ReactElement {
    const {value, fill = false, onChange} = props;
    const editor = useRef<CodeHandle>(undefined);
    const writable: boolean = onChange !== undefined;

    const frame: string = writable
        ? "inset-ring inset-ring-edge focus-within:inset-ring-2 focus-within:inset-ring-here [&_.cm-content]:min-h-56"
        : "inset-ring inset-ring-rule";

    // The inset ring would lie beneath the editor's own background, so the editor leaves room for it.
    return (
        <CodeMenu editor={editor} writable={writable} items={items}>
            <div
                data-code-pane=""
                className={`code-pane overflow-hidden ${fill ? "h-full" : `rounded-sm p-0.5 [&_.cm-editor]:max-h-[68dvh] ${frame}`}`}
            >
                <div className={`[-webkit-touch-callout:default] ${fill ? "h-full" : ""}`} onPointerDown={leaveTouch}>
                    <Suspense
                        fallback={(
                            <pre className={`overflow-auto p-3 font-mono text-code whitespace-pre-wrap ${fill ? "h-full" : "max-h-[68dvh]"}`}>
                                {value}
                            </pre>
                        )}
                    >
                        <CodeEditor
                            {...props}
                            onReady={handle => {
                                editor.current = handle;
                            }}
                        />
                    </Suspense>
                </div>
            </div>
        </CodeMenu>
    );
}
