"use strict";
/* Last value and fixed text per object. When the console is lost all values expire.
   Once it is back, whatever was not sent again is dropped: better unknown than old. */
Axum.Store = class {
  constructor() {
    this.values = new Map();
    this.labels = new Map();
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
      this.notify(this.valueSubs, key, undefined);
    }
  }

  set(n, o, v) {
    const key = this.key(n, o);
    this.fresh?.add(key);
    this.values.set(key, v);
    this.notify(this.valueSubs, key, v);
  }
  /* Remember our own operation without waking the listeners. */
  remember(n, o, v) { this.values.set(this.key(n, o), v); }
  setLabel(n, o, text) {
    const key = this.key(n, o);
    this.labels.set(key, text);
    this.notify(this.labelSubs, key, text);
  }

  notify(subs, key, v) { subs.get(key)?.forEach(fn => fn(v)); }
  watch(n, o, fn) { this.subscribe(this.valueSubs, this.values, n, o, fn); }
  watchLabel(n, o, fn) { this.subscribe(this.labelSubs, this.labels, n, o, fn); }
  subscribe(subs, current, n, o, fn) {
    const key = this.key(n, o);
    if (!subs.has(key)) subs.set(key, []);
    subs.get(key).push(fn);
    fn(current.get(key));
  }
  /* New list of panels: the panels are built again and subscribe again. */
  clearPanels() { this.valueSubs.clear(); this.labelSubs.clear(); this.labels.clear(); }
};
