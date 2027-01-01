"use strict";
/* The fixed drawing of the panels: plate, print, screws, knobs and fader slots.
   All coordinates are those of the console panel: 492 x 1024 for four faders, 246 x 1024 for the monitor panel. */
{
  const range = count => Array.from({ length: count }, (_, i) => i);
  const point = (cx, cy, r, degrees) => {
    const a = degrees * Math.PI / 180;
    return `${(cx + r * Math.sin(a)).toFixed(2)} ${(cy - r * Math.cos(a)).toFixed(2)}`;
  };
  const shade = (id, from, to) => `<linearGradient id="${id}" x1=".15" y1="0" x2=".85" y2="1"><stop stop-color="${from}"/><stop offset="1" stop-color="${to}"/></linearGradient>`;

  /* Fine grain of the aluminium: a small tile with faint specks. */
  let seed = 7;
  const random = max => { seed = seed * 16807 % 2147483647; return seed % (max * 10) / 10; };
  const specks = color => `<path stroke="${color}" d="${range(90).map(() => `M${random(64)} ${random(64)}h1`).join("")}"/>`;

  /* Shared shapes, once per page. */
  const defs = `<svg class="defs" aria-hidden="true"><defs>
    ${shade("metal", "#bcbec1", "#a3a5a9")}${shade("side", "#47484b", "#08080a")}${shade("cap", "#2c2d30", "#151517")}
    ${shade("bolt", "#48494c", "#1b1c1e")}${shade("screen", "#1144f6", "#0535e6")}
    <pattern id="grain" width="64" height="64" patternUnits="userSpaceOnUse">${specks("rgba(255,255,255,.3)")}${specks("rgba(0,0,0,.09)")}</pattern>
    <g id="knob"><circle cy="1.2" r="16.2" fill="rgba(0,0,0,.22)"/><circle r="15.4" fill="url(#side)"/><circle r="12.6" fill="url(#cap)"/></g>
    <g id="screw"><circle r="7" fill="#8b8c8d"/><circle r="6.3" fill="url(#bolt)"/><path d="M-3.4 0H3.4M0 -3.4V3.4" stroke="#0c0c0c" stroke-width="1.8"/></g>
    <g id="dots" fill="#1c2033">${range(11).map(i => `<circle cx="${point(0, 0, 20.4, i * 30 - 150).replace(" ", '" cy="')}" r="1.6"/>`).join("")}</g>
  </defs></svg>`;

  const use = (id, x, y) => `<use href="#${id}" x="${x}" y="${y}"/>`;
  const screws = list => list.map(([x, y]) => use("screw", x, y)).join("");
  const drawing = (width, body) => `<svg class="art" viewBox="0 0 ${width} 1024" width="${width}" height="1024" aria-hidden="true"><rect width="${width}" height="1024" fill="url(#metal)"/><rect width="${width}" height="1024" fill="url(#grain)"/><g fill="#1c2033">${body}</g></svg>`;

  const box = (x, y, w, h) => `<rect x="${x}" y="${y}" width="${w}" height="${h}" rx="5"/>`;
  const boxes = body => `<g fill="none" stroke="#1c2033" stroke-width="1.3">${body}</g>`;
  const screen = (x, y, w, h, foot = 9) => `<rect x="${x}" y="${y}" width="${w}" height="${h + foot}" fill="#111216"/><rect x="${x + .5}" y="${y}" width="${w - 1}" height="${h}" fill="url(#screen)"/>`;
  /* Display with two lines of eight characters. */
  const display = (x, y) => screen(x, y, 85.5, 37) + `<g fill="rgba(0,0,40,.08)">${range(16).map(i => `<rect x="${(x + 5 + (i % 8) * 9.6).toFixed(1)}" y="${y + (i < 8 ? 3 : 19)}" width="8.4" height="14.6"/>`).join("")}</g>`;

  /* Marks next to the fader and the level at each mark, as printed on the console. */
  const MARKS = [517, 548, 573, 578, 582, 613, 642, 675, 705, 736, 750, 764, 774];
  const NUMBERS = {
    0: { 517: "0", 548: "5", 578: "10", 613: "15", 642: "20", 675: "30", 705: "40", 736: "50", 750: "60", 764: "70", 774: "∞" },
    10: { 517: "+10", 548: "+5", 578: "0", 613: "5", 642: "10", 675: "20", 705: "30", 736: "40", 750: "50", 764: "60", 774: "∞" },
  };

  function faderArt(top) {
    const strip = s => {
      const x = 95 * s;
      const marks = MARKS.map(y => `M${x + 89} ${y + .5}h8M${x + 110} ${y + .5}h8`).join("");
      const numbers = Object.entries(NUMBERS[top] ?? NUMBERS[0]).map(([y, text]) => `<text class="number" x="${x + 132}" y="${+y + 3.9}"${text === "∞" ? ' style="font-size:13px"' : ""}>${text}</text>`).join("");
      return `${display(x + 61, 61)}
        <text class="word small" x="${x + 104.2}" y="138.5">CONTROL</text>${use("knob", x + 103.8, 159)}${screws([[x + 103.8, 492], [x + 103.8, 800]])}
        <rect x="${x + 100}" y="505" width="8" height="281" rx="4" fill="#0b0b0c"/><path d="${marks}" stroke="#1c2033" stroke-width="1.2"/>${numbers}`;
    };
    const lines = range(5).map(i => `<rect x="${55 + 95 * i}" y="107" width="2" height="878"/>`).join("");
    return drawing(492, lines + range(4).map(strip).join("") + screws([[62, 14], [431, 14], [62, 1010], [431, 1010]]));
  }

  function monitorArt() {
    const letters = [["A", 42, 37], ["X", 92, 34], ["U", 141.5, 32], ["M", 198, 47]].map(([c, x, w]) => `<text x="${x - w / 2}" y="312" textLength="${w}" lengthAdjust="spacingAndGlyphs">${c}</text>`).join("");
    const pots = [[70.5, 759, "PHONES"], [70.5, 823, "LEVEL"], [176.5, 759, "PHONES"], [176.5, 823, "LEVEL"]].map(([x, y, word]) => `${use("dots", x, y)}${use("knob", x, y)}
      <text class="word" x="${x}" y="${y - 27}">${word}</text><text class="number" x="${x - 14}" y="${y + 26}">0</text><text class="number" x="${x + 15}" y="${y + 26}">10</text>`).join("");
    return drawing(246, `${boxes(box(20, 66.3, 205.5, 195) + box(20, 323.3, 205.5, 103) + box(20, 438.5, 102.7, 470) + box(122.7, 438.5, 102.8, 470) + box(20, 930.5, 205.5, 51))}
      <g class="name">${letters}</g><path d="M66 289h7v7h-7zM111 289h7v7h-7zM162 289h7v7h-7z"/>
      <text class="word small" x="123" y="76">MODULE CONTROL ASSIGNMENT</text><text class="word small" x="203" y="336.5">CONTROL</text>${use("knob", 199.5, 372)}${pots}
      ${screws([[61.5, 14], [185, 14], [10, 492], [236, 492], [61.5, 1010], [185, 1010]])}`);
  }

  /* The meter panel of the original is a screen. Here it has the parts of the other panels: the levels are light in
     slots like those of the faders. x, y: middle and top of a stereo meter, h: height of its slots. */
  const STEREO = [{ x: 71.4, y: 266, h: 258 }, { x: 174.1, y: 266, h: 258 }, { x: 71.4, y: 664, h: 140 }, { x: 174.1, y: 664, h: 140 }];

  function meterArt() {
    const stereo = ({ x, y, h }, i) => {
      const at = percent => (y + 84 + h * (1 - percent / 100)).toFixed(1), phase = y + h + 114;
      const slots = [x - 28, x + 28].map(cx => `<rect x="${cx - 7}" y="${y + 78}" width="14" height="${h + 12}" rx="7" fill="#0b0b0c"/>`).join("");
      const marks = [...Axum.METER.scale.map(([, percent]) => percent), 88, 91, 94, 97].map(percent => `M${x - 18} ${at(percent)}h7M${x + 11} ${at(percent)}h7`).join("");
      const red = `<path d="M${x - 14.5} ${at(85)}V${at(100)}M${x + 14.5} ${at(85)}V${at(100)}" stroke="#e01f17" stroke-width="7"/>`;   // 0 to +5, every dB a line
      const numbers = Axum.METER.scale.map(([db, percent]) => `<text class="number" x="${x}" y="${+at(percent) + 3.6}">${db > 0 ? "+" + db : percent ? -db : "∞"}</text>`).join("");
      return display(x - 42.8, y + 10) + slots + red + `<path d="${marks}" stroke="#1c2033" stroke-width="1.2"/>${numbers}`
        + (i > 1 ? "" : `<rect x="${x - 37}" y="${phase}" width="74" height="8" rx="4" fill="#0b0b0c"/><path d="M${x - 33} ${phase - 6}v4M${x} ${phase - 6}v4M${x + 33} ${phase - 6}v4" stroke="#1c2033" stroke-width="1.2"/>
        <text class="number" x="${x - 33}" y="${phase - 8}">−</text><text class="number" x="${x}" y="${phase - 8}">0</text><text class="number" x="${x + 33}" y="${phase - 8}">+</text>`);
    };
    return drawing(246, boxes(box(20, 128, 205.5, 48) + STEREO.map(({ x, y }, i) => box(x - 51.4, y, 102.7, i < 2 ? 398 : 244.5)).join("") + box(20, 930.5, 205.5, 51))
      + `<text class="word small" x="123" y="138">RED LIGHTS</text>${range(8).map(i => `<text class="number" x="${40 + 23.7 * i}" y="169">${i + 1}</text>`).join("")}${screen(20.5, 189, 204.5, 53)}${screen(26, 937, 193.5, 38, 1)}${STEREO.map(stereo).join("")}${screws([[61.5, 14], [185, 14], [61.5, 1010], [185, 1010]])}`);
  }

  Axum.art = { fader: faderArt, monitor: monitorArt, meter: meterArt, STEREO };
  document.body.insertAdjacentHTML("afterbegin", defs);
}
