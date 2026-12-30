"use strict";
/* Simulated program and console, only for ?demo. Speaks the same format as /ws: lists of messages
   to the page, single messages back. Password: demo. All names are invented.
   ?demo&faders=8&monitors=0&meters=0 sets the number of panels, &unconfigured=2,5 leaves panels without functions,
   &top=10 puts +10 dB at the top of the faders instead of 0. */
Axum.Simulator = class {
  static IDLE_MS = 120000;

  constructor(handlers, { faders, monitors, meters, unconfigured = [], top = 0 }) {
    this.handlers = handlers;
    this.top = top;
    this.open = false;
    this.rack = true;
    this.operating = false;
    this.busy = false;                         // another browser operates
    this.problem = "";
    this.held = new Set();
    this.queue = [];
    this.log = [];                             // messages received, for the test
    this.panels = [];
    const add = (kind, count, title) => { for (let i = 1; i <= count; i++) this.panels.push({ n: this.panels.length + 1, kind, title: title(i), configured: !unconfigured.includes(this.panels.length + 1), top }); };
    add("fader", faders, i => `Modules ${i * 4 - 3}-${i * 4}`);
    add("monitor", monitors, i => monitors > 1 ? `Monitor ${i}` : "Monitor");
    add("meter", meters, i => meters > 1 ? `Meters ${i}` : "Meters");
    this.faders = faders;
    this.monitors = this.panels.filter(p => p.kind === "monitor").map(p => ({ n: p.n, bar: 4 }));
    this.meterPanels = this.panels.filter(p => p.kind === "meter").map(p => p.n);
    this.values = new Map();                   // "n:o" -> state of the console
    this.labels = [];
    this.build();
  }

  /* ---- program ---- */
  start() {
    setTimeout(() => this.connect(), 250);
    setInterval(() => this.levels(), 50);
    setInterval(() => this.idle(), 1000);
    setInterval(() => this.push({ t: "alive" }), 2000);
  }
  connect() {
    this.open = true;
    this.operating = false;
    this.handlers.onOpen();
    this.queue = [];
    this.push({ t: "panels", v: this.panels }, ...this.labels, this.status(), ...this.everything());
  }
  everything() {
    return [...this.values].map(([key, v]) => { const [n, o] = key.split(":").map(Number); return { t: "set", n, o, v }; });
  }
  status() { return { t: "status", rack: this.rack, operating: this.operating, busy: this.busy, problem: this.problem }; }
  push(...messages) {
    if (!this.open) return;
    this.queue.push(...messages);
    this.timer ||= setTimeout(() => {
      this.timer = 0;
      const batch = JSON.parse(JSON.stringify(this.queue));
      this.queue = [];
      if (this.open && batch.length) this.handlers.onBatch(batch);
    }, 5);
  }
  releaseHeld() {
    for (const key of [...this.held]) { const [n, o] = key.split(":").map(Number); this.sensor(n, o, 0); }
  }
  notice(code) { return { t: "notice", v: code }; }
  stopOperating(code) {
    const was = this.operating;
    this.operating = false;
    this.releaseHeld();
    this.push(this.status());
    if (was && code) this.push(this.notice(code));
  }
  takenOver() { this.busy = true; this.stopOperating("taken-over"); }
  idle() {
    if (this.held.size) this.lastSensor = Date.now();   // a pressed button counts as operating
    if (this.operating && Date.now() - this.lastSensor >= Axum.Simulator.IDLE_MS) this.stopOperating("idle");
  }

  send(msg) {
    if (!this.open) return false;
    this.log.push(msg);
    if (msg.t === "operate") {
      if (!msg.v) this.stopOperating();
      else {
        const refused = msg.password !== "demo" ? "wrong-password" : this.busy && !msg.takeover ? "busy" : "";
        if (!refused) { this.operating = true; this.busy = false; this.lastSensor = Date.now(); }
        setTimeout(() => this.push(refused ? this.notice(refused) : this.status()), 120);
      }
    } else if (msg.t === "sensor" && this.operating && this.rack) {
      this.lastSensor = Date.now();
      if (!(msg.v === 1 && this.held.has(msg.n + ":" + msg.o))) this.sensor(msg.n, msg.o, msg.v);   // a repeat is only a sign of life
    }
    return true;
  }

  drop(ms = 5000) {
    if (!this.open) return;
    this.open = false;
    this.operating = false;
    this.releaseHeld();
    this.handlers.onLost();
    setTimeout(() => this.connect(), ms);
  }
  rackLoss(ms = 5000) {
    this.rack = false;
    this.operating = false;
    this.releaseHeld();
    this.problem = "no-connection";
    this.push(this.status());
    setTimeout(() => { this.rack = true; this.problem = ""; this.push(this.status(), ...this.everything()); }, ms);
  }

  /* ---- console ---- */
  set(n, o, v) {
    const key = n + ":" + o;
    if (this.values.get(key) === v) return;
    this.values.set(key, v);
    if (this.rack) this.push({ t: "set", n, o, v });
  }

  build() {
    const { FBP, CRM, METER } = Axum;
    const label = (n, o, v) => this.labels.push({ t: "label", n, o, v });
    const sources = [["Host", "mic"], ["Guest A", "mic"], ["Guest B", "mic"], ["Newsdesk", "mic"], ["Player A", "play"], ["Player B", "play"], ["Carts", "play"], ["Phone", "line"]];
    while (sources.length < this.faders * 4) sources.push([`Line ${sources.length - 7}`, "line"]);
    this.modules = sources.slice(0, this.faders * 4).map(([name, kind], i) => ({ n: (i >> 2) + 1, s: i % 4, name, kind, pos: 0, gain: 0, on: 0, start: 0, cough: 0, holdUntil: 0 }));
    for (const m of this.modules) {
      const { n, s } = m, mic = m.kind === "mic";
      ["EQ", "Dyn", "Main", "Rec", "PFL", mic ? "Cough" : "Talk", "On", m.kind === "play" ? "Start" : ""].forEach((v, k) => { if (v) label(n, FBP.sw(s, k), v); });
      ["Peak", "Sig", "Open", "Air", "PFL", "EQ", "Dyn", mic ? "" : "Rem"].forEach((v, k) => { if (v) label(n, FBP.led(s, k), v); });
      [3, 3, 2, 1].forEach((color, k) => { this.set(n, FBP.onColor(s, 4 + k), color); this.set(n, FBP.offColor(s, 4 + k), 0); });
      if (!mic) this.set(n, FBP.onColor(s, 6), 1);
      for (let k = 0; k < 8; k++) { this.set(n, FBP.sw(s, k), k === 2 ? 1 : 0); this.set(n, FBP.led(s, k), 0); }
      this.set(n, FBP.display(s, 0), m.name);
    }
    for (const [i, db, on] of [[0, 0, 0], [4, -4, 1], [5, 0, 0], [6, -8, 1], [7, -12, 0]]) if (this.modules[i]) Object.assign(this.modules[i], { pos: Axum.dbToPosition(db, 10), on });
    if (this.modules[4]) this.modules[4].start = 1;
    for (const m of this.modules) this.module(m);

    const names = [1, 2, 3, 4, 5, 6, 7, 8].map(i => "Preset\n" + i).concat(["Red\n1", "Red\n2", "Red\n3", "Red\n4", "", "", "", ""], ["Dim", "Mute", "Mono", "Spk\nA", "Spk\nB", ""]);
    const inputs = ["Main", "Rec", "Aux", "PFL", "Codec\n1", "Codec\n2", "Off\nair", "DAB", "Net\n1", "Net\n2", "", ""];
    names.push(...inputs, "Dim", "Mute", ...inputs, "Dim", "Mute", "Talk\nA", "Talk\nB", "Talk\nC", "Talk\nD");
    for (const { n } of this.monitors) {
      names.forEach((v, i) => { if (v) label(n, CRM.sw(i + 1), v); this.set(n, CRM.sw(i + 1), [20, 23, 38].includes(i + 1) ? 1 : 0); });
      ["Speaker", "Phones", "Studio", "Guests"].forEach((v, i) => { label(n, CRM.pot(i + 1), v); this.set(n, CRM.pot(i + 1), [610, 480, 380, 520][i]); });
      this.set(n, CRM.ledBar, 0x0f);
    }
    for (const n of this.meterPanels) {
      ["1027:Main", "1028:On air", "1032:Rec", "1036:Speaker", "1039:Studio", "1040:Main"].forEach(text => this.set(n, +text.slice(0, 4), text.slice(5)));
      for (let nr = 1; nr <= 8; nr++) this.set(n, METER.redlight(nr), 0);
      this.set(n, METER.endEnabled, 1);
      [(new Date().getHours() + 1) % 24, 0, 0].forEach((v, i) => this.set(n, METER.endHour + i, v));
    }
    this.air();
  }

  module(m) {
    const { FBP } = Axum, { n, s } = m;
    const open = m.on && m.pos > 25;
    this.set(n, FBP.fader(s), m.pos);
    this.set(n, FBP.sw(s, 6), m.on);
    this.set(n, FBP.sw(s, 7), m.start);
    this.set(n, FBP.led(s, 2), m.kind === "mic" && open ? 1 : 0);
    this.set(n, FBP.led(s, 3), m.kind === "mic" && open ? 1 : 0);
    this.set(n, FBP.led(s, 7), m.start);
    const db = Axum.positionToDb(m.pos, this.top);
    this.set(n, FBP.display(s, 1), Date.now() < m.holdUntil ? `Gain ${m.gain > 0 ? "+" : ""}${m.gain}` : db === -Infinity ? "Off" : `${db.toFixed(1)}dB`);
  }
  air() {
    const { METER, CRM } = Axum;
    const live = this.modules.some(m => m.kind === "mic" && m.on && m.pos > 25) ? 1 : 0;
    for (const { n } of this.monitors) this.set(n, CRM.sw(9), live);
    for (const n of this.meterPanels) { this.set(n, METER.redlight(1), live); this.set(n, METER.micTimer, live); }
  }

  sensor(n, o, v) {
    const { FBP, CRM } = Axum, key = n + ":" + o;
    const monitor = this.monitors.find(m => m.n === n);
    const isSwitch = monitor ? o < 1078 || o === 1079 : (o >= 1036 && o < 1072) || (o >= 1108 && o < 1112);
    if (isSwitch) { if (v) this.held.add(key); else this.held.delete(key); }
    if (monitor) return this.monitor(monitor, o, v);
    const m = this.modules[(n - 1) * 4 + o % 4], k = (o - 1040) >> 2;
    if (!m || n > this.faders) return;
    if (o >= 1104 && o < 1108) { m.pos = v; }
    else if (o >= 1032 && o < 1036) { m.gain = Math.max(-20, Math.min(20, m.gain + v)); m.holdUntil = Date.now() + 1500; setTimeout(() => this.module(m), 1600); }
    else if (o >= 1036 && o < 1040 && v) { m.gain = 0; m.holdUntil = Date.now() + 1500; setTimeout(() => this.module(m), 1600); }
    else if (k === 6 && v) m.on ^= 1;
    else if (k === 7 && v && m.kind === "play") m.start ^= 1;
    else if (k === 5 || (k === 7 && m.kind !== "play")) { this.set(n, o, v); if (k === 5) m.cough = v; }   // as long as it is pressed
    else if (k >= 0 && k < 5 && v) {
      const next = this.values.get(key) ? 0 : 1;
      this.set(n, o, next);
      const led = { 0: 5, 1: 6, 4: 4 }[k];
      if (led) this.set(n, FBP.led(m.s, led), next);
    }
    this.module(m);
    this.air();
  }
  monitor(monitor, o, v) {
    const { CRM } = Axum, { n } = monitor, nr = o - 1023;
    if (o >= 1081 && o <= 1084) return this.set(n, o, v);
    if (o === 1078) { monitor.bar = Math.max(0, Math.min(7, monitor.bar + Math.sign(v))); return this.set(n, CRM.ledBar, (1 << monitor.bar) - 1); }
    if (o === 1079) { if (v) { monitor.bar = 4; this.set(n, CRM.ledBar, 0x0f); } return; }
    if (nr >= 51) return this.set(n, o, v);
    if (!v) return;
    for (const [a, b] of [[1, 8], [20, 21], [23, 34], [37, 48]]) {
      if (nr >= a && nr <= b) { for (let i = a; i <= b; i++) this.set(n, CRM.sw(i), i === nr ? 1 : 0); return; }
    }
    this.set(n, o, this.values.get(n + ":" + o) ? 0 : 1);
  }

  levels() {
    if (!this.open || !this.rack) return;
    const t = performance.now() / 1000, { FBP } = Axum;
    let sum = 0;
    for (const m of this.modules) {
      let level = m.kind === "mic" ? (Math.sin(t * 2.3) > -0.4 ? -32 + 6 * Math.sin(t * 13) + Math.random() * 5 : -60)
        : m.start ? -28 + ((t % 0.53) < 0.1 ? 5 : 0) + Math.random() * 4 : -80;
      if (m.cough) level = -80;
      level += m.gain;
      this.set(m.n, FBP.led(m.s, 1), level > -50 ? 1 : 0);
      this.set(m.n, FBP.led(m.s, 0), level > -16 ? 1 : 0);
      if (m.on && m.pos > 25) sum += 10 ** ((level + Axum.positionToDb(m.pos, 10)) / 10);
    }
    const db = sum ? 10 * Math.log10(sum) : -70;
    const wobble = () => Math.round((Math.max(-50, Math.min(5, db + Math.random() * 1.5))) * 10) / 10;
    const pan = Math.random() < 0.15;
    for (const n of this.meterPanels) {
      for (const o of [1024, 1025, 1029, 1030, 1034, 1035, 1037, 1038]) this.push({ t: "set", n, o, v: o < 1034 ? wobble() : Math.max(-50, wobble() - 6) });
      if (pan) for (const o of [1026, 1031]) this.push({ t: "set", n, o, v: Math.round((0.35 + Math.random() * 0.5) * 100) / 100 });
    }
  }

  /* Play a broadcast: someone else moves faders and presses buttons. */
  async show() {
    if (this.showing || this.modules.length < 8) { this.showing = false; return; }
    this.showing = true;
    const wait = ms => new Promise(done => setTimeout(done, ms));
    const [mic, , , , pc, , jingle] = this.modules;
    const update = m => { this.module(m); this.air(); };
    const fade = async (m, db, ms) => {
      const from = m.pos, to = db === null ? 0 : Axum.dbToPosition(db, 10), steps = Math.round(ms / 50);
      for (let i = 1; i <= steps && this.showing; i++) { m.pos = Math.round(from + (to - from) * i / steps); update(m); await wait(50); }
    };
    while (this.showing) {
      mic.on = 1; update(mic);
      await Promise.all([fade(mic, 0, 700), fade(pc, -20, 1300)]);
      await wait(4500);
      await fade(mic, null, 600);
      mic.on = 0; jingle.start = 1; update(mic); update(jingle);
      await wait(2500);
      jingle.start = 0; update(jingle);
      await fade(pc, 0, 900);
      await wait(4500);
    }
  }
};
