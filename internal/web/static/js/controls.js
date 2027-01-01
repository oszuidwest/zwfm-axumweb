"use strict";
/* Buttons, faders and knobs. Everything that is pressed or held is in one list,
   so that it can be released in one go. */
Axum.Controls = class {
  static SETTLE_MS = 300;        // after letting go: wait for the last echo of the console
  static CONFIRM_MS = 1000;      // no echo by then: the console did not accept the movement
  static SEND_MS = 50;           // a fader sends at most 20 times per second
  static TOUCH_MS = 1000;        // how long the name of somebody else stays
  static SWIPE_MS = 300;         // a finger that stays on a button for this long does not swipe
  static SWIPE_PX = 8;           // and one that moves this far does
  static REPEAT_MS = 500;        // sign of life: the program releases what gets no repeat for 1.5 seconds

  /* emit(n, o, v) sends, mayOperate() says whether operating is allowed, maySwipe() whether the page
     can scroll, refused() reports a refused touch */
  constructor({ store, emit, mayOperate, maySwipe, refused }) {
    Object.assign(this, { store, emit, mayOperate, maySwipe, refused });
    this.holds = new Map();
    this.pressed = new Map();                  // held buttons and touched faders: these count as operating
    this.marks = new Map();                    // "n:o" -> where to show that somebody else uses this
    setInterval(() => { for (const [n, o] of [...this.pressed.values()]) this.emit(n, o, 1); }, Axum.Controls.REPEAT_MS);
    const all = () => this.releaseAll();
    window.addEventListener("blur", all);
    window.addEventListener("pagehide", all);
    document.addEventListener("visibilitychange", () => { if (document.hidden) all(); });
    document.addEventListener("freeze", all);
    /* The browser takes all fingers away when one of them scrolls. So no scrolling with a button or fader in use,
       or with a second finger while the first one waits, see bindHold. */
    document.addEventListener("touchmove", event => {
      if (this.holds.size && (event.touches.length > 1 || document.querySelector(".panel :is(.down, .held)"))) event.preventDefault();
    }, { passive: false });
  }

  /* Shows on el when somebody else uses one of these objects, see touch. */
  mark(el, n, ...objects) {
    const mark = { el, timer: 0 };
    for (const o of objects) if (o) this.marks.set(n + ":" + o, mark);
  }
  /* Somebody else uses a control. What is held comes again every REPEAT_MS, so the name stays. */
  touch(n, o, name) {
    const mark = this.marks.get(n + ":" + o);
    if (!mark) return;
    mark.el.dataset.by = name;
    clearTimeout(mark.timer);
    mark.timer = setTimeout(() => { delete mark.el.dataset.by; }, Axum.Controls.TOUCH_MS);
  }

  hold(id, end) {
    if (this.holds.has(id)) return false;
    if (!this.mayOperate()) { this.refused(); return false; }
    this.holds.set(id, end);
    return true;
  }
  release(id) {
    const end = this.holds.get(id);
    if (!end) return;
    this.holds.delete(id);
    end();
  }
  releaseAll() { for (const id of [...this.holds.keys()]) this.release(id); }

  /* Shared by everything you can hold: mouse, finger and key always end in release. key handles a key and says
     whether it was one of ours; without it Space and Enter press. */
  bindHold(el, id, { begin, move, key }) {
    key ??= event => {                         // a button: the space bar or Enter
      if (event.key !== " " && event.key !== "Enter") return false;
      if (!event.repeat) begin();
      return true;
    };
    let pointer = null, from = null, refused = false;   // from: where a finger came down that can still become a swipe
    const free = () => { pointer = null; this.release(id); };
    const start = event => { this.release(id); return begin(event); };
    /* If the console does not fit or is zoomed in, a finger can also swipe, and that must not operate anything. So a button
       waits until the finger stays or lets go, and a fader until it moves up or down. */
    el.addEventListener("pointerdown", event => {
      refused = !this.mayOperate();
      if (refused || event.button !== 0 || event.ctrlKey || pointer !== null) return;
      if (event.pointerType === "touch" && this.maySwipe()) {
        if (!this.hold(id, () => { from = null; })) return;
        from = event;
        if (!move) setTimeout(() => { if (from === event) start(); }, Axum.Controls.SWIPE_MS);
      } else if (!begin(event)) return;
      pointer = event.pointerId;
      try { el.setPointerCapture(pointer); } catch { /* the pointer is already gone */ }
    });
    el.addEventListener("click", () => { if (refused) this.refused(); });   // and not on pointerdown: that can be a swipe
    el.addEventListener("pointermove", event => {
      if (event.pointerId !== pointer || !this.holds.has(id)) return;
      if (!from) return move?.(event);
      const x = Math.abs(event.clientX - from.clientX), y = Math.abs(event.clientY - from.clientY);
      if (Math.max(x, y) < Axum.Controls.SWIPE_PX) return;
      if (!move || x >= y) return this.release(id);
      if (start(from)) move(event);
    });
    el.addEventListener("pointerup", event => { if (event.pointerId === pointer && from && !move) start(); });   // a short tap
    for (const type of ["pointerup", "pointercancel", "lostpointercapture"]) {
      el.addEventListener(type, event => { if (event.pointerId === pointer) free(); });
    }
    /* Only for a key: a tap with a second finger moves the focus while the first one still holds. */
    el.addEventListener("blur", () => { if (pointer === null) free(); });
    el.addEventListener("keydown", event => { if (!event.metaKey && !event.ctrlKey && !event.altKey && key(event)) event.preventDefault(); });
    el.addEventListener("keyup", event => { if (pointer === null) free(); if (event.key === " ") event.preventDefault(); });
    for (const type of ["contextmenu", "dragstart"]) el.addEventListener(type, event => event.preventDefault());
  }

  /* Button: 1 when pressed, 0 when released. turn is the encoder that it belongs to. */
  button(el, n, o, turn) {
    const id = n + ":" + o;
    this.mark(el, n, o, turn);
    const press = () => {
      if (!this.hold(id, () => { this.pressed.delete(id); el.classList.remove("down"); this.emit(n, o, 0); })) return false;
      this.pressed.set(id, [n, o]);
      el.classList.add("down");
      this.emit(n, o, 1);
      return true;
    };
    this.bindHold(el, id, { begin: press });
  }

  /* Plus or minus of an encoder: one step, repeated while held. */
  stepper(el, n, o, direction) {
    const id = `${n}:${o}:${direction}`;
    const press = () => {
      let timer = 0;
      if (!this.hold(id, () => { clearTimeout(timer); el.classList.remove("down"); })) return false;
      const step = delay => { if (this.emit(n, o, direction) && this.holds.has(id)) timer = setTimeout(step, delay, 100); };
      el.classList.add("down");
      step(450);
      return true;
    };
    this.bindHold(el, id, { begin: press });
  }

  /* Fader or knob, 0-1023. Dragging is relative: a touch alone changes nothing.
     While someone holds it, an incoming value does not move it. If the console does not
     confirm a movement, for example because the user level forbids it, it goes back. */
  slider(el, n, o, { touch, cap = el, travel, paint, describe }) {
    const id = n + ":" + o;
    this.mark(cap, n, touch ?? o);
    let position, confirmed, held = false, settling = 0, newer = null, unconfirmed = false;
    let from = null, wanted = null, timer = 0, sentAt = 0;

    const show = value => {
      position = value;
      paint(value);
      el.classList.toggle("unknown", value === undefined);
      if (value === undefined) { el.removeAttribute("aria-valuenow"); el.setAttribute("aria-valuetext", Axum.t("unknown")); return; }
      el.setAttribute("aria-valuenow", value);
      el.setAttribute("aria-valuetext", describe(value));
    };
    const settle = () => {
      clearTimeout(settling); settling = 0;
      if (newer !== null) show(newer.value);
      newer = null;
    };
    const giveUp = () => {
      if (unconfirmed && confirmed !== undefined) { this.store.remember(n, o, confirmed); show(confirmed); }
      unconfirmed = false;
      settle();
    };
    this.store.watch(n, o, raw => {
      const value = Number.isFinite(raw) ? Math.max(0, Math.min(1023, Math.round(raw))) : undefined;
      confirmed = value; unconfirmed = false;
      if (held || settling) newer = { value }; else show(value);
    });

    const flush = () => {
      clearTimeout(timer); timer = 0;
      if (wanted === null) return;
      sentAt = performance.now();
      if (this.emit(n, o, wanted)) { this.store.remember(n, o, wanted); newer = null; }
      unconfirmed = true;
      wanted = null;
    };
    const moveTo = value => {
      value = Math.max(0, Math.min(1023, Math.round(value)));
      if (value === position) return;
      show(value);
      wanted = value;
      timer ||= setTimeout(flush, Math.max(0, sentAt + Axum.Controls.SEND_MS - performance.now()));
    };
    const grab = () => {
      if (settling) settle();
      if (position === undefined) return false;
      const ok = this.hold(id, () => {
        flush();
        held = false; from = null;
        el.classList.remove("held");
        if (touch) { this.pressed.delete(id); this.emit(n, touch, 0); }
        settling = setTimeout(() => {
          if (unconfirmed) settling = setTimeout(giveUp, Axum.Controls.CONFIRM_MS - Axum.Controls.SETTLE_MS); else settle();
        }, Axum.Controls.SETTLE_MS);
      });
      if (!ok) return false;
      held = true;
      el.classList.add("held");
      if (touch) { this.pressed.set(id, [n, touch]); this.emit(n, touch, 1); }
      return true;
    };

    this.bindHold(el, id, {
      begin: event => {
        if (!grab()) return false;
        from = { y: event.clientY, position, travel: travel() };
        return true;
      },
      move: event => moveTo(from.position + (from.y - event.clientY) / from.travel * 1023),
      /* No Home and End on purpose: one key must not close or fully open a fader at once. */
      key: event => {
        const step = { ArrowUp: 8, ArrowRight: 8, ArrowDown: -8, ArrowLeft: -8, PageUp: 64, PageDown: -64 }[event.key];
        if (!step || from) return Boolean(step);
        if (held || grab()) moveTo(position + step);
        return true;
      },
    });
  }
};
