"use strict";
/* There is only one connection. Forget a failed socket before releasing controls.
   A late message must never make that connection live again. */
Axum.WebSocketLink = (url, { onOpen, onLost, onBatch }) => {
  let socket, watchdog, tries = 0;
  function lose() {
    if (!socket) return;
    clearInterval(watchdog);
    const old = socket;
    socket = null;
    old.close();
    onLost();
    setTimeout(connect, Math.min(5000, 500 * 2 ** tries++));
  }
  function connect() {
    const ws = new WebSocket(url);
    socket = ws;
    let heard = Date.now();
    ws.onopen = () => { if (socket === ws) onOpen(); };
    ws.onmessage = ({ data }) => {
      if (socket !== ws) return;
      heard = Date.now();
      let batch;
      try { batch = JSON.parse(data); } catch { /* reported below */ }
      if (!Array.isArray(batch)) return console.warn("Unreadable frame", data);
      tries = 0;
      onBatch(batch);
    };
    ws.onclose = ({ code }) => {
      if (code === 4401) location.replace("/login");
      else if (socket === ws) lose();
    };
    // "alive" every two seconds, even when the desk is silent.
    watchdog = setInterval(() => { if (Date.now() - heard > 5000) lose(); }, 1000);
  }
  window.addEventListener("offline", lose);
  return {
    start: connect,
    send(msg) {
      if (socket?.readyState !== WebSocket.OPEN) return false;
      if (socket.bufferedAmount > 2048) { lose(); return false; }
      socket.send(JSON.stringify(msg));
      return true;
    },
  };
};
