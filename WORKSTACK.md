# WORKSTACK (yozora Setlist, ADR-0073)

Active open threads and latest handoff.

## Open Threads
- (none open)

## Latest Handoff
From→To: codex.impl → codex.tower
Done: Added the Night Harbor website, opt-in music and activity preview, illustrated theme sleeves and Dev priority controls.
Next: Review feat/night-harbor alongside feat/presence-preview.
Files: site/index.html, site/night.css, site/harbor.js, site/site.js, WORKSTACK.md, LEARNINGS.md
Verify: Chrome checked eight viewport widths, playback, sharing, four layouts, 22 captures, zoom and Dev priorities.
Blockers: None. Release asset names checked against the workflow only.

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
