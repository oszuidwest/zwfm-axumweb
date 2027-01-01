"use strict";
{
  const { el, t } = Axum;
  const $ = id => document.getElementById(id);
  const main = $("panels").parentElement;
  const IDLE_MS = 120000;                      // the program ends operating after 2 minutes without use
  const WARN_MS = 30000;

  const store = new Axum.Store();
  const state = {
    open: false,                               // connected to the program
    rack: false, busy: false, problem: "",
    granted: false,                            // the program says this browser operates
    asked: false,                              // the user wants to operate
    waiting: false,                            // request under way
    lostAt: null, lastSensor: 0,
    role: "",                                  // of the user
    operator: undefined,                       // who operates, from the list of people
  };
  let panels = [];

  const live = () => state.open && state.rack;
  const operating = () => live() && state.granted && state.asked;

  const controls = new Axum.Controls({
    store,
    mayOperate: operating,
    maySwipe: () => visualViewport.scale > 1 || main.scrollWidth > main.clientWidth || main.scrollHeight > main.clientHeight,
    emit(n, o, v) {
      if (!operating() || !link.send({ t: "sensor", n, o, v })) return false;
      state.lastSensor = Date.now();
      return true;
    },
    refused() {
      notice(!state.open ? t("refusedOffline")
        : !state.rack ? t("refusedConsole")
        : state.role === "watch" ? t("notice.no-right")
        : t("refusedView"), 3000);
    },
  });

  /* ---------- Messages from the program ---------- */
  const time = date => date.toLocaleTimeString(Axum.language, { hour: "2-digit", minute: "2-digit", second: "2-digit", hourCycle: "h23" });

  const handlers = {
    onOpen() { state.open = true; render(); },
    onBatch(batch) {
      /* The console is back: only what comes with or after this frame counts as current. */
      if (!state.rack && batch.some(msg => msg.t === "status" && msg.rack)) store.expire();
      for (const msg of batch) {
        if (msg.t === "set") store.set(msg.n, msg.o, msg.v);
        else if (msg.t === "status") onStatus(msg);
        else if (msg.t === "notice") onNotice(msg.v);
        else if (msg.t === "touch") controls.touch(msg.n, msg.o, msg.v);
        else if (msg.t === "people") onPeople(msg.v);
        else if (msg.t === "me") onMe(msg);
        else if (msg.t === "panels") onPanels(msg.v);
        else if (msg.t === "label") store.setLabel(msg.n, msg.o, msg.v);
      }
      if (live()) store.dropExpired();
      render();
    },
    onLost() {
      if (state.open || !state.lostAt) state.lostAt = new Date();
      endOperating(operating() ? t("endedOffline") : "");
      Object.assign(state, { open: false, rack: false, busy: false, problem: "" });
      onPeople([]);
      store.expire();
      closeDialog();
      render();
    },
  };

  function onStatus(msg) {
    const was = operating(), hadRack = state.rack;
    if (msg.rack && !hadRack) state.lostAt = null;
    if (!msg.rack && hadRack) { state.lostAt = new Date(); store.expire(); }
    Object.assign(state, { rack: Boolean(msg.rack), busy: Boolean(msg.busy), granted: Boolean(msg.operating), problem: msg.problem ? t("problem." + msg.problem) : "" });
    /* Why it ended comes as a notice, before or after this status. */
    if (was && !operating()) endOperating(t(msg.rack ? "endedOther" : "endedConsole"));
    if (state.waiting && state.granted) { state.waiting = false; state.lastSensor = Date.now(); notice(""); closeDialog(); }
    /* The program thinks we operate but this page does not: hand back, so others are not kept waiting. */
    if (msg.operating && !state.asked) link.send({ t: "operate", v: false });
    updateDialog();
  }

  /* Why operating was refused or has ended. */
  const REFUSALS = new Set(["busy", "no-console"]);
  function onNotice(code) {
    const text = code === "busy" ? "" : named("notice." + code);   // the dialog already says who operates
    if (state.waiting) answer(text);
    else if (["idle", "taken-over", "changed", "no-right"].includes(code)) endOperating(text);
    else if (!REFUSALS.has(code) && operating()) endOperating(t("endedOther"));   // a refusal here answers a cancelled request
  }

  /* Who has this page open, and which of them operates. */
  function onPeople(list) {
    state.operator = list.find(p => p.operating);
    if (list.length) $("people").hidden = false;
    /* Alone: nothing to see, but the button keeps its place. Otherwise the panels would move under the hand of
       whoever operates when somebody else comes or goes. */
    if (list.length < 2) $("people").open = false;
    $("people-count").textContent = t("people", { count: list.length });
    $("people-count").parentElement.dataset.short = list.length;   // on a phone
    $("people-list").replaceChildren(...list.map(p => {
      const line = el("li", p.operating ? "operated" : "");
      el("i", "", line).ariaHidden = "true";
      el("span", "", line, p.name).translate = false;
      el("small", "", line, [p.you && t("you"), p.operating && t("operates")].filter(Boolean).join(", ") || t("watches"));
      return line;
    }));
    updateDialog();
  }
  /* A text about who operates. "Another browser" can also be your own. */
  const named = key => t(key, { name: state.operator && !state.operator.you ? state.operator.name : t("otherBrowser") });

  /* Who is looking, before the first panels and again whenever a name, the role or the colour changes. */
  function onMe(me) {
    state.role = me.role;
    $("me").hidden = false;
    const summary = $("me").querySelector("summary"), words = me.name.split(" ");
    summary.textContent = me.name;
    summary.dataset.short = words[0].charAt(0) + (words.length > 1 ? words.at(-1).charAt(0) : "");
    $("to-manage").hidden = me.role !== "manage";
    if (me.role !== "manage") new BroadcastChannel("axumweb").postMessage("no manager");   // closes a management page in another tab
    $("logout").hidden = me.demo;
    $("title").textContent = me.station || "Axum";
    document.documentElement.style.setProperty("--brand", me.color);   // only next to the name of the station
  }

  /* It can arrive later with other panels, even of another console. Numbers may then
     mean something else, so all values expire. */
  function onPanels(list) {
    closeDialog();
    controls.releaseAll();
    controls.marks.clear();
    if (!store.fresh) store.expire();
    store.clearPanels();
    panels = list.filter(p => Axum.builders[p.kind]);
    Axum.meters.reset();
    let strips = 1;
    $("panels").replaceChildren(...panels.map(p => {
      const root = p.configured === false ? Axum.emptyPanel(p) : Axum.builders[p.kind](p, { store, controls }, strips);
      if (p.kind === "fader") strips += 4;
      return root;
    }));
    requestAnimationFrame(layout);             // after the other messages: they can change the height of the bar
  }

  /* ---------- Size of the panels ---------- */
  /* Panels are 1024 high and scale as a whole. The whole console is on the page: if it would get too small
     to operate, the page scrolls. Sideways if possible, and on a very low screen also down. */
  const WIDTH = { fader: 392, monitor: 246, meter: 246 }, HEIGHT = 1024, GAP = 2, EDGE = 8;
  const SMALL = 0.6;

  function layout() {
    const width = panels.reduce((sum, p) => sum + WIDTH[p.kind], 0);
    const byWidth = (main.clientWidth - 2 * EDGE - GAP * (panels.length - 1)) / width;
    const byHeight = (main.clientHeight - 2 * EDGE) / HEIGHT;
    $("panels").style.setProperty("--scale", Math.max(SMALL, byWidth < SMALL ? byHeight : Math.min(byWidth, byHeight)).toFixed(4));
  }
  new ResizeObserver(layout).observe(main);    // the window, another row in the bar or a scrollbar

  /* ---------- Operating on and off ---------- */
  const dialog = $("ask");

  function endOperating(reason) {
    controls.releaseAll();
    state.granted = state.asked = state.waiting = false;
    if (reason) notice(reason);
  }
  $("mode").onclick = () => {
    if (!live()) return;
    if (operating()) {
      endOperating("");                        // release everything first, then hand back
      link.send({ t: "operate", v: false });
      render();
      return;
    }
    notice("");
    answer("");
    dialog.showModal();                        // with the focus on Cancel
  };
  $("ask-form").onsubmit = event => {
    event.preventDefault();
    if (state.waiting) return;
    $("ask-error").textContent = "";
    state.asked = state.waiting = true;
    if (!link.send({ t: "operate", v: true, takeover: state.busy })) return answer(t("askOffline"));
    clearTimeout(answer.timer);
    answer.timer = setTimeout(() => { if (state.waiting) { link.send({ t: "operate", v: false }); answer(t("askSilent")); } }, 5000);
    updateDialog();
  };
  $("ask-cancel").onclick = () => closeDialog();
  dialog.addEventListener("close", () => {
    /* Cancelled while the request was under way: hand back at once. */
    if (state.waiting) { state.waiting = state.asked = false; link.send({ t: "operate", v: false }); }
    render();
  });
  function closeDialog() { if (dialog.open) dialog.close(); }
  function answer(text) {
    $("ask-error").textContent = text;
    state.asked = state.waiting = false;
    updateDialog();
  }
  function updateDialog() {
    if (dialog.open && state.busy && $("ask-busy").hidden) $("ask-cancel").focus();   // a key that is held must not take over
    $("ask-busy").hidden = !state.busy;
    write($("ask-busy"), named("askBusy"));
    $("ask-ok").setAttribute("aria-describedby", state.busy ? "ask-busy" : "");
    $("ask-ok").textContent = state.waiting ? t("askWaiting") : t(state.busy ? "askTakeover" : "askOk");
    $("ask-ok").disabled = !live();
  }

  /* ---------- Status bar ---------- */
  function notice(text, ms) {
    clearTimeout(notice.timer);
    $("notice-text").textContent = text;
    $("notice").hidden = !text;
    if (ms) notice.timer = setTimeout(() => notice(""), ms);
  }
  $("notice-close").onclick = () => notice("");

  const write = (node, text) => { if (node.textContent !== text) node.textContent = text; };
  function render() {
    const on = operating();
    const conn = live() ? "ok" : state.lostAt || panels.length ? "lost" : "connecting";
    document.body.dataset.conn = conn;
    document.body.dataset.mode = on ? "operate" : "view";
    if (controls.pressed.size) state.lastSensor = Date.now();
    const left = Math.ceil((IDLE_MS - (Date.now() - state.lastSensor)) / 1000);
    const since = state.lostAt ? time(state.lostAt) : "";
    write($("status-main"), conn === "connecting" ? t(state.open ? "noPanelsYet" : "connecting")
      : !state.open ? t("noConnection", { time: since })
      : !state.rack ? state.lostAt ? t("noConsole", { time: since }) : t("noConsoleYet")
      : t("connected"));
    write($("status-sub"), conn === "connecting" ? t("operatingBlocked")
      : conn === "lost" ? state.problem || t("valuesStale")
      : on ? (left * 1000 <= WARN_MS ? t("stopsIn", { seconds: Math.max(0, left) }) : t("youOperate"))
      : state.problem || (state.busy ? named("otherOperates") : t("viewOnly")));
    $("empty").hidden = !state.open || panels.length > 0;
    write($("empty"), state.problem || t("problem.searching"));
    $("mode").hidden = state.role === "watch";
    $("mode").disabled = !live() || !panels.length;
    $("mode").setAttribute("aria-checked", String(on));
    write($("mode-text"), t(on ? "modeOn" : "modeOff"));
    Axum.meters.run(live() && !store.fresh);
  }
  setInterval(() => { render(); Axum.meters.second(); }, 1000);

  /* ---------- Start ---------- */
  const link = new Axum.WebSocketLink(location.origin.replace("http", "ws") + "/ws", handlers);
  link.start();
}
