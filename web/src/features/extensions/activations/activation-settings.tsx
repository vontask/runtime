import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {FormEvent, ReactElement} from "react";

import {api, unwrap, type Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Checkbox, Field, Input, Select} from "@/ui/field";
import {Callout, Failure, Pending, Refusal} from "@/ui/notice";
import {useToast} from "@/ui/toast";

import {activationSettingsQuery, workspaceExtensionsKey} from "./activation-queries";

type SettingValue = string | boolean | null;

interface SettingSpec {
    readonly key: string;
    readonly label: string;
    readonly description: string;
    readonly kind: "string" | "integer" | "number" | "boolean";
    readonly secret: boolean;
    readonly required: boolean;
    readonly hasDefault: boolean;
    readonly defaultValue: unknown;
    readonly minimum?: number | undefined;
    readonly maximum?: number | undefined;
    readonly options?: readonly string[] | undefined;
}

function readSpec(key: string, raw: Schema<"ExtensionSetting">): SettingSpec {
    const record = raw;
    const type: unknown = record["type"];
    const kind: SettingSpec["kind"] = type === "integer" || type === "number" || type === "boolean" ? type : "string";
    const label: unknown = record["label"];
    const description: unknown = record["description"];
    const allowed: unknown = record["enum"];
    const hasDefault: boolean = Object.prototype.hasOwnProperty.call(record, "default") && record["default"] !== null;

    const options: readonly string[] | undefined = Array.isArray(allowed)
        ? allowed.filter((item): item is string => typeof item === "string")
        : undefined;

    return {
        key,
        label: typeof label === "string" && label !== "" ? label : key,
        description: typeof description === "string" ? description : "",
        kind,
        secret: record["secret"] === true,
        required: record["required"] === true,
        hasDefault,
        defaultValue: record["default"],
        minimum: typeof record["minimum"] === "number" ? record["minimum"] : undefined,
        maximum: typeof record["maximum"] === "number" ? record["maximum"] : undefined,
        options,
    };
}

function formatDefault(value: unknown): string {
    if (typeof value === "string" || typeof value === "number" || typeof value === "boolean") {
        return String(value);
    }

    return JSON.stringify(value) ?? "";
}

function inputType(spec: SettingSpec): "password" | "number" | "text" {
    if (spec.secret) {
        return "password";
    }

    return spec.kind === "integer" || spec.kind === "number" ? "number" : "text";
}

function initialDraft(spec: SettingSpec, value: unknown): SettingValue {
    if (spec.secret) {
        return "";
    }

    if (spec.kind === "boolean") {
        return value === true;
    }

    return value === undefined || value === null ? "" : formatDefault(value);
}

function originalDraft(spec: SettingSpec, values: Readonly<Record<string, unknown>>): SettingValue {
    return initialDraft(spec, values[spec.key]);
}

function parseValue(spec: SettingSpec, draft: SettingValue): {readonly value: unknown} | {readonly error: string} {
    if (spec.secret) {
        return {value: draft === "" ? null : String(draft)};
    }

    if (spec.kind === "boolean") {
        return {value: draft === true};
    }

    const text: string = String(draft ?? "");

    if (text === "") {
        return {value: null};
    }

    if (spec.kind === "integer" || spec.kind === "number") {
        const parsed: number = Number(text);

        if (!Number.isFinite(parsed)) {
            return {error: "Enter a number."};
        }

        if (spec.kind === "integer" && !Number.isInteger(parsed)) {
            return {error: "Enter a whole number."};
        }

        if (spec.minimum !== undefined && parsed < spec.minimum) {
            return {error: `Enter a value of at least ${spec.minimum}.`};
        }

        if (spec.maximum !== undefined && parsed > spec.maximum) {
            return {error: `Enter a value of at most ${spec.maximum}.`};
        }

        return {value: parsed};
    }

    return {value: text};
}

interface FormProps {
    readonly activation: Schema<"ExtensionActivation">;
    readonly settings: Schema<"ExtensionActivationSettings">;
    readonly editable: boolean;
}

function SettingsForm({activation, settings, editable}: FormProps): ReactElement {
    const {id} = useWorkspace();
    const client = useQueryClient();
    const announce = useToast();

    const specs: readonly SettingSpec[] = Object.entries(activation.manifest.settings ?? {})
        .map(([key, raw]) => readSpec(key, raw));

    const [draft, setDraft] = useState<Readonly<Record<string, SettingValue>>>(() =>
        Object.fromEntries(specs.map(spec => [spec.key, initialDraft(spec, settings.values[spec.key])])));

    const [removed, setRemoved] = useState<ReadonlySet<string>>(() => new Set<string>());
    const [problem, setProblem] = useState<string | undefined>();

    const save = useMutation({
        mutationFn: (values: Record<string, unknown>) => unwrap(api.PUT(
            "/workspaces/{workspaceId}/extensions/activations/{activationId}/settings",
            {
                params: {path: {workspaceId: id, activationId: activation.id}},
                body: {revision: settings.revision, values},
            },
        )),
        onSuccess: async updated => {
            client.setQueryData(activationSettingsQuery(id, activation.id).queryKey, updated);
            await client.invalidateQueries({queryKey: workspaceExtensionsKey(id)});
            announce("Settings saved");
        },
    });

    function update(key: string, value: SettingValue): void {
        setProblem(undefined);
        setDraft(previous => ({...previous, [key]: value}));
    }

    function toggleRemove(key: string, remove: boolean): void {
        setProblem(undefined);

        setRemoved(previous => {
            const next = new Set(previous);

            if (remove) {
                next.add(key);
            } else {
                next.delete(key);
            }

            return next;
        });
    }

    function submit(event: FormEvent): void {
        event.preventDefault();

        if (!editable || save.isPending) {
            return;
        }

        const values: Record<string, unknown> = {};

        for (const spec of specs) {
            const current: SettingValue = draft[spec.key] ?? (spec.kind === "boolean" ? false : "");

            if (spec.secret) {
                if (removed.has(spec.key)) {
                    values[spec.key] = null;
                } else if (typeof current === "string" && current !== "") {
                    values[spec.key] = current;
                }

                continue;
            }

            const original: SettingValue = originalDraft(spec, settings.values);

            if (current === original) {
                continue;
            }

            const parsed = parseValue(spec, current);

            if ("error" in parsed) {
                setProblem(`${spec.label}: ${parsed.error}`);

                return;
            }

            values[spec.key] = parsed.value;
        }

        if (Object.keys(values).length === 0) {
            setProblem("Change a value before saving.");

            return;
        }

        save.mutate(values);
    }

    if (specs.length === 0) {
        return <p className="text-ink-soft">This plugin has no settings.</p>;
    }

    return (
        <form onSubmit={submit} className="grid max-w-2xl gap-5">
            {specs.map(spec => {
                const value: SettingValue = draft[spec.key] ?? (spec.kind === "boolean" ? false : "");
                const stored: boolean = settings.secretSet[spec.key] === true;
                const marks: string[] = [];

                if (spec.required) {
                    marks.push("Required");
                }

                if (spec.hasDefault && !spec.secret) {
                    marks.push(`Default: ${formatDefault(spec.defaultValue)}`);
                }

                if (spec.minimum !== undefined && spec.maximum !== undefined) {
                    marks.push(`From ${spec.minimum} to ${spec.maximum}`);
                }

                marks.push(spec.secret ? "Write-only" : "Stored in plain text");

                const hintText: string = [spec.description, ...marks]
                    .filter(part => part !== "")
                    .map(part => part.endsWith(".") ? part : `${part}.`)
                    .join(" ");

                return (
                    <div key={spec.key} className="grid gap-1.5">
                        {spec.kind === "boolean" ? (
                            <Checkbox
                                label={<span className="font-medium">{spec.label}</span>}
                                note={hintText}
                                checked={value === true}
                                disabled={!editable}
                                onChange={checked => update(spec.key, checked)}
                            />
                        ) : spec.options !== undefined && spec.options.length > 0 ? (
                            <Field
                                label={spec.label}
                                hint={hintText}
                            >
                                {links => (
                                    <Select
                                        {...links}
                                        value={typeof value === "string" ? value : ""}
                                        disabled={!editable}
                                        onChange={event => update(spec.key, event.target.value)}
                                    >
                                        {!spec.required && <option value="">Use the default</option>}
                                        {spec.options?.map(option => (
                                            <option key={option} value={option}>{option}</option>
                                        ))}
                                    </Select>
                                )}
                            </Field>
                        ) : (
                            <Field
                                label={spec.label}
                                hint={hintText}
                            >
                                {links => (
                                    <Input
                                        {...links}
                                        type={inputType(spec)}
                                        autoComplete="new-password"
                                        value={typeof value === "string" ? value : String(value ?? "")}
                                        placeholder={spec.secret
                                            ? stored ? "Enter a new value to replace the stored one" : "Enter a value"
                                            : spec.hasDefault ? formatDefault(spec.defaultValue) : undefined}
                                        min={spec.minimum}
                                        max={spec.maximum}
                                        step={spec.kind === "integer" ? 1 : undefined}
                                        disabled={!editable}
                                        onChange={event => update(spec.key, event.target.value)}
                                    />
                                )}
                            </Field>
                        )}
                        {spec.secret && (
                            <div className="grid gap-1.5 pl-0">
                                <p className={`text-note ${stored ? "text-gain" : "text-ink-mute"}`}>
                                    {stored
                                        ? "A value is stored. It is never shown again, and saving a new value "
                                            + "replaces it."
                                        : "No value is stored yet."}
                                </p>
                                {editable && stored && (
                                    <Checkbox
                                        label="Remove the stored value"
                                        checked={removed.has(spec.key)}
                                        onChange={checked => toggleRemove(spec.key, checked)}
                                    />
                                )}
                            </div>
                        )}
                    </div>
                );
            })}
            <Refusal error={problem ?? save.error} />
            {editable ? (
                <div>
                    <Button type="submit" tone="primary" busy={save.isPending}>Save settings</Button>
                </div>
            ) : (
                <Callout>Only someone who may manage this scope can change these settings.</Callout>
            )}
        </form>
    );
}

/** Settings of one activation. Secret settings are write-only and never displayed. */
export function ActivationSettingsPanel(
    {activation}: {readonly activation: Schema<"ExtensionActivation">},
): ReactElement {
    const {id, can} = useWorkspace();
    const settings = useQuery(activationSettingsQuery(id, activation.id));
    const editable: boolean = can("scope.manage", {scopeId: activation.scopeId});

    if (settings.error !== null && settings.data === undefined) {
        return <Failure error={settings.error} subject="the plugin settings" retry={settings.refetch} />;
    }

    if (settings.data === undefined) {
        return <Pending rows={3} label="Loading settings" />;
    }

    return (
        <SettingsForm
            key={settings.data.revision}
            activation={activation}
            settings={settings.data}
            editable={editable}
        />
    );
}
