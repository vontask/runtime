import {useRef, useState} from "react";
import type {DragEvent, ReactElement} from "react";

import type {Schema} from "@/api/client";
import {BrandMark} from "@/features/branding/brand-image";
import {Button, Spinner} from "@/ui/button";
import {Refusal} from "@/ui/notice";

export type BrandingImageSlot = Schema<"BrandingImageKind">;

interface ImageFieldProps {
    readonly kind: BrandingImageSlot;
    readonly title: string;
    readonly description: string;
    readonly image: Schema<"BrandingImage"> | undefined;
    readonly busy: boolean;
    readonly error: unknown;
    readonly onChoose: (file: File) => void;
    readonly onRemove: () => void;
}

function formatContentType(contentType: string): string {
    const [, subtype = contentType] = contentType.split("/");

    return subtype.toUpperCase();
}

/** One branding image slot, filled by the file picker or by dropping a file on the card. */
export function ImageField(props: ImageFieldProps): ReactElement {
    const {kind, title, description, image, busy, error, onChoose, onRemove} = props;
    const [hovering, setHovering] = useState(false);
    const chooser = useRef<HTMLInputElement>(null);

    function drop(event: DragEvent<HTMLDivElement>): void {
        if (event.dataTransfer.types.includes("Files")) {
            event.preventDefault();

            const file: File | undefined = event.dataTransfer.files[0];

            if (file !== undefined) {
                onChoose(file);
            }
        }

        setHovering(false);
    }

    return (
        <div
            onDragOver={event => {
                if (event.dataTransfer.types.includes("Files")) {
                    event.preventDefault();

                    setHovering(true);
                }
            }}
            onDragLeave={() => setHovering(false)}
            onDrop={drop}
            className={`flex min-w-0 flex-col gap-3 rounded-md bg-raised p-3.5 transition-colors inset-ring ${
                hovering ? "bg-here-wash inset-ring-2 inset-ring-here" : "inset-ring-rule"
            }`}
        >
            <div className="min-w-0">
                <p className="font-medium">{title}</p>
                <p className="text-note text-ink-mute">{description}</p>
            </div>
            <div className="grid min-h-24 place-items-center rounded-sm bg-sunk px-3 py-3">
                {image !== undefined ? (
                    <img
                        src={image.url}
                        alt={`${title} preview`}
                        className="max-h-20 max-w-full object-contain"
                    />
                ) : kind === "mark" ? (
                    <BrandMark size={44} />
                ) : (
                    <span className="text-note text-ink-mute">Product default</span>
                )}
            </div>
            <div className="min-h-4 text-note text-ink-mute">
                {image !== undefined && (
                    <span>{`${formatContentType(image.contentType)} · ${image.width} × ${image.height}`}</span>
                )}
            </div>
            <div className="flex flex-wrap items-center gap-2">
                <Button
                    small
                    icon="asset"
                    busy={busy}
                    onClick={() => chooser.current?.click()}
                >
                    {image === undefined ? "Choose file" : "Replace"}
                </Button>
                {image !== undefined && (
                    <Button small tone="quiet" icon="remove" disabled={busy} onClick={onRemove}>
                        Remove
                    </Button>
                )}
                {busy && <Spinner />}
            </div>
            <input
                ref={chooser}
                type="file"
                hidden
                accept=".png,.webp,.svg,.ico,image/png,image/webp,image/svg+xml,image/x-icon"
                aria-label={`Choose ${title}`}
                onChange={event => {
                    const file: File | undefined = event.target.files?.[0];

                    event.target.value = "";

                    if (file !== undefined) {
                        onChoose(file);
                    }
                }}
            />
            <Refusal error={error} />
        </div>
    );
}
