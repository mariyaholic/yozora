// Refresh the homepage gallery with synthetic playback and local artwork.
// Run from the repo root with Playwright and CHROMIUM_PATH set to Chrome.
const fs = require('node:fs');
const path = require('node:path');
const assert = require('node:assert/strict');
const { chromium } = require('playwright');
const server = require('./check-ui.cjs');

async function capture() {
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH || undefined });
  try {
    await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
    const origin = 'http://127.0.0.1:' + server.address().port;
    const page = await browser.newPage({
      viewport: { width: 560, height: 700 }, reducedMotion: 'reduce'
    });
    const cdp = await page.context().newCDPSession(page);
    const errors = [];
    page.on('pageerror', e => errors.push(e.message));
    page.on('response', r => { if (!r.ok()) errors.push(r.url()); });
    await page.addInitScript(() => localStorage.setItem('yozora.tutorial.done', 'true'));
    await page.route('**/*', route => {
      const url = new URL(route.request().url());
      if (url.origin !== origin) return route.abort();
      if (url.pathname === '/test-art.svg') return route.fulfill({ path: 'site/img/after-hours.svg', contentType: 'image/svg+xml' });
      if (url.pathname === '/test-badge.svg') return route.fulfill({ path: 'assets/yozora-256.png', contentType: 'image/png' });
      return route.continue();
    });
    const html = fs.readFileSync('site/index.html', 'utf8');
    const themes = [...html.matchAll(/data-theme="([\w-]+)"/g)].map(m => m[1]);
    assert(themes.length);
    for (const language of ['en', 'ja']) {
      for (const theme of themes) {
        await page.request.post(origin + '/api/appearance', { data: { theme, language } });
        await page.goto(origin + '/?t=synthetic');
        await page.waitForFunction(() => !document.querySelector('#source-fields').disabled && document.querySelector('#art').naturalWidth);
        await page.evaluate(() => document.fonts.ready);
        const state = await page.evaluate(() => {
          const root = document.documentElement;
          return [root.dataset.theme, root.lang, root.scrollWidth,
            [...document.querySelectorAll('input[name=theme]')].map(el => el.value),
            [...document.fonts].filter(f => f.status === 'error').map(f => f.family)];
        });
        assert.deepEqual(state, [theme, language, 560, themes, []]);
        assert.deepEqual(errors, []);
        const { data } = await cdp.send('Page.captureScreenshot', {
          format: 'webp', quality: 94, clip: { x: 0, y: 0, width: 560, height: 700, scale: 2 }
        });
        const dimensions = await page.evaluate(async encoded => {
          const binary = Uint8Array.from(atob(encoded), c => c.charCodeAt(0));
          const bitmap = await createImageBitmap(new Blob([binary], { type: 'image/webp' }));
          const size = [bitmap.width, bitmap.height];
          bitmap.close();
          return size;
        }, data);
        assert.deepEqual(dimensions, [1120, 1400]);
        const file = path.join('site', 'shots', theme + '-' + language + '.webp');
        fs.writeFileSync(file, Buffer.from(data, 'base64'));
        console.log(file);
      }
    }
  } finally {
    await browser.close();
    server.close();
  }
}
capture().catch(e => { console.error(e); process.exitCode = 1; });
