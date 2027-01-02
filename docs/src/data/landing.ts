/** Text and links of the landing page. Pages below each section are listed from the content collection. */

export const steps = [
    {
        title: "Install the server",
        text: "Build Runtime from source, start it with PostgreSQL behind a proxy, and add the first machine.",
        link: "getting-started/installation",
        label: "Installation",
    },
    {
        title: "Deploy a web service",
        text: "Go from an empty workspace to a page that you can open, then change it and return to the old one.",
        link: "getting-started/first-deployment",
        label: "First deployment",
    },
    {
        title: "Understand inheritance",
        text: "See how workspaces, groups, and environments decide which configuration an instance receives.",
        link: "concepts/inheritance",
        label: "Inheritance",
    },
];

export const directory = [
    {
        section: "deployment",
        label: "Deployments",
        text: "Build a release, roll it out in batches, and return to the previous one if it does not become ready.",
    },
    {
        section: "applications",
        label: "Running instances",
        text: "Set limits, ports, and volumes for instances, open their consoles, and work with their files.",
    },
    {
        section: "fleet",
        label: "Machines and operations",
        text: "Choose the machines that run your instances and act on many of them at once.",
    },
    {
        section: "security",
        label: "Access and security",
        text: "Decide who may change what, require approval, and verify the audit log.",
    },
    {
        section: "integrations",
        label: "Integrations",
        text: "Connect continuous integration, webhooks, object storage, game panels, and MCP clients.",
    },
    {
        section: "loop",
        label: "Live changes (Loop)",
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
