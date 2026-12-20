# UI review protocol

The screenshots from `ui-screenshots.spec.ts` are reviewed in batches of at
most ten images. Each batch is one route/state pair across desktop and mobile,
plus the shared chrome it touches.

## Dimensions

1. **Layout and hierarchy** – alignment, spacing, grouping, reading order,
   whether the primary action is obvious.
2. **Text** – truncation, wrapping, overflow, German wording, empty and error
   states.
3. **Affordances** – button vs. link, disabled and busy states, destructive
   actions, focus order.
4. **Contrast and legibility** – text on cards and controls, dark and light
   theme, small labels.
5. **Mobile** – touch targets, horizontal scrolling, safe areas, one-hand use.
6. **Accessibility** – labels of interactive elements, heading structure,
   status announcements.

## Severity

| Level | Meaning | Consequence |
| --- | --- | --- |
| `critical` | Content is unusable, unreadable or unreachable, or private data is shown in the wrong place | Blocks the release |
| `high` | A main task is hard or error-prone, or a state is missing | Blocks the release |
| `medium` | Noticeable friction with a workaround | Fix if cheap, otherwise an issue |
| `low` | Polish | Issue or TODO comment |

## Report format

```markdown
## <route> / <state> (<viewport>)

- <severity> – <what is wrong> – <where, e.g. "idea detail, save indicator">
  – <suggested fix>
```

Every finding needs the route, the state, the viewport and the screenshot file
name. A finding without a reproducible location is not filed.

## Independent verifier

After the findings report, a second reviewer re-checks every `critical`/`high`
finding against the same screenshots and the code, and marks it
`confirmed`, `downgraded` or `rejected` with a reason. Only confirmed findings
block the release.
