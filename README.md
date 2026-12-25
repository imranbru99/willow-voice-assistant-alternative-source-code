<p align="center"><img src="web/static/icon.svg" width="72" alt="Signalbox logo"></p>

# Signalbox: Willow alternative in Go

**A self-hosted server for a fleet of voice devices.** Signalbox lets your devices in, sends them their settings, turns speech into text with the services you choose, and passes every command to the right place. It is one Go program with a web panel, a documented device protocol and a device simulator.

![Latest calls with the time of every stage, and the devices of two groups](docs/screenshots/line.jpg)

> **Signalbox has no firmware.** It does not speak the protocol of Willow devices and was not tested with Willow hardware. Use it with devices you program yourself, or start with the included simulator.

## What it does

- **Joining with approval.** A device sends a short code and shows two words. A manager compares them and lets it in. A blocked device is refused from its next request, and a command already on its way is not carried out.
- **Settings in steps.** Every change to a profile becomes a version. Try it on one device, then on 10, 25 or 50 percent, then on all. When a device in the trial reports a problem, all return to the last good version.
- **Speech services with a fallback.** Connect OpenAI-compatible speech-to-text and text-to-speech services. If one is slow or fails, the next one answers. A service that fails three times in a row rests for a minute.
- **Routes for commands.** Send a sentence to a web address, Home Assistant, a language model or a fixed reply. Routes are checked in order and can depend on words, device group and time of day.
- **Time per stage.** Each call shows how long hearing, acting and speaking took, and which service failed.
- **A bench for speech services.** Compare services with your own recordings by share of wrong words and delay.
- **Recordings only when you allow it.** They are off by default, set per device group, and deleted after the number of days you choose. Listening is written to the activity log.

Joining, settings, routes with typed text and the simulator work without any speech service.

## Screens

| Settings sent out in steps | One call, stage by stage |
| --- | --- |
| ![Versions of a settings profile, with one on trial](docs/screenshots/profile.jpg) | ![A call where the first speech service failed and the second answered](docs/screenshots/call.jpg) |

| Comparing speech services | Which route a sentence takes, and why |
| --- | --- |
| ![Wrong words and delay of two services](docs/screenshots/bench.jpg) | ![Five routes with the reason why each one fits or not](docs/screenshots/try.jpg) |

| One device | Routes |
| --- | --- |
| ![State and settings of one device](docs/screenshots/device.jpg) | ![Routes in the order in which they are checked](docs/screenshots/routes.jpg) |

| Public site | On a phone |
| --- | --- |
| ![Home page](docs/screenshots/home.jpg) | <img src="docs/screenshots/mobile.jpg" width="260" alt="The panel on a phone"> |

The screenshots show the demo workspace. Its calls and the comparison are sample data, and the sample recordings were made with espeak-ng.

## Try it with the simulator

Start the server as shown under [Quick start](#quick-start), open **Devices → Add devices** and create a code. Then:

```bash
go run ./cmd/simulator -server http://127.0.0.1:8080 -code ABCD-EFGH -name "Test device" -text "what time is it"
```

The simulator prints its check word and waits until you approve it. Use `-wav command.wav` to send a recording, `-loop 30s` to keep fetching settings, and `-broken 2` to pretend that version 2 of the settings does not work. It keeps its device key in `simulator.json`.

## Device protocol

| Request | Purpose |
| --- | --- |
| `POST /device/v1/enrol` | Join with a code, receive the device key and check word |
| `GET /device/v1/status` | Waiting or active |
| `GET /device/v1/settings` | Current settings, with `ETag` and 304 |
| `POST /device/v1/report` | Version in use, or a problem with it |
| `POST /device/v1/talk` | Send speech as WAV or raw PCM |
| `POST /device/v1/text` | Send a sentence the device recognised itself |
| `GET /device/v1/calls/{id}/speech` | The spoken answer as WAV, for five minutes |

```bash
curl -X POST http://127.0.0.1:8080/device/v1/talk -H "Authorization: Bearer $DEVICE_KEY" \
  -H "Content-Type: audio/wav" --data-binary @command.wav

{"call": 81, "status": "answered", "text": "What time is it?", "route": "Clock",
 "reply": "It is 09:12.", "speech": "/device/v1/calls/81/speech"}
```

Sound is limited to 2 MB, 45 seconds of upload time and the longest recording from the profile. The full description is on the `/docs` page of your installation.

Settings that look like passwords, tokens or keys are refused, because every device in a group can read its settings. Keys of speech services and routes stay on the server, are stored encrypted and are never shown again.

## Business features in every workspace

| Area | What is included |
| --- | --- |
| Public site | Home, features, pricing, about, FAQ, blog, contact, status, API docs, terms, privacy, sitemap |
| Accounts | Sign-up, sign-in, password reset, device list, rate limits |
| Teams | Several workspaces per user, email invitations, seat limits |
| Billing | Plans with enforced limits, invoices, manual payment approval, Stripe Checkout with signed webhooks |
| Support | Ticket threads between customers and staff |
| API | REST API, scoped keys (read-only or read and write), 120 requests a minute per key |
| Data | Search, filters and CSV export in every module |
| Administration | Users, workspaces, invoices, support desk, messages, blog, email log, audit log, settings |
| Live updates | Notifications over server-sent events |

## Roles

| Role | Access |
| --- | --- |
| Owner | Everything in the workspace, including plan and payments |
| Manager | Devices, groups, settings profiles, speech services, team, API keys, model connection, activity log |
| Editor | Routes, trying sentences and recordings, the bench, listening to stored recordings |
| Viewer | Read and export, without listening to recordings |
| Support (platform) | Users and workspaces (read), tickets, contact messages |
| Administrator (platform) | The whole installation |

## Quick start

You need Go 1.27 or newer, or Docker.

```bash
git clone https://github.com/imranbru99/willow-voice-assistant-alternative-source-code.git
cd willow-voice-assistant-alternative-source-code
go run . -demo
```

Open http://127.0.0.1:8080 and sign in with `owner@demo.test` and `demo-pass-2026`. The same password works for `admin@`, `support@`, `manager@`, `editor@` and `viewer@demo.test`. The `-demo` flag is for local testing only.

### Production

```bash
cp .env.example .env
# set BASE_URL, ADMIN_EMAIL and ADMIN_PASSWORD in .env
docker compose up -d --build
```

Put a reverse proxy with HTTPS in front of port 8080 and set `TRUST_PROXY=true` in `.env`, so that limits count each visitor and not the proxy. The proxy has to add the visitor's address to `X-Forwarded-For`, and port 8080 should be reachable only through it. Back up the `data` volume: it holds the database and the encryption key.

## Connecting a language model

A language model is optional. Only routes with the target **Language model** use it, for example to answer questions that no other route understands. Any service with an OpenAI-compatible chat API can be used. Speech services are separate: add them under **Speech services** with an address, a model and a key.

Set it for the whole server with `LLM_BASE_URL`, `LLM_API_KEY` and `LLM_MODEL`, or per workspace under **Settings**. Keys are stored encrypted with AES-GCM.

To let workspaces use a model on a private address, set `ALLOW_PRIVATE_NETWORK=true`. It is off by default so that users cannot reach your internal network.

## Technology

- Go with the standard library HTTP server, router and templates
- SQLite in WAL mode through a pure Go driver, so there is no CGO and no separate database
- Server-rendered pages with a small amount of plain JavaScript, no front-end build step
- One binary with every template and asset embedded
- PBKDF2 password hashing, cross-origin request protection, content security policy, private-address blocking for outgoing requests

```
main.go              start-up and shutdown
internal/platform    accounts, roles, billing, support, administration, module engine
internal/agent       model client and network safety
internal/app         devices, settings, speech, routes, bench
cmd/simulator        a voice device without hardware
web                  templates, styles, scripts
```

Run the checks with `go vet ./... && go test ./...`.

## Known limits

- There is no firmware, no wake word detection on the server and no support for the Willow protocol.
- Speech services, Home Assistant and web requests were tested with stand-in servers, not with the real products. Test yours with **Test now** and the bench.
- Spoken answers must be WAV. Other formats from a speech service are refused.
- Speech is sent as one recording after the person has finished, not as a live stream.
- One server process per database. SQLite suits small and medium teams, not multi-server clusters.
- Paid plans last one month and are renewed by a new payment. There is no automatic card renewal.
- The Docker files are provided as a starting point and were not run in the release checks.
- Stripe and email need your own accounts and keys. Test them with your credentials before launch.
- The terms and privacy pages are templates and need legal review.

## License

[MIT](LICENSE)

Signalbox is an independent project. It is not affiliated with or endorsed by Willow, Home Assistant or OpenAI. Their names belong to their owners and are used only to describe compatibility and purpose.

## Contact

Built and maintained by **Imran Ahmed**. For custom development, installation, integrations or a tailored version of this project:

- Contact: https://imrandev.bd/contact
- Website: https://imrandev.bd
- GitHub: https://github.com/imranbru99
