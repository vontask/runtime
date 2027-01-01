import {useState} from "react";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {choosePermission, readTarget, type ConversionTarget} from "@/features/secrets/conversion-access";
import {Button} from "@/ui/button";
import {Checkbox} from "@/ui/field";

import type {Item} from "./items";

type Entry = Schema<"Entry">;

interface ChooserProps {
    readonly items: readonly Item[];
    readonly onConvert: (target: ConversionTarget, entries: readonly string[]) => void;
    readonly onClose: () => void;
}

/** Chooses published variables of this scope to convert together. Inherited ones are converted where they are set. */
export function VariableChooser({items, onConvert, onClose}: ChooserProps): ReactElement {
    const {can, findEnvironment} = useWorkspace();
    const [chosen, setChosenIds] = useState<ReadonlySet<string>>(new Set());

    const entries: readonly Entry[] = items.flatMap(({held}) => held).flatMap(({entry, change}) =>
        entry === undefined || change !== undefined ? [] : [entry]);

    const permitted: readonly Entry[] = entries.filter(entry => {
        const target: ConversionTarget | undefined = readTarget(entry);

        return target !== undefined && can("config.write", entry) && can(choosePermission(target), entry);
    });

    function toggle(entryId: string, checked: boolean): void {
        setChosenIds(previous => {
            const next = new Set(previous);

            if (checked) {
                next.add(entryId);
            } else {
                next.delete(entryId);
            }

            return next;
        });
    }

    function pick(target: ConversionTarget): readonly string[] {
        return permitted.filter(entry => chosen.has(entry.id) && readTarget(entry) === target).map(({id}) => id);
    }

    const plain: readonly string[] = pick("secret");
    const secret: readonly string[] = pick("plaintext");

    return (
        <section aria-label="Variables to convert">
            <div className="flex items-end justify-between gap-3 border-b border-edge px-4 pt-4 pb-1.5 sm:pl-8">
                <h2 className="text-note font-medium text-ink-mute">Choose variables to convert</h2>
                <Button small tone="quiet" className="-my-1.5" onClick={onClose}>Cancel</Button>
            </div>
            {permitted.length > 1 && (
                <div className="border-b border-rule px-4 py-1.5 sm:pl-8">
                    <Checkbox
                        label="Select all"
                        checked={plain.length + secret.length === permitted.length}
                        onChange={checked => setChosenIds(new Set(checked ? permitted.map(({id}) => id) : []))}
                    />
                </div>
            )}
            <ul>
                {entries.map(entry => {
                    const {id, path, environmentId} = entry;
                    const allowed: boolean = permitted.includes(entry);
                    const place: string = findEnvironment(environmentId)?.name ?? "all environments";
                    const holding: string = readTarget(entry) === "secret" ? "Plaintext" : "Secret";

                    return (
                        <li key={id} className="border-b border-rule px-4 py-1.5 sm:pl-8">
                            <Checkbox
                                label={<span className="font-mono text-code break-all">{path}</span>}
                                note={`${holding}, ${place}${allowed ? "" : ", needs another permission"}`}
                                checked={allowed && chosen.has(id)}
                                disabled={!allowed}
                                onChange={checked => toggle(id, checked)}
                            />
                        </li>
                    );
                })}
            </ul>
            <p className="px-4 py-2 text-note text-ink-mute sm:pl-8">
                Inherited variables are converted where they are set, and drafted ones after publication.
            </p>
            <div className="sticky bottom-0 flex flex-wrap gap-2 border-t border-edge bg-raised px-4 py-3 sm:pl-8">
                <Button
                    small
                    tone="primary"
                    icon="lock"
                    disabled={plain.length === 0}
                    onClick={() => onConvert("secret", plain)}
                >
                    {plain.length === 0 ? "Protect" : `Protect ${plain.length}`}
                </Button>
                <Button
                    small
                    icon="reveal"
                    disabled={secret.length === 0}
                    onClick={() => onConvert("plaintext", secret)}
                >
                    {secret.length === 0 ? "Turn into plaintext" : `Turn ${secret.length} into plaintext`}
                </Button>
            </div>
        </section>
    );
}
