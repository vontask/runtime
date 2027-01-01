import {useMutation, useQuery} from "@tanstack/react-query";
import {useEffect, useRef, useState} from "react";
import type {ReactElement} from "react";

import {api, ApiError, unwrap, type Schema} from "@/api/client";
import {Button} from "@/ui/button";
import {CodeView} from "@/ui/code";
import {Failure, Pending, Refusal} from "@/ui/notice";
import {Section} from "@/ui/page";
import {useToast} from "@/ui/toast";

import {extensionThemesQuery, useExtensionRefresh} from "../extension-queries";
import {
    EDITOR_TOKENS,
    TOKEN_GROUPS,
    contrastReadings,
    formatRatio,
    pickerValue,
    productDefaultTokens,
} from "./contrast";
import {ThemePreview} from "./theme-preview";
import {useThemePreview} from "./theme-provider";
import type {ThemeTokenMap} from "./theme-state";

type EditorMode = "light" | "dark";

function seeded(mode: EditorMode, initial: Schema<"ExtensionTheme"> | undefined): Record<string, string> {
    const defaults: Record<string, string> = productDefaultTokens(mode);
    const previous: ThemeTokenMap | undefined = mode === "light" ? initial?.light : initial?.dark;

    return {...defaults, ...(previous ?? {})};
}

function problemsIn(error: unknown): readonly Schema<"ExtensionCSSProblem">[] {
    if (error instanceof ApiError && Array.isArray(error.details["problems"])) {
        return (error.details["problems"] as unknown[]).filter((item): item is Schema<"ExtensionCSSProblem"> =>
            typeof item === "object" && item !== null && typeof (item as Record<string, unknown>)["line"] === "number"
            && typeof (item as Record<string, unknown>)["message"] === "string");
    }

    return [];
}

/** Loads the theme list, then edits the latest custom version, or the product defaults when none exists. */
export function ThemeEditor(): ReactElement {
    const themes = useQuery(extensionThemesQuery);

    if (themes.data === undefined && themes.error !== null) {
        return <Failure error={themes.error} subject="the installed themes" retry={themes.refetch} />;
    }

    if (themes.data === undefined) {
        return <Pending rows={5} label="Loading the theme editor" />;
    }

    const custom: Schema<"ExtensionTheme"> | undefined = themes.data.find(theme => theme.custom);

    return <ThemeEditorForm key={custom?.versionId ?? "product-defaults"} initial={custom} />;
}

function ThemeEditorForm({initial}: {readonly initial: Schema<"ExtensionTheme"> | undefined}): ReactElement {
    const [light, setLight] = useState<Record<string, string>>(() => seeded("light", initial));
    const [dark, setDark] = useState<Record<string, string>>(() => seeded("dark", initial));
    const [css, setCss] = useState<string>(() => initial?.sourceCss ?? initial?.css ?? "");
    const [problems, setProblems] = useState<readonly Schema<"ExtensionCSSProblem">[]>([]);
    const [validatedCss, setValidatedCss] = useState<string | undefined>(() => (css.trim() === "" ? "" : undefined));

    const [validation, setValidation] = useState<"checking" | "valid" | "invalid" | "error">(() =>
        css.trim() === "" ? "valid" : "checking");

    const [validateError, setValidateError] = useState<unknown>(undefined);
    const [epoch, setEpoch] = useState(0);
    const sequence = useRef(0);
    const {startDraft, endDraft} = useThemePreview();
    const refresh = useExtensionRefresh();
    const announce = useToast();

    const expected: Schema<"ExtensionCustomTheme"> = initial === undefined
        ? {}
        : {light: initial.light, dark: initial.dark, css: initial.sourceCss ?? initial.css ?? ""};

    const validate = useMutation({
        mutationFn: (input: {readonly css: string; readonly seq: number}) =>
            unwrap(api.POST("/extensions/themes/validate", {body: {css: input.css}})),
        onSuccess: (result, input) => {
            if (input.seq !== sequence.current) {
                return;
            }

            if (result.valid) {
                setValidatedCss(result.css ?? "");
                setProblems([]);
                setValidation("valid");
            } else {
                setValidatedCss(undefined);
                setProblems(result.problems);
                setValidation("invalid");
            }
        },
        onError: (error, input) => {
            if (input.seq !== sequence.current) {
                return;
            }

            setValidatedCss(undefined);
            setProblems([]);
            setValidation("error");
            setValidateError(error);
        },
    });

    useEffect(() => {
        sequence.current += 1;

        const current: number = sequence.current;

        if (css.trim() === "") {
            return;
        }

        const timer = setTimeout(() => {
            validate.mutate({css, seq: current});
        }, 350);

        return () => clearTimeout(timer);
        // The mutation object changes identity between renders while mutate is stable.
        // eslint-disable-next-line react-hooks/exhaustive-deps
    }, [css]);

    useEffect(() => {
        startDraft({
            name: "Custom theme draft",
            packageId: "local/custom-theme",
            light,
            dark,
            css: validatedCss ?? "",
        });
    }, [light, dark, validatedCss, startDraft]);

    useEffect(() => () => endDraft(), [endDraft]);

    const save = useMutation({
        mutationFn: () => unwrap(api.POST("/extensions/themes/custom", {body: {light, dark, css}})),
        onSuccess: async created => {
            setProblems([]);
            await refresh();
            announce(`Saved ${created.name} version ${created.version}`);
        },
    });

    const saveProblems: readonly Schema<"ExtensionCSSProblem">[] = problemsIn(save.error);
    const shownProblems: readonly Schema<"ExtensionCSSProblem">[] = saveProblems.length > 0 ? saveProblems : problems;

    const changed: boolean = JSON.stringify({light, dark, css}) !== JSON.stringify({
        light: initial === undefined ? {} : initial.light,
        dark: initial === undefined ? {} : initial.dark,
        css: expected.css ?? "",
    });

    function updateToken(mode: EditorMode, name: string, value: string): void {
        if (mode === "light") {
            setLight(previous => ({...previous, [name]: value}));
        } else {
            setDark(previous => ({...previous, [name]: value}));
        }
    }

    function changeCss(value: string): void {
        const empty: boolean = value.trim() === "";

        setValidatedCss(empty ? "" : undefined);
        setProblems([]);
        setValidateError(undefined);
        setValidation(empty ? "valid" : "checking");
        save.reset();
        setCss(value);
    }

    function resetDefaults(): void {
        setLight(productDefaultTokens("light"));
        setDark(productDefaultTokens("dark"));
        setCss("");
        setValidatedCss("");
        setProblems([]);
        setValidation("valid");
        setEpoch(previous => previous + 1);
        save.reset();
    }

    const draft = {light, dark};

    return (
        <div className="grid gap-8 2xl:grid-cols-[minmax(0,1fr)_minmax(0,25rem)] 2xl:items-start">
            <div className="min-w-0">
                <Section
                    title="Theme editor"
                    note={"Edit the tokens and CSS of the custom theme. Changes are previewed only in this browser "
                        + "until you save them as a new version of local/custom-theme."}
                    actions={<Button small tone="quiet" onClick={resetDefaults}>Reset to product defaults</Button>}
                >
                    <div className="grid gap-6 lg:grid-cols-2">
                        {(["light", "dark"] as const).map(mode => (
                            <TokenColumn
                                key={mode}
                                mode={mode}
                                tokens={mode === "light" ? light : dark}
                                onChange={(name, value) => updateToken(mode, name, value)}
                            />
                        ))}
                    </div>
                </Section>

                <Section
                    title="Stylesheet"
                    note={"Optional CSS for the custom theme. @import and remote URLs are refused; image and font "
                        + "URLs must be local files or allowed data URLs. The preview uses the stylesheet only after "
                        + "the server accepts it."}
                >
                    <div key={epoch}>
                        <CodeView
                            label="Theme CSS"
                            path="theme.css"
                            value={css}
                            onChange={changeCss}
                        />
                    </div>
                    <div className="mt-3 grid gap-2" aria-live="polite">
                        {validation === "checking" && (
                            <p role="status" className="text-note text-ink-mute">Checking the stylesheet with the server…</p>
                        )}
                        {validation === "valid" && (
                            <p role="status" className="text-note text-ink-soft">Stylesheet accepted by the server. The live preview uses it.</p>
                        )}
                        {validation === "error" && <Refusal error={validateError} />}
                        {shownProblems.length > 0 && (
                            <div role="alert" className="rounded-sm bg-fail-wash px-3 py-2 text-fail">
                                <p className="font-medium">
                                    {`The server refused this stylesheet (${String(shownProblems.length)} `}
                                    {shownProblems.length === 1 ? "problem)" : "problems)"}
                                </p>
                                <ul className="mt-1.5 grid gap-1 text-note">
                                    {shownProblems.map((problem, index) => (
                                        <li key={`${String(problem.line)}-${String(index)}`} className="flex gap-2">
                                            <span className="shrink-0 font-mono">Line {problem.line}</span>
                                            <span className="min-w-0 break-words">{problem.message}</span>
                                        </li>
                                    ))}
                                </ul>
                            </div>
                        )}
                    </div>
                </Section>

                <div className="mt-8 grid gap-3">
                    {save.isError && saveProblems.length === 0 && <Refusal error={save.error} />}
                    <div className="flex flex-wrap items-center gap-3">
                        <Button
                            tone="primary"
                            busy={save.isPending}
                            disabled={!changed || validation !== "valid"}
                            onClick={() => save.mutate()}
                        >
                            Save as new version
                        </Button>
                        <span className="text-note text-ink-mute">
                            {changed ? "Unsaved changes" : "Everything is saved"}
                            {validation === "invalid" ? " · fix the stylesheet problems before saving" : ""}
                        </span>
                    </div>
                </div>
            </div>

            <div
                tabIndex={0}
                aria-label="Live preview and contrast feedback"
                className="grid min-w-0 gap-6 2xl:sticky 2xl:top-4 2xl:max-h-[calc(100dvh-2rem)] 2xl:overflow-y-auto 2xl:pr-1"
            >
                <Section title="Live preview" note="Both modes update as you edit, in this browser only.">
                    <ThemePreview theme={draft} />
                </Section>
                <Section
                    title="Contrast feedback"
                    note={"WCAG AA needs at least 4.5 : 1 for ordinary text and 3 : 1 for large text and interface "
                        + "parts."}
                >
                    <div className="grid gap-6 sm:grid-cols-2 2xl:grid-cols-1">
                        {(["light", "dark"] as const).map(mode => (
                            <ContrastColumn key={mode} mode={mode} tokens={mode === "light" ? light : dark} />
                        ))}
                    </div>
                </Section>
            </div>
        </div>
    );
}

interface TokenColumnProps {
    readonly mode: EditorMode;
    readonly tokens: ThemeTokenMap;
    readonly onChange: (name: string, value: string) => void;
}

function TokenColumn({mode, tokens, onChange}: TokenColumnProps): ReactElement {
    const headingId: string = `${mode}-tokens-heading`;

    return (
        <div
            role="group"
            aria-labelledby={headingId}
            className="min-w-0 rounded-md bg-raised p-3 inset-ring inset-ring-rule"
        >
            <p id={headingId} className="mb-2 text-note font-semibold text-ink">
                {mode === "light" ? "Light tokens" : "Dark tokens"}
            </p>
            <div className="grid gap-3">
                {TOKEN_GROUPS.map(group => (
                    <div key={group}>
                        <p className="text-note font-medium text-ink-mute">{group}</p>
                        <div className="mt-1 grid gap-1">
                            {EDITOR_TOKENS.filter(token => token.group === group).map(token => {
                                const inputId: string = `${mode}-${token.name.slice(2)}`;

                                return (
                                    <div key={token.name} className="flex items-center gap-2">
                                        <label htmlFor={inputId} className="w-28 shrink-0 truncate font-mono text-tiny text-ink-soft">
                                            {token.name}
                                        </label>
                                        <input
                                            type="color"
                                            aria-label={`${token.name} ${mode} colour picker`}
                                            value={pickerValue(tokens[token.name])}
                                            onChange={event => onChange(token.name, event.target.value)}
                                            className="size-7 shrink-0 cursor-pointer rounded-xs bg-sunk p-0.5 inset-ring inset-ring-edge"
                                        />
                                        <input
                                            id={inputId}
                                            type="text"
                                            spellCheck={false}
                                            autoComplete="off"
                                            value={tokens[token.name] ?? ""}
                                            onChange={event => onChange(token.name, event.target.value)}
                                            maxLength={160}
                                            className="h-7 min-w-0 flex-1 rounded-xs bg-sunk px-2 font-mono text-tiny text-ink inset-ring inset-ring-edge placeholder:text-ink-mute focus-visible:inset-ring-2 focus-visible:inset-ring-here focus-visible:outline-none"
                                        />
                                    </div>
                                );
                            })}
                        </div>
                    </div>
                ))}
            </div>
        </div>
    );
}

function ContrastColumn({mode, tokens}: {readonly mode: EditorMode; readonly tokens: ThemeTokenMap}): ReactElement {
    const readings = contrastReadings(tokens);
    const failing: number = readings.filter(reading => !reading.passes).length;

    return (
        <div>
            <p className="text-note font-semibold text-ink">
                {mode === "light" ? "Light" : "Dark"}
                <span className={`ml-2 font-normal ${failing === 0 ? "text-ink-mute" : "text-warn"}`}>
                    {failing === 0 ? "All checks pass" : `${String(failing)} need attention`}
                </span>
            </p>
            <ul className="mt-1.5 grid gap-1.5">
                {readings.map(({check, ratio, passes}) => (
                    <li key={check.label} className="flex items-center gap-2 text-note">
                        <span
                            aria-hidden="true"
                            style={{color: tokens[check.foreground], backgroundColor: tokens[check.background]}}
                            className="grid size-6 shrink-0 place-items-center rounded-xs text-tiny font-semibold inset-ring inset-ring-rule"
                        >
                            Aa
                        </span>
                        <span className="min-w-0 flex-1">
                            <span className="block truncate text-ink-soft">{check.label}</span>
                            <span className="block font-mono text-tiny text-ink-mute">
                                {`${check.foreground} on ${check.background}`}
                            </span>
                        </span>
                        <span className={`shrink-0 text-right ${passes ? "text-ink-soft" : "text-warn"}`}>
                            <span className="block font-mono text-tiny">
                                {ratio === undefined ? "Unknown" : formatRatio(ratio)}
                            </span>
                            <span className="block text-tiny font-medium">
                                {ratio === undefined
                                    ? "Colour not recognised"
                                    : passes ? "Passes AA" : `Needs ${check.minimum}:1`}
                            </span>
                        </span>
                    </li>
                ))}
            </ul>
        </div>
    );
}
