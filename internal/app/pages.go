package app

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/imranbru99/willow-voice-assistant-alternative-source-code/internal/platform"
)

// withStages adds the stages of each call, with widths for the drawing.
func (s *service) withStages(cs []Row) []Row {
	for _, c := range cs {
		st, _ := s.a.DB.All("SELECT * FROM stages WHERE call_id=? ORDER BY id", c.I("id"))
		for _, x := range st {
			x["grow"] = max(1, x.I("ms"))
		}
		c["stages"] = st
	}
	return cs
}

type stat struct {
	Kind, Label  string
	N, Half, P95 int64
	Failed       int64
}

// stats returns the usual and the slow case of every stage over a week.
func (s *service) stats(ws int64) []stat {
	rs, _ := s.a.DB.All("SELECT s.kind,s.ms,s.ok FROM stages s JOIN calls c ON c.id=s.call_id WHERE c.workspace_id=? AND c.created_at>? ORDER BY s.id DESC LIMIT 20000", ws, platform.Now()-7*86400)
	m, bad := map[string][]int64{}, map[string]int64{}
	for _, r := range rs {
		if r.B("ok") {
			m[r.S("kind")] = append(m[r.S("kind")], r.I("ms"))
		} else {
			bad[r.S("kind")]++
		}
	}
	out := []stat{}
	for _, k := range [][2]string{{"hear", "Hear"}, {"act", "Act"}, {"speak", "Speak"}} {
		v := m[k[0]]
		slices.Sort(v)
		x := stat{Kind: k[0], Label: k[1], N: int64(len(v)), Failed: bad[k[0]]}
		if len(v) > 0 {
			x.Half, x.P95 = v[(len(v)-1)/2], v[(len(v)*95+99)/100-1]
		}
		out = append(out, x)
	}
	return out
}

func (s *service) line(c *ctx) (string, Row, error) {
	db, ws := s.a.DB, c.WSID()
	cs, err := db.All("SELECT * FROM calls WHERE workspace_id=? ORDER BY id DESC LIMIT 8", ws)
	if err != nil {
		return "", nil, err
	}
	d := Row{"Title": "Line", "Calls": s.withStages(cs), "Stats": s.stats(ws)}
	d["Pending"], _ = db.All("SELECT * FROM devices WHERE workspace_id=? AND status='pending' ORDER BY id LIMIT 20", ws)
	d["Devices"], _ = db.All("SELECT d.id,d.name,d.seen_at,d.problem,d.place,g.name AS group_name,d.seen_at>? AS here FROM devices d LEFT JOIN groups g ON g.id=d.group_id WHERE d.workspace_id=? AND d.status='active' ORDER BY g.name,d.name LIMIT 60", platform.Now()-180, ws)
	d["Trials"], _ = db.All("SELECT id,name,candidate,share,halted FROM profiles WHERE workspace_id=? AND candidate>0", ws)
	d["Hears"] = db.Int("SELECT COUNT(*) FROM services WHERE workspace_id=? AND kind='hears' AND status='active'", ws)
	return "dash", d, nil
}

func (s *service) device(c *ctx, d Row) error {
	cs, err := s.a.DB.All("SELECT * FROM calls WHERE device_id=? AND workspace_id=? ORDER BY id DESC LIMIT 10", d.I("id"), c.WSID())
	if err != nil {
		return err
	}
	p, n, v := s.settings(d)
	gs, _ := s.a.DB.All("SELECT id,name FROM groups WHERE workspace_id=? ORDER BY name", c.WSID())
	pr, _ := s.a.DB.One("SELECT id,name FROM profiles WHERE id=?", p)
	return c.Render("device", Row{"Title": d.S("name"), "D": d, "Calls": s.withStages(cs), "Profile": pr, "Version": n, "Settings": pairs(v), "Groups": gs, "Here": d.I("seen_at") > platform.Now()-180, "Current": p == d.I("applied_profile") && n == d.I("applied")})
}

// pairs lists settings in a fixed order.
func pairs(v string) []Row {
	m := map[string]any{}
	_ = json.Unmarshal([]byte(v), &m)
	ks := []string{}
	for k := range m {
		ks = append(ks, k)
	}
	slices.Sort(ks)
	out := []Row{}
	for _, k := range ks {
		out = append(out, Row{"k": k, "v": fmt.Sprint(m[k])})
	}
	return out
}

// newVersion keeps the settings of a profile as a version when they changed.
func (s *service) newVersion(c *ctx, id int64, _ bool) {
	db := s.a.DB
	p, err := db.One("SELECT * FROM profiles WHERE id=? AND workspace_id=?", id, c.WSID())
	if err != nil || p == nil {
		return
	}
	v := deviceSettings(p)
	last, _ := db.One("SELECT settings FROM versions WHERE profile_id=? ORDER BY n DESC LIMIT 1", id)
	if last.S("settings") == v {
		return
	}
	_, _ = db.Run("INSERT INTO versions(workspace_id,profile_id,n,settings,created_by,created_at) SELECT ?1,?2,COALESCE(MAX(n),0)+1,?3,?4,?5 FROM versions WHERE profile_id=?2", c.WSID(), id, v, c.UID(), platform.Now())
	_, _ = db.Run("UPDATE profiles SET stable=1 WHERE id=? AND stable=0", id)
}

func (s *service) profile(c *ctx, p Row) error {
	vs, err := s.a.DB.All("SELECT v.*,u.name AS author FROM versions v LEFT JOIN users u ON u.id=v.created_by WHERE v.profile_id=? ORDER BY v.n DESC LIMIT 50", p.I("id"))
	if err != nil {
		return err
	}
	for i, v := range vs {
		v["using"] = s.a.DB.Int("SELECT COUNT(*) FROM devices d JOIN groups g ON g.id=d.group_id WHERE g.profile_id=?1 AND d.workspace_id=?2 AND d.status='active' AND d.applied_profile=?1 AND d.applied=?3", p.I("id"), c.WSID(), v.I("n"))
		if i+1 < len(vs) {
			v["changes"] = changes(vs[i+1].S("settings"), v.S("settings"))
		}
		v["values"] = pairs(v.S("settings"))
	}
	total := s.a.DB.Int("SELECT COUNT(*) FROM devices d JOIN groups g ON g.id=d.group_id WHERE g.profile_id=? AND d.workspace_id=? AND d.status='active'", p.I("id"), c.WSID())
	chosen := 0
	if p.I("candidate") > 0 {
		chosen = len(s.trialDevices(p))
	}
	gs, _ := s.a.DB.All("SELECT id,name FROM groups WHERE profile_id=? AND workspace_id=? ORDER BY name", p.I("id"), c.WSID())
	return c.Render("profile", Row{"Title": p.S("name"), "P": p, "Versions": vs, "Total": total, "Chosen": chosen, "Groups": gs})
}

// changes compares two versions.
func changes(old, now string) []Row {
	a, out := map[string]string{}, []Row{}
	for _, r := range pairs(old) {
		a[r.S("k")] = r.S("v")
	}
	for _, r := range pairs(now) {
		k := r.S("k")
		if o, ok := a[k]; !ok || o != r.S("v") {
			out = append(out, Row{"k": k, "old": o, "new": r.S("v")})
		}
		delete(a, k)
	}
	gone := []string{}
	for k := range a {
		gone = append(gone, k)
	}
	slices.Sort(gone)
	for _, k := range gone {
		out = append(out, Row{"k": k, "old": a[k], "new": ""})
	}
	return out
}

func (s *service) speechService(c *ctx, r Row) error {
	used, _ := s.a.DB.One("SELECT COUNT(*) AS n,SUM(s.ok=0) AS bad,CAST(AVG(CASE WHEN s.ok THEN s.ms END) AS INTEGER) AS ms FROM stages s JOIN calls c ON c.id=s.call_id WHERE c.workspace_id=? AND s.name=? AND s.kind=? AND c.created_at>?", c.WSID(), r.S("name"), map[string]string{"hears": "hear", "speaks": "speak"}[r.S("kind")], platform.Now()-7*86400)
	return c.Render("service", Row{"Title": r.S("name"), "Service": r, "Used": used, "Resting": s.rest.now(r.I("id"))})
}

var shares = map[string]int64{"one": 0, "10": 10, "25": 25, "50": 50}

func (s *service) routes() {
	a := s.a
	a.Member("GET /app/join", "manager", func(c *ctx) error {
		js, err := a.DB.All("SELECT j.*,g.name AS group_name FROM joins j LEFT JOIN groups g ON g.id=j.group_id WHERE j.workspace_id=? AND j.expires_at>? AND j.uses>0 ORDER BY j.expires_at DESC", c.WSID(), platform.Now())
		if err != nil {
			return err
		}
		gs, _ := a.DB.All("SELECT id,name FROM groups WHERE workspace_id=? ORDER BY name", c.WSID())
		return c.Render("join", Row{"Title": "Add devices", "Codes": js, "Groups": gs, "Base": a.Cfg.BaseURL})
	})
	a.Member("POST /app/join", "manager", func(c *ctx) error {
		if c.F("cancel") != "" {
			_, err := a.DB.Run("DELETE FROM joins WHERE code=? AND workspace_id=?", c.F("cancel"), c.WSID())
			if err != nil {
				return err
			}
			return c.Go("/app/join", "The code no longer works.")
		}
		g := Row{"g": c.F("group")}.I("g")
		if _, err := a.Record("groups", c.WSID(), g); err != nil {
			return platform.UserError("Choose a group.")
		}
		n := max(1, min(500, Row{"n": c.F("uses")}.I("n")))
		k := code(4) + "-" + code(4)
		if _, err := a.DB.Insert("joins", Row{"code": k, "workspace_id": c.WSID(), "group_id": g, "uses": n, "created_by": c.UID(), "expires_at": platform.Now() + 3600}); err != nil {
			return err
		}
		c.Audit("devices.code", fmt.Sprintf("for %d devices", n))
		return c.Go("/app/join", "The code works for one hour.")
	})
	a.Member("POST /app/devices/{id}/decide", "manager", func(c *ctx) error {
		d, err := a.Record("devices", c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		to, msg := "active", "Approved. The device can work now."
		if c.F("block") != "" {
			to, msg = "blocked", "Blocked. Its key is refused from now on."
		}
		if g := c.F("group"); g != "" && to == "active" {
			if _, err := a.Record("groups", c.WSID(), Row{"g": g}.I("g")); err != nil {
				return platform.UserError("Choose a group.")
			}
			if _, err := a.DB.Run("UPDATE devices SET group_id=? WHERE id=?", Row{"g": g}.I("g"), d.I("id")); err != nil {
				return err
			}
		}
		if _, err := a.DB.Run("UPDATE devices SET status=? WHERE id=?", to, d.I("id")); err != nil {
			return err
		}
		c.Audit("devices."+to, d.S("name"))
		a.Hub.Publish(topic(c.WSID()), "fleet", Row{"id": d.I("id")})
		if c.F("back") != "" {
			return c.Go("/app", msg)
		}
		return c.Go("/app/devices/"+d.S("id"), msg)
	})
	a.Member("POST /app/profiles/{id}/send", "manager", func(c *ctx) error {
		p, err := a.Record("profiles", c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		to, n, step := "/app/profiles/"+p.S("id"), Row{"n": c.F("version")}.I("n"), c.F("step")
		if step == "stop" {
			if _, err := a.DB.Run("UPDATE profiles SET candidate=0,share=0,halted='' WHERE id=?", p.I("id")); err != nil {
				return err
			}
			c.Audit("profiles.stop", p.S("name"))
			return c.Go(to, "Stopped. Every device returns to version "+p.S("stable")+".")
		}
		if a.DB.Int("SELECT COUNT(*) FROM versions WHERE profile_id=? AND n=?", p.I("id"), n) == 0 {
			return platform.ErrNotFound
		}
		if step == "all" {
			if _, err := a.DB.Run("UPDATE profiles SET stable=?,candidate=0,share=0,halted='' WHERE id=?", n, p.I("id")); err != nil {
				return err
			}
			c.Audit("profiles.send", fmt.Sprintf("%s version %d to everyone", p.S("name"), n))
			return c.Go(to, fmt.Sprintf("Version %d is for everyone now.", n))
		}
		sh, ok := shares[step]
		if !ok || n == p.I("stable") {
			return platform.UserError("Choose how many devices try this version.")
		}
		if _, err := a.DB.Run("UPDATE profiles SET candidate=?,share=?,halted='' WHERE id=?", n, sh, p.I("id")); err != nil {
			return err
		}
		c.Audit("profiles.send", fmt.Sprintf("%s version %d to %s", p.S("name"), n, step))
		return c.Go(to, fmt.Sprintf("Version %d is on its way. Devices fetch it with their next request.", n))
	})
	a.Member("POST /app/services/{id}/test", "manager", func(c *ctx) error {
		r, err := a.Record("services", c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		to := "/app/services/" + r.S("id")
		if !a.Allow("test:"+c.WS.S("id"), 20, time.Minute) {
			return c.Fail(to, "Too many tests. Wait a minute.")
		}
		t := time.Now()
		if r.S("kind") == "hears" {
			b, _ := samples.ReadFile("samples/1.wav")
			text, err := s.hear(c.R.Context(), r, b, "en")
			s.rest.report(r.I("id"), err == nil)
			if err != nil {
				return c.Fail(to, "The test failed. "+reason(err))
			}
			return c.Go(to, fmt.Sprintf("Heard “%s” in %d ms. The recording says “turn on the workshop lights”.", platform.Trunc(200, text), time.Since(t).Milliseconds()))
		}
		b, err := s.speakWith(c.R.Context(), r, "The line is clear.")
		s.rest.report(r.I("id"), err == nil)
		if err != nil {
			return c.Fail(to, "The test failed. "+reason(err))
		}
		ms, _ := wavLength(b)
		return c.Go(to, fmt.Sprintf("Received %.1f seconds of sound in %d ms.", float64(ms)/1000, time.Since(t).Milliseconds()))
	})
	a.Member("GET /app/try", "viewer", func(c *ctx) error {
		d := Row{"Title": "Try a sentence", "Text": c.F("text"), "Group": Row{"g": c.F("group")}.I("g")}
		d["Groups"], _ = a.DB.All("SELECT id,name FROM groups WHERE workspace_id=? ORDER BY name", c.WSID())
		if c.F("text") != "" {
			v, err := s.judge(c.WSID(), d.I("Group"), platform.Trunc(2000, c.F("text")), time.Now())
			if err != nil {
				return err
			}
			first := true
			for i := range v {
				if v[i].Chosen && !first {
					v[i].Chosen, v[i].Why = false, "Fits, but an earlier route is used"
				} else if v[i].Chosen {
					first = false
				}
			}
			d["Verdicts"], d["None"] = v, first
		}
		return c.Render("try", d)
	})
	a.Member("POST /app/try", "editor", func(c *ctx) error {
		k := &call{ws: c.WS, device: c.User.S("name"), source: "panel", heard: platform.Trunc(2000, c.F("text")), lang: "en"}
		if g := (Row{"g": c.F("group")}).I("g"); g > 0 {
			var err error
			if k.group, err = a.Record("groups", c.WSID(), g); err != nil {
				return err
			}
			if v, _ := a.DB.One("SELECT language FROM profiles WHERE id=?", k.group.I("profile_id")); v != nil {
				k.lang = v.S("language")
			}
		}
		if f, h, err := c.R.FormFile("sound"); err == nil {
			defer f.Close()
			b, err := io.ReadAll(io.LimitReader(f, MaxAudio+1))
			if err != nil || h.Size > MaxAudio {
				return platform.UserError("The recording is larger than 2 MB.")
			}
			if k.audio, k.audioMS, err = sound("audio/wav", b); err != nil {
				return err
			}
			if k.audioMS > 30000 {
				return platform.UserError("The recording is longer than 30 seconds.")
			}
			k.heard = ""
		} else if k.heard == "" {
			return platform.UserError("Write a sentence or choose a recording.")
		}
		if err := a.Spend(c.WSID(), "calls", 1); err != nil {
			return err
		}
		if err := s.carry(c.R.Context(), k); err != nil {
			return err
		}
		return c.Go(fmt.Sprintf("/app/calls/%d", k.id), "")
	})
	a.Member("GET /app/calls", "viewer", func(c *ctx) error {
		cs, err := a.DB.All("SELECT * FROM calls WHERE workspace_id=?1 AND (?2='' OR status=?2) AND (?3='' OR heard LIKE '%'||?3||'%' OR reply LIKE '%'||?3||'%' OR device LIKE '%'||?3||'%' OR route LIKE '%'||?3||'%') ORDER BY id DESC LIMIT 100", c.WSID(), c.F("status"), c.F("q"))
		if err != nil {
			return err
		}
		return c.Render("calls", Row{"Title": "Calls", "Calls": s.withStages(cs), "Q": c.F("q"), "Status": c.F("status"), "All": []string{"answered", "missed", "failed", "silence", "refused"}, "Days": CallDays})
	})
	a.Member("POST /app/calls/clear", "manager", func(c *ctx) error {
		n, err := a.DB.Changed("DELETE FROM calls WHERE workspace_id=?", c.WSID())
		if err != nil {
			return err
		}
		c.Audit("calls.clear", fmt.Sprint(n))
		return c.Go("/app/calls", "All calls and their recordings are deleted.")
	})
	a.Member("GET /app/calls/{id}", "viewer", func(c *ctx) error {
		r, err := a.Record("calls", c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		snd, _ := a.DB.One("SELECT expires_at FROM sounds WHERE call_id=? AND kind='in' AND expires_at>?", r.I("id"), platform.Now())
		return c.Render("call", Row{"Title": "Call " + r.S("id"), "X": s.withStages([]Row{r})[0], "Sound": snd})
	})
	a.Member("GET /app/calls/{id}/sound", "editor", func(c *ctx) error {
		if _, err := a.Record("calls", c.WSID(), c.ID("id")); err != nil {
			return err
		}
		r, err := a.DB.One("SELECT data FROM sounds WHERE call_id=? AND kind='in' AND expires_at>?", c.ID("id"), platform.Now())
		if err != nil {
			return err
		}
		if r == nil {
			return platform.ErrNotFound
		}
		c.Audit("calls.listen", c.R.PathValue("id"))
		return play(c, r)
	})
	a.Member("POST /app/calls/{id}/delete", "manager", func(c *ctx) error {
		if _, err := a.DB.Run("DELETE FROM calls WHERE id=? AND workspace_id=?", c.ID("id"), c.WSID()); err != nil {
			return err
		}
		c.Audit("calls.delete", c.R.PathValue("id"))
		return c.Go("/app/calls", "Deleted.")
	})
	a.API("GET /api/v1/calls", "viewer", func(c *ctx) error {
		after := Row{"n": c.F("after")}.I("n")
		cs, err := a.DB.All("SELECT id,device_id,device,group_id,source,status,heard,route,reply,audio_ms,ms,created_at FROM calls WHERE workspace_id=? AND id>? ORDER BY id LIMIT 200", c.WSID(), after)
		if err != nil {
			return err
		}
		for _, r := range cs {
			r["stages"], _ = a.DB.All("SELECT kind,name,ms,ok,note FROM stages WHERE call_id=? ORDER BY id", r.I("id"))
		}
		return c.JSON(200, Row{"data": cs})
	})
	a.API("POST /api/v1/ask", "editor", func(c *ctx) error {
		var in struct {
			Text  string
			Group int64
		}
		if err := readJSON(c, &in); err != nil {
			return err
		}
		if in.Text = strings.TrimSpace(in.Text); in.Text == "" || len(in.Text) > 2000 {
			return platform.UserError("Send a text of up to 2,000 characters.")
		}
		k := &call{ws: c.WS, device: "API", source: "api", heard: in.Text, lang: "en"}
		if in.Group > 0 {
			var err error
			if k.group, err = a.Record("groups", c.WSID(), in.Group); err != nil {
				return err
			}
		}
		if err := a.Spend(c.WSID(), "calls", 1); err != nil {
			return err
		}
		if err := s.carry(c.R.Context(), k); err != nil {
			return err
		}
		return c.JSON(200, Row{"call": k.id, "status": k.status, "route": k.route, "reply": k.reply})
	})
}
