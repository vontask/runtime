import {jsonLanguage} from "@codemirror/lang-json";
import {linter, type Diagnostic} from "@codemirror/lint";
import type {Extension} from "@codemirror/state";
import {parseAllDocuments} from "yaml";

/** A longer file is not checked while somebody types in it. */
const CHECK_LIMIT = 256 * 1024;

const MISTAKE_LIMIT = 20;

/**
 * Stands in for the value of each `${name}`, because a template is often valid only once its values are in place. Every
 * reference keeps its length, so the positions of the mistakes stay right.
 */
function fillReferences(text: string): string {
    return text.replace(/\$\{[a-z0-9][a-z0-9.-]*\}/g, reference => "1".repeat(reference.length));
}

function checkJson(text: string): readonly Diagnostic[] {
    const found: Diagnostic[] = [];

    if (text.trim() === "") {
        return found;
    }

    jsonLanguage.parser.parse(text).iterate({
        enter: node => {
            if (node.type.isError && found.length < MISTAKE_LIMIT) {
                found.push({
                    from: node.from,
                    to: Math.max(node.to, Math.min(node.from + 1, text.length)),
                    severity: "error",
                    message: "This is not valid JSON.",
                });
            }
        },
    });

    return found;
}

function checkYaml(text: string): readonly Diagnostic[] {
    const documents = parseAllDocuments(text, {prettyErrors: false});

    return [...documents].flatMap(({errors}) => errors).slice(0, MISTAKE_LIMIT).map(({pos: [from, to], message}) => ({
        from: Math.min(from, text.length),
        to: Math.min(Math.max(to, from), text.length),
        severity: "error",
        message,
    }));
}

/** Lists what keeps a structured file from being read. Formats without a strict syntax have no mistakes. */
export function findMistakes(path: string, text: string): readonly Diagnostic[] {
    if (text.length > CHECK_LIMIT) {
        return [];
    }

    const filled: string = fillReferences(text);

    if (/\.json$/i.test(path)) {
        return checkJson(filled);
    }

    return /\.ya?ml$/i.test(path) ? checkYaml(filled) : [];
}

export function checkSyntax(path: string): Extension {
    return linter(view => findMistakes(path, view.state.doc.toString()), {delay: 500});
}
