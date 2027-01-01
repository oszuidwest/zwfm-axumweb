# How the parts fit together

The program works with a D&R Axum that has fader or monitor panels with firmware 1 or 2, or meter panels with firmware 8. A manager fills in the address of the console on the page. The program finds the panels, their firmware versions and the button texts itself, and then shows the live state.

## Packages

The protocol itself is in [mambanet-go](https://github.com/oszuidwest/mambanet-go), called `mambanet` below: the codec, and nodes with their own objects.

| Package | Task | Knows |
| --- | --- | --- |
| `internal/panel` | object tables of the panels | `mambanet` |
| `internal/discover` | reads from the console's database which panels there are | nothing else |
| `internal/bridge` | the one connection to the console (UDP), the nodes and the last known state | `mambanet`, `panel`, and the type `discover.Panel` |
| `internal/access` | login with Microsoft, roles, the settings of a manager and their file | nothing else |
| `internal/web` | HTTP, WebSocket, who operates, releasing buttons, the management page | `access`, `panel`, and the interface `Surface` below |
| `lab/rack` | a fake console for tests and for `-demo` | the codec of `mambanet`, `panel`, and the type `discover.Panel` |

`lab/rack` is written from the C source without looking at the node of `mambanet`, so that one misreading cannot end up on both sides. It does share the object tables of `panel`: a test there compares them byte for byte with the original ones, except three objects of the card reader that the original announces wrongly.

## Finding the panels

`discover.Read` asks the database of the console once and returns a `discover.Panel` for every hardware panel that has a software counterpart.

The hardware products 7, 8 and 26 have the software products 1000, 1002 and 1003, with the same unique id. The console sends live values only to a software panel that has functions assigned. If it has none, `Configured` is false, the page says so, and the bridge does not announce that panel. The console stores a row in its database for every new panel that announces itself, and we want to cause as few writes there as possible.

On the website of the console the panels stand under a node of this program, `7FFF:4157:0001` with the name *Axumweb*. The original Windows program has `0001:03E9:0001`, *Surface software*. The console remembers the parent of a panel. To move panels that it knew before, click *Refresh* at each active software panel under *System*, *MambaNet node overview* there, while this program runs.

`Labels` come from the software panel if it is configured, otherwise from the hardware panel. `Title` is made from the module numbers of a fader panel, otherwise it is the name of the hardware panel, or its kind and unique id if it has no name. A space in a label may become a line break on the page. If the console's database misses a table or column that the query needs, the log says that its software is too old.

`Top` is the console setting "Fader top level". It is 10 minus `global_config.level_reserve`, which is 0 or 10. The marks next to the fader depend on it: 0, 5, 10, 15, 20, 30, 40, 50, 60, 70, ∞ below 0 dB, or the same marks 10 dB higher.

The session is read only from the login on, and the console stops a query after 5 seconds. That way a mistake in a query cannot change the console's configuration.

## Interface between web and bridge

The interface is `Surface` in [surface.go](../internal/bridge/surface.go), with the types `Panel`, `Update` and `State`. The codes of `State.Problem` are below, under [WebSocket](#websocket).

The bridge remembers which buttons (State sensors with value 1) are still pressed. If the console goes away, it waits after reconnecting for the value of that same button and sends a release only if that value is not 0. It does so as soon as it hears from the console, from about 2 seconds after all panels got their addresses: before that the console may repeat an old message, and it ignores a release for a panel it has not loaded yet. A console that restarted never saw the press and would switch a module on at a release, which is why the value must not be 0. Only when somebody presses the same button on the console at that very moment, the late release can switch it on. No value within 10 seconds means no release. If only another panel loses its address, the console is still there and the release goes out at once. The web side remembers per browser which buttons are pressed, and sends the release itself when that browser disappears or stops operating.

## WebSocket

Address `/ws`. Without the session of somebody who is logged in, the program closes the connection at once with code 4401, and the page goes to the login. It does the same when a session ends. The program always sends a JSON list of messages per frame, the browser always one message per frame.

Program to browser:

| Message | Meaning |
| --- | --- |
| `{"t":"me","name":"Robin","role":"operate","station":"Radio Example","color":"#1f56c8","demo":false}` | first message after connecting, and again when one of these changes: who is looking and with which role, and the name and colour of the station. `demo`: there is no login |
| `{"t":"people","v":[{"name":"Eva","operating":true,"you":false},{"name":"Robin","operating":false,"you":true}]}` | who has the page open, after `me` and after a change; before a `status` or `notice` in the same frame. A person with more than one browser is in the list once. `you`: the person of this browser |
| `{"t":"panels","v":[{"n":1,"kind":"fader","title":"Modules 1-4","configured":true,"top":0}]}` | the panels, after `me` |
| `{"t":"label","n":1,"o":1056,"v":"PFL"}` | fixed text of a button, after `panels` |
| `{"t":"status","rack":true,"operating":false,"busy":true,"problem":""}` | after a change; quick changes are combined. `operating`: this browser operates. `busy`: another browser operates. `problem`: empty or a code, see below |
| `{"t":"set","n":1,"o":1104,"v":512}` | value from the console, a number or a text |
| `{"t":"touch","n":1,"o":1108,"v":"Eva"}` | to every browser except the one that operates: that person uses this control. It comes again with every repeat of a held button or touched fader. A movement of a fader itself gives none. The page shows the name there for a second |
| `{"t":"notice","v":"busy"}` | only to the browser it is about: why operating was refused or has ended. A newer notice can replace one that was not sent yet |
| `{"t":"alive"}` | every 2 seconds, so the page notices a connection that died silently |

The program sends codes and the page holds the sentences, in every language it knows. Details such as addresses and error messages go to the log.

| Code | In | Meaning |
| --- | --- | --- |
| `no-address-set` | problem | no address of the console is filled in |
| `searching` | problem | looking for the console |
| `not-found` | problem | the panels could not be read from the database of the console; the program keeps trying |
| `no-panels` | problem | no software panel that the program knows has functions assigned on the console |
| `no-connection` | problem | the panels are known, but there is no contact with the console |
| `no-address` | problem | the console answers but gives at least one panel no address; part of its software may have stopped |
| `loading` | problem | the panels have an address, the engine is still loading them |
| `other-program` | problem | another program uses these panels |
| `no-right` | notice | this person may watch, but not or no longer operate |
| `busy` | notice | another browser operates and `takeover` was not asked |
| `taken-over` | notice | another browser has taken over |
| `idle` | notice | operating ended because nothing was operated |
| `changed` | notice | operating ended because the panels or the address of the console changed |
| `no-console` | notice | the panels cannot be operated now |

Browser to program:

| Message | Meaning |
| --- | --- |
| `{"t":"operate","v":true,"takeover":false}` | ask to operate. `takeover` takes over from another browser |
| `{"t":"operate","v":false}` | stop operating |
| `{"t":"sensor","n":1,"o":1104,"v":512}` | button 1 pressed or 0 released, fader 0 to 1023, encoder a signed step. While a button is held, the browser repeats the 1 every half second. Without a repeat for 1.5 seconds the program releases it and ends operating |

Rules:

- A browser is always view-only after connecting, also after reconnecting.
- `rack:false` makes all values stale and ends operating. The page shows that. When the console is back, everyone starts view-only.
- A `sensor` from a view-only browser is ignored and logged.
- A request to operate is answered with a `status` with `operating:true`, or with a `notice`.
- Operating ends after 2 minutes without a `sensor`, and when the connection is lost. A pressed button counts as operating.
- After a new `panels` message, all labels and values follow again.
- A browser that stops answering is released within 10 seconds.
- The program checks every few seconds whether the person behind a connection may still watch and operate. Somebody who was blocked or logged out is disconnected with code 4401; without the right to operate, operating ends with `no-right`. A new role follows in a `me` message, so the page needs no other source for who is looking.
- The card objects of the monitor panel (1086 to 1088) never go to the browser or the log.

## Login, rights and settings

Package `access` lets people in with the authorization code flow of OpenID Connect, with PKCE, for one Microsoft tenant. It is a public client: there is no client secret. The state, the nonce and the PKCE verifier of a login under way are in a cookie, so only the browser that began can finish. The program checks the issuer, the audience, the expiry and the nonce of the ID token. It does not check the signature, because the token comes straight from the token endpoint over TLS (OpenID Connect Core 3.1.3.7, point 6).

An account is recognised by its object ID (`oid`), which never changes. The name and the account name (`preferred_username`) can change and are only shown.

A session is a random cookie. Sessions are only in memory. They end after 24 hours without a request or an open page, and after 30 days in any case.

| Address | Who | What |
| --- | --- | --- |
| `GET /login`, `/login/start`, `/login/callback`, `POST /logout` | everybody | logging in and out |
| `GET /status` | everybody | for monitoring: `console`, the problem code and the version. `console` is true when there is contact with the console, all panels that are set up have an address, at least one of them is loaded and no other program uses them |
| `GET /state` | other programs with the key | what the panels show, see below. Without `AXUMWEB_STATE_KEY` this address does not exist |
| `GET /`, `/ws` | everybody who is logged in | the console page, and over `/ws` all that it shows |
| `GET /manage` | managers | the management page: settings, people and login history |
| `POST /manage/{name}` | managers | one change: the form field `value` for the value with that name |

| Name | Value |
| --- | --- |
| `settings/console` | `192.0.2.10`, a name, or one of them with a port; empty for none |
| `settings/station` | `Radio Example`, 40 characters at most |
| `settings/color` | `#1f56c8` |
| `people/{id}/role` | `watch`, `operate` or `manage` |
| `people/{id}/blocked` | `true` or `false` |

The program fills in the login and the management page itself (`internal/web/pages`). The management page keeps nothing in the browser: every form on it holds one value and sends it to the address with its name, so a change cannot touch anything else. The answer sends the browser back to `/manage`: to the form of the change, such as `/manage#people/{id}/role`, or with `?problem=invalid` or `?problem=failed`. The page it then gets shows everything as it is at that moment.

`Store.Set` of `internal/access` is the only way to change a value. It decides in the same step whether the maker of the change is a manager and whether the value can be right. Changes from the page of another site are refused.

The address of the page is no setting. The program sends people back from Microsoft to `https://` plus the host name that their browser asked for, and Microsoft only accepts the redirect URIs that are registered with the application. The cookies carry the `__Host-` prefix, so a browser returns them to that host name only: a web site that points a name of its own at the program finds nobody logged in there. Only a browser on the computer itself, at `localhost` or a loopback address, goes without https.

A new address is one line in `routes` of `internal/web`, in the group that says who may have it: without a login, logged in, or managers.

## State for other programs

`GET /state` with the header `Authorization: Bearer` and the key of `AXUMWEB_STATE_KEY` answers with what the console sent last. Ask again for a newer state. A missing or wrong key gets status 401.

```json
{
  "console": true,
  "problem": "",
  "red_lights": [true, false, null, null, null, null, null, null],
  "strips": [
    {"panel": "Modules 1-4", "display": ["Mod 1", "Mic 1"], "open": true, "on": ["PGM", "ON"]},
    {"panel": "Modules 1-4", "display": ["Mod 2", "Mic 2"], "open": false, "on": ["PGM"]}
  ]
}
```

| Field | Meaning |
| --- | --- |
| `console`, `problem` | as in `/status`. Without the console the two lists are empty. It takes about 4 seconds to notice that the console is gone |
| `red_lights` | red light 1 to 8 of the meter panel. Empty without a meter panel that is set up; with a second one its eight follow |
| `strips` | the four strips of every fader panel that is set up, in the order of the page. The example shows two. Find a strip by its `panel` and its place in that panel: the place in the whole list changes when the panels on the console change. Two panels for the same modules have the same name, and can have their strips in another order |
| `display` | the two lines of the display. What they show is a setting of the console |
| `open` | the fader stands where the console counts a module as open: above about -80 dB. It follows only the position. After steps of the encoder just around that limit, or for a fader that controls a bus instead of a module, the console can decide otherwise. It says nothing about the *On* button |
| `on` | texts of the buttons that are on for the console, whatever their colour. A button without a text is left out |

A red light or `open` is `null` as long as the console has not sent it: for a moment after it comes back, and longer when it has no function on the console. Do not take `null` for off or closed.

If a position of a module fader gets lost, `open` keeps the old value until the next position arrives. The page has the same limit.
