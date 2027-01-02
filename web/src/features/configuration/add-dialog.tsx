import {useState} from "react";
import type {ReactElement} from "react";

import {Dialog, Form} from "@/ui/dialog";
import {Field, Input} from "@/ui/field";

interface DialogProps {
    readonly kind: "file" | "asset" | "variable";
    /** Where a file begins, for somebody who adds it in an open folder. */
    readonly folder: string;
    readonly subject: string;
    readonly onAdd: (key: string) => void;
    readonly onClose: () => void;
}

const SEGMENT = /^(?!.*[. ]$)[^\\:*?"<>|\p{Cc}/]+$/u;
const VARIABLE = /^[a-z0-9]+(-[a-z0-9]+)*(\.[a-z0-9]+(-[a-z0-9]+)*)*$/;

/** Mirrors the server's path rules so a mistake is explained before the content is written. */
export function checkPath(path: string): string | undefined {
    const segments: readonly string[] = path.split("/");

    if (path.startsWith("/")) {
        return "Paths are relative. Remove the leading slash.";
    }

    if (segments[0]?.toLowerCase() === ".runtime") {
        return "Runtime reserves the .runtime directory.";
    }

    return segments.every(segment => SEGMENT.test(segment))
        ? undefined
        : "A path segment is empty, ends with a dot or space, or contains one of \\ : * ? \" < > |";
}

export function AddDialog({kind, folder, subject, onAdd, onClose}: DialogProps): ReactElement {
    const [path, setPathText] = useState(folder === "" ? "" : `${folder}/`);
    const file: boolean = kind !== "variable";
    const invalid: string | undefined = file ? checkPath(path) : undefined;

    const mistake: string | undefined = !file && !VARIABLE.test(path)
        ? "Use a name such as database.password."
        : invalid;

    return (
        <Dialog
            open
            title={`Add ${kind}`}
            summary={`Set in ${subject}. Nothing changes until you publish it and deploy.`}
            onClose={onClose}
        >
            <Form
                action="Continue"
                busy={false}
                blocked={path === "" || mistake !== undefined}
                error={null}
                onSubmit={() => onAdd(`${file ? "file" : "variable"}:${path}`)}
                onCancel={onClose}
            >
                <Field
                    label={file ? "Path" : "Name"}
                    hint={file
                        ? "Relative to the application's directory, such as config/server.yaml."
                        : "Lowercase letters, digits, and hyphens, joined by dots."}
                    error={path === "" || path.endsWith("/") ? undefined : mistake}
                >
                    {links => (
                        <Input
                            {...links}
                            autoFocus
                            code
                            maxLength={1024}
                            value={path}
                            onChange={event => setPathText(event.target.value)}
                        />
                    )}
                </Field>
            </Form>
        </Dialog>
    );
}
