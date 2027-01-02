# Interface Design

Follow the [Editorial Standard](editorial-standard.md) for all human-readable text, including interface copy.

An interface can pass every test and still be tiring to use. Someone who has to read twenty navigation entries to find
a log, or whose selected text slides away under the pointer as they try to copy it, has met a defect that no type
checker reports. This guide covers the decisions that prevent such defects. Apply it whenever you design, build,
restyle, or review something a person operates on a screen, including dashboards, websites, documentation sites, and
desktop applications. Its examples use web terms. On other platforms, apply the same intent through native facilities.

## Annotated Contents

- [Principles and product direction](#principles-and-product-direction) - **Mandatory:** Keep universal quality separate from a product's own look.
- [Before building](#before-building) - **Mandatory:** Tasks, existing components, and references to settle first.
- [Information architecture](#information-architecture) - **Mandatory:** Organise around what people look for, and limit primary navigation.
- [Navigation and context](#navigation-and-context) - **Mandatory:** Addresses, tabs, switching in place, and remembered state.
- [Hierarchy and density](#hierarchy-and-density) - **Mandatory:** One clear focus per screen and useful use of space.
- [Design systems](#design-systems) - **Mandatory:** Tokens, one component per role, and a complete set of states.
- [Typography](#typography) - **Mandatory:** A small type scale and restrained use of monospace.
- [Colour and themes](#colour-and-themes) - **Mandatory:** Contrast, semantic colour, and two deliberately designed themes.
- [Layout and overflow](#layout-and-overflow) - **Mandatory:** Widths, narrow windows, long values, and scrolling.
- [Native-feeling interaction](#native-feeling-interaction) - **Mandatory:** Selection, dragging, context menus, and browser behaviour.
- [Keyboard and accessibility](#keyboard-and-accessibility) - **Mandatory:** Focus, operability, names, and target sizes.
- [Actions and feedback](#actions-and-feedback) - **Mandatory:** Labels, confirmation, forms, and unsaved work.
- [Loading, empty, and error states](#loading-empty-and-error-states) - **Mandatory:** Each state designed for its cause.
- [Motion](#motion) - **Mandatory:** Short, purposeful, and reducible.
- [Websites and documentation](#websites-and-documentation) - **Mandatory:** More restrained conventions for pages people read.
- [Verification](#verification) - **Mandatory:** Evidence from the rendered interface, beyond passing tests.

## Principles and product direction

Two kinds of decision meet in every interface. Contrast, focus order, and the fate of unsaved work have answers that
hold for any product, and this guide gives them. Hue, typeface, corner radius, background darkness, and personality
belong to the product. Take those from its brand definitions, existing design tokens, and own design guide. Where none
exist, choose a direction that suits the audience, record it with the project, and keep to it.

Never carry one product's look into another because it worked there. Numbers in this guide are starting points unless
they are described as requirements, and a repository's own design guide takes precedence over them. Accessibility
requirements and the protection of a person's work are never traded for appearance.

Avoid the unconsidered default as well. Large rounded cards in a grid, a decorative gradient, an icon in a tinted
square above every heading, and generous padding around very little information can be assembled without knowing
anything about the product. If the same screen could serve an unrelated company after a change of logo, the design has
not yet responded to its content.

## Before building

1. **Write down the tasks.** Name the three to five things people most often come to do, in their words, such as
   “restart the server that is misbehaving”. Judge the finished screen against this list.
2. **Identify what they already know.** People arrive with habits from file managers, editors, and competing products.
   Depart from a familiar arrangement only when the departure helps them.
3. **Look at how strong products solve the same problem.** Study their behaviour in use, including narrow windows, long
   lists, and keyboard operation. A screenshot shows none of those.
4. **Inventory the components that exist.** Extend the one that fits before writing another.
5. **Collect realistic data.** Obtain or generate names of realistic length, lists of realistic size, and at least one
   record in each abnormal state. A layout judged against three tidy rows has not been tested.

Settle shared decisions such as navigation, tokens, and core components before several people or agents build screens
that depend on them.

## Information architecture

Organise the interface around the objects and tasks people have in mind. The structure of the code, the database, or
the API may inform that arrangement but must not dictate it. Features are especially prone to becoming one navigation
entry each, in the order they were built.

| Structure taken from the implementation | Structure taken from the work |
| --- | --- |
| Entities, Bindings, Revisions, Jobs, Workers, Policies | Servers, Configuration, Activity, Settings |
| A “Revisions” page listing every change to everything | A history view on the item that changed |
| Logs, metrics, and files as three global pages with a server picker | One server page with its logs, metrics, and files |

- Make the thing people come for most often the most prominent destination, and the usual landing place.
- Keep primary navigation to roughly five to eight destinations. Beyond that, group related destinations, move a feature
  to the object it concerns, or place administration under settings. Hiding entries behind “More” without regrouping
  them only postpones the problem.
- Show secondary features where they become relevant. A failed deployment can link to the exact log without a permanent
  navigation entry for failures.
- Distinguish what affects everything from what affects one item, both in placement and in wording. Someone editing a
  shared default has to see that before typing.
- Keep a structure used by one area inside that area. A tree of folders belongs beside the files and has no place in
  the sidebar of every other screen.
- Name destinations with words people would search for. Follow the
  [technical accessibility](editorial-standard.md#technical-accessibility) principles for terms particular to the
  product.

**Check:** give each task from your list to someone who has not read the source, or walk it through strictly from what
is visible. Any step that requires knowledge of the internals is a fault in the structure or the label.

## Navigation and context

Every view worth returning to needs its own address, including the selected tab, the open item, and significant
filters. Back returns to the previous view with its scroll position, filters, and selection intact. When an address
changes, redirect the old one. A passing state such as an open menu does not belong in the history.

Show where the person is through the active navigation item, the page title, and breadcrumbs when the hierarchy has more
than two levels. Use the same name in the link, the title, and the browser tab.

Choose the pattern by the number and the nature of the destinations.

| Situation | Pattern |
| --- | --- |
| Two to five short views of one object | Tabs |
| Two to four modes of the same content | Segmented control |
| Six or more sections, or sections that will grow | Vertical navigation, grouped under headings |
| A deep hierarchy that people browse | Tree, or folder browsing with breadcrumbs |
| A large set of known names | Search, with recent items |

Horizontal tabs that run out of room are a sign that a different pattern is needed. Never leave a partially visible tab
as the only hint that more exist. In a narrow window, replace the row with a menu that names the current section, or
with a list that leads to each one.

Switch context in place when the person is still working on the same thing. Moving between the live and the saved
version of a file should exchange the contents of the editor while keeping the file, the cursor, the scroll position,
and any unsaved text. Opening another page would make them find their place again. Label the current context beside the
content it governs, and explain the consequence of editing there.

Let people collapse and resize auxiliary panels, and remember the result for each person along with sort order, view
mode, and expanded folders. Provide a minimum size and a way to restore the default. Remembered state must never conceal
something essential, such as a filter that quietly hides most of a list on the next visit.

## Hierarchy and density

Decide what should be seen first, second, and third on each screen, and check the decision by looking at a blurred
screenshot. Establish the order with position, size, weight, and contrast. Borders and coloured boxes are weaker tools,
because they draw attention to everything inside them equally.

- Give a view at most one primary action. If three buttons are filled with the accent colour, none of them is primary.
- Group by proximity first, with less space inside a group than between groups. Add a divider when spacing alone is
  ambiguous, and a surface when the group is a separate object. Avoid cards inside cards.
- Match density to the work. A tool used all day benefits from compact rows and more visible data, while a decision made
  once a year deserves room and explanation.
- Spend space on information. A card that holds one number, an icon, and a caption is often better as a cell in a table
  that allows comparison.
- Use a table to compare the same attributes across many items, a list to find one item, and cards only when each item
  has a distinctive visual or varied content.
- Keep supporting detail within reach without letting it compete. The origin of a value can sit in a popover, a margin
  marker, or a collapsible panel, leaving the editor for editing.

## Design systems

Define colour, spacing, type, radius, border, shadow, and duration as named tokens, and use them everywhere. Name them
by role, such as `surface-raised` and `text-muted`, so that a theme can change the value without a search through
components. A literal colour or an odd pixel value in a screen is a defect unless a comment explains it.

Keep one component for each role. Two slightly different dropdowns are more noticeable than one plain one. When a screen
needs something new, extend the shared component so every screen benefits, or compose existing parts. Controls placed in
a row share a height, a baseline, a radius, and a focus treatment.

Design the whole set of states when creating a component.

| Kind | States to cover |
| --- | --- |
| Any control | Default, hover, pressed, focused by keyboard, disabled, busy |
| Input | Empty, filled, invalid, read-only, filled in by the browser |
| Selectable item | Selected, selected and hovered, selected while focus is elsewhere, partially selected |
| Collection | Loading, empty, filtered to nothing, failed, one item, thousands of items |
| Container | Short content, overflowing content, very long unbroken values |

Distinguish hover, selection, and keyboard focus from one another, since all three can apply to adjacent rows at once.

Style native controls consistently with the rest of the application. Replace one only when it cannot meet the need, and
then reproduce what the browser provided, including type-ahead in a list, arrow keys, Escape, form submission, screen
reader semantics, and behaviour on touch devices. An established accessible component library is usually a better
foundation than a new implementation. A custom dropdown must also escape clipping containers and flip when it reaches
the edge of the window.

Use one icon family at consistent sizes and stroke weights. Give an unfamiliar icon a visible label. Icons for closing,
searching, and adding can stand alone with an accessible name and a tooltip.

## Typography

- Define a small scale, ordinarily four to six sizes and two or three weights. Before adding a size, try weight, colour,
  or spacing.
- Keep body text in an application at 13 px or larger, and at 16 px or larger on pages meant for reading. Use relative
  units so that the browser's font size setting is respected.
- Use a line height of about 1.5 for paragraphs, and 1.2 to 1.35 for headings and single-line rows. Limit paragraphs to
  roughly 45 to 80 characters per line.
- Align numbers that are compared in a column to the right and use tabular figures. Use them for changing values too, so
  that a counter does not shift its neighbours.
- Use sentence case, and reserve all capitals for very short labels if the product uses them at all.
- Load only the weights in use, and choose fallbacks with similar metrics so text does not jump when the font arrives.

Monospace is for text whose characters must align or be distinguished individually, such as code, console output,
commands, hashes, and keys that are copied. Use the interface typeface for navigation, labels, file and folder names,
headings, statuses, and ordinary values, including numbers with tabular figures. Setting names in monospace to look
technical makes them wider and harder to scan, and weakens the signal where it is useful.

## Colour and themes

Give each colour a job. Typical roles are background, raised surface, border, text, muted text, accent, and the statuses
for success, warning, danger, and information. Use the product's accent at its defined value for the primary action, the
active item, and links. Several improvised tints of it will look like mistakes. Keep status colours for status, so that
a red element always deserves attention.

Text needs a contrast ratio of at least 4.5:1, or 3:1 when it is large. Borders that identify a control, meaningful
icons, and focus indicators need 3:1 against what surrounds them. Measure muted text and placeholders on every surface
where they appear, because these are easily missed. Pair colour with a word, an icon, or a shape wherever it carries
meaning.

Design light and dark as two themes of equal standing. Inverting one rarely produces the other.

- In a dark theme, show elevation mainly through lighter surfaces and fine borders, as shadows barely register. In a
  light theme, shadows and slight shading do more of that work.
- A saturated colour that works as a button fill may be illegible as small text on the same background. Provide a
  separate token for accent-coloured text where necessary.
- Check charts, syntax highlighting, illustrations, logos, selection, and embedded content in both themes.
- Set `color-scheme` so that native controls and scrollbars match, and apply the chosen theme before the first paint to
  prevent a flash of the wrong one. Follow the system preference until the person chooses.
- In forced-colours mode, make sure controls still have visible edges and focus.

## Layout and overflow

Decide what the extra width is for before letting content fill it. Editors, tables, consoles, and canvases benefit from
the whole window. Forms and prose do not, so limit a form to about 640 px and a paragraph to its line length, and keep
them aligned with the page heading. On an ultrawide display, a label must not end up far away from its value, or an
action far from the row it affects.

Work through at least 360 px, 768 px, 1280 px, and 1920 px or wider. Let the content determine where the layout changes,
and prefer container queries for components that appear in panels of varying width. In a narrow window, the sidebar
becomes a drawer, a second panel becomes a separate view, and a table drops its less important columns or becomes a list.
No essential function disappears. Content must also reflow at 320 CSS pixels, which is what a 1280 px window provides at
400% zoom, without scrolling in two directions, except where the two-dimensional layout is essential, as in data tables
and maps.

Long values are normal. Decide for each one whether it wraps, truncates, or scrolls.

- Truncate a name at the end, and a path or identifier in the middle when its ending is what distinguishes it. Make the
  full value available to keyboard and touch users as well as on hover.
- Wrap anything the person must read in full, especially errors. Allow long unbroken strings to break.
- Set `min-width: 0` on flexible children that should truncate. Without it, a long name pushes the controls beside it
  out of the container.

Limit each view to one main scrolling area, plus independent panels with an obvious boundary. Avoid a small scrolling
box inside a scrolling page. Keep the header of a long table and the actions of a long form in view, without covering
the focused element. Reserve space for images, scrollbars, and late content so nothing moves under the pointer.

Scrollbars should be thin and quiet, visible enough to show that content continues, and easy to grab. Never remove the
scrollbar from a scrollable region without another clear indication, and never replace native scrolling physics.

## Native-feeling interaction

Browser behaviour was designed for documents. In an application, some of it is valuable, some can be replaced with
something more useful, and some is only noise. Decide for each kind of element. Turning off selection, dragging, or
right-click for the whole page breaks copying, editing, and links, and must never be used as a shortcut.

| Element | Text selection | Native dragging | Right-click |
| --- | --- | --- | --- |
| Buttons, tabs, menus, toolbars, sidebar | Prevent | Prevent | Suppress, except on links |
| Labels and headings that identify content | Allow | Prevent | Native when text is selected |
| Logs, code, errors, identifiers, prose | Allow | Prevent | Native, or an equivalent menu with Copy |
| Inputs, text areas, editors | Native | Native | Native, or a complete editor menu |
| Files, rows, and other resources | Prevent on the row when it has selection of its own | Only where a drop does something | Application menu |
| Links within content | Allow | Native on reading pages, prevented in an application | Native |
| Decorative images and icons | Prevent | Prevent | Suppress in an application |

### Text selection

Apply `user-select: none`, with the `-webkit-` prefix that Safari requires, to the shared control and navigation
components. A double-click on a button or a drag that begins in the sidebar will then leave no stray highlight. Leave
content selectable. If a row has to prevent selection because clicking and dragging mean something else there, offer
Copy for its name and identifier.

Selecting text must not trigger the element around it. When a clickable row contains selectable text, ignore the click
that ends a selection. Keep the copied result clean by excluding line numbers, prompts, and decorative characters. Give
commands and keys a copy button that confirms success.

### Dragging

Selecting text and dragging text are separate behaviours, and allowing the first does not require the second. Browsers
make images, links, and the current selection draggable by default, which is why a person adjusting a selection can end
up pulling a ghost copy of it across the window.

Set `draggable="false"` on links and images in the application's shared components. A selection has no such attribute,
so its `dragstart` event has to be cancelled. One listener can handle every case while leaving intentional sources and
editable fields alone.

```ts
const INTENTIONAL = "[draggable='true'], input, textarea, [contenteditable]:not([contenteditable='false'])";

function suppressDrag(event: DragEvent): void {
    const target: EventTarget | null = event.target;
    const element: EventTarget | null = target instanceof Text ? target.parentElement : target;

    if (element instanceof Element && element.closest(INTENTIONAL)) {
        return;
    }

    event.preventDefault();
}

document.addEventListener("dragstart", suppressDrag);
```

Do not rely on `-webkit-user-drag`, which is not a standard property and is not supported by every browser. Resizing and
sorting built on pointer events do not use `dragstart`, and neither do files dragged in from the operating system, so
this listener leaves them working. Test them anyway.

Where dragging is intentional, show that an item can be moved, what is being moved, and where it may be dropped. Scroll
near the edges, cancel on Escape, and explain a refused drop. Begin after a few pixels of movement, so a click with an
unsteady hand remains a click. Every drag operation needs an alternative that uses single clicks or taps and the
keyboard, such as “Move to…” in a menu. Accept files only in a marked area, and prevent the browser from opening a file
that was dropped beside it.

### Context menus

When someone right-clicks, decide in this order.

1. Inside an editable field, keep the native menu. An editor may supply its own if it includes cut, copy, and paste.
2. On selected text, keep the native menu so that copying and searching work.
3. On a resource such as a file or a server, open the application's menu for it. If its name is a link, include “Open in
   new tab” and “Copy link”.
4. On an ordinary link or other content worth copying, keep the native menu.
5. On empty space and controls, suppress the menu. If the surrounding area accepts actions, as an empty part of a folder
   does, show those instead.

An application menu contains the actions that apply to that item, in a consistent order, with destructive ones last and
separated. Right-clicking an item outside the current selection selects it first, and right-clicking inside a selection
acts on all of it, with the count shown. Hide actions that can never apply. Disable those that are temporarily
unavailable and say why.

Right-clicking is a shortcut, so every action must also be reachable from a visible control, commonly a “More actions”
button that opens the same menu. Touch users have no dependable equivalent, and many people never try it. The menu key
and Shift+F10 must open the menu beside the focused item, since such an event may carry no useful pointer position.

### Browser behaviour to preserve

- Use real links for navigation, so that middle-click, modifier-click, and “Copy link” work. Use buttons for actions.
- Never block paste, password managers, zoom, or find in page. A virtualised list defeats find in page, so give it a
  search field of its own.
- Do not take over shortcuts that belong to the browser, operating system, or screen reader. An application may
  reasonably claim one such as Ctrl+S in an editor, where the browser's behaviour is of no use.
- Ignore Enter while an input method is composing text.
- Keep cursors conventional. A text cursor over a label or a hand over something that does nothing misleads.

## Keyboard and accessibility

Meet WCAG 2.2 level AA. Semantic HTML provides much of it, so prefer a `button`, `a`, `dialog`, or `label` to a generic
element with a role.

- Everything that can be done with a pointer can be done with the keyboard, in an order that follows the visual layout.
- Focus is always visible. Use `:focus-visible` with an outline of at least 2 px, and never remove an outline without a
  replacement.
- A composite control such as a tree, tab list, menu, or grid takes one stop in the tab order, with arrow keys moving
  inside it. Follow the [ARIA Authoring Practices][apg] for its keys and roles. In a tree, Right opens or enters a
  folder, Left closes it or moves to the parent, and typing finds a name.
- A panel divider can be focused and moved with the arrow keys.
- A dialog takes focus when it opens, contains it, closes on Escape, and returns focus to the control that opened it.
  After an item is deleted, focus moves to its neighbour. Live updates never move focus or the caret.
- Every control has an accessible name that contains its visible label. Announce results that appear elsewhere on the
  screen through a live region, at a rate that can be followed.
- Pointer targets measure at least 24 by 24 CSS pixels or have equivalent spacing. Aim for 44 by 44 on touch devices.
  The clickable area can exceed the visible icon.
- Nothing essential depends on hover.

Shortcuts help frequent users when they can be discovered. Show them in menus and tooltips, use the platform's own
modifier, and provide a list if there are more than a few. Single-letter shortcuts must not fire while someone is
typing, and WCAG requires a way to turn them off, remap them, or limit them to a focused component.

## Actions and feedback

Name a button after what it does, as in “Restart server” or “Delete 3 files”. “OK” and “Submit” leave the person to
remember the question. Keep the same verb through the button, the dialog, and the result.

Choose the safeguard by consequence and reversibility.

| Action | Safeguard |
| --- | --- |
| Easily reversed, such as archiving | Perform it and offer Undo |
| Disruptive but recoverable, such as a restart | Brief confirmation naming the target and the effect |
| Destructive and permanent | Confirmation stating what is lost, with a button that names the action |
| Permanent with wide effect | Also require the name to be typed |

Confirming everything trains people to confirm without reading.

Acknowledge every action within about 100 ms, even if the work takes longer. Show progress on the control that started
it, prevent accidental repetition, and report the outcome where the person is looking. Update the interface before the
server responds only when failure is rare and reversal is clean. A server that is still starting must not be shown as
running.

Use a transient notification for a success that needs no response. An error that requires action stays in place, next to
its cause, until it is resolved or dismissed.

Forms keep labels visible above or beside their fields, since a placeholder disappears as soon as it is needed. State
the format and limits before submission. Validate a field when the person leaves it, and remove the error as soon as the
value is corrected. After a failed submission, preserve every value and move focus to the first problem. Leave the
submit button enabled in most cases, and give anything that is disabled a visible reason nearby.

Unsaved work survives a failed request, an expired session, and a change of view. Mark it visibly, warn before it would
be lost, and never overwrite it with a live update. When the underlying version has changed, offer a comparison.

## Loading, empty, and error states

Show cached or partial content as soon as it is available, and load regions independently so that one slow request does
not hold up the page. A result that arrives within about 300 ms needs no indicator, which would only flicker. Beyond
that, use a skeleton that matches the shape of the coming content, or a small spinner in a control. For work that may
last over ten seconds, show progress or the current step, and allow the person to leave or cancel. Keep the old data
visible while it is refreshed.

An empty region can have several causes, each with its own message and action.

| Cause | What to show |
| --- | --- |
| Nothing has been created | What belongs here, and the action that creates the first one |
| A search or filter matches nothing | The active terms, and a way to clear them |
| The person lacks permission | That access is missing, and who can grant it if known |
| The request failed | What failed, whether anything was affected, and Retry when it is safe |
| The source is offline | The last known data with its time, clearly marked as old |

Showing “No servers” after a failed request is a false statement and may send an operator to investigate the wrong
problem. Contain a failure in the region it affects and leave the rest usable. Follow
[Errors and diagnostics](editorial-standard.md#errors-and-diagnostics) for the wording.

## Motion

Animate to show where something came from, what changed, or that input was received. Small changes such as hover and
pressed states take 100 to 150 ms, and panels and dialogs 150 to 250 ms, easing out as they arrive. Leaving is faster
than entering. Animate `transform` and `opacity` where possible, since animating layout is prone to stutter.

Motion must never delay input. Do not animate typed text, large lists, or something opened dozens of times an hour, and
avoid decorative movement that loops beside content. Under `prefers-reduced-motion`, remove movement and scaling while
keeping instant or faded state changes, so that feedback is not lost.

## Websites and documentation

People come to these pages to read, and expect a browser to behave like one. Keep native context menus, selectable text,
and draggable links within content. Prevent selection and dragging only on controls, decorative artwork, and logos.
Dragging selected text may also be suppressed.

Keep the site and the application recognisably related through shared brand colours, type, and core components. A
documentation site needs a visible sense of place, working search, headings that can be linked to, code that can be
copied without its prompt, and a comfortable line length. Show the actual product in illustrations wherever possible,
and replace them when its design changes. Content and navigation should remain usable while scripts are still loading.

## Verification

Compilation, unit tests, and source inspection cannot establish that an interface is good. Open it, use it, and look at
it. Before handing over visible work, carry out these checks in proportion to the change.

1. Complete each task from your list in the running interface, starting from the usual landing page.
2. View screenshots in light and dark themes at a desktop width and a narrow one. Look at alignment, clipped text,
   uneven spacing, competing emphasis, and mismatched controls, then correct what you find and look again.
3. Repeat with realistic volume, meaning dozens or hundreds of items, deep folders, the longest plausible names, and one
   item in each abnormal state.
4. Force the loading, empty, filtered, failed, and forbidden states.
5. Put the pointer aside and complete the main task by keyboard, watching that focus remains visible.
6. Test the interaction conventions explicitly, both for what they prevent and for what they must preserve.

| Attempt | Expected result |
| --- | --- |
| Double-click a button, and drag across the sidebar | Nothing is highlighted |
| Select part of a log or an error and copy it | The copied text is exact |
| Drag that selection, an icon, or a navigation link | No ghost image appears |
| Edit, select, paste, and right-click in a field | Everything behaves natively |
| Use each intentional drag, and its alternative | Both produce the same result |
| Right-click a resource, selected text, a link, and empty space | Each gives the result chosen for it |
| Middle-click a navigation link, then follow another and use Back | A new tab opens, and Back restores the earlier view |
| Enable reduced motion, and zoom to 200% | No movement, lost content, or overlap |

Automate what is stable, such as keyboard paths, suppressed drags, contrast, and screenshots of key screens. Automated
accessibility checks find only some problems. Update a screenshot baseline only after looking at the new image.

Report which themes, widths, tasks, and states you examined, and say which you did not. “The tests pass” describes the
code, and the handback must also describe the interface.

[apg]: https://www.w3.org/WAI/ARIA/apg/patterns/
