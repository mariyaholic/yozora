# WORKSTACK (yozora Setlist, ADR-0073)

Active open threads and latest handoff.

## Open Threads
- (none open)

## Latest Handoff
From→To: claude.impl → mariyaholic
Done: Homepage fixes in `site/index.html`: scroll reveals now play again each time a section re-enters the view, rising from the side it entered on, the hero's load animations (moon, stars, wordmark) play again whenever the hero scrolls back into view, and images keep their aspect ratio when the layout narrows them.
Next: Check the live page after the `pages` workflow deploys.
Files: `site/index.html`, `WORKSTACK.md`
Verify: In WebKitGTK at 1280 px, a revealed heading loses `.in` once scrolled fully out of view and regains it on return; the mascot renders at 234 x 234 for a 256 x 256 image.
Blockers: None.
