package app

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/imranbru99/willow-voice-assistant-alternative-source-code/internal/platform"
)

const alphabet = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"

func code(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return string(b)
}

var checkWords = strings.Fields("amber anchor apple arrow badge basil beacon bell birch blanket brick bridge bronze bucket button cabin candle canoe carpet cedar chalk cherry cliff clover cobalt comet copper coral cotton cradle crane crater dune eagle ember engine falcon feather fennel fern ferry flint forest garlic ginger glacier granite harbor hazel heron honey island ivory jacket jasmine kettle ladder lagoon lantern lemon lilac linen lobster magnet maple marble meadow mint mirror mortar needle nickel oak oar olive orchid otter paddle paper parsley pebble pepper pigeon pillow plum pocket pony prairie quartz rabbit raven ribbon river rocket saddle saffron salmon sandal scarf shell silver spruce stable sugar summit teapot thistle thunder timber tulip tunnel turnip valley velvet violet walnut whistle willow window winter wool")

func checkWord() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	n := uint32(len(checkWords))
	return checkWords[uint32(binary.LittleEndian.Uint16(b))%n] + " " + checkWords[uint32(binary.LittleEndian.Uint16(b[2:]))%n]
}

// offered is the settings version a device should use now.
func (s *service) offered(p Row, device int64) int64 {
	if p.I("candidate") == 0 || p.S("halted") != "" {
		return p.I("stable")
	}
	if slices.Contains(s.trialDevices(p), device) {
		return p.I("candidate")
	}
	return p.I("stable")
}

// trialDevices picks the devices that try a version. A larger share always contains the smaller one.
func (s *service) trialDevices(p Row) []int64 {
	rs, _ := s.a.DB.All("SELECT d.id FROM devices d JOIN groups g ON g.id=d.group_id WHERE g.profile_id=? AND d.workspace_id=? AND d.status='active'", p.I("id"), p.I("workspace_id"))
	type one struct {
		id  int64
		key [32]byte
	}
	ds := []one{}
	for _, r := range rs {
		b := binary.LittleEndian.AppendUint64(nil, uint64(p.I("id")))
		b = binary.LittleEndian.AppendUint64(b, uint64(p.I("candidate")))
		ds = append(ds, one{r.I("id"), sha256.Sum256(binary.LittleEndian.AppendUint64(b, uint64(r.I("id"))))})
	}
	slices.SortFunc(ds, func(a, b one) int { return slices.Compare(a.key[:], b.key[:]) })
	n := min(len(ds), max(1, (len(ds)*int(p.I("share"))+99)/100))
	out := []int64{}
	for _, d := range ds[:n] {
		out = append(out, d.id)
	}
	return out
}

// settings returns what a device should use: profile, version and values.
func (s *service) settings(d Row) (int64, int64, string) {
	p, _ := s.a.DB.One("SELECT p.* FROM groups g JOIN profiles p ON p.id=g.profile_id AND p.workspace_id=g.workspace_id WHERE g.id=? AND g.workspace_id=?", d.I("group_id"), d.I("workspace_id"))
	if p != nil {
		n := s.offered(p, d.I("id"))
		if v, _ := s.a.DB.One("SELECT settings FROM versions WHERE profile_id=? AND n=?", p.I("id"), n); v != nil {
			return p.I("id"), n, v.S("settings")
		}
	}
	return 0, 0, deviceSettings(starterProfile)
}

type devHandler func(*ctx, Row) error

func fail(c *ctx, status int, text string) error { return c.JSON(status, Row{"error": text}) }

// dev registers a request for approved devices.
func (s *service) dev(pattern string, waiting bool, h devHandler) {
	s.a.Public(pattern, func(c *ctx) error {
		key, ok := strings.CutPrefix(c.R.Header.Get("Authorization"), "Bearer dk_")
		if !ok {
			return fail(c, 401, "The device key is missing or not valid.")
		}
		d, err := s.a.DB.One("SELECT d.* FROM device_keys k JOIN devices d ON d.id=k.device_id JOIN workspaces w ON w.id=d.workspace_id AND w.status='active' WHERE k.hash=?", platform.Hash("dk_"+key))
		if err != nil {
			return fail(c, 500, "Something went wrong.")
		}
		if d == nil || d.S("status") == "blocked" {
			return fail(c, 401, "The device key is missing or not valid.")
		}
		if d.S("status") != "active" && !waiting {
			return fail(c, 403, "This device is waiting for approval.")
		}
		if !s.a.Allow("device:"+d.S("id"), 120, time.Minute) {
			return fail(c, 429, "Too many requests. The limit is 120 a minute.")
		}
		_, _ = s.a.DB.Run("UPDATE devices SET seen_at=? WHERE id=?", platform.Now(), d.I("id"))
		err = h(c, d)
		var ue platform.UserError
		switch {
		case errors.As(err, &ue):
			return fail(c, 422, ue.Error())
		case err != nil:
			return fail(c, 500, "Something went wrong.")
		}
		return nil
	})
}

func readJSON(c *ctx, v any) error {
	if json.NewDecoder(http.MaxBytesReader(c.W, c.R.Body, 1<<16)).Decode(v) != nil {
		return platform.UserError("Send a JSON object.")
	}
	return nil
}

func (s *service) active(id int64) func() bool {
	return func() bool {
		return s.a.DB.Int("SELECT COUNT(*) FROM devices d JOIN workspaces w ON w.id=d.workspace_id AND w.status='active' WHERE d.id=? AND d.status='active'", id) == 1
	}
}

// talk runs a call for a device and writes the answer.
func (s *service) talk(c *ctx, d Row, k *call) error {
	db := s.a.DB
	k.ws, _ = db.One("SELECT * FROM workspaces WHERE id=?", d.I("workspace_id"))
	k.group, _ = db.One("SELECT * FROM groups WHERE id=? AND workspace_id=?", d.I("group_id"), d.I("workspace_id"))
	k.device, k.deviceID, k.still = d.S("name"), d.I("id"), s.active(d.I("id"))
	if err := s.a.Spend(k.ws.I("id"), "calls", 1); err != nil {
		var ue platform.UserError
		if errors.As(err, &ue) {
			return fail(c, 429, "The monthly allowance is used up.")
		}
		return err
	}
	if err := s.carry(c.R.Context(), k); err != nil {
		if errors.Is(err, errBlocked) {
			return fail(c, 401, "The device key is missing or not valid.")
		}
		return err
	}
	out := Row{"call": k.id, "status": k.status, "text": k.heard, "route": k.route, "reply": k.reply}
	if k.speech != nil {
		out["speech"] = "/device/v1/calls/" + Row{"id": k.id}.S("id") + "/speech"
	}
	return c.JSON(200, out)
}

func (s *service) deviceRoutes() {
	a := s.a
	a.Public("POST /device/v1/enrol", func(c *ctx) error {
		if !a.Allow("enrol:"+c.IP(), 40, 10*time.Minute) {
			return fail(c, 429, "Too many attempts. Try again in ten minutes.")
		}
		var in struct{ Code, Name, Hardware, Software string }
		if err := readJSON(c, &in); err != nil {
			return fail(c, 422, err.Error())
		}
		in.Name, in.Code = strings.TrimSpace(in.Name), strings.ToUpper(strings.TrimSpace(in.Code))
		if in.Name == "" || len(in.Name) > 80 || len(in.Hardware) > 80 || len(in.Software) > 40 {
			return fail(c, 422, "A name of up to 80 characters is needed.")
		}
		j, err := a.DB.One("SELECT j.*,w.plan,w.plan_until FROM joins j JOIN workspaces w ON w.id=j.workspace_id AND w.status='active' WHERE j.code=? AND j.expires_at>? AND j.uses>0", in.Code, platform.Now())
		if err != nil {
			return fail(c, 500, "Something went wrong.")
		}
		if j == nil {
			return fail(c, 422, "The code is wrong, used up or expired.")
		}
		w, _ := a.DB.One("SELECT * FROM workspaces WHERE id=?", j.I("workspace_id"))
		lim, ok := a.PlanOf(w).Limits["devices"]
		if !ok || lim < 0 {
			lim = 1 << 40
		}
		if n, err := a.DB.Changed("UPDATE joins SET uses=uses-1 WHERE code=? AND uses>0", in.Code); err != nil || n == 0 {
			return fail(c, 422, "The code is wrong, used up or expired.")
		}
		word := checkWord()
		// one statement, so that many devices at once cannot pass the plan limit
		n, err := a.DB.Changed("INSERT INTO devices(workspace_id,created_by,created_at,name,group_id,status,check_word,hardware,software,seen_at) SELECT ?1,?2,?3,?4,?5,'pending',?6,?7,?8,?3 WHERE (SELECT COUNT(*) FROM devices WHERE workspace_id=?1 AND status<>'blocked')<?9", w.I("id"), j.I("created_by"), platform.Now(), in.Name, j.I("group_id"), word, in.Hardware, in.Software, lim)
		if err != nil {
			return fail(c, 500, "Something went wrong.")
		}
		if n == 0 {
			return fail(c, 422, "This workspace has no room for another device.")
		}
		d, err := a.DB.One("SELECT id FROM devices WHERE workspace_id=? AND check_word=? AND name=? ORDER BY id DESC LIMIT 1", w.I("id"), word, in.Name)
		if err != nil || d == nil {
			return fail(c, 500, "Something went wrong.")
		}
		key := "dk_" + platform.Token(24)
		if _, err := a.DB.Insert("device_keys", Row{"hash": platform.Hash(key), "device_id": d.I("id")}); err != nil {
			return fail(c, 500, "Something went wrong.")
		}
		a.NotifyWorkspace(w.I("id"), "manager", in.Name+" wants to join", "/app/devices/"+d.S("id"))
		a.Hub.Publish(topic(w.I("id")), "fleet", Row{"id": d.I("id")})
		return c.JSON(http.StatusCreated, Row{"device": d.I("id"), "key": key, "check_word": word, "status": "pending"})
	})
	s.dev("GET /device/v1/status", true, func(c *ctx, d Row) error {
		return c.JSON(200, Row{"device": d.I("id"), "name": d.S("name"), "status": d.S("status"), "check_word": d.S("check_word"), "time": platform.Now()})
	})
	s.dev("GET /device/v1/settings", false, func(c *ctx, d Row) error {
		p, n, v := s.settings(d)
		tag := `"` + Row{"p": p}.S("p") + "-" + Row{"n": n}.S("n") + `"`
		c.W.Header().Set("ETag", tag)
		if c.R.Header.Get("If-None-Match") == tag {
			c.W.WriteHeader(http.StatusNotModified)
			return nil
		}
		return c.JSON(200, Row{"profile": p, "version": n, "settings": json.RawMessage(v)})
	})
	s.dev("POST /device/v1/report", false, func(c *ctx, d Row) error {
		var in struct {
			Profile, Version  int64
			Software, Problem string
		}
		if err := readJSON(c, &in); err != nil {
			return err
		}
		in.Problem = platform.Trunc(200, strings.TrimSpace(in.Problem))
		sw := platform.Trunc(40, strings.TrimSpace(in.Software))
		if sw == "" {
			sw = d.S("software")
		}
		p, _ := a.DB.One("SELECT p.* FROM groups g JOIN profiles p ON p.id=g.profile_id WHERE g.id=? AND g.workspace_id=?", d.I("group_id"), d.I("workspace_id"))
		if in.Problem != "" && p != nil && in.Profile == p.I("id") && in.Version == p.I("candidate") && slices.Contains(s.trialDevices(p), d.I("id")) {
			n, err := a.DB.Changed("UPDATE profiles SET halted=? WHERE id=? AND candidate=? AND candidate>0 AND halted=''", platform.Trunc(300, d.S("name")+": "+in.Problem), p.I("id"), in.Version)
			if err != nil {
				return err
			}
			if n > 0 {
				a.NotifyWorkspace(d.I("workspace_id"), "manager", "Version "+(Row{"n": in.Version}).S("n")+" of "+p.S("name")+" was stopped", "/app/profiles/"+p.S("id"))
			}
		}
		set, args := "problem=?,software=?", []any{in.Problem, sw}
		if in.Problem == "" {
			set += ",applied_profile=?,applied=?"
			args = append(args, in.Profile, in.Version)
		}
		if _, err := a.DB.Run("UPDATE devices SET "+set+" WHERE id=?", append(args, d.I("id"))...); err != nil {
			return err
		}
		a.Hub.Publish(topic(d.I("workspace_id")), "fleet", Row{"id": d.I("id")})
		return c.JSON(200, Row{"ok": true})
	})
	s.dev("POST /device/v1/talk", false, func(c *ctx, d Row) error {
		_, _, v := s.settings(d)
		var set struct {
			MaxSeconds int64 `json:"max_seconds"`
			Language   string
			Speak      bool
		}
		_ = json.Unmarshal([]byte(v), &set)
		if c.R.ContentLength > MaxAudio {
			return fail(c, 413, "The recording is larger than 2 MB.")
		}
		_ = http.NewResponseController(c.W).SetReadDeadline(time.Now().Add(45 * time.Second))
		b, err := io.ReadAll(http.MaxBytesReader(c.W, c.R.Body, MaxAudio))
		_ = http.NewResponseController(c.W).SetReadDeadline(time.Time{})
		if err != nil {
			var big *http.MaxBytesError
			if errors.As(err, &big) {
				return fail(c, 413, "The recording is larger than 2 MB.")
			}
			return fail(c, 408, "The recording did not arrive in time.")
		}
		b, ms, err := sound(c.R.Header.Get("Content-Type"), b)
		if errors.Is(err, errType) {
			return fail(c, 415, err.Error())
		}
		if err != nil {
			return err
		}
		if ms > set.MaxSeconds*1000+1000 {
			return platform.UserError("The recording is longer than the " + Row{"n": set.MaxSeconds}.S("n") + " seconds in the settings.")
		}
		return s.talk(c, d, &call{source: "voice", audio: b, audioMS: ms, lang: set.Language, speak: set.Speak})
	})
	s.dev("POST /device/v1/text", false, func(c *ctx, d Row) error {
		var in struct{ Text string }
		if err := readJSON(c, &in); err != nil {
			return err
		}
		if in.Text = strings.TrimSpace(in.Text); in.Text == "" || len(in.Text) > 2000 {
			return platform.UserError("Send a text of up to 2,000 characters.")
		}
		_, _, v := s.settings(d)
		var set struct {
			Language string
			Speak    bool
		}
		_ = json.Unmarshal([]byte(v), &set)
		return s.talk(c, d, &call{source: "text", heard: in.Text, lang: set.Language, speak: set.Speak})
	})
	s.dev("GET /device/v1/calls/{id}/speech", false, func(c *ctx, d Row) error {
		r, err := a.DB.One("SELECT s.data FROM sounds s JOIN calls c ON c.id=s.call_id WHERE s.call_id=? AND c.device_id=? AND s.kind='out' AND s.expires_at>?", c.ID("id"), d.I("id"), platform.Now())
		if err != nil {
			return err
		}
		if r == nil {
			return fail(c, 404, "This answer has no sound, or it is older than five minutes.")
		}
		return play(c, r)
	})
}

func play(c *ctx, r Row) error {
	b := bytesOf(r["data"])
	h := c.W.Header()
	h.Set("Content-Type", "audio/wav")
	h.Set("Cache-Control", "private, no-store")
	h.Set("Content-Length", Row{"n": int64(len(b))}.S("n"))
	_, err := c.W.Write(b)
	return err
}

func bytesOf(v any) []byte {
	switch b := v.(type) {
	case []byte:
		return b
	case string:
		return []byte(b)
	}
	return nil
}
