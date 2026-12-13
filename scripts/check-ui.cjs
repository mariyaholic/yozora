// Browser regression checks for the embedded panel. Synthetic data only.
const assert = require('node:assert/strict');
const crypto = require('node:crypto');
const fs = require('node:fs');
const http = require('node:http');
const path = require('node:path');
const { chromium } = require('playwright');

const root = path.resolve(__dirname, '..');
const nonce = 'synthetic-ui-test';
const rawTemplate = fs.readFileSync(path.join(root, 'internal/server/ui.html'), 'utf8');
const serverSource = fs.readFileSync(path.join(root, 'internal/server/server.go'), 'utf8');
const csp = serverSource.match(/Set\("Content-Security-Policy", (.+)\)/)[1].split('+nonce+').map(p => JSON.parse(p)).join(nonce);

const canonical = ['applemusic', 'spotify', 'spotifyapi', 'youtubemusic', 'browser', 'generic'];
let sources = { enabled: Object.fromEntries([...canonical, 'youtube', 'youtube_tabs', 'twitch'].map(k => [k, !['browser', 'generic', 'youtube', 'youtube_tabs', 'twitch'].includes(k)])), order: [...canonical] };
let state = { playing: true, activity_type: 'listening', title: 'Night Walk', artist: 'Mira', album: 'After Hours', service: 'Spotify', source: 'spotify', elapsed_sec: 82, duration_sec: 243, sends: 12, discord_connected: true, art_url: '/test-art.svg', small_image: '/test-badge.svg', published_activity: { buttons: [{ label: 'Listen on Spotify', url: 'https://open.spotify.com/track/synthetic' }, { label: 'Yozora', url: 'https://github.com/mariyaholic/yozora' }] } };
let stateHTTP = 200, theme = 'yozora', motion = 'system', language = 'system', isDev = false, autostart = false;
const sourceTag = v => `"${crypto.createHash('sha256').update(JSON.stringify(v)).digest('hex')}"`;
const devPosts = [];
let devConfig = { show_project: false, show_effort: true, show_processes: true, logos: true, model_style: 'slug', priority: 'media', hide: [] };
const devSnapshot = { active: true, busy: true, tool: 'Codex', surface: 'CLI', state: 'Running a command', details: 'gpt-6.2-sol · xhigh · yozora', state_line: 'Running a command', large_text: 'Codex · CLI', project: 'yozora', logo_url: '/test-art.svg' };
const cardDefaults = { paused_mode: 'show', type: 'listening', status_display: 'app', buttons_enabled: true, button_label: 'Listen along', spotify_search_fallback: true, details: '{{.Title}}', state: '{{.Artist}}', large_text: '{{.Album}}', small_text: '{{.Player}}', paused_details: '\u23f8 {{.Title}}' };
let card = { ...cardDefaults }, hiddenRules = [];
const cardPresets = ['default', 'compact', 'album', 'detailed'].map(id => ({ id, settings: { ...cardDefaults } }));
const foldRule = v => (v || '').trim().toLowerCase();
const ruleHides = (r, t) => (r.artist || r.title) && (!r.artist || foldRule(r.artist) === foldRule(t.artist)) && (!r.title || foldRule(r.title) === foldRule(t.title));
const renderCard = (tpl, t) => tpl.replace(/\{\{\.(\w+)\}\}/g, (_, k) => ({ Title: t.title, Artist: t.artist, Album: t.album, Player: t.service }[k] ?? ''));
const html = accept => rawTemplate
  .replace('{{.Nonce}}', nonce).replace('{{.Theme}}', theme).replace('{{.Motion}}', motion)
  .replace('{{.Lang}}', language !== 'system' ? language : /^ja(-|$)/i.test(accept || '') ? 'ja' : 'en')
  .replace('{{.Language}}', language).replace('{{.Version}}', 'dev').replace('{{.IsDev}}', String(isDev));

const errors = [], checks = [];
const readBody = async req => { let b = ''; for await (const c of req) b += c; return b; };

const server = http.createServer(async (req, res) => {
  const p = new URL(req.url, 'http://localhost').pathname;
  const json = (body, code = 200) => { res.writeHead(code, { 'Content-Type': 'application/json' }); res.end(JSON.stringify(body)); };
  if (p === '/') {
    res.writeHead(200, { 'Content-Type': 'text/html', 'Content-Security-Policy': csp, 'Referrer-Policy': 'no-referrer' });
    res.end(html(req.headers['accept-language']));
  } else if (/^\/fonts\/[a-z0-9-]+\.woff2$/.test(p) && fs.existsSync(path.join(root, 'internal/server', p))) {
    res.writeHead(200, { 'Content-Type': 'font/woff2' });
    res.end(fs.readFileSync(path.join(root, 'internal/server', p)));
  } else if (['/assets/bay.svg', '/assets/harbor-98.svg', '/assets/ferry.svg', '/assets/bridge.svg', '/assets/worldlines.svg'].includes(p)) {
    res.writeHead(200, { 'Content-Type': 'image/svg+xml' });
    res.end(fs.readFileSync(path.join(root, p)));
  } else if (p === '/assets/yozora.png') {
    res.writeHead(200, { 'Content-Type': 'image/png' });
    res.end(fs.readFileSync(path.join(root, 'assets/yozora-256.png')));
  } else if (p.startsWith('/test-')) {
    res.writeHead(200, { 'Content-Type': 'image/svg+xml' });
    res.end('<svg xmlns="http://www.w3.org/2000/svg" width="160" height="160"><rect width="160" height="160" fill="#253348"/><circle cx="111" cy="48" r="26" fill="#e0b758"/></svg>');
  } else if (p === '/api/state') {
    json({ ...state, ...(isDev ? { dev: devSnapshot } : {}), hidden: Boolean(state.title) && hiddenRules.some(r => ruleHides(r, state)) || undefined }, stateHTTP);
  } else if (p === '/api/dev') {
    if (req.method === 'POST') { const body = JSON.parse(await readBody(req)); devPosts.push(body); devConfig = { ...devConfig, ...body }; }
    json({ config: devConfig, snapshot: devSnapshot });
  } else if (p === '/api/card') {
    if (req.method === 'POST') card = JSON.parse(await readBody(req));
    json({ card, defaults: cardDefaults, hidden: hiddenRules, presets: cardPresets });
  } else if (p === '/api/card/preview' && req.method === 'POST') {
    const posted = JSON.parse(await readBody(req)), t = state;
    json({ details: renderCard(posted.details, t), state: renderCard(posted.state, t), large_text: renderCard(posted.large_text, t), small_text: renderCard(posted.small_text, t), playing: t.playing, sample: false, hidden: hiddenRules.some(r => ruleHides(r, t)) });
  } else if (p === '/api/hidden') {
    if (req.method === 'POST') {
      const posted = JSON.parse(await readBody(req));
      if (posted.add) hiddenRules.push({ artist: posted.add.artist || '', title: posted.add.title || '' });
      if (posted.remove) hiddenRules = hiddenRules.filter(r => !(foldRule(r.artist) === foldRule(posted.remove.artist) && foldRule(r.title) === foldRule(posted.remove.title)));
    }
    json({ hidden: hiddenRules });
  } else if (p === '/api/sources') {
    if (req.method === 'POST') sources = JSON.parse(await readBody(req));
    res.setHeader('ETag', sourceTag(sources));
    json(sources);
  } else if (p === '/api/appearance') {
    if (req.method === 'POST') { const b = JSON.parse(await readBody(req)); theme = b.theme ?? theme; motion = b.motion ?? motion; language = b.language ?? language; }
    json({ theme, themes: [], motion, motions: [], language, languages: [] });
  } else if (p === '/api/setup') {
    json({ onboarded: true, client_id: '1556599139436077056', default_client_id: true });
  } else if (p === '/api/pause' && req.method === 'POST') {
    const posted = JSON.parse(await readBody(req)), { paused, paused_until, ...rest } = state;
    state = posted.action === 'pause' ? { ...rest, paused: true, ...(posted.minutes ? { paused_until: new Date(Date.now() + posted.minutes * 60000).toISOString() } : {}) } : rest;
    json({ paused: Boolean(state.paused) });
  } else if (p === '/api/update') {
    json({ version: '0.1.42', latest: '', available: false, url: '', verification: 'checksum', check_enabled: true, install: { state: 'idle' } });
  } else if (p === '/api/autostart') {
    if (req.method === 'POST') autostart = JSON.parse(await readBody(req)).enabled;
    json({ enabled: autostart });
  } else { res.writeHead(404); res.end(); }
});

module.exports = server;
if (require.main === module) (async () => {
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
  const origin = `http://127.0.0.1:${server.address().port}`;
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH || undefined, headless: true, args: ['--no-sandbox'] });
  try {
    const context = await browser.newContext({ viewport: { width: 560, height: 760 }, reducedMotion: 'reduce' });
    await context.route('**/*', route => new URL(route.request().url()).origin === origin ? route.continue() : route.abort());
    await context.addInitScript(() => { window.cspViolations = []; document.addEventListener('securitypolicyviolation', e => window.cspViolations.push(e.violatedDirective)); });
    const page = await context.newPage();
    page.on('pageerror', err => errors.push(err.message));
    const check = name => { checks.push(name); console.log(`PASS ${name}`); };
    const ready = p => p.waitForFunction(() => !document.getElementById('source-fields').disabled);
    const choose = async (p, name, value, saved) => {
      if (!await p.evaluate(() => document.getElementById('appearance').open)) await p.locator('#appearance-open').click();
      const tile = name === 'theme' ? p.locator('label.theme-option', { has: p.locator(`input[value="${value}"]`) }) : p.locator('.segmented label', { has: p.locator(`input[name="${name}"][value="${value}"]`) });
      await tile.scrollIntoViewIfNeeded();
      await tile.click();
      await p.waitForFunction(txt => document.querySelector('#theme-status').textContent.includes(txt), saved);
      await p.evaluate(() => document.getElementById('appearance').close());
    };

    // 1. Mascot-guided first-run tutorial + persistence + Guide replay
    await page.goto(`${origin}/?t=synthetic`);
    await ready(page);
    await page.waitForFunction(() => !document.getElementById('tutorial-modal').hidden);
    assert.equal(await page.locator('#tutorial-modal img[src="/assets/yozora.png"]').count(), 1);
    assert.equal(await page.locator('#tutorial-counter').textContent(), '1 / 4');
    await page.locator('#tutorial-next').click();
    assert.equal(await page.locator('#tutorial-counter').textContent(), '2 / 4');
    await page.locator('#tutorial-back').click();
    assert.equal(await page.locator('#tutorial-counter').textContent(), '1 / 4');
    assert.equal(await page.evaluate(() => document.activeElement.id), 'tutorial-next');
    await page.keyboard.press('Escape');
    await page.waitForFunction(() => document.getElementById('tutorial-modal').hidden);
    assert.equal(await page.evaluate(() => localStorage.getItem('yozora.tutorial.done')), 'true');
    await page.locator('#tutorial-open').click();
    await page.waitForFunction(() => !document.getElementById('tutorial-modal').hidden);
    await page.locator('#tutorial-skip').click();
    check('mascot-guided tutorial auto-start, navigation, Esc, and replay');

    // 2. Playing card, pause/resume, reconnect banner
    await page.waitForFunction(() => document.getElementById('playback-state').textContent === 'Playing');
    assert.equal(await page.locator('#source-order li').count(), 6);
    await page.locator('#pause-open').click();
    await page.locator('#pause-hour').click();
    await page.waitForFunction(() => !document.getElementById('pause-line').hidden);
    await page.locator('#pause-resume').click();
    await page.waitForFunction(() => document.getElementById('pause-line').hidden);
    stateHTTP = 500;
    await page.evaluate(() => tick());
    await page.waitForFunction(() => !document.getElementById('reconnect-banner').hidden);
    stateHTTP = 200;
    await page.locator('#reconnect-btn').click();
    await page.waitForFunction(() => document.getElementById('reconnect-banner').hidden);
    check('playing layout, pause/resume, and reconnect recovery banner');

    // 3. Sources toggle, dependency hint, save
    await page.locator('#source-youtube').check();
    assert.equal(await page.locator('#browser-dependency').isVisible(), true);
    await page.locator('#source-browser').check();
    assert.equal(await page.locator('#browser-dependency').isVisible(), false);
    await page.locator('#source-save').click();
    await page.waitForFunction(() => document.getElementById('source-save').disabled);
    check('source toggles, dependency hint, and save');

    // 4. All themes + EN/JA i18n
    // Return to the initial selection last so each click fires a change event.
    for (const th of ['uika', 'pine', 'kurisu', 'ava', 'astra', 'harbor-98', 'mariyaholic-98', 'sumimi', 'ledger', 'confluence', 'astra-light', 'yozora']) {
      await choose(page, 'theme', th, 'saved');
      assert.equal(await page.evaluate(() => document.documentElement.dataset.theme), th);
      const classic = th === 'mariyaholic-98';
      assert.equal(await page.locator('.preview-label .eyebrow').isVisible(), classic, th);
      assert.equal(await page.locator('#source-fields legend').textContent() === 'Sources & priority', classic, th);
      assert.equal(await page.locator('#hide-open').isVisible(), true, th);
      const typewriter = ['astra', 'astra-light', 'ledger'].includes(th) ? 'Cutive Mono'
        : ['uika', 'kurisu'].includes(th) ? 'Courier Prime' : null;
      if (typewriter) {
        const face = await page.locator('#el').evaluate(async el => {
          await document.fonts.ready;
          const family = getComputedStyle(el).fontFamily.split(',')[0].replaceAll('"', '');
          return [...document.fonts].some(f => f.family === family && f.status === 'loaded') ? family : null;
        });
        assert.equal(face, typewriter, th);
      }
      if (th === 'harbor-98' || classic) {
        const backdrop = await page.locator('#preview .card').evaluate(el => getComputedStyle(el, '::after').backgroundImage);
        assert.equal(backdrop.includes('/assets/harbor-98.svg'), !classic, th);
        if (!classic) {
          const ferry = () => page.locator('#preview .card').evaluate(el => {
            const css = getComputedStyle(el, '::before');
            return [css.animationName, css.backgroundPositionX];
          });
          assert.equal((await ferry())[0], 'none');
          await page.emulateMedia({ reducedMotion: 'no-preference' });
          const [name, start] = await ferry();
          assert.equal(name, 'ferry-crossing');
          await page.waitForTimeout(460);
          assert.notEqual((await ferry())[1], start);
          await page.emulateMedia({ reducedMotion: 'reduce' });
          assert.equal((await ferry())[0], 'none');
        }
      }
      if (th === 'kurisu') {
        await page.locator('.lab-sheet').waitFor();
        assert.equal((await page.locator('.lab-sheet').textContent()).trim(), 'LAB MEM 004');
        assert.match(await page.locator('.lab-sheet').evaluate(el => getComputedStyle(el).backgroundImage), /worldlines\.svg/);
        assert.equal(await page.locator('#el').textContent(), '1:22');
        assert.equal(await page.locator('#el b').count(), 3);
        const longTrackFits = await page.evaluate(() => {
          const elapsed = document.getElementById('el'), duration = document.getElementById('du');
          const values = [elapsed.textContent, duration.textContent];
          displayTime(elapsed, '1:02:45');
          displayTime(duration, '2:15:05');
          const fits = elapsed.querySelectorAll('b').length === 5 &&
            elapsed.getBoundingClientRect().right < duration.getBoundingClientRect().left;
          displayTime(elapsed, values[0]);
          displayTime(duration, values[1]);
          return fits;
        });
        assert(longTrackFits);
        await page.locator('#pause-open').click();
        await page.locator('#pause-hour').click();
        await page.locator('#pause-resume').waitFor();
        assert.equal(await page.locator('#preview').evaluate(el => getComputedStyle(el, '::before').display), 'none');
        await page.locator('#pause-resume').click();
        await page.locator('#pause-line').waitFor({ state: 'hidden' });
      }
      assert.equal(await page.locator('.bridge').isVisible(), th === 'ava');
      if (th === 'ava') {
        assert.equal((await page.locator('.bridge').textContent()).trim().replace(/\s+/g, ' '), 'CERA SPACE FORCE XO Ava C.');
      }
      assert.equal(await page.locator('#du b').count() > 0, th === 'kurisu');
      for (const width of [320, 360, 560]) {
        await page.setViewportSize({ width, height: 760 });
        await page.evaluate(() => document.fonts.ready);
        assert.deepEqual(await page.evaluate(() => [...document.fonts].filter(f => f.status === 'error').map(f => f.family)), []);
        assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true, th + ' at ' + width);
      }
    }
    await choose(page, 'language', 'ja', '保存しました');
    assert.equal(await page.evaluate(() => document.documentElement.lang), 'ja');
    assert.equal(await page.locator('#source-fields legend').textContent(), '優先するプレーヤー');
    await choose(page, 'language', 'en', 'saved');
    assert.equal(await page.locator('#source-fields legend').textContent(), 'Which player comes first?');
    check('all 12 themes and EN/JA language switching');

    // 5. Discord card form and hidden rules
    await page.locator('#cf-details').fill('{{.Title}} [edit]');
    await page.locator('#card-save').click();
    await page.waitForFunction(() => document.getElementById('card-save').disabled);
    await page.locator('#hidden-add-artist').fill('TestArtist');
    await page.locator('#hidden-add-btn').click();
    await page.waitForFunction(() => document.querySelectorAll('#hidden-list li').length === 1);
    check('card edits and hidden rules');

    // 6. Yozora Dev mode panel + 5-step tutorial
    isDev = true;
    const devPage = await context.newPage();
    await devPage.addInitScript(() => localStorage.removeItem('yozora.tutorial.done'));
    await devPage.goto(`${origin}/?t=synthetic`);
    await ready(devPage);
    await devPage.waitForFunction(() => !document.getElementById('tutorial-modal').hidden);
    assert.equal(await devPage.locator('#tutorial-counter').textContent(), '1 / 5');
    await devPage.locator('#tutorial-skip').click();
    await devPage.waitForFunction(() => document.getElementById('dev-harness-name').textContent === 'Codex');
    assert.equal(await devPage.locator('#dev-model-info').textContent(), 'gpt-6.2-sol · xhigh · yozora');
    assert.equal(await devPage.locator('#dev-state').textContent(), 'Running a command');
    const saveDev = action => Promise.all([
      devPage.waitForResponse(r => r.request().method() === 'POST' && new URL(r.url()).pathname === '/api/dev' && r.ok()),
      action()
    ]);
    await saveDev(() => devPage.locator('#dev-show-project').check());
    assert.equal(devPosts.at(-1).show_project, true);
    assert.equal(await devPage.locator('#dev-priority').inputValue(), 'media');
    await saveDev(() => devPage.locator('#dev-priority').selectOption('working'));
    assert.equal(devPosts.at(-1).priority, 'working');
    check('Yozora Dev panel, live harness display, and 5-step tutorial');

    // 7. CSP & console check
    assert.equal(errors.length, 0, `page errors: ${errors.join('; ')}`);
    const cspErrs = await page.evaluate(() => window.cspViolations);
    assert.equal(cspErrs.length, 0, `CSP violations: ${cspErrs.join(', ')}`);
    check('zero page errors and zero CSP violations');
    console.log(`ALL ${checks.length} CHECKS PASSED`);
  } finally {
    await browser.close();
    server.close();
  }
})();
