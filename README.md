# zwfm-axumweb

[![CI](https://github.com/oszuidwest/zwfm-axumweb/actions/workflows/ci.yml/badge.svg)](https://github.com/oszuidwest/zwfm-axumweb/actions/workflows/ci.yml)

Shows a D&R Axum radio console in the browser and lets one person at a time operate it: faders, buttons, displays and the monitor panel. People log in with their Microsoft account. It is one program without installation, for Windows, Linux and macOS.

It reads from the console which panels there are and what the buttons are called. It only reads from the console's database.

## Try it without a console

```sh
axumweb -demo
```

Open http://127.0.0.1:8094. This is a simulated console inside the program; nothing leaves your computer. It has no login, and you see the page as a manager does.

## Use it with your console

You need an address with https for the page, such as `https://axum.example.org`, and an organization in Microsoft Entra ID.

1. Register an application in the [Entra admin center](https://entra.microsoft.com), for accounts in your organization only. Add the platform *Web* with the redirect URI `https://axum.example.org/login/callback`, and make a client secret. People can log in at the addresses that have a redirect URI there, and nowhere else.
2. Set the variables below and start the program on a computer that can reach the console.
3. Let your reverse proxy or tunnel send the https address to `http://127.0.0.1:8094`. It must pass the host name on unchanged, because the program sends people back from Microsoft to the name that their browser asked for.
4. Log in as the first manager, open *Manage* and fill in the address of the console.

To try it on one computer without https, add the redirect URI `http://localhost:8094/login/callback` and open http://localhost:8094.

| Variable | Default | Meaning |
| --- | --- | --- |
| `AXUMWEB_TENANT_ID` | required | directory (tenant) ID of your organization |
| `AXUMWEB_CLIENT_ID` | required | application (client) ID |
| `AXUMWEB_CLIENT_SECRET` | required | client secret |
| `AXUMWEB_ADMIN` | required | object ID of the first manager: in the Entra admin center under *Users*, on the page of that person |
| `AXUMWEB_LISTEN` | `127.0.0.1:8094` | where the program listens |
| `AXUMWEB_DATA` | `axumweb.json` | file in which the program keeps the settings, people and login history |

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
- Operating stops after 2 minutes without an operation, and when the browser or the console drops out. It normally takes less than 10 seconds to notice that. Holding a button counts as operating. If the browser stops responding during that, operating stops within 2 seconds.
- A button that was held is released when operating stops. If the console dropped out, that happens after reconnecting, and only if the button is still on there.
- Always stop the program with Ctrl+C or by closing its window. It then releases held buttons, if the console can be reached.

## Known limits

- One computer can run it for one console only, because the local port is fixed.
- Run it once per console, and not together with the original Windows program: both use the same identity on the console.
- A login holds for one address. Somebody who opens the page under another name or IP address logs in again there, if that address has a redirect URI at Microsoft.
- The management page shows what was saved when it opened. Every *Save* and every button saves that one thing and shows the page again, also with what another manager changed meanwhile. Text typed in another field without saving it is gone then.
- Disabling an account at Microsoft only holds at the next login. Block that person under *Manage* as well.
- Without internet nobody can log in. Whoever is logged in can go on, if the address of the page still works.
- Between the proxy and the program the connection is not encrypted. Run them on the same computer.
- The data file holds names and account names. On Linux and macOS only the user that runs the program can read it.
- If the computer crashes or loses power while a button is held, that button stays on. Press it once, on the desk or on the page, to switch it off.
- A button can stay on if the network fails as you release it, or if a manager changes the address while the console is away with a button held. Look at the console itself and press the button once if it is still on.
- If the engine of the console restarts within 4 seconds while a button is held, releasing that button can switch a module on.
- The console does not know who moves a fader. The browser and the desk can work against each other; the last movement wins.
- It knows fader and monitor panels with firmware 1 or 2. Other versions are left out.
- Meter panels are not supported yet and are left out. The card reader of the monitor panel is left out on purpose.

## Development

`./build.sh` makes the programs in `dist/`. `go test -race ./...` runs the tests; they use the fake console in `lab/rack` and the fake Microsoft login in `lab/entra`.

How the parts fit together is in [docs/protocol.md](docs/protocol.md).

## License

[GPL-2.0-only](LICENSE). The fake console follows the programs that run on an Axum, copyright 2009 D&R Electronica Weesp B.V. The names and numbers of the panel objects are those of D&R's Windows program, because the console expects them. This is an independent program. Axum and MambaNet are names of D&R.
