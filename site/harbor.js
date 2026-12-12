// A fixed seed keeps the harbor lights in place across reloads and screen sizes.
(() => {
  let seed = 782;
  const random = () => (seed = seed * 16807 % 2147483647) / 2147483647;
  const repeat = (count, draw) => Array.from({length: count}, (_, i) => draw(i)).join('');
  const rect = (x, y, w, h, color, alpha = 1) =>
    `<rect x="${Math.round(x)}" y="${Math.round(y)}" width="${w}" height="${h}" fill="${color}" opacity="${alpha}"/>`;

  function skyline(near) {
    let result = '';
    for (let x = 0; x < 1600;) {
      const w = 15 + Math.floor(random()*42);
      const height = (24 + random()*165) * (.15 + Math.abs(x-840)/840) * (near ? .78 : 1);
      const y = 350-height;
      if (x < 640 || x > 1300) {
        const color = near ? '#111b3e' : '#383868';
        result += rect(x, y, w, height, color) + rect(x+4, y-5, w/2, 6, color);
        if (random() > .64) {
          result += rect(x+8,y-24,2,26,color) + rect(x+8,y-25,2,2,'#ff867f');
        }
        for (let j=x+3; j<x+w-3; j+=8) {
          for (let k=y+6; k<345; k+=9) {
            if (random() > .52) result += rect(j,k,4,3, random() > .4 ? '#ffca95' : '#80b7ff', random()*.7+.21);
          }
        }
      }
      x += w + 1;
    }
    return result;
  }

  function reflection(x, color, size) {
    return repeat(size, i => rect(x+(random()-.5)*(i+5)*1.4-8,352+i*2,5+random()*23,1.6,color,1-i/size));
  }

  const stars = repeat(110, () => {
    const x = (random()*100).toFixed(2), y = (random()*78).toFixed(2);
    return `<circle cx="${x}%" cy="${y}%" r="${random()*1.25+.4}" opacity="${random()*.8+.2}"/>`;
  });

  document.getElementById('harbor').innerHTML = `
    <svg class="stars" fill="#fff3ce">${stars}</svg>
    <svg class="coast" viewBox="0 0 1600 506" preserveAspectRatio="none" xmlns="http://www.w3.org/2000/svg">
      <defs>
        <linearGradient id="sea" x2="0" y2="1">
          <stop stop-color="#5c5689"/><stop offset=".12" stop-color="#293765"/>
          <stop offset=".55" stop-color="#142249"/><stop offset="1" stop-color="#0a1226"/>
        </linearGradient>
        <linearGradient id="ray">
          <stop stop-color="#ffe1ac" stop-opacity="0"/>
          <stop offset="1" stop-color="#fff1b2" stop-opacity=".67"/>
        </linearGradient>
        <radialGradient id="glow">
          <stop stop-color="#fff1a9"/><stop offset="1" stop-color="#ffc875" stop-opacity="0"/>
        </radialGradient>
        <pattern id="far" width="23" height="12" patternUnits="userSpaceOnUse">
          <path stroke="#ffb283" stroke-dasharray="1 3 5 2 1 9" d="M0 2H23M4 8H22"/>
        </pattern>
      </defs>
      <!-- Sunset wisps, two mountain ridges and a distant shore. -->
      <path fill="#fdaca2" opacity=".39" d="M335 199l180-8 34 3 115-2-86 6zm645-40 185-12 50 5 75 1zm-440 71 193-11 40 5 180-4-154 10z"/>
      <path fill="#735888" d="M0 185l190 42 89-17 70 50 32-3 94 36 124-49 31 5 63-11 125 70 135-32 54 7 30-19 16 2 97-48 120 34 50-15 113 35 167-35v120H0Z"/>
      <path fill="#474677" d="M0 247l280 23 91-7 58 30 78-10 145 24 85-26 108 33 75-6 48-16 23 3 96-6 107-32 102 19 54-37 250 30v90H0Z"/>
      <rect y="322" width="1600" height="28" fill="url(#far)" opacity=".76"/>
      ${skyline(false)}
      <!-- Observation tower with two lit decks. -->
      <g transform="translate(497 342)" stroke="#312651" fill="#312651">
        <path fill="none" stroke-width="4" d="M-36 0Q-6-43-3-141h6Q6-43 36 0M0-141v-48"/>
        <path fill="none" stroke="#ea7485" stroke-width="2" d="M-30-7 19-31-13-52 9-68-6-91 5-109-3-134M-20-30 16-50-11-65 7-90-4-110 3-133"/>
        <path d="M-18-91h36l-2 12h-32zm8-48h20v7h-20z"/>
        <path stroke="#ffca84" stroke-width="3" d="M-16-87h32M-9-136H9M0-185v7"/>
      </g>
      <!-- Ferris wheel on the pier. -->
      <g transform="translate(638 293)" stroke="#30284d" fill="none">
        <circle r="46" stroke-width="3"/><circle r="42" stroke="#ffac96" stroke-dasharray="3 3"/>
        ${repeat(16,i=>`<g transform="rotate(${i*22.5})"><path d="M0 0V-46"/><circle cy="-46" r="3" fill="#ffc280"/></g>`)}
        <path stroke-width="4" d="M-19 55 0 0 19 55"/>
      </g>
      ${skyline(true)}
      <!-- Elevated railway. -->
      <path stroke="#141d3c" fill="none" stroke-width="9" d="M0 318H745M0 323H745"/>
      ${repeat(13,i=>rect(i*59,325,9,26,'#141d3c'))}
      <clipPath id="rail"><rect width="747" height="350"/></clipPath>
      <g clip-path="url(#rail)"><g transform="translate(333 297)"><g class="train">
        ${repeat(5,i=>`<g transform="translate(${i*69})"><rect width="67" height="16" rx="3" fill="#d195a2"/>
          <path stroke="#453764" stroke-width="3" d="M0 13H67"/>
          <path stroke="#ffefbf" stroke-width="6" stroke-dasharray="6 2" d="M4 6H64"/></g>`)}
      </g></g></g>
      <!-- Lighthouse and breakwater. -->
      <path fill="#121935" d="M1096 351l23-10 16 1 72-10 66 2 61-12 266 13v18zM1185 342l10-110h20l9 110Z"/>
      <path fill="#fa937c" d="M1195 233h8l-4 99-13 2Z"/>
      <path fill="#151c39" d="M1183 236h44v-7h-44zm5-25h34l-16-14Zm16-10h2v-15h-2z"/>
      <path stroke="#151c39" stroke-width="3" d="M1193 230v-20m24 0v20"/>
      <path stroke="#ffc183" stroke-width="4" d="M1206 254v7m0 18v7m0 18v7"/>
      <rect y="350" width="1600" height="156" fill="url(#sea)"/>
      ${repeat(400,()=>rect(random()*1600,351+random()**2*115,random()*40,1.5,random()>.5?'#8790ed':'#ffbc9a',random()*.46))}
      ${[60,179,303,497,628,734,1318,1430,1564].map(x=>reflection(x,random()>.55?'#a4b9ff':'#ffb375',27+random()*42)).join('')}
      <g id="beam">
        <path fill="url(#ray)" d="M1206 218 590 139v117Z"/>
        <circle cx="1205" cy="219" r="48" fill="url(#glow)"/>
        <circle cx="1205" cy="219" r="9" fill="#ffefb4"/>
        ${reflection(1205,'#ffdc90',68)}
      </g>
      <g transform="translate(892 370)"><g class="ferry">
        <path fill="#101732" d="M0 0h87l-9 8H7zm11-11h59v11H11zm12-8h27v9H23z"/>
        <path stroke="#ffcc8f" stroke-width="4" stroke-dasharray="3 2" d="M15-6h53M26-15H48"/>
        <path stroke="#f5af93" d="M-36 9H91M-9 12H52"/>
      </g></g>
    </svg>`;
})();
