# Interface Design

This guide defines how Runtime's dashboard looks, how it is organised, and how it behaves. The public website and the
documentation use its terms and its colours too. General rules for any product live in the shared UI design guide, and
[accessibility](../web/+docs/accessibility.md) describes the checks.

## Annotated Contents

- [Adding or changing a page](#adding-or-changing-a-page) - **Mandatory:** The steps from the task of a page to its
  finished screenshots.
- [Direction](#direction) - **Mandatory:** What the product should feel like, and what to avoid.
- [Navigation map](#navigation-map) - **Mandatory:** Areas, sections, and the parts of the shell.
- [Terminology](#terminology) - **Mandatory:** The words that the interface, website, and documentation use.
- [Colour](#colour) - **Mandatory:** Tokens, and what each colour means.
- [Typography](#typography) - **Mandatory:** The scale, and where monospace belongs.
- [Density and shape](#density-and-shape) - **Mandatory:** Heights, spacing, widths, radii, and elevation.
- [Components](#components) - **Mandatory:** Which component to use for what.
- [Interaction](#interaction) - **Mandatory:** Selection, dragging, context menus, keyboard, and motion.
- [Page states](#page-states) - **Mandatory:** Loading, empty, failed, denied, and disconnected.
- [Feature rules](#feature-rules) - **Mandatory:** Behaviour that protects people's work and running instances.

## Adding or changing a page

Follow these steps in order. A smaller change skips only the steps that it can't affect.

1. **Name the task.** Write one sentence that says who opens the page and what they come to do. Then choose the smallest
   place that serves it: a part of an existing page, a side panel beside a list, a settings page, or a page of its own.
   A new feature doesn't get an entry in the navigation by default. It needs one only if people start there, and if no
   existing subject covers it.
2. **Place it.** Find its area in the [navigation map](#navigation-map), and give its subject only one entry. If the
   structure changes, update the map together with `web/src/app/areas.ts`, or with `web/src/app/settings-map.ts` for a
   settings page.
3. **Start from the most similar page.** Read it in full, and keep its structure unless the task requires another one.
   These are in `web/src/features`:

   | Kind | Example |
   | --- | --- |
   | List | `fleet/instances-page.tsx`, with its rows in `fleet/instance-table.tsx` |
   | List with details in a side panel | `secrets/secrets-page.tsx` |
   | Detail page | `DeploymentPage` in `fleet/deployment-pages.tsx` |
   | Settings page | `settings/registry-panel.tsx` |
   | Files and editor | `sessions/live-browser.tsx` |
   | Form with several steps | `fleet/create-page.tsx` |

4. **Use what exists.** Take [components](#components) from `web/src/ui`, colours from the [tokens](#colour), and words
   from the [terminology](#terminology) table. If one is missing, add it to the shared set and this guide together.
5. **Design every state.** Cover all [page states](#page-states), both themes, and the width of a phone. Try the longest
   realistic names, and dozens of instances instead of three.
6. **Add it to the visual suite.** Put the data in the fixtures in `web/tests/visual`, and an entry for the page and each
   important state to `screens.spec.ts` or one of the `*-screens.ts` files. Put the label `visual` on the pull request,
   as [development-workflow.md](development-workflow.md#targeted-verification) describes. Open the images of the changed
   screens in all four combinations of desktop, phone, light, and dark. A passing suite doesn't show that a page looks
   right, because nothing compares the images.
7. **Review it as a first-time operator.** Use only what is on the screen to answer these questions. Correct the page if
   an answer is missing:

   - Where am I?
   - What needs attention?
   - What can I do next?
   - What will this button change, and on which instances?

   Then look for the faults that an operator found in the finished redesign:

   - Tabs or buttons are cut off, especially on a phone.
   - A value is clipped in a narrow panel, so that its important part is missing.
   - A label is an internal word, or an error shows only its code.
   - After a failure, the page suggests nothing. It has to show the reason and the next action, such as “Deploy again” or “Open
     console”.
   - An action silently leaves something out, such as a deployment that omits the changes in a draft.

## Direction

Runtime is professional infrastructure software that happens to run in a browser. People keep it open beside an editor
and a terminal, so it should be as dense, quick, and predictable as they are. An operator who knows any server panel
should find an instance, its console, its files, and its power controls without reading the documentation.

| Aim for | Avoid |
| --- | --- |
| Almost jet-black, neutral surfaces separated by fine lines | Tinted greys, gradients, glow, and blurred glass |
| Azure at full strength on the primary action and the current place | Muted azure, or azure as decoration |
| Dense tables, trees, and toolbars that are easy to scan | Large cards, statistic tiles, and padding that fills space |
| Work that stays in place, in panels that can be resized | Sending someone to another page to change one setting |
| Plain words first, with the precise term where it matters | Internal vocabulary used as a label |

Dark is the leading theme. Light is designed as its own theme and has to look equally deliberate.

Six principles settle arguments:

1. **Instances come first.** Every list of instances leads to the console, files, and power controls in one step.
2. **Say what a change affects.** An edit states whether it changes one running instance or the configuration that is
   deployed to many.
3. **Show configured and running together.** When they agree, show one value. When they differ, show both.
4. **Explain where a value comes from on request.** The source is one click or hover away and doesn't take space from
   the value.
5. **Never invent a number.** Unknown is written as unknown, not as zero.
6. **Leave out what someone can't use.** An area that a person has no permission for has no entry. An action that is
   unavailable for another reason is disabled, and its tooltip gives the reason.

## Navigation map

The sidebar has eight areas. The current area shows its sections beneath it. `web/src/app/areas.ts` is the only place that
defines this structure, and the sidebar, breadcrumbs, and command palette all read it.

| Area | Sections | Addresses after `/<workspace>` |
| --- | --- | --- |
| Overview | | `/` |
| Instances | All instances, Monitoring, Bulk actions, Retained data | `instances`, `instances/new`, `monitoring`, `bulk-operations`, `retained-data` |
| Applications | All applications, Templates, Secrets, Assets | `applications`, `scopes/…`, `templates`, `secrets`, `assets` |
| Changes | Drafts and history, Live changes | `changes`, `drafts/…`, `proposals/…`, `revisions/…`, `loop` |
| Deployments | All deployments, Workflows | `deployments`, `operations/…`, `releases/…`, `workflows`, `workflow-runs/…` |
| Infrastructure | Machines, Databases, Backups, Transfers | `agents`, `datastores`, `backups`, `transfers` |
| Activity | | `activity` |
| Settings | Grouped pages, listed below | `settings/…`, `access`, `panels`, `extensions`, `policies/…`, `updates/…` |

Pages that plugins add follow under **Plugins**. Every address that existed before still works.

**The application tree** belongs to the Applications area. It appears beside the pages of a group or application and
nowhere else. It can be resized and hidden, and remembers both.

**An application** has the tabs Overview, Configuration, Releases, Live changes where a policy covers it, Activity, and
Settings. **A group** has Instances in place of Releases. The workspace at the top of the tree has only Overview and
Configuration, and its old addresses for instances, monitoring, live changes, and activity lead to those areas. An
overview answers, in this order, what needs attention or is pending, what is there, and what happened last.

**New instance** at `instances/new` leads from an application, or a template for a new one, to its environment, number,
and machines. Raising the number takes effect at once. The configuration of a new application goes through a draft as
everywhere else, so the last step lists what still has to be published and deployed. The address holds the application
(`scope`), the draft (`item`), and the step (`show`), so the flow survives a visit to the draft.

**An instance** has the sections Overview, Console, Files, Live changes, Activity, and Settings as tabs, in that order.
Its settings are at `instances/<id>/settings/<page>` and use the same layout as the settings of a workspace. They hold
what is set or done rarely, and list only the pages that apply to the instance and the reader:

| Group | Pages |
| --- | --- |
| Instance | Machine (moves and clones), Ports, Volumes, Server UUID |
| Maintenance | Holds, Hooks |

**Settings** has vertical navigation in groups. The same layout (`SettingsLayout`) serves a workspace, a group, and an
instance. Each level lists only the pages that apply to it.

| Group | Pages |
| --- | --- |
| Workspace | General, Environments, Policies, Quotas, Retention, Archive |
| People and access | Members, Roles, Access review, API tokens |
| Integrations | Image registries, Git mirror, Panel imports, Import profiles, Plugins |
| Installation | Branding, Extension packages, Identity providers, User accounts, Encryption keys, Runtime backups, Updates |
| You | Account |

**One home for each subject.** A subject has one entry in the navigation. Where the same information is useful elsewhere, it
appears as a tab that is limited to the thing being viewed, and never as a second entry:

| Subject | Home | Also shown |
| --- | --- | --- |
| Live changes | Changes, Live changes | A tab of a group, application, or instance that a policy covers |
| Activity | Activity | A tab of a group, application, or instance |
| Monitoring | Instances, Monitoring | A page that the instances of a group or application link to, and the overview of an instance |
| Drafts, change requests, and revisions | Changes, Drafts and history | The draft bar while a draft is open |
| Account | Settings, Account | The account menu links to it. `/-/account` only receives people returning from an identity provider |

**One row of tabs.** A page has at most one horizontal row of tabs, for the pages of one subject. Sections of an area are
in the sidebar, settings are in `SettingsLayout`, and the environment is a control in the top bar, so none of them adds a
second row. Within a page, switch between lists with a `Choice` in the toolbar.

**The top bar** holds breadcrumbs, the environment, search, and the account. The last breadcrumb of a section opens a
menu of its siblings, which replaces the sections when the sidebar is collapsed. The environment is part of the address
as `?env=<slug>` and survives navigation. It appears only on pages that it changes.

**Panels** use `SplitPane`, which collapses, resizes by pointer and keyboard, and stores its width per browser.

## Terminology

Use the new word in labels, headings, messages, the website, and the public documentation. API names, command names, and
permission keys don't change. Where a term is Runtime's own, introduce it once on the page that relies on it.

| Old or internal word | Use | Notes |
| --- | --- | --- |
| Control plane | Runtime server | |
| Enrol, enrolment token | Add a machine, setup token | |
| Cordon, uncordon | Pause new instances, resume new instances | The status reads “No new instances”. What already runs there keeps running |
| Desired state, desired count | Configured, configured instances | |
| Agent, when it means the computer | Machine | “Agent” is the service that runs on a machine, as in “The agent on syd-02 is offline” |
| Scope | Application, group, or workspace | Name the actual kind. For several kinds, write “applications and groups” |
| Root scope, root | Workspace | |
| Loop | Live changes | Edits found on running instances. Documentation may write “Live changes (Loop)” once |
| Loop policy | Live change policy | |
| Extensions | Plugins and themes | “Extension package” is the file that contains them |
| Deviation, drift | Differs from configuration | “3 files differ from the configuration” |
| Wants | Configured | |
| Observed state, has | Running | “Configured 1.21.4, running 1.21.3” |
| Layer, strata | Inherited from, set in | “Inherited from Game servers”, “Set in this application” |
| Patch, semantic patch | Override | |
| Effective configuration | Result | “Result after inheritance”, where the distinction matters |
| Datastore | Database | “Datastore” covers caches too, so list the kind beside each entry |
| Grant | Access, role | “Give access”, “Mara has Operator on Survival” |
| Provider, of an instance | Runs with | “Runs with Docker” |
| Placement | Machine selection | Keep “placement” in documentation of the scheduler |
| Target | Deployment target | Never alone |
| Unmanaged file | File outside the configuration | “Unmanaged” may label a column or filter |
| Bulk operation | Bulk action | |
| Data kept after removal | Retained data | |
| Takeover | Use data from a removed instance | |
| Home, included in | Belongs to, also in | |
| Administrative hold | Hold | |
| Proposal | Change request | Draft → change request → published revision |
| Release | Release | The exact files and settings built for deployment. Explain it once per page |
| Revision | Revision | A published version of the configuration, “Revision 48” in sentences and headings, and `r48` only in a column or badge that is headed “Revision” |
| Live files, deployment files | Live files, configuration | “Live files” affect one instance now. “Configuration” affects instances at their next deployment |

Actions are verbs: **Start**, **Stop**, **Restart**, **Deploy**, **Save to draft**, **Publish**, **Discard**. Write “All
environments”, never “global”. Follow the shared editorial standard for everything else.

## Colour

Every colour is a token in `web/src/styles/index.css`, and a test rejects literals anywhere else. Extension themes may
replace any token, so never assume its value.

| Token | Use |
| --- | --- |
| `rail` | The sidebar, the darkest surface. `rail-lift`, `rail-ink`, and `rail-mute` are used only on it |
| `ground` | Top bar, trees, and side panels |
| `sheet` | The page |
| `sunk` | Code, console, column headings, and toolbars set into a page |
| `field` | Inputs, pickers, and ticks: white in the light theme, and `sunk` in the dark theme |
| `raised` | Menus, dialogs, popovers, and toasts |
| `hover` | The row or control under the pointer |
| `rule`, `line`, `edge` | Dividers, outlines of buttons and panels, and outlines of fields, from faint to strong |
| `ink`, `ink-soft`, `ink-mute` | Content, supporting text, and labels |
| `azure` | The bar or underline that marks the current tab, page, or row |
| `here`, `here-wash` | Azure as text, icon, or focus ring, and the fill of a selected row |
| `action`, `action-hover`, `on-action` | The primary button, a checked box, and progress of the person's own work |
| `gain-fill`, `warn`, `fail` and their washes | Status, described below |
| `ansi-*` | Colours that an application asked for in its console output |

Azure, `#007FFF`, is the only accent. The label on an azure button is near-black: white reaches only 3.8:1 against
azure, and darkening the azure was what made it look dull. In the dark theme `here` is azure itself. In the light theme
it is deepened until text is readable. [Custom branding](branding.md) replaces these tokens and applies the same rules to
the chosen colour.

Text keeps at least 4.5:1, and field outlines and marks at least 3:1. Colour is never the only sign of anything.

Status uses a shape, a colour, and a word:

| Tone | Shape | Meaning |
| --- | --- | --- |
| `settled` | Filled green circle | Running, deployed, online, done |
| `moving` | Turning half circle | Starting, deploying |
| `waiting` | Dashed circle | Queued, or waiting for approval |
| `idle` | Open circle | Stopped on purpose, cancelled |
| `unknown` | Amber square with a dash | No recent report. The instance may still be running, and the text says so |
| `warning` | Amber triangle | Needs a person |
| `failed` | Red square with a cross | Failed or damaged |

The word beside a healthy status stays neutral. Only a status that needs someone colours its text.

## Typography

Familjen Grotesk sets the interface, and Cascadia Mono sets what a machine reads. Both are self-hosted, with their
licences in `web/public/fonts`.

| Class | Size and line | Use |
| --- | --- | --- |
| `text-tiny` | 11.5/16 | Shortcuts, counters, and captions inside charts |
| `text-note` | 12.5/18 | Column headings, hints, and metadata |
| `text-base` | 14/20 | Everything by default |
| `text-code` | 13/20 | Monospace |
| `text-lead` | 16/22 | Section and dialog headings |
| `text-name` | 22/28 | The title of a page |
| `text-display` | 32/36 | Sign-in and setup only |

Use `font-medium` for names and labels and `font-semibold` for headings. Don't use capitals or letter spacing for
hierarchy.

Monospace is for code, console output, commands, digests, tokens, and values that someone would paste into a terminal. File
names, folder names, paths in breadcrumbs and lists, application names, revisions, sizes, and dates use Familjen Grotesk.
Its figures are tabular, so numbers align in columns.

## Density and shape

- Controls are 32px high, or 28px in toolbars and rows (`small`). On touch screens they grow to 40px and 36px.
- Table rows are 36px with one line and tree rows 28px. Menus use 28px rows.
- Pages have 24px side padding, or 16px on a phone. Sections are 28px apart, and related controls 8px.
- Forms are at most 40rem wide and prose 44rem. Tables, logs, and editors use the full width.
- Radii are 2px for marks, 4px for controls, and 6px for floating surfaces.
- Only floating surfaces have a shadow. A border around a group needs a reason, such as an independent scroll area.
- Breakpoints are 40, 56, 72, and 90rem. Below 56rem the sidebar and side panels become drawers. No page scrolls
  sideways. Tables, code, and toolbars scroll inside themselves or move actions into a menu.

## Components

All of these are in `web/src/ui`. Extend one before writing another.

| Need | Use |
| --- | --- |
| One main action, other actions, a toolbar action, something destructive | `Button` with `primary`, `plain`, `quiet`, `danger`. At most one `primary` per page or dialog |
| An action that is not possible at the moment | `Button` with `reason`, and `Item` with `disabled` and `note` |
| An icon without a label | `Button` with `icon` and `aria-label`. Its tooltip comes from the label |
| Actions of one thing | `Menu` on a “more” button, and the same items in `ContextMenu` |
| A short list of fixed options | `Choice` for up to four, and `Select` for more |
| Choosing among many, such as instances or applications | `Picker`, which can be searched |
| A day, a time of day, or both | `DateField`, never a native field, whose calendar ignores the theme |
| On or off, effective at once | `Switch` |
| On or off, saved with a form | `Checkbox` |
| The main action of a settings panel | `PageActions`, which places it beside the title of the page |
| Finding within a list | `SearchField` in a `Toolbar` |
| Any list with columns | `DataTable`, with sorting and selection. `Ledger` for static rows with custom cells |
| Actions for selected rows | `SelectionBar` |
| A hierarchy | `TreeRow` inside an element with the role `tree` |
| Pages of one subject | `ViewTabs`, up to six, which become a menu where they do not fit. Beyond that, `SettingsLayout` |
| Settings of any level | `SettingsLayout` with `SettingsSection` and `SettingRow` |
| Two areas side by side | `SplitPane` |
| A decision or a form of a few fields | `Dialog` with `Form` |
| Details of a row without leaving the list | `Popover` for a glance, or a `SplitPane` for work |
| A result of an action | `useToast`. A failure also stays beside its control, in `Refusal` |
| A condition that affects the page | `Callout`, with the tone `failed` for the reason of a failure |
| The code of an error | `CodeNote`, below a sentence that explains it |
| Nothing to show, loading, or failed | `Empty`, `Pending`, `Failure` |
| State | `Status` with a word, or `Glyph` where the word is next to it |
| A value that is configured and running | `Pair` |

Page titles, actions, and tabs go through `Page`. A detail page passes `crumbs`, and its title completes the breadcrumbs in
the top bar.

## Interaction

**Selection.** Content can be selected: text, table cells, identifiers, errors, code, and output. Controls and navigation
can't. The style sheet handles buttons, tabs, labels, menus, trees, and column headings. Mark other chrome with
`data-chrome`. Never disable selection on a container that holds content.

**Dragging.** `useInteractionGuard` in the shell cancels every drag that the browser starts by itself, including selected
text, links, and images. Fields and editors keep theirs. An element that is meant to be dragged has `draggable`, and needs
the same action in its menu. Dropping files works as usual.

**Context menus.** Right-clicking empty space or chrome does nothing. The browser's own menu opens on selected text,
readable text, links, fields, images, and anything inside `data-native-menu`. `ContextMenu` gives a resource its
own menu everywhere except on selected text, links, fields, and `data-native-menu` inside it. A link
that is the resource itself, such as the name of a file or instance, carries `data-resource` and opens the resource's menu.
Shift and right-click always opens the browser's menu. Everything in a context menu is also in a visible menu or has a
shortcut.

The text of a code editor has a menu as well. `CodeView` adds cut, copy, paste, select all, and find, and its `items`
add the actions of the open file. On a touch screen, the system's own commands for selected text stay.

**Keyboard.** `Ctrl K` or `⌘K` opens search, `Ctrl B` or `⌘B` the sidebar. Shortcuts need a modifier, because single
letters fire during dictation. Trees and menus are one tab stop with arrow keys, Home, End, and first-letter search. Focus
is always visible in azure and returns to the control that opened a dialog or menu. Show a shortcut with `Shortcut` in the
menu or tooltip of its action.

**Motion.** Colour changes take 100ms, and menus, dialogs, and panels at most 160ms. Only work in progress moves
continuously. Reduced motion removes all of it.

**Memory.** Panel widths, collapsed areas, view modes, and sorting are preferences of the browser, through
`usePreference`. Anything that someone might share belongs in the address instead.

## Page states

| State | Behaviour |
| --- | --- |
| Loading | `Pending`, in the shape of what will appear. Keep earlier data on screen while it refreshes |
| Empty | What belongs here in one sentence, and the first action for those who may take it |
| Filtered to nothing | That nothing matches, and a way to clear the filters |
| Failed | What could not be loaded, and “Try again”. The rest of the page stays |
| Denied | Which access is missing, and who can give it |
| Disconnected | The last data, marked as possibly out of date |

## Feature rules

- **Saving and publishing.** Saving configuration adds to a draft and changes nothing that runs. The draft bar stays
  visible until the draft is published or discarded. The deployment dialog counts the draft changes that the deployment
  leaves out and links to them, and “Deploy” is a plain button while there are any.
- **Live files.** A change takes effect at once on one instance, and the next deployment may replace it. Say so before the
  first edit of a file that the configuration manages, and offer to edit the configuration instead. Request a file that
  may hold secrets only after the person asks for its content.
- **Live files and configuration side by side.** An instance's files switch between the two in place. The open path, the
  open folders, and the place in the text are shared. Each side keeps its own unsaved text, and a file that is missing on
  one side is explained there.
- **One tree at a time.** A page with a tree of files replaces the tree of applications with `ScopeSwitch`. While no file
  is open, the area beside the tree shows what deserves attention, such as unsaved text, draft changes, overrides, and
  recent files, instead of repeating the tree.
- **Room for the file.** Uploads, downloads, and file jobs each take one line above the files and open on request.
  Uploads and downloads open by themselves after a failure. A search replaces the list of the folder that it covers. In a
  narrow window, an open file leaves only the tabs of its page above the editor.
- **Unsaved text.** Only the person's own choice discards it. Moving between files keeps it, and leaving the page asks. If
  a file changed in the meantime, keep the text, show the difference, and replace exactly the version that was shown.
- **Consequences.** Before a deployment, removal, or revocation, say what will stop and what can be undone.
- **Permanent deletion.** List each item with its size and ask for the name of what it belonged to. A total that omits
  an unmeasured size says “at least”.
- **Secrets.** They can be entered and replaced, but are never shown again, prefilled, or kept after a dialog closes. A
  finding shows its place and never the value. A file without findings is not called safe.
- **Approval.** A workspace without policies shows no approval steps. Otherwise say how many approvals are missing and from
  whom, and why someone can't approve. If the reviewed state changes, ask for another look. The emergency override stays
  in the menu and never beside “Approve”.
- **Bulk actions.** List the instances, name those that will be refused, and show the list again if it changed. Report a
  result for each.
- **Broken configuration.** List every reason, and show only what is set here. Never leave a stale result on screen.
- **Applications in several groups.** Something belongs to one place and can also be in other groups. Show that with the link
  symbol and “Belongs to”. Dragging asks whether to move it or add it.
- **Console.** It fills the window and follows new output until someone scrolls or selects, then offers the way back. Draw
  only visible rows, show gaps where they are, and never store commands.
- **Imported and quoted content.** Text from an Egg, an application, or a plugin is shown as text and attributed.
- **One cause is one concern.** An offline machine is listed once, not once for each of its instances.
