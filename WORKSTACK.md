# WORKSTACK (yozora Setlist, ADR-0073)

Active open threads and latest handoff.

## Open Threads
- Keep PR #35 in draft until the owner resolves Ava and Kurisu. Mariyaharbor-98 is approved alongside Mariyaholic-98.

## Latest Handoff
From→To: codex.impl → codex.review
Done: Added Mariyaharbor-98 with a moving ferry, reduced motion and the original Mariyaholic-98 option.
Next: Review Ava and Kurisu in Desktop/Site-AB/controls/character-panels.html before updating the GitHub draft.
Files: internal/server/ui.html, assets, internal/server/server.go, scripts/check-ui.cjs
Verify: node scripts/check-ui.cjs
Blockers: Ava and Kurisu await the owner. Both branches remain local.

## Typewriter handoff
From→To: codex.impl → codex.review
Done: Bundled Courier Prime and Cutive Mono in the panel and retired both coding fonts.
Next: Compare the typography in Desktop/Site-AB/controls/typewriters.html.
Files: internal/server/ui.html, internal/server/fonts, scripts/check-ui.cjs
Verify: node scripts/check-ui.cjs
Blockers: None for typography. Keep PR #35 in draft.

## Previous panel handoff
From→To: codex.impl → codex.tower
Done: Applied the eight approved panel designs with local fonts and English and Japanese source instructions.
Next: Wait for decisions on the three remaining themes before merging.
Files: internal/server/ui.html, internal/server/fonts, internal/server/server.go, assets, scripts/check-ui.cjs
Verify: Chrome passed all seven panel checks including all eleven theme selections at 360 and 560 px.
Blockers: The owner wants the PR kept open until all themes are resolved.

## Harbor train handoff
From→To: codex.impl → codex.tower
Done: Decoupled the train from music playback and added an original cover to the sample Discord card.
Next: Review the updated C snapshot on feat/night-harbor.
Files: site/index.html, site/night.css, site/site.js, site/img/after-hours.svg, WORKSTACK.md, LEARNINGS.md
Verify: Chrome confirmed motion with audio blocked and paused, reduced motion, privacy and four layouts at four widths.
Blockers: None.

## Presence preview handoff
From→To: codex.impl → codex.tower
Done: Added an interactive sample presence, theme screenshot enlargement and direct Windows downloads.
Next: Compare the local site with main.
Files: site/index.html, WORKSTACK.md, LEARNINGS.md
Verify: Chrome checked all four layouts, privacy, Japanese theme zoom and Escape at four widths.
Blockers: None.

## Previous Handoff
claude.impl handed off to mariyaholic.
Done: `site/audio/korobeiniki-citypop.mp3` is now Maria's original file byte for byte (256 kbps, 2.9 MB) in place of the 128 kbps re-encode, and the page no longer lowers the volume, so the plain `<audio>` element plays it unprocessed.
Next: Listen on the live page.
Files: `site/audio/korobeiniki-citypop.mp3`, `site/index.html`, `WORKSTACK.md`
Verify: `cmp` against the Drive download shows the files identical; the page has no Web Audio code and no volume change.
Blockers: None.
