// Package app contains the product modules.
package app

import "github.com/imranbru99/willow-voice-assistant-alternative-source-code/internal/platform"

// Brand is the product description used on every page.
var Brand = platform.Brand{
	Name: "Signalbox", Tagline: "The server side of your voice devices",
	Description: "Signalbox is a self-hosted server for a fleet of voice devices. It enrols them, rolls out their settings in steps, turns speech into text through your own services, sends commands to the right place and shows how long every stage took.",
	Repo:        "https://github.com/imranbru99/willow-voice-assistant-alternative-source-code",
	Features: []platform.Feature{
		{Icon: "mic", Title: "Speech gateway", Text: "Devices send short recordings. Signalbox passes them to your speech services in order and moves on to the next when one fails or is too slow."},
		{Icon: "shield", Title: "Enrolment with approval", Text: "A device asks to join with a code and shows a check word. A manager compares it and lets the device in. Blocking works from the next request."},
		{Icon: "layers", Title: "Settings in steps", Text: "Every change is a version. Send it to one device, a tenth, half or all. If a device reports a problem, everyone returns to the last good version."},
		{Icon: "share", Title: "Command routes", Text: "An ordered list decides where a sentence goes: a fixed reply, a web request, Home Assistant or a language model."},
		{Icon: "chart", Title: "Measuring bench", Text: "Run your own recordings through every connected service and compare word errors and delay."},
		{Icon: "clock", Title: "Time per stage", Text: "Each call is drawn as a line from hearing to speaking, so you see at once which part is slow."},
	},
	FAQ: []platform.QA{
		{Q: "Do I need speech services to start?", A: "No. Enrolment, settings, routes with typed text and the simulator work without them. To understand spoken commands, connect any service with an OpenAI-compatible transcription address, on your own machine or hosted."},
		{Q: "Does it include firmware?", A: "No. Signalbox is the server. The device protocol is a few HTTP requests and is described in the documentation. A simulator written in Go shows every step."},
		{Q: "Does it work with Willow hardware?", A: "Not directly. Willow firmware speaks its own protocol, which is not implemented here, and no Willow device was tested. Your firmware or a small bridge has to use the Signalbox protocol."},
		{Q: "Are recordings stored?", A: "Only when you allow it for a group, and only for the number of days you set. Everything else is dropped as soon as the text is known."},
		{Q: "Can a device see my service keys?", A: "No. Keys stay encrypted on the server. Devices receive only their settings, and Signalbox refuses to store settings that look like a password or key."},
	},
	Plans: []platform.Plan{
		{Key: "free", Name: "Halt", Blurb: "For a bench and a few prototypes.", Limits: map[string]int64{"calls": 1000, "seats": 2, "devices": 5}, Perks: []string{"1,000 calls a month", "5 devices", "2 seats"}},
		{Key: "team", Name: "Junction", Blurb: "For a building or a small product.", Price: 4900, Limits: map[string]int64{"calls": 50000, "seats": 15, "devices": 100}, Perks: []string{"50,000 calls a month", "100 devices", "15 seats"}},
		{Key: "org", Name: "Terminus", Blurb: "For many sites and customers.", Price: 24900, Limits: map[string]int64{"calls": -1, "seats": -1, "devices": -1}, Perks: []string{"Unlimited calls", "Unlimited devices", "Unlimited seats"}},
	},
	Nav: []platform.NavItem{
		{Href: "/app/devices", Label: "Devices", Icon: "cpu", Min: "viewer"}, {Href: "/app/groups", Label: "Groups", Icon: "folder", Min: "viewer"}, {Href: "/app/profiles", Label: "Settings profiles", Icon: "layers", Min: "viewer"}, {Href: "/app/routes", Label: "Routes", Icon: "share", Min: "viewer"}, {Href: "/app/services", Label: "Speech services", Icon: "mic", Min: "viewer"}, {Href: "/app/calls", Label: "Calls", Icon: "list", Min: "viewer"}, {Href: "/app/bench", Label: "Bench", Icon: "chart", Min: "viewer"},
	},
	Metrics: map[string]string{"calls": "calls"},
	Post: platform.Post{Title: "Find the slow stage first", Summary: "A voice device feels slow for one reason at a time.",
		Body: "When an answer takes three seconds, people blame the microphone, the network or the model, in no particular order. Often only one of them is slow.\n\nMeasure each stage on its own: recording, turning speech into text, finding the command, doing it and speaking the answer. Repeat the same sentence ten times and look at the middle value and at the worst one. Repair the largest number and measure again.\n\nSignalbox shows the time for each stage. Change one setting on one device first, and only then on all of them."},
	About:     []string{"In a signal box, one person sees every train on the line and sets each switch by hand. We wanted the same view for voice devices: who is connected, where a sentence went and where it waited.", "Signalbox is for people who build their own voice hardware or look after many devices in one place, and who want to choose every service behind them."},
	DocsIntro: "Connect your own voice devices, send phrases through the routes and read calls from other systems.",
}
