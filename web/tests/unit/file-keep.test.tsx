import {act, renderHook} from "@testing-library/react";
import type {ReactElement, ReactNode} from "react";
import {expect, it, vi} from "vitest";

import {Text} from "@codemirror/state";

import {createKeep, keepPlace, KeepContext, nameOwner, useKept, useUnsaved} from "@/features/files/file-keep";
import {measurePoint, resolvePoint} from "@/ui/code-position";

const LIVE = nameOwner("live", "", "server.properties");
const DRAFT = nameOwner("configuration", "north", "server.properties");

it("returns unsaved text after another version of the file was on the screen", () => {
    const keep = createKeep();

    const wrapper = ({children}: {readonly children: ReactNode}): ReactElement =>
        <KeepContext value={keep}>{children}</KeepContext>;

    const edit = (owner: string) => renderHook(() => {
        const [text, setText] = useKept(owner, "text", () => "published");

        useUnsaved(owner, text !== "published");

        return {text, setText};
    }, {wrapper});

    const live = edit(LIVE);

    act(() => live.result.current.setText("max-players=90"));
    live.unmount();

    const draft = edit(DRAFT);

    expect(draft.result.current.text).toBe("published");
    expect([...keep.unsaved()]).toEqual([LIVE]);
    draft.unmount();

    const again = edit(LIVE);

    expect(again.result.current.text).toBe("max-players=90");

    act(() => keep.forget(LIVE));
    again.unmount();

    expect(keep.unsaved().size).toBe(0);
    expect(edit(LIVE).result.current.text).toBe("published");
});

it("tells listeners only when the set of unsaved files changes", () => {
    const keep = createKeep();
    const listener = vi.fn();
    const stop = keep.watch(listener);

    keep.mark(LIVE, true);
    keep.mark(LIVE, true);
    expect(listener).toHaveBeenCalledTimes(1);

    keep.forget(DRAFT);
    expect(listener).toHaveBeenCalledTimes(1);

    stop();
    keep.mark(LIVE, false);
    expect(listener).toHaveBeenCalledTimes(1);
});

it("shares the place in a file between its versions", () => {
    const keep = createKeep();
    const place = {anchor: {line: 2, column: 5}, head: {line: 2, column: 5}, top: 1, shift: 0};

    keepPlace(keep, "config/server.yaml").write(place);

    expect(keepPlace(keep, "config/server.yaml").read()).toEqual(place);
    expect(keepPlace(keep, "config/other.yaml").read()).toBeUndefined();
});

it("finds the same line and column in a version with other text", () => {
    const live = Text.of(["motd=Welcome to Northreach", "max-players=120"]);
    const source = Text.of(["motd=${motd}", "max-players=90", "view-distance=12"]);
    const point = measurePoint(live, live.toString().indexOf("120"));

    expect(point).toEqual({line: 2, column: 13});
    expect(source.sliceString(resolvePoint(source, point), resolvePoint(source, point) + 2)).toBe("90");
});

it("stays inside a text that is shorter", () => {
    const text = Text.of(["a", "bc"]);

    expect(resolvePoint(text, {line: 9, column: 40})).toBe(text.length);
    expect(resolvePoint(text, {line: 1, column: 40})).toBe(1);
});
