# Yozora website voice

Keep the public site warm, personal and precise. Use a conversational tone for music and a neutral tone for privacy and installation.

1. Describe what friends see on Discord.
2. Omit final periods on short standalone lines. Keep normal punctuation in paragraphs.
3. Distinguish the browser sample from the Windows app.

Prefer “play”, “share” and “hide”. Avoid “effortless”, “immersive” and “unlock”.

Examples from the original site include “Your players”, “Video too”, “Shape the card”, “Keep a track off” and “Free for Windows 10 and 11”.

| Claim | Evidence |
|---|---|
| Memory as low as 10 MB in the developer’s use | [Developer’s description](../README.md#yozora) |
| Under 1% CPU and about 30 MB of RAM while playing | Owner’s measurement, 2026-12-13, reported in chat. The workload, player and sampling window were not recorded. The older “as low as 10 MB” figure above is not reconciled with this one yet. |
| Player priority, layouts, hour-long pause and update schedule | [Everyday use](../README.md#everyday-use) and [configuration](../internal/config/) |
| Twelve themes with English and Japanese screenshots | [Site captures](../site/shots/) |
| Downloads, Windows warning and release assets | [Installation](../README.md#install) and [workflows](../.github/workflows/) |
| Example track, coding session and duration | [Sample data](../site/index.html) |

To refresh the gallery, run `node scripts/capture-themes.cjs` from the repository root with Playwright installed and `CHROMIUM_PATH` set to Chrome. The script checks the theme IDs against the embedded panel and writes a 1120 × 1400 WebP for each theme and language. It uses sample playback and local artwork.
