import {fireEvent, render, screen} from "@testing-library/react";
import {useState} from "react";
import type {ReactElement} from "react";
import {describe, expect, it, vi} from "vitest";

import {DateField, describeValue, listWeeks, shiftMonth, writeDay, writeMoment, type DateMode} from "@/ui/date-field";
import {Field} from "@/ui/field";

interface SampleProps {
    readonly mode: DateMode;
    readonly initial: string;
    readonly max?: string;
    readonly onChange: (value: string) => void;
}

function Sample({mode, initial, max, onChange}: SampleProps): ReactElement {
    const [value, setValue] = useState(initial);

    return (
        <Field label="Until">
            {links => (
                <DateField
                    {...links}
                    mode={mode}
                    optional
                    max={max}
                    value={value}
                    onChange={next => {
                        setValue(next);
                        onChange(next);
                    }}
                />
            )}
        </Field>
    );
}

describe("the calendar", () => {
    it("starts weeks on Monday and fills only the days of the month", () => {
        // 1 August 2027 is a Sunday, so the month needs six weeks.
        const weeks = listWeeks(new Date(2027, 7, 15));

        expect(weeks).toHaveLength(6);
        expect(weeks[0]!.slice(0, 6)).toEqual(Array.from({length: 6}, () => undefined));
        expect(writeDay(weeks[0]![6]!)).toBe("2027-08-01");
        expect(writeDay(weeks[5]![1]!)).toBe("2027-08-31");
        expect(weeks[5]![2]).toBeUndefined();
    });

    it("keeps to the last day of a shorter month", () => {
        expect(writeDay(shiftMonth(new Date(2027, 0, 31), 1))).toBe("2027-02-28");
        expect(writeDay(shiftMonth(new Date(2027, 0, 31), -2))).toBe("2026-11-30");
    });
});

it("reads the values that the native fields wrote", () => {
    expect(writeMoment(new Date(2027, 0, 5, 7, 3))).toBe("2027-01-05T07:03");
    expect(describeValue("time", "18:30")).toBe("18:30");
    expect(describeValue("date", "")).toBeUndefined();
    expect(describeValue("moment", "2027-01-05T07:03")).toMatch(/^5 Jan 2027, 07:03$/);
});

describe("the field", () => {
    it("chooses a day, moves with the keys, and refuses days after the last one", () => {
        const changed = vi.fn();

        render(<Sample mode="date" initial="2027-01-05" max="2027-01-12" onChange={changed} />);

        const trigger = screen.getByLabelText("Until");

        expect(trigger).toHaveAccessibleDescription("5 Jan 2027");

        fireEvent.click(trigger);

        const day = screen.getByRole("button", {name: /5 January 2027/, pressed: true});

        expect(day).toHaveFocus();

        fireEvent.keyDown(day, {key: "ArrowDown"});

        expect(screen.getByRole("button", {name: /12 January 2027/})).toHaveFocus();

        fireEvent.click(screen.getByRole("button", {name: /13 January 2027/}));

        expect(changed).not.toHaveBeenCalled();

        fireEvent.click(screen.getByRole("button", {name: /12 January 2027/}));

        expect(changed).toHaveBeenCalledExactlyOnceWith("2027-01-12");
    });

    it("changes the time without the day, and clears both", () => {
        const changed = vi.fn();

        render(<Sample mode="moment" initial="2027-01-05T07:03" onChange={changed} />);

        fireEvent.click(screen.getByLabelText("Until"));
        fireEvent.change(screen.getByRole("combobox", {name: "Hour"}), {target: {value: "18"}});

        expect(changed).toHaveBeenLastCalledWith("2027-01-05T18:03");

        fireEvent.click(screen.getByRole("button", {name: "Clear"}));

        expect(changed).toHaveBeenLastCalledWith("");
    });
});
