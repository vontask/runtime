import {render, screen} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type {ReactNode} from "react";
import {beforeEach, expect, it, vi} from "vitest";

import {buildTree} from "@/api/access";
import {ScopeTree} from "@/app/scope-tree";

import {scope, scopes} from "./build";

const opened = vi.fn();

let tree = buildTree(scopes);

const included = {
    relation: "included",
    kind: "application",
    id: "arena",
    name: "Arena",
    home: {id: "games", kind: "group", name: "Games", path: "/games"},
    instances: 2,
    waiting: 0,
    expandable: true,
};

vi.mock("@/app/workspace", () => ({
    useWorkspace: () => ({
        id: "w",
        slug: "tidewater",
        name: "Tidewater",
        tree,
        environment: undefined,
        can: () => false,
        holds: () => false,
        findScope: (id: string) => tree.nodes.get(id),
    }),
}));

vi.mock("@tanstack/react-query", async original => ({
    ...await original<object>(),
    useQuery: () => ({data: undefined}),
    useQueries: ({queries}: {queries: readonly unknown[]}) => queries.map(() => [included]),
}));

vi.mock("@tanstack/react-router", () => ({
    useParams: () => ({scopeId: "games", view: "state"}),
    useNavigate: () => opened,
    Link: ({params, children}: {params: {scopeId: string}; children: ReactNode}) => (
        <a tabIndex={-1} onClick={() => void opened(params.scopeId)}>{children}</a>
    ),
}));

beforeEach(() => {
    localStorage.clear();
    tree = buildTree(scopes);
    opened.mockReset();
});

function names(): readonly (string | null)[] {
    return screen.getAllByRole("treeitem").map(row => row.getAttribute("aria-label"));
}

it("has one tab stop, on the open scope, and moves with the arrow keys", async () => {
    const user = userEvent.setup();

    render(<ScopeTree />);

    expect(screen.getAllByRole("treeitem").filter(row => row.tabIndex === 0)).toHaveLength(1);

    screen.getByRole("treeitem", {name: "Games"}).focus();

    await user.keyboard("{ArrowRight}");
    expect(screen.getByRole("treeitem", {name: "Survival"})).toHaveFocus();

    await user.keyboard("{ArrowLeft}");
    expect(names()).toEqual(["Tidewater", "Games", "Survival", "Arena", "Web"]);

    await user.keyboard("{ArrowRight}{End}");
    expect(screen.getByRole("treeitem", {name: "Web"})).toHaveFocus();
    expect(names()).toContain("North");

    await user.keyboard("a{Enter}");
    expect(opened).toHaveBeenCalledWith("arena");
});

it("filters by every word and says when nothing matches", async () => {
    const user = userEvent.setup();

    render(<ScopeTree />);

    const search = screen.getByRole("searchbox");

    await user.type(search, "nor");
    expect(names()).toEqual(["North"]);

    await user.type(search, "zz");
    expect(screen.queryAllByRole("treeitem")).toEqual([]);
    expect(screen.getByText(/No match for/)).toBeVisible();

    await user.keyboard("{Escape}");
    expect(names()).toHaveLength(6);
});

it("shows what a group includes in words, and opens the same page from there", async () => {
    const user = userEvent.setup();

    tree = buildTree([...scopes, {...scope("event", "group", "root"), includes: true}]);

    render(<ScopeTree />);

    const row = screen.getByRole("treeitem", {name: "Arena. Belongs to Games"});

    expect(row).toHaveTextContent("Belongs to Games");
    expect(row).toHaveAttribute("aria-level", "3");
    expect(screen.getByRole("treeitem", {name: "Arena"})).not.toHaveTextContent("Belongs to");

    screen.getByRole("treeitem", {name: "Event"}).focus();

    await user.keyboard("{ArrowRight}");
    expect(row).toHaveFocus();

    await user.keyboard("{Enter}");
    expect(opened).toHaveBeenCalledWith("arena");

    await user.keyboard("{ArrowLeft}");
    expect(screen.getByRole("treeitem", {name: "Event"})).toHaveFocus();
});
