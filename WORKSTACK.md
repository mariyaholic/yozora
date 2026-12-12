# WORKSTACK (yozora Setlist, ADR-0073)

Active open threads and latest handoff.

## Open Threads
- (none open)

## Latest Handoff
From→To: claude.impl → mariyaholic
Done: Homepage music and previews: `site/audio/korobeiniki-citypop.mp3` (Maria's city-pop Korobeiniki, re-encoded to 128 kbps, 1.4 MB) autoplays, loops after a 2.5 s break, and has one mute button fixed at the lower right that remembers its state; when the browser refuses sound, it starts on the first click, tap or key press. The 22 theme previews were re-rendered with that track playing in foobar2000, and Mariyaholic-98 is the default preview theme.
Next: Check the live page on a phone and a desktop browser for the autoplay fallback.
Files: `site/index.html`, `site/audio/`, `site/shots/`, `WORKSTACK.md`
Verify: Mute, unmute, the loop gap and the refused-autoplay path were checked against a stubbed audio element; previews and the button were rendered in WebKitGTK, where audio could not play.
Blockers: None.
