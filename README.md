# zwfm-axumweb

[![CI](https://github.com/oszuidwest/zwfm-axumweb/actions/workflows/ci.yml/badge.svg)](https://github.com/oszuidwest/zwfm-axumweb/actions/workflows/ci.yml)

Shows a D&R Axum radio console in the browser and lets one person at a time operate it: faders, buttons, displays and the monitor panel. It is one program without installation, for Windows, Linux and macOS.

You only give it the address of the console. It reads from the console which panels there are and what the buttons are called. It only reads from the console's database.

## Try it without a console

```sh
axumweb -demo
```

Open http://127.0.0.1:8094. This is a simulated console inside the program; nothing leaves your computer. The password to operate is `demo`.

## Use it with your console

1. Copy `config.example.json` to `config.json`, in the folder from which you start the program.
2. Fill in the address of your console. Leave the password empty at first: then the program can only show, not operate.
3. Start the program and open http://127.0.0.1:8094.
4. Do the panels show the right state? Then set a password and start the program again.

Operating is live: a fader you move in the browser moves on the air. Do the first test at a quiet moment.

**The panels only show live values if functions are assigned to the software panels on your console.** You do that in the web interface of the console, under *Surface configuration*. A panel without functions stays empty, and the page says so. If the original Windows program has been used with your console, it has already copied the layout of the hardware panels.

The program looks for new or changed panels on the console every minute. If something changed it connects again and operating stops, because a button may do something else from then on.

| Setting | Default | Meaning |
| --- | --- | --- |
| `console` | none | IP address or name of the console |
| `listen` | `127.0.0.1:8094` | where the page is served. The default is this computer only |
| `password` | empty | needed to operate. Empty means view-only |

On the console, the MambaNet server for UDP must be on: *IP/Clock configuration* in its web interface. It is on by default.

The computer must reach the console on UDP port 34848 and on TCP port 5432, its database. The program always sends from local port 34849. The gateway of the console has room for 999 clients, does not free the place of a client that returns from another port, and crashes when the list is full. If the console is off, the page stays up and the program keeps trying; the reason is in its log.

Another settings file: `axumweb -config other.json`.

## Operating

- Every browser starts view-only. One browser operates at a time; another one can take over with the password.
- Operating stops after 2 minutes without an operation, and when the browser or the console drops out. It normally takes less than 10 seconds to notice that. Holding a button counts as operating. If the browser stops responding during that, operating stops within 2 seconds.
- A button that was held is released when operating stops. If the console dropped out, that happens after reconnecting, and only if the button is still on there.
- Always stop the program with Ctrl+C or by closing its window. It then releases held buttons, if the console can be reached.

## Known limits

- One computer can run it for one console only, because the local port is fixed.
- Run it once per console, and not together with the original Windows program: both use the same identity on the console.
- The page only opens with an IP address, a name without dots or a name that ends in `.local`. That keeps an ordinary web site from reading the console through your browser.
- The page and the password travel unencrypted. Only change `listen` on a network you trust.
- The password is readable in `config.json`. Protect that file.
- If the computer crashes or loses power while a button is held, that button stays on. Press it once, on the desk or on the page, to switch it off.
- If the network fails at the very moment you release a button, it can stay on. The page shows that once the console is back; press it once.
- If the engine of the console restarts within 4 seconds while a button is held, releasing that button can switch a module on.
- The console does not know who moves a fader. The browser and the desk can work against each other; the last movement wins.
- It knows fader and monitor panels with firmware 1 or 2. Other versions are left out.
- Meter panels are not supported yet and are left out. The card reader of the monitor panel is left out on purpose.

## Development

`./build.sh` makes the programs in `dist/`. `go test -race ./...` runs the tests; they use the fake console in `lab/rack` and need no real one.

How the parts fit together is in [docs/protocol.md](docs/protocol.md).

## License

[GPL-2.0-only](LICENSE). The fake console follows the programs that run on an Axum, copyright 2009 D&R Electronica Weesp B.V. The names and numbers of the panel objects are those of D&R's Windows program, because the console expects them. This is an independent program. Axum and MambaNet are names of D&R.
