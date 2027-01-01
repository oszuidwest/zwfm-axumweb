"use strict";
/* Last value per object. When the console is lost all values expire.
   Once it is back, whatever was not sent again is dropped: better unknown than old. */
Axum.Store = class {
  constructor() {
    this.values = new Map();
    this.valueSubs = new Map();
    this.labelSubs = new Map();
    this.fresh = null;                       // keys that came in again after expiring
  }
  key(n, o) { return n + ":" + o; }

  expire() { this.fresh = new Set(); }
  dropExpired() {
    if (!this.fresh) return;
    const fresh = this.fresh;
    this.fresh = null;
    for (const key of [...this.values.keys()]) {
      if (fresh.has(key)) continue;
      this.values.delete(key);
      this.valueSubs.get(key)?.(undefined);
    }
  }

  set(n, o, v) {
    const key = this.key(n, o);
    this.fresh?.add(key);
    this.values.set(key, v);
    this.valueSubs.get(key)?.(v);
  }
  /* Remember our own operation without waking the listeners. */
  remember(n, o, v) { this.values.set(this.key(n, o), v); }
  watch(n, o, fn) {
    const key = this.key(n, o);
    this.valueSubs.set(key, fn);
    fn(this.values.get(key));
  }

  /* Each object has one control. Fixed labels arrive after the panels are built. */
  watchLabel(n, o, fn) {
    this.labelSubs.set(this.key(n, o), fn);
    fn(undefined);
  }
  setLabel(n, o, text) { this.labelSubs.get(this.key(n, o))?.(text); }
  clearPanels() { this.valueSubs.clear(); this.labelSubs.clear(); }
};
