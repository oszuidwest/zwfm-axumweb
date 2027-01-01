"use strict";
/* Builds the panels and binds every control to a panel number and an object number.
   Places and sizes are in the coordinates of the drawing in art.js; the page scales a panel as a whole. */
{
  const { FBP, CRM, t } = Axum;
  const el = Axum.el = (tag, cls, parent, text) => {
    const e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text !== undefined) e.textContent = text;
    parent?.append(e);
    return e;
  };
  const range = (from, to) => Array.from({ length: to - from + 1 }, (_, i) => from + i);
  const oneLine = text => text.replace(/\s+/g, " ").trim();

  const place = (e, x, y, w, h) => { Object.assign(e.style, { left: x + "px", top: y + "px", width: w + "px", height: h + "px" }); e.style.setProperty("--x", x + w / 2 + "px"); return e; };

  /* All texts have the same letter height, as on the console. A word that is too wide gets narrower
     letters, and only when that is not enough smaller ones. */
  const pen = document.createElement("canvas").getContext("2d");
  pen.font = "bold 100px Arial, Helvetica, sans-serif";
  const widthOf = text => pen.measureText(text).width / 100;     // for letters of 1 pixel
  function fit(node, text, width, height, size, least) {
    const lines = text.split("\n"), widest = Math.max(...lines.map(widthOf));
    const high = Math.min(size, height / lines.length / 1.1), room = width / (widest * high || 1);
    const squeeze = Math.min(1, Math.max(.74, room));
    node.textContent = text;
    node.style.fontSize = Math.max(least, high * Math.min(1, room / squeeze)).toFixed(1) + "px";
    node.style.setProperty("--squeeze", squeeze.toFixed(2));
  }

  /* Button with text and colour: 0 off, 1 green, 2 red, 3 yellow. Buttons without a colour object
     of their own light up red, unless on says otherwise.
     Without a label it stays blank; name is then only the accessible name. */
  function switchButton(parent, cls, [x, y], { store, controls }, n, o, { where, name, on = 2, onColor, offColor }) {
    const size = cls === "big" ? 48 : 32;
    const b = place(el("button", "sw " + cls, parent), x, y, size, size);
    b.type = "button";
    const text = el("span", "", b);
    const color = { on, off: 0 };
    let state;
    const paint = () => {
      b.dataset.color = state ? color.on : color.off;
      b.setAttribute("aria-pressed", String(Boolean(state)));
    };
    store.watchLabel(n, o, label => {
      const line = oneLine(label || ""), room = size * .76, letter = size === 48 ? 13 : 8;
      /* On one line if that fits, so that "Aux 1" looks like "Aux1". Otherwise every word on its own line. */
      fit(text, widthOf(line) * letter <= room ? line : line.replaceAll(" ", "\n"), room, room, letter, 5);
      b.setAttribute("aria-label", `${label ? oneLine(label) : name}, ${where}`);
    });
    if (onColor) store.watch(n, onColor, v => { color.on = v ?? on; paint(); });
    if (offColor) store.watch(n, offColor, v => { color.off = v ?? 0; paint(); });
    store.watch(n, o, v => { state = v; paint(); });
    controls.button(b, n, o);
    return b;
  }

  /* The knob itself is in the drawing; here are the places to press. */
  function encoder(parent, { store, controls }, n, turn, push, where, { minus, cap, plus, upright = "" }) {
    const make = (cls, [x, y], size, text, label) => {
      const b = place(el("button", cls + upright, parent, text), x, y, size, size);
      b.type = "button";
      b.setAttribute("aria-label", `${label}, ${where}`);
      return b;
    };
    controls.stepper(make("step minus", minus, 20, "-", t("encoderDown")), n, turn, -1);
    controls.button(make("cap", cap, 32, "", t("encoderPush")), n, push, turn);
    controls.stepper(make("step plus", plus, 20, "+", t("encoderUp")), n, turn, 1);
  }

  function sliderRole(e, label, vertical) {
    e.tabIndex = 0;
    e.setAttribute("role", "slider");
    e.setAttribute("aria-label", label);
    e.setAttribute("aria-valuemin", "0");
    e.setAttribute("aria-valuemax", "1023");
    if (vertical) e.setAttribute("aria-orientation", "vertical");
  }

  /* A panel drawn as on the console: root holds the scaled plate, body holds the controls. */
  function plate(panel, cls, art = "") {
    const root = el("section", "panel " + cls), board = el("div", "plate", root), head = el("div", "panel-head", board);
    const id = "panel-title-" + panel.n;
    root.setAttribute("aria-labelledby", id);
    el("h2", "", head, panel.title).id = id;
    el("span", "stale-tag", head, t("stale"));
    const body = el("div", "body", board);
    body.innerHTML = art;
    return [root, body];
  }

  /* Display with two lines. The function it returns shows a text on one of them, centred on whole characters. */
  function display(parent, x, y) {
    const lcd = place(el("div", "lcd", parent), x, y, 77, 32);
    lcd.translate = false;
    const lines = [el("span", "", lcd), el("span", "", lcd)];
    return (i, v) => {
      const text = v === undefined ? "" : String(v).slice(0, 8).trim();
      lines[i].textContent = " ".repeat((8 - text.length) >> 1) + text;
      return text;
    };
  }

  const RED_LAMPS = new Set([0, 2, 3]);        // the first, third and fourth lamp of a strip are red ones

  function lamp(parent, x, y) { return place(el("i", "led", parent), x, y, 9, 9); }

  function strip(parent, ctx, panel, s, number) {
    const { store, controls } = ctx, n = panel.n, x = 95 * s;
    const where = t("strip", { strip: number });
    const root = el("div", "strip", parent);
    root.setAttribute("role", "group");
    const show = display(root, x + 65.5, 63);
    range(0, 1).forEach(i => store.watch(n, FBP.display(s, i), v => {
      const text = show(i, v);
      if (i === 0) root.setAttribute("aria-label", oneLine(`${where} ${text}`));
    }));
    encoder(root, ctx, n, FBP.encoder(s), FBP.encoderPush(s), where, { minus: [x + 68, 149], cap: [x + 88, 143], plus: [x + 120, 149] });

    const sw = (k, left, top) => switchButton(root, k < 4 ? "small" : "big", [x + left, top], ctx, n, FBP.sw(s, k), {
      where, name: t("button", { nr: k + 1 }),
      onColor: k >= 4 && FBP.onColor(s, k), offColor: k >= 4 && FBP.offColor(s, k),
    });
    sw(0, 65, 203); sw(1, 111, 203); sw(2, 65, 257); sw(3, 111, 257);
    sw(4, 80, 312); sw(5, 80, 384);

    const leds = el("ul", "leds", root);
    for (const k of range(0, 7)) {
      const li = place(el("li", "", leds), x + 59, 448 + 13 * k, 32, 9);
      const led = lamp(li, 0, 0);
      led.classList.toggle("red", RED_LAMPS.has(k));
      const text = el("span", "", li), spare = el("span", "sr", li), state = el("span", "sr", li);
      store.watchLabel(n, FBP.led(s, k), label => {
        fit(text, label || "", k < 3 ? 36 : 19, 12, 7, 6);     // from the fourth lamp down, the marks of the fader are next to it
        spare.textContent = label ? "" : t("lamp", { nr: k + 1 });
      });
      store.watch(n, FBP.led(s, k), v => { led.classList.toggle("on", Boolean(v)); state.textContent = " " + t(v ? "on" : "off"); });
    }

    /* The centre of the knob runs from 517 (1023) to 775 (0), as on the console. */
    const fader = place(el("div", "fader", root), x + 86, 489, 62, 314);
    sliderRole(fader, t("fader", { strip: number }), true);
    const track = el("div", "track", fader);
    const carriage = el("div", "carriage", track);
    const cap = el("div", "fader-cap", carriage);
    cap.style.setProperty("--x", x + 103.8 + "px");        // left of the middle of what can be touched
    controls.slider(fader, n, FBP.fader(s), {
      touch: FBP.touch(s),
      cap,
      travel: () => track.getBoundingClientRect().height,
      paint: v => { carriage.style.transform = `translateY(${-(v ?? 0) / 1023 * 100}%)`; },
      describe: v => Axum.formatDb(Axum.positionToDb(v, panel.top)),
    });
    sw(6, 80, 864); sw(7, 80, 936);
  }

  function faderPanel(panel, ctx, firstStrip) {
    const [root, body] = plate(panel, "fbp", Axum.art.fader(panel.top));
    for (const s of range(0, 3)) strip(body, ctx, panel, s, firstStrip + s);
    return root;
  }

  function knob(parent, { store, controls }, n, nr, title, x, y) {
    const dial = place(el("div", "dial", parent), x - 26, y - 30, 52, 60);
    sliderRole(dial, "");
    const hand = el("i", "hand", dial);
    /* PHONES and LEVEL are printed on every console; a label only adds to the accessible name. */
    store.watchLabel(n, CRM.pot(nr), label => dial.setAttribute("aria-label", [nr % 2 ? "Phones" : "Level", label ? oneLine(label) : t("knob", { nr }), title].join(", ")));
    controls.slider(dial, n, CRM.pot(nr), {
      travel: () => 220,
      paint: v => { hand.style.transform = `rotate(${(v ?? 0) / 1023 * 300 - 150}deg)`; },
      describe: v => Math.round(v / 1023 * 100) + "%",
    });
  }

  function monitorPanel(panel, ctx) {
    const n = panel.n;
    const [root, body] = plate(panel, "crm", Axum.art.monitor());
    const group = (from, to) => {
      const g = el("div", "", body);
      g.setAttribute("role", "group");
      g.setAttribute("aria-label", t("buttons", { from, to }));
      return g;
    };
    /* Buttons 23-35 and 37-49 light up green, the others red. */
    const button = (g, nr, x, y) => switchButton(g, "small", [x, y], ctx, n, CRM.sw(nr), {
      where: panel.title, name: t("button", { nr }),
      on: (nr >= 23 && nr <= 35) || (nr >= 37 && nr <= 49) ? 1 : 2,
    });

    const first = group(1, 16);
    for (const i of range(0, 15)) button(first, i + 1, [31, 78, 137, 183][i % 4], 81 + 46 * (i >> 2));
    const middle = group(17, 22);
    for (const i of range(0, 5)) button(middle, i + 17, [31, 78, 124][i % 3], i < 3 ? 333 : 379);
    const bar = el("div", "", middle);
    bar.setAttribute("role", "img");
    const leds = range(0, 6).map(i => lamp(bar, 172, 329 + 13 * i));
    ctx.store.watch(n, CRM.ledBar, v => {
      leds.forEach((led, i) => led.classList.toggle("on", Boolean(v & (0x40 >> i))));
      bar.setAttribute("aria-label", t("ledBar", { count: leds.filter(led => led.classList.contains("on")).length }));
    });
    encoder(middle, ctx, n, CRM.encoder, CRM.encoderPush, panel.title, { minus: [190, 386], cap: [184, 356], plus: [190, 338], upright: " upright" });

    for (const [from, x1, x2, pots] of [[23, 31, 78, [1, 2]], [37, 137, 183, [3, 4]]]) {
      const g = group(from, from + 13);
      for (const i of range(0, 11)) button(g, from + i, i % 2 ? x2 : x1, [452, 498, 545, 591, 637, 683][i >> 1]);
      pots.forEach((nr, i) => knob(g, ctx, n, nr, panel.title, from === 23 ? 70.5 : 176.5, 759 + 64 * i));
      button(g, from + 12, x1, 866);
      button(g, from + 13, x2, 866);
    }
    const last = group(51, 54);
    [31, 91, 137, 183].forEach((x, i) => button(last, 51 + i, x, 940));
    return root;
  }

  function emptyPanel(panel) {
    const [root, body] = plate(panel, (panel.kind === "fader" ? "fbp" : "crm") + " empty");
    el("p", "", body, t("notConfigured"));
    return root;
  }

  Object.assign(Axum, { plate, place, display });
  Axum.emptyPanel = emptyPanel;
  Axum.builders = { fader: faderPanel, monitor: monitorPanel };
}
