# WORKSTACK (yozora Setlist, ADR-0073)

Active open threads and latest handoff.

## Open Threads
- (none open)

## Latest Handoff
From→To: codex.impl → codex.tower
Done: Restored scroll motion and autoplay, centered both presence controls, highlighted the headphone logo and revised the copy.
Next: Review the updated C snapshot on feat/night-harbor.
Files: site/index.html, site/night.css, site/site.js, docs/site-voice.md, WORKSTACK.md, LEARNINGS.md
Verify: Chrome checked eight widths, both scroll directions, reduced motion, layout changes, sharing, autoplay, first interaction and saved pause.
Blockers: None. Browsers can require interaction before music starts.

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
