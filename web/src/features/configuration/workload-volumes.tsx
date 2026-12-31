import {useRef} from "react";
import type {ReactElement} from "react";

import {Button} from "@/ui/button";
import {Field, Input} from "@/ui/field";

import {createRow, readVolumes, VOLUME_LIMIT, type VolumeRow, type VolumesDraft} from "./workload-drafts";
import {findOrigin, type Contribution, type Origin} from "./workload-layers";

interface VolumesProps {
    readonly draft: VolumesDraft;
    readonly problems: Readonly<Record<string, string>>;
    readonly inherited: readonly Contribution[];
    readonly onChange: (draft: VolumesDraft) => void;
}

export function VolumesSection({draft, problems, inherited, onChange}: VolumesProps): ReactElement {
    const origin: Origin | undefined = findOrigin(inherited, ["volumes"]);
    const base: readonly VolumeRow[] = readVolumes(origin?.value) ?? [];
    const container = useRef<HTMLDivElement>(null);

    /** Keeps the keyboard in this section when the button that was pressed goes away. */
    function replaceDraft(next: VolumesDraft): void {
        container.current?.focus();

        onChange(next);
    }

    function updateRow(key: number, change: Partial<VolumeRow>): void {
        onChange(draft?.map(row => row.key === key ? {...row, ...change} : row));
    }

    function removeRow(key: number): void {
        const rest: readonly VolumeRow[] = (draft ?? []).filter(row => row.key !== key);

        replaceDraft(rest.length === 0 && origin === undefined ? undefined : rest);
    }

    if (draft === undefined && base.length > 0) {
        return (
            <div ref={container} tabIndex={-1} className="outline-none">
                <ul className="border-t border-edge">
                    {base.map(row => (
                        <li key={row.name} className="flex flex-wrap items-baseline gap-x-4 border-b border-rule py-2">
                            <span className="font-medium">{row.name}</span>
                            <code className="min-w-0 font-mono text-code break-all">{row.mount}</code>
                            <span className="text-ink-mute">{row.size === "" ? "No size limit" : `Up to ${row.size}`}</span>
                        </li>
                    ))}
                </ul>
                <div className="mt-2 flex flex-wrap items-center gap-x-3 gap-y-2">
                    <Button onClick={() => replaceDraft(base)}>Change volumes</Button>
                    <p className="text-note text-ink-mute">
                        Set by {origin?.label}. Changing them here replaces the whole list for this layer.
                    </p>
                </div>
            </div>
        );
    }

    const rows: readonly VolumeRow[] = draft ?? [];

    return (
        <div ref={container} tabIndex={-1} className="outline-none">
            {rows.length === 0 && (
                <p className="mb-3 text-ink-mute">
                    {origin === undefined || base.length === 0
                        ? "No volumes. Files outside a volume are deleted some time after their instance is removed."
                        : `No volumes. This layer removes the ones that ${origin.label} sets.`}
                </p>
            )}
            <div className="grid gap-4">
                {rows.map(({key, name, mount, size}, index) => (
                    <fieldset
                        key={key}
                        className="grid items-start gap-x-3 gap-y-3 border-t border-rule pt-3 sm:grid-cols-[minmax(0,11rem)_minmax(0,1fr)_8rem_auto]"
                    >
                        <legend className="sr-only">Volume {index + 1}</legend>
                        <Field label="Name" error={name === "" ? undefined : problems[`${key}.name`]}>
                            {links => (
                                <Input
                                    {...links}
                                    code
                                    autoFocus={name === "" && mount === ""}
                                    maxLength={63}
                                    placeholder="world"
                                    value={name}
                                    onChange={event => updateRow(key, {name: event.target.value})}
                                />
                            )}
                        </Field>
                        <Field label="Path" error={mount === "" ? undefined : problems[`${key}.mount`]}>
                            {links => (
                                <Input
                                    {...links}
                                    code
                                    placeholder="/data/world"
                                    value={mount}
                                    onChange={event => updateRow(key, {mount: event.target.value})}
                                />
                            )}
                        </Field>
                        <Field label="Size limit" error={problems[`${key}.size`]}>
                            {links => (
                                <Input
                                    {...links}
                                    placeholder="None"
                                    value={size}
                                    onChange={event => updateRow(key, {size: event.target.value})}
                                />
                            )}
                        </Field>
                        <Button
                            tone="quiet"
                            icon="remove"
                            aria-label={`Remove volume ${name === "" ? index + 1 : name}`}
                            className="justify-self-start sm:mt-7"
                            onClick={() => removeRow(key)}
                        />
                    </fieldset>
                ))}
            </div>
            <div className="mt-3 flex flex-wrap items-center gap-2">
                <Button
                    icon="add"
                    disabled={rows.length >= VOLUME_LIMIT}
                    onClick={() => onChange([...rows, createRow()])}
                >
                    Add volume
                </Button>
                {origin !== undefined && draft !== undefined && (
                    <Button tone="quiet" onClick={() => replaceDraft(undefined)}>
                        Use the volumes from {origin.label}
                    </Button>
                )}
            </div>
            {rows.length > 0 && (
                <p className="mt-2 max-w-2xl text-note text-ink-mute">
                    Removing a volume here keeps its data on the machine, but the application no longer sees it. A
                    volume with a new name starts empty.
                </p>
            )}
        </div>
    );
}
