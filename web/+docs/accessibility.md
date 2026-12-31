# Accessibility

The dashboard is built to WCAG 2.2 AA. This guide says how that is checked and what the checks cannot show.

## Annotated Contents

- [Running the checks](#running-the-checks) - **Mandatory:** What `pnpm test:visual` covers and when to add to it.
- [Rules that keep it passing](#rules-that-keep-it-passing) - **Mandatory:** Focus, shortcuts, announcements, and
  forced colours.
- [Known limits](#known-limits) - **Reference:** What has not been checked, and deliberate exceptions.

## Running the checks

`pnpm test:visual` builds the dashboard and runs both suites against fixtures.

| Check | Where | Criteria |
| --- | --- | --- |
| axe on every screen in both themes, desktop and phone, including target size and contrast | `screens.spec.ts` | 1.1, 1.3, 1.4.3, 2.5.8, 4.1 |
| No sideways scrolling at those sizes, or in a 320 by 256 window, which is 400% zoom of 1280 by 1024 | `screens.spec.ts` | 1.4.4, 1.4.10 |
| Skip link, keyboard paths, focus order, focus return, visible focus, and no one-character shortcut | `accessibility.spec.ts` | 2.1, 2.4 |
| A rollout's state and progress in one status region | `accessibility.spec.ts` | 4.1.3 |
| Console output that holds still for a reader, and the likely answer to a command in a status region | `accessibility.spec.ts` | 2.1, 2.2.2, 4.1.3 |
| Reduced motion and forced colours | `accessibility.spec.ts` | 1.4.1, 2.3.3 |

A new screen goes into the list in `screens.spec.ts`. A new way of moving around, such as a panel that replaces
another, needs its own case in `accessibility.spec.ts` for where focus goes.

The forced-colours cases also write screenshots to `.data/screenshots/`. Look at them after changing how selection or
boundaries are drawn, because an outline can exist and still be on the wrong element.

## Rules that keep it passing

- **Dialogs** use `Dialog` from `ui/dialog`, which returns focus to the control that opened it, or to that control's
  menu button. Radix alone does this only for its own trigger.
- **Replaced content** takes focus on its heading, as the configuration editor does. Going back returns focus to what
  was chosen.
- **Output that keeps arriving** is never announced as a whole, because speech could not keep up. The console is a log
  with announcements off, and only a few lines that follow a command are read out.
- **Shortcuts** need a modifier. A single character fires for people who dictate.
- **Status regions** exist before their text changes. One that arrives together with its text is often not announced.
- **Backgrounds and shadows** disappear in forced colours. Anything they mark alone needs a rule in the
  `forced-colors` block of `styles/index.css`.

## Known limits

- No screen reader has been run against the dashboard. The names, roles, and regions are checked. The speech is not.
- The checks run in Chromium only.
- Forced colours are Chromium's emulation, not a Windows contrast theme.
- A revealed secret hides itself after 30 seconds. It can be revealed again, and the limit keeps it off unattended
  screens.
- Notices disappear after 5 seconds, or 12 for a failure, and wait while the pointer or focus is on them. Some
  failures, such as a refused cordon, are reported only there.
