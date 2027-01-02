import {expect, type Page} from "@playwright/test";

import {capture, openMenu, readSetting, test} from "./session";

const OWN_CHANGE = "This is your own change, so somebody else has to approve it.";

/** Puts a new greeting into the working draft, or into a new one when there is none. */
async function draftGreeting(page: Page, value: string): Promise<void> {
    await page.getByRole("link", {name: "storefront", exact: true}).first().click();
    await page.getByRole("navigation", {name: "storefront pages"}).getByRole("link", {name: "Configuration"}).click();
    await page.getByRole("searchbox", {name: "Find a file"}).fill("greeting");
    await page.getByRole("treeitem", {name: /greeting/}).click();
    await page.getByRole("button", {name: "Edit", exact: true}).click();
    await page.getByRole("textbox", {name: "Value"}).fill(value);
    await page.getByRole("button", {name: "Save to draft"}).click();
    await page.getByRole("complementary", {name: "Working draft"}).getByRole("link", {name: "Review"}).click();
}

async function submitDraft(page: Page, reason: string): Promise<void> {
    const dialog = page.getByRole("dialog");

    // The draft says beforehand that it needs approval, so nobody has to be refused first.
    await expect(page.getByRole("heading", {name: "Approval needed"})).toBeVisible();
    await expect(page.getByRole("button", {name: "Publish"})).toBeHidden();

    await page.getByRole("button", {name: "Submit for approval"}).click();
    await dialog.getByLabel("Reason").fill("");

    await expect(dialog.getByRole("button", {name: "Submit for approval"})).toBeDisabled();

    await dialog.getByLabel("Reason").fill(reason);
    await dialog.getByLabel("Ticket references (optional)").fill("HARBOUR-12");
    await dialog.getByRole("button", {name: "Submit for approval"}).click();
    await page.waitForURL("**/proposals/**");
}

async function approve(page: Page): Promise<void> {
    const dialog = page.getByRole("dialog");

    await page.getByRole("button", {name: "Approve", exact: true}).click();
    await dialog.getByLabel("Comment (optional)").fill("Read and agreed");
    await dialog.getByRole("button", {name: "Approve"}).click();

    await expect(dialog).toBeHidden();
}

test("publishes a changed draft and deploys it only after someone else approves each", async ({ada, ben}) => {
    // Another publication changed what this proposal would do after Ben had approved it.
    await ben.goto("/tidewater/changes?show=requests");
    await ben.getByRole("link", {name: "Greet harbour visitors"}).click();

    await expect(ben.getByText("An approval no longer counts")).toBeVisible();

    await capture(ben, "approval-lapsed");

    await ada.goto("/tidewater/changes?show=requests");
    await ada.getByRole("link", {name: "Greet harbour visitors"}).click();
    await openMenu(ada, "Change request actions", "Cancel change request");
    await ada.getByRole("dialog").getByRole("button", {name: "Cancel change request"}).click();
    await ada.getByRole("link", {name: "Open the draft"}).click();
    await openMenu(ada, "Draft actions", "Add my edits to this draft");
    await draftGreeting(ada, "approved in the browser");

    await capture(ada, "draft-needs-approval");
    await submitDraft(ada, "Greet every harbour visitor");

    await expect(ada.getByText(OWN_CHANGE)).toBeVisible();
    await expect(ada.getByRole("button", {name: "Approve", exact: true})).toBeHidden();
    await expect(ada.getByRole("button", {name: "Publish"})).toBeHidden();

    await capture(ada, "own-proposal");

    // The earlier approval belonged to the earlier content, so the new proposal starts without any.
    await ben.goto("/tidewater/changes?show=requests");
    await ben.getByRole("link", {name: "Greet every harbour visitor"}).click();

    await expect(ben.getByRole("status").getByText("Awaiting approval")).toBeVisible();

    await capture(ben, "review-proposal");
    await approve(ben);

    // Nothing reloads Ada's page, so the approval reaches it as an event.
    await ada.getByRole("button", {name: "Publish"}).click();
    await ada.getByRole("dialog").getByRole("button", {name: "Publish"}).click();
    await ada.waitForURL("**/revisions/4**");

    await ada.getByRole("link", {name: "web", exact: true}).first().click();
    await ada.getByRole("navigation", {name: "Environment"}).getByRole("link", {name: "Harbour trial"}).click();
    await ada.getByRole("button", {name: "Deploy to Harbour trial"}).click();
    await ada.getByRole("dialog").getByRole("button", {name: "Deploy"}).click();
    await ada.waitForURL("**/deployments/**");

    await expect(ada.getByRole("status").getByText("Awaiting approval")).toBeVisible();
    await expect(ada.getByText(OWN_CHANGE)).toBeVisible();
    await expect(ada.getByText("No instance is part of this deployment yet.")).toBeVisible();
    await expect(ada.getByRole("button", {name: "Start rollout"})).toBeHidden();

    await capture(ada, "deployment-waiting");

    await ben.goto(ada.url());
    await approve(ben);

    await ada.getByRole("button", {name: "Start rollout"}).click();

    await expect(ada.getByRole("status").getByText("Deployed")).toBeVisible({timeout: 60_000});

    await capture(ada, "deployment-approved");
});

test("overrides a requirement only with a reason", async ({ada}) => {
    const dialog = ada.getByRole("dialog");

    await draftGreeting(ada, "published in an emergency");
    await submitDraft(ada, "The greeting is wrong");
    await openMenu(ada, "Change request actions", "Emergency override");
    await dialog.getByLabel("Go without this requirement").check();

    await expect(dialog.getByRole("button", {name: "Override"})).toBeDisabled();

    await dialog.getByLabel("Why this cannot wait").fill("Visitors are sent to the wrong berth");

    await capture(ada, "override");
    await dialog.getByRole("button", {name: "Override"}).click();

    await expect(ada.getByRole("link", {name: "Open revision 5"})).toBeVisible();
    await expect(ada.getByRole("list", {name: "History"})).toContainText("Visitors are sent to the wrong berth");
});

test("reopens a rejected draft", async ({ada, ben}) => {
    const dialog = ben.getByRole("dialog");

    await draftGreeting(ada, "rejected in the browser");
    await submitDraft(ada, "Try another greeting");

    await ben.goto(ada.url());
    await ben.getByRole("button", {name: "Reject"}).click();

    await expect(dialog.getByRole("button", {name: "Reject"})).toBeDisabled();

    await dialog.getByLabel("What has to change").fill("Name the berth");
    await dialog.getByRole("button", {name: "Reject"}).click();

    await expect(ada.getByRole("status").getByText("Rejected")).toBeVisible();
    await expect(ada.getByRole("list", {name: "History"})).toContainText("Name the berth");

    await ada.getByRole("link", {name: "Open the draft"}).click();

    await expect(ada.getByRole("button", {name: "Submit for approval"})).toBeEnabled();
});

test("changes and deletes a policy, and keeps its earlier versions", async ({ada}) => {
    const dialog = ada.getByRole("dialog");
    const deploying = ada.getByRole("table", {name: "Policies"}).getByRole("row", {name: /Deploying/});

    await ada.goto("/tidewater/settings/policies");
    await openMenu(ada, "Actions for the deploying policy", "Edit");
    await dialog.getByLabel("Approvals needed").fill("2");
    await dialog.getByRole("button", {name: "Save policy"}).click();

    await expect(deploying).toContainText("2 approvals from anyone");

    await openMenu(ada, "Actions for the deploying policy", "Version history");

    await expect(dialog.getByRole("row", {name: /v1/})).toContainText("1 approval from anyone");
    await expect(dialog.getByRole("row", {name: /v2/})).toContainText("In use");

    await capture(ada, "policy-history");
    await ada.keyboard.press("Escape");
    await openMenu(ada, "Actions for the deploying policy", "Delete");
    await dialog.getByRole("button", {name: "Delete"}).click();

    await expect(dialog).toBeHidden();
    await expect(deploying).toBeHidden();
});

test("shows, verifies, and exports what happened", async ({ada}) => {
    await ada.goto("/tidewater/activity");

    const table = ada.getByRole("table", {name: "Activity"});

    await expect(table.getByRole("row", {name: /Ada.*Overrode approval requirements/})).toBeVisible();
    await expect(table.getByRole("row", {name: /Ben.*Approved/}).first()).toBeVisible();

    await ada.getByRole("group", {name: "Outcome"}).getByText("Refused").click();

    // A script used Ada's token, and the record names both.
    const refusal = table.getByRole("row", {name: /automation.*API token of Ada.*approval_required/});

    await expect(refusal.first()).toBeVisible();

    await capture(ada, "activity-refused");
    await ada.getByRole("button", {name: "Clear"}).click();

    await ada.getByRole("navigation", {name: "Activity pages"}).getByRole("link", {name: "Integrity check"}).click();
    await ada.getByRole("button", {name: "Verify now"}).click();

    await expect(ada.getByRole("status").getByText("Intact")).toBeVisible();

    await capture(ada, "integrity");

    await ada.getByRole("navigation", {name: "Activity pages"}).getByRole("link", {name: "History"}).click();
    await ada.getByRole("button", {name: "Export"}).click();

    const download = ada.waitForEvent("download");

    await ada.getByRole("dialog").getByRole("button", {name: "Export"}).click();
    await (await download).saveAs(readSetting("LIVE_EXPORT"));

    await expect(ada.getByText("no record in its range is missing or altered")).toBeVisible();
});
