import type {ReactElement} from "react";

import {Checkbox, Choice, Field, Input, Textarea, type ChoiceOption} from "@/ui/field";

import {
    DEFAULT_TIMEOUT,
    describeProcedure,
    listHidden,
    type ProcedureDraft,
    type ProcedureMode,
    type ProcedureName,
} from "./procedure-drafts";
import {findOrigin, resolveWorkload, type Contribution, type Origin} from "./workload-layers";
import {writePeriod} from "./workload-values";

interface Description {
    readonly label: string;
    readonly absent: string;
    readonly consequence: string;
    readonly script: string;
}

const DESCRIPTIONS: Readonly<Record<ProcedureName, Description>> = {
    install: {
        label: "Installation",
        absent: "Nothing is installed. The application consists of its image and its configured files.",
        consequence: "It runs before the first start, and again whenever its script, image, or variables change. The "
            + "previous release keeps running until it succeeds. If it fails, the files stay as they were.",
        script: "It starts in an empty directory, and whatever it leaves there becomes part of the application.",
    },
    upgrade: {
        label: "Upgrade",
        absent: "Nothing runs between two releases.",
        consequence: "It runs once for each release that changes something, after the new files are in place and "
            + "before the application starts. If it fails, the previous files return, but Runtime cannot undo what it "
            + "did to the data.",
        script: "It works on the application's real files and volumes while the application is stopped.",
    },
};

interface ProcedureProps {
    readonly name: ProcedureName;
    readonly draft: ProcedureDraft;
    readonly problems: Readonly<Record<string, string>>;
    readonly inherited: readonly Contribution[];
    readonly onChange: (draft: ProcedureDraft) => void;
}

export function ProcedureSection({name, draft, problems, inherited, onChange}: ProcedureProps): ReactElement {
    const {label, absent, consequence} = DESCRIPTIONS[name];
    const origin: Origin | undefined = findOrigin(inherited, [name]);

    const options: readonly ChoiceOption<ProcedureMode>[] = origin === undefined
        ? [{value: "inherit", label: "None"}, {value: "custom", label: "Run a script"}]
        : [{value: "inherit", label: "Inherit"}, {value: "none", label: "None"}, {value: "custom", label: "Change"}];

    return (
        <div className="grid grid-cols-[minmax(0,1fr)] gap-4">
            <Choice
                label={label}
                value={draft.mode}
                options={options}
                onChange={mode => onChange({...draft, mode})}
            />
            {draft.mode !== "custom" && (
                <p className="break-words text-ink-mute">
                    {draft.mode === "inherit" && origin !== undefined
                        ? `${describeProcedure(origin.value)}, as ${origin.label} sets.`
                        : absent}
                </p>
            )}
            {draft.mode === "custom" && (
                <>
                    <p className="text-ink-soft">{consequence}</p>
                    <ProcedureFields
                        name={name}
                        draft={draft}
                        problems={problems}
                        inherited={inherited}
                        onChange={onChange}
                    />
                </>
            )}
        </div>
    );
}

function ProcedureFields({name, draft, problems, inherited, onChange}: ProcedureProps): ReactElement {
    const {image = "", [name]: procedure} = resolveWorkload(inherited);
    const hidden: readonly string[] = listHidden(procedure);

    return (
        <>
            <Field label="Script" hint={DESCRIPTIONS[name].script} error={problems["script"]}>
                {links => (
                    <Textarea
                        {...links}
                        code
                        rows={8}
                        wrap="off"
                        value={draft.script}
                        onChange={event => onChange({...draft, script: event.target.value})}
                    />
                )}
            </Field>
            <div className="grid gap-x-8 gap-y-4 sm:grid-cols-2">
                <Field
                    label="Command"
                    hint={"The shell and its options with a script, or the program and its arguments. Leave it empty "
                        + "to use /bin/sh with a script. Quote arguments that contain spaces."}
                    error={problems["command"]}
                >
                    {links => (
                        <Input
                            {...links}
                            code
                            placeholder="/bin/sh"
                            value={draft.command}
                            onChange={event => onChange({...draft, command: event.target.value})}
                        />
                    )}
                </Field>
                <Field
                    label="User"
                    hint={"A numeric user, or user and group joined by a colon, such as 1000 or 1000:1000. Leave it "
                        + "empty to use the application's user with its image, or the image's own user."}
                    error={problems["user"]}
                >
                    {links => (
                        <Input
                            {...links}
                            code
                            placeholder="0:0"
                            value={draft.user}
                            onChange={event => onChange({...draft, user: event.target.value})}
                        />
                    )}
                </Field>
            </div>
            <Field
                label="Variables"
                hint={hidden.length === 0
                    ? "One on each line, as NAME=value. A value can refer to a variable of the configuration as "
                        + "${name}. The script reads them from its environment."
                    : `One on each line, as NAME=value. The JSON view also shows ${hidden.join(", ")}, which has more `
                        + "than one line."}
                error={problems["environment"]}
            >
                {links => (
                    <Textarea
                        {...links}
                        code
                        rows={3}
                        wrap="off"
                        value={draft.environment}
                        onChange={event => onChange({...draft, environment: event.target.value})}
                    />
                )}
            </Field>
            <p className="text-ink-mute">
                If you set any limit here, it replaces the application's limits for this procedure.
            </p>
            <div className="grid gap-x-8 gap-y-4 sm:grid-cols-2">
                <Field label="Image" hint="Leave it empty to use the application's image." error={problems["image"]}>
                    {links => (
                        <Input
                            {...links}
                            code
                            placeholder={typeof image === "string" ? image : ""}
                            value={draft.image}
                            onChange={event => onChange({...draft, image: event.target.value})}
                        />
                    )}
                </Field>
                <Field
                    label="Time limit"
                    hint={`It counts as failed afterwards. The default is ${writePeriod(DEFAULT_TIMEOUT)}.`}
                    error={problems["period"]}
                >
                    {links => (
                        <Input
                            {...links}
                            placeholder={writePeriod(DEFAULT_TIMEOUT)}
                            value={draft.period}
                            onChange={event => onChange({...draft, period: event.target.value})}
                        />
                    )}
                </Field>
                <Field
                    label="Memory limit"
                    hint="Leave it empty to use the limits of the application."
                    error={problems["memory"]}
                >
                    {links => (
                        <Input
                            {...links}
                            placeholder="2 GiB"
                            value={draft.memory}
                            onChange={event => onChange({...draft, memory: event.target.value})}
                        />
                    )}
                </Field>
                <Field
                    label="CPU limit"
                    hint="In cores, such as 0.5. Leave it empty to use the limits of the application."
                    error={problems["cpu"]}
                >
                    {links => (
                        <Input
                            {...links}
                            placeholder="0.5"
                            value={draft.cpu}
                            onChange={event => onChange({...draft, cpu: event.target.value})}
                        />
                    )}
                </Field>
                {name === "install" && (
                    <Field
                        label="Disk limit"
                        hint="An installation that writes more than this fails."
                        error={problems["disk"]}
                    >
                        {links => (
                            <Input
                                {...links}
                                placeholder="10 GiB"
                                value={draft.disk}
                                onChange={event => onChange({...draft, disk: event.target.value})}
                            />
                        )}
                    </Field>
                )}
            </div>
            {name === "upgrade" && (
                <Checkbox
                    label="It can safely run again"
                    note="It then starts again if an interruption leaves the outcome unknown. Otherwise the deployment
                        fails."
                    checked={draft.repeatable}
                    onChange={repeatable => onChange({...draft, repeatable})}
                />
            )}
        </>
    );
}
