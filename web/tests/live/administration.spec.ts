import {expect, type Page} from "@playwright/test";

import {capture, openMenu, readSetting, refusals, test} from "./session";

/** Submits a refused change, has the second person approve it, and applies it. */
async function carry(ada: Page, ben: Page, reason: string): Promise<void> {
    const dialog = ada.getByRole("dialog", {name: "This needs approval"});

    await dialog.getByLabel("Reason").fill(reason);
    await dialog.getByRole("button", {name: "Submit for approval"}).click();
    await ada.waitForURL("**/proposals/**");

    await expect(ada.getByRole("button", {name: "Apply"})).toBeHidden();

    await ben.goto(ada.url());
    await ben.getByRole("button", {name: "Approve", exact: true}).click();
    await ben.getByRole("dialog").getByRole("button", {name: "Approve"}).click();

    await expect(ben.getByRole("dialog")).toBeHidden();

    await ada.getByRole("button", {name: "Apply"}).click();

    await expect(ada.getByRole("status").getByText("Applied", {exact: true}).first()).toBeVisible();
}

test("proposes a grant and a policy deletion once administration needs approval", async ({ada, ben}) => {
    const dialog = ada.getByRole("dialog");
    const policies = ada.getByRole("table", {name: "Policies"});

    refusals.add(ada);

    await ada.goto("/tidewater/settings/policies");
    await ada.getByRole("button", {name: "Add policy"}).click();
    await dialog.getByText("Administration", {exact: true}).click();
    await dialog.getByRole("button", {name: "Add policy"}).click();

    await expect(policies.getByRole("row", {name: /Administration/})).toContainText("1 approval");

    await ada.goto("/tidewater/settings/members");

    const member = ada.getByRole("listitem").filter({hasText: readSetting("LIVE_REVIEWER_EMAIL")});

    await member.getByRole("button", {name: "Grant access"}).click();
    await dialog.getByLabel("Role").selectOption("Auditor");
    await dialog.getByRole("button", {name: "Grant access"}).click();
    await capture(ada, "grant-needs-approval");
    await carry(ada, ben, "Ben reads the records");
    await capture(ada, "grant-applied");
    await ada.goto("/tidewater/settings/members");

    await expect(member).toContainText("Auditor");

    // The policy covers its own removal.
    await ada.goto("/tidewater/settings/policies");
    await openMenu(ada, "Actions for the administration policy", "Delete");
    await dialog.getByRole("button", {name: "Delete"}).click();
    await carry(ada, ben, "Administration no longer needs a second person");
    await ada.goto("/tidewater/settings/policies");

    await expect(policies.getByRole("row", {name: /Publishing/})).toBeVisible();
    await expect(policies.getByRole("row", {name: /Administration/})).toBeHidden();
});
