package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/imranbru99/willow-voice-assistant-alternative-source-code/internal/platform"
)

// MaxClips is the number of recordings a workspace can keep on the bench.
const MaxClips = 50

// wordErrors counts the words that must be changed, added or removed to turn got into want.
func wordErrors(want, got string) (edits, total int) {
	a, b := words(want), words(got)
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := range a {
		prev := row[0]
		row[0] = i + 1
		for j := range b {
			cost := 1
			if a[i] == b[j] {
				cost = 0
			}
			prev, row[j+1] = row[j+1], min(row[j+1]+1, row[j]+1, prev+cost)
		}
	}
	return row[len(b)], len(a)
}

func (s *service) addClip(ws, user int64, text, lang string, b []byte) error {
	ms, err := wavLength(b)
	if err != nil {
		return err
	}
	if text = strings.TrimSpace(text); len(words(text)) == 0 || len(text) > 500 {
		return platform.UserError("Write exactly what is said, in up to 500 characters.")
	}
	if ms > 30000 {
		return platform.UserError("The recording is longer than 30 seconds.")
	}
	if lang != "" && !langRe.MatchString(lang) {
		return platform.UserError("Write the language as two or three small letters, such as en.")
	}
	n, err := s.a.DB.Changed("INSERT INTO clips(workspace_id,text,lang,ms,data,created_by,created_at) SELECT ?1,?2,?3,?4,?5,?6,?7 WHERE (SELECT COUNT(*) FROM clips WHERE workspace_id=?1)<?8", ws, text, lang, ms, b, user, platform.Now(), MaxClips)
	if err == nil && n == 0 {
		err = platform.UserError(fmt.Sprintf("The bench holds up to %d recordings.", MaxClips))
	}
	return err
}

type score struct {
	Name                    string
	N, Failed, Edits, Words int64
	Half, Slow              int64
	Rate                    string
	Best                    bool
	times                   []int64
	perMille                int64
}

func scores(rs []Row) []*score {
	by, out := map[string]*score{}, []*score{}
	for _, r := range rs {
		x := by[r.S("service")]
		if x == nil {
			x = &score{Name: r.S("service")}
			by[x.Name] = x
			out = append(out, x)
		}
		x.N++
		if r.S("error") != "" {
			x.Failed++
			continue
		}
		x.Edits += r.I("edits")
		x.Words += r.I("words")
		x.times = append(x.times, r.I("ms"))
	}
	for _, x := range out {
		x.Rate, x.perMille = "–", 1<<30
		if len(x.times) > 0 {
			slices.Sort(x.times)
			x.Half, x.Slow = x.times[(len(x.times)-1)/2], x.times[len(x.times)-1]
			x.Rate, x.perMille = fmt.Sprintf("%.1f %%", float64(x.Edits)*100/float64(max(1, x.Words))), x.Edits*1000/max(1, x.Words)+x.Failed*1000
		}
	}
	slices.SortStableFunc(out, func(a, b *score) int { return int(a.perMille - b.perMille) })
	if len(out) > 1 && out[0].perMille < out[1].perMille {
		out[0].Best = true
	}
	return out
}

func (s *service) benchRoutes() {
	a := s.a
	a.Member("GET /app/bench", "viewer", func(c *ctx) error {
		cl, err := a.DB.All("SELECT id,text,lang,ms,created_at FROM clips WHERE workspace_id=? ORDER BY id", c.WSID())
		if err != nil {
			return err
		}
		sv, _ := a.DB.All("SELECT id,name,model,status FROM services WHERE workspace_id=? AND kind='hears' ORDER BY rank,id LIMIT 10", c.WSID())
		tr, _ := a.DB.All("SELECT t.*,(SELECT COUNT(*) FROM results WHERE trial_id=t.id) AS n FROM trials t WHERE workspace_id=? ORDER BY id DESC LIMIT 20", c.WSID())
		d := Row{"Title": "Bench", "Clips": cl, "Services": sv, "Trials": tr, "Max": MaxClips}
		for _, t := range tr {
			if t.S("status") == "done" {
				rs, _ := a.DB.All("SELECT service,edits,words,ms,error FROM results WHERE trial_id=? ORDER BY id", t.I("id"))
				d["Latest"], d["Scores"] = t, scores(rs)
				break
			}
		}
		return c.Render("bench", d)
	})
	a.Member("POST /app/bench/clips", "editor", func(c *ctx) error {
		f, h, err := c.R.FormFile("sound")
		if err != nil {
			return platform.UserError("Choose a WAV file.")
		}
		defer f.Close()
		b, err := io.ReadAll(io.LimitReader(f, MaxAudio+1))
		if err != nil || h.Size > MaxAudio {
			return platform.UserError("The recording is larger than 2 MB.")
		}
		if err := s.addClip(c.WSID(), c.UID(), c.F("text"), c.F("lang"), b); err != nil {
			return err
		}
		c.Audit("bench.add", platform.Trunc(80, c.F("text")))
		return c.Go("/app/bench", "Recording added.")
	})
	a.Member("POST /app/calls/{id}/clip", "editor", func(c *ctx) error {
		if _, err := a.Record("calls", c.WSID(), c.ID("id")); err != nil {
			return err
		}
		r, err := a.DB.One("SELECT data FROM sounds WHERE call_id=? AND kind='in' AND expires_at>?", c.ID("id"), platform.Now())
		if err != nil {
			return err
		}
		if r == nil {
			return platform.UserError("The recording of this call is no longer stored.")
		}
		if err := s.addClip(c.WSID(), c.UID(), c.F("text"), c.F("lang"), bytesOf(r["data"])); err != nil {
			return err
		}
		c.Audit("bench.add", "from call "+c.R.PathValue("id"))
		return c.Go("/app/bench", "Recording added. It stays on the bench until you delete it.")
	})
	a.Member("GET /app/bench/clips/{id}", "editor", func(c *ctx) error {
		r, err := a.Record("clips", c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		return play(c, r)
	})
	a.Member("POST /app/bench/clips/{id}/delete", "editor", func(c *ctx) error {
		if _, err := a.DB.Run("DELETE FROM clips WHERE id=? AND workspace_id=?", c.ID("id"), c.WSID()); err != nil {
			return err
		}
		c.Audit("bench.delete", c.R.PathValue("id"))
		return c.Go("/app/bench", "Recording deleted.")
	})
	a.Member("POST /app/bench/run", "editor", func(c *ctx) error {
		if err := c.R.ParseForm(); err != nil {
			return err
		}
		ids := []int64{}
		for _, v := range c.R.Form["service"] {
			id := Row{"n": v}.I("n")
			if r, err := a.Record("services", c.WSID(), id); err == nil && r.S("kind") == "hears" && !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
		n := a.DB.Int("SELECT COUNT(*) FROM clips WHERE workspace_id=?", c.WSID()) * int64(len(ids))
		if n == 0 {
			return platform.UserError("Choose at least one service and add a recording.")
		}
		if a.DB.Int("SELECT COUNT(*) FROM trials WHERE workspace_id=? AND status IN('queued','running')", c.WSID()) > 0 {
			return platform.UserError("A comparison is still running.")
		}
		if err := a.Spend(c.WSID(), "calls", n); err != nil {
			return err
		}
		b, _ := json.Marshal(ids)
		id, err := a.DB.Insert("trials", Row{"workspace_id": c.WSID(), "total": n, "services": string(b), "created_by": c.UID(), "created_at": platform.Now()})
		if err != nil {
			return err
		}
		c.Audit("bench.run", fmt.Sprintf("%d requests", n))
		return c.Go(fmt.Sprintf("/app/bench/%d", id), "")
	})
	a.Member("GET /app/bench/{id}", "viewer", func(c *ctx) error {
		t, err := a.Record("trials", c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		rs, err := a.DB.All("SELECT * FROM results WHERE trial_id=? ORDER BY want,id", t.I("id"))
		if err != nil {
			return err
		}
		return c.Render("trial", Row{"Title": "Comparison " + t.S("id"), "T": t, "Results": rs, "Scores": scores(rs), "N": len(rs)})
	})
}

// nextTrial starts waiting comparisons. A slow one never holds up the others.
func (s *service) nextTrial(x context.Context) {
	for {
		select {
		case s.slots <- struct{}{}:
		default:
			return
		}
		ts, err := s.a.DB.All("UPDATE trials SET status='running' WHERE id=(SELECT id FROM trials WHERE status='queued' ORDER BY id LIMIT 1) RETURNING *")
		if err != nil || len(ts) == 0 {
			<-s.slots
			return
		}
		go func() {
			defer func() {
				<-s.slots
				if v := recover(); v != nil {
					slog.Error("bench", "value", v)
				}
			}()
			s.runTrial(x, ts[0])
		}()
	}
}

func (s *service) runTrial(x context.Context, t Row) {
	db := s.a.DB
	var ids []int64
	_ = json.Unmarshal([]byte(t.S("services")), &ids)
	cl, err := db.All("SELECT * FROM clips WHERE workspace_id=? ORDER BY id", t.I("workspace_id"))
	if err != nil {
		slog.Error("bench", "err", err)
	}
	var wg sync.WaitGroup
	for _, id := range ids {
		sv, _ := db.One("SELECT * FROM services WHERE id=? AND workspace_id=?", id, t.I("workspace_id"))
		if sv == nil {
			continue
		}
		wg.Go(func() { // services side by side, recordings one after the other, so that delays are comparable
			for _, c := range cl {
				if x.Err() != nil || s.a.DB.Int("SELECT COUNT(*) FROM trials WHERE id=?", t.I("id")) == 0 {
					return
				}
				from := time.Now()
				got, err := s.hear(x, sv, bytesOf(c["data"]), c.S("lang"))
				r := Row{"trial_id": t.I("id"), "service": sv.S("name"), "want": c.S("text"), "got": got, "ms": time.Since(from).Milliseconds()}
				if err != nil {
					r["error"] = reason(err)
				} else {
					e, w := wordErrors(c.S("text"), got)
					r["edits"], r["words"] = e, w
				}
				if _, err := db.Insert("results", r); err != nil {
					slog.Error("bench", "err", err)
				}
				s.a.Hub.Publish(topic(t.I("workspace_id")), "trial", Row{"id": t.I("id")})
			}
		})
	}
	wg.Wait()
	if x.Err() != nil {
		return // marked as interrupted at the next start
	}
	if _, err := db.Run("UPDATE trials SET status='done',done_at=? WHERE id=?", platform.Now(), t.I("id")); err != nil {
		slog.Error("bench", "err", err)
	}
	s.a.Hub.Publish(topic(t.I("workspace_id")), "trial", Row{"id": t.I("id")})
}
