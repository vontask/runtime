import {defaultKeymap, history, historyKeymap} from "@codemirror/commands";
import {bracketMatching, codeFolding, foldGutter, foldKeymap} from "@codemirror/language";
import {unifiedMergeView} from "@codemirror/merge";
import {highlightSelectionMatches, openSearchPanel, search, searchKeymap} from "@codemirror/search";
import {EditorState, type Extension, type StateEffect, type Text} from "@codemirror/state";
import {
    drawSelection,
    EditorView,
    highlightActiveLine,
    highlightActiveLineGutter,
    highlightSpecialChars,
    keymap,
    lineNumbers,
} from "@codemirror/view";
import {useEffect, useRef} from "react";
import type {ReactElement} from "react";

import {checkSyntax} from "./code-check";
import {measurePoint, resolvePoint, type CodePosition} from "./code-position";
import {CODE_THEME, pickLanguage} from "./code-theme";

/** Keeps somebody's place in a file while another view of it is open. */
export interface PositionStore {
    readonly read: () => CodePosition | undefined;
    readonly write: (position: CodePosition) => void;
}

/** What the surrounding page can do with an open editor. */
export interface CodeHandle {
    readonly find: () => void;
    readonly focus: () => void;
    readonly copy: () => string;
    readonly replace: (text: string) => void;
    readonly select: () => void;
}

export interface EditorProps {
    /** Names the editor for assistive technology. */
    readonly label: string;
    /** Selects the language from its extension. */
    readonly path: string;
    readonly value: string;
    /** Shows a unified comparison with this earlier text. */
    readonly original?: string | undefined;
    /** Splits lines only at line feeds, so that a text with mixed line endings keeps each of them. */
    readonly exact?: boolean;
    /** Takes the height of its container instead of growing with the text. */
    readonly fill?: boolean;
    /** Restores the selection and the scroll position, and records them while the editor is open. */
    readonly position?: PositionStore | undefined;
    /** Receives the actions of the editor once it is ready, and nothing when it closes. */
    readonly onReady?: ((handle: CodeHandle | undefined) => void) | undefined;
    /** Makes the editor writable. The value is then only the initial text. */
    readonly onChange?: ((value: string) => void) | undefined;
}

function readPosition(view: EditorView): CodePosition {
    const {doc, selection} = view.state;
    const {top: shift, from} = view.lineBlockAtHeight(view.scrollDOM.scrollTop);

    return {
        anchor: measurePoint(doc, selection.main.anchor),
        head: measurePoint(doc, selection.main.head),
        top: doc.lineAt(from).number,
        shift: Math.max(0, view.scrollDOM.scrollTop - shift),
    };
}

function restoreScroll(text: Text, {top, shift}: CodePosition): StateEffect<unknown> | undefined {
    return top === 1 && shift === 0
        ? undefined
        : EditorView.scrollIntoView(resolvePoint(text, {line: top, column: 1}), {y: "start", yMargin: -shift});
}

function createHandle(view: EditorView): CodeHandle {
    return {
        find: () => openSearchPanel(view),
        focus: () => view.focus(),
        copy: () => view.state.sliceDoc(view.state.selection.main.from, view.state.selection.main.to),
        replace: text => {
            view.dispatch(view.state.replaceSelection(text));
            view.focus();
        },
        select: () => {
            view.dispatch({selection: {anchor: 0, head: view.state.doc.length}});
            view.focus();
        },
    };
}

/** Load through `CodeView` in `code.tsx`, which keeps the editor out of the first download. */
export default function CodeEditor(props: EditorProps): ReactElement {
    const {label, path, value, original, exact = false, fill = false, position, onReady, onChange} = props;
    const container = useRef<HTMLDivElement>(null);
    const change = useRef(onChange);
    const places = useRef(position);
    const ready = useRef(onReady);
    const editable: boolean = onChange !== undefined;

    useEffect(() => {
        change.current = onChange;
        places.current = position;
        ready.current = onReady;
    }, [onChange, position, onReady]);

    useEffect(() => {
        if (container.current === null) {
            return;
        }

        const writing: Extension = [
            highlightActiveLine(),
            highlightActiveLineGutter(),
            checkSyntax(path),
            EditorView.updateListener.of(update => {
                if (update.docChanged) {
                    change.current?.(update.state.doc.toString());
                }
            }),
        ];

        const reading: Extension = [EditorState.readOnly.of(true), EditorView.editable.of(false)];

        let state: EditorState = EditorState.create({
            doc: value,
            extensions: [
                exact ? EditorState.lineSeparator.of("\n") : [],
                lineNumbers(),
                codeFolding(),
                foldGutter(),
                highlightSpecialChars(),
                history(),
                drawSelection(),
                bracketMatching(),
                highlightSelectionMatches(),
                search({top: true}),
                keymap.of([...defaultKeymap, ...historyKeymap, ...searchKeymap, ...foldKeymap]),
                pickLanguage(path),
                CODE_THEME,
                fill ? EditorView.theme({"&": {height: "100%"}}) : [],
                EditorView.contentAttributes.of({"aria-label": label, tabindex: "0"}),
                EditorView.domEventObservers({focus: (_, view) => view.focus()}),
                editable ? writing : reading,
                original === undefined
                    ? []
                    : unifiedMergeView({
                        original,
                        mergeControls: false,
                        collapseUnchanged: {margin: 3, minSize: 6},
                    }),
            ],
        });

        const stored: CodePosition | undefined = places.current?.read();
        const scroll = stored === undefined ? undefined : restoreScroll(state.doc, stored);

        if (stored !== undefined) {
            state = state.update({
                selection: {
                    anchor: resolvePoint(state.doc, stored.anchor),
                    head: resolvePoint(state.doc, stored.head),
                },
            }).state;
        }

        const view = new EditorView({
            parent: container.current,
            state,
            ...(scroll === undefined ? {} : {scrollTo: scroll}),
        });

        ready.current?.(createHandle(view));

        // The view has no size any more once React removes it, so the scroll position is recorded as it changes.
        let latest: number | undefined;

        function record(): void {
            latest ??= requestAnimationFrame(() => {
                latest = undefined;

                places.current?.write(readPosition(view));
            });
        }

        view.scrollDOM.addEventListener("scroll", record, {passive: true});
        view.dom.addEventListener("keyup", record);
        view.dom.addEventListener("pointerup", record);

        return () => {
            if (latest !== undefined) {
                cancelAnimationFrame(latest);
            }

            ready.current?.(undefined);

            view.destroy();
        };
        // A writable editor owns its text after mounting. Callers change `key` to start again.
        // eslint-disable-next-line react-hooks/exhaustive-deps
    }, [path, label, original, exact, fill, editable, editable ? undefined : value]);

    return <div ref={container} className={fill ? "h-full min-w-0" : "min-w-0"} />;
}
