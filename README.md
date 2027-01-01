# zwfm-axumweb

[![CI](https://github.com/oszuidwest/zwfm-axumweb/actions/workflows/ci.yml/badge.svg)](https://github.com/oszuidwest/zwfm-axumweb/actions/workflows/ci.yml)

Shows a D&R Axum radio console in the browser and lets one person at a time operate it: faders, buttons, displays and the monitor panel. It also shows the meters and the red lights. If the console does not fit on the screen, you swipe to the rest of it. People log in with their Microsoft account. It runs in Docker on a Linux computer.

It reads from the console which panels there are and what the buttons are called. It only reads from the console's database.

## Try it without a console

```sh
docker run --rm -p 127.0.0.1:8094:8094 -e AXUMWEB_LISTEN=:8094 ghcr.io/oszuidwest/zwfm-axumweb -demo
```

Open http://127.0.0.1:8094. This is a simulated console inside the program; nothing leaves your computer. It has no login, and you see the page as a manager does.

## Use it with your console

You need a Linux computer with Docker and Docker Compose that can reach the console, an organization in Microsoft Entra ID, and an address with https for the page, such as `https://axum.example.org`. The steps below use a Cloudflare tunnel for that address, with a domain that is on Cloudflare.

1. Register an application in the [Entra admin center](https://entra.microsoft.com), for accounts in your organization only. Add the platform *Mobile and desktop applications* with the redirect URI `https://axum.example.org/login/callback`. People can log in at the addresses that have a redirect URI there, and nowhere else. The platform *Web* does not work: there Microsoft asks for a client secret or a certificate, and the program has neither.
2. Make a tunnel in the Cloudflare dashboard and copy its token. It is the long code in the installation command that Cloudflare shows; you do not need to run that command.
3. Put [docker-compose.yml](docker-compose.yml) and [.env.example](.env.example) in a folder on the computer. Rename `.env.example` to `.env` and fill it in.
4. Start it with `docker compose up -d`.
5. Add a route to the tunnel in the Cloudflare dashboard: a published application with the hostname `axum.example.org` and the service URL `http://127.0.0.1:8094`.
6. Log in as the first manager, open *Manage* and fill in the address of the console.

With another reverse proxy, leave `cloudflared` out of `docker-compose.yml` and send the https address to `http://127.0.0.1:8094`. The proxy must pass on WebSocket connections, and the host name unchanged, because the program sends people back from Microsoft to the name that their browser asked for.

The management page tells when there is a new version. To update, run `docker compose pull` and `docker compose up -d`. The settings, people and login history are in the volume `data`, not encrypted, and stay.

For monitoring, `/status` answers without a login: `{"console":true,"problem":"","version":"v1.0.0"}`. It answers as long as the program runs, so let your monitoring look for `"console":true`: then the program can operate the panels, or at least one of them if the console has not loaded them all yet.

Other programs, such as the control of a camera, can read the faders with their buttons, and the red lights. They cannot operate anything. Put a key of at least 32 characters in `AXUMWEB_STATE_KEY` in `.env`, run `docker compose up -d` again and let the other program send that key along:

```sh
curl -H "Authorization: Bearer <key>" https://axum.example.org/state
```

The answer is described in [docs/protocol.md](docs/protocol.md#state-for-other-programs). Without a key in `.env` this address does not exist.

Operating is live: a fader you move in the browser moves on the air. Do the first test at a quiet moment.

**The panels only show live values if functions are assigned to the software panels on your console.** You do that in the web interface of the console, under *Surface configuration*. A panel without functions stays empty, and the page says so. If the original Windows program has been used with your console, it has already copied the layout of the hardware panels.

The program looks for new or changed panels on the console every minute. If something changed it connects again and operating stops, because a button may do something else from then on.

On the console, the MambaNet server for UDP must be on: *IP/Clock configuration* in its web interface. It is on by default.

The computer must reach the console on UDP port 34848 and on TCP port 5432, its database. The program always sends from local port 34849. The gateway of the console has room for 999 clients, does not free the place of a client that returns from another port, and crashes when the list is full. If the console is off, the page stays up and the program keeps trying; the reason is in its log.

## People

Everybody in your organization who logs in may watch, guests included. A manager decides who may do more:

| Role | May |
| --- | --- |
| watch | see the console |
| operate | also operate it |
| manage | also change the settings and the roles, and see who logged in and when |

A change holds within a few seconds, also for somebody who is operating, and the page of that person follows by itself. A manager can block a person. The first manager is set with `AXUMWEB_ADMIN` and cannot be changed on the page, so there is always one.

You stay logged in for 24 hours after the last use, and for 30 days at most. When the program restarts, everybody logs in again. Logging out does not log you out of Microsoft itself.

The program keeps the last 500 logins. It does not record who pressed what.

## Operating

- Every browser starts view-only. One browser operates at a time; another one can take over.
- Everybody who is logged in sees the names of the others who have the page open, who operates, and what that person holds.
- Operating stops after 2 minutes without an operation, and when the browser or the console drops out. It normally takes less than 10 seconds to notice that. Holding a button counts as operating. If the browser stops responding during that, operating stops within 2 seconds.
- A button that was held is released when operating stops. If the console dropped out, that happens after reconnecting, and only if the button is still on there.
- `docker compose stop` releases held buttons, if the console can be reached and is not just back from a failure. `docker kill` does not.

## Known limits

- One computer can run it for one console only, because the local port is fixed.
- Run it once per console, and not together with the original Windows program: to the console both are the same panels.
- A login holds for one address. Somebody who opens the page under another name or IP address logs in again there, if that address has a redirect URI at Microsoft.
- The management page shows what was saved when it opened. Every *Save* and every button saves that one thing and shows the page again, also with what another manager changed meanwhile. Text typed in another field without saving it is gone then.
- Disabling an account at Microsoft only holds at the next login. Block that person under *Manage* as well.
- Without internet nobody can log in. Whoever is logged in can go on, if the address of the page still works.
- If the computer crashes or the network fails before a held button is released, the button can stay as it was while held. Look at the console itself before you press it again: pressing an *On* button that is off can put a microphone on air.
- If the engine of the console restarts within 4 seconds while a button is held, releasing that button can switch a module on.
- The console does not know who moves a fader. The browser and the desk can work against each other; the last movement wins.
- It knows fader and monitor panels with firmware 1 or 2, and meter panels with firmware 8. Other versions are left out.
- The card reader of the monitor panel is left out on purpose. So are the settings of the selected module and the small meters on the meter panel.

## Development

`go run . -demo` starts the simulated console, with `/state` if `AXUMWEB_STATE_KEY` is set. `AXUMWEB_LISTEN` sets where the program listens, instead of on `127.0.0.1:8094`. Without `-demo` it keeps its data in `axumweb.json` in the current folder. To try the login on your own computer, add the redirect URI `http://localhost:8094/login/callback`, set the first three `AXUMWEB_` variables of `.env.example` in your shell, run `go run .` and open http://localhost:8094.

`go test -race ./...` runs the tests; they use the fake console in `lab/rack` and the fake Microsoft login in `lab/entra`. `bun install` and `bun run lint` check the JavaScript and CSS of the page with Biome.

How the parts fit together is in [docs/protocol.md](docs/protocol.md).

## License

[GPL-2.0-only](LICENSE). The fake console follows the programs that run on an Axum, copyright 2009 D&R Electronica Weesp B.V. The names and numbers of the panel objects are those of D&R's Windows program, because the console expects them. This is an independent program. Axum and MambaNet are names of D&R.
