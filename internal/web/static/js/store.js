"use strict";
// One receiver per object per message type. Labels and touch marks belong to the
// current drawing. Values can outlive it, but only as stale readings: when the
// console comes back or the panels are drawn again, every value is stale until
// the program sends it again. It does that in the same frame, after the status,
// for every value it knows.
Axum.store = () => {
  let bindings = {}, values = {}, stale;
  function expire() {
    stale = new Set(Object.keys(values));
  }
  function update({ t: type, n, o, v: value }) {
    const key = n + ":" + o;
    if (type === "set") {
      stale?.delete(key);
      values[key] = value;
    }
    bindings[type + key]?.(value);
  }
  function panel(n) {
    const key = o => n + ":" + o;
    return {
      // show gets the readings of one object, or of a list, whenever one changes.
      watch(objects, show) {
        const keys = [objects].flat().map(key);
        const draw = () => show(...keys.map(k => values[k]));
        for (const k of keys) bindings["set" + k] = draw;
        draw();
        return draw;
      },
      label(o, show) {
        bindings["label" + key(o)] = show;
        show();
      },
      remember: (o, v) => { values[key(o)] = v; },
      mark(el, ...objects) {
        let timer;
        const show = name => {
          el.dataset.by = name;
          clearTimeout(timer);
          timer = setTimeout(() => { delete el.dataset.by; }, 1000);
        };
        for (const o of objects) bindings["touch" + key(o)] = show;
      },
    };
  }
  return {
    panel, expire, update,
    reset() {
      bindings = {};
      expire();
    },
    refresh() {
      if (!stale) return;
      for (const key of stale) {
        delete values[key];
        bindings["set" + key]?.(undefined);
      }
      stale = null;
    },
  };
};
