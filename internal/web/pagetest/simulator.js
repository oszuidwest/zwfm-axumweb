"use strict";
/* Simulated program and console, in the place of js/link.js for ?demo. Gives the page lists of messages as
   /ws does, and takes its single messages. All names are invented. Every control gets its own value back.
   ?demo&faders=8&monitors=0&meters=0 sets the number of panels, &unconfigured=2,5 leaves panels without functions,
   &top=10 puts +10 dB at the top of the faders instead of 0. */

Axum.WebSocketLink = (url, handlers) => new Simulator(url, handlers);
class Simulator {
  constructor(_url, handlers) {
    Axum.sim = this;
    this.handlers = handlers;
    this.operating = false;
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
    this.handlers.onOpen();
    this.queue.unshift({ t: "panels", v: this.panels }, ...this.labels, this.status());
    setInterval(() => this.levels(), 50);
    setInterval(() => {
      if (this.operating && Date.now() - this.lastSensor >= 120000) {
        this.operating = false;
        this.push(this.status(), { t: "notice", v: "idle" });
      }
    }, 1000);
  }
  status() { return { t: "status", rack: true, operating: this.operating, busy: false, problem: "" }; }
  push(...messages) {
    this.queue.push(...messages);
    this.timer ||= setTimeout(() => {
      this.timer = 0;
      this.handlers.onBatch(this.queue.splice(0));
    }, 5);
  }
  send(msg) {
    this.log.push(msg);
    if (msg.t === "operate") {
      this.operating = msg.v;
      this.lastSensor = Date.now();
      setTimeout(() => this.push(this.status()), 120);
    } else if (msg.t === "sensor" && this.operating) {
      this.lastSensor = Date.now();
      this.set(msg.n, msg.o, msg.v);
    }
    return true;
  }

  /* ---- console ---- */
  set(n, o, v) {
    const key = n + ":" + o;
    if (this.values.get(key) === v) return;
    this.values.set(key, v);
    this.push({ t: "set", n, o, v });
  }

  faderPanel(n, top) {
    const label = (o, v) => { if (v) this.labels.push({ t: "label", n, o, v }); };
    const names = ["Host", "Guest A", "Guest B", "Newsdesk", "Player A", "Player B", "Carts", "Phone"];
    for (let s = 0; s < 4; s++) {
      const i = (n - 1) * 4 + s, mic = i < 4, pos = { 0: 815, 4: 681, 5: 815, 6: 581, 7: 511 }[i] ?? 0, db = Axum.positionToDb(pos, top);
      ["EQ", "Dyn", "Main", "Rec", "PFL", mic ? "Cough" : "Talk", "On", i > 3 && i < 7 ? "Start" : ""].forEach((v, k) => label(1040 + 4 * k + s, v));
      ["Peak", "Sig", "Open", "Air", "PFL", "EQ", "Dyn", mic ? "" : "Rem"].forEach((v, k) => label(1072 + 4 * k + s, v));
      [3, 3, mic ? 2 : 1, 1].forEach((color, k) => { this.set(n, 1112 + 4 * k + s, color); this.set(n, 1128 + 4 * k + s, 0); });
      for (let k = 0; k < 8; k++) { this.set(n, 1040 + 4 * k + s, k === 2 || (k >= 6 && i === 4) ? 1 : 0); this.set(n, 1072 + 4 * k + s, 0); }
      this.set(n, 1024 + s, names[i] ?? "Line " + (i - 7));
      this.set(n, 1028 + s, db === -Infinity ? "Off" : `${db.toFixed(1)}dB`);
      this.set(n, 1104 + s, pos);
    }
  }
  monitorPanel(n) {
    const label = (o, v) => { if (v) this.labels.push({ t: "label", n, o, v }); };
    const names = [1, 2, 3, 4, 5, 6, 7, 8].map(i => "Preset\n" + i).concat(["Red\n1", "Red\n2", "Red\n3", "Red\n4", "", "", "", ""], ["Dim", "Mute", "Mono", "Spk\nA", "Spk\nB", ""]);
    const inputs = ["Main", "Rec", "Aux", "PFL", "Codec\n1", "Codec\n2", "Off\nair", "DAB", "Net\n1", "Net\n2", "", "", "Dim", "Mute"];
    names.push(...inputs, ...inputs, "Talk\nA", "Talk\nB", "Talk\nC", "Talk\nD");
    names.forEach((v, i) => { label(1024 + i, v); this.set(n, 1024 + i, [20, 23, 38].includes(i + 1) ? 1 : 0); });
    ["Speaker", "Phones", "Studio", "Guests"].forEach((v, i) => { label(1081 + i, v); this.set(n, 1081 + i, [610, 480, 380, 520][i]); });
    this.set(n, 1080, 0x0f);
  }
  meterPanel(n) {
    Object.entries({ 1027: "Main", 1028: "On air", 1032: "Rec", 1036: "Speaker", 1039: "Studio", 1040: "Main" }).forEach(([o, v]) => this.set(n, +o, v));
    for (let nr = 1; nr <= 8; nr++) this.set(n, 1040 + nr, 0);
    Object.entries({ 1050: 1, 1051: 23, 1052: 0, 1053: 0, 1054: 30, 1094: 1 }).forEach(([o, v]) => this.set(n, +o, v));
  }

  levels() {
    const t = performance.now() / 1000;
    for (const { n, kind } of this.panels) {
      if (kind === "fader") for (let s = 0; s < 4; s++) this.set(n, 1076 + s, Math.sin(t * 5 + n + s) > 0 ? 1 : 0);
      if (kind !== "meter") continue;
      for (const o of [1024, 1025, 1029, 1030, 1034, 1035, 1037, 1038]) this.push({ t: "set", n, o, v: -15 + 15 * Math.sin(t * 2 + o) + Math.random() * 5 });
      for (const o of [1026, 1031]) this.push({ t: "set", n, o, v: 0.6 + 0.5 * Math.sin(t * 3) });
    }
  }
}
