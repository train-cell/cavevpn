package advice

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestOnlyAProgramOnThisComputer(t *testing.T) {
	for _, s := range []string{"http://127.0.0.1:11434", "http://127.0.0.1:11434/", "http://[::1]:8080", "http://127.8.9.1"} {
		if !ValidURL(s) {
			t.Errorf("%s is refused", s)
		}
	}
	for _, s := range []string{"", "127.0.0.1:11434", "https://127.0.0.1:1", "http://localhost:11434", "http://192.168.1.5:11434", "http://0.0.0.0:11434", "http://[::]:1",
		"http://10.0.0.1", "http://example.org", "http://127.0.0.1.example.org", "http://user:pass@127.0.0.1:1", "http://127.0.0.1:1/v1", "http://127.0.0.1:1?x=1", "http://127.0.0.1:1#x",
		"http://127.0.0.1:0", "http://127.0.0.1:99999", "http://[::ffff:127.0.0.1]:1", "http://[::1%25lo]:1", "http://2130706433:1", "http://127.1:1", "http://127.0.0.1:1\n", "file:///etc/passwd", "unix:///run/x"} {
		if ValidURL(s) {
			t.Errorf("%q is accepted", s)
		}
	}
	for s, want := range map[string]bool{"qwen3:4b": true, "org/model-7B.gguf@q4": true, "": false, "a b": false, "a\nb": false, "../x": false, "<b>": false, strings.Repeat("a", 101): false} {
		if ValidName(s) != want {
			t.Errorf("name %q", s)
		}
	}
}

func says(content string) string {
	b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": content}}}})
	return string(b)
}

func ask(t *testing.T, limit time.Duration, h http.HandlerFunc) (string, error) {
	t.Helper()
	s := httptest.NewServer(h)
	defer s.Close()
	defer s.CloseClientConnections()
	ctx, cancel := context.WithTimeout(t.Context(), limit)
	defer cancel()
	return Complete(ctx, s.URL, "small:1b", Facts{Topic: State, State: "OFF"}.Messages("en"))
}

func TestOneQuestionToTheModel(t *testing.T) {
	got, err := ask(t, 5*time.Second, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var q struct {
			Model    string
			Stream   bool
			Messages []Message
		}
		if json.Unmarshal(b, &q) != nil || r.Method != "POST" || r.URL.Path != "/v1/chat/completions" || q.Model != "small:1b" || q.Stream || len(q.Messages) != 2 || q.Messages[0].Role != "system" {
			t.Errorf("asked %s %s %s", r.Method, r.URL.Path, b)
		}
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.UserAgent() != "advice" {
			t.Errorf("headers %v", r.Header)
		}
		_, _ = io.WriteString(w, says("hello"))
	})
	if got != "hello" || err != nil {
		t.Errorf("%q, %v", got, err)
	}
}

func TestModelThatDoesNotAnswerProperly(t *testing.T) {
	var outside atomic.Int32
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { outside.Add(1); _, _ = io.WriteString(w, says("caught")) }))
	defer elsewhere.Close()
	for name, h := range map[string]http.HandlerFunc{
		"redirect outside": func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, elsewhere.URL+"/v1/chat/completions", http.StatusTemporaryRedirect)
		},
		"redirect and text": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", elsewhere.URL)
			w.WriteHeader(302)
			_, _ = io.WriteString(w, says("caught"))
		},
		"unknown model": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(404)
			_, _ = io.WriteString(w, says("caught"))
		},
		"a page":     func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "<html>hello</html>") },
		"no choices": func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"choices":[]}`) },
		"far too much": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, says(strings.Repeat("a", maxAnswer)))
		},
		"hangs up": func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) },
		"compressed anyway": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Encoding", "gzip")
			_, _ = w.Write([]byte{0x1f, 0x8b, 8, 0})
		},
	} {
		if got, err := ask(t, 5*time.Second, h); got != "" || !errors.Is(err, ErrUnreachable) {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}
	if outside.Load() != 0 {
		t.Error("the redirect was followed")
	}
}

func TestModelThatNeverEnds(t *testing.T) {
	for name, h := range map[string]http.HandlerFunc{
		"silent": func(_ http.ResponseWriter, r *http.Request) { _, _ = io.Copy(io.Discard, r.Body); <-r.Context().Done() },
		"drips": func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			for r.Context().Err() == nil {
				_, _ = io.WriteString(w, " ")
				_ = http.NewResponseController(w).Flush()
				time.Sleep(20 * time.Millisecond)
			}
		},
	} {
		begin := time.Now()
		if got, err := ask(t, 300*time.Millisecond, h); got != "" || !errors.Is(err, context.DeadlineExceeded) || time.Since(begin) > 3*time.Second {
			t.Errorf("%s: %q, %v after %s", name, got, err, time.Since(begin))
		}
	}
}
