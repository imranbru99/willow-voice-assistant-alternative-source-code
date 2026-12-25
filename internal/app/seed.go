package app

import (
	"fmt"

	"github.com/imranbru99/willow-voice-assistant-alternative-source-code/internal/platform"
)

// Seed adds sample records for the demo. The times in it are examples, not measurements.
func Seed(a *platform.App, ws, owner int64) error {
	s, now := newService(a), platform.Now()
	shop, err := s.basics(ws, owner)
	if err != nil {
		return err
	}
	add := func(t string, r Row) int64 {
		if err != nil {
			return 0
		}
		x := Row{"workspace_id": ws, "created_by": owner, "created_at": now - 20*86400}
		for k, v := range r {
			x[k] = v
		}
		var id int64
		id, err = a.DB.Insert(t, x)
		return id
	}
	quiet := Row{"name": "Quiet rooms", "wake_word": "hey signal", "language": "en", "volume": int64(35), "mic_gain": int64(18), "silence_ms": int64(700), "max_seconds": int64(10), "speak": 1, "extra": "led_brightness = 15", "stable": 2, "candidate": 3, "share": 25}
	q := add("profiles", quiet)
	for n, v := range []struct {
		silence, volume int64
		note            string
	}{{700, 45, "First version"}, {700, 35, "Quieter after complaints"}, {500, 35, "Answer sooner"}} {
		quiet["silence_ms"], quiet["volume"] = v.silence, v.volume
		add("versions", Row{"profile_id": q, "n": n + 1, "settings": deviceSettings(quiet), "note": v.note, "created_at": now - int64(12-5*n)*86400})
	}
	_, _ = a.DB.Run("UPDATE profiles SET silence_ms=500 WHERE id=?", q)
	office := add("groups", Row{"name": "Office", "profile_id": q, "record": 1, "keep_days": 14, "note": "People agreed to recordings during the trial."})
	_, _ = a.DB.Run("UPDATE groups SET note='Loud machines, so the microphones need less gain.' WHERE id=?", shop)
	fast := add("services", Row{"name": "Workshop server", "kind": "hears", "address": "http://127.0.0.1:9000/v1", "model": "whisper-small", "rank": 10, "patience": 4, "status": "paused"})
	big := add("services", Row{"name": "Hosted service", "kind": "hears", "address": "https://speech.example.com/v1", "model": "whisper-large", "rank": 20, "patience": 8, "status": "paused"})
	add("services", Row{"name": "House voice", "kind": "speaks", "address": "http://127.0.0.1:9001/v1", "model": "tts-1", "voice": "alloy", "rank": 10, "patience": 6, "status": "paused"})
	for _, r := range []Row{
		{"name": "Help", "rank": 5, "fits": "contains", "phrases": "call for help\nemergency", "target": "web_request", "address": "https://alerts.example.com/voice", "status": "active"},
		{"name": "Lights and heating", "rank": 20, "fits": "contains", "phrases": "turn on\nturn off\nset the", "target": "home_assistant", "address": "https://home.example.com", "carry_on": 1, "status": "active"},
		{"name": "Message for the office", "rank": 30, "fits": "starts_with", "phrases": "ask the office\ntell the office", "group_id": shop, "from_time": "08:00", "to_time": "17:00", "target": "web_request", "address": "https://office.example.com/messages", "status": "active"},
	} {
		add("routes", r)
	}
	dev := []struct {
		name, place, hw string
		group, ver      int64
		seen            int64
		status          string
	}{
		{"Bench 1", "Next to the lathe", "ESP32-S3 box", shop, 1, 20, "active"}, {"Bench 2", "Paint corner", "ESP32-S3 box", shop, 1, 45, "active"}, {"Loading dock", "Gate B", "ESP32-S3 box", shop, 1, 31, "active"}, {"Greenhouse", "Door", "Raspberry Pi Zero 2", shop, 1, 5 * 3600, "active"},
		{"Reception", "Front desk", "ESP32-S3 box", office, 2, 12, "active"}, {"Meeting room", "First floor", "ESP32-S3 box", office, 2, 58, "active"}, {"Kitchen", "First floor", "ESP32-S3 box", office, 2, 40, "active"}, {"Studio", "Second floor", "Raspberry Pi Zero 2", office, 2, 33, "active"},
		{"Bench 3", "", "ESP32-S3 box", shop, 0, 64, "pending"},
	}
	ids := map[string]int64{}
	for _, d := range dev {
		prof := q
		if d.group == shop {
			prof = a.DB.Int("SELECT profile_id FROM groups WHERE id=?", shop)
		}
		r := Row{"name": d.name, "place": d.place, "hardware": d.hw, "software": "1.4.2", "group_id": d.group, "status": d.status, "check_word": "copper lantern", "seen_at": now - d.seen, "created_at": now - 15*86400}
		if d.ver > 0 {
			r["applied"], r["applied_profile"] = d.ver, prof
		}
		ids[d.name] = add("devices", r)
	}
	if err != nil {
		return err
	}
	p, err := a.DB.One("SELECT * FROM profiles WHERE id=?", q)
	if err != nil {
		return err
	}
	for _, id := range s.trialDevices(p) {
		_, _ = a.DB.Run("UPDATE devices SET applied=3 WHERE id=?", id)
	}
	clips := []string{"turn on the workshop lights", "what time is it", "ask the office how many chairs are left", "call for help at the loading dock", "set the greenhouse to twenty degrees"}
	wavs := [][]byte{}
	for i, t := range clips {
		b, err := samples.ReadFile(fmt.Sprintf("samples/%d.wav", i+1))
		if err != nil {
			return err
		}
		wavs = append(wavs, b)
		if err := s.addClip(ws, owner, t, "en", b); err != nil {
			return err
		}
	}
	type st struct {
		kind, name string
		ms         int64
		ok         int
		note       string
	}
	for i, c := range []struct {
		dev, heard, route, reply, status string
		group                            int64
		clip                             int
		ago                              int64
		st                               []st
	}{
		{"Kitchen", "What time is it?", "Clock", "It is 09:12.", "answered", office, 2, 7300, []st{{"hear", "Workshop server", 370, 1, ""}, {"route", "Routes", 1, 1, ""}, {"act", "Clock", 0, 1, ""}, {"speak", "House voice", 240, 1, ""}}},
		{"Greenhouse", "Set the greenhouse to twenty degrees.", "Lights and heating", "The greenhouse is set to 20 degrees.", "answered", shop, 5, 18200, []st{{"hear", "Workshop server", 520, 1, ""}, {"route", "Routes", 1, 1, ""}, {"act", "Lights and heating", 210, 1, ""}, {"speak", "House voice", 390, 1, ""}}},
		{"Studio", "", "", "", "silence", office, 0, 5400, []st{{"hear", "Workshop server", 340, 1, ""}}},
		{"Bench 2", "Ask the office how many chairs are left.", "Message for the office", "That did not work.", "failed", shop, 3, 3100, []st{{"hear", "Workshop server", 480, 1, ""}, {"route", "Routes", 1, 1, ""}, {"act", "Message for the office", 1240, 0, "Answered with status 503."}, {"speak", "House voice", 260, 1, ""}}},
		{"Reception", "Who won the football match yesterday?", "Everything else", "I do not know yesterday's results.", "answered", office, 0, 1500, []st{{"hear", "Workshop server", 560, 1, ""}, {"route", "Routes", 1, 1, ""}, {"act", "Everything else", 1380, 1, ""}, {"speak", "House voice", 410, 1, ""}}},
		{"Loading dock", "Call for help at the loading dock.", "Help", "Help is on the way to the loading dock.", "answered", shop, 4, 760, []st{{"hear", "Workshop server", 1900, 0, "No answer in time."}, {"hear", "Hosted service", 830, 1, ""}, {"route", "Routes", 1, 1, ""}, {"act", "Help", 190, 1, ""}, {"speak", "House voice", 330, 1, ""}}},
		{"Meeting room", "What is the time?", "Clock", "It is 11:06.", "answered", office, 2, 240, []st{{"hear", "Workshop server", 350, 1, ""}, {"route", "Routes", 1, 1, ""}, {"act", "Clock", 0, 1, ""}, {"speak", "House voice", 230, 1, ""}}},
		{"Bench 1", "Turn on the workshop lights.", "Lights and heating", "The workshop lights are on.", "answered", shop, 1, 50, []st{{"hear", "Workshop server", 410, 1, ""}, {"route", "Routes", 1, 1, ""}, {"act", "Lights and heating", 160, 1, ""}, {"speak", "House voice", 300, 1, ""}}},
	} {
		total, r := int64(0), Row{"workspace_id": ws, "device_id": ids[c.dev], "device": c.dev, "group_id": c.group, "source": "voice", "status": c.status, "heard": c.heard, "route": c.route, "reply": c.reply, "created_at": now - c.ago}
		for _, x := range c.st {
			total += x.ms
		}
		r["ms"], r["audio_ms"] = total, 1400+int64(i)*170
		id, err := a.DB.Insert("calls", r)
		if err != nil {
			return err
		}
		for _, x := range c.st {
			if _, err := a.DB.Insert("stages", Row{"call_id": id, "kind": x.kind, "name": x.name, "ms": x.ms, "ok": x.ok, "note": x.note}); err != nil {
				return err
			}
		}
		if c.group == office && c.clip > 0 {
			if _, err := a.DB.Insert("sounds", Row{"call_id": id, "kind": "in", "data": wavs[c.clip-1], "created_at": now - c.ago, "expires_at": now + 14*86400}); err != nil {
				return err
			}
		}
	}
	t, err := a.DB.Insert("trials", Row{"workspace_id": ws, "status": "done", "note": "Sample data", "total": 10, "services": fmt.Sprintf("[%d,%d]", fast, big), "created_by": owner, "created_at": now - 86400, "done_at": now - 86390})
	if err != nil {
		return err
	}
	for i, w := range clips {
		for j, got := range [][]string{{"Turn on the workshop lights.", "What time is it?", "Ask the office how many shares are left.", "Call for help at the loading dog.", "Set the greenhouse to 20 degrees."}, {"Turn on the workshop lights.", "What time is it?", "Ask the office how many chairs are left.", "Call for help at the loading dock.", "Set the greenhouse to twenty degrees."}} {
			e, n := wordErrors(w, got[i])
			if _, err := a.DB.Insert("results", Row{"trial_id": t, "service": []string{"Workshop server", "Hosted service"}[j], "want": w, "got": got[i], "edits": e, "words": n, "ms": []int64{390, 860}[j] + int64(i*37)}); err != nil {
				return err
			}
		}
	}
	return nil
}
