"use strict";
/* Meter panel: red lights, clock, levels and phase. Separate from the rest: without a panel of
   kind "meter" nothing is built here and no animation runs. */
{
  const { METER, el, place, t } = Axum;
  const MIN = -50, MAX = 5;
  const FALL = 15;                             // dB per second
  const HOLD_MS = 1500;
  const height = db => Axum.interpolate(METER.scale, db);
  const clamp = v => Number.isFinite(v) ? Math.max(MIN, Math.min(MAX, v)) : MIN;
  const two = v => String(Math.max(0, Math.round(v || 0))).padStart(2, "0");
  const minutes = sec => Math.floor(sec / 60) + ":" + two(Math.floor(sec % 60));

  let bars = [], phases = [], ticks = [], frameId = 0, last = 0;

  function bar(parent, store, n, o, x, y, h) {
    const root = place(el("div", "level", parent), x - 5, y, 10, h);
    const cover = el("div", "cover", root), peak = el("div", "peak", root);
    const b = { cover, peak, target: MIN, value: MIN, hold: MIN, heldAt: 0, shown: null, shownHold: null };
    store.watch(n, o, v => { b.target = clamp(v); });
    bars.push(b);
  }

  /* Only transforms change: no layout and no redraw of the page. */
  function draw(now) {
    const dt = Math.min(0.1, (now - last) / 1000);
    last = now;
    for (const b of bars) {
      b.value = Math.max(b.target, b.value - FALL * dt);
      if (b.value >= b.hold || now - b.heldAt > HOLD_MS) { b.hold = b.value; b.heldAt = now; }
      const v = Math.round(height(b.value) * 10), h = Math.round(height(b.hold) * 10);
      if (v !== b.shown) { b.shown = v; b.cover.style.transform = `scaleY(${1 - v / 1000})`; }
      if (h !== b.shownHold) { b.shownHold = h; b.peak.style.transform = `translateY(${-h / 10}%)`; b.peak.style.opacity = h > 5 ? 1 : 0; }
    }
    for (const p of phases) {
      if (p.value === p.target) continue;
      const step = 2.5 * dt;
      p.value = Math.abs(p.target - p.value) <= step ? p.target : p.value + Math.sign(p.target - p.value) * step;
      p.mark.style.transform = `translateX(${(2 - p.value) / 2 * 61}px)`;
      p.mark.classList.toggle("out", p.value > 1);
    }
    frameId = requestAnimationFrame(draw);
  }

  function clock(body, store, n) {
    const face = place(el("div", "lcd clock", body), 21, 191, 204, 49), facts = place(el("div", "lcd", body), 31, 940, 184, 32);
    face.translate = facts.translate = false;
    face.setAttribute("role", "group");
    face.setAttribute("aria-label", t("clock"));
    const source = el("span", "", face), time = el("span", "", face), mic = el("span", "", facts), end = el("span", "", facts);
    const seen = {};
    let tick;
    for (const key of ["endEnabled", "endHour", "endMinute", "endSecond", "countDown", "micTimer"]) {
      store.watch(n, METER[key], v => {
        if (key === "micTimer" && Boolean(v) !== Boolean(seen.micTimer)) seen.micSince = Date.now();
        seen[key] = v;
        tick?.();
      });
    }
    store.watch(n, METER.mainLabel, v => { source.textContent = v ? String(v).trim() : ""; });
    const line = (name, value) => name + value.padStart(19 - name.length);      // 19 characters fit
    tick = () => {
      const now = new Date();
      time.textContent = [now.getHours(), now.getMinutes(), now.getSeconds()].map(two).join(":");
      mic.textContent = seen.micTimer ? line(t("micOpen"), minutes((Date.now() - seen.micSince) / 1000)) : "";
      const at = seen.endEnabled ? [seen.endHour >= 24 ? "xx" : two(seen.endHour), two(seen.endMinute), two(seen.endSecond)].join(":") : "";
      const left = seen.countDown > 0 ? Math.ceil(seen.countDown) + "s" : "";
      end.textContent = at || left ? line(t(at ? "endTime" : "countDown"), [at, left].filter(Boolean).join(" ")) : "";
    };
    ticks.push(tick);
    tick();
  }

  function redlights(body, store, n) {
    const sign = place(el("i", "sign", body, "ON AIR"), 20, 66, 205.5, 50);
    sign.ariaHidden = "true";
    sign.translate = false;
    const spoken = el("span", "sr", body);
    spoken.setAttribute("role", "status");
    const row = el("ul", "reds", body);
    const state = Array(8).fill(undefined);
    state.forEach((_, i) => {
      const li = place(el("li", "", row), 35.5 + 23.7 * i, 146, 9, 9);
      const light = place(el("i", "led red", li), 0, 0, 9, 9), text = el("span", "sr", li);
      store.watch(n, METER.redlight(i + 1), v => {
        state[i] = v;
        light.classList.toggle("on", Boolean(v));
        text.textContent = `${t("redLight")} ${i + 1}${v === undefined ? "" : " " + t(v ? "on" : "off")}`;
        const live = state.some(Boolean);
        sign.classList.toggle("on", live);
        const words = live ? t("onAir") : state.includes(undefined) ? "" : t("notOnAir");   // only when all are known
        if (spoken.textContent !== words) spoken.textContent = words;
      });
    });
  }

  function stereo(body, store, n, m, i) {
    const { x, y, h } = Axum.art.STEREO[i];
    const unit = el("div", "", body), names = m.labels.map(() => "");
    unit.setAttribute("role", "img");
    bar(unit, store, n, m.left, x - 28, y + 84, h);
    bar(unit, store, n, m.right, x + 28, y + 84, h);
    if (m.phase) {
      const p = { mark: place(el("div", "mark", place(el("div", "phase", unit), x - 35, y + h + 115.5, 70, 5)), 0, 0, 9, 5), target: 0, value: null };
      store.watch(n, m.phase, v => { if (v === undefined || (v >= 0 && v <= 2)) p.target = v ?? 0; });
      phases.push(p);
    }
    const show = Axum.display(unit, x - 38.3, y + 12);
    m.labels.forEach((o, k) => store.watch(n, o, v => {
      names[k] = show(k, v);
      unit.setAttribute("aria-label", t("levelMeter", { nr: i + 1, names: names.join(" ") }).trim());
    }));
  }

  function meterPanel(panel, { store }) {
    const [root, body] = Axum.plate(panel, "crm meters", Axum.art.meter());
    redlights(body, store, panel.n);
    clock(body, store, panel.n);
    METER.stereo.forEach((m, i) => stereo(body, store, panel.n, m, i));
    return root;
  }

  Axum.builders.meter = meterPanel;
  Axum.meters = {
    reset() { cancelAnimationFrame(frameId); frameId = 0; bars = []; phases = []; ticks = []; },
    /* visible: a meter panel is on screen and the values are current */
    run(visible) {
      if (visible && bars.length && !frameId) {
        for (const b of bars) b.value = b.hold = b.target;
        last = performance.now();
        draw(last);
      }
      if (!visible) { cancelAnimationFrame(frameId); frameId = 0; }
    },
    second() { ticks.forEach(tick => tick()); },
  };
}
