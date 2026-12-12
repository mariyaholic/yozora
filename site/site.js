const el = id => document.getElementById(id);
const music = el('music');
const seek = el('seek');
const play = el('play');
const layout = el('layout');
const clock = t => Math.floor(t / 60) + ':' + String(Math.floor(t % 60)).padStart(2,'0');
let sharing = true;

function renderCard() {
  el('title').textContent = layout.value === 'Album' ? 'After Hours' : 'Korobeiniki';
  el('song').title = { Default: 'After Hours', Album: 'Korobeiniki', Detailed: '#3 · After Hours', Compact: '' }[layout.value];
  el('tooltip').textContent = el('song').title ? 'Artwork · ' + el('song').title : 'No artwork tooltip';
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
  const extended = layout.value === 'Detailed';
  el('artist').textContent = 'Maria' + (extended ? ' · After Hours' : '') + (music.paused && !music.currentTime ? '' : ' · ' + elapsed);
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
play.onclick = async () => {
  if (!music.paused) return music.pause();
  try {
    await music.play();
    el('audio-error').textContent = '';
  } catch {
    el('audio-error').textContent = 'Could not play the sample.';
  }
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

// Each jacket shares a printed catalog number. The designs are indexed by the app's theme IDs.
const series = (n, draw) => Array.from({length:n}, (_,i)=>draw(i)).join('');
const sleeves = {
  yozora: ['#192753','#ffdf99','<path d="M67 14A35 35 0 1 0 96 65A35 35 0 0 1 67 14"/><path d="m86 21 4 11 11 4-11 4-4 11-4-11-11-4 11-4Z"/>'],
  uika: ['#621f47','#ffbd94', series(12,i=>`<path opacity=".6" transform="rotate(${i*30} 60 56)" d="M60 56Q31 0 60 15Q87 45 60 56"/>`)],
  pine: ['#133837','#9dd4ad',series(5,i=>`<path transform="translate(${i*21} ${14+(i%2)*22})" d="M17 0 0 36h7L-3 58h12L-4 82h42L25 58h10L25 36h9Z"/>`)],
  kurisu: ['#602620','#ffb66b',series(6,i=>`<ellipse stroke="currentColor" fill="none" cx="60" cy="55" rx="46" ry="16" transform="rotate(${i*30} 60 55)"/>`)+'<circle cx="60" cy="55" r="7"/>'],
  ava: ['#302569','#7bfae4',series(25,i=>`<path stroke="currentColor" fill="none" opacity="${1-i/26}" transform="translate(0 ${i*2})" d="M0 22Q26 67 54 27T120 31"/>`)],
  astra: ['#1d1a44','#bed9ff','<circle cx="60" cy="53" r="31"/><ellipse transform="rotate(-32 60 53)" fill="none" stroke="currentColor" stroke-width="5" cx="60" cy="53" rx="55" ry="9"/><path d="M26 76 96 31" stroke="#1d1a44" stroke-width="3"/>'],
  'mariyaholic-98': ['#29556a','#e0ede5',series(4,i=>`<rect x="${15+10*i}" y="${17+9*i}" width="58" height="42" stroke="#141f3d" stroke-width="2"/><rect x="${18+10*i}" y="${20+9*i}" width="52" height="7" fill="#4937a0"/>`)],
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
  el('shot-name').textContent = theme.textContent;
  el('shot').src = `shots/${theme.dataset.theme}-${language.dataset.lang}.webp`;
  el('shot').alt = theme.textContent + ' control panel, ' + language.textContent;
}
themes.forEach((b,i) => {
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
  el('view-title').textContent = theme.textContent + ' · ' + language.textContent;
  picture.classList.remove('actual');
  el('actual').textContent = 'Zoom';
  viewer.showModal();
  viewer.scrollTo(0,0);
};
el('actual').onclick = picture.onclick = () => {
  el('actual').textContent = picture.classList.toggle('actual') ? 'Fit' : 'Zoom';
};

const priorities = [...document.querySelectorAll('.studio button')];
const coding = el('session').innerHTML;
priorities.forEach((b,i) => b.onclick = () => {
  mark(priorities,b);
  el('session').innerHTML = i ? '<strong>Korobeiniki</strong><span>Maria</span><span>After Hours</span>' : coding;
});
