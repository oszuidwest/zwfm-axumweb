"use strict";
/* Settings, people and the login history, for managers. */
{
  const { t } = Axum;
  const $ = id => document.getElementById(id);
  const NO_COLOR = "#cfd1d4";                  // a colour field cannot be empty; this is the colour of the bar
  const el = (tag, parent, text = "") => { const e = document.createElement(tag); e.textContent = text; parent?.append(e); return e; };
  const format = new Intl.DateTimeFormat(Axum.language, { dateStyle: "medium", timeStyle: "short" });
  const when = text => format.format(new Date(text));
  const say = text => { $("message").textContent = text; };

  const inputs = [...$("settings").querySelectorAll("input")];
  let held;                                    // the last answer
  async function ask(path = "", change) {
    const answer = await fetch("/api/manage" + path, change && { method: "PATCH", body: JSON.stringify(change) }).catch(() => null);
    if ([401, 403].includes(answer?.status)) return location.replace("/");   // logged out, or no manager
    const data = answer?.ok && await answer.json().catch(() => null);
    if (data) held = data;
    if (held && !(data && path.startsWith("/users/"))) show(held, path, data && change);   // a saved role is already on the page
    say(!data ? Axum.sentence("save", answer?.status) : change ? t("saved") : "");
  }

  function show({ settings, users, logins }, path, sent) {
    for (const i of inputs) {
      const value = settings[i.name] || (i.type === "color" ? NO_COLOR : "");
      if (i.value === (sent?.[i.name] ?? i.defaultValue)) i.value = value;   // a field that somebody is changing keeps their text
      i.defaultValue = value;
    }
    if (path === "/settings") return;          // a role may just have been changed
    $("users").replaceChildren(...users.map(person));
    $("logins").replaceChildren(...logins.map(l => {
      const row = el("li");
      el("time", row, when(l.time));
      el("span", row, l.name).title = l.email;
      return row;
    }));
  }

  function person(user) {
    const row = el("tr");
    const name = el("td", row);
    el("strong", name, user.name);
    el("small", name, user.email);
    const role = el("select", el("td", row));
    for (const r of ["watch", "operate", "manage"]) el("option", role, t("role." + r)).value = r;
    role.value = user.role;
    const blocked = el("input", el("td", row));
    blocked.type = "checkbox";
    blocked.checked = user.blocked;
    role.setAttribute("aria-label", t("role") + " " + user.name);
    blocked.setAttribute("aria-label", t("blocked") + " " + user.name);
    role.disabled = blocked.disabled = user.fixed;
    if (user.fixed) el("small", role.parentNode, t("fixed"));
    const change = what => ask("/users/" + encodeURIComponent(user.id), what);
    role.onchange = () => change({ role: role.value });
    blocked.onchange = () => change({ blocked: blocked.checked });
    el("td", row, when(user.last_login));
    return row;
  }

  /* Only what was changed here: another manager may have changed the rest. */
  $("settings").onsubmit = event => {
    event.preventDefault();
    if (!held) return ask();
    const changed = inputs.filter(i => i.value !== i.defaultValue);
    ask("/settings", Object.fromEntries(changed.map(i => [i.name, i.type === "color" && i.value === NO_COLOR ? "" : i.value])));
  };
  document.onvisibilitychange = () => { if (!document.hidden) ask(); };   // somebody else may have logged in, in another tab
  ask();
}
