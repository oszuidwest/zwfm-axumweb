"use strict";
/* The printed plate. SVG primitives below take dimensions in console pixels.
   Only constants go into markup. Panel titles and labels use textContent. */
{
  const repeat = (count, draw) => Array.from({ length: count }, (_, i) => draw(i)).join("");
  const gradient = (id, from, to) => `<linearGradient id="${id}" x1=".15" y1="0" x2=".85" y2="1"><stop stop-color="#${from}"/><stop offset="1" stop-color="#${to}"/></linearGradient>`;
  let seed = 7;
  const random = () => {
    seed = seed * 16807 % 2147483647;
    return seed % 640 / 10;
  };
  const grain = color => `<path stroke="${color}" d="${repeat(90, () => `M${random()} ${random()}h1`)}"/>`;
  function dot(i) {
    const angle = (i - 5) * Math.PI / 6;
    return `<circle cx="${(20.4 * Math.sin(angle)).toFixed(2)}" cy="${(-20.4 * Math.cos(angle)).toFixed(2)}" r="1.6"/>`;
  }
  const ink = "#1c2033", black = "#0b0b0c";
  document.body.insertAdjacentHTML("afterbegin", `<svg class="defs" aria-hidden="true"><defs>
    ${gradient("metal", "bcbec1", "a3a5a9")}${gradient("side", "47484b", "08080a")}${gradient("cap", "2c2d30", "151517")}
    ${gradient("bolt", "48494c", "1b1c1e")}${gradient("screen", "1144f6", "0535e6")}
    <pattern id="grain" width="64" height="64" patternUnits="userSpaceOnUse">${grain("rgba(255,255,255,.3)")}${grain("rgba(0,0,0,.09)")}</pattern>
    <g id="knob"><circle cy="1.2" r="16.2" fill="rgba(0,0,0,.22)"/><circle r="15.4" fill="url(#side)"/><circle r="12.6" fill="url(#cap)"/></g>
    <g id="screw"><circle r="7" fill="#8b8c8d"/><circle r="6.3" fill="url(#bolt)"/><path d="M-3.4 0H3.4M0 -3.4V3.4" stroke="#0c0c0c" stroke-width="1.8"/></g>
    <g id="dots" fill="${ink}">${repeat(11, dot)}</g>
  </defs></svg>`);

  const xy = (x, y) => `x="${x}" y="${y}"`;
  const use = (id, x, y) => `<use href="#${id}" ${xy(x, y)}/>`;
  const screw = (x, y) => use("screw", x, y);
  const path = (d, stroke = ink, width = 1.2) => `<path d="${d}" stroke="${stroke}" stroke-width="${width}"/>`;
  const rect = (x, y, w, h, r = 0, fill = "inherit") =>
    `<rect ${xy(x, y)} width="${w}" height="${h}" ${r ? `rx="${r}"` : ""} fill="${fill}"/>`;
  const text = (x, y, value, cls = "number", extra = "") => `<text class="${cls}" ${xy(x, y)} ${extra}>${value}</text>`;
  const word = (x, y, value) => text(x, y, value, "word small");
  const frame = (y, h, x = 20, w = 205.5) => rect(x, y, w, h, 5);
  const boxes = body => `<g fill="none" stroke="${ink}" stroke-width="1.3">${body}${frame(930.5, 51)}</g>`;
  const screen = (x, y, w, h, foot = 9) =>
    rect(x, y, w, h + foot, 0, "#111216") + rect(x + .5, y, w - 1, h, 0, "url(#screen)");
  const display = (x, y) => screen(x, y, 85.5, 37) + `<g fill="rgba(0,0,40,.08)">${repeat(16, i =>
    rect((x + 5 + i % 8 * 9.6).toFixed(1), y + (i < 8 ? 3 : 19), 8.4, 14.6))}</g>`;
  function drawing(body, width = 246, middle = "") {
    const ends = y => width === 246 ? screw(61.5, y) + screw(185, y) : screw(62, y) + screw(431, y);
    const background = id => rect(0, 0, width, 1024, 0, "url(#" + id + ")");
    return `<svg class="art" viewBox="0 0 ${width} 1024" width="${width}" height="1024" aria-hidden="true">${background("metal")}${background("grain")}<g fill="${ink}">${body}${ends(14)}${middle}${ends(1010)}</g></svg>`;
  }

  function fader(top) {
    const lines = repeat(5, i => rect(55 + i * 95, 107, 2, 878));
    return drawing(lines + repeat(4, s => {
      const x = 95 * s, knob = x + 103.8;
      let marks = "", numbers = "";
      // Two extra lines either side of the zero mark of the +10 scale.
      for (const [y, db] of [[517, 0], [548, 5], [573], [578, 10], [582], [613, 15], [642, 20],
        [675, 30], [705, 40], [736, 50], [750, 60], [764, 70], [774, Infinity]]) {
        marks += `M${x + 89} ${y + .5}h8m13 0h8`;
        const level = db - (top === 10 ? 10 : 0);
        if (db !== undefined) numbers += text(x + 132, y + 3.9, level < 0 ? "+" + -level : level === Infinity ? "∞" : level,
          "number", level === Infinity ? 'style="font-size:13px"' : "");
      }
      return display(x + 61, 61) + word(x + 104.2, 138.5, "CONTROL") + use("knob", knob, 159)
        + screw(knob, 492) + screw(knob, 800) + rect(x + 100, 505, 8, 281, 4, black) + path(marks) + numbers;
    }), 492);
  }

  function monitor() {
    const letters = [[42, 37], [92, 34], [141.5, 32], [198, 47]].map(([x, w], i) =>
      text(x - w / 2, 312, "AXUM"[i], "", `textLength="${w}" lengthAdjust="spacingAndGlyphs"`)).join("");
    const pots = repeat(4, i => {
      const x = i < 2 ? 70.5 : 176.5, y = i % 2 ? 823 : 759;
      return use("dots", x, y) + use("knob", x, y) + text(x, y - 27, i % 2 ? "LEVEL" : "PHONES", "word")
        + text(x - 14, y + 26, 0) + text(x + 15, y + 26, 10);
    });
    return drawing(boxes(frame(66.3, 195) + frame(323.3, 103) + frame(438.5, 470, 20, 102.7) + frame(438.5, 470, 122.7, 102.8))
      + `<g class="name">${letters}</g><path d="M66 289h7v7h-7zM111 289h7v7h-7zM162 289h7v7h-7z"/>`
      + word(123, 76, "MODULE CONTROL ASSIGNMENT") + word(203, 336.5, "CONTROL") + use("knob", 199.5, 372) + pots,
      246, screw(10, 492) + screw(236, 492));
  }

  // Shared with meters.js. Centre, top and travel in pixels.
  const STEREO = [71.4, 174.1, 71.4, 174.1].map((x, i) => ({ x, y: i < 2 ? 266 : 664, h: i < 2 ? 258 : 140 }));
  function stereo({ x, y, h }, i) {
    const at = p => +(y + 84 + h * (1 - p / 100)).toFixed(1), phase = y + h + 114;
    const slot = cx => rect(cx - 7, y + 78, 14, h + 12, 7, black);
    const red = cx => `M${cx} ${at(85)}V${at(100)}`;
    const marks = [...Axum.scale.map(pair => pair[1]), 88, 91, 94, 97].map(p =>
      `M${x - 18} ${at(p)}h7m22 0h7`).join("");
    const numbers = Axum.scale.map(([db, p]) => text(x, at(p) + 3.6, db > 0 ? "+" + db : p ? -db : "∞")).join("");
    const level = display(x - 42.8, y + 10) + slot(x - 28) + slot(x + 28)
      + path(red(x - 14.5) + red(x + 14.5), "#e01f17", 7) + path(marks) + numbers;
    if (i > 1) return level;
    return level + rect(x - 37, phase, 74, 8, 4, black)
      + path(repeat(3, j => `M${x + 33 * (j - 1)} ${phase - 6}v4`))
      + repeat(3, j => text(x + 33 * (j - 1), phase - 8, "−0+"[j]));
  }
  function meter() {
    return drawing(boxes(frame(128, 48) + STEREO.map(({ x, y }, i) => frame(y, i < 2 ? 398 : 244.5, x - 51.4, 102.7)).join(""))
      + word(123, 138, "RED LIGHTS") + repeat(8, i => text(40 + 23.7 * i, 169, i + 1))
      + screen(20.5, 189, 204.5, 53) + screen(26, 937, 193.5, 38, 1) + STEREO.map(stereo).join(""));
  }
  Axum.art = { fader, monitor, meter, STEREO };
}
