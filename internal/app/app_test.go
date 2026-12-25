package app

import (
	"math"
	"strings"
	"testing"

	"github.com/imranbru99/willow-voice-assistant-alternative-source-code/internal/platform"
)

func TestWav(t *testing.T) {
	for i := 1; i <= 5; i++ {
		b, _ := samples.ReadFile("samples/" + string(rune('0'+i)) + ".wav")
		if ms, err := wavLength(b); err != nil || ms < 1000 || ms > 4000 {
			t.Error(i, ms, err)
		}
	}
	if ms, err := wavLength(wav(make([]byte, 32000), 16000, 1)); ms != 1000 || err != nil {
		t.Error(ms, err)
	}
	stream := wav(make([]byte, 32000), 16000, 1)
	copy(stream[40:], []byte{255, 255, 255, 255}) // length unknown while streaming
	if ms, err := wavLength(stream); ms != 1000 || err != nil {
		t.Error(ms, err)
	}
	bad := wav(make([]byte, 100), 16000, 1)
	bad[34] = 8
	loop := []byte("RIFF\x00\x00\x00\x00WAVEjunk\xff\xff\xff\xffxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx")
	for i, b := range [][]byte{nil, []byte("RIFF"), []byte(strings.Repeat("x", 60)), wav(nil, 16000, 1), wav(make([]byte, 100), 96000, 1), bad, loop} {
		if _, err := wavLength(b); err == nil {
			t.Error("accepted", i)
		}
	}
}

func FuzzWav(f *testing.F) {
	f.Add(wav(make([]byte, 64), 16000, 2))
	f.Fuzz(func(_ *testing.T, b []byte) { _, _ = wavLength(b) })
}

func TestSound(t *testing.T) {
	if b, ms, err := sound("audio/pcm; rate=8000; channels=2", make([]byte, 32000)); err != nil || ms != 1000 || string(b[:4]) != "RIFF" {
		t.Error(ms, err)
	}
	if _, _, err := sound("text/plain", make([]byte, 100)); err != errType {
		t.Error(err)
	}
	if _, _, err := sound("audio/pcm; rate=99", make([]byte, 100)); err == nil {
		t.Error("rate")
	}
}

func TestFits(t *testing.T) {
	r := func(f, p string) Row { return Row{"fits": f, "phrases": p} }
	for _, x := range []struct {
		r    Row
		s    string
		ok   bool
		rest string
	}{
		{r("contains", "turn on"), "Please, turn ON the light!", true, "the light"},
		{r("contains", "turn on"), "return only", false, ""},
		{r("starts_with", "ask the office"), "Ask the office: how many?", true, "how many"},
		{r("starts_with", "ask"), "please ask", false, ""},
		{r("is_exactly", "stop\nhalt, what's up"), "What’s up?", true, ""},
		{r("is_exactly", "stop"), "stop it", false, ""},
		{r("is_anything", ""), "Hello, you", true, "Hello, you"},
		{r("is_anything", ""), "?!", false, ""},
		{r("contains", "আলো জ্বালাও"), "এখন আলো জ্বালাও", true, ""},
	} {
		if rest, ok := fits(x.r, x.s); ok != x.ok || (ok && rest != x.rest) {
			t.Errorf("%v %q: %v %q", x.r, x.s, ok, rest)
		}
	}
}

func TestWithin(t *testing.T) {
	for _, x := range []struct {
		a, b, n string
		ok      bool
	}{{"", "", "03:00", true}, {"08:00", "17:00", "17:00", false}, {"08:00", "17:00", "08:00", true}, {"22:00", "06:00", "23:10", true}, {"22:00", "06:00", "05:59", true}, {"22:00", "06:00", "12:00", false}} {
		if within(x.a, x.b, x.n) != x.ok {
			t.Error(x)
		}
	}
}

func TestWordErrors(t *testing.T) {
	for _, x := range []struct {
		a, b string
		e, n int
	}{{"turn on the light", "Turn on the light.", 0, 4}, {"turn on the light", "turn the light", 1, 4}, {"a b c", "", 3, 3}, {"a b", "a x b y", 2, 2}, {"one two", "two one", 2, 2}} {
		if e, n := wordErrors(x.a, x.b); e != x.e || n != x.n {
			t.Error(x, e, n)
		}
	}
}

func TestExtra(t *testing.T) {
	m, err := parseExtra("led_brightness = 40\n\nntp_server=pool.example.org")
	if err != nil || m["led_brightness"] != "40" || m["ntp_server"] != "pool.example.org" {
		t.Error(m, err)
	}
	for _, s := range []string{"wifi_password = x", "api_key=1", "mqtt_token = a", "note = sk-abcdefghijklmnop", "id = 0123456789abcdef0123456789abcdef", "volume = 3", "a = 1\na = 2", "Bad Name = 1", "nothing", "x = Bearer abc"} {
		if _, err := parseExtra(s); err == nil {
			t.Error("accepted", s)
		}
	}
	if s := deviceSettings(Row{"wake_word": "x", "extra": "led = 1", "token": "t", "speak": int64(1)}); strings.Contains(s, "token") || !strings.Contains(s, `"speak":true`) {
		t.Error(s)
	}
}

func TestResting(t *testing.T) {
	r := &resting{m: map[int64]*health{}}
	r.report(1, false)
	r.report(1, false)
	if r.now(1) {
		t.Error("too early")
	}
	if r.report(1, false); !r.now(1) {
		t.Error("should rest")
	}
	if r.report(1, true); r.now(1) {
		t.Error("should be back")
	}
}

func TestTrialDevices(t *testing.T) {
	d, err := platform.OpenDB(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec("CREATE TABLE groups(id INTEGER PRIMARY KEY,profile_id INTEGER); CREATE TABLE devices(id INTEGER PRIMARY KEY,workspace_id INTEGER,group_id INTEGER,status TEXT); INSERT INTO groups VALUES(1,5)"); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 20; i++ {
		_, _ = d.Run("INSERT INTO devices VALUES(?,1,1,'active')", i)
	}
	s := newService(&platform.App{DB: d})
	p := Row{"id": int64(5), "workspace_id": int64(1), "candidate": int64(3), "stable": int64(2)}
	last := map[int64]bool{}
	for _, sh := range []int64{0, 10, 25, 50, 100} {
		p["share"] = sh
		now := map[int64]bool{}
		for _, id := range s.trialDevices(p) {
			now[id] = true
		}
		if want := max(1, int(math.Ceil(20*float64(sh)/100))); len(now) != want {
			t.Error(sh, len(now), want)
		}
		for id := range last {
			if !now[id] {
				t.Error("a device left the trial at", sh)
			}
		}
		last = now
	}
	p["halted"] = "x"
	if s.offered(p, 1) != 2 {
		t.Error("a stopped version must not be offered")
	}
}
