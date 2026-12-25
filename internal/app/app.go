package app

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/imranbru99/willow-voice-assistant-alternative-source-code/internal/platform"
)

type (
	// Row is a database record.
	Row = platform.Row
	ctx = platform.Ctx
)

//go:embed samples
var samples embed.FS

const schema = `
CREATE TABLE IF NOT EXISTS device_keys(hash TEXT PRIMARY KEY, device_id INTEGER NOT NULL UNIQUE);
CREATE TABLE IF NOT EXISTS joins(code TEXT PRIMARY KEY, workspace_id INTEGER NOT NULL, group_id INTEGER NOT NULL, uses INTEGER NOT NULL, created_by INTEGER NOT NULL, expires_at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS versions(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL, profile_id INTEGER NOT NULL, n INTEGER NOT NULL, settings TEXT NOT NULL, note TEXT NOT NULL DEFAULT '', created_by INTEGER NOT NULL, created_at INTEGER NOT NULL, UNIQUE(profile_id,n));
CREATE TABLE IF NOT EXISTS calls(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL, device_id INTEGER NOT NULL DEFAULT 0, device TEXT NOT NULL, group_id INTEGER NOT NULL DEFAULT 0, source TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'running', heard TEXT NOT NULL DEFAULT '', route TEXT NOT NULL DEFAULT '', reply TEXT NOT NULL DEFAULT '', audio_ms INTEGER NOT NULL DEFAULT 0, ms INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS ix_calls ON calls(workspace_id,id);
CREATE INDEX IF NOT EXISTS ix_calls_dev ON calls(device_id,id);
CREATE TABLE IF NOT EXISTS stages(id INTEGER PRIMARY KEY AUTOINCREMENT, call_id INTEGER NOT NULL REFERENCES calls(id) ON DELETE CASCADE, kind TEXT NOT NULL, name TEXT NOT NULL, ms INTEGER NOT NULL, ok INTEGER NOT NULL, note TEXT NOT NULL DEFAULT '');
CREATE INDEX IF NOT EXISTS ix_stages ON stages(call_id);
CREATE TABLE IF NOT EXISTS sounds(id INTEGER PRIMARY KEY AUTOINCREMENT, call_id INTEGER NOT NULL REFERENCES calls(id) ON DELETE CASCADE, kind TEXT NOT NULL, data BLOB NOT NULL, created_at INTEGER NOT NULL, expires_at INTEGER NOT NULL, UNIQUE(call_id,kind));
CREATE INDEX IF NOT EXISTS ix_sounds ON sounds(expires_at);
CREATE TABLE IF NOT EXISTS clips(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL, text TEXT NOT NULL, lang TEXT NOT NULL DEFAULT '', ms INTEGER NOT NULL, data BLOB NOT NULL, created_by INTEGER NOT NULL, created_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS ix_clips ON clips(workspace_id,id);
CREATE TABLE IF NOT EXISTS trials(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL, status TEXT NOT NULL DEFAULT 'queued', note TEXT NOT NULL DEFAULT '', total INTEGER NOT NULL DEFAULT 0, services TEXT NOT NULL, created_by INTEGER NOT NULL, created_at INTEGER NOT NULL, done_at INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS ix_trials ON trials(workspace_id,id);
CREATE TABLE IF NOT EXISTS results(id INTEGER PRIMARY KEY AUTOINCREMENT, trial_id INTEGER NOT NULL REFERENCES trials(id) ON DELETE CASCADE, service TEXT NOT NULL, want TEXT NOT NULL, got TEXT NOT NULL DEFAULT '', edits INTEGER NOT NULL DEFAULT 0, words INTEGER NOT NULL DEFAULT 0, ms INTEGER NOT NULL DEFAULT 0, error TEXT NOT NULL DEFAULT '');
CREATE INDEX IF NOT EXISTS ix_results ON results(trial_id);
`

type service struct {
	a     *platform.App
	rest  *resting
	slots chan struct{} // comparisons that may run at once
}

func newService(a *platform.App) *service {
	return &service{a: a, rest: &resting{m: map[int64]*health{}}, slots: make(chan struct{}, 8)}
}

// Setup registers modules, pages and background work.
func Setup(bg context.Context, a *platform.App) error {
	s := newService(a)
	for _, m := range s.modules() {
		if err := a.AddResource(m); err != nil {
			return err
		}
	}
	if _, err := a.DB.Exec(schema); err != nil {
		return err
	}
	if _, err := a.DB.Exec("UPDATE trials SET status='failed',note='Interrupted by a restart.' WHERE status='running'; UPDATE calls SET status='failed' WHERE status='running'"); err != nil {
		return err
	}
	s.routes()
	s.deviceRoutes()
	s.benchRoutes()
	a.Dashboard = s.line
	a.Starter = s.starter
	a.Every(bg, time.Second, s.nextTrial)
	a.Every(bg, time.Minute, func(context.Context) { s.tidy(platform.Now()) })
	return nil
}

// CallDays is how long the text of calls is kept.
const CallDays = 90

// tidy removes what has reached its time limit.
func (s *service) tidy(now int64) {
	_, _ = s.a.DB.Run("DELETE FROM sounds WHERE expires_at<=?", now)
	_, _ = s.a.DB.Run("DELETE FROM calls WHERE created_at<?", now-CallDays*86400)
	_, _ = s.a.DB.Run("DELETE FROM joins WHERE expires_at<=? OR uses<=0", now)
	_, _ = s.a.DB.Run("DELETE FROM device_keys WHERE device_id NOT IN (SELECT id FROM devices)")
}

var (
	clock   = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d$`)
	secrety = regexp.MustCompile(`(?i)(pass(word|wd|phrase)?|secret|token|api_?-?key|private_?-?key|credential|bearer|auth)`)
)

func (s *service) modules() []*platform.Resource {
	return []*platform.Resource{
		{Key: "devices", Title: "Devices", Singular: "device", Write: "manager", NoCreate: true, Order: "status='pending' DESC,name", Desc: "Every device that asked to join. Only approved devices can send anything.", Show: s.device, Fields: []platform.Field{
			{Name: "name", Label: "Name", Type: "text", Required: true, List: true},
			{Name: "group_id", Label: "Group", Type: "ref", Ref: "groups", List: true, Help: "The group decides about settings, routes and recordings."},
			{Name: "status", Label: "Status", Type: "select", Options: []string{"pending", "active", "blocked"}, Default: "pending", Required: true, List: true},
			{Name: "place", Label: "Place", Type: "text", List: true},
			{Name: "check_word", Label: "Check word", Type: "text", Internal: true},
			{Name: "hardware", Label: "Hardware", Type: "text", Internal: true, List: true},
			{Name: "software", Label: "Software", Type: "text", Internal: true, List: true},
			{Name: "applied_profile", Label: "Profile in use", Type: "number", Internal: true},
			{Name: "applied", Label: "Settings version in use", Type: "number", Internal: true},
			{Name: "problem", Label: "Reported problem", Type: "text", Internal: true},
			{Name: "seen_at", Label: "Last contact", Type: "number", Internal: true},
		}, Saved: func(c *ctx, id int64, _ bool) { s.a.Hub.Publish(topic(c.WSID()), "fleet", Row{"id": id}) }},
		{Key: "groups", Title: "Groups", Singular: "group", Write: "manager", Order: "name", Desc: "Devices that share settings and rules, such as one building or one product.", Fields: []platform.Field{
			{Name: "name", Label: "Name", Type: "text", Required: true, List: true},
			{Name: "profile_id", Label: "Settings profile", Type: "ref", Ref: "profiles", List: true},
			{Name: "record", Label: "Keep recordings", Type: "bool", List: true, Help: "Off: a recording is dropped as soon as its text is known. Tell the people nearby before you turn this on."},
			{Name: "keep_days", Label: "Delete recordings after days", Type: "number", Default: "7", List: true, Help: "1 to 90. A shorter time also applies to recordings that are already stored."},
			{Name: "note", Label: "Note", Type: "textarea"},
		}, Check: func(_ *ctx, r Row) error {
			if r.I("keep_days") < 1 || r.I("keep_days") > 90 {
				return platform.UserError("Recordings can be kept for 1 to 90 days.")
			}
			return nil
		}, Saved: func(c *ctx, id int64, isNew bool) {
			if !isNew {
				_, _ = s.a.DB.Run("UPDATE sounds SET expires_at=MIN(expires_at,created_at+86400*(SELECT keep_days FROM groups WHERE id=?1)) WHERE kind='in' AND call_id IN (SELECT id FROM calls WHERE group_id=?1 AND workspace_id=?2)", id, c.WSID())
			}
		}},
		{Key: "profiles", Title: "Settings profiles", Singular: "settings profile", Write: "manager", Order: "name", Desc: "What devices should do. Each change becomes a version that you send out in steps.", Show: s.profile, Fields: []platform.Field{
			{Name: "name", Label: "Name", Type: "text", Required: true, List: true},
			{Name: "wake_word", Label: "Wake word", Type: "text", Default: "hey signal", Required: true, List: true},
			{Name: "language", Label: "Language", Type: "text", Default: "en", Required: true, List: true, Help: "Two letters such as en, de or bn. It is also passed to the speech service."},
			{Name: "volume", Label: "Volume", Type: "number", Default: "60", List: true, Help: "0 to 100"},
			{Name: "mic_gain", Label: "Microphone gain", Type: "number", Default: "14", Help: "0 to 30"},
			{Name: "silence_ms", Label: "End of speech after milliseconds of silence", Type: "number", Default: "700", Help: "200 to 3000"},
			{Name: "max_seconds", Label: "Longest recording in seconds", Type: "number", Default: "10", Help: "2 to 30. The server refuses longer recordings."},
			{Name: "speak", Label: "Speak answers", Type: "bool", Help: "Off: devices receive text only."},
			{Name: "extra", Label: "More settings", Type: "textarea", Help: "One per line, like led_brightness = 40. Names and values that look like passwords or keys are refused, because every device can read its settings."},
			{Name: "stable", Label: "Version for everyone", Type: "number", Internal: true, List: true},
			{Name: "candidate", Label: "Version on trial", Type: "number", Internal: true},
			{Name: "share", Label: "Share of devices on trial", Type: "number", Internal: true},
			{Name: "halted", Label: "Stopped because", Type: "text", Internal: true},
		}, Check: checkProfile, Saved: s.newVersion},
		{Key: "routes", Title: "Routes", Singular: "route", Order: "rank,id", Desc: "Checked from top to bottom. The first route that fits gets the sentence.", Fields: []platform.Field{
			{Name: "name", Label: "Name", Type: "text", Required: true, List: true},
			{Name: "rank", Label: "Position", Type: "number", Default: "10", List: true, Help: "Lower numbers are checked first."},
			{Name: "fits", Label: "Fits when the sentence", Type: "select", Options: []string{"contains", "starts_with", "is_exactly", "is_anything"}, Default: "contains", Required: true, List: true},
			{Name: "phrases", Label: "Phrases", Type: "textarea", List: true, Help: "One per line or separated by commas. Case and punctuation do not matter."},
			{Name: "group_id", Label: "Only this group", Type: "ref", Ref: "groups", List: true},
			{Name: "from_time", Label: "From", Type: "text", Help: "Optional, like 08:00, in the time zone of the person who made the route."},
			{Name: "to_time", Label: "To", Type: "text", Help: "Optional, like 18:00"},
			{Name: "target", Label: "Send to", Type: "select", Options: []string{"fixed_reply", "web_request", "home_assistant", "language_model"}, Default: "fixed_reply", Required: true, List: true},
			{Name: "text", Label: "Reply or instructions", Type: "textarea", Help: "The fixed reply, or instructions for the language model. Replies can use {time}, {date}, {rest}, {device} and {group}."},
			{Name: "address", Label: "Address", Type: "url", Help: "For web requests the full address, for Home Assistant its base address such as https://home.example.com."},
			{Name: "token", Label: "Access token", Type: "secret", Help: "Sent as a bearer token. Stored encrypted and never shown again."},
			{Name: "carry_on", Label: "When it fails, try the next route", Type: "bool"},
			{Name: "status", Label: "Status", Type: "select", Options: []string{"active", "paused"}, Default: "active", Required: true, List: true},
		}, Check: s.checkRoute},
		{Key: "services", Title: "Speech services", Singular: "speech service", Write: "manager", Order: "kind,rank,id", Desc: "Addresses with an OpenAI-compatible audio interface. They are tried in order.", Show: s.speechService, Fields: []platform.Field{
			{Name: "name", Label: "Name", Type: "text", Required: true, List: true},
			{Name: "kind", Label: "Does", Type: "select", Options: []string{"hears", "speaks"}, Default: "hears", Required: true, List: true, Help: "Hears: speech to text. Speaks: text to speech."},
			{Name: "address", Label: "Base address", Type: "url", Required: true, List: true, Help: "Up to and including /v1. Signalbox adds /audio/transcriptions or /audio/speech."},
			{Name: "model", Label: "Model", Type: "text", Required: true, List: true},
			{Name: "voice", Label: "Voice", Type: "text", Help: "Only for services that speak."},
			{Name: "token", Label: "API key", Type: "secret", Help: "Stored encrypted. Never sent to devices and never shown again."},
			{Name: "rank", Label: "Position", Type: "number", Default: "10", List: true, Help: "Lower numbers are tried first."},
			{Name: "patience", Label: "Give up after seconds", Type: "number", Default: "8", Help: "1 to 30"},
			{Name: "status", Label: "Status", Type: "select", Options: []string{"active", "paused"}, Default: "active", Required: true, List: true},
		}, Check: func(c *ctx, r Row) error {
			if s.a.DB.Int("SELECT COUNT(*) FROM services WHERE workspace_id=? AND lower(name)=lower(?) AND id<>?", c.WSID(), r.S("name"), r.I("id")) > 0 {
				return platform.UserError("Another service has this name.")
			}
			if r.I("patience") < 1 || r.I("patience") > 30 {
				return platform.UserError("Give up after 1 to 30 seconds.")
			}
			if r.S("kind") == "speaks" && r.S("voice") == "" {
				return platform.UserError("A service that speaks needs a voice.")
			}
			return nil
		}, Saved: func(_ *ctx, id int64, _ bool) { s.rest.clear(id) }},
	}
}

func topic(ws int64) string { return fmt.Sprintf("ws:%d", ws) }

func between(r Row, k, label string, lo, hi int64) error {
	if n := r.I(k); n < lo || n > hi {
		return platform.UserError(fmt.Sprintf("%s must be between %d and %d.", label, lo, hi))
	}
	return nil
}

var langRe = regexp.MustCompile(`^[a-z]{2,3}$`)

func checkProfile(_ *ctx, r Row) error {
	for _, x := range []struct {
		k, l   string
		lo, hi int64
	}{{"volume", "Volume", 0, 100}, {"mic_gain", "Microphone gain", 0, 30}, {"silence_ms", "Silence", 200, 3000}, {"max_seconds", "The longest recording", 2, 30}} {
		if err := between(r, x.k, x.l, x.lo, x.hi); err != nil {
			return err
		}
	}
	if !langRe.MatchString(r.S("language")) {
		return platform.UserError("Write the language as two or three small letters, such as en.")
	}
	_, err := parseExtra(r.S("extra"))
	return err
}

var (
	extraKey = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)
	keyish   = regexp.MustCompile(`(?i)^(sk|pk|dk|ghp|xox[a-z]|eyJ)[-_A-Za-z0-9.]{12,}$|^[A-Za-z0-9+/_=-]{32,}$|^Bearer `)
)

// parseExtra reads “name = value” lines and refuses anything that looks like a secret.
func parseExtra(t string) (map[string]string, error) {
	out := map[string]string{}
	for _, l := range strings.Split(strings.ReplaceAll(t, "\r", ""), "\n") {
		if l = strings.TrimSpace(l); l == "" {
			continue
		}
		k, v, ok := strings.Cut(l, "=")
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if !ok || !extraKey.MatchString(k) || len(v) > 200 {
			return nil, platform.UserError("Write each extra setting like led_brightness = 40, with small letters in the name.")
		}
		if secrety.MatchString(k) || keyish.MatchString(v) {
			return nil, platform.UserError("“" + k + "” looks like a password or key. Every device can read its settings, so keep secrets in routes and services.")
		}
		if _, dup := out[k]; dup || basic[k] {
			return nil, platform.UserError("“" + k + "” is set twice.")
		}
		out[k] = v
	}
	if len(out) > 40 {
		return nil, platform.UserError("Up to 40 extra settings are possible.")
	}
	return out, nil
}

var basic = map[string]bool{"wake_word": true, "language": true, "volume": true, "mic_gain": true, "silence_ms": true, "max_seconds": true, "speak": true}

// deviceSettings is exactly what a device receives.
func deviceSettings(p Row) string {
	x, _ := parseExtra(p.S("extra"))
	m := map[string]any{}
	for k, v := range x {
		m[k] = v
	}
	for k := range basic {
		m[k] = p[k]
	}
	m["speak"] = p.B("speak")
	b, _ := json.Marshal(m) // keys are sorted, so equal settings give equal text
	return string(b)
}

var starterProfile = Row{"name": "Standard", "wake_word": "hey signal", "language": "en", "volume": int64(60), "mic_gain": int64(14), "silence_ms": int64(700), "max_seconds": int64(10), "speak": 1, "extra": "led_brightness = 40", "stable": 1}

func (s *service) starter(ws, owner int64) error {
	_, err := s.basics(ws, owner)
	return err
}

func (s *service) basics(ws, owner int64) (int64, error) {
	add := func(t string, r Row) (int64, error) {
		x := Row{"workspace_id": ws, "created_by": owner, "created_at": platform.Now()}
		for k, v := range r {
			x[k] = v
		}
		return s.a.DB.Insert(t, x)
	}
	p, err := add("profiles", starterProfile)
	if err != nil {
		return 0, err
	}
	if _, err = add("versions", Row{"profile_id": p, "n": 1, "settings": deviceSettings(starterProfile), "note": "First version"}); err != nil {
		return 0, err
	}
	g, err := add("groups", Row{"name": "Workshop", "profile_id": p, "keep_days": 7})
	if err != nil {
		return 0, err
	}
	for _, r := range []Row{
		{"name": "Clock", "rank": 10, "fits": "contains", "phrases": "what time is it\nwhat is the time", "target": "fixed_reply", "text": "It is {time}.", "status": "active"},
		{"name": "Everything else", "rank": 90, "fits": "is_anything", "target": "language_model", "text": "Answer in one or two short sentences that sound natural when spoken. If you do not know, say so.", "status": "active"},
	} {
		if _, err = add("routes", r); err != nil {
			return 0, err
		}
	}
	return g, nil
}

func (s *service) zone(uid int64) *time.Location {
	u, _ := s.a.DB.One("SELECT timezone FROM users WHERE id=?", uid)
	if l, err := time.LoadLocation(u.S("timezone")); err == nil {
		return l
	}
	return time.UTC
}
