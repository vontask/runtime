import {Command} from "cmdk";
import {Popover as Primitive} from "radix-ui";
import {useState} from "react";
import type {ReactElement} from "react";

import {CONTROL, type FieldLinks} from "./field";
import {Icon, type IconName} from "./icon";

export interface PickerOption {
    readonly value: string;
    readonly label: string;
    /** Tells equal names apart, such as the group of an application. It can be searched too. */
    readonly note?: string;
    readonly icon?: IconName;
}

interface PickerProps extends Partial<FieldLinks> {
    readonly value: string | undefined;
    readonly options: readonly PickerOption[];
    readonly placeholder?: string;
    readonly disabled?: boolean;
    readonly className?: string;
    readonly "aria-label"?: string;
    readonly onChange: (value: string) => void;
}

/** A select for lists that are too long to read, such as instances and applications. */
export function Picker(props: PickerProps): ReactElement {
    const {value, options, placeholder = "Choose", disabled = false, className = "", onChange, ...links} = props;
    const [open, setPickerOpen] = useState(false);
    const chosen: PickerOption | undefined = options.find(option => option.value === value);

    return (
        <Primitive.Root open={open} onOpenChange={setPickerOpen}>
            <Primitive.Trigger
                {...links}
                disabled={disabled}
                className={`${CONTROL} flex h-8 items-center gap-2 px-2.5 text-left pointer-coarse:h-10 ${className}`}
            >
                {chosen?.icon !== undefined && <Icon name={chosen.icon} className="text-ink-mute" />}
                <span className={`min-w-0 flex-1 truncate ${chosen === undefined ? "text-ink-mute" : ""}`}>
                    {chosen?.label ?? placeholder}
                </span>
                <Icon name="down" className="text-ink-mute" />
            </Primitive.Trigger>
            <Primitive.Portal>
                <Primitive.Content
                    align="start"
                    sideOffset={4}
                    collisionPadding={8}
                    className="z-50 w-[max(var(--radix-popover-trigger-width),16rem)] max-w-[calc(100vw-1rem)] overflow-hidden rounded-md bg-raised shadow-float outline-none data-[state=open]:animate-rise"
                >
                    <Command loop label={placeholder} {...(value === undefined ? {} : {defaultValue: value})}>
                        <div className="flex items-center gap-2 border-b border-rule px-2.5">
                            <Icon name="search" className="text-ink-mute" />
                            <Command.Input
                                placeholder="Search"
                                className="h-8 min-w-0 flex-1 bg-transparent outline-none placeholder:text-ink-mute pointer-coarse:h-10"
                            />
                        </div>
                        <Command.List className="max-h-72 overflow-y-auto p-1">
                            <Command.Empty className="px-2 py-3 text-ink-mute">Nothing matches.</Command.Empty>
                            {options.map(option => (
                                <Command.Item
                                    key={option.value}
                                    value={option.value}
                                    keywords={[option.label, option.note ?? ""]}
                                    onSelect={() => {
                                        onChange(option.value);
                                        setPickerOpen(false);
                                    }}
                                    className="flex min-h-7 items-center gap-2 rounded-sm px-2 py-1 data-[selected=true]:bg-hover pointer-coarse:min-h-10"
                                >
                                    {option.icon !== undefined && <Icon name={option.icon} className="text-ink-mute" />}
                                    <span className="min-w-0 truncate">{option.label}</span>
                                    {option.note !== undefined && (
                                        <span className="ml-auto max-w-1/2 truncate pl-3 text-note text-ink-mute">
                                            {option.note}
                                        </span>
                                    )}
                                    {option === chosen && (
                                        <Icon name="check" className={option.note === undefined ? "ml-auto text-here" : "text-here"} />
                                    )}
                                </Command.Item>
                            ))}
                        </Command.List>
                    </Command>
                </Primitive.Content>
            </Primitive.Portal>
        </Primitive.Root>
    );
}
