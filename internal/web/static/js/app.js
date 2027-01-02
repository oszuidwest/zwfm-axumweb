"use strict";
{
  const { t, el, write } = Axum;
  const $ = id => document.getElementById(id);
  const panels = $("panels"), main = panels.parentElement, mode = $("mode");
  const dialog = $("ask"), cancel = $("ask-cancel"), ok = $("ask-ok"), warning = $("ask-busy");
  const store = Axum.store();
  let connected = false, live = false, busy = false, problem, lostAt, operator;
  let requested = false, waiting = false, operating = false, last = 0, timeout;
  const named = key => t(key, { name: operator && !operator.you ? operator.name : t("otherBrowser") });
  const controls = Axum.controls(main, () => operating, (n, o, v) => {
    if (!operating || !link.send({ t: "sensor", n, o, v })) return false;
    last = Date.now();
    return true;
  }, () => notice(t(!connected ? "refusedOffline" : !live ? "refusedConsole" : mode.hidden ? "notice.no-right" : "refusedView"), 3000));

  function notice(text = "", duration) {
    clearTimeout(notice.timer);
    $("notice-text").textContent = text;
    $("notice").hidden = !text;
    if (duration) notice.timer = setTimeout(notice, duration);
  }
  $("notice-close").onclick = () => notice();

  function question(error) {
    if (error !== undefined) $("ask-error").textContent = error;
    if (dialog.open && busy && warning.hidden) cancel.focus(); // a held key must not take over
    warning.hidden = !busy;
    write(warning, named("askBusy"));
    ok.setAttribute("aria-describedby", busy ? warning.id : "");
    ok.textContent = t(waiting ? "askWaiting" : busy ? "askTakeover" : "askOk");
    ok.disabled = !live;
  }

  function handBack() {
    requested = waiting = false;
    link.send({ t: "operate", v: false });
  }
  function stop(reason) {
    controls.release();
    operating = requested = waiting = false;
    if (reason) notice(reason);
  }
  mode.onclick = () => {
    if (!live) return;
    if (operating) {
      stop(); // send releases before handing back
      handBack();
      render();
    } else {
      notice();
      question("");
      dialog.showModal();
    }
  };
  cancel.onclick = () => dialog.close();
  dialog.onclose = () => {
    if (waiting) handBack();
    render();
  };
  $("ask-form").onsubmit = event => {
    event.preventDefault();
    if (waiting) return;
    requested = waiting = link.send({ t: "operate", v: true, takeover: busy });
    question(waiting ? "" : t("askOffline"));
    clearTimeout(timeout);
    timeout = setTimeout(() => {
      if (waiting) {
        handBack();
        question(t("askSilent"));
      }
    }, 5000);
  };

  function status(msg) {
    if (!msg.rack && live) lostAt = new Date();
    if (msg.rack && !live) {
      lostAt = null;
      store.expire(); // the program sends the values after the status, in the same frame
    }
    live = connected && !!msg.rack;
    busy = !!msg.busy;
    problem = msg.problem && t("problem." + msg.problem);
    const was = operating;
    operating = live && requested && !!msg.operating;
    if (was && !operating) { // authority already lost, Go owns release
      stop(t(live ? "endedOther" : "endedConsole"));
    }
    if (waiting && msg.operating) {
      waiting = false;
      last = Date.now();
      notice();
      dialog.close();
    }
    if (msg.operating && !requested) handBack();
    question();
  }
  function reason({ v: code }) {
    const text = code === "busy" ? "" : named("notice." + code);
    if (waiting) {
      requested = waiting = false;
      question(text);
    } else if (["idle", "taken-over", "changed", "no-right"].includes(code)) stop(text);
    else if (operating && code !== "busy" && code !== "no-console") stop(t("endedOther"));
  }

  function people({ v: list }) {
    const menu = $("people"), count = $("people-count");
    operator = list.find(p => p.operating);
    if (list.length) menu.hidden = false;
    if (list.length < 2) menu.open = false;
    count.textContent = t("people", { count: list.length });
    count.parentElement.dataset.short = list.length;
    $("people-list").replaceChildren(...list.map(({ operating, you, name }) => {
      const row = el(null, "li");
      if (operating) row.dataset.operating = "";
      el(row, "i").ariaHidden = "true";
      el(row, "span", "", name).translate = false;
      el(row, "small", "", [you && t("you"), operating && t("operates")].filter(Boolean).join(", ") || t("watches"));
      return row;
    }));
    question();
  }
  function me({ role, name, station, color, demo }) {
    const menu = $("me"), summary = menu.firstElementChild, words = name.split(" ");
    menu.hidden = false;
    summary.textContent = name;
    summary.dataset.short = name.charAt(0) + (words.length > 1 ? words.at(-1).charAt(0) : "");
    mode.hidden = role === "watch";
    $("to-manage").hidden = role !== "manage";
    if (role !== "manage") new BroadcastChannel("axumweb").postMessage("no manager");
    $("logout").hidden = demo;
    $("title").textContent = station || "Axum";
    document.documentElement.style.setProperty("--brand", color);
  }

  // At least .6 scale. When the console cannot fit, use the height and scroll sideways.
  let width = 0;
  function layout() {
    const x = (main.clientWidth - 16 - 2 * (panels.childElementCount - 1)) / width;
    const y = (main.clientHeight - 16) / 1024;
    panels.style.setProperty("--scale", Math.max(.6, x < .6 ? y : Math.min(x, y)).toFixed(4));
  }
  new ResizeObserver(layout).observe(main);
  function rebuild({ v: list }) {
    dialog.close();
    controls.release();
    store.reset();
    Axum.meters.reset();
    width = 0;
    let strip = 1;
    panels.replaceChildren();
    for (const p of list) {
      if (!["fader", "monitor", "meter"].includes(p.kind)) continue;
      Axum.panel(panels, p, strip, store.panel(p.n), controls);
      width += p.kind === "fader" ? 392 : 246;
      if (p.kind === "fader") strip += 4;
    }
    requestAnimationFrame(layout);
  }

  function render() {
    const conn = live ? "ok" : lostAt || width ? "lost" : "connecting";
    document.body.dataset.conn = conn;
    document.body.dataset.mode = operating ? "operate" : "view";
    const seconds = Math.max(0, 120 - Math.floor((Date.now() - last) / 1000));
    const time = lostAt?.toLocaleTimeString(Axum.language, { timeStyle: "medium", hourCycle: "h23" }) || "";
    write($("status-main"), t(live ? "connected"
      : conn === "connecting" ? connected ? "noPanelsYet" : "connecting"
      : !connected ? "noConnection" : lostAt ? "noConsole" : "noConsoleYet", { time }));
    write($("status-sub"), conn === "connecting" ? t("operatingBlocked")
      : operating ? t(seconds <= 30 ? "stopsIn" : "youOperate", { seconds })
      : problem || (!live ? t("valuesStale") : busy ? named("otherOperates") : t("viewOnly")));
    $("empty").hidden = !connected || !!width;
    write($("empty"), problem || t("problem.searching"));
    mode.disabled = !live || !width;
    mode.ariaChecked = operating;
    write($("mode-text"), t(operating ? "modeOn" : "modeOff"));
    Axum.meters.run(live);
  }
  setInterval(() => { render(); Axum.meters.second(); }, 1000);
  // Everything else is for the store: a value, a label or a touch of one object.
  // It ignores "alive", which only shows that the connection works.
  const receive = { status, people, me, notice: reason, panels: rebuild };
  const link = Axum.WebSocketLink(location.origin.replace("http", "ws") + "/ws", {
    onOpen() { connected = true; render(); },
    onBatch(batch) {
      for (const msg of batch) (receive[msg.t] ?? store.update)(msg);
      if (live) store.refresh(); // what the console did not send again is unknown
      render();
    },
    onLost() {
      if (connected || !lostAt) lostAt = new Date();
      stop(operating && t("endedOffline"));
      connected = live = busy = false;
      problem = "";
      people({ v: [] });
      dialog.close();
      render();
    },
  });
  link.start();
}
