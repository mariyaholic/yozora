const el = id => document.getElementById(id);
const music = el('music');
const seek = el('seek');
const play = el('play');
const layout = el('layout');
const clock = t => Math.floor(t / 60) + ':' + String(Math.floor(t % 60)).padStart(2,'0');
let sharing = true;

function renderCard() {
  el('title').textContent = layout.value === 'Album' ? 'After Hours' : 'Korobeiniki';
  const caption = { Default: 'After Hours', Album: 'Korobeiniki', Detailed: '#3 · After Hours', Compact: '' }[layout.value];
  el('cover').title = caption;
  el('album').textContent = caption;
  el('song').hidden = !sharing;
  el('paused').hidden = sharing;
  layout.disabled = !sharing;
  el('privacy').textContent = sharing ? 'Pause sharing' : 'Resume sharing';
  document.body.classList.toggle('private', !sharing);
  renderTime();
}

function renderTime() {
  const elapsed = clock(music.currentTime);
  seek.value = music.currentTime;
  seek.setAttribute('aria-valuetext', elapsed);
  el('elapsed').textContent = elapsed;
  el('artist').textContent = 'Maria' + (music.paused && !music.currentTime ? '' : ' · ' + elapsed);
}

function metadata() {
  if (!Number.isFinite(music.duration)) return;
  el('duration').textContent = clock(music.duration);
  seek.max = music.duration;
  seek.disabled = false;
}
music.onloadedmetadata = metadata;
music.ontimeupdate = renderTime;
seek.oninput = () => { music.currentTime = Number(seek.value); };
const muteKey = 'yozora.site.muted';
let muted = false;
try { muted = localStorage.getItem(muteKey) === '1'; } catch { /* Use the default. */ }

// A browser may wait for a gesture before allowing audible playback.
function retryMusic(event) {
  if (play.contains(event.target) || event.metaKey || event.ctrlKey || event.altKey) return;
  if (event.type === 'keydown' && !['Enter', ' '].includes(event.key)) return;
  if (!muted && music.paused) startMusic();
}
function stopWaiting() {
  document.removeEventListener('click', retryMusic, true);
  document.removeEventListener('keydown', retryMusic, true);
}
async function startMusic() {
  stopWaiting();
  try {
    await music.play();
    el('audio-error').textContent = '';
  } catch (error) {
    if (muted || error.name === 'AbortError') return;
    if (error.name === 'NotAllowedError') {
      document.addEventListener('click', retryMusic, true);
      document.addEventListener('keydown', retryMusic, true);
    } else {
      el('audio-error').textContent = 'Could not play the sample';
    }
  }
}
play.onclick = () => {
  stopWaiting();
  muted = !music.paused;
  try { localStorage.setItem(muteKey, muted ? '1' : '0'); } catch { /* Session only. */ }
  if (muted) music.pause();
  else startMusic();
};
music.onplay = music.onpause = () => {
  document.body.classList.toggle('listening', !music.paused);
  play.setAttribute('aria-label', music.paused ? 'Play music' : 'Pause music');
  play.querySelector('path').setAttribute('d', music.paused ? 'M6 3v18l15-9Z' : 'M5 4h5v16H5zm9 0h5v16h-5z');
  renderTime();
};
el('privacy').onclick = () => { sharing = !sharing; renderCard(); };
layout.onchange = renderCard;
metadata();
renderCard();
el('presence').hidden = false;
if (!muted) startMusic();

// Each jacket shares a printed catalog number. The designs are indexed by the app's theme IDs.
const series = (n, draw) => Array.from({length:n}, (_,i)=>draw(i)).join('');
const sleeves = {
  yozora: ['#192753','#ffdf99','<path d="M67 14A35 35 0 1 0 96 65A35 35 0 0 1 67 14"/><path d="m86 21 4 11 11 4-11 4-4 11-4-11-11-4 11-4Z"/>'],
  uika: ['#621f47','#ffbd94', series(12,i=>`<path opacity=".6" transform="rotate(${i*30} 60 56)" d="M60 56Q31 0 60 15Q87 45 60 56"/>`)],
  pine: ['#133837','#9dd4ad',series(5,i=>`<path transform="translate(${i*21} ${14+(i%2)*22})" d="M17 0 0 36h7L-3 58h12L-4 82h42L25 58h10L25 36h9Z"/>`)],
  kurisu: ['#f2e6ce','#98293c',series(10,i=>`<path opacity=".16" stroke="#684835" d="M0 ${i*10}h120M${i*13} 0v100"/>`)+
    '<g fill="none" stroke="#684835" stroke-width="1.6"><path d="M0 19C40 19 8 88 55 67S89 21 120 19M0 86C32 86 36 13 62 18S90 84 120 84M0 48C26 45 30 34 60 34S98 53 120 48"/><path stroke="currentColor" stroke-width="3" d="M0 84Q18 84 25 51T61 34M61 68Q86 79 95 50T120 18"/><path stroke="currentColor" stroke-dasharray="3 2" d="M61 34v34"/></g><circle cx="61" cy="34" r="5"/><circle cx="61" cy="68" r="5"/>'],
  ava: ['#13223d','#ffe09b','<path fill="#3878a4" d="M0 97Q51 61 120 72v28H0z"/><path stroke="#91deff" fill="none" d="M0 97Q51 61 120 72"/><path d="M57 15a28 28 0 1 0 27 36A24 24 0 0 1 57 15M68 14l4 11 11 4-11 4-4 12-4-12-11-4 11-4zM5 34h24v5H13zm9 9h15v5h-8zm101-9H91v5h16zm-9 9H91v5h8z"/>'],
  astra: ['#1d1a44','#bed9ff','<circle cx="60" cy="53" r="31"/><ellipse transform="rotate(-32 60 53)" fill="none" stroke="currentColor" stroke-width="5" cx="60" cy="53" rx="55" ry="9"/><path d="M26 76 96 31" stroke="#1d1a44" stroke-width="3"/>'],
  'mariyaholic-98': ['#29556a','#e0ede5',series(4,i=>`<rect x="${15+10*i}" y="${17+9*i}" width="58" height="42" stroke="#141f3d" stroke-width="2"/><rect x="${18+10*i}" y="${20+9*i}" width="52" height="7" fill="#4937a0"/>`)],
  'harbor-98': ['#242459','#ffd08e','<g shape-rendering="crispEdges"><path fill="#805587" d="M0 32h120v36H0z"/><path fill="#f18a87" d="M0 48h120v21H0z"/><path d="M33 29h19v4h5v6h4v19H24V39h4v-6h5zM26 61h33v3H26zM31 68h23v2H31zM22 76h21v2H22zM39 82h11v2H39zM29 90h14v2H29z"/><path fill="#151636" d="M0 39h10v11h8v10h5v10H0zM61 67v-9h8V47h7v13h7v-7h3V40h3V26h2v14h3v13h3v9h7V44h9v-9h7v35H61z"/><path d="M89 25h2v2h-2zM71 51h2v3h-2zM107 48h4v2h-4zM75 80h19l-3 3H75zM79 76h9v3h-9zM25 14h2v2h-2zM72 19h2v2h-2z"/></g>'],
  sumimi: ['#f887aa','#ffe6cf','<path d="M60 93Q1 52 24 27Q42 10 60 32Q81 10 98 27Q121 54 60 93"/><circle cx="60" cy="55" r="12" fill="#f887aa"/>'],
  ledger: ['#f2deb8','#75472c',series(10,i=>`<path stroke="currentColor" d="M13 ${15+8*i}h94"/>`)+'<path stroke="#bd5841" stroke-width="2" d="M32 10v85m56 0V10"/>'],
  confluence: ['#27234c','#ed9871',series(11,i=>`<path fill="none" stroke="currentColor" transform="translate(${i*4} 0)" d="M-15 0Q98 43 20 76T20 120M106 0 32 40"/>`)],
  'astra-light': ['#bfe4f5','#244677',series(22,i=>`<path transform="rotate(${i*360/22} 60 55)" d="M58 16h4L60 52Z"/>`)]
};

const themes = [...document.querySelectorAll('[data-theme]')];
const languages = [...document.querySelectorAll('[data-lang]')];
let theme = themes[0], language = languages[0];
function mark(group, active) {
  for (const b of group) b.setAttribute('aria-pressed', String(b === active));
}
function updateImage() {
  mark(themes, theme);
  mark(languages, language);
  const name = theme.dataset.label;
  el('shot-name').textContent = name;
  el('shot').src = `shots/${theme.dataset.theme}-${language.dataset.lang}.webp`;
  el('shot').alt = name + ' control panel, ' + language.textContent;
}
themes.forEach((b,i) => {
  b.dataset.label = b.textContent.trim();
  const [bg,fg,art] = sleeves[b.dataset.theme];
  b.insertAdjacentHTML('afterbegin',`<svg aria-hidden="true" viewBox="0 0 120 120" fill="${fg}" style="color:${fg}">
    <rect width="120" height="120" fill="${bg}"/>${art}
    <rect y="100" width="120" height="20" fill="${bg}"/>
    <path stroke="currentColor" d="M10 100h100"/>
    <text x="10" y="113" font-size="8" font-family="monospace">YZ / ${String(i+1).padStart(2,'0')}</text>
  </svg>`);
  b.onclick = () => {
    theme = b;
    updateImage();
  };
});
languages.forEach(b => b.onclick = () => { language = b; updateImage(); });
const viewer = el('viewer');
const picture = viewer.querySelector('img');
el('zoom').onclick = () => {
  picture.src = el('shot').src;
  picture.alt = el('shot').alt;
  el('view-title').textContent = el('shot-name').textContent + ' · ' + language.textContent;
  picture.classList.remove('actual');
  el('actual').textContent = 'Zoom';
  viewer.showModal();
  viewer.scrollTo(0,0);
};
el('actual').onclick = picture.onclick = () => {
  el('actual').textContent = picture.classList.toggle('actual') ? 'Fit' : 'Zoom';
};

// Match the literal pieces between asterisks in order, as in player.globMatch.
const fold = value => value.trim().toLowerCase();
function matchesRule(pattern, value) {
  if (!pattern) return true;
  const parts = pattern.split('*');
  if (parts.length === 1) return pattern === value;
  if (!value.startsWith(parts[0])) return false;
  let start = parts[0].length;
  for (const part of parts.slice(1, -1)) {
    const index = value.indexOf(part, start);
    if (index < 0) return false;
    start = index + part.length;
  }
  return value.slice(start).endsWith(parts.at(-1));
}
const examples = [...document.querySelectorAll('.examples button')];
const tracks = [...document.querySelectorAll('.songbook li')];
const artistRule = el('rule-artist'), titleRule = el('rule-title');
function previewRule() {
  const artist = fold(artistRule.value), title = fold(titleRule.value);
  const usable = /[^*\s]/.test(artist + title);
  let visible = 0;
  for (const row of tracks) {
    const hidden = usable && matchesRule(artist, fold(row.querySelector('span').textContent))
      && matchesRule(title, fold(row.querySelector('strong').textContent));
    row.classList.toggle('withheld', hidden);
    row.querySelector('b').textContent = hidden ? 'Hidden' : 'Visible';
    if (!hidden) visible++;
  }
  mark(examples, examples.find(b => fold(b.dataset.artist) === artist && fold(b.dataset.title) === title));
  el('rule-count').textContent = !usable && (artist || title)
    ? 'Add a name or part of a title to the wildcard'
    : `Friends would see ${visible} of ${tracks.length} tracks`;
}
for (const button of examples) button.onclick = () => {
  artistRule.value = button.dataset.artist;
  titleRule.value = button.dataset.title;
  previewRule();
};
artistRule.oninput = titleRule.oninput = previewRule;
previewRule();

const priorities = [...document.querySelectorAll('.studio button')];
const coding = el('session').innerHTML;
priorities.forEach((b,i) => b.onclick = () => {
  mark(priorities,b);
  el('session').innerHTML = i ? '<strong>Korobeiniki</strong><span>Maria</span><span>After Hours</span>' : coding;
});

// Let the page stay visible without motion support and when visitors jump to a link.
if ('IntersectionObserver' in window && Element.prototype.animate) {
  const reduced = matchMedia('(prefers-reduced-motion: reduce)');
  const active = new Map();
  const visible = new WeakSet();
  const groups = [
    '.mark, header h1, header p, .moon',
    '#presence > div',
    '#features > div:first-child, .notes > div',
    '#rules > div',
    '.gallery h2, .gallery p, .gallery figure',
    '.tuner button',
    '#dev > div',
    '#get .label, #get h2, #get .actions, #get p, footer'
  ];
  const delays = new Map();
  function enter(item, fromTop) {
    if (visible.has(item)) return;
    visible.add(item);
    if (reduced.matches || active.has(item) || item.matches(':focus-within')) return;
    const animation = item.animate([
      { opacity:0, translate:fromTop ? '0 -18px' : '0 18px' },
      { opacity:1, translate:'0 0' }
    ], {
      duration:560, easing:'cubic-bezier(.22,1,.36,1)', fill:'backwards',
      delay:delays.get(item)
    });
    active.set(item, animation);
    animation.onfinish = animation.oncancel = () => active.delete(item);
  }
  const observer = new IntersectionObserver(entries => {
    for (const entry of entries) {
      if (entry.isIntersecting) enter(entry.target, entry.boundingClientRect.top < 0);
      else visible.delete(entry.target);
    }
  });
  for (const selector of groups) {
    document.querySelectorAll(selector).forEach((item, i) => {
      delays.set(item, Math.min(i, 4) * 48);
      observer.observe(item);
    });
  }
  // Start the first frame before the observer's asynchronous callback.
  if (!reduced.matches) {
    const initial = [...delays.keys()].filter(item => {
      const rect = item.getBoundingClientRect();
      return rect.bottom > 0 && rect.top < innerHeight;
    });
    initial.forEach(item => enter(item, false));
  }
  reduced.addEventListener('change', () => {
    if (reduced.matches) for (const animation of active.values()) animation.cancel();
  });
  document.addEventListener('focusin', event => {
    for (const [item, animation] of active) if (item.contains(event.target)) animation.finish();
  });
}
