import {expect} from "@playwright/test";

import type {Schema} from "@/api/client";

import {capture, openMenu, test} from "./session";

test("revokes an agent", async ({ada}) => {
    const dialog = ada.getByRole("dialog");

    await ada.goto("/tidewater/agents");
    await ada.getByRole("link", {name: "harbour-1"}).click();
    await openMenu(ada, "Machine actions", "Revoke access");

    await expect(dialog).toContainText("Its credential stops working.");

    await dialog.getByRole("button", {name: "Revoke"}).click();
    await ada.waitForURL(/\/agents(\?|$)/);

    await expect(ada.getByText("harbour-1 revoked", {exact: true})).toBeVisible();
    await expect(ada.getByRole("link", {name: "harbour-1"})).toBeHidden();

    await capture(ada, "revoked");

    const {workspaces} = await (await ada.request.get("/api/v1/me")).json() as Schema<"Principal">;
    const listed = await ada.request.get(`/api/v1/workspaces/${workspaces[0]?.workspaceId}/agents?revoked=true`);
    const {items} = await listed.json() as {readonly items: readonly Schema<"Agent">[]};

    expect(items.map(agent => agent.state)).toEqual(["revoked"]);
});
