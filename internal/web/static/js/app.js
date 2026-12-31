"use strict";
{
  const { el, t } = Axum;
  const $ = id => document.getElementById(id);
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
    role: "manage",                            // of the user; the simulator has no login
    operator: undefined,                       // who operates, from the list of people
  };
  let chosen = false;                          // the user picked which panels to see
  let panels = [], roots = new Map(), order = [];   // order: numbers of the panels on screen, longest shown first

  const live = () => state.open && state.rack;
  const operating = () => live() && state.granted && state.asked;

  const controls = new Axum.Controls({
    store,
    mayOperate: operating,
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
        else if (msg.t === "touch") { if (live()) controls.touch(msg.n, msg.o, msg.v, msg.name); }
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
      controls.clearTouches();
      store.expire();
      closeDialog();
      render();
    },
  };

  function onStatus(msg) {
    const was = operating(), hadRack = state.rack;
    if (msg.rack && !hadRack) state.lostAt = null;
    if (!msg.rack && hadRack) { state.lostAt = new Date(); store.expire(); controls.clearTouches(); }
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
    const text = named("notice." + code);
    if (state.waiting) {
      if (code === "busy") state.busy = true;          // the dialog now offers to take over
      answer(code === "busy" ? "" : text);             // the dialog says who it is
    }
    else if (["idle", "taken-over", "changed", "no-right"].includes(code)) endOperating(text);
    else if (!REFUSALS.has(code) && operating()) endOperating(t("endedOther"));   // a refusal here answers a cancelled request
  }

  /* Who has this page open, and which of them operates. */
  function onPeople(list) {
    state.operator = list.find(p => p.operating);
    if (list.length) $("people").hidden = false;
    /* Alone: nothing to see, but the button keeps its place. Otherwise the panels would move under the hand of
       whoever operates when somebody else comes or goes. */
    $("people").classList.toggle("alone", list.length < 2);
    $("people").classList.toggle("operated", Boolean(state.operator));
    $("people-count").textContent = t("people", { count: list.length });
    $("people-list").replaceChildren(...list.map(p => {
      const line = el("li", p.operating ? "operated" : "");
      el("i", "", line).ariaHidden = "true";
      el("span", "", line, p.name).translate = false;
      el("small", "", line, [p.you && t("you"), p.operating ? t("operates") : !p.you && t("watches")].filter(Boolean).join(", "));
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
    $("me").querySelector("summary").textContent = me.name;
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
    roots = new Map(panels.map(p => {
      const root = p.configured === false ? Axum.emptyPanel(p) : Axum.builders[p.kind](p, { store, controls }, strips);
      if (p.kind === "fader") strips += 4;
      return [p.n, root];
    }));
    $("panels").replaceChildren(...roots.values());
    order = order.filter(n => roots.has(n));
    if (panels.length && !(chosen && order.length)) order = initialOrder();
    $("toggles").replaceChildren(...panels.map(p => {
      const b = el("button", "", null, p.title);
      b.type = "button";
      b.dataset.n = p.n;
      b.onclick = () => toggle(p.n);
      return b;
    }));
    showPanels();
  }

  /* ---------- Which panels are on screen ---------- */
  /* Drawn panels are 1024 high and scale as a whole; the meter panel has a fixed width and follows their height. */
  const WIDTH = { fader: 392, monitor: 246 }, HEIGHT = 1024, METER_WIDTH = 320, GAP = 2, EDGE = 8;
  const NARROW = 0.75;                         // panels do not get smaller than this to make room for another one
  const LOW = 0.6;                             // on a very low screen the page scrolls instead

  function scales(list) {
    const kinds = list.map(n => panels.find(p => p.n === n).kind);
    const drawn = kinds.reduce((sum, kind) => sum + (WIDTH[kind] || 0), 0);
    const room = document.documentElement.clientWidth - 2 * EDGE - GAP * (kinds.length - 1) - METER_WIDTH * kinds.filter(kind => kind === "meter").length;
    return {
      byWidth: drawn ? room / drawn : room < 0 ? 0 : Infinity,
      byHeight: Math.max(LOW, (window.innerHeight - $("bar").offsetHeight - 2 * EDGE) / HEIGHT),
    };
  }
  const fits = list => { const { byWidth, byHeight } = scales(list); return byWidth >= Math.min(NARROW, byHeight); };

  function initialOrder() {
    const wanted = (new URLSearchParams(location.hash.slice(1)).get("toon") || "").split(",").map(Number).filter(n => roots.has(n));
    if (wanted.length) return wanted;
    const rank = { monitor: 0, fader: 1, meter: 2 };
    const list = [];
    for (const p of [...panels].sort((a, b) => rank[a.kind] - rank[b.kind])) if (fits([...list, p.n])) list.push(p.n);
    return list.length > 1 ? list : [panels[0].n];
  }
  function toggle(n) {
    chosen = true;
    controls.releaseAll();
    if (order.includes(n)) { if (order.length > 1) order = order.filter(x => x !== n); }
    else {
      order.push(n);
      /* If it does not fit, the fader panel that has been there longest makes room. */
      while (!fits(order)) {
        const old = order.find(x => x !== n && panels.find(p => p.n === x).kind === "fader") ?? order.find(x => x !== n);
        if (old === undefined) break;
        order = order.filter(x => x !== old);
      }
    }
    history.replaceState(null, "", "#toon=" + [...order].sort((a, b) => a - b).join(","));
    showPanels();
  }
  function showPanels() {
    for (const [n, root] of roots) root.hidden = !order.includes(n);
    for (const b of $("toggles").children) b.setAttribute("aria-pressed", String(order.includes(Number(b.dataset.n))));
    layout();
    render();
  }
  /* Many panels: the panel buttons get a row of their own. The panels take what is left. */
  function layout() {
    const nav = $("toggles");
    $("bar").classList.remove("two-rows");
    $("bar").classList.toggle("two-rows", nav.scrollWidth > nav.clientWidth);
    if (!order.length) return;
    const { byWidth, byHeight } = scales(order);
    $("panels").style.setProperty("--scale", Math.min(byWidth, byHeight).toFixed(4));
  }
  window.addEventListener("resize", () => {
    /* A larger or smaller window gets the panels that fit, until someone chooses panels. */
    const list = chosen || !panels.length ? order : initialOrder();
    if (list.join() === order.join()) return layout();
    controls.releaseAll();
    order = list;
    showPanels();
  });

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
    answer("");
    state.asked = state.waiting = true;
    const sent = link.send({ t: "operate", v: true, takeover: state.busy });
    if (!sent) answer(t("askOffline"));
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
    Axum.meters.run(live() && panels.some(p => p.kind === "meter" && order.includes(p.n)));
  }
  setInterval(() => { render(); Axum.meters.second(); }, 1000);

  /* ---------- Start ---------- */
  new MutationObserver(layout).observe($("bar"), { childList: true, subtree: true });   // another text can need another row
  const query = new URLSearchParams(location.search);
  let link;
  if (query.has("demo")) {
    const count = (name, fallback) => query.has(name) ? Number(query.get(name)) : fallback;
    link = Axum.sim = new Axum.Simulator(handlers, { unconfigured: (query.get("unconfigured") || "").split(",").map(Number), faders: count("faders", 4), monitors: count("monitors", 1), meters: count("meters", 1), top: count("top", 0) });
    $("demo").hidden = false;
    $("demo-show").hidden = count("faders", 4) < 2;
    $("demo-show").onclick = () => { link.show(); $("demo-show").textContent = t(link.showing ? "demoShowStop" : "demoShow"); };
    $("demo-drop").onclick = () => { link.drop(5000); $("demo").open = false; };
    $("demo-rack").onclick = () => { link.rackLoss(5000); $("demo").open = false; };
    $("demo-busy").onclick = () => { link.takenOver(); $("demo").open = false; };
  } else {
    const url = new URL("ws", location.href);
    url.protocol = location.protocol === "https:" ? "wss:" : "ws:";
    url.search = url.hash = "";
    link = new Axum.WebSocketLink(url.href, handlers);
  }
  if (location.protocol === "file:" && !query.has("demo")) notice(t("noServer"));
  else link.start();
}
