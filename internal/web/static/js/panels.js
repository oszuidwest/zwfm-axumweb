"use strict";
{
  const { t } = Axum;
  const el = (parent, tag = "div", cls, text) => {
    const node = document.createElement(tag);
    if (cls) node.className = cls;
    if (text !== undefined) node.textContent = text;
    parent?.append(node);
    return node;
  };
  function box(parent, cls, x, y, w, h = w, tag) {
    const node = el(parent, tag, cls);
    node.style.cssText = `left:${x}px;top:${y}px;width:${w}px;height:${h}px;--x:${x + w / 2}px`;
    return node;
  }
  const lamp = (parent, red, x = 0, y = 0) => box(parent, red ? "led red" : "led", x, y, 9, 9, "i");
  const write = (node, text) => { if (node.textContent !== text) node.textContent = text; };
  const clean = text => text.replace(/\s+/g, " ").trim();

  // Two rows of eight characters. Return the unpadded line for speech.
  function display(parent, x, y, w = 77, h = 32, cls = "lcd") {
    const lcd = box(parent, cls, x, y, w, h);
    lcd.translate = false;
    return [el(lcd, "span"), el(lcd, "span")];
  }
  function line(node, value = "") {
    const text = String(value).slice(0, 8).trim();
    node.textContent = " ".repeat((8 - text.length) >> 1) + text;
    return text;
  }
  Object.assign(Axum, { el, box, lamp, display, line, write });

  // Narrow the letters first, then make them smaller. LED labels have a
  // fixed height and no extra line breaks.
  const pen = el(null, "canvas").getContext("2d");
  pen.font = "bold 100px Arial, Helvetica, sans-serif";
  const width = text => pen.measureText(text).width / 100;
  function fit(node, text, w, size, led = false) {
    if (!led && width(text) * size > w) text = text.replaceAll(" ", "\n");
    const lines = text.split("\n");
    const high = Math.min(size, (led ? 12 : w) / lines.length / 1.1);
    const room = w / (Math.max(...lines.map(width)) * high || 1);
    const squeeze = Math.min(1, Math.max(.74, room));
    node.textContent = text;
    node.style.fontSize = Math.max(led ? 6 : 5, high * Math.min(1, room / squeeze)).toFixed(1) + "px";
    node.style.setProperty("--squeeze", squeeze.toFixed(2));
  }

  Axum.panel = (parent, { n, title, kind, top, configured }, first, store, controls) => {
    const { watch, label, mark } = store;
    const fader = kind === "fader", meter = kind === "meter", empty = configured === false;
    const section = el(parent, "section", "panel " + (fader ? "fbp" : meter && !empty ? "crm meters" : "crm") + (empty ? " empty" : ""));
    const plate = el(section, "div", "plate"), head = el(plate, "div", "panel-head");
    const heading = el(head, "h2", "", title);
    heading.id = "panel-title-" + n;
    section.setAttribute("aria-labelledby", heading.id);
    el(head, "span", "stale-tag", t("stale"));
    const body = el(plate, "div", "body");
    if (empty) return el(body, "p", "", t("notConfigured"));
    body.innerHTML = Axum.art[kind](top);
    if (meter) return Axum.meters.build(body, watch);

    // Every group has one location, used also for the names of its controls.
    let group, where;
    function begin(name, location = title) {
      group = el(body, "div", fader ? "strip" : "");
      group.role = "group";
      group.ariaLabel = name;
      where = location;
    }
    function button(cls, x, y, size, o, step) {
      const node = box(group, cls, x, y, size, size, "button");
      controls.bind(node, n, o, step);
      return node;
    }
    function encoder(turn, push, x, y) {
      const key = (cls, dx, dy, step, name) => {
        const node = button(cls + (fader ? "" : " upright"), x + dx, y + dy, step ? 20 : 32, step ? turn : push, step);
        node.ariaLabel = t(name) + ", " + where;
        node.textContent = step ? step < 0 ? "-" : "+" : "";
        if (!step) mark(node, push, turn);
      };
      key("step minus", fader ? -20 : 6, fader ? 6 : 30, -1, "encoderDown");
      key("cap", 0, 0, 0, "encoderPush");
      key("step plus", fader ? 32 : 6, fader ? 6 : -18, 1, "encoderUp");
    }
    function sw(nr, x, y, o = 1023 + nr) {
      const big = fader && nr > 4, size = big ? 48 : 32;
      const node = button(big ? "sw big" : "sw small", x, y, size, o);
      const text = el(node, "span"), location = where;
      mark(node, o);
      label(o, value => {
        const name = clean(value || "");
        fit(text, name, size * .76, big ? 13 : 8);
        node.ariaLabel = (value ? name : t("button", { nr })) + ", " + location;
      });
      // Big buttons have two extra objects for the on and off colours.
      const color = !fader && nr >= 23 && nr <= 49 && nr !== 36 ? 1 : 2;
      watch(big ? [o, o + 56, o + 72] : o, (pressed, on, off) => {
        node.ariaPressed = !!pressed;
        node.dataset.color = pressed ? on ?? color : off ?? 0;
      });
    }
    function slider(o, x, y, nr) {
      const node = fader ? box(group, "fader", x + 86, 489, 62, 314) : box(group, "dial", x - 26, y - 30, 52, 60);
      node.tabIndex = 0;
      node.role = "slider";
      node.ariaValueMin = 0;
      node.ariaValueMax = 1023;
      if (fader) {
        node.ariaOrientation = "vertical";
        node.ariaLabel = t("fader", { strip: nr });
        const track = el(node, "div", "track"), carriage = el(track, "div", "carriage"), cap = el(carriage, "div", "fader-cap");
        cap.style.setProperty("--x", x + 103.8 + "px");
        mark(cap, o + 4);
        controls.slider(node, n, o, store, v => {
          carriage.style.transform = `translateY(${-v / 1023 * 100}%)`;
          return Axum.formatDb(Axum.positionToDb(v, top));
        }, () => track.getBoundingClientRect().height, o + 4);
      } else {
        const hand = el(node, "i", "hand");
        label(o, v => { node.ariaLabel = [nr % 2 ? "Phones" : "Level", v ? clean(v) : t("knob", { nr }), title].join(", "); });
        mark(node, o);
        controls.slider(node, n, o, store, v => {
          hand.style.transform = `rotate(${v / 1023 * 300 - 150}deg)`;
          return Math.round(v / 1023 * 100) + "%";
        }, () => 220);
      }
    }

    // Fader objects are numbered across four strips, then down.
    if (fader) {
      for (let s = 0; s < 4; s++) {
        const x = 95 * s, name = t("strip", { strip: first + s });
        begin(name, name);
        const root = group, [upper, lower] = display(root, x + 65.5, 63);
        watch(1024 + s, v => { root.ariaLabel = clean(name + " " + line(upper, v)); });
        watch(1028 + s, v => line(lower, v));
        encoder(1032 + s, 1036 + s, x + 88, 143);
        const key = k => sw(k + 1, x + (k < 4 ? 65 + k % 2 * 46 : 80), [203, 203, 257, 257, 312, 384, 864, 936][k], 1040 + 4 * k + s);
        for (let k = 0; k < 6; k++) key(k);
        const row = el(group, "ul", "leds");
        for (let k = 0; k < 8; k++) {
          const li = box(row, "", x + 59, 448 + 13 * k, 32, 9, "li"), o = 1072 + 4 * k + s;
          const led = lamp(li, [0, 2, 3].includes(k));
          const text = el(li, "span"), spare = el(li, "span", "sr"), state = el(li, "span", "sr");
          label(o, v => {
            fit(text, v || "", k < 3 ? 36 : 19, 7, true);
            spare.textContent = v ? "" : t("lamp", { nr: k + 1 });
          });
          watch(o, v => {
            led.toggleAttribute("data-on", !!v);
            state.textContent = " " + t(v ? "on" : "off");
          });
        }
        slider(1104 + s, x, 489, first + s);
        key(6);
        key(7);
      }
      return;
    }

    // Monitor buttons are consecutive, including the two below each pair of knobs.
    function grid(from, to, columns, rows) {
      begin(t("buttons", { from, to }));
      let nr = from;
      for (const y of rows) for (const x of columns) sw(nr++, x, y);
    }
    grid(1, 16, [31, 78, 137, 183], [81, 127, 173, 219]);
    grid(17, 22, [31, 78, 124], [333, 379]);
    const bar = el(group);
    bar.role = "img";
    const leds = Array.from({ length: 7 }, (_, i) => lamp(bar, false, 172, 329 + 13 * i));
    watch(1080, v => {
      const count = leds.filter((led, i) => led.toggleAttribute("data-on", !!(v & (64 >> i)))).length;
      bar.ariaLabel = t("ledBar", { count });
    });
    encoder(1078, 1079, 184, 356);
    for (const [from, left, right, x, pot] of [[23, 31, 78, 70.5, 1], [37, 137, 183, 176.5, 3]]) {
      grid(from, from + 13, [left, right], [452, 498, 545, 591, 637, 683]);
      slider(1080 + pot, x, 759, pot);
      slider(1081 + pot, x, 823, pot + 1);
      sw(from + 12, left, 866);
      sw(from + 13, right, 866);
    }
    grid(51, 54, [31, 91, 137, 183], [940]);
  };
}
