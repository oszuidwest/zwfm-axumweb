"use strict";
/* Connection to the program that talks to the console. The simulator has the same shape:
   start(), send(msg) and the callbacks onOpen, onBatch(messages) and onLost. onLogin is called
   when the program says that nobody is logged in.
   What cannot be sent at once is dropped. There is no queue on purpose. */
Axum.WebSocketLink = class {
  static CHECK_MS = 1000;
  static SILENCE_MS = 5000;      // the program sends "alive" every 2 seconds
  static MAX_BUFFER = 2048;      // a full buffer would make operations arrive late
  static LOGIN = 4401;           // the program closes with this code

  constructor(url, handlers) {
    this.url = url;
    this.handlers = handlers;
    this.ws = null;
    this.tries = 0;
  }
  start() {
    window.addEventListener("offline", () => { if (this.ws) this.lose(); });
    this.connect();
  }

  connect() {
    const ws = this.ws = new WebSocket(this.url);
    let heard = Date.now();
    ws.onopen = () => { if (ws === this.ws) this.handlers.onOpen(); };
    ws.onmessage = event => {
      if (ws !== this.ws) return;
      heard = Date.now();
      let batch;
      try { batch = JSON.parse(event.data); } catch { batch = null; }
      if (!Array.isArray(batch)) { console.warn("Unreadable frame", event.data); return; }
      this.tries = 0;
      this.handlers.onBatch(batch);
    };
    ws.onclose = event => {
      if (ws !== this.ws) return;
      if (event.code === Axum.WebSocketLink.LOGIN) this.handlers.onLogin(); else this.lose();
    };
    this.watchdog = setInterval(() => { if (Date.now() - heard > Axum.WebSocketLink.SILENCE_MS) this.lose(); }, Axum.WebSocketLink.CHECK_MS);
  }

  lose() {
    clearInterval(this.watchdog);
    const ws = this.ws;
    this.ws = null;
    ws.close();
    this.handlers.onLost();
    setTimeout(() => this.connect(), Math.min(5000, 500 * 2 ** this.tries++));
  }

  send(msg) {
    if (this.ws?.readyState !== WebSocket.OPEN) return false;
    if (this.ws.bufferedAmount > Axum.WebSocketLink.MAX_BUFFER) { this.lose(); return false; }
    this.ws.send(JSON.stringify(msg));
    return true;
  }
};
