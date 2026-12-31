import {useMutation} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import type {AuditFilter, Chain} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Field, Input} from "@/ui/field";
import {Callout} from "@/ui/notice";

import {fetchExport, saveFile} from "./export";

interface DialogProps {
    readonly chain: Chain;
    readonly filter: AuditFilter;
    readonly onClose: () => void;
}

export function ExportDialog({chain, filter, onClose}: DialogProps): ReactElement {
    const {slug, can} = useWorkspace();
    const [position, setStartPosition] = useState("");
    const start: string = position.trim();
    const valid: boolean = start === "" || /^\d{1,15}$/.test(start);
    const filtered: boolean = Object.keys(filter).length > 0;
    const partial: boolean = filtered || (chain !== undefined && !can("audit.read"));

    const mutation = useMutation({
        mutationFn: () => fetchExport(chain, filter, start === "" ? undefined : Number(start)),
        onSuccess: ({file, through}) => {
            saveFile(file, `${chain === undefined ? "installation" : slug}-audit-${through}.ndjson`);
        },
    });

    if (mutation.data !== undefined) {
        const {complete, through} = mutation.data;

        return (
            <Dialog open title="Export saved" onClose={onClose}>
                <div className="grid gap-3 px-5 pt-1 pb-5">
                    <p>
                        It covers records up to number {through.toLocaleString("en-AU")}. Enter that number next time to
                        export only what is new.
                    </p>
                    <p className="text-ink-soft">
                        {complete
                            ? "The file proves that no record in its range is missing or altered."
                            : "It proves that Runtime exported exactly these records, but not that none were left out."}
                    </p>
                    <div className="flex justify-end"><Button tone="primary" onClick={onClose}>Done</Button></div>
                </div>
            </Dialog>
        );
    }

    return (
        <Dialog open title="Export audit records" onClose={onClose}>
            <Form
                action="Export"
                busy={mutation.isPending}
                blocked={!valid}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <p className="text-ink-soft">
                    Saves a signed file with one record on each line. The export itself is recorded.
                </p>
                {partial && (
                    <Callout>
                        {filtered
                            ? "Only records that match your filters are included."
                            : "Only records that you may read are included."}{" "}
                        Such a file cannot prove that nothing is missing.
                    </Callout>
                )}
                <Field
                    label="Continue after record (optional)"
                    hint="The last record number of an earlier export. Leave it empty to start at the oldest."
                    error={valid ? undefined : "Enter a whole number."}
                >
                    {links => (
                        <Input
                            {...links}
                            code
                            inputMode="numeric"
                            className="max-w-40"
                            value={position}
                            onChange={event => setStartPosition(event.target.value)}
                        />
                    )}
                </Field>
            </Form>
        </Dialog>
    );
}
