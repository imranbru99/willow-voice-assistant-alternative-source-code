// Command simulator behaves like a voice device, so that the protocol can be tried without hardware.
//
//	go run ./cmd/simulator -server http://127.0.0.1:8080 -code ABCD-EFGH -name "Test device" -text "what time is it"
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

type state struct {
	Server, Key, CheckWord string
	Profile, Version       int64
	Tag                    string
	Settings               map[string]any
}

type device struct {
	state
	file string
	http *http.Client
}

func (d *device) save() error {
	b, err := json.MarshalIndent(d.state, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(d.file, b, 0o600) // the file holds the device key
}

// call sends one request and returns status, body and entity tag.
func (d *device) call(method, path, contentType string, body []byte) (int, []byte, string, error) {
	rq, err := http.NewRequest(method, d.Server+path, bytes.NewReader(body))
	if err != nil {
		return 0, nil, "", err
	}
	if contentType != "" {
		rq.Header.Set("Content-Type", contentType)
	}
	if d.Key != "" {
		rq.Header.Set("Authorization", "Bearer "+d.Key)
	}
	if path == "/device/v1/settings" && d.Tag != "" {
		rq.Header.Set("If-None-Match", d.Tag)
	}
	rs, err := d.http.Do(rq)
	if err != nil {
		return 0, nil, "", err
	}
	defer rs.Body.Close()
	b, err := io.ReadAll(io.LimitReader(rs.Body, 8<<20))
	return rs.StatusCode, b, rs.Header.Get("ETag"), err
}

func (d *device) json(method, path string, in, out any) error {
	b, err := json.Marshal(in)
	if err != nil {
		return err
	}
	return d.read(method, path, "application/json", b, out)
}

func (d *device) read(method, path, contentType string, body []byte, out any) error {
	st, b, _, err := d.call(method, path, contentType, body)
	if err != nil {
		return err
	}
	if st > 299 {
		var e struct{ Error string }
		_ = json.Unmarshal(b, &e)
		return fmt.Errorf("server answered %d: %s", st, e.Error)
	}
	return json.Unmarshal(b, out)
}

func (d *device) enrol(code, name string) error {
	var out struct {
		Key       string
		CheckWord string `json:"check_word"`
	}
	if err := d.json("POST", "/device/v1/enrol", map[string]string{"code": code, "name": name, "hardware": "Simulator", "software": "sim 1.0"}, &out); err != nil {
		return err
	}
	d.Key, d.CheckWord = out.Key, out.CheckWord
	fmt.Printf("asked to join. The check word is “%s”: compare it in the panel before you approve\n", d.CheckWord)
	return d.save()
}

func (d *device) wait(limit time.Duration) error {
	for end := time.Now().Add(limit); ; time.Sleep(time.Second) {
		var out struct{ Status string }
		if err := d.json("GET", "/device/v1/status", nil, &out); err != nil {
			return err
		}
		if out.Status == "active" {
			return nil
		}
		if time.Now().After(end) {
			return errors.New("not approved yet. Start the simulator again after the approval")
		}
	}
}

// update fetches the settings and reports which version is in use.
func (d *device) update(broken string) error {
	st, b, tag, err := d.call("GET", "/device/v1/settings", "", nil)
	if err != nil {
		return err
	}
	if st == http.StatusNotModified {
		return nil
	}
	var in struct {
		Profile, Version int64
		Settings         map[string]any
		Error            string
	}
	if err := json.Unmarshal(b, &in); err != nil {
		return err
	}
	if st != 200 {
		return fmt.Errorf("server answered %d: %s", st, in.Error)
	}
	rep := map[string]any{"profile": in.Profile, "version": in.Version, "software": "sim 1.0"}
	if broken != "" && fmt.Sprint(in.Version) == broken {
		rep["problem"] = "simulated problem with these settings"
		fmt.Printf("version %d does not work here, reporting it and keeping version %d\n", in.Version, d.Version)
	} else {
		d.Profile, d.Version, d.Settings, d.Tag = in.Profile, in.Version, in.Settings, tag
		fmt.Printf("using version %d: %v\n", in.Version, in.Settings)
	}
	if err := d.json("POST", "/device/v1/report", rep, &struct{}{}); err != nil {
		return err
	}
	return d.save()
}

func (d *device) say(text, file, out string) error {
	var a struct {
		Status, Text, Route, Reply, Speech string
	}
	start, err := time.Now(), error(nil)
	if file != "" {
		b, e := os.ReadFile(file)
		if e != nil {
			return e
		}
		err = d.read("POST", "/device/v1/talk", "audio/wav", b, &a)
	} else {
		err = d.json("POST", "/device/v1/text", map[string]string{"text": text}, &a)
	}
	if err != nil {
		return err
	}
	fmt.Printf("heard:  %s\nroute:  %s (%s)\nreply:  %s\ntook:   %d ms\n", a.Text, a.Route, a.Status, a.Reply, time.Since(start).Milliseconds())
	if a.Speech == "" {
		return nil
	}
	st, b, _, err := d.call("GET", a.Speech, "", nil)
	if err != nil || st != 200 {
		return fmt.Errorf("the spoken answer could not be loaded: %d %v", st, err)
	}
	fmt.Printf("sound:  %d bytes, written to %s\n", len(b), out)
	return os.WriteFile(out, b, 0o600)
}

func main() {
	log.SetFlags(0)
	server := flag.String("server", "http://127.0.0.1:8080", "address of the Signalbox server")
	code := flag.String("code", "", "code from Add devices, needed the first time")
	name := flag.String("name", "Simulator", "name of this device")
	file := flag.String("state", "simulator.json", "file that keeps the device key and settings")
	text := flag.String("text", "", "send this sentence")
	wav := flag.String("wav", "", "send this recording (16-bit WAV)")
	out := flag.String("out", "answer.wav", "file for the spoken answer")
	wait := flag.Duration("wait", 5*time.Minute, "how long to wait for approval")
	loop := flag.Duration("loop", 0, "keep running and fetch settings at this interval, such as 30s")
	broken := flag.String("broken", "", "pretend that this settings version does not work")
	flag.Parse()

	d := &device{file: *file, http: &http.Client{Timeout: 2 * time.Minute}}
	if b, err := os.ReadFile(*file); err == nil {
		if err := json.Unmarshal(b, &d.state); err != nil {
			log.Fatal(err)
		}
	}
	if s := strings.TrimRight(*server, "/"); d.Server != s {
		if d.Key != "" { // never send the key of one server to another
			log.Fatalf("%s belongs to %s. Use another -state file for a new server", *file, d.Server)
		}
		d.Server = s
	}
	if d.Key == "" {
		if *code == "" {
			log.Fatal("this device has not joined yet: pass -code")
		}
		if err := d.enrol(*code, *name); err != nil {
			log.Fatal(err)
		}
	}
	if err := d.wait(*wait); err != nil {
		log.Fatal(err)
	}
	if err := d.update(*broken); err != nil {
		log.Fatal(err)
	}
	if *text != "" || *wav != "" {
		if err := d.say(*text, *wav, *out); err != nil {
			log.Fatal(err)
		}
	}
	for *loop > 0 {
		time.Sleep(max(*loop, time.Second))
		if err := d.update(*broken); err != nil {
			log.Println(err)
		}
	}
}
