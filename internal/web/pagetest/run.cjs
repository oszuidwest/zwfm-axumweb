/* Checks the pages in a real browser: the console page on simulated data and on a mock of the
   program, the management page on the program itself with its demo. Needs Go, and Playwright
   with its Chromium, which stays outside this project:

     NODE_PATH=/path/to/node_modules node internal/web/pagetest/run.cjs

   SHOTS=/some/folder also saves screenshots there. All pages come from the program itself.
   The parts are independent and run side by side. */
"use strict";
const fs = require("node:fs"), os = require("node:os"), path = require("node:path");
const { execFileSync, spawn } = require("node:child_process");
const { chromium } = require("playwright");

const SHOTS = process.env.SHOTS;

const COUGH = 'button[aria-label="Cough, strip 1"]', TALK = 'button[aria-label="Talk, strip 5"]';
const ENCODER_UP = 'button[aria-label="Encoder up, strip 1"]';
const same = (a, b) => JSON.stringify(a) === JSON.stringify(b);

/* What is held gets a repeated 1 as a sign of life. Most checks are only about pressing and releasing. */
const isButton = o => (o >= 1036 && o <= 1071) || (o >= 1108 && o <= 1111);
function withoutRepeats(sensors) {
  const held = new Set();
  return sensors.filter(([n, o, v]) => {
    if (!isButton(o)) return true;
    const key = n + ":" + o, repeat = v === 1 && held.has(key);
    if (v) held.add(key); else held.delete(key);
    return !repeat;
  });
}

const toucher = cdp => (type, points) => cdp.send("Input.dispatchTouchEvent", { type, touchPoints: points.map(([x, y], id) => ({ x, y, id })) });

let browser, program;
const errors = [];

/* Builds the program and starts its demo on a free port. */
async function startProgram() {
  const folder = fs.mkdtempSync(path.join(os.tmpdir(), "axumweb-")), file = path.join(folder, "axumweb");
  execFileSync("go", ["build", "-o", file, "."], { cwd: path.join(__dirname, "../../.."), stdio: "inherit" });
  const child = spawn(file, ["-demo"], { env: { ...process.env, AXUMWEB_LISTEN: "127.0.0.1:0" }, stdio: ["ignore", "ignore", "pipe"] });
  let log = "";
  const address = await new Promise((done, fail) => {
    child.stderr.on("data", text => { log += text; const found = /listen=(\S+)/.exec(log); if (found) done(`http://${found[1]}/`); });
    child.on("exit", () => fail(new Error("the program stopped: " + log)));
  });
  return { address, stop() { child.kill(); fs.rmSync(folder, { recursive: true, force: true }); } };
}

async function open(query = "?demo", { mock, clock, ...options } = {}) {
  const ctx = await browser.newContext({ viewport: { width: 1440, height: 900 }, locale: "en-GB", ...options });
  const p = await ctx.newPage();
  p.hosts = new Set();
  p.on("pageerror", e => errors.push(`${p.url()}: ${e.stack}`));
  p.on("request", r => p.hosts.add(new URL(r.url()).host));
  if (mock) await mock.attach(p);
  if (query.startsWith("?demo")) await p.route("**/js/link.js", route => route.fulfill({ path: path.join(__dirname, "simulator.js") }));
  if (clock) await p.clock.install();
  await p.goto(program.address + query);
  await p.waitForTimeout(800);
  p.sensors = () => p.evaluate(() => Axum.sim.log.filter(m => m.t === "sensor").map(m => [m.n, m.o, m.v]));
  p.sent = async () => withoutRepeats(await p.sensors());
  p.clear = () => p.evaluate(() => { Axum.sim.log.length = 0; });
  p.mode = () => p.evaluate(() => document.body.dataset.mode + "/" + document.body.dataset.conn);
  p.at = async selector => { const r = await p.locator(selector).first().boundingBox(); return [r.x + r.width / 2, r.y + r.height / 2]; };
  p.press = async selector => { await p.mouse.move(...await p.at(selector)); await p.mouse.down(); };
  p.operate = async () => { await p.click("#mode"); await p.click("#ask-ok"); await p.waitForTimeout(250); };
  p.fader = i => p.evaluate(i => { const v = document.querySelectorAll(".fader")[i].getAttribute("aria-valuenow"); return v && +v; }, i);   // null: unknown
  p.shot = name => SHOTS && p.screenshot({ path: path.join(SHOTS, name + ".png") });
  return p;
}

/* Stands in for the program: sends the first messages, then "alive" every 2 seconds until silent is set. */
class Mock {
  constructor(first, answer = () => []) { Object.assign(this, { first, answer, got: [], sockets: [], silent: false }); }
  send(...list) { this.sockets.at(-1).send(JSON.stringify(list)); }
  sent() { return withoutRepeats(this.got.filter(m => m.t === "sensor").map(m => [m.n, m.o, m.v])); }
  attach(p) {
    return p.routeWebSocket("**/ws", ws => {
      this.sockets.push(ws);
      const timer = setInterval(() => { if (!this.silent && ws === this.sockets.at(-1)) try { ws.send('[{"t":"alive"}]'); } catch { clearInterval(timer); } }, 2000);
      timer.unref();
      ws.onClose(() => clearInterval(timer));
      ws.onMessage(text => {
        const msg = JSON.parse(text);
        this.got.push(msg);
        const list = msg.t === "operate" ? this.answer(msg) : [];
        if (list.length) this.send(...list);
      });
      this.send(...this.first);
    });
  }
}
const status = (over = {}) => ({ t: "status", rack: true, operating: false, busy: false, problem: "", ...over });
const notice = v => ({ t: "notice", v });
const me = (over = {}) => ({ t: "me", name: "Robin van den Example", role: "watch", station: "Radio Example", color: "#1f56c8", demo: false, ...over });
const set = (o, v, n = 1) => ({ t: "set", n, o, v });
const label = (o, v, n = 1) => ({ t: "label", n, o, v });
const FADERS = { n: 1, kind: "fader", title: "Modules 1-4", configured: true, top: 0 };

const parts = {
  async "A key held on a fader while somebody takes over"(check) {
    const mock = new Mock([{ t: "panels", v: [FADERS] }, status(), set(1104, 708)], msg => [status({ operating: msg.v })]);
    const p = await open("", { mock, clock: true }), step = async () => { await p.focus(".fader"); await p.keyboard.down("ArrowUp"); await p.clock.runFor(60); };
    await p.operate(); await step();   // sent, but the program has already given the console to somebody else
    mock.send(status({ busy: true }), notice("taken-over")); await p.locator('body[data-mode="view"]').waitFor();
    await p.keyboard.down("ArrowUp"); await p.keyboard.up("ArrowUp"); await p.clock.runFor(1100);
    await p.operate(); await step();
    const moves = mock.sent().filter(([, o]) => o === 1104).map(([, , v]) => v);
    check("the next step starts at the last reading", same(moves, [716, 716]), moves);
  },

  async "View only, asking to operate"(check) {
    const p = await open();
    check("starts view-only", await p.mode() === "view/ok", await p.mode());
    await p.press(COUGH); await p.mouse.up();
    const [x, y] = await p.at(".fader"), before = await p.fader(0);
    await p.mouse.move(x, y); await p.mouse.down(); await p.mouse.move(x, y - 80, { steps: 5 }); await p.mouse.up();
    await p.focus(".fader"); await p.keyboard.press("ArrowUp");
    await p.focus(COUGH); await p.keyboard.press("Space");
    check("button, fader and keys send nothing", same(await p.sensors(), []), await p.sensors());
    check("fader stays where it is", await p.fader(0) === before);
    check("the page explains why", /only viewing/.test(await p.innerText("#notice")));

    await p.click("#mode");
    check("asks first, and says that it is live", await p.isVisible("#ask") && /on air/.test(await p.innerText("#ask")) && await p.mode() === "view/ok");
    await p.shot("1440-ask");
    await p.click("#ask-cancel");
    check("cancelled: still view-only", await p.isHidden("#ask") && await p.mode() === "view/ok" && !await p.evaluate(() => Axum.sim.log.some(m => m.t === "operate" && m.v)));
    await p.operate();
    check("confirmed: operating", await p.mode() === "operate/ok");
    await p.shot("1440-operating");
  },

  async "Press and release"(check) {
    const p = await open();
    await p.operate(); await p.clear();
    await p.press(COUGH); await p.waitForTimeout(60);
    check("pressed: 1", same(await p.sent(), [[1, 1060, 1]]), await p.sent());
    await p.mouse.move(700, 450); await p.mouse.up();
    check("released beside the button: 0", same(await p.sent(), [[1, 1060, 1], [1, 1060, 0]]), await p.sent());
    const cases = {
      "window loses focus": () => window.dispatchEvent(new Event("blur")),
      "page hidden": () => { Object.defineProperty(document, "hidden", { value: true, configurable: true }); document.dispatchEvent(new Event("visibilitychange")); delete document.hidden; },
      "page closed (pagehide)": () => window.dispatchEvent(new Event("pagehide")),
      "pointercancel": () => document.querySelector(".sw[data-held]").dispatchEvent(new PointerEvent("pointercancel", { pointerId: 1 })),
    };
    for (const [name, act] of Object.entries(cases)) {
      await p.clear(); await p.press(COUGH);
      await p.evaluate(act); await p.waitForTimeout(40);
      const sent = await p.sent();
      await p.mouse.up(); await p.waitForTimeout(40);
      check(name + ": released, exactly once", same(sent, [[1, 1060, 1], [1, 1060, 0]]) && (await p.sent()).length === 2, await p.sent());
    }
    await p.clear(); await p.focus(COUGH); await p.keyboard.down("Space"); await p.keyboard.down("Space");
    check("a repeating space bar presses once", same(await p.sent(), [[1, 1060, 1]]), await p.sent());
    await p.keyboard.press("Tab");
    check("focus moves away with the key down: released", same((await p.sent()).slice(0, 2), [[1, 1060, 1], [1, 1060, 0]]), await p.sent());
    await p.keyboard.up("Space");
    await p.clear(); await p.click(ENCODER_UP); await p.waitForTimeout(700);
    check("encoder: one click is one step", same(await p.sensors(), [[1, 1032, 1]]), await p.sensors());
  },

  async "Sign of life, refused fader, step that cannot be sent"(check) {
    const p = await open();
    await p.operate();
    await p.evaluate(() => { const s = Axum.sim, send = s.send; window.sends = []; s.send = msg => { if (msg.o === 1060) sends.push([msg.v, performance.now()]); return send.call(s, msg); }; });
    await p.press(COUGH); await p.waitForTimeout(2100); await p.mouse.up(); await p.waitForTimeout(700);
    const sends = await p.evaluate(() => sends), values = sends.map(q => q[0]).join(""), gap = Math.max(...sends.slice(1).map((q, i) => q[1] - sends[i][1]));
    check("held button: pressed, repeated about every half second, one 0 at the end", /^1{3,}0$/.test(values) && gap < 1000, [values, gap]);

    const was = await p.fader(0), [x, y] = await p.at(".fader");
    await p.evaluate(() => { const s = Axum.sim, set = s.set; s.set = (n, o, v) => { if (o !== 1104) set.call(s, n, o, v); }; });
    await p.mouse.move(x, y); await p.mouse.down(); await p.mouse.move(x, y - 60, { steps: 4 }); await p.mouse.up(); await p.waitForTimeout(100);
    const moved = await p.fader(0);
    await p.waitForTimeout(1200);
    check("a fader the console does not follow goes back", moved !== was && await p.fader(0) === was, [was, moved, await p.fader(0)]);

    await p.evaluate(() => { window.steps = 0; Axum.sim.send = msg => { if (msg.t === "sensor") window.steps++; return false; }; });
    await p.press(ENCODER_UP); await p.waitForTimeout(900);
    check("encoder stops repeating when a step cannot be sent", await p.evaluate(() => window.steps) === 1, await p.evaluate(() => window.steps));
    await p.mouse.up();
    await p.focus(".fader"); await p.keyboard.press("ArrowUp"); await p.keyboard.press("ArrowUp");
    check("a fader forgets a move that could not be sent", await p.fader(0) === was + 8, [was, await p.fader(0)]);
  },

  async "Fader"(check) {
    const p = await open();
    await p.operate(); await p.clear();
    const [x, y] = await p.at(".fader"), start = await p.fader(0);
    await p.mouse.move(x, y + 90); await p.mouse.down(); await p.waitForTimeout(120);
    check("touched elsewhere: no jump, only touch", same(await p.sent(), [[1, 1108, 1]]) && await p.fader(0) === start, await p.sent());
    await p.mouse.move(x, y + 100); await p.waitForTimeout(80);
    const step = start - await p.fader(0);
    const perPixel = await p.evaluate(() => 1023 / document.querySelector(".track").getBoundingClientRect().height);
    check("dragging 10 px moves the knob 10 px", Math.abs(step - 10 * perPixel) < 2, [step, perPixel]);
    const mine = await p.fader(0);
    await p.evaluate(() => {
      window.seen = [];
      const f = document.querySelector(".fader");
      new MutationObserver(() => seen.push(+f.getAttribute("aria-valuenow"))).observe(f, { attributes: true, attributeFilter: ["aria-valuenow"] });
      let v = 0;
      window.inject = setInterval(() => Axum.sim.set(1, 1104, 900 + (v++ % 50)), 20);
    });
    await p.waitForTimeout(400);
    check("incoming values move nothing under the finger", same(await p.evaluate(() => seen), []) && await p.fader(0) === mine, await p.evaluate(() => seen));
    await p.evaluate(() => document.querySelector(".fader").dispatchEvent(new Event("blur")));
    check("focus moves to another fader: the finger keeps its hold", await p.locator(".fader[data-held]").count() === 1);
    await p.mouse.move(x, y + 60, { steps: 12 }); await p.waitForTimeout(80);
    const seen = await p.evaluate(() => seen);
    check("dragging keeps following the finger", seen.length > 3 && seen.every((v, i) => !i || v > seen[i - 1]) && Math.abs(seen.at(-1) - mine - 40 * perPixel) < 3, seen);
    await p.evaluate(() => { clearInterval(window.inject); Axum.sim.set(1, 1104, 300); }); await p.waitForTimeout(40);
    await p.mouse.up(); await p.waitForTimeout(500);
    check("after letting go: last position of the console (300)", await p.fader(0) === 300, await p.fader(0));
    check("touch ends with 0", same((await p.sent()).at(-1), [1, 1108, 0]), (await p.sent()).at(-1));
    await p.clear(); await p.mouse.move(x, y); await p.mouse.down(); await p.mouse.move(x, y - 60, { steps: 60 }); await p.mouse.up(); await p.waitForTimeout(450);
    const last = (await p.sent()).filter(m => m[1] === 1104).at(-1)[2];
    check("own movement stays, console and screen agree", last === await p.fader(0) && await p.evaluate(() => Axum.sim.values.get("1:1104")) === last, [last, await p.fader(0)]);
    await p.clear(); await p.focus(".fader"); await p.keyboard.press("ArrowDown"); await p.waitForTimeout(400);
    check("arrow key: touch, a step of 8, touch released", same(await p.sent(), [[1, 1108, 1], [1, 1104, last - 8], [1, 1108, 0]]), await p.sent());
  },

  async "Console lost, taken over"(check) {
    const mock = new Mock([{ t: "panels", v: [FADERS, { ...FADERS, n: 2 }] }, label(1060, "Talk", 2), status(), set(1104, 815)],
      msg => [status({ operating: msg.v })]);
    const p = await open("", { mock }), start = await p.fader(0);
    await p.operate();
    await p.press(TALK);
    mock.send(status({ rack: false, problem: "no-connection" })); await p.waitForTimeout(150);
    check("rack:false: out of date and blocked", await p.mode() === "view/lost" && await p.locator(".sw[data-held]").count() === 0 && /Console lost/.test(await p.innerText("#status-main")));
    await p.mouse.up(); mock.send(status(), set(1104, 815)); await p.waitForTimeout(100);
    check("console back: view-only, values are current", await p.mode() === "view/ok" && await p.fader(0) === start);
    await p.operate(); await p.press(TALK); mock.send(status({ busy: true }), notice("taken-over")); await p.waitForTimeout(80);
    await p.mouse.up(); await p.waitForTimeout(40);
    check("taken over by another browser while pressing: message", await p.mode() === "view/ok" && /has taken over/.test(await p.innerText("#notice")), await p.innerText("#notice"));
    await p.click("#mode");
    check("a held key does not take over", await p.evaluate(() => document.activeElement.id) === "ask-cancel");
    check("dialog offers to take over", await p.innerText("#ask-ok") === "Take over" && await p.isVisible("#ask-busy"));
    await p.click("#ask-ok"); await p.waitForTimeout(250);
    check("taking over works and sends takeover:true", await p.mode() === "operate/ok" && mock.got.at(-1).takeover === true);
    await p.click("#mode"); await p.waitForTimeout(80);
    check("switched off by the user: no message", await p.mode() === "view/ok" && await p.isHidden("#notice"));
    check("no requests to other hosts", p.hosts.size === 1, [...p.hosts]);
  },

  async "Two minutes without use"(check) {
    const p = await open("?demo", { clock: true, viewport: { width: 320, height: 740 } });
    await p.clock.runFor(1000); await p.click("#mode"); await p.click("#ask-ok"); await p.clock.runFor(300);
    await p.evaluate(list => list.forEach(m => Axum.sim.push(m)), [me({ role: "operate" }), { t: "people", v: [{ name: "Lisa" }, { name: "Robin", operating: true, you: true }] }]);
    const bar = await p.locator("#bar").boundingBox();
    for (const [what, selector] of [["button", COUGH], ["fader", ".fader"]]) {
      await p.press(selector);
      await p.clock.runFor(180000);
      check(what + " held for 3 minutes: still operating, no countdown", await p.mode() === "operate/ok" && await p.innerText("#status-sub") === "You are operating the console", [await p.mode(), await p.innerText("#status-sub")]);
      await p.mouse.up(); await p.clock.runFor(500);
    }
    await p.clock.runFor(95000);
    const warning = await p.innerText("#status-sub"), whole = await p.evaluate(() => { const e = document.querySelector("#status-sub"); return e.scrollHeight <= e.clientHeight && e.scrollWidth <= e.clientWidth; });
    check("warns beforehand, and on the smallest phone the whole text fits and the bar stays one row at the bottom", /^Off in \d+ s$/.test(warning) && whole && bar.height === 46 && bar.y + bar.height === 740 && same(await p.locator("#bar").boundingBox(), bar), warning);
    await p.clock.runFor(27000);
    check("stops after 2 minutes with a message", await p.mode() === "view/ok" && /nothing was used for 2 minutes/.test(await p.innerText("#notice")), [await p.mode(), await p.innerText("#notice")]);
  },

  async "Touch screen (1024 x 768)"(check) {
    const p = await open("?demo", { viewport: { width: 1024, height: 768 }, hasTouch: true });
    await p.operate(); await p.clear();
    const touch = toucher(await p.context().newCDPSession(p));
    const a = await p.at(COUGH), f = await p.at(".fader >> nth=4");
    await touch("touchStart", [a]); await p.waitForTimeout(400); await touch("touchStart", [a, f]);
    await touch("touchMove", [a, [f[0], f[1] - 20]]); await touch("touchMove", [a, [f[0], f[1] - 40]]); await p.waitForTimeout(100);
    const both = await p.sent();
    check("button held while another finger drags a fader", same(both[0], [1, 1060, 1]) && both.some(m => m[0] === 2 && m[1] === 1104) && !both.some(m => m[1] === 1060 && m[2] === 0), both);
    await p.shot("1024-operating");
    await touch("touchCancel", []); await p.waitForTimeout(60);
    const after = await p.sent();
    check("touchcancel releases both", after.some(m => same(m, [1, 1060, 0])) && after.some(m => same(m, [2, 1108, 0])), after);
    const g = await p.at(".fader"), before = [await p.fader(0), await p.fader(4)];
    await touch("touchStart", [g]); await touch("touchStart", [g, f]);
    for (let i = 1; i <= 5; i++) await touch("touchMove", [[g[0], g[1] + 8 * i], [f[0], f[1] - 8 * i]]);
    await p.waitForTimeout(100);
    const now = [await p.fader(0), await p.fader(4)];
    check("two faders at the same time, each follows its own finger", now[0] < before[0] && now[1] > before[1], [before, now]);
    check("dragging does not scroll, zoom or select text", same(await p.locator("main").evaluate(m => [m.scrollLeft, m.scrollTop, visualViewport.scale, String(getSelection())]), [0, 0, 1, ""]));
    await touch("touchEnd", []);
    await p.setViewportSize({ width: 1920, height: 900 }); await p.waitForTimeout(100); await p.clear();
    await touch("touchStart", [await p.at(COUGH)]); await p.waitForTimeout(50);
    check("the whole console fits: a finger presses at once", same(await p.sent(), [[1, 1060, 1]]), await p.sent());
    await touch("touchEnd", []);
    await p.addStyleTag({ content: "::-webkit-scrollbar { width: 15px; height: 15px; }" });
    await p.setViewportSize({ width: 1265, height: 768 }); await p.waitForTimeout(100);
    check("a smaller window in which the console still fits: no swiping", await p.evaluate(() => { const main = document.querySelector("main"); return main.scrollWidth <= main.clientWidth; }));
    await p.setViewportSize({ width: 1000, height: 768 }); await p.waitForTimeout(100);
    const room = await p.evaluate(() => { const main = document.querySelector("main"); return [main.offsetHeight - main.clientHeight, main.scrollHeight - main.clientHeight]; });
    check("a scrollbar that takes room: the page does not scroll down", same(room, [15, 0]), room);
  },

  async "Swiping on a phone"(check) {
    const p = await open("?demo", { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });
    const cdp = await p.context().newCDPSession(p), touch = toucher(cdp);
    const left = () => p.evaluate(() => document.querySelector("main").scrollLeft);
    const swipe = async (selector, x, y = 0) => {
      const [fromX, fromY] = await p.at(selector);
      await cdp.send("Input.synthesizeScrollGesture", { x: fromX, y: fromY, xDistance: x, yDistance: y, gestureSourceType: "touch", speed: 900 });
      await p.waitForTimeout(100);
    };
    const back = () => p.evaluate(() => { document.querySelector("main").scrollLeft = 0; });
    const drag = async (points, ms = 20) => { for (let i = 1; i <= 6; i++) { await touch("touchMove", points(i)); await p.waitForTimeout(ms); } };
    const ON = 'button[aria-label="On, strip 4"]', FADER = ".fader >> nth=3";
    for (const selector of [ON, FADER]) {
      await back(); await swipe(selector, -150);
      check("viewing, from " + selector + ": scrolls without a message", await left() > 100 && await p.isHidden("#notice"), await left());
    }
    await back(); await p.touchscreen.tap(...await p.at(ON));
    check("viewing: a tap explains that operating is off", /only viewing/.test(await p.innerText("#notice")));
    await p.operate(); await p.clear();
    await swipe(ON, -150);
    check("operating, from a button: scrolls and presses nothing", await left() > 100 && !(await p.sent()).length, [await left(), await p.sent()]);
    await back(); const before = await p.fader(3);
    await swipe(FADER, -150, -12);
    check("operating, from a fader and not quite level: scrolls and does not touch it", await left() > 100 && !(await p.sent()).length && await p.fader(3) === before, [await left(), await p.sent(), before, await p.fader(3)]);
    await back(); await swipe(FADER, 0, -60);
    check("operating: a fader still moves up", await p.fader(3) > before && await left() === 0, [before, await p.fader(3)]);
    const was = await p.fader(3), [fx, fy] = await p.at(FADER);
    await touch("touchStart", [[fx, fy]]); await touch("touchMove", [[fx + 5, fy + 30]]); await p.waitForTimeout(40);
    const moved = await p.fader(3);
    await drag(i => [[fx - 15 * i, fy + 30]]);
    check("a fader follows from the first movement, and then the page does not scroll", moved < was && await p.fader(3) === moved && await left() === 0, [was, moved, await p.fader(3), await left()]);
    await touch("touchEnd", []);
    await p.clear(); await p.touchscreen.tap(...await p.at(COUGH));
    check("a short tap presses and releases", same(await p.sent(), [[1, 1060, 1], [1, 1060, 0]]), await p.sent());
    await p.clear();
    const [x, y] = await p.at(COUGH);
    await touch("touchStart", [[x, y]]); await p.waitForTimeout(400);
    await drag(i => [[x + 8 * i, y]]);
    check("a held button stays pressed when the finger drifts", same(await p.sent(), [[1, 1060, 1]]) && await left() === 0, [await p.sent(), await left()]);
    const [x2, y2] = await p.at(ON);
    await touch("touchStart", [[x, y], [x2, y2]]);
    await drag(i => [[x, y], [x2 - 15 * i, y2]]);
    check("and when another finger swipes", same(await p.sent(), [[1, 1060, 1]]), await p.sent());
    await touch("touchEnd", []); await p.waitForTimeout(40);
    check("the finger lets go: released once", same(await p.sent(), [[1, 1060, 1], [1, 1060, 0]]), await p.sent());
    await p.clear(); await touch("touchStart", [[x, y]]); await p.waitForTimeout(100); await touch("touchStart", [[x, y], [x2, y2]]);
    await drag(i => [[x, y], [x2 - 15 * i, y2]], 60);
    check("another finger swipes before the button is pressed: it still stays pressed", same(await p.sent(), [[1, 1060, 1]]), await p.sent());
    await touch("touchEnd", []);
    await p.clear(); await touch("touchStart", [[x, y]]); await p.waitForTimeout(200);
    await touch("touchMove", [[x + 9, y]]); await p.waitForTimeout(300);
    check("a finger that moves before the press: nothing is pressed", !(await p.sent()).length, await p.sent());
    await touch("touchEnd", []);
    await p.clear();
    await touch("touchStart", [await p.at(COUGH)]);
    await p.evaluate(() => window.dispatchEvent(new Event("blur"))); await p.waitForTimeout(400);
    check("window loses focus before the press: nothing is pressed", !(await p.sent()).length, await p.sent());
    await touch("touchEnd", []); await p.clear();
    await p.focus(COUGH); await p.keyboard.down("Space"); await touch("touchStart", [await p.at(COUGH)]); await p.waitForTimeout(400);
    await p.keyboard.up("Space"); await touch("touchEnd", []);
    await p.waitForTimeout(40);
    check("a key and a finger on the same button: pressed and released once", same(await p.sent(), [[1, 1060, 1], [1, 1060, 0]]), await p.sent());

    await p.setViewportSize({ width: 1366, height: 1024 });
    await cdp.send("Emulation.setPageScaleFactor", { pageScaleFactor: 1.5 }); await p.waitForTimeout(100); await p.clear();
    const pan = () => p.evaluate(() => visualViewport.offsetLeft), panned = [await pan()];
    for (const selector of [COUGH, FADER]) { await swipe(selector, -60, -5); panned.push(await pan()); }
    check("the console fits but is zoomed in: a swipe moves the page and operates nothing", !(await p.sent()).length && panned[0] < panned[1] && panned[1] < panned[2], [await p.sent(), panned]);
    await cdp.send("Emulation.setPageScaleFactor", { pageScaleFactor: 1 });

    await p.setViewportSize({ width: 844, height: 390 });
    await p.goto(program.address + "?demo&faders=2"); await p.waitForTimeout(800); await p.operate(); await p.clear();
    await swipe(COUGH, 0, -150);
    check("a small console on a low screen: a swipe down the page presses nothing", await p.evaluate(() => document.querySelector("main").scrollTop) > 100 && !(await p.sent()).length, await p.sent());
    check("and the bar stays in view", await p.evaluate(() => document.getElementById("bar").getBoundingClientRect().top) === 0);
  },

  async "WebSocket"(check) {
    const mock = new Mock([{ t: "panels", v: [FADERS] }, label(1056, "PFL"), status(), set(1104, 512)],
      msg => [status({ operating: msg.v })]);
    const p = await open("", { mock, clock: true }), { got, sockets } = mock;
    check("view-only with the values of the first frame", await p.mode() === "view/ok" && await p.fader(0) === 512, [await p.mode(), await p.fader(0)]);
    check("a fader without a value is unknown", await p.fader(1) === null);
    await p.operate(); got.length = 0;
    await p.press('button[aria-label="PFL, strip 1"]'); await p.waitForTimeout(50);
    check("sensor in the right format", got.length > 0 && got.every(msg => same(msg, { t: "sensor", n: 1, o: 1056, v: 1 })), got);
    await sockets.at(-1).close(); await p.waitForTimeout(100);
    check("socket closes while pressing: released and out of date", await p.mode() === "view/lost" && await p.locator(".sw[data-held]").count() === 0);
    check("switch is blocked", await p.isDisabled("#mode"));
    await p.shot("1440-connection-lost");
    await p.mouse.up(); await p.mouse.down(); await p.mouse.up(); await p.waitForTimeout(1200);
    check("new socket, view-only, nothing sent afterwards", sockets.length === 2 && await p.mode() === "view/ok" && same(mock.sent(), [[1, 1056, 1]]), [sockets.length, got]);
    await p.operate(); got.length = 0;
    const [x, y] = await p.at(".fader");
    await p.mouse.move(x, y); await p.mouse.down(); await p.mouse.move(x, y - 40, { steps: 4 });
    mock.first = [{ t: "panels", v: [FADERS] }, status(), set(1104, 222)];
    await sockets.at(-1).close(); await p.waitForTimeout(100);
    const count = got.length;
    await p.mouse.move(x, y - 90, { steps: 4 }); await p.waitForTimeout(1200);
    check("fader held during the loss: then the console's position, nothing sent afterwards", count > 0 && await p.fader(0) === 222 && got.length === count, [await p.fader(0), count, got]);
    await p.mouse.up();
    await p.operate(); await p.press(".fader");
    await p.waitForTimeout(7000);
    check("alive keeps the connection", sockets.length === 3 && await p.mode() === "operate/ok", [sockets.length, await p.mode()]);
    mock.silent = true; await p.clock.fastForward(6800); await p.waitForTimeout(100);
    check("program goes silent: loss reported within 7 s", sockets.length >= 4 || (await p.mode()).endsWith("lost"), [sockets.length, await p.mode()]);
    await p.mouse.up();
  },

  async "List of panels"(check) {
    const mock = new Mock([{ t: "panels", v: [] }, status({ rack: false, problem: "searching" })]);
    const p = await open("", { mock });
    const send = async (...list) => { mock.send(...list); await p.waitForTimeout(100); };
    check("empty list: looking for panels", await p.innerText("#empty") === "Looking for panels on the Axum" && await p.isDisabled("#mode"), await p.innerText("#empty"));
    await p.shot("1440-no-panels");
    await send(status({ rack: false, problem: "not-found" }));
    check("empty list with a code: its sentence", /cannot be reached/.test(await p.innerText("#empty")));
    await send(status({ rack: false, problem: "something-new" }));
    check("unknown code: general sentence", /There is a problem/.test(await p.innerText("#empty")), await p.innerText("#empty"));
    const list = [FADERS, { ...FADERS, n: 2, title: "Modules 5-8", configured: false }];
    await send({ t: "panels", v: list }, status(), set(1104, 700));
    check("list comes later: panels are there", await p.isHidden("#empty") && await p.locator(".panel").count() === 2 && await p.fader(0) === 700);
    check("not set up: title and sentence, no controls", /Modules 5-8[\s\S]*has not been set up/.test(await p.innerText(".panel.empty")) && await p.locator(".panel.empty button, .panel.empty .fader").count() === 0);
    await send(status({ rack: false, problem: "no-connection" })); await send(set(1105, 400));
    check("console lost: sentence of the code in the bar, panels out of date", /no contact with the console/.test(await p.innerText("#status-sub")) && await p.isVisible(".stale-tag"));
    await send(status(), set(1104, 650));
    check("console back: only values that were sent again count", await p.fader(0) === 650 && await p.fader(1) === null);
    const again = { t: "panels", v: [...list, { ...FADERS, n: 3, title: "Modules 9-12" }, { n: 4, kind: "meter", title: "Meters", configured: true }] };
    await send(again, status());
    check("new list: built again, old values are gone", await p.locator(".panel").count() === 4 && await p.fader(0) === null);
    const lit = () => p.evaluate(() => [...document.querySelectorAll(".meters i[data-on]")].map(e => e.textContent || e.nextSibling.textContent).join(", "));
    await send(set(1024, 0, 4), set(1041, 1, 4));
    check("meter: 0 dB from the console is 0 on the scale, and a red light is on air", await p.evaluate(() => document.querySelector(".cover").style.transform) === "scaleY(0.15)" && await lit() === "ON AIR, Red light 1 on");
    await send(set(1050, 1, 4), set(1051, 99, 4), set(1052, 30, 4));
    check("end time without an hour", (await p.innerText(".meters")).includes("xx:30:00"), await p.innerText(".meters"));
    await send(set(1024, -50, 4), set(1041, 0, 4));
    const silent = await p.waitForFunction(() => document.querySelector(".cover").style.transform === "scaleY(1)", null, { timeout: 10000 }).catch(() => false);
    check("the meter falls to silence and the light is out", silent && await lit() === "");
    const spoken = () => p.evaluate(() => [document.querySelector(".meters [role=status]"), ...document.querySelectorAll(".reds .sr")].map(e => e.textContent).filter(text => /^Not|off$/.test(text)).join());
    check("red lights that the console has not sent yet are not called off", await spoken() === "Red light 1 off", await spoken());
    await send(...[1042, 1043, 1044, 1045, 1046, 1047, 1048].map(o => set(o, 0, 4)));
    check("all red lights are off: not on air", /^Not on air,Red light 1 off,.*,Red light 8 off$/.test(await spoken()), await spoken());
    await send(set(1024, 5, 4));
    await send(again, status({ rack: false }), status());
    check("other panels and a lost console in one message: the meters do not show the old level", await p.locator(".cover").first().evaluate(e => e.style.transform) === "scaleY(1)");
    check("button without a label: blank but with a name", await p.evaluate(() => { const b = document.querySelector(".sw"); return b.innerText.trim() === "" && b.getAttribute("aria-label") === "Button 1, strip 1"; }));
    check("strips count on past an empty panel", await p.locator('[aria-label="Fader strip 9"]').count() === 1);
  },

  async "Codes, lamps and colours"(check) {
    let reply = () => [];
    const mock = new Mock([{ t: "panels", v: [FADERS] }, status(), set(1104, 500), set(1064, 1), set(1072, 1), set(1084, 1), label(1084, "Air")], msg => reply(msg));
    const p = await open("", { mock });
    const send = async (...list) => { mock.send(...list); await p.waitForTimeout(60); };
    const ask = async () => { if (!await p.isVisible("#ask")) await p.click("#mode"); await p.click("#ask-ok"); await p.waitForTimeout(80); };
    const lamp = i => p.evaluate(i => { const e = document.querySelectorAll(".led")[i]; return { text: e.nextSibling.textContent, on: e.hasAttribute("data-on"), color: getComputedStyle(e).backgroundColor }; }, i);
    const [first, second, fourth] = [await lamp(0), await lamp(1), await lamp(3)];
    check("lamp without a label is blank but lights up", first.text === "" && first.on, first);
    check("lamps as on the console: 1, 3 and 4 red, dark when off", first.color === "rgb(255, 43, 35)" && fourth.color === first.color && fourth.text === "Air" && second.color === "rgb(48, 49, 52)", [first, second, fourth]);
    check("button without a colour from the console: red, as in the original", await p.evaluate(() => document.querySelector('button[aria-label="Button 7, strip 1"]').dataset.color) === "2");

    reply = () => [status()];
    await ask();
    check("a status without operating is no refusal", await p.innerText("#ask-error") === "" && await p.innerText("#ask-ok") === "Waiting…");
    for (const [code, words] of [["no-console", /nobody can operate now/], ["brand-new", /was refused/]]) {
      await send(notice(code));
      check(`refusal ${code}: its own sentence`, words.test(await p.innerText("#ask-error")), await p.innerText("#ask-error"));
      if (code !== "brand-new") await ask();
    }
    reply = msg => msg.takeover ? [status({ operating: true })] : [status({ busy: true }), notice("busy")];
    await ask();
    check("refusal busy: offers to take over", await p.innerText("#ask-ok") === "Take over" && await p.isVisible("#ask-busy") && await p.evaluate(() => document.activeElement.id) === "ask-cancel");
    await p.click("#ask-ok"); await p.waitForTimeout(80);
    check("taken over: operating", await p.mode() === "operate/ok" && mock.got.at(-1).takeover === true);
    await send(notice("taken-over")); await send(status({ busy: true }));
    check("notice before status: the reason stays", await p.mode() === "view/ok" && /has taken over/.test(await p.innerText("#notice")), await p.innerText("#notice"));
    reply = msg => msg.v ? [status({ operating: true })] : [status()];
    for (const [code, words] of [["idle", /nothing was used for 2 minutes/], ["changed", /panels on the console have changed/], ["no-right", /not operate/]]) {
      await ask(); await send(status());
      check(`status before notice ${code}: first only that it ended`, await p.innerText("#notice-text") === "Operating has ended.", await p.innerText("#notice"));
      await send(notice(code));
      check(`then the reason ${code}`, words.test(await p.innerText("#notice")), await p.innerText("#notice"));
    }
    await ask(); mock.got.length = 0;
    reply = () => [status({ rack: false, problem: "no-connection" })];
    await send(status({ rack: false, operating: true, problem: "no-connection" }));
    check("console lost while the program still counts us as operator: the page hands back", await p.mode() === "view/lost" && mock.got.some(msg => msg.t === "operate" && msg.v === false), mock.got);
  },

  async "Drawing"(check) {
    for (const [top, marks] of [[0, "0 5 10 15 20 30 40 50 60 70 ∞"], [10, "+10 +5 0 5 10 20 30 40 50 60 ∞"]]) {
      const p = await open("?demo&top=" + top);
      const scale = await p.evaluate(top => {
        const numbers = [...document.querySelector(".plate").querySelectorAll(".number")].slice(0, 11).map(e => [e.textContent, e.getAttribute("y") - 3.9]);
        /* The level the page speaks at a mark is the number printed there. At the middle one of
           the three lines the console's own table is 1 dB lower than the print. */
        const wrong = numbers.slice(0, -1).map(([text, y]) => [text, Axum.positionToDb((775 - y) / 258 * 1023, top)])
          .filter(([text, db]) => Math.abs(db - (text[0] === "+" ? +text : -text)) > (+text >= 50 ? 4 : 1.1));
        return { text: numbers.map(q => q[0]).join(" "), wrong };
      }, top);
      check(`scale with ${top} at the top: ${marks}`, scale.text === marks && !scale.wrong.length, scale);
      const centre = async v => {
        await p.evaluate(v => Axum.sim.set(1, 1104, v), v); await p.waitForTimeout(250);
        return p.evaluate(() => { const c = document.querySelector(".fader-cap").getBoundingClientRect(), q = document.querySelector(".plate").getBoundingClientRect(); return (c.top + c.height / 2 - q.top) / q.height * 1024; });
      };
      const [high, low] = [await centre(1023), await centre(0)];
      check("knob runs from 517 to 775", Math.abs(high - 517) < .6 && Math.abs(low - 775) < .6, [high, low]);
      if (top) continue;
      check("1440 x 900: the whole console without scrolling", await p.evaluate(() => document.querySelectorAll(".panel").length === 6 && document.querySelector("main").scrollWidth <= 1440 && document.documentElement.scrollHeight <= 900));
      const hits = await p.evaluate(() => {
        const bad = [];
        let beside = 0;
        for (const e of document.querySelectorAll(".panel :is(button, [role=slider])")) {
          const b = e.getBoundingClientRect();
          for (const [fx, fy] of [[.5, .5], [.2, .2], [.8, .2], [.2, .8], [.8, .8]]) if (!e.contains(document.elementFromPoint(b.x + b.width * fx, b.y + b.height * fy))) bad.push(e.getAttribute("aria-label"));
          if (e.classList.contains("sw") && document.elementFromPoint(b.x - 4, b.y + b.height / 2) === e && document.elementFromPoint(b.x + b.width / 2, b.bottom + 4) === e) beside++;
        }
        return { bad, beside, all: document.querySelectorAll(".panel .sw").length };
      });
      check("every control reacts at its own place, buttons also just beside it", !hits.bad.length && hits.beside === hits.all, hits);
      const wide = await p.evaluate(() => [...document.querySelectorAll(".panel .sw span")].filter(e => {
        const text = document.createRange();
        text.selectNodeContents(e);
        const t = text.getBoundingClientRect(), b = e.parentElement.getBoundingClientRect(), edge = e.parentElement.clientLeft * b.width / e.parentElement.offsetWidth;
        return t.width && (t.left < b.left + edge || t.right > b.right - edge || t.top < b.top + edge || t.bottom > b.bottom - edge);
      }).map(e => e.textContent));
      check("button texts stay on the flat middle of the button", !wide.length, wide);
    }
  },

  async "Who is looking"(check) {
    const mock = new Mock([me(), { t: "panels", v: [1, 2, 3, 4].map(n => ({ ...FADERS, n })) }, status(), set(1104, 512)]);
    const attach = async p => {
      await mock.attach(p);
      await p.route("**/login", route => route.fulfill({ contentType: "text/html", body: "login page" }));
    };
    const p = await open("", { mock: { attach }, viewport: { width: 900, height: 960 } });
    const send = async (...list) => { mock.send(...list); await p.waitForTimeout(200); };
    const fits = height => p.evaluate(height => document.documentElement.scrollHeight <= height, height);
    check("may only watch: no switch, no way to the management page", await p.isHidden("#mode") && await p.isHidden("#to-manage") && await p.innerText("#title") === "Radio Example");
    await p.press('button[aria-label="PFL, strip 1"], .sw'); await p.mouse.up();
    check("a button explains who can help, and sends nothing", /Ask a manager/.test(await p.innerText("#notice")) && !mock.sent().length, await p.innerText("#notice"));
    await send(me({ role: "operate" }));
    check("a new role shows without loading the page again", await p.isVisible("#mode") && await p.isHidden("#to-manage"));
    await send(me({ role: "manage" }));
    check("manager: switch and management page", await p.isVisible("#mode") && await p.locator("#to-manage").getAttribute("href") === "/manage");
    await p.click("#mode");
    await send({ t: "panels", v: [FADERS] }, status(), me({ role: "manage", station: "Radio Two", color: "#008800" }));
    check("another console: the question closes and the name and colour follow", await p.isHidden("#ask") && await p.innerText("#title") === "Radio Two" && await p.evaluate(() => document.documentElement.style.getPropertyValue("--brand")) === "#008800");
    await send(me({ role: "manage", color: "", demo: true }));
    await p.click("#me summary");
    check("the demo has no login: nothing to log out of, and no colour", await p.isHidden("#logout") && await p.isVisible("#to-manage") && await p.evaluate(() => document.documentElement.style.getPropertyValue("--brand")) === "");

    mock.first[0] = me({ name: "Robin" });
    await p.setViewportSize({ width: 390, height: 844 }); await p.reload(); await p.waitForTimeout(500);
    check("the panels fit under the bar with the name", await fits(844));
    await send(me({ role: "manage" }));
    check("a longer name and the switch later: the panels fit again", await fits(844) && await p.isVisible("#mode") && await p.innerText("#me summary") === "Robin van den Example");
    await p.click("#me summary");
    const menu = await p.locator(".me-menu").boundingBox();
    check("the menu fits on a phone", menu.x >= 0 && menu.x + menu.width <= 390, menu);
    await p.shot("me-390");
    mock.first[0] = me({ name: "Robin Jansen", role: "manage", station: "Radio Example" });
    await p.setViewportSize({ width: 600, height: 960 }); await p.reload(); await p.waitForTimeout(500);
    await p.click("#me summary"); await send(status({ busy: true }));
    check("another browser operates, so the bar is higher: menu and panels fit", (await p.locator(".me-menu").boundingBox()).x >= 0 && await fits(960));
    await p.shot("me-600");
    await mock.sockets.at(-1).close({ code: 4401 }); await p.waitForURL("**/login", { timeout: 3000 }).catch(() => {});
    check("not logged in any more: to the login page", p.url().endsWith("/login"), p.url());
  },

  async "Who else is there"(check) {
    const person = (name, operating = false, you = false) => ({ name, operating, you });
    const people = (...v) => ({ t: "people", v });
    const touch = (o, n = 1, v = "Eva") => ({ t: "touch", n, o, v });
    const tom = person("Tom", false, true), long = "Alexandra van der Example-Jansen";
    const MONITOR = { n: 2, kind: "monitor", title: "Monitor", configured: true };
    const mock = new Mock([me({ name: tom.name, role: "operate" }), people(tom), { t: "panels", v: [FADERS, MONITOR] }, label(1048, "PFL"), status(), set(1104, 700), set(1081, 500, 2)]);
    const p = await open("", { mock, clock: true });
    const send = async (...list) => { mock.send(...list); await p.waitForTimeout(80); };
    const tags = () => p.evaluate(() => [...document.querySelectorAll("[data-by]")].map(e => [e.getAttribute("aria-label") || e.className, e.dataset.by]));
    const eva = person("Eva", true), lisa = person("Lisa <b>");
    check("alone: no list", !await p.isVisible("#people summary") && await p.innerText("#status-sub") === "View only", await p.innerText("#status-sub"));
    await send(people(eva, lisa, tom), status({ busy: true }));
    check("three people, and who operates", await p.innerText("#people summary") === "3 people" && await p.innerText("#status-sub") === "Eva is operating", await p.innerText("#status-sub"));
    await p.click("#people summary");
    check("the list says who does what", same((await p.innerText("#people-list")).split("\n").filter(Boolean), ["Eva", "operating", "Lisa <b>", "watching", "Tom", "you"]), await p.innerText("#people-list"));
    await p.shot("people-1440");
    await send(people(eva, tom));
    check("somebody leaves while the list is open", await p.isVisible("#people-list") && await p.locator("#people-list li").count() === 2);
    await send(people(tom), status()); await send(people(eva, tom), status({ busy: true }));
    check("the list stays closed when someone returns", await p.isHidden("#people-list"));

    const FADER = "fader-cap", PFL = "PFL, strip 1";
    await send(touch(1108), set(1104, 600));
    check("a held fader has the name on its knob", same(await tags(), [[FADER, "Eva"]]), await tags());
    await p.clock.runFor(500); await send(touch(1108));
    await p.clock.runFor(600);                  // past the first touch, within a second of the repeat
    check("the repeat keeps the name on the fader", same(await tags(), [[FADER, "Eva"]]), await tags());
    await p.shot("touch-1440");
    await p.clock.runFor(500);
    check("and it goes a second after the repeat", same(await tags(), []), await tags());
    await send(touch(1048), touch(1032), touch(1024, 9));
    check("a tap and a turn show for a moment, an unknown panel is no problem", same(await tags(), [["Press encoder, strip 1", "Eva"], [PFL, "Eva"]]), await tags());
    await send({ t: "panels", v: [FADERS, MONITOR] }, status({ busy: true }), touch(1048));
    check("the panels are drawn again: the name is there", (await tags()).length === 1, await tags());
    await send(people(person("Eva"), person("Lisa", true), tom), touch(1048, 1, "Lisa"));
    check("somebody else takes over and presses the same button: the new name", same((await tags()).map(q => q[1]), ["Lisa"]), await tags());
    await send(people(person("Eva"), tom), touch(1048), status());
    check("a tap just before operating ends: the bar names nobody, the button does", await p.innerText("#status-sub") === "View only" && same((await tags()).map(q => q[1]), ["Eva"]), await tags());
    await p.clock.runFor(1100);
    check("and the name goes", same(await tags(), []), await tags());

    await send(people(eva, tom), status({ busy: true }));
    await p.click("#mode");
    check("the question says who operates", /^Eva is operating now/.test(await p.innerText("#ask-busy")), await p.innerText("#ask-busy"));
    await send(people(person("Eva"), person("Lisa", true), tom));
    check("somebody else takes over meanwhile: the question and the bar follow", /^Lisa/.test(await p.innerText("#ask-busy")) && await p.innerText("#status-sub") === "Lisa is operating", await p.innerText("#ask-busy"));
    mock.answer = () => [people(person("Eva"), person("Lisa"), { ...tom, operating: true }), status({ operating: true })];
    await p.click("#ask-ok"); await p.waitForTimeout(80);
    check("operating yourself", await p.innerText("#status-sub") === "You are operating the console", await p.innerText("#status-sub"));
    await send(people(eva, tom), status({ busy: true }), notice("taken-over"));
    check("the notice says who took over", /^Eva has taken over/.test(await p.innerText("#notice-text")), await p.innerText("#notice-text"));
    await send(people(person("Eva"), { ...tom, operating: true }), status({ busy: true }));
    check("yourself in another browser: not your own name", await p.innerText("#status-sub") === "Another browser is operating", await p.innerText("#status-sub"));

    await send(people(person(long, true), lisa, tom), status({ busy: true }), set(1104, 700), set(1081, 500, 2), touch(1108, 1, long), touch(1081, 2, long));
    check("a fader and a knob at the same time", same((await tags()).map(q => q[1]), [long, long]), await tags());
    await send(touch(1108, 1, long), touch(1081, 2, long), touch(1040, 1, long), touch(1055, 1, long));
    const cut = await p.evaluate(() => [...document.querySelectorAll("[data-by]")].filter(e => {
      const own = e.getBoundingClientRect(), plate = e.closest(".plate").getBoundingClientRect(), tag = getComputedStyle(e, "::before");
      const scale = plate.width / e.closest(".plate").offsetWidth, half = parseFloat(tag.width) * scale / 2;
      const middle = own.left + own.width / 2 + (new DOMMatrix(tag.transform).m41 + parseFloat(tag.width) / 2) * scale;
      return half < 20 || middle - half < plate.left - 1 || middle + half > plate.right + 1;
    }).map(e => [e.getAttribute("aria-label") || e.className, getComputedStyle(e, "::before").width, getComputedStyle(e, "::before").transform, e.style.getPropertyValue("--x")]));
    check("the names stay within their panel, also at its edges", (await tags()).length === 4 && !cut.length, [cut, await tags()]);
    await send(me(), people(person(long, true), person("Lisa"), person("Robin van den Example", false, true)));
    for (const width of [1024, 600, 430, 390, 360]) {
      await p.setViewportSize({ width, height: 844 }); await p.waitForTimeout(150);
      if (!await p.isVisible("#people-list")) await p.click("#people summary");
      const list = await p.locator("#people-list").boundingBox();
      check(`a long name at ${width}: the list and the page fit`, list.x >= 0 && list.x + list.width <= width && list.y >= 0 && list.y + list.height <= 844 && await p.evaluate(() => document.documentElement.scrollWidth <= innerWidth), list);
      await p.shot("people-" + width);
    }
    await mock.sockets.at(-1).close(); await p.waitForTimeout(100);
    check("connection lost: no list", await p.isHidden("#people"));
    await p.context().close();

    const list = [1, 2, 3, 4].map(n => ({ ...FADERS, n, title: `Modules ${4 * n - 3}-${4 * n}` })).concat({ ...MONITOR, n: 5 }, { n: 6, kind: "meter", title: "Meters", configured: true });
    const robin = me({ role: "operate" }), watching = person(robin.name, false, true), operating = { ...watching, operating: true };
    const busy = new Mock([], () => [people(operating), status({ operating: true })]);
    const q = await open("", { mock: busy, viewport: { width: 320, height: 740 } });
    busy.send(robin, people(watching), { t: "panels", v: list }, status()); await q.waitForTimeout(150);
    const room = () => q.evaluate(() => [document.querySelector("main").clientHeight - 16, document.querySelector(".panel").getBoundingClientRect().height].map(Math.round));
    const first = await room();
    busy.send(people(person(long, true), watching), status({ busy: true })); await q.waitForTimeout(150);
    const second = await room();
    check("320 x 740: the panels have the full height at once, and keep it when somebody else operates", first[0] === first[1] && same(second, first), [first, second]);
    await q.operate();
    const places = () => q.evaluate(() => [...document.querySelectorAll(".panel button, #mode")].map(e => { const r = e.getBoundingClientRect(); return [r.left, r.top].map(Math.round).join(); }).join(" "));
    for (const [width, height] of [[1366, 768], [360, 740]]) {
      await q.setViewportSize({ width, height }); await q.waitForTimeout(150);
      const alone = await places();
      busy.send(people(person(long), person("Lisa"), operating)); await q.waitForTimeout(150);
      const together = await places();
      busy.send(people(operating)); await q.waitForTimeout(150);
      check(`${width} x ${height}, somebody comes and goes while you operate: every button stays where it is`, await q.locator(".panel").count() === list.length && together === alone && await places() === alone);
    }
  },

  async "Management page"(check) {
    const p = await open("manage", { locale: "nl-NL" });
    const posts = [];
    p.on("request", r => { if (r.method() === "POST") posts.push([new URL(r.url()).pathname, r.postData()]); });
    const role = who => `form[id="people/${who}/role"]`, first = p.locator(".manage ul li", { hasText: "demo@example.org" });
    const press = async selector => { const loaded = p.waitForEvent("load"); await (selector ? p.click(selector) : p.keyboard.press("Enter")); await loaded; };
    check("in Dutch: the people, what they may and when they logged in", await p.innerText("h1") === "Beheer" && await p.locator(".manage ul li").count() === 3
      && await p.innerText(role("sam") + ' [aria-pressed="true"]') === "bedienen" && /^\d+ \S+ \d{4}/.test(await p.innerText("ol time >> nth=0")), await p.innerText("ol time >> nth=0"));
    check("the first manager has no buttons", await first.locator("button").count() === 0 && /Eerste beheerder/.test(await first.innerText()));
    check("the demo has its console from the program: no address to fill in", await p.locator("#console").count() === 0 && await p.locator("#station").count() === 1);
    await p.shot("manage-1440-nl");

    await p.fill("#station", "Typed");
    await press(role("alex") + ' button[value="operate"]');
    check("a role is one value, sent to its own address", same(posts, [["/manage/people/alex/role", "value=operate"]]), posts);
    const at = await p.locator(":target").boundingBox(), bar = await p.locator(".bar").boundingBox();
    check("the page comes back with the new role, says so and shows where", await p.innerText(role("alex") + ' [aria-pressed="true"]') === "bedienen" && await p.innerText(".saved") === "Opgeslagen."
      && await p.locator(":target").getAttribute("id") === "people/alex/role" && at.y >= bar.height && at.y + at.height <= 900, at);
    check("what was typed elsewhere did not ride along", await p.inputValue("#station") === "Radio Example");
    const focus = () => p.evaluate(() => `${document.activeElement.tagName} in ${document.activeElement.closest("form")?.id}`);
    const sent = await focus(); await p.keyboard.press("Tab");
    check("the focus is on the form that was sent, and the keyboard goes on there", sent === "FORM in people/alex/role" && await focus() === "BUTTON in people/alex/role", sent);

    await p.fill("#station", "Radio Twee"); await press();
    check("a setting is one value too", same(posts.at(-1), ["/manage/settings/station", "value=Radio+Twee"]) && await p.inputValue("#station") === "Radio Twee", posts.at(-1));
    await press('form[id="people/sam/blocked"] button');
    const sam = p.locator(".manage ul li", { hasText: "Sam Example" });
    check("blocking says so, offers to lift it and leaves the role alone", same(posts.at(-1), ["/manage/people/sam/blocked", "value=true"]) && /Geblokkeerd/.test(await sam.innerText())
      && await p.innerText('form[id="people/sam/blocked"]') === "Deblokkeren" && await p.innerText(role("sam") + ' [aria-pressed="true"]') === "bedienen", await sam.innerText());
    await p.evaluate(() => document.getElementById("station").removeAttribute("maxlength"));
    await p.fill("#station", "x".repeat(41)); await press();
    check("the program refuses what a browser let through: says so, nothing changed", /klopt niet/.test(await p.innerText(".bar .error")) && await p.isHidden(".saved") && await p.inputValue("#station") === "Radio Twee", await p.innerText(".bar"));

    /* The login page only shows up in a browser where nobody is logged in any more. */
    const other = await p.context().newPage();
    await other.route("**/login", route => route.fulfill({ contentType: "text/html", body: '<body class="login"><script src="/js/texts.js"></script><script src="/js/page.js"></script>' }));
    await p.fill("#station", "Left behind");
    const again = p.waitForEvent("load", { timeout: 3000 }).then(() => true, () => false);
    await other.goto(program.address + "login");
    check("the login page in another tab: this page loads again", await again && await p.inputValue("#station") === "Radio Twee");
    const mock = new Mock([me({ role: "watch" }), { t: "panels", v: [FADERS] }, status()]);
    const elsewhere = p.waitForEvent("load", { timeout: 3000 }).then(() => true, () => false);
    await mock.attach(other); await other.goto(program.address);
    check("somebody who is no manager in another tab: this page loads again", await elsewhere);

    /* The demo of a developer has no link, so this takes the line from the template. */
    const line = /<p class="version">.*/.exec(fs.readFileSync(path.join(__dirname, "../pages/manage.html"), "utf8"))[0];
    let running, latest, asked = 0;
    await p.route("**/manage", async route => {
      const response = await route.fetch();
      await route.fulfill({ response, body: (await response.text()).replace(/<p class="version">.*/, line.replace("{{.Version}}", running).replace(/{{.*?}}/g, "")) });
    });
    await p.route("https://api.github.com/**", route => { asked += route.request().url().endsWith("/repos/oszuidwest/zwfm-axumweb/releases/latest"); return route.fulfill({ status: latest ? 200 : 404, headers: { "access-control-allow-origin": "*" }, json: { tag_name: latest } }); });
    const notice = async (...now) => { [running, latest] = now; await p.goto(program.address + "manage"); await p.waitForTimeout(200); return p.locator(".version a:visible").allInnerTexts(); };
    check("tells about another release than this one", same(await notice("v1.0.0", "v1.1.0"), ["Er is een nieuwe versie: v1.1.0"]));
    check("nothing to tell: the same release, or none at all", same(await notice("v1.1.0", "v1.1.0"), []) && same(await notice("v1.1.0"), []) && asked === 3, asked);
    check("a trial version and a build of a developer do not ask", same(await notice("v1.2.0-beta.1", "v1.1.0"), []) && same(await notice("dev", "v1.1.0"), []) && asked === 3, asked);
    await p.unroute("**/manage");
    await p.goto(program.address + "manage"); await p.evaluate(() => document.querySelectorAll(".manage ul li + li").forEach(e => e.remove()));
    check("a list with one person shows", await p.locator(".manage ul li").isVisible());

    await p.setViewportSize({ width: 390, height: 844 }); await p.goto(program.address + "manage"); await p.waitForTimeout(300);
    check("fits on a phone", await p.evaluate(() => document.documentElement.scrollWidth <= 390));
    await p.shot("manage-390-nl");
    /* 192.0.2.1 is an address for examples. */
    const saved = await p.evaluate(() => fetch("/manage/settings/console", { method: "POST", body: new URLSearchParams({ value: "192.0.2.1" }) }).then(answer => answer.url));
    await p.goto(program.address); await p.waitForTimeout(3000);
    check("the demo never leaves its own console, whatever address is saved", saved.endsWith("/manage") && await p.evaluate(() => document.body.dataset.conn) === "ok");
  },

  async "Languages and names"(check) {
    for (const [locale, word, lang] of [["en-US", "Operating off", "en"], ["fr-FR", "Operating off", "en"], ["nl-BE", "Bediening uit", "nl"]]) {
      const p = await open("?demo", { locale });
      check(locale + ": " + word, await p.innerText("#mode-text") === word && await p.evaluate(() => document.documentElement.lang) === lang, await p.innerText("#mode-text"));
      await p.context().close();
    }
    const p = await open();
    check("both languages have the same texts", await p.evaluate(() => Object.keys(Axum.TEXTS.nl).join() === Object.keys(Axum.TEXTS.en).join()));
    check("every control has a name", await p.evaluate(() => [...document.querySelectorAll("button, [role=slider], input")].every(e => (e.getAttribute("aria-label") || e.innerText || e.textContent || e.labels?.[0]?.textContent || "").trim())));
    await p.context().close();
    const q = await open("?demo&meters=0");
    check("without a meter panel: no meters on the page", await q.locator(".meters").count() === 0 && await q.locator(".panel").count() === 5);
  },

  async "Layouts"(check) {
    const cases = [[1440, 900, ""], [1024, 768, ""], [1920, 1080, ""], [390, 844, ""], [1440, 900, "&faders=1"], [1024, 768, "&faders=1"], [1440, 900, "&faders=8"], [1024, 768, "&faders=8"], [1920, 1080, "&faders=8"],
      [1440, 900, "&monitors=0"], [1024, 768, "&faders=8&monitors=0&meters=0"], [1440, 900, "&faders=2&monitors=2"], [1440, 900, "&faders=3&unconfigured=2"], [1440, 900, "&faders=2&top=10"], [820, 1180, ""]];
    await Promise.all([0, 1].map(async half => {
      for (const [width, height, query] of cases.filter((_, i) => i % 2 === half)) {
        const p = await open("?demo" + query, { viewport: { width, height } });
        const size = await p.evaluate(() => [document.documentElement.scrollWidth, document.documentElement.scrollHeight]);
        check(`${width} x ${height} ${query || "default"}: no page scrolling`, size[0] <= width && size[1] <= height, size);
        await p.shot(width + query.replace(/[&=]/g, "-"));
        check(`${width} x ${height} ${query || "default"}: all panels shown`, await p.locator(".panel:visible").count() === await p.evaluate(() => Axum.sim.panels.length));
        const right = await p.evaluate(() => { document.querySelector("main").scrollLeft = 1e5; return [...document.querySelectorAll(".panel")].at(-1).getBoundingClientRect().right; });
        check(`${width} x ${height} ${query || "default"}: the last panel can be reached`, right <= width, right);
        await p.waitForTimeout(50);                // the browser lays out the meters after scrolling
        const times = await p.evaluate(() => [...document.querySelectorAll(".meters")].map(e => [e.innerText, [...e.querySelectorAll(".lcd")].every(lcd => lcd.scrollWidth <= lcd.clientWidth)]));
        check(`${width} x ${height} ${query || "default"}: all times of the meters show and fit`, times.every(([text, fits]) => fits && /Mic open +0:0\d\s*End +\d\d:00:00 30s/.test(text)), times);
        await p.context().close();
      }
    }));
  },
};

/* On its own, after the rest: the measurement says nothing with other pages at work. */
const last = {
  async "Meters"(check) {
    const p = await open();
    const gaps = await p.evaluate(() => new Promise(done => {
      const list = [];
      let before = performance.now();
      const frame = now => { list.push(now - before); before = now; if (list.length < 240) requestAnimationFrame(frame); else done(list.slice(5)); };
      requestAnimationFrame(frame);
    }));
    gaps.sort((a, b) => a - b);
    const slow = gaps[Math.floor(gaps.length * .99)];
    check(`smooth: 99% of the frames within ${slow.toFixed(1)} ms`, slow < 34, slow);
    await p.shot("1440-meters");
  },
};

(async () => {
  const began = Date.now();
  if (SHOTS) fs.mkdirSync(SHOTS, { recursive: true });
  program = await startProgram();
  browser = await chromium.launch({ ignoreDefaultArgs: ["--hide-scrollbars"] });

  let passed = 0, failed = 0;
  const run = async ([name, part]) => {
    const lines = [];
    const check = (what, ok, extra = "") => { if (ok) passed++; else failed++; lines.push((ok ? "  ok    " : "  FAIL  ") + what + (ok ? "" : "  " + JSON.stringify(extra))); };
    try { await part(check); } catch (error) { check("part stopped", false, error.message); }
    console.log([name, ...lines].join("\n"));
  };
  await Promise.all(Object.entries(parts).map(run));
  await Promise.all(browser.contexts().map(ctx => ctx.close()));
  await Promise.all(Object.entries(last).map(run));
  await run(["All pages", check => check("no errors", !errors.length, errors)]);

  await browser.close();
  program.stop();
  console.log(`${passed} passed, ${failed} failed, ${((Date.now() - began) / 1000).toFixed(0)} s`);
  process.exitCode = failed ? 1 : 0;
})();
