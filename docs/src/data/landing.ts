/** Text and links of the landing page. Pages below each section are listed from the content collection. */

export const steps = [
    {
        title: "See what Runtime does",
        text: "What the server and the agents are for, which parts work today, and what you need before you begin.",
        link: "getting-started",
        label: "Getting started",
    },
    {
        title: "Learn the model",
        text: "How workspaces, groups, applications, and environments decide which configuration an instance receives.",
        link: "concepts",
        label: "Concepts",
    },
    {
        title: "Configure an application",
        text: "Share files between applications, change single values with patches, and keep secrets out of both.",
        link: "configuration",
        label: "Configuration",
    },
];

export const directory = [
    {
        section: "deployment",
        label: "Deployment",
        text: "Build a release, roll it out in batches, and return to the previous one if it does not become ready.",
    },
    {
        section: "applications",
        label: "Applications",
        text: "Set limits, ports, and volumes for running instances, open their consoles, and work with their files.",
    },
    {
        section: "fleet",
        label: "Fleet",
        text: "Place instances on machines and act on many of them at once.",
    },
    {
        section: "security",
        label: "Security",
        text: "Decide who may change what, require approval, and verify the audit log.",
    },
    {
        section: "integrations",
        label: "Integrations",
        text: "Connect continuous integration, webhooks, object storage, game panels, and MCP clients.",
    },
    {
        section: "loop",
        label: "Loop",
        text: "Keep the files on a running instance and its published configuration in agreement.",
    },
    {
        section: "reference",
        label: "Reference",
        text: "Look up a command, a request, or a field.",
        links: [
            { label: "Command-line client", link: "reference/cli" },
            { label: "HTTP API", link: "reference/api" },
        ],
    },
];

export const statuses = [
    {
        status: "available",
        label: "Available",
        text: "It works, and an automated test or an observed run confirms it.",
    },
    {
        status: "experimental",
        label: "Experimental",
        text: "It works, but its verification is incomplete or its interface is likely to change.",
    },
    {
        status: "planned",
        label: "Planned",
        text: "It does not work yet. The page explains what it will be for and has no instructions to follow.",
    },
];
