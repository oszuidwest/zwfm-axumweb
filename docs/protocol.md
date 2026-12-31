# How the parts fit together

The program works with a D&R Axum that has fader or monitor panels with firmware 1 or 2. A station gives it one thing: the address of the console. The program finds the panels, their firmware versions and the button texts itself, and then shows the live state.

## Packages

The protocol itself is in [mambanet-go](https://github.com/oszuidwest/mambanet-go), called `mambanet` below: the codec, and nodes with their own objects.

| Package | Task | Knows |
| --- | --- | --- |
| `internal/panel` | object tables of the panels | `mambanet` |
| `internal/discover` | reads from the console's database which panels there are | nothing else |
| `internal/bridge` | the one connection to the console (UDP), the nodes and the last known state | `mambanet`, `panel` |
| `internal/web` | HTTP, WebSocket, who operates, releasing buttons | only the interface `Surface` below |
| `lab/rack` | a fake console for tests and for `-demo` | only the codec of `mambanet` |

`lab/rack` is written from the C source without looking at the node of `mambanet`, so that one misreading cannot end up on both sides.

## Finding the panels

```go
package discover

// Panel is one hardware panel that has a software counterpart.
type Panel struct {
	Kind       string            // "fader", "monitor" or "meter"
	Unique     uint16            // unique id, the same for hardware and software panel
	Firmware   byte              // firmware major version, decides the object table; 0 if the console does not know it
	Title      string            // for example "Modules 1-4"
	Name       string            // in the database, of the software panel or else of the hardware panel
	Configured bool              // the software panel has functions assigned on the console
	Labels     map[uint16]string // button text per object
	Top        int               // level at the top of the faders in dB: 0 or 10
}

// Read asks the console's database once. It only reads.
func Read(ctx context.Context, host string) ([]Panel, error)
```

The hardware products 7, 8 and 26 have the software products 1000, 1002 and 1003, with the same unique id. The console sends live values only to a software panel that has functions assigned. If it has none, `Configured` is false, the page says so, and the bridge does not announce that panel. The console stores a row in its database for every new panel that announces itself, and we want to cause as few writes there as possible.

`Labels` come from the software panel if it is configured, otherwise from the hardware panel. `Title` is made from the module numbers of a fader panel, otherwise it is the name of the hardware panel, or its kind and unique id if it has no name. A space in a label may become a line break on the page. If the console's database misses a table or column that the query needs, the log says that its software is too old.

`Top` is the console setting "Fader top level". It is 10 minus `global_config.level_reserve`, which is 0 or 10. The marks next to the fader depend on it: 0, 5, 10, 15, 20, 30, 40, 50, 60, 70, ∞ below 0 dB, or the same marks 10 dB higher.

The session is read only from the login on, and the console stops a query after 5 seconds. That way a mistake in a query cannot change the console's configuration.

## Interface between web and bridge

```go
package bridge

// Panel is one panel as the browser sees it. N is its number in all messages.
type Panel struct {
	N          int    `json:"n"`
	Kind       string `json:"kind"` // "fader", "monitor" or "meter"
	Title      string `json:"title"`
	Configured bool   `json:"configured"`
	Top        int    `json:"top"` // level at the top of the faders in dB: 0 or 10
}

// Update is a value the console sent for one object. Value is a float64 or a string.
type Update struct {
	Panel  int
	Object uint16
	Value  any
}

// State is sent on every change. When Rack turns false all earlier values are stale;
// after it turns true the bridge sends every value again.
type State struct {
	Rack    bool
	Problem string // empty, or one of the codes below
}

// Surface is what the web package needs. *Bridge implements it.
type Surface interface {
	Panels() []Panel
	// Subscribe calls f with the state and all known values first, then with changes.
	// While f is busy, changes are combined: only the newest state and values count.
	// Calls are ordered and never concurrent; f must not block. cancel stops the calls.
	Subscribe(f func(State, []Update)) (cancel func())
	// Sensor sends an operation to the console. It checks object, direction and range.
	// It fails when the console is not connected; nothing is queued for later.
	Sensor(panel int, object uint16, value float64) error
}
```

The bridge remembers which buttons (State sensors with value 1) are still pressed. If the console goes away, it waits after reconnecting for the value of that same button and sends a release only if that value is not 0. A console that restarted never saw the press and would switch a module on at a release, so a late release may switch something off, never on. No value within 10 seconds means no release. The web side remembers per browser which buttons are pressed, and sends the release itself when that browser disappears or stops operating.

## WebSocket

Address `/ws`, only with the session of somebody who is logged in; without one the answer is 401. The program always sends a JSON list of messages per frame, the browser always one message per frame.

Program to browser:

| Message | Meaning |
| --- | --- |
| `{"t":"panels","v":[{"n":1,"kind":"fader","title":"Modules 1-4","configured":true,"top":0}]}` | first message after connecting |
| `{"t":"label","n":1,"o":1056,"v":"PFL"}` | fixed text of a button, after `panels` |
| `{"t":"status","rack":true,"operating":false,"busy":false,"problem":""}` | after a change; quick changes are combined. `operating`: this browser operates. `busy`: another browser operates. `problem`: empty or a code, see below |
| `{"t":"set","n":1,"o":1104,"v":512}` | value from the console, a number or a text |
| `{"t":"notice","v":"busy"}` | only to the browser it is about: why operating was refused or has ended. A newer notice can replace one that was not sent yet |
| `{"t":"alive"}` | every 2 seconds, so the page notices a connection that died silently |

The program sends codes and the page holds the sentences, in every language it knows. Details such as addresses and error messages go to the log.

| Code | In | Meaning |
| --- | --- | --- |
| `no-address-set` | problem | no manager has filled in the address of the console yet |
| `searching` | problem | looking for the console |
| `not-found` | problem | the console or its database cannot be reached; the program keeps trying |
| `no-panels` | problem | no software panel has functions assigned on the console |
| `no-connection` | problem | the panels are known, but there is no contact with the console |
| `no-address` | problem | the console answers but gives the panels no address; part of its software may have stopped |
| `loading` | problem | the panels have an address, the engine is still loading them |
| `other-program` | problem | another program uses these panels |
| `no-right` | notice | this person may watch, but not or no longer operate |
| `busy` | notice | another browser operates and `takeover` was not asked |
| `taken-over` | notice | another browser has taken over |
| `idle` | notice | operating ended because nothing was operated |
| `changed` | notice | operating ended because the panels on the console changed |
| `no-console` | notice | there is no contact with the console, so nobody can operate now |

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
- The program checks every few seconds whether the person behind a connection may still watch and operate. Somebody who was blocked or logged out is disconnected; without the right to operate, operating ends with `no-right`.
- The card objects of the monitor panel (1086 to 1088) never go to the browser or the log.

## Login, rights and settings

Package `access` lets people in. The login is the authorization code flow of OpenID Connect at Microsoft, with PKCE, for one tenant. The state, the nonce and the PKCE secret of a login under way are in a cookie, so only the browser that began can finish. The program gets the ID token straight from Microsoft over TLS and checks the issuer, the audience, the expiry and the nonce. It does not check the signature, which OpenID Connect Core allows for a token that comes straight from the token endpoint (3.1.3.7, point 6).

An account is recognised by its object ID (`oid`), which never changes. The name and the account name (`preferred_username`) are only shown, except that the account name decides who the first manager is.

A session is a random cookie. Sessions are only in memory. They end after 24 hours without a request or an open page, and after 30 days in any case.

| Address | Who | What |
| --- | --- | --- |
| `GET /login`, `/login/start`, `/login/callback`, `POST /logout` | everybody | logging in and out |
| `GET /`, `/ws`, `/api/me` | everybody who is logged in | the page, the console, your own name and role |
| `GET /api/manage` | managers | settings, people and login history |
| `PUT /api/manage/settings` | managers | `{"console":"192.0.2.10","station":"Radio Example","color":"#1f56c8"}` |
| `PUT /api/manage/users/{id}` | managers | `{"role":"watch","blocked":false}`; the roles are `watch`, `operate` and `manage` |

Every address answers only under the host name of `AXUMWEB_URL`, and changes from the page of another site are refused.
