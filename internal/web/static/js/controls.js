"use strict";
// Everything that can be pressed or held: buttons, the plus and minus of an
// encoder, faders and knobs. A control has one hold at most, and all holds are
// in one list, so that whatever ends operating releases them in one go.
//
// A press sends a 1 and its release exactly one 0, however it ends. Once the
// connection or the right to operate is gone, the program sends that 0. It also
// does when it has not heard a held button for 1.5 seconds, so a held button
// repeats its 1 every half second.
//
// Forget a hold before calling anything that sends: a full socket releases
// the entire panel from inside that call.
Axum.controls = (main, operating, send, refused) => {
  // holds: how to end each control in use, also one where a finger still waits.
  // pressed: how to repeat each control that has sent a 1 and owes a 0.
  const holds = new Set(), pressed = new Set();
  const release = () => { for (const end of holds) end(); };
  setInterval(() => { for (const repeat of pressed) repeat(); }, 500);

  window.addEventListener("blur", release);
  window.addEventListener("pagehide", release);
  document.addEventListener("visibilitychange", () => { if (document.hidden) release(); });
  document.addEventListener("freeze", release);
  // A browser that scrolls takes every finger away. So no scrolling with a
  // control held, nor with a second finger while the first one still waits.
  document.addEventListener("touchmove", e => {
    if (holds.size && (e.touches.length > 1 || main.querySelector("[data-held]"))) e.preventDefault();
  }, { passive: false });

  // Mouse, finger and key on one control. sensor is the object that gets the
  // 1 and the 0: a button, or the touch of a fader; a knob has none. With a
  // step (-1 or +1) it is the plus or minus of an encoder: that sends the
  // step, again after 450 ms and then every 100 ms, and never a 0.
  //
  // When the page can scroll or is zoomed in, a finger may be a swipe, and a
  // swipe must operate nothing. pending is then the pointerdown that waits:
  // a button starts when the finger stays for 300 ms or lets go, a fader when
  // it moves up or down. Eight pixels any other way and it was a swipe.
  function bind(el, n, sensor, step, slider) {
    let pointer, pending, denied, timer;
    function repeat(delay) {
      if (send(n, sensor, step || 1) && step && holds.has(end)) timer = setTimeout(repeat, delay, 100);
    }
    function end() {
      if (!holds.delete(end)) return;
      clearTimeout(timer);
      if (pending) {
        pending = null;
        return;
      }
      el.removeAttribute("data-held");
      slider?.finish();
      if (pressed.delete(repeat)) send(n, sensor, 0);
    }
    function start(event) {
      if (pending) end(); // replace the wait with a real hold, in press order
      if (slider && !slider.grab(event)) return false;
      holds.add(end);
      el.dataset.held = "";
      if (sensor) {
        if (!step) pressed.add(repeat);
        repeat(450);
      }
      return true;
    }

    el.onpointerdown = e => {
      denied = !operating();
      if (denied || e.button || e.ctrlKey || pointer != null || holds.has(end)) return;
      if (e.pointerType === "touch" && (visualViewport.scale > 1 ||
          main.scrollWidth > main.clientWidth || main.scrollHeight > main.clientHeight)) {
        holds.add(end);
        pending = e;
        if (!slider) timer = setTimeout(() => start(e), 300);
      } else if (!start(e)) return;
      pointer = e.pointerId;
      try { el.setPointerCapture(pointer); } catch { /* pointer already gone */ }
    };
    el.onclick = () => { if (denied) refused(); }; // not on down: a swipe is silent
    el.onpointermove = e => {
      if (pointer !== e.pointerId || !holds.has(end)) return;
      if (pending) {
        const x = Math.abs(e.clientX - pending.clientX), y = Math.abs(e.clientY - pending.clientY);
        if (Math.max(x, y) < 8) return;
        if (!slider || x >= y) return end();
        if (!start(pending)) return;
      }
      slider?.move(e);
    };
    el.onpointerup = el.onpointercancel = el.onlostpointercapture = e => {
      if (e.pointerId !== pointer) return;
      if (pending && !slider && e.type === "pointerup") start(e); // tap
      pointer = null;
      end();
    };
    el.onkeydown = e => {
      if (e.metaKey || e.ctrlKey || e.altKey) return;
      const delta = { ArrowUp: 8, ArrowDown: -8, ArrowRight: 8, ArrowLeft: -8, PageUp: 64, PageDown: -64 }[e.key];
      if (slider ? !delta : ![" ", "Enter"].includes(e.key)) return;
      e.preventDefault();
      if (pointer != null || (!slider && e.repeat)) return;
      if (!slider && !operating()) return refused();
      if (holds.has(end) || start()) slider?.step(delta);
    };
    el.onblur = el.onkeyup = e => {
      if (pointer == null) end(); // only a key: a second finger can move the focus
      if (e.key === " ") e.preventDefault();
    };
    el.oncontextmenu = el.ondragstart = e => e.preventDefault();
  }

  // A fader or knob, 0 to 1023. Dragging is relative: a touch alone changes
  // nothing. It shows where the finger is and sends that at most 20 times a
  // second, plus the last position on release. A value from the console does
  // not move it while it is held, nor for 300 ms after: those are echoes of
  // the way there. Without an answer to the last position the slider goes back
  // a second after the release: the console may have refused the move.
  // No Home and End: one key must not open or close a fader at once.
  function slider(el, n, o, store, paint, travel, touch) {
    const clamp = v => Math.max(0, Math.min(1023, Math.round(v)));
    let position, confirmed, held, settling, awaiting, origin, y, height;
    let timer, sentAt = 0;
    function show(value) {
      position = value;
      const description = paint(value ?? 0);
      el.ariaValueNow = value ?? null;
      el.ariaValueText = value == null ? Axum.t("unknown") : description;
    }
    store.watch(o, value => {
      confirmed = Number.isFinite(value) ? clamp(value) : undefined;
      awaiting = false;
      if (!held && !settling) show(confirmed);
    });
    function settle() {
      settling = 0;
      if (!awaiting) show(confirmed);
    }
    function flush() {
      if (!timer) return;
      clearTimeout(timer);
      timer = 0;
      sentAt = performance.now();
      if (!send(n, o, position)) return; // nothing to wait for
      store.remember(o, position);
      awaiting = true;
    }
    function moveTo(value) {
      const next = clamp(value);
      if (next === position) return;
      show(next);
      timer ||= setTimeout(flush, sentAt + 50 - performance.now());
    }
    bind(el, n, touch, null, {
      grab(event) {
        // Only a key gets here without the right to operate. It must not stop a slider that goes back.
        if (position != null && !operating()) return refused();
        if (settling) { clearTimeout(settling); settle(); }
        if (position == null) return false; // nothing to move from, so nothing to explain
        held = true;
        origin = position;
        y = event?.clientY;
        height = travel();
        return true;
      },
      move: e => moveTo(origin + (y - e.clientY) / height * 1023),
      step: delta => moveTo(position + delta),
      finish() {
        flush();
        held = false;
        settling = setTimeout(() => {
          if (!awaiting) return settle();
          settling = setTimeout(() => {
            if (awaiting) store.remember(o, confirmed);
            awaiting = false;
            settle();
          }, 700);
        }, 300);
      },
    });
  }
  return { bind, slider, release };
};
