# Interface Design

Runtime's central idea is that configuration arrives in layers, from the workspace through groups to one application in
one environment. The interface is built around that idea. It shows where you are, what comes from above, and where the
real state differs from the wanted one.

## Annotated Contents

- [Direction](#direction) - **Mandatory:** The look to aim for, what to avoid, and where it comes from.
- [Principles](#principles) - **Mandatory:** The rules that settle design arguments.
- [Information architecture](#information-architecture) - **Mandatory:** Where each thing lives, including future areas.
- [Signature elements](#signature-elements) - **Mandatory:** Strata, pairs, environment tabs, and the slant.
- [Colour](#colour) - **Mandatory:** What each colour means and where it may appear.
- [Status](#status) - **Mandatory:** Shapes, tones, and wording.
- [Typography](#typography) - **Reference:** Fonts and the scale.
- [Space and shape](#space-and-shape) - **Reference:** Density, radii, elevation, and breakpoints.
- [Motion](#motion) - **Reference:** Durations and when to animate.
- [Components](#components) - **Mandatory:** Rules for actions, lists, dialogs, and page states.
- [Keyboard and assistive technology](#keyboard-and-assistive-technology) - **Mandatory:** Accessibility requirements.
- [Wording](#wording) - **Mandatory:** The interface's vocabulary.

## Direction

**A quiet instrument in a dark room.** Runtime is near-black, neutral, and precise. The surfaces recede, and the state of
the system is the brightest thing on the screen. It should feel engineered rather than decorated, and calm even when
something has failed.

| Aim for | Avoid |
| --- | --- |
| Near-black surfaces with only a trace of cool tint | Pure black, navy, and visibly tinted greys |
| Small steps in lightness to show depth | Shadows, blur, gradients, or glow on ordinary surfaces |
| Thin, faint rules that are felt more than seen | Nested cards and a border around every group |
| Bright names and values beside dimmed supporting text | Everything at the same brightness |
| Azure for the mark, the primary action, focus, and where you are | Any other accent, and azure on icons, headings, or status |
| Large, confident page names in Familjen Grotesk | Small capitals, wide letter spacing, and decorative figures |
| Dense rows with room around the sections | Tiles of large statistics |

Dark is the leading theme, so judge new work there first. Light remains complete and must meet the same rules. It is
light throughout, including the rail and the application list, just as dark is dark throughout. Its page is white, its
text near-black, and its few greys neutral and pale. Never use a mid-grey or tinted surface.

Show the mark whole, in its own proportions, and never crop it or enlarge a part of it as decoration.

### References

Take the reasoning from these, not their appearance.

| Reference | What to take from it | What to leave |
| --- | --- | --- |
| Vontask's browser tools | The near-black ladder, neutral greys, faint lines, typeface, and azure, so both products look related | The glow and boxed lists, which suit browsing more than operating |
| [Linear's interface redesign](https://linear.app/now/how-we-redesigned-the-linear-ui) | Perceptual colour, little tint in the surfaces, and stronger contrast for content | Its accent and issue-tracker layout |
| [Linear's design refresh](https://linear.app/now/behind-the-latest-design-refresh) | Navigation dimmer than content, fewer icons, and structure that is "felt not seen" | Its warmer greys |
| [Vercel's Geist colours](https://vercel.com/geist/colors) | Few background levels, a fixed purpose for each step, and each border drawn once | Its monochrome identity |

## Principles

1. **Healthy is quiet.** Colour is spent only on what needs a person. A page where everything works is almost
   monochrome.
2. **Say where it comes from.** Every effective value names the layer that decided it.
3. **Show wanted and actual together.** When they agree, show one value. When they differ, show both, joined.
4. **Rules, not boxes.** Content sits on one sheet and is divided by lines. A card is never used only to group things.
5. **No invented numbers.** Everything shown comes from the API. Unknown is written as unknown, never as zero.
6. **Absent, not disabled.** An area that does not exist yet has no navigation entry.

## Information architecture

The shell has four parts: a dark rail for areas of the product, the scope tree, environment tabs, and the page sheet. The
tree and the tabs together give the position. The selected environment is `?env=<slug>` in the address and survives
navigation. "All environments" compares environments and is not merely an absent filter.

| Area | Answers |
| --- | --- |
| Overview | What needs attention |
| Changes | What is drafted, what waits for approval, and what was published |
| Loop | Which running files differ from the configuration, which files no release owns, and what needs a decision |
| Deployments | What is being rolled out, and what happened before |
| Instances | What runs where, and what removed instances left on their machines |
| Agents | Which machines there are, and what they can take |
| Secrets | Which encrypted values exist |
| Templates | Which kinds of application are described, in which versions, and which applications use them |
| Assets | Which large files exist, and in which versions |
| Activity | Who did what, and whether the records can be trusted |
| Settings | Environments, people, roles, tokens, policies, image registries, retention, the workspace, and for administrators of the installation its identity providers, accounts, and encryption keys |

A scope has the views Running (Contents for a group), Configuration, and, for an application, Releases. A group that
includes something also has Instances, which lists everything it contains and explains why each instance is there. The
same parts stay out of sight in a workspace where nothing is included. A scope that
holds a policy also has Policies, which shows every rule in effect there and the policy it comes from.

An instance has the views Overview, Console, and Files. Its name leads to the overview from every list of instances, and
its actions menu leads to the other two. The overview shows measured use beside the limits, ports, volumes, and crashes.
A view that the reader may not use has no tab, and its address explains which permission is missing. A view that the
instance's provider cannot offer says so in its place.

Activity has the views Records, Integrity and Delivery for those who may read every record, and Installation for
administrators.

Loop has the views Changes, Applications, Unmanaged files, and Searches. Groups, applications, and instances that a Loop
policy concerns have a Loop view with the same lists, limited to that place. A workspace without a Loop policy has no
entry for it in the rail, and the address explains what Loop does and how to begin. The rail counts the changes that wait
for a decision.

Future capabilities have these places:

| Capability | Place |
| --- | --- |
| Providers | A view under Agents |

## Signature elements

**Strata.** A small stack with one row for each scope, root at the bottom. A short second bar is that scope's layer for
the selected environment. A dark bar contributed, and the top contributing bar decided the result. Azure marks the
viewed scope. On a single scope, each environment has its own row. The glyph always comes with text or an accessible
description.

**Pair.** Desired and observed state in one element. Equal values are fused into one. Different ones are separated by a
slanted cut, "wants" on the left and "has" on the right. It is neutral while work is moving and amber when a person is
needed.

**Environment tabs.** The active tab is attached to the page sheet, because the environment is part of what the page is
rather than a filter on it.

**The slant.** The cut in the mark, in the pair, and in rollout segments is the same angle. Do not use it elsewhere.

## Colour

Tokens are defined in `src/styles/index.css` in OKLCH. Each theme has its own values. Use tokens only. Tailwind's palette
is removed.

Dark is not an inversion. Its surfaces rise in small steps of lightness: rail, ground, sheet, wells, floating surfaces,
and then hover. The darkest is still not pure black, and text is not pure white, because the harshest contrast makes
light text appear to bleed for some readers. Washes are deep rather than pale. Rules may be faint because they carry no
meaning alone, but control borders keep a contrast of at least 3:1 and text at least 4.5:1 on every surface.

| Token | Meaning |
| --- | --- |
| `ground`, `sheet`, `raised`, `sunk` | Behind the page, the page, menus and dialogs, and wells |
| `rule`, `edge` | Dividers, and the borders of controls |
| `ink`, `ink-soft`, `ink-mute` | Text, from primary to least prominent |
| `azure`, `mark` | Vontask's azure, `#007FFF`, and the top bar of the mark |
| `here`, `here-wash` | Selected, focused, or belonging to the viewed scope or to your draft |
| `action`, `action-hover`, `on-action` | The primary button, a checked box, and the progress of your own upload |
| `warn` | Someone should look at it |
| `fail` | It failed |
| `gain` | Added lines in a diff, and nothing else |
| `ansi-*` | Colours that an application asked for in its own output, and nothing else |

**Azure is the only accent.** Every accent token derives its hue from `--azure` with the relative `oklch(from …)` syntax,
because azure itself is too dark for small text on near-black and too light behind white text. Only the lightness and
chroma may change. All greys are neutral. Never write a colour outside `index.css`, and never add an accent of another
hue. `theme.test.ts` enforces these rules. Success is never green.

**Output keeps its own colours.** An application's console output is content, and its colours carry meaning that Runtime
did not choose. The six `ansi-*` tokens exist for it alone. Every colour that an application can ask for becomes the
nearest of these or a neutral, so all output stays legible in both themes, and blue is azure. Only
`features/sessions/output-row.tsx` may use them, which the same test enforces.

## Status

Every status has a shape and words. Colour only repeats them.

| Tone | Shape | Used for |
| --- | --- | --- |
| Settled | Filled circle | Ready, deployed, online |
| Moving | Half circle | Starting, rolling out |
| Waiting | Dashed circle | Queued, awaiting approval |
| Idle | Open circle | Deliberately stopped, cancelled |
| Unknown | Square with a dash | No recent report |
| Warning | Triangle | Differs from what is wanted and nothing is fixing it |
| Failed | Square with a cross | Failed or damaged |

Unknown is not failure. A silent agent's applications may still be running, and the text says so. One cause is one
concern: an offline agent is listed once, not once for each of its instances.

## Typography

Familjen Grotesk is the interface font. Commit Mono is for things a machine reads: paths, digests, revisions, slugs, and
configuration. Both are self-hosted.

| Step | Size | Use |
| --- | --- | --- |
| `tiny` | 12px | Rail labels and glyph captions |
| `note` | 13px | Secondary lines and column headings |
| `code` | 13px | Monospace in text and the editor |
| `base` | 15px | Everything else |
| `lead` | 18px | Section headings and dialog titles |
| `name` | 34px | The page's name |

Hierarchy comes from size and weight, not from capitals or letter spacing.

## Space and shape

Rows are 32 to 44px high on a pointer device and at least 44px on touch. Radii are 2, 4, and 6px. Only things that float
have a shadow.

Breakpoints are 40, 56, 72, and 90rem. Below 56rem the rail and tree move into a drawer. On phones a ledger row becomes a
labelled block with its actions at the top right, and dialogs rise from the bottom edge. No page scrolls sideways. Code
and tab strips may.

## Motion

Menus and dialogs appear within 180ms. Only work in progress moves continuously. Nothing moves when the system asks for
reduced motion.

## Components

- **Ledger.** The default for any list. Its name is the first column, and row actions are last.
- **Dialog.** For a decision or a short form. Longer work, such as editing a file, happens in the page. The button names
  the action, such as "Add to draft".
- **Workload.** Limits, volumes, the crash policy, stopping, and the installation and upgrade procedures are edited as
  settings and everything else as JSON, in the same layer. A setting left empty shows what it inherits and from which
  layer, or from which template. Fields the settings do not know are kept.
- **Broken configuration.** When a layer cannot be resolved, the page lists every reason and shows only what the scope
  sets itself. A result from before the mistake is never left on screen.
- **Template values.** A form asks first for what has to be filled in, and then for what has a default. It names the
  values that are still missing, and offers stored secrets rather than a field for a secret's text. Creating an
  application from a template and upgrading one both end in a draft, whose preview shows the effect.
- **Egg import.** The report comes before anything is saved. What works differently and what was left out come first,
  and the installation script is shown in full with a warning about its author. Saving stores exactly what was
  reviewed. Everything quoted from an Egg is text.
- **Reinstalling and taking over.** Both lead to the operation, where the progress and output of a procedure appear.
  The dialog for reinstalling lists what is replaced, kept, and written again. The one for a takeover says that two
  volumes change places, and why the instance that receives the data has to be stopped. A replacement often has the
  name of the instance it replaced, so the text calls the other one the removed instance. The operation page names the
  removed instance, agent, placement, and verification state of each taken volume, and says when its source is
  unavailable. Procedure output is labelled with the procedure name and phase so it stays distinct from deployment
  progress and hook output.
- **Permanent deletion.** Deleting data that nothing can restore lists each item with its size and asks for the name of
  what it belonged to. A size that was not measured is called unknown, and a total that omits one says "at least".
- **Home and included.** Something lives in its home and is also in other groups. An included entry carries a link symbol
  and the words "Lives in", in the tree as well as in lists. "Add to group" and "Change home" are separate actions with
  separate previews, and dragging asks which one is meant. Everything that dragging does is also in the entry's menu.
- **Bulk operations.** The dialog lists the resolved instances and names those that will be refused. If the instances
  have changed by then, it shows them again before it starts. The operation has a page with a result for each instance,
  where it can be paused, resumed, cancelled, and repeated for those that failed.
- **Credentials.** They can be entered and replaced but are never shown, prefilled, or kept after the dialog closes.
- **Editing.** Saving adds to the working draft and changes nothing that runs. The draft bar stays visible until the
  draft is published or discarded.
- **Consequences.** Before a deployment, removal, or revocation, say what will stop and what can be undone.
- **Approval.** A workspace without policies shows no approval steps. When a policy refuses an action, its dialog turns
  into a proposal and keeps what was written. Requirements say how many approvals are missing, from whom, and which
  policy asks. A person who cannot approve reads why instead of finding a missing button.
- **Reviewed state.** An approval covers what the page showed when it opened. If that becomes different, the page asks for
  another look before it offers approval again.
- **Emergency override.** Lives in the actions menu, never beside Approve. The dialog lists the exact requirements that
  would be skipped, and asks for a reason and a confirmation.
- **Console.** Fills the window and scrolls by itself. It follows the newest output until the reader scrolls up or
  selects text, and then holds still and offers the way back. Missing lines are shown where they are missing. Only rows
  in sight are drawn, and memory is bounded. Commands can be recalled until the page is left. They are never stored,
  because they may hold secrets.
- **Live files.** A change takes effect at once, so it never joins the working draft. Before a file from the
  configuration is changed, a notice says that the change affects one instance and lasts until the next deployment, and
  offers to change the configuration instead. A file that may hold secrets is requested only after the reader asks for
  its content. The live directory and each volume are separate places with their own address, so the choice between them
  stands above the path.
- **Unsaved text.** Nothing but the reader's own choice discards it. If a file changed in the meantime, the page keeps
  the text, compares it with the other version, and lets the reader combine them. Saving then replaces exactly the
  version that was shown.
- **Live changes.** The list starts with what needs a decision and shows an edit once, however many instances made it.
  A change names each key with its inherited, old, and new value and says whether the key is set, removed, or inherited
  again. The source text is the second view. A decision always says what happens to the running file and what happens to
  the configuration, asks for a reason, and reports a result for each change of a selection.
- **Credentials in files.** A finding shows its place, the kind of evidence, and the confidence, and never the value or
  its length. The text says that detection can be wrong in both directions, so a file without findings is never called
  safe. "Not a credential" prepares a rule for exactly that file and key.
- **Policy editor.** Loop and detection policies have a page of their own instead of a dialog. The settings that decide
  most come first, every field shows its default, and a warning stands beside the choice it concerns. Ordered rules can
  be tested against a path before they are saved.
- **Radix.** Supplies behaviour only. Its styling, and that of any copied component, is replaced.

Each page designs these states:

| State | Behaviour |
| --- | --- |
| Loading | Ruled placeholders in the shape of the rows to come, announced to assistive technology |
| Empty | Says what belongs here and offers the first action to those who may take it |
| Error | Names what could not be loaded and offers a retry. The rest of the page stays |
| Denied | Says that access is missing and who can grant it |
| Disconnected | Keeps the last data and says that it may be out of date |

## Keyboard and assistive technology

WCAG 2.2 AA is the floor. [Accessibility](accessibility.md) says how it is checked. `Ctrl K` or `⌘K` opens search.
The tree is one tab stop with arrow keys, Home, End, and first-letter search. Focus is always visible in azure. Changing
state is announced through a status region. Input text is at least 16px on touch, so phones do not zoom.

## Wording

Follow the shared editorial standard, and use the terms in the domain model. Buttons are verbs. Write "All environments",
never "global" or "default". Revisions are `r48`, and digests show seven characters with the full value available to copy.
A proposal is submitted,
approved, and then published, applied, or started. Relative times carry the exact time. Errors say what happened and what to do next.
