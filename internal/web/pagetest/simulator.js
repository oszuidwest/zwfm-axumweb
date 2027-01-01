"use strict";
/* Simulated program and console, in the place of js/link.js for ?demo. Gives the page lists of messages as
   /ws does, and takes its single messages. All names are invented. Every control gets its own value back.
   ?demo&faders=8&monitors=0&meters=0 sets the number of panels, &unconfigured=2,5 leaves panels without functions,
   &top=10 puts +10 dB at the top of the faders instead of 0. */
Axum.WebSocketLink = class {
  constructor(url, handlers) {
    Axum.sim = this;
    this.handlers = handlers;
    this.open = false;
    this.rack = true;
    this.operating = false;
    this.busy = false;                         // another browser operates
    this.problem = "";
    this.held = new Set();
    this.queue = [];
    this.log = [];                             // messages received, for the test
    this.panels = [];
    this.labels = [];
    this.values = new Map();                   // "n:o" -> state of the console
    const query = new URLSearchParams(location.search), unconfigured = (query.get("unconfigured") || "").split(",").map(Number);
    const top = Number(query.get("top"));
    const add = (kind, usual, title, build) => {
      const count = Number(query.get(kind + "s") ?? usual);
      for (let i = 1; i <= count; i++) {
        const n = this.panels.length + 1;
        this.panels.push({ n, kind, title: title(i), configured: !unconfigured.includes(n), top });
        build.call(this, n, top);
      }
    };
    add("fader", 4, i => `Modules ${i * 4 - 3}-${i * 4}`, this.faderPanel);
    add("monitor", 1, i => "Monitor " + i, this.monitorPanel);
    add("meter", 1, i => "Meters " + i, this.meterPanel);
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
    if (this.operating && Date.now() - this.lastSensor >= 120000) this.stopOperating("idle");
  }

  send(msg) {
    if (!this.open) return false;
    this.log.push(msg);
    if (msg.t === "operate") {
      if (!msg.v) this.stopOperating();
      else {
        const refused = this.busy && !msg.takeover ? "busy" : "";
        if (!refused) { this.operating = true; this.busy = false; this.lastSensor = Date.now(); }
        setTimeout(() => this.push(refused ? this.notice(refused) : this.status()), 120);
      }
    } else if (msg.t === "sensor" && this.operating && this.rack) {
      this.lastSensor = Date.now();
      this.sensor(msg.n, msg.o, msg.v);
    }
    return true;
  }

  drop(ms) {
    this.open = false;
    this.operating = false;
    this.releaseHeld();
    this.handlers.onLost();
    setTimeout(() => this.connect(), ms);
  }
  rackLoss(ms) {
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
  sensor(n, o, v) {
    const key = n + ":" + o;
    if ((o >= 1036 && o < 1072) || (o >= 1108 && o < 1112)) { if (v) this.held.add(key); else this.held.delete(key); }   // buttons of a fader panel
    this.set(n, o, v);
  }

  faderPanel(n, top) {
    const { FBP } = Axum, label = (o, v) => { if (v) this.labels.push({ t: "label", n, o, v }); };
    const names = ["Host", "Guest A", "Guest B", "Newsdesk", "Player A", "Player B", "Carts", "Phone"];
    for (let s = 0; s < 4; s++) {
      const i = (n - 1) * 4 + s, mic = i < 4, pos = { 0: 815, 4: 681, 5: 815, 6: 581, 7: 511 }[i] ?? 0, db = Axum.positionToDb(pos, top);
      ["EQ", "Dyn", "Main", "Rec", "PFL", mic ? "Cough" : "Talk", "On", i > 3 && i < 7 ? "Start" : ""].forEach((v, k) => label(FBP.sw(s, k), v));
      ["Peak", "Sig", "Open", "Air", "PFL", "EQ", "Dyn", mic ? "" : "Rem"].forEach((v, k) => label(FBP.led(s, k), v));
      [3, 3, mic ? 2 : 1, 1].forEach((color, k) => { this.set(n, FBP.onColor(s, 4 + k), color); this.set(n, FBP.offColor(s, 4 + k), 0); });
      for (let k = 0; k < 8; k++) { this.set(n, FBP.sw(s, k), k === 2 || (k >= 6 && i === 4) ? 1 : 0); this.set(n, FBP.led(s, k), 0); }
      this.set(n, FBP.display(s, 0), names[i] ?? "Line " + (i - 7));
      this.set(n, FBP.display(s, 1), db === -Infinity ? "Off" : `${db.toFixed(1)}dB`);
      this.set(n, FBP.fader(s), pos);
    }
  }
  monitorPanel(n) {
    const { CRM } = Axum, label = (o, v) => { if (v) this.labels.push({ t: "label", n, o, v }); };
    const names = [1, 2, 3, 4, 5, 6, 7, 8].map(i => "Preset\n" + i).concat(["Red\n1", "Red\n2", "Red\n3", "Red\n4", "", "", "", ""], ["Dim", "Mute", "Mono", "Spk\nA", "Spk\nB", ""]);
    const inputs = ["Main", "Rec", "Aux", "PFL", "Codec\n1", "Codec\n2", "Off\nair", "DAB", "Net\n1", "Net\n2", "", "", "Dim", "Mute"];
    names.push(...inputs, ...inputs, "Talk\nA", "Talk\nB", "Talk\nC", "Talk\nD");
    names.forEach((v, i) => { label(CRM.sw(i + 1), v); this.set(n, CRM.sw(i + 1), [20, 23, 38].includes(i + 1) ? 1 : 0); });
    ["Speaker", "Phones", "Studio", "Guests"].forEach((v, i) => { label(CRM.pot(i + 1), v); this.set(n, CRM.pot(i + 1), [610, 480, 380, 520][i]); });
    this.set(n, CRM.ledBar, 0x0f);
  }
  meterPanel(n) {
    const { METER } = Axum;
    Object.entries({ 1027: "Main", 1028: "On air", 1032: "Rec", 1036: "Speaker", 1039: "Studio", 1040: "Main" }).forEach(([o, v]) => this.set(n, +o, v));
    for (let nr = 1; nr <= 8; nr++) this.set(n, METER.redlight(nr), 0);
    Object.entries({ endEnabled: 1, endHour: 23, endMinute: 0, endSecond: 0, countDown: 30, micTimer: 1 }).forEach(([name, v]) => this.set(n, METER[name], v));
  }

  levels() {
    if (!this.rack) return;
    const t = performance.now() / 1000, { FBP } = Axum;
    for (const { n, kind } of this.panels) {
      if (kind === "fader") for (let s = 0; s < 4; s++) this.set(n, FBP.led(s, 1), Math.sin(t * 5 + n + s) > 0 ? 1 : 0);
      if (kind !== "meter") continue;
      for (const o of [1024, 1025, 1029, 1030, 1034, 1035, 1037, 1038]) this.push({ t: "set", n, o, v: -15 + 15 * Math.sin(t * 2 + o) + Math.random() * 5 });
      for (const o of [1026, 1031]) this.push({ t: "set", n, o, v: 0.6 + 0.5 * Math.sin(t * 3) });
    }
  }
};
