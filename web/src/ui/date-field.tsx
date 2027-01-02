import {Popover as Primitive} from "radix-ui";
import {useEffect, useId, useRef, useState} from "react";
import type {KeyboardEvent, ReactElement} from "react";

import {Button} from "./button";
import {CONTROL, type FieldLinks, Select} from "./field";
import {Icon} from "./icon";

export type DateMode = "date" | "time" | "moment";

interface DateProps extends Partial<FieldLinks> {
    readonly mode: DateMode;
    /**
     * Written as the native fields write it: `2027-01-31`, `18:30`, or `2027-01-31T18:30`, in the time zone of the
     * browser. Empty means that nothing is chosen.
     */
    readonly value: string;
    /** The first and the last day that can be chosen, such as `2027-01-31`. */
    readonly min?: string | undefined;
    readonly max?: string | undefined;
    /** Lets a person remove the value again. */
    readonly optional?: boolean;
    readonly onChange: (value: string) => void;
}

const PLACEHOLDERS: Readonly<Record<DateMode, string>> = {
    date: "Any day",
    time: "Choose a time",
    moment: "Choose a date and time",
};

/** Weeks start on Monday. */
const WEEKDAYS: readonly string[] = ["Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday", "Sunday"];

const SHORT_DAY = new Intl.DateTimeFormat("en-AU", {day: "numeric", month: "short", year: "numeric"});

const FULL_DAY = new Intl.DateTimeFormat("en-AU", {weekday: "long", day: "numeric", month: "long", year: "numeric"});

const MONTH = new Intl.DateTimeFormat("en-AU", {month: "long", year: "numeric"});

const HOURS: readonly string[] = listNumbers(24);

const MINUTES: readonly string[] = listNumbers(60);

function listNumbers(count: number): readonly string[] {
    return Array.from({length: count}, (_, index) => String(index).padStart(2, "0"));
}

export function writeDay(day: Date): string {
    const year: string = String(day.getFullYear()).padStart(4, "0");
    const month: string = String(day.getMonth() + 1).padStart(2, "0");
    const date: string = String(day.getDate()).padStart(2, "0");

    return `${year}-${month}-${date}`;
}

export function writeTime(moment: Date): string {
    return `${String(moment.getHours()).padStart(2, "0")}:${String(moment.getMinutes()).padStart(2, "0")}`;
}

/** Writes an instant as the value of a field for a date and a time. */
export function writeMoment(moment: Date): string {
    return `${writeDay(moment)}T${writeTime(moment)}`;
}

function readDay(text: string): Date | undefined {
    const [, year, month, date] = /^(\d{4})-(\d{2})-(\d{2})/.exec(text) ?? [];

    return year === undefined ? undefined : new Date(Number(year), Number(month) - 1, Number(date));
}

function readTime(text: string): string | undefined {
    return /(?:^|T)(\d{2}:\d{2})/.exec(text)?.[1];
}

export function describeValue(mode: DateMode, value: string): string | undefined {
    const day: Date | undefined = readDay(value);
    const time: string | undefined = readTime(value);

    if (mode === "time") {
        return time;
    }

    if (day === undefined) {
        return undefined;
    }

    return mode === "date" ? SHORT_DAY.format(day) : `${SHORT_DAY.format(day)}, ${time ?? "00:00"}`;
}

/** The day that many days away. The calendar itself carries it into another month. */
function shiftDay(day: Date, count: number): Date {
    return new Date(day.getFullYear(), day.getMonth(), day.getDate() + count);
}

/** The same day of another month, or its last day where that month is shorter. */
export function shiftMonth(day: Date, count: number): Date {
    const last: Date = new Date(day.getFullYear(), day.getMonth() + count + 1, 0);

    return new Date(last.getFullYear(), last.getMonth(), Math.min(day.getDate(), last.getDate()));
}

/** How many days a day is after the Monday of its week. */
function countWeekdays(day: Date): number {
    return (day.getDay() + 6) % 7;
}

/** The weeks of a month. Places before its first day and after its last one are empty. */
export function listWeeks(day: Date): readonly (readonly (Date | undefined)[])[] {
    const first: Date = new Date(day.getFullYear(), day.getMonth(), 1);
    const length: number = new Date(day.getFullYear(), day.getMonth() + 1, 0).getDate();
    const offset: number = countWeekdays(first);

    const count: number = Math.ceil((offset + length) / 7);

    function findDay(index: number): Date | undefined {
        return index < 0 || index >= length ? undefined : shiftDay(first, index);
    }

    return Array.from({length: count}, (_week, row) => (
        Array.from({length: 7}, (_day, column) => findDay(row * 7 + column - offset))
    ));
}

/** A field for a day, a time of day, or both, which opens a calendar in the colours of the dashboard. */
export function DateField(props: DateProps): ReactElement {
    const {mode, value, min, max, optional = false, onChange, "aria-describedby": noteId, ...links} = props;
    const [open, setPickerOpen] = useState(false);
    const valueId: string = useId();
    const shown: string | undefined = describeValue(mode, value);

    function chooseDay(day: string): void {
        if (mode === "date") {
            onChange(day);
            setPickerOpen(false);

            return;
        }

        onChange(`${day}T${readTime(value) ?? writeTime(new Date())}`);
    }

    function chooseTime(time: string): void {
        onChange(mode === "time" ? time : `${writeDay(readDay(value) ?? new Date())}T${time}`);
    }

    function focusDay(event: Event): void {
        const panel: EventTarget | null = event.currentTarget;
        const day = panel instanceof HTMLElement ? panel.querySelector<HTMLElement>('[data-day][tabindex="0"]') : null;

        if (day !== null) {
            event.preventDefault();

            day.focus();
        }
    }

    return (
        <Primitive.Root open={open} onOpenChange={setPickerOpen}>
            <Primitive.Trigger
                {...links}
                // The label names the button, so the value has to be announced beside it.
                aria-describedby={noteId === undefined ? valueId : `${valueId} ${noteId}`}
                className={`${CONTROL} flex h-8 items-center gap-2 px-2.5 text-left pointer-coarse:h-10`}
            >
                <span
                    id={valueId}
                    className={`min-w-0 flex-1 truncate tabular-nums ${shown === undefined ? "text-ink-mute" : ""}`}
                >
                    {shown ?? PLACEHOLDERS[mode]}
                </span>
                <Icon name="down" className="text-ink-mute" />
            </Primitive.Trigger>
            <Primitive.Portal>
                <Primitive.Content
                    aria-label={PLACEHOLDERS[mode]}
                    align="start"
                    sideOffset={4}
                    collisionPadding={8}
                    onOpenAutoFocus={focusDay}
                    className="z-50 grid max-h-(--radix-popover-content-available-height) gap-3 overflow-y-auto rounded-md bg-raised p-3 shadow-float outline-none data-[state=open]:animate-rise"
                >
                    {mode !== "time" && <Calendar value={value} min={min} max={max} onChoose={chooseDay} />}
                    {mode !== "date" && <Clock time={readTime(value)} onChoose={chooseTime} />}
                    {(optional || mode !== "date") && (
                        <div className="flex justify-end gap-2">
                            {optional && (
                                <Button
                                    small
                                    tone="quiet"
                                    disabled={value === ""}
                                    onClick={() => {
                                        onChange("");
                                        setPickerOpen(false);
                                    }}
                                >
                                    Clear
                                </Button>
                            )}
                            {mode !== "date" && <Button small onClick={() => setPickerOpen(false)}>Done</Button>}
                        </div>
                    )}
                </Primitive.Content>
            </Primitive.Portal>
        </Primitive.Root>
    );
}

interface CalendarProps {
    readonly value: string;
    readonly min: string | undefined;
    readonly max: string | undefined;
    readonly onChoose: (day: string) => void;
}

/** One month. The arrow keys move by a day or a week, and Page Up and Page Down by a month. */
function Calendar({value, min = "", max = "", onChoose}: CalendarProps): ReactElement {
    const [today] = useState(() => new Date());
    const [cursor, setCursorDay] = useState(() => readDay(value) ?? readDay(max) ?? today);
    const table = useRef<HTMLTableElement>(null);
    const pressed = useRef(false);
    const headingId: string = useId();
    const chosenDay: string = value.slice(0, 10);
    const cursorDay: string = writeDay(cursor);

    // Keys move the focus with the day. The buttons for the month keep it.
    useEffect(() => {
        if (pressed.current) {
            pressed.current = false;

            table.current?.querySelector<HTMLElement>(`[data-day="${cursorDay}"]`)?.focus();
        }
    }, [cursorDay]);

    function press(event: KeyboardEvent): void {
        const targets: Readonly<Record<string, Date>> = {
            ArrowLeft: shiftDay(cursor, -1),
            ArrowRight: shiftDay(cursor, 1),
            ArrowUp: shiftDay(cursor, -7),
            ArrowDown: shiftDay(cursor, 7),
            Home: shiftDay(cursor, -countWeekdays(cursor)),
            End: shiftDay(cursor, 6 - countWeekdays(cursor)),
            PageUp: shiftMonth(cursor, event.shiftKey ? -12 : -1),
            PageDown: shiftMonth(cursor, event.shiftKey ? 12 : 1),
        };

        const target: Date | undefined = targets[event.key];

        if (target === undefined) {
            return;
        }

        event.preventDefault();

        pressed.current = writeDay(target) !== cursorDay;

        setCursorDay(target);
    }

    function drawDay(day: Date): ReactElement {
        const key: string = writeDay(day);
        const chosen: boolean = key === chosenDay;
        const blocked: boolean = (min !== "" && key < min) || (max !== "" && key > max);

        const look: string = chosen
            ? "bg-action font-medium text-on-action"
            : `hover:bg-hover ${key === writeDay(today) ? "font-medium inset-ring inset-ring-edge" : ""}`;

        return (
            <button
                type="button"
                data-day={key}
                tabIndex={key === cursorDay ? 0 : -1}
                aria-label={FULL_DAY.format(day)}
                aria-pressed={chosen}
                aria-current={key === writeDay(today) ? "date" : undefined}
                aria-disabled={blocked || undefined}
                onClick={() => {
                    if (!blocked) {
                        setCursorDay(day);
                        onChoose(key);
                    }
                }}
                className={`grid size-8 place-items-center rounded-sm tabular-nums pointer-coarse:size-10 ${blocked ? "cursor-not-allowed text-ink-mute opacity-50" : look}`}
            >
                {day.getDate()}
            </button>
        );
    }

    return (
        <div>
            <div className="mb-1 flex items-center justify-between gap-2">
                <Button
                    small
                    tone="quiet"
                    icon="left"
                    aria-label="Previous month"
                    onClick={() => setCursorDay(shiftMonth(cursor, -1))}
                />
                <p id={headingId} aria-live="polite" className="font-medium">{MONTH.format(cursor)}</p>
                <Button
                    small
                    tone="quiet"
                    icon="right"
                    aria-label="Next month"
                    onClick={() => setCursorDay(shiftMonth(cursor, 1))}
                />
            </div>
            <table ref={table} aria-labelledby={headingId} onKeyDown={press}>
                <thead>
                    <tr>
                        {WEEKDAYS.map(name => (
                            <th key={name} scope="col" className="h-6 text-center text-note font-normal text-ink-mute">
                                <span aria-hidden="true">{name.slice(0, 2)}</span>
                                <span className="sr-only">{name}</span>
                            </th>
                        ))}
                    </tr>
                </thead>
                <tbody>
                    {listWeeks(cursor).map((week, row) => (
                        <tr key={row}>
                            {week.map((day, column) => (
                                <td key={column} className="p-0">{day !== undefined && drawDay(day)}</td>
                            ))}
                        </tr>
                    ))}
                </tbody>
            </table>
        </div>
    );
}

interface ClockProps {
    readonly time: string | undefined;
    readonly onChoose: (time: string) => void;
}

function Clock({time = "", onChoose}: ClockProps): ReactElement {
    const [hour = "", minute = ""] = time.split(":");

    return (
        <div className="flex items-center gap-1.5">
            <Select
                aria-label="Hour"
                value={hour}
                onChange={event => onChoose(`${event.target.value}:${minute === "" ? "00" : minute}`)}
            >
                {hour === "" && <option value="" disabled>Hour</option>}
                {HOURS.map(item => <option key={item} value={item}>{item}</option>)}
            </Select>
            <span aria-hidden="true">:</span>
            <Select
                aria-label="Minute"
                value={minute}
                onChange={event => onChoose(`${hour === "" ? "00" : hour}:${event.target.value}`)}
            >
                {minute === "" && <option value="" disabled>Minute</option>}
                {MINUTES.map(item => <option key={item} value={item}>{item}</option>)}
            </Select>
        </div>
    );
}
