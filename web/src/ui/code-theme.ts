import {json, jsonLanguage} from "@codemirror/lang-json";
import {yaml, yamlLanguage} from "@codemirror/lang-yaml";
import {HighlightStyle, StreamLanguage, syntaxHighlighting, type Language, type TagStyle} from "@codemirror/language";
import {properties} from "@codemirror/legacy-modes/mode/properties";
import {shell} from "@codemirror/legacy-modes/mode/shell";
import {toml} from "@codemirror/legacy-modes/mode/toml";
import type {Extension} from "@codemirror/state";
import {Decoration, EditorView, MatchDecorator, ViewPlugin, type DecorationSet, type ViewUpdate} from "@codemirror/view";
import {tags} from "@lezer/highlight";

const tomlLanguage = StreamLanguage.define(toml);
const propertyLanguage = StreamLanguage.define(properties);
const shellLanguage = StreamLanguage.define(shell);

/** Roles that look alike in every language, as the scheme's DEFAULT_ attributes define them. */
const SHARED: readonly TagStyle[] = [
    {tag: [tags.comment, tags.meta], color: "var(--code-comment)", fontStyle: "italic"},
    {tag: tags.keyword, color: "var(--code-keyword)", fontStyle: "italic"},
    {tag: [tags.string, tags.special(tags.string)], color: "var(--code-string)"},
    {tag: [tags.number, tags.bool, tags.null, tags.atom], color: "var(--code-literal)"},
    {
        tag: [tags.punctuation, tags.separator, tags.bracket, tags.operator, tags.escape],
        color: "var(--code-symbol)",
    },
    {tag: [tags.function(tags.variableName), tags.standard(tags.variableName)], color: "var(--code-function)"},
    {tag: [tags.typeName, tags.className, tags.labelName], color: "var(--code-type)"},
    {tag: [tags.attributeName, tags.heading], color: "var(--code-type)", fontStyle: "italic"},
    {tag: tags.link, color: "var(--code-link)", textDecoration: "underline"},
    {
        tag: tags.invalid,
        textDecoration: "underline wavy var(--code-error)",
        textUnderlineOffset: "3px",
    },
];

function styleLanguage(scope: Language, specific: readonly TagStyle[]): Extension {
    // The first rule that matches a tag decides, so the language's own rules come first.
    return syntaxHighlighting(HighlightStyle.define([...specific, ...SHARED], {scope}));
}

/** The scheme colours keys and values differently from one language to the next. */
const SYNTAX: Extension = [
    styleLanguage(yamlLanguage, [
        {tag: [tags.definition(tags.propertyName), tags.propertyName], color: "var(--code-key)"},
        {tag: tags.content, color: "var(--code-symbol)"},
    ]),
    styleLanguage(jsonLanguage, [
        {tag: tags.propertyName, color: "var(--code-keyword)"},
        {tag: [tags.bool, tags.null], color: "var(--code-literal)", fontStyle: "italic"},
    ]),
    styleLanguage(tomlLanguage, [
        {tag: tags.propertyName, color: "var(--code-keyword)", fontStyle: "italic"},
        {tag: tags.atom, color: "var(--code-function)", fontStyle: "italic"},
    ]),
    styleLanguage(propertyLanguage, [
        {tag: tags.definition(tags.variableName), color: "var(--code-keyword)", fontStyle: "italic"},
        {tag: tags.quote, color: "var(--code-string)"},
    ]),
    styleLanguage(shellLanguage, [
        {tag: tags.definition(tags.variableName), color: "var(--code-text)"},
        {tag: tags.attributeName, color: "var(--code-literal)"},
        {tag: tags.quote, color: "var(--code-string)"},
    ]),
];

const SURFACE: Extension = EditorView.theme({
    "&": {
        fontSize: "var(--text-code)",
        color: "var(--code-text)",
        backgroundColor: "var(--code-ground)",
    },
    "&.cm-focused": {outline: "none"},
    ".cm-scroller": {
        fontFamily: "var(--font-mono)",
        lineHeight: "1.6",
        overflow: "auto",
        scrollbarWidth: "thin",
        scrollbarColor: "var(--code-thumb) transparent",
    },
    ".cm-content": {padding: "6px 0", caretColor: "var(--code-caret)"},
    ".cm-line": {padding: "0 16px 0 8px"},
    ".cm-gutters": {
        backgroundColor: "var(--code-ground)",
        color: "var(--code-gutter)",
        border: "none",
        paddingLeft: "6px",
    },
    ".cm-activeLine": {backgroundColor: "var(--code-row)"},
    ".cm-activeLineGutter": {backgroundColor: "var(--code-row)", color: "var(--code-gutter-active)"},
    ".cm-cursor, .cm-dropCursor": {borderLeftColor: "var(--code-caret)", borderLeftWidth: "2px"},
    "&.cm-focused > .cm-scroller > .cm-selectionLayer .cm-selectionBackground, .cm-selectionBackground": {
        backgroundColor: "var(--code-selection)",
    },
    ".cm-selectionMatch": {backgroundColor: "var(--code-match)", borderRadius: "2px"},
    "&.cm-focused .cm-matchingBracket": {
        backgroundColor: "var(--code-brace)",
        outline: "1px solid var(--code-caret)",
        fontWeight: "700",
    },
    "&.cm-focused .cm-nonmatchingBracket": {
        backgroundColor: "transparent",
        textDecoration: "underline wavy var(--code-error)",
    },
    ".cm-reference, .cm-reference *": {color: "var(--code-literal) !important"},
    ".cm-foldGutter .cm-gutterElement": {padding: "0 4px", cursor: "pointer"},
    ".cm-foldPlaceholder": {
        backgroundColor: "var(--code-brace)",
        border: "none",
        color: "var(--code-type)",
        margin: "0 4px",
        padding: "0 6px",
    },
    ".cm-specialChar": {color: "var(--code-error)"},

    ".cm-panels": {
        backgroundColor: "var(--code-panel)",
        color: "var(--code-text)",
        fontFamily: "var(--font-sans)",
        borderColor: "var(--code-border) !important",
    },
    ".cm-panel.cm-search": {padding: "6px 32px 6px 8px"},
    ".cm-panel.cm-search label": {fontSize: "var(--text-note)"},
    ".cm-panel.cm-search [name=close]": {color: "var(--code-text)", fontSize: "18px", right: "8px", top: "4px"},
    ".cm-textfield": {
        backgroundColor: "var(--code-field)",
        border: "1px solid var(--code-control)",
        borderRadius: "4px",
        color: "var(--code-text)",
        fontSize: "var(--text-note)",
        padding: "3px 8px",
    },
    ".cm-textfield:focus": {borderColor: "var(--code-accent)", outline: "1px solid var(--code-accent)"},
    ".cm-button": {
        background: "var(--code-brace)",
        border: "none",
        borderRadius: "4px",
        color: "var(--code-text)",
        fontSize: "var(--text-note)",
        padding: "4px 10px",
    },
    ".cm-searchMatch": {backgroundColor: "var(--code-found)", borderRadius: "2px"},
    ".cm-searchMatch, .cm-searchMatch *": {color: "var(--code-found-text) !important"},
    ".cm-searchMatch-selected": {outline: "2px solid var(--code-accent)"},

    ".cm-tooltip": {
        backgroundColor: "var(--code-panel)",
        border: "1px solid var(--code-border)",
        borderRadius: "6px",
        color: "var(--code-text)",
        overflow: "hidden",
    },
    ".cm-diagnostic": {fontFamily: "var(--font-sans)", fontSize: "var(--text-note)", padding: "6px 10px"},
    ".cm-diagnostic-error": {borderLeft: "3px solid var(--code-error)"},
    ".cm-diagnostic-warning": {borderLeft: "3px solid var(--code-warning)"},
    ".cm-lintRange-error, .cm-lintRange-warning": {backgroundImage: "none", textUnderlineOffset: "3px"},
    ".cm-lintRange-error": {textDecoration: "underline wavy var(--code-error)"},
    ".cm-lintRange-warning": {textDecoration: "underline wavy var(--code-warning)"},
    ".cm-lintPoint::after": {borderBottomColor: "var(--code-error)"},

    // Comments have the least contrast, and the wash of a changed line would take what is left of it.
    ".cm-changedLine, .cm-insertedLine, .cm-deletedChunk": {
        "--code-comment": "color-mix(in oklab, var(--code-text) 80%, var(--code-ground))",
    },
    ".cm-changedLine, &.cm-merge-b .cm-changedLine": {backgroundColor: "var(--code-added) !important"},
    ".cm-insertedLine": {backgroundColor: "var(--code-added)"},
    ".cm-changedText, &.cm-merge-b .cm-changedText": {background: "var(--code-added-strong) !important"},
    ".cm-deletedChunk": {backgroundColor: "var(--code-removed)", color: "var(--code-text)", paddingLeft: "8px"},
    ".cm-deletedChunk .cm-deletedText": {background: "var(--code-removed-strong) !important"},
    ".cm-changedText, .cm-changedText *, .cm-deletedText, .cm-deletedText *": {
        color: "var(--code-text) !important",
    },
    ".cm-changeGutter": {width: "3px", paddingLeft: "0"},
    ".cm-changedLineGutter": {background: "var(--code-added-mark) !important"},
    ".cm-deletedLineGutter": {background: "var(--code-removed-mark) !important"},
    ".cm-collapsedLines": {
        background: "var(--code-panel)",
        color: "var(--code-text)",
        fontFamily: "var(--font-sans)",
        padding: "4px 16px",
    },
});

const references = new MatchDecorator({
    // `$${` is the escaped form, which stays literal text.
    regexp: /(?<!\$)\$\{[a-z0-9][a-z0-9.-]*\}/g,
    decoration: Decoration.mark({class: "cm-reference"}),
});

/** Marks `${name}`, which Runtime replaces with the value of a variable. */
const REFERENCES: Extension = ViewPlugin.fromClass(class {
    public decorations: DecorationSet;

    public constructor(view: EditorView) {
        this.decorations = references.createDeco(view);
    }

    public update(update: ViewUpdate): void {
        this.decorations = references.updateDeco(update, this.decorations);
    }
}, {decorations: plugin => plugin.decorations});

export const CODE_THEME: Extension = [SURFACE, SYNTAX, REFERENCES];

/** Chooses the language from the extension of the file's name. */
export function pickLanguage(path: string): Extension {
    switch (path.slice(path.lastIndexOf(".") + 1).toLowerCase()) {
        case "yaml":
        case "yml":
            return yaml();
        case "json":
            return json();
        case "toml":
            return tomlLanguage;
        case "properties":
        case "env":
        case "ini":
        case "conf":
        case "cfg":
            return propertyLanguage;
        case "sh":
        case "bash":
            return shellLanguage;
        default:
            return [];
    }
}
