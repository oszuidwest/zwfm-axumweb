"use strict";
{
  const { t, el, box, lamp, display, line, write } = Axum;
  const two = v => String(Math.max(0, Math.round(v || 0))).padStart(2, "0");
  const height = db => Math.round(Axum.interpolate(Axum.scale, db) * 10);
  const frames = [], ticks = [];
  let frame, last;

  // One animation loop, only when we have live meters.
  function draw(now) {
    const dt = Math.min(.1, (now - last) / 1000);
    last = now;
    for (const update of frames) update(now, dt);
    frame = requestAnimationFrame(draw);
  }
  function run(live) {
    if (!live) {
      cancelAnimationFrame(frame);
      frame = 0;
    } else if (frames.length && !frame) {
      last = performance.now();
      draw(last);
    }
  }

  function build(body, watch) {
    const sign = box(body, "sign", 20, 66, 205.5, 50, "i");
    sign.textContent = "ON AIR";
    sign.ariaHidden = "true";
    sign.translate = false;
    const spoken = el(body, "span", "sr"), row = el(body, "ul", "reds");
    spoken.role = "status";
    const lights = Array(8);
    for (let i = 0; i < 8; i++) {
      const li = box(row, "", 35.5 + 23.7 * i, 146, 9, 9, "li");
      const light = lamp(li, true), text = el(li, "span", "sr");
      watch(1041 + i, v => {
        lights[i] = v;
        light.toggleAttribute("data-on", !!v);
        text.textContent = t("redLight") + " " + (i + 1) + (v === undefined ? "" : " " + t(v ? "on" : "off"));
        const on = sign.toggleAttribute("data-on", lights.some(Boolean));
        write(spoken, on ? t("onAir") : lights.includes(undefined) ? "" : t("notOnAir"));
      });
    }

    const [source, time] = display(body, 21, 191, 204, 49, "lcd clock");
    const [mic, end] = display(body, 31, 940, 184);
    time.parentNode.role = "group";
    time.parentNode.ariaLabel = t("clock");
    watch(1040, v => { source.textContent = v ? String(v).trim() : ""; });
    let since;
    const fact = (key, text) => t(key) + text.padStart(19 - t(key).length);
    function tick(enabled, h, m, s, left, open) {
      since = open ? since ?? Date.now() : null;
      const now = new Date(), seconds = Math.floor((now - since) / 1000);
      time.textContent = now.toTimeString().slice(0, 8);
      mic.textContent = open ? fact("micOpen", Math.floor(seconds / 60) + ":" + two(seconds % 60)) : "";
      const at = enabled ? [h >= 24 ? "xx" : two(h), two(m), two(s)].join(":") : "";
      const text = [at, left > 0 && Math.ceil(left) + "s"].filter(Boolean).join(" ");
      end.textContent = text && fact(at ? "endTime" : "countDown", text);
    }
    ticks.push(watch([1050, 1051, 1052, 1053, 1054, 1094], tick));

    Axum.art.STEREO.forEach(({ x, y, h }, i) => {
      const unit = el(body), first = [1024, 1029, 1034, 1037][i];
      unit.role = "img";
      for (let k = 0; k < 2; k++) {
        const level = box(unit, "level", x + 56 * k - 33, y + 84, 10, h);
        const cover = el(level, "div", "cover").style, peak = el(level, "div", "peak").style;
        let target, value, hold, heldAt, shown;
        watch(first + k, v => { target = Number.isFinite(v) ? Math.min(5, Math.max(-50, v)) : -50; });
        frames.push((now, dt) => {
          // Rise immediately, fall 15 dB/s. Snap to the desk on reconnect.
          value = frame ? Math.max(target, value - 15 * dt) : target;
          const v = height(value);
          if (v !== shown) {
            shown = v;
            cover.transform = `scaleY(${1 - v / 1000})`;
          }
          if (!frame || value >= hold || now - heldAt > 1500) {
            if (hold === undefined || v !== height(hold)) {
              peak.transform = `translateY(${-v / 10}%)`;
              peak.opacity = v > 5 ? 1 : 0;
            }
            hold = value;
            heldAt = now;
          }
        });
      }
      if (i < 2) {
        const mark = box(unit, "mark", x - 35, y + h + 115.5, 9, 5);
        let target = 0, value = null;
        watch(first + 2, v => { if (v === undefined || v >= 0 && v <= 2) target = v ?? 0; });
        frames.push((_, dt) => {
          if (value === target) return;
          const step = 2.5 * dt;
          value = Math.min(value + step, Math.max(target, value - step));
          mark.style.transform = `translateX(${(2 - value) / 2 * 61}px)`;
          mark.toggleAttribute("data-out", value > 1);
        });
      }
      const lcd = display(unit, x - 38.3, y + 12), names = [];
      const labels = i < 2 ? [first + 3, first + 4] : [first + 2];
      labels.forEach((o, k) => watch(o, v => {
        names[k] = line(lcd[k], v);
        unit.ariaLabel = t("levelMeter", { nr: i + 1, names: names.join(" ") }).trim();
      }));
    });
  }
  Axum.meters = {
    build, run,
    reset() { run(false); frames.length = ticks.length = 0; },
    second() { for (const tick of ticks) tick(); },
  };
}
