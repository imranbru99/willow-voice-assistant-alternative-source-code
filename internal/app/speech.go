package app

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/imranbru99/willow-voice-assistant-alternative-source-code/internal/agent"
	"github.com/imranbru99/willow-voice-assistant-alternative-source-code/internal/platform"
)

// MaxAudio is the largest recording in bytes. It fits 30 seconds of 16-bit mono sound at 32 kHz.
const MaxAudio = 2 << 20

var errAudio = platform.UserError("Send 16-bit PCM sound as a WAV file with one or two channels at 8,000 to 48,000 Hz.")

// wavLength checks a WAV file and returns its duration in milliseconds.
func wavLength(b []byte) (int64, error) {
	if len(b) < 44 || string(b[:4]) != "RIFF" || string(b[8:12]) != "WAVE" {
		return 0, errAudio
	}
	rate, block := uint32(0), uint32(0)
	for p := 12; p+8 <= len(b); {
		n := int64(binary.LittleEndian.Uint32(b[p+4:]))
		body := b[p+8:]
		switch string(b[p : p+4]) {
		case "fmt ":
			if n < 16 || len(body) < 16 {
				return 0, errAudio
			}
			ch, bits := binary.LittleEndian.Uint16(body[2:]), binary.LittleEndian.Uint16(body[14:])
			rate = binary.LittleEndian.Uint32(body[4:])
			if binary.LittleEndian.Uint16(body) != 1 || bits != 16 || ch < 1 || ch > 2 || rate < 8000 || rate > 48000 {
				return 0, errAudio
			}
			block = uint32(ch) * 2
		case "data":
			if rate == 0 {
				return 0, errAudio
			}
			// devices that stream do not know the length and write 0 or the maximum
			size := int64(len(body))
			if n > 0 && n < size {
				size = n
			}
			if size < int64(block) {
				return 0, platform.UserError("The recording is empty.")
			}
			return size * 1000 / int64(rate*block), nil
		}
		if n%2 == 1 {
			n++
		}
		if n > int64(len(body)) {
			break
		}
		p += 8 + int(n)
	}
	return 0, errAudio
}

// wav puts a header in front of raw little-endian samples.
func wav(pcm []byte, rate, channels int) []byte {
	var h bytes.Buffer
	h.WriteString("RIFF")
	for _, v := range []any{uint32(36 + len(pcm)), []byte("WAVEfmt "), uint32(16), uint16(1), uint16(channels), uint32(rate), uint32(rate * channels * 2), uint16(channels * 2), uint16(16), []byte("data"), uint32(len(pcm))} {
		_ = binary.Write(&h, binary.LittleEndian, v)
	}
	return append(h.Bytes(), pcm...)
}

// sound turns a request body into a checked WAV file.
func sound(contentType string, b []byte) ([]byte, int64, error) {
	t, p, _ := mime.ParseMediaType(contentType)
	switch t {
	case "audio/wav", "audio/x-wav", "audio/wave", "audio/vnd.wave":
	case "audio/pcm":
		num := func(k string, d int) int {
			if v, err := strconv.Atoi(p[k]); err == nil {
				return v
			}
			return d
		}
		rate, ch := num("rate", 16000), num("channels", 1)
		if rate < 8000 || rate > 48000 || ch < 1 || ch > 2 {
			return nil, 0, errAudio
		}
		b = wav(b, rate, ch)
	default:
		return nil, 0, errType
	}
	ms, err := wavLength(b)
	return b, ms, err
}

var errType = platform.UserError("Use the content type audio/wav, or audio/pcm with rate and channels.")

// health remembers failures of one service.
type health struct {
	fails int
	until time.Time
}

// resting keeps services that failed three times in a row out of the way for a minute.
type resting struct {
	mu sync.Mutex
	m  map[int64]*health
}

func (r *resting) report(id int64, ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	h := r.m[id]
	if ok || h == nil {
		h = &health{}
		r.m[id] = h
	}
	if !ok {
		if h.fails++; h.fails >= 3 {
			h.until = time.Now().Add(time.Minute)
		}
	}
}

func (r *resting) clear(id int64) { r.mu.Lock(); delete(r.m, id); r.mu.Unlock() }

func (r *resting) now(id int64) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	h := r.m[id]
	return h != nil && time.Now().Before(h.until)
}

// speechServices returns active services of a kind. Resting ones come last, so they are still used when nothing else is left.
func (s *service) speechServices(ws int64, kind string) ([]Row, error) {
	rs, err := s.a.DB.All("SELECT * FROM services WHERE workspace_id=? AND kind=? AND status='active' ORDER BY rank,id LIMIT 10", ws, kind)
	slices.SortStableFunc(rs, func(a, b Row) int {
		x, y := s.rest.now(a.I("id")), s.rest.now(b.I("id"))
		switch {
		case x == y:
			return 0
		case x:
			return 1
		}
		return -1
	})
	return rs, err
}

// reason describes a failed request without addresses or keys.
func reason(err error) string {
	var ue platform.UserError
	var ne net.Error
	var mf *agent.Failure
	switch {
	case errors.As(err, &mf): // the kit writes these texts so that they are safe to show
		return strings.ToUpper(mf.Error()[:1]) + mf.Error()[1:] + "."
	case errors.As(err, &ue):
		return ue.Error()
	case strings.Contains(err.Error(), "addresses are blocked"):
		return "The address is private, and this server does not allow private addresses."
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		return "No answer in time."
	}
	return "The address could not be reached."
}

func (s *service) send(x context.Context, address, contentType, token string, body io.Reader, limit int64) ([]byte, string, error) {
	rq, err := http.NewRequestWithContext(x, "POST", address, body)
	if err != nil {
		return nil, "", platform.UserError("The address is not valid.")
	}
	rq.Header.Set("Content-Type", contentType)
	if t := s.a.Open(token); t != "" {
		rq.Header.Set("Authorization", "Bearer "+t)
	}
	rs, err := agent.Client(s.a.Cfg.AllowPrivateNet, 30*time.Second).Do(rq)
	if err != nil {
		return nil, "", err
	}
	defer rs.Body.Close()
	b, err := io.ReadAll(io.LimitReader(rs.Body, limit+1))
	if err != nil {
		return nil, "", err
	}
	if rs.StatusCode < 200 || rs.StatusCode > 299 {
		slog.Warn("service refused the request", "status", rs.StatusCode, "answer", platform.Trunc(300, string(b))) // people see the status only
		return nil, "", platform.UserError(fmt.Sprintf("Answered with status %d.", rs.StatusCode))
	}
	if int64(len(b)) > limit {
		return nil, "", platform.UserError("The answer is too large.")
	}
	return b, rs.Header.Get("Content-Type"), nil
}

func patience(sv Row) time.Duration {
	return time.Duration(max(1, min(30, sv.I("patience")))) * time.Second
}

// hear asks one service for the text of a recording.
func (s *service) hear(x context.Context, sv Row, audio []byte, lang string) (string, error) {
	x, cancel := context.WithTimeout(x, patience(sv))
	defer cancel()
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	_ = w.WriteField("model", sv.S("model"))
	_ = w.WriteField("response_format", "json")
	if lang != "" {
		_ = w.WriteField("language", lang)
	}
	f, err := w.CreateFormFile("file", "speech.wav")
	if err == nil {
		_, err = f.Write(audio)
	}
	if err == nil {
		err = w.Close()
	}
	if err != nil {
		return "", err
	}
	raw, _, err := s.send(x, strings.TrimRight(sv.S("address"), "/")+"/audio/transcriptions", w.FormDataContentType(), sv.S("token"), &b, 1<<20)
	if err != nil {
		return "", err
	}
	var out struct{ Text *string }
	if json.Unmarshal(raw, &out) != nil || out.Text == nil {
		return "", platform.UserError("The answer had no text field.")
	}
	return platform.Trunc(2000, strings.TrimSpace(*out.Text)), nil
}

// speakWith asks one service for the sound of a text.
func (s *service) speakWith(x context.Context, sv Row, text string) ([]byte, error) {
	x, cancel := context.WithTimeout(x, patience(sv))
	defer cancel()
	b, _ := json.Marshal(Row{"model": sv.S("model"), "voice": sv.S("voice"), "input": text, "response_format": "wav"})
	out, _, err := s.send(x, strings.TrimRight(sv.S("address"), "/")+"/audio/speech", "application/json", sv.S("token"), bytes.NewReader(b), 6<<20)
	if err != nil {
		return nil, err
	}
	if _, err := wavLength(out); err != nil {
		return nil, platform.UserError("The answer was not a 16-bit WAV file.")
	}
	return out, nil
}
