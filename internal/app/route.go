package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/imranbru99/willow-voice-assistant-alternative-source-code/internal/agent"
	"github.com/imranbru99/willow-voice-assistant-alternative-source-code/internal/platform"
)

var wordRe = regexp.MustCompile(`[\p{L}\p{M}\p{N}]+(?:['’][\p{L}\p{M}]+)*`)

// words splits a sentence into small letters without punctuation.
func words(s string) []string {
	return wordRe.FindAllString(strings.ToLower(strings.ReplaceAll(s, "’", "'")), -1)
}

func phrases(s string) [][]string {
	out := [][]string{}
	for _, p := range strings.FieldsFunc(s, func(r rune) bool { return r == '\n' || r == ',' }) {
		if w := words(p); len(w) > 0 {
			out = append(out, w)
		}
	}
	return out
}

// fits compares a sentence with a route and returns the words after the phrase.
func fits(r Row, sentence string) (string, bool) {
	in := words(sentence)
	if r.S("fits") == "is_anything" {
		return strings.TrimSpace(sentence), len(in) > 0
	}
	for _, p := range phrases(r.S("phrases")) {
		for i := 0; i+len(p) <= len(in); i++ {
			if i > 0 && r.S("fits") != "contains" {
				break
			}
			same := true
			for j := range p {
				if in[i+j] != p[j] {
					same = false
					break
				}
			}
			if same && (r.S("fits") != "is_exactly" || len(in) == len(p)) {
				return strings.Join(in[i+len(p):], " "), true
			}
		}
	}
	return "", false
}

// within reports whether a time of day lies in a window that may pass midnight.
func within(from, to, now string) bool {
	switch {
	case from == "" || to == "" || from == to:
		return true
	case from < to:
		return now >= from && now < to
	}
	return now >= from || now < to
}

func (s *service) checkRoute(_ *ctx, r Row) error {
	if r.S("fits") != "is_anything" && len(phrases(r.S("phrases"))) == 0 {
		return platform.UserError("Add at least one phrase, or let the route fit anything.")
	}
	if (r.S("from_time") == "") != (r.S("to_time") == "") {
		return platform.UserError("Set both times or none.")
	}
	for _, k := range []string{"from_time", "to_time"} {
		if r.S(k) != "" && !clock.MatchString(r.S(k)) {
			return platform.UserError("Write times like 08:00.")
		}
	}
	switch t := r.S("target"); {
	case t == "fixed_reply" && r.S("text") == "":
		return platform.UserError("Write the fixed reply.")
	case (t == "web_request" || t == "home_assistant") && r.S("address") == "":
		return platform.UserError("This target needs an address.")
	}
	return nil
}

// verdict says why a route was or was not chosen.
type verdict struct {
	Route  Row
	Chosen bool
	Why    string
	rest   string
}

// judge checks every route against a sentence.
func (s *service) judge(ws, group int64, sentence string, now time.Time) ([]verdict, error) {
	rs, err := s.a.DB.All("SELECT r.*,g.name AS group_name FROM routes r LEFT JOIN groups g ON g.id=r.group_id WHERE r.workspace_id=? ORDER BY r.rank,r.id LIMIT 500", ws)
	out := []verdict{}
	for _, r := range rs {
		v := verdict{Route: r}
		rest, ok := fits(r, sentence)
		switch {
		case r.S("status") != "active":
			v.Why = "Paused"
		case r.I("group_id") > 0 && r.I("group_id") != group:
			v.Why = "Only for " + r.S("group_name")
		case !within(r.S("from_time"), r.S("to_time"), now.In(s.zone(r.I("created_by"))).Format("15:04")):
			v.Why = "Only from " + r.S("from_time") + " to " + r.S("to_time")
		case !ok:
			v.Why = "The sentence does not fit"
		default:
			v.Chosen, v.Why, v.rest = true, "Fits", rest
		}
		out = append(out, v)
	}
	return out, err
}

func (s *service) model(ws Row) agent.Model {
	t := .3
	if ws.S("llm_base") != "" && ws.S("llm_model") != "" {
		return agent.Model{Base: ws.S("llm_base"), Name: ws.S("llm_model"), Key: s.a.Open(ws.S("llm_key")), AllowPrivate: s.a.Cfg.AllowPrivateNet, Temperature: &t, MaxTokens: 300}
	}
	return agent.Model{Base: s.a.Cfg.LLMBase, Name: s.a.Cfg.LLMModel, Key: s.a.Cfg.LLMKey, AllowPrivate: true, Temperature: &t, MaxTokens: 300}
}

// act sends a sentence to the target of a route and returns the reply.
func (s *service) act(x context.Context, c *call, v verdict) (string, error) {
	x, cancel := context.WithTimeout(x, 20*time.Second)
	defer cancel()
	r := v.Route
	switch r.S("target") {
	case "fixed_reply":
		t := time.Now().In(s.zone(r.I("created_by")))
		return strings.NewReplacer("{time}", t.Format("15:04"), "{date}", t.Format("Monday, 2 January"), "{rest}", v.rest, "{device}", c.device, "{group}", c.group.S("name")).Replace(r.S("text")), nil
	case "web_request":
		b, _ := json.Marshal(Row{"text": c.heard, "rest": v.rest, "device": c.device, "group": c.group.S("name"), "call": c.id})
		raw, t, err := s.send(x, r.S("address"), "application/json", r.S("token"), bytes.NewReader(b), 1<<16)
		if err != nil {
			return "", err
		}
		var out struct{ Reply string }
		if json.Unmarshal(raw, &out) == nil && out.Reply != "" {
			return out.Reply, nil
		}
		if strings.HasPrefix(t, "text/plain") && utf8.Valid(raw) && len(bytes.TrimSpace(raw)) > 0 {
			return string(raw), nil
		}
		return "Done.", nil
	case "home_assistant":
		b, _ := json.Marshal(Row{"text": c.heard, "language": c.lang})
		raw, _, err := s.send(x, strings.TrimRight(r.S("address"), "/")+"/api/conversation/process", "application/json", r.S("token"), bytes.NewReader(b), 1<<18)
		if err != nil {
			return "", err
		}
		var out struct {
			Response struct {
				Speech struct{ Plain struct{ Speech string } }
			}
		}
		if json.Unmarshal(raw, &out) != nil {
			return "", platform.UserError("The answer could not be read.")
		}
		if t := out.Response.Speech.Plain.Speech; t != "" {
			return t, nil
		}
		return "Done.", nil
	}
	m := s.model(c.ws)
	if !m.Ready() {
		return "", platform.UserError("No language model is connected.")
	}
	sys := "You answer a person who speaks to a voice device. Your answer is read aloud: no lists, no markdown, no links. Today is " + time.Now().In(s.zone(r.I("created_by"))).Format("Monday, 2 January 2006, 15:04") + ".\n" + r.S("text")
	out, _, err := m.Chat(x, []agent.Message{{Role: "system", Content: sys}, {Role: "user", Content: c.heard}}, nil)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(out.Content) == "" {
		return "", platform.UserError("The language model gave an empty answer.")
	}
	return out.Content, nil
}

// call is one sentence on its way through the box.
type call struct {
	ws, group     Row
	device        string
	deviceID, id  int64
	source, lang  string
	audio         []byte
	audioMS       int64
	heard, route  string
	reply, status string
	speech        []byte
	speak         bool
	still         func() bool // reports whether the device may still act
}

var errBlocked = errors.New("blocked")

// carry takes a call through all stages: hear, route, act and speak.
func (s *service) carry(x context.Context, c *call) error {
	db, start := s.a.DB, time.Now()
	id, err := db.Insert("calls", Row{"workspace_id": c.ws.I("id"), "device_id": c.deviceID, "device": c.device, "group_id": c.group.I("id"), "source": c.source, "heard": c.heard, "audio_ms": c.audioMS, "created_at": platform.Now()})
	if err != nil {
		return err
	}
	c.id = id
	stage := func(kind, name string, from time.Time, err error) {
		r := Row{"call_id": id, "kind": kind, "name": name, "ms": time.Since(from).Milliseconds(), "ok": 1}
		if err != nil {
			r["ok"], r["note"] = 0, reason(err)
		}
		if _, e := db.Insert("stages", r); e != nil {
			slog.Error("stage", "err", e)
		}
	}
	finish := func(status string) error {
		c.status = status
		c.reply = platform.Trunc(1000, strings.TrimSpace(c.reply))
		_, err := db.Run("UPDATE calls SET status=?,heard=?,route=?,reply=?,ms=? WHERE id=?", status, c.heard, c.route, c.reply, time.Since(start).Milliseconds(), id)
		s.a.Hub.Publish(topic(c.ws.I("id")), "call", Row{"id": id})
		return err
	}
	if c.audio != nil {
		if c.group.B("record") {
			_, err := db.Insert("sounds", Row{"call_id": id, "kind": "in", "data": c.audio, "created_at": platform.Now(), "expires_at": platform.Now() + 86400*max(1, c.group.I("keep_days"))})
			if err != nil {
				return err
			}
		}
		svs, err := s.speechServices(c.ws.I("id"), "hears")
		if err != nil {
			return err
		}
		done := false
		for _, sv := range svs {
			t := time.Now()
			text, err := s.hear(x, sv, c.audio, c.lang)
			stage("hear", sv.S("name"), t, err)
			if x.Err() != nil {
				break // the device hung up, which says nothing about the service
			}
			s.rest.report(sv.I("id"), err == nil)
			if err == nil {
				c.heard, done = text, true
				break
			}
		}
		if !done {
			c.reply = "I cannot understand speech right now."
			if len(svs) == 0 {
				c.reply = "No speech service is connected."
			}
			return finish("failed")
		}
	}
	// a device that was blocked while its recording was on the way must not start anything
	if c.still != nil && !c.still() {
		c.reply = ""
		if err := finish("refused"); err != nil {
			return err
		}
		return errBlocked
	}
	if len(words(c.heard)) == 0 {
		return finish("silence")
	}
	t := time.Now()
	vs, err := s.judge(c.ws.I("id"), c.group.I("id"), c.heard, t)
	if err != nil {
		return err
	}
	stage("route", "Routes", t, nil)
	status := "missed"
	c.reply = "I do not know what to do with that."
	for _, v := range vs {
		if !v.Chosen {
			continue
		}
		t := time.Now()
		c.route = v.Route.S("name")
		out, err := s.act(x, c, v)
		stage("act", c.route, t, err)
		if err == nil {
			status, c.reply = "answered", out
			break
		}
		status, c.reply = "failed", "That did not work."
		if !v.Route.B("carry_on") {
			break
		}
	}
	c.reply = platform.Trunc(1000, strings.TrimSpace(c.reply))
	if c.speak && c.reply != "" {
		svs, err := s.speechServices(c.ws.I("id"), "speaks")
		if err != nil {
			return err
		}
		for _, sv := range svs {
			t := time.Now()
			b, err := s.speakWith(x, sv, c.reply)
			stage("speak", sv.S("name"), t, err)
			if x.Err() != nil {
				break
			}
			s.rest.report(sv.I("id"), err == nil)
			if err == nil {
				c.speech = b
				if _, err := db.Insert("sounds", Row{"call_id": id, "kind": "out", "data": b, "created_at": platform.Now(), "expires_at": platform.Now() + 300}); err != nil {
					return err
				}
				break
			}
		}
	}
	return finish(status)
}
