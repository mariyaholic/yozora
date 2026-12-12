# WORKSTACK (yozora Setlist, ADR-0073)

Active open threads and latest handoff.

## Open Threads
- (none open)

## Latest Handoff
From→To: claude.impl → mariyaholic
Done: Added the project homepage under `site/` (index, theme shots for 11 themes in English and Japanese, Outfit and Inter fonts with their OFL files) and a `pages` workflow that publishes `site/` to GitHub Pages on pushes to `main` that touch it.
Next: Turn on GitHub Pages with source "GitHub Actions" in the repository settings, then merge; the merge runs the `pages` workflow.
Files: `site/`, `.github/workflows/pages.yml`, `WORKSTACK.md`
Verify: Download buttons resolve to the v0.2.7 assets `Yozora-Setup.exe` and `Yozora-Dev.exe`; page assets are all relative paths inside `site/`.
Blockers: GitHub Pages is not enabled on the repository yet.
