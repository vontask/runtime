import {useMutation, useQueryClient} from "@tanstack/react-query";
import type {ReactElement} from "react";

import {api, unwrap, type Schema} from "@/api/client";
import {fileSearchQuery} from "@/api/queries";
import {Button} from "@/ui/button";
import {Checkbox, Field, Input} from "@/ui/field";
import {Callout} from "@/ui/notice";
import {useToast} from "@/ui/toast";

import {
    countOptions,
    LIMIT_FIELDS,
    PLAIN_SEARCH,
    showLimit,
    writeLimit,
    writeSearchOptions,
    type SearchDraft,
} from "./file-search-text";
import {SessionRefusal} from "./session-notice";

interface OptionsProps {
    readonly draft: SearchDraft;
    readonly preferences: Schema<"FileSearchPreferences">;
    readonly onChange: (draft: SearchDraft) => void;
}

/** Regular expressions and limits. Limits stay within the range that the operator allows. */
export function FileSearchOptions({draft, preferences, onChange}: OptionsProps): ReactElement {
    const {defaults, maxima, lowered} = preferences;
    const {options, problems} = writeSearchOptions(draft, maxima);
    const client = useQueryClient();
    const announce = useToast();
    const chosen: number = countOptions(draft);
    const invalid: boolean = Object.keys(problems).length > 0;

    const mutation = useMutation({
        mutationFn: () => unwrap(api.PUT("/me/file-search", {body: options})),
        onSuccess: saved => {
            client.setQueryData(fileSearchQuery.queryKey, saved);
            announce("Search options saved as your defaults");
        },
    });

    return (
        <details>
            <summary className="cursor-pointer font-medium">
                Advanced search options
                {chosen > 0 && <span className="font-normal text-ink-mute"> ({chosen} set)</span>}
            </summary>
            <div className="mt-3 grid gap-4">
                <div className="grid gap-x-3 gap-y-1 sm:grid-cols-3">
                    <Checkbox
                        label="Name is a regular expression"
                        checked={draft.nameRegex}
                        onChange={nameRegex => onChange({...draft, nameRegex})}
                    />
                    <Checkbox
                        label="Content is a regular expression"
                        note="Matches within one line."
                        checked={draft.contentRegex}
                        onChange={contentRegex => onChange({...draft, contentRegex})}
                    />
                    <Checkbox
                        label="Match letter case"
                        checked={draft.caseSensitive}
                        onChange={caseSensitive => onChange({...draft, caseSensitive})}
                    />
                </div>
                <div className="grid gap-3 sm:grid-cols-3">
                    {LIMIT_FIELDS.map(({name, label, size}) => (
                        <Field
                            key={name}
                            label={label}
                            hint={`From ${size ? "1 B" : "1"} to ${showLimit(name, maxima[name])}`}
                            error={problems[name]}
                        >
                            {links => (
                                <Input
                                    {...links}
                                    value={draft.limits[name]}
                                    placeholder={writeLimit(name, defaults[name])}
                                    onChange={event => onChange({
                                        ...draft,
                                        limits: {...draft.limits, [name]: event.target.value},
                                    })}
                                />
                            )}
                        </Field>
                    ))}
                </div>
                {lowered.length > 0 && (
                    <Callout>
                        The operator of this installation has lowered a maximum since you saved your defaults, so they
                        were reduced to it.
                    </Callout>
                )}
                {mutation.error !== null && <SessionRefusal error={mutation.error} />}
                <div className="flex flex-wrap gap-2">
                    <Button small disabled={invalid || mutation.isPending} onClick={() => mutation.mutate()}>
                        Save as my defaults
                    </Button>
                    <Button small tone="quiet" disabled={chosen === 0} onClick={() => onChange(PLAIN_SEARCH)}>
                        Reset options
                    </Button>
                </div>
            </div>
        </details>
    );
}
