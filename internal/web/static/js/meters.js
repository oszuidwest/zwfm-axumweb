"use strict";
/* Meter panel: level, phase, red lights and clock. Separate from the rest: without a panel of
   kind "meter" nothing is built here and no animation runs. */
{
  const { METER, el, t } = Axum;
  const MIN = -50, MAX = 5;
  const FALL = 15;                             // dB per second
  const HOLD_MS = 1500;
  /* Scale in percent of the height: fine at the top, coarse at the bottom, like a DIN meter. */
  const SCALE = [[-50, 0], [-40, 7], [-30, 16], [-20, 31], [-10, 55], [-5, 70], [0, 85], [5, 100]];
  const height = db => Axum.interpolate(SCALE, db);
  const clamp = v => Number.isFinite(v) ? Math.max(MIN, Math.min(MAX, v)) : MIN;
  const two = v => String(Math.max(0, Math.round(v || 0))).padStart(2, "0");
  const minutes = sec => Math.floor(sec / 60) + ":" + two(Math.floor(sec % 60));

  let bars = [], phases = [], ticks = [], frameId = 0, last = 0;

  function bar(parent, store, n, o) {
    const root = el("div", "level", parent);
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
      p.hand.style.transform = `translateX(${(2 - p.value) / 2 * 100}%)`;
    }
    frameId = requestAnimationFrame(draw);
  }

  function clock(parent, store, n) {
    const box = el("div", "clock", parent);
    const dots = Array.from({ length: 60 }, (_, i) => {
      const a = i * 6 * Math.PI / 180;
      return `<circle cx="${(60 + 51 * Math.sin(a)).toFixed(2)}" cy="${(60 - 51 * Math.cos(a)).toFixed(2)}" r="${i % 5 ? 1.3 : 2.2}"/>`;
    }).join("");
    box.innerHTML = `<svg viewBox="0 0 120 120" role="img" aria-label="${t("clock")}">${dots}<text class="hm" x="60" y="63"></text><text class="s" x="60" y="80"></text></svg>`;
    const svg = box.firstChild, circles = [...svg.querySelectorAll("circle")];
    const hm = svg.querySelector(".hm"), s = svg.querySelector(".s");
    const facts = el("dl", "facts", parent);
    const fact = name => { const row = el("div", "", facts); el("dt", "", row, name); return { row, value: el("dd", "", row) }; };
    const label = fact(t("mainSource")), end = fact(t("endTime")), count = fact(t("countDown")), mic = fact(t("micOpen"));
    const seen = {};
    let tick;
    for (const key of ["dotsCountDown", "endEnabled", "endHour", "endMinute", "endSecond", "countDown", "micTimer"]) {
      store.watch(n, METER[key], v => {
        if (key === "micTimer" && Boolean(v) !== Boolean(seen.micTimer)) seen.micSince = Date.now();
        seen[key] = v;
        tick?.();
      });
    }
    store.watch(n, METER.mainLabel, v => { label.value.textContent = v ? String(v).trim() : "–"; });
    tick = () => {
      const now = new Date(), sec = now.getSeconds();
      hm.textContent = two(now.getHours()) + ":" + two(now.getMinutes());
      s.textContent = two(sec);
      circles.forEach((c, i) => c.classList.toggle("on", seen.dotsCountDown ? i === 0 || i <= 60 - sec : i <= sec));
      end.row.hidden = !seen.endEnabled;
      const hour = seen.endHour >= 24 ? "xx" : two(seen.endHour);
      end.value.textContent = [hour, two(seen.endMinute), two(seen.endSecond)].join(":");
      count.row.hidden = !(seen.countDown > 0);
      count.value.textContent = Math.ceil(seen.countDown || 0) + " s";
      mic.row.hidden = !seen.micTimer;
      mic.value.textContent = minutes((Date.now() - seen.micSince) / 1000);
    };
    ticks.push(tick);
    tick();
  }

  function redlights(root, store, n) {
    const box = el("div", "air", root);
    const sign = el("div", "sign", box, "ON AIR");
    sign.translate = false;
    const spoken = el("span", "sr", box);
    spoken.setAttribute("role", "status");
    const row = el("ul", "reds", box);
    const state = Array(8).fill(undefined);
    state.forEach((_, i) => {
      const li = el("li", "", row);
      el("span", "sr", li, t("redLight") + " ");
      li.append(String(i + 1));
      const text = el("span", "sr", li);
      store.watch(n, METER.redlight(i + 1), v => {
        state[i] = v;
        li.classList.toggle("on", Boolean(v));
        text.textContent = v === undefined ? "" : " " + t(v ? "on" : "off");
        const live = state.some(Boolean);
        sign.classList.toggle("on", live);
        const words = live ? t("onAir") : state.includes(undefined) ? "" : t("notOnAir");   // only when all are known
        if (spoken.textContent !== words) spoken.textContent = words;
      });
    });
  }

  function meterPanel(panel, { store }) {
    const n = panel.n;
    const root = Axum.frame(panel, "meters");
    redlights(root, store, n);
    clock(el("div", "clock-row", root), store, n);
    const row = el("div", "stereo-row", root);
    METER.stereo.forEach((m, i) => {
      const unit = el("div", "stereo", row);
      unit.setAttribute("role", "img");
      const names = m.labels.map(() => "");
      const pair = el("div", "pair", unit);
      bar(pair, store, n, m.left);
      const scale = el("div", "scale", pair);
      for (const [db, pct] of SCALE) {
        if (db === MIN) continue;
        el("span", "", scale, db > 0 ? "+" + db : String(db).replace("-", "−")).style.bottom = pct + "%";
      }
      bar(pair, store, n, m.right);
      const phase = el("div", m.phase ? "phase" : "phase none", unit);
      if (m.phase) {
        const p = { hand: el("div", "hand", phase), target: 0, value: null };
        store.watch(n, m.phase, v => { if (v === undefined || (v >= 0 && v <= 2)) p.target = v ?? 0; });
        phases.push(p);
      }
      const text = el("div", "names", unit);
      m.labels.forEach((o, k) => {
        const line = el("span", "", text);
        store.watch(n, o, v => {
          names[k] = v ? String(v).trim() : "";
          line.textContent = names[k];
          unit.setAttribute("aria-label", t("levelMeter", { nr: i + 1, names: names.join(" ") }).trim());
        });
      });
    });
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
