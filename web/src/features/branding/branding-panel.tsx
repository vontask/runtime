import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, isCode, unwrap, type Schema} from "@/api/client";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Field, Input, Textarea} from "@/ui/field";
import {Callout, Failure, Pending, Refusal} from "@/ui/notice";
import {Section} from "@/ui/page";
import {useToast} from "@/ui/toast";

import {BrandingPreview} from "./branding-preview";
import {brandingQuery, DEFAULT_APPLICATION_NAME, DEFAULT_SHORT_NAME} from "./branding";
import {
    brandingDraftChanged,
    buildBrandingPut,
    draftBranding,
    draftProblems,
    type BrandingDraft,
} from "./branding-form";
import {ColourField} from "./colour-field";
import {ImageField, type BrandingImageSlot} from "./image-field";
import {
    DEFAULT_ACCENT,
    adjustmentNote,
    deriveBrandingTokens,
    type DerivedScheme,
} from "./tokens";

const MAX_IMAGE_BYTES = 512 << 10;

const IMAGE_SLOTS: readonly {
    readonly kind: BrandingImageSlot;
    readonly title: string;
    readonly description: string;
}[] = [
    {
        kind: "logoLight",
        title: "Logo on light backgrounds",
        description: "Shown on the rail in the light theme.",
    },
    {
        kind: "logoDark",
        title: "Logo on dark backgrounds",
        description: "Shown on the rail in the dark theme.",
    },
    {
        kind: "mark",
        title: "Square mark",
        description: "Used where a square fits. The built-in mark returns if it fails to load.",
    },
    {
        kind: "favicon",
        title: "Favicon",
        description: "Shown in the browser tab and bookmarks.",
    },
];

function imageFor(saved: Schema<"Branding">, kind: BrandingImageSlot): Schema<"BrandingImage"> | undefined {
    switch (kind) {
        case "logoLight":
            return saved.logoLight;
        case "logoDark":
            return saved.logoDark;
        case "mark":
            return saved.mark;
        case "favicon":
            return saved.favicon;
    }
}

/** Installation branding: names, colours, support details, images, and a live preview of both themes. */
export function BrandingPanel(): ReactElement {
    const result = useQuery(brandingQuery);

    if (result.data === undefined && result.error !== null) {
        return <Failure error={result.error} subject="the branding" retry={result.refetch} />;
    }

    if (result.data === undefined) {
        return <Pending rows={6} />;
    }

    return <BrandingEditor saved={result.data} />;
}

function BrandingEditor({saved}: {readonly saved: Schema<"Branding">}): ReactElement {
    const [draft, setDraft] = useState<BrandingDraft>(() => draftBranding(saved));
    const [confirmReset, setConfirmReset] = useState(false);
    const [conflict, setConflict] = useState(false);
    const [uploadSlot, setUploadSlot] = useState<BrandingImageSlot | undefined>();
    const [imageProblems, setImageProblems] = useState<Readonly<Partial<Record<BrandingImageSlot, string>>>>({});
    const client = useQueryClient();
    const announce = useToast();
    const problems = draftProblems(draft);
    const changed: boolean = brandingDraftChanged(draft, saved);
    const blocked: boolean = Object.keys(problems).length > 0;

    const save = useMutation({
        mutationFn: () => unwrap(api.PUT("/branding", {body: buildBrandingPut(draft, saved.revision)})),
        onSuccess: updated => {
            client.setQueryData(brandingQuery.queryKey, updated);
            setDraft(draftBranding(updated));
            setConflict(false);
            announce("Branding saved");
        },
        onError: error => {
            if (isCode(error, "branding_changed")) {
                setConflict(true);
            }
        },
    });

    const upload = useMutation({
        mutationFn: (input: {readonly kind: BrandingImageSlot; readonly file: File}) =>
            unwrap(api.PUT("/branding/images/{kind}", {
                params: {path: {kind: input.kind}},
                headers: {"Content-Type": "application/octet-stream"},
                // The schema calls binary content a string.
                body: input.file as unknown as string,
                bodySerializer: body => body,
            })),
        onSuccess: updated => {
            client.setQueryData(brandingQuery.queryKey, updated);
            announce("Image uploaded");
        },
    });

    const remove = useMutation({
        mutationFn: (kind: BrandingImageSlot) =>
            unwrap(api.DELETE("/branding/images/{kind}", {params: {path: {kind}}})),
        onSuccess: updated => {
            client.setQueryData(brandingQuery.queryKey, updated);
            announce("Image removed");
        },
    });

    const reset = useMutation({
        mutationFn: () => unwrap(api.POST("/branding/reset")),
        onSuccess: updated => {
            client.setQueryData(brandingQuery.queryKey, updated);
            setDraft(draftBranding(updated));
            setConflict(false);
            setConfirmReset(false);
            announce("Branding reset to defaults");
        },
    });

    function update<K extends keyof BrandingDraft>(key: K, value: BrandingDraft[K]): void {
        setDraft(previous => ({...previous, [key]: value}));
    }

    function chooseImage(kind: BrandingImageSlot, file: File): void {
        setImageProblems(previous => ({...previous, [kind]: undefined}));

        if (file.size === 0) {
            setImageProblems(previous => ({...previous, [kind]: "The image is empty."}));

            return;
        }

        if (file.size > MAX_IMAGE_BYTES) {
            setImageProblems(previous => ({...previous, [kind]: "The image is larger than 512 KiB."}));

            return;
        }

        setUploadSlot(kind);
        upload.mutate({kind, file});
    }

    function removeImage(kind: BrandingImageSlot): void {
        setImageProblems(previous => ({...previous, [kind]: undefined}));
        remove.mutate(kind);
    }

    function imageError(kind: BrandingImageSlot): unknown {
        const local: string | undefined = imageProblems[kind];

        if (local !== undefined) {
            return new Error(local);
        }

        if (upload.isError && upload.variables?.kind === kind) {
            return upload.error;
        }

        if (remove.isError && remove.variables === kind) {
            return remove.error;
        }

        return undefined;
    }

    async function reloadLatest(): Promise<void> {
        try {
            const latest: Schema<"Branding"> = await client.fetchQuery({...brandingQuery, staleTime: 0});

            setDraft(draftBranding(latest));
            setConflict(false);
            save.reset();
        } catch {
            announce("The latest branding could not be loaded. Try again.", true);
        }
    }

    const lightFeedback: DerivedScheme | undefined = deriveBrandingTokens(
        draft.lightIsCustom ? draft.accentLight.trim() : DEFAULT_ACCENT,
    ).light;

    const darkFeedback: DerivedScheme | undefined = deriveBrandingTokens(
        undefined,
        draft.darkIsCustom ? draft.accentDark.trim() : DEFAULT_ACCENT,
    ).dark;

    return (
        <>
            <div className="grid gap-8 xl:grid-cols-[minmax(0,1fr)_minmax(0,1.1fr)] xl:items-start 2xl:grid-cols-[minmax(0,40rem)_minmax(0,1fr)]">
                <form
                    className="min-w-0"
                    onSubmit={event => {
                        event.preventDefault();
                        save.mutate();
                    }}
                >
                    <Section
                        title="Identity"
                        note="These apply to the whole installation. Every field is optional, and an empty field uses
                            the product default."
                    >
                        <div className="grid max-w-2xl gap-4">
                            <Field
                                label="Application name"
                                hint={"Shown in the shell, sign-in and setup pages, and the browser title. "
                                    + `The default is ${DEFAULT_APPLICATION_NAME}.`}
                                error={problems["applicationName"]}
                            >
                                {links => (
                                    <Input
                                        {...links}
                                        maxLength={80}
                                        placeholder={DEFAULT_APPLICATION_NAME}
                                        value={draft.applicationName}
                                        onChange={event => update("applicationName", event.target.value)}
                                    />
                                )}
                            </Field>
                            <Field
                                label="Short name"
                                hint={"Used where space is tight. Empty uses the application name, or "
                                    + `${DEFAULT_SHORT_NAME} for the default application name.`}
                                error={problems["shortName"]}
                            >
                                {links => (
                                    <Input
                                        {...links}
                                        maxLength={40}
                                        placeholder={DEFAULT_SHORT_NAME}
                                        value={draft.shortName}
                                        onChange={event => update("shortName", event.target.value)}
                                    />
                                )}
                            </Field>
                            <div className="grid gap-4 sm:grid-cols-2">
                                <Field
                                    label="Support link"
                                    hint="An HTTP or HTTPS address shown beside sign-in."
                                    error={problems["supportUrl"]}
                                >
                                    {links => (
                                        <Input
                                            {...links}
                                            type="url"
                                            inputMode="url"
                                            maxLength={2048}
                                            placeholder="https://support.example.com"
                                            value={draft.supportUrl}
                                            onChange={event => update("supportUrl", event.target.value)}
                                        />
                                    )}
                                </Field>
                                <Field
                                    label="Support link label"
                                    hint="The text people click. Empty uses Support."
                                    error={problems["supportLabel"]}
                                >
                                    {links => (
                                        <Input
                                            {...links}
                                            maxLength={80}
                                            placeholder="Support"
                                            disabled={draft.supportUrl.trim() === ""}
                                            value={draft.supportLabel}
                                            onChange={event => update("supportLabel", event.target.value)}
                                        />
                                    )}
                                </Field>
                            </div>
                            <Field
                                label="Sign-in message"
                                hint="Plain text shown above the sign-in form. New lines are kept."
                                error={problems["signInMessage"]}
                            >
                                {links => (
                                    <Textarea
                                        {...links}
                                        rows={3}
                                        maxLength={500}
                                        placeholder="Optional message for people signing in."
                                        value={draft.signInMessage}
                                        onChange={event => update("signInMessage", event.target.value)}
                                    />
                                )}
                            </Field>
                        </div>
                    </Section>

                    <Section
                        title="Colours"
                        note="Each theme has its own accent. Hover, subtle, and foreground tones are derived from it,
                            and adjusted when needed so that text keeps WCAG AA contrast."
                    >
                        <div className="grid max-w-2xl gap-6">
                            <ColourField
                                scheme="light"
                                label="Accent colour for the light theme"
                                hint="Buttons, links, selection, and highlights on light backgrounds."
                                value={draft.accentLight}
                                custom={draft.lightIsCustom}
                                derived={lightFeedback}
                                note={adjustmentNote("light", lightFeedback)}
                                error={problems["accentLight"]}
                                onValue={value => {
                                    setDraft(previous => ({
                                        ...previous, accentLight: value, lightIsCustom: true,
                                    }));
                                }}
                                onReset={() => {
                                    setDraft(previous => ({
                                        ...previous, accentLight: DEFAULT_ACCENT, lightIsCustom: false,
                                    }));
                                }}
                            />
                            <ColourField
                                scheme="dark"
                                label="Accent colour for the dark theme"
                                hint="Buttons, links, selection, and highlights on dark backgrounds."
                                value={draft.accentDark}
                                custom={draft.darkIsCustom}
                                derived={darkFeedback}
                                note={adjustmentNote("dark", darkFeedback)}
                                error={problems["accentDark"]}
                                onValue={value => {
                                    setDraft(previous => ({
                                        ...previous, accentDark: value, darkIsCustom: true,
                                    }));
                                }}
                                onReset={() => {
                                    setDraft(previous => ({
                                        ...previous, accentDark: DEFAULT_ACCENT, darkIsCustom: false,
                                    }));
                                }}
                            />
                        </div>
                    </Section>

                    <Section
                        title="Images"
                        note={"PNG, WebP, SVG, or ICO up to 512 KiB, recognised by content. Drag a file onto a card or "
                            + "choose one. SVG images with scripts, event handlers, foreignObject, or external "
                            + "references are refused."}
                    >
                        <div className="grid max-w-2xl gap-3 sm:grid-cols-2">
                            {IMAGE_SLOTS.map(slot => (
                                <ImageField
                                    key={slot.kind}
                                    kind={slot.kind}
                                    title={slot.title}
                                    description={slot.description}
                                    image={imageFor(saved, slot.kind)}
                                    busy={(upload.isPending && uploadSlot === slot.kind)
                                        || (remove.isPending && remove.variables === slot.kind)}
                                    error={imageError(slot.kind)}
                                    onChoose={file => chooseImage(slot.kind, file)}
                                    onRemove={() => removeImage(slot.kind)}
                                />
                            ))}
                        </div>
                    </Section>

                    <div className="mt-8 grid max-w-2xl gap-3">
                        {conflict && (
                            <Callout tone="warning">
                                <p>
                                    Somebody changed the branding since you read it. Load their version, then make your
                                    change again.
                                </p>
                                <Button small className="mt-2" icon="restart" onClick={() => void reloadLatest()}>
                                    Load the latest branding
                                </Button>
                            </Callout>
                        )}
                        {!conflict && <Refusal error={save.error} />}
                        <div className="flex flex-wrap items-center gap-3">
                            <Button type="submit" tone="primary" busy={save.isPending} disabled={!changed || blocked}>
                                Save changes
                            </Button>
                            <Button tone="danger" icon="revert" onClick={() => setConfirmReset(true)}>
                                Reset to defaults
                            </Button>
                            <span className="text-note text-ink-mute">
                                {changed ? "Unsaved changes" : "Everything is saved"}
                            </span>
                        </div>
                    </div>
                </form>

                <div className="min-w-0 xl:sticky xl:top-4 xl:max-h-[calc(100dvh-2rem)] xl:overflow-y-auto xl:pr-1">
                    <Section
                        title="Live preview"
                        note="Both themes update as you type, before anything is saved."
                    >
                        <BrandingPreview draft={draft} />
                    </Section>
                </div>
            </div>

            <Dialog
                open={confirmReset}
                title="Reset branding to defaults?"
                summary="This replaces the name, colours, support link, sign-in message, and every uploaded image."
                onClose={() => {
                    setConfirmReset(false);
                    reset.reset();
                }}
            >
                <Form
                    action="Reset to defaults"
                    tone="danger"
                    busy={reset.isPending}
                    error={reset.error}
                    onSubmit={() => reset.mutate()}
                    onCancel={() => {
                        setConfirmReset(false);
                        reset.reset();
                    }}
                >
                    <p>
                        The product's default name, azure accent, and built-in mark return, and all branding images are
                        removed. People see the change the next time their page loads.
                    </p>
                </Form>
            </Dialog>
        </>
    );
}
