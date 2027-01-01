import {defaultKeymap, history, historyKeymap} from "@codemirror/commands";
import {json} from "@codemirror/lang-json";
import {yaml} from "@codemirror/lang-yaml";
import {bracketMatching, HighlightStyle, StreamLanguage, syntaxHighlighting} from "@codemirror/language";
import {properties} from "@codemirror/legacy-modes/mode/properties";
import {shell} from "@codemirror/legacy-modes/mode/shell";
import {toml} from "@codemirror/legacy-modes/mode/toml";
import {unifiedMergeView} from "@codemirror/merge";
import {highlightSelectionMatches, search, searchKeymap} from "@codemirror/search";
import {EditorState, type Extension} from "@codemirror/state";
import {
    drawSelection,
    EditorView,
    highlightActiveLine,
    highlightSpecialChars,
    keymap,
    lineNumbers,
} from "@codemirror/view";
import {tags} from "@lezer/highlight";
import {useEffect, useRef} from "react";
import type {ReactElement} from "react";

const SYNTAX = HighlightStyle.define([
    {
        tag: [tags.propertyName, tags.definition(tags.propertyName), tags.attributeName],
        color: "var(--ink)",
        fontWeight: "600",
    },
    {tag: [tags.string, tags.content], color: "var(--ink-soft)"},
    {tag: [tags.number, tags.bool, tags.null, tags.atom, tags.keyword], color: "var(--here)"},
    {tag: [tags.comment, tags.meta], color: "var(--ink-mute)", fontStyle: "italic"},
    {tag: [tags.punctuation, tags.separator, tags.bracket], color: "var(--ink-mute)"},
    {tag: tags.heading, color: "var(--ink)", fontWeight: "600"},
    {tag: tags.invalid, color: "var(--fail)"},
]);

const THEME: Extension = EditorView.theme({
    "&": {fontSize: "var(--text-code)", color: "var(--ink)", backgroundColor: "transparent"},
    "&.cm-focused": {outline: "none"},
    ".cm-scroller": {fontFamily: "var(--font-mono)", lineHeight: "1.55", overflow: "auto"},
    ".cm-content": {padding: "10px 0", caretColor: "var(--ink)"},
    ".cm-line": {padding: "0 14px 0 10px"},
    ".cm-gutters": {backgroundColor: "transparent", color: "var(--ink-mute)", border: "none", paddingLeft: "6px"},
    ".cm-activeLine": {backgroundColor: "color-mix(in oklab, var(--hover) 45%, transparent)"},
    ".cm-cursor": {borderLeftColor: "var(--ink)", borderLeftWidth: "2px"},
    "&.cm-focused > .cm-scroller > .cm-selectionLayer .cm-selectionBackground, .cm-selectionBackground": {
        backgroundColor: "var(--here-wash)",
    },
    ".cm-selectionMatch": {backgroundColor: "var(--warn-wash)"},
    ".cm-panels": {backgroundColor: "var(--sunk)", color: "var(--ink)", borderColor: "var(--rule)"},
    ".cm-textfield": {backgroundColor: "var(--raised)", border: "1px solid var(--edge)", color: "var(--ink)"},
    ".cm-button": {background: "var(--raised)", border: "1px solid var(--edge)", color: "var(--ink)"},
    ".cm-changedLine, &.cm-merge-b .cm-changedLine": {backgroundColor: "var(--gain-wash) !important"},
    ".cm-insertedLine": {backgroundColor: "var(--gain-wash)"},
    ".cm-changedText, &.cm-merge-b .cm-changedText": {
        background: "color-mix(in oklab, var(--gain) 26%, transparent) !important",
    },
    ".cm-deletedChunk": {backgroundColor: "var(--fail-wash)", color: "var(--ink)", paddingLeft: "10px"},
    ".cm-deletedChunk .cm-deletedText": {
        background: "color-mix(in oklab, var(--fail) 22%, transparent) !important",
    },
    // The wash behind a changed word is stronger than that of its line, so a syntax colour would lack contrast.
    ".cm-changedText, .cm-changedText *, .cm-deletedText, .cm-deletedText *": {color: "var(--ink) !important"},
    ".cm-changeGutter": {width: "3px", paddingLeft: "0"},
    ".cm-changedLineGutter": {background: "var(--gain) !important"},
    ".cm-deletedLineGutter": {background: "var(--fail) !important"},
    ".cm-collapsedLines": {
        background: "var(--sunk)",
        color: "var(--ink-mute)",
        fontFamily: "var(--font-sans)",
        padding: "4px 14px",
    },
});

function pickLanguage(path: string): Extension {
    switch (path.slice(path.lastIndexOf(".") + 1).toLowerCase()) {
        case "yaml":
        case "yml":
            return yaml();
        case "json":
            return json();
        case "toml":
            return StreamLanguage.define(toml);
        case "properties":
        case "env":
        case "ini":
        case "conf":
            return StreamLanguage.define(properties);
        case "sh":
            return StreamLanguage.define(shell);
        default:
            return [];
    }
}

interface ViewProps {
    /** Names the editor for assistive technology. */
    readonly label: string;
    /** Selects the language from its extension. */
    readonly path: string;
    readonly value: string;
    /** Shows a unified comparison with this earlier text. */
    readonly original?: string | undefined;
    /** Splits lines only at line feeds, so that a text with mixed line endings keeps each of them. */
    readonly exact?: boolean;
    /** Makes the editor writable. The value is then only the initial text. */
    readonly onChange?: ((value: string) => void) | undefined;
}

/** Load through `CodeView` in `code.tsx`, which keeps the editor out of the first download. */
export default function CodeEditor({label, path, value, original, exact = false, onChange}: ViewProps): ReactElement {
    const container = useRef<HTMLDivElement>(null);
    const change = useRef(onChange);
    const editable: boolean = onChange !== undefined;

    useEffect(() => {
        change.current = onChange;
    }, [onChange]);

    useEffect(() => {
        if (container.current === null) {
            return;
        }

        const view = new EditorView({
            parent: container.current,
            state: EditorState.create({
                doc: value,
                extensions: [
                    exact ? EditorState.lineSeparator.of("\n") : [],
                    lineNumbers(),
                    highlightSpecialChars(),
                    history(),
                    drawSelection(),
                    bracketMatching(),
                    highlightSelectionMatches(),
                    search({top: true}),
                    keymap.of([...defaultKeymap, ...historyKeymap, ...searchKeymap]),
                    syntaxHighlighting(SYNTAX),
                    pickLanguage(path),
                    THEME,
                    EditorView.contentAttributes.of({"aria-label": label, tabindex: "0"}),
                    editable
                        ? [
                            highlightActiveLine(),
                            EditorView.updateListener.of(update => {
                                if (update.docChanged) {
                                    change.current?.(update.state.doc.toString());
                                }
                            }),
                        ]
                        : [EditorState.readOnly.of(true), EditorView.editable.of(false)],
                    original === undefined
                        ? []
                        : unifiedMergeView({
                            original,
                            mergeControls: false,
                            collapseUnchanged: {margin: 3, minSize: 6},
                        }),
                ],
            }),
        });

        return () => view.destroy();
        // A writable editor owns its text after mounting. Callers change `key` to start again.
        // eslint-disable-next-line react-hooks/exhaustive-deps
    }, [path, label, original, exact, editable, editable ? undefined : value]);

    return <div ref={container} className="min-w-0" />;
}
