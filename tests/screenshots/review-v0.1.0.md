# UI review v0.1.0

Reviewed set: the 12 screenshots of `playwright.screenshots.config.ts`
(inbox empty/filled, start, idea detail, board, guest publication; desktop and
mobile), captured against the compose test stack on 20.12.2026. The review
follows `REVIEW.md`; the guest publication is plain HTML, the app is Rune on a
canvas.

## Findings

### filled/mobile/inbox-sec0.png, filled/mobile/idea-detail-sec0.png, filled/mobile/board-sec0.png

- **high** – The header row did not shrink: the long account address ran past
  the right edge and the "Abmelden" button was completely off-screen on a
  phone, so logging out was unreachable in the UI. – header, right side.
  **Fixed:** the bar wraps (`ui-fixes`); re-captured, "Abmelden" is visible in
  portrait and landscape, and `11-a11y.spec.ts` asserts it stays inside the
  viewport in both orientations.
- **low** – The account address itself still runs past the right edge (it is a
  single long token). It is secondary information; the controls are reachable.

### filled/mobile/idea-detail-sec0.png, filled/mobile/start-sec0.png

- **medium** – The AI hint and the welcome sentence were clipped at the card
  edge instead of wrapping: Rune's `text()` does not wrap unless `.wrap()` is
  asked for. – idea detail AI card, login card.
  **Fixed:** the long secondary texts and every error text call `.wrap()`
  (`ui-fixes`); re-captured, both wrap over several lines.

### filled/desktop/inbox-sec0.png, filled/desktop/idea-detail-sec0.png, filled/desktop/board-sec0.png and the mobile counterparts

- **medium** – Every empty text field paints its placeholder twice, offset by a
  few pixels (capture, search, tags, share expiry/password). The text stays
  readable but looks blurry. – all Rune inputs – this is a paint defect in the
  pinned Rune dependency (`594fa75`), reproducible only on the CPU canvas path
  used by the headless capture; it is documented here instead of worked around
  in the app. Fix belongs upstream in Rune.

### Touch targets (found by `11-a11y.spec.ts`)

- **medium** – The header controls (back, moodboard, logout) were 23 px high,
  one pixel below the WCAG 2.5.8 minimum of 24 px. **Fixed:** 6 px vertical
  padding (`ui-fixes`); the spec re-checks it after the rebuild.

## Checked without findings

- **Layout/hierarchy:** the start page, capture card, filter chips, idea cards
  and the publication page read top-down; the primary action ("Speichern",
  "Veröffentlichen") is recognizable.
- **Guest publication (desktop and mobile):** title, chapter headings, body
  text, image with caption and the PDF link render correctly; no app chrome
  leaks into the guest page.
- **Empty state:** "Noch keine Ideen" with a next-step sentence is present.
- **Text:** German wording is consistent ("Gelbe Vorschau geprüft – freigeben",
  "Rot markiert", "Noch keine KI-Ergebnisse.").
- **Contrast:** body text and secondary labels are legible on the light theme;
  disabled buttons are visibly disabled.
- **Keyboard:** Tab and Shift+Tab move through the mirrored controls and return
  (`11-a11y.spec.ts`).
- **Umlauts:** "Übermütige Größe" survives capture, search and the detail view
  (`11-a11y.spec.ts`).
- **Rotation:** the header stays usable in portrait and landscape
  (`11-a11y.spec.ts`).

## Status

- High findings: none open.
- Open: the Rune placeholder double paint (dependency, medium) and the clipped
  account address (low).
