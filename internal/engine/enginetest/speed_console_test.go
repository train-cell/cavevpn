//go:build !windows

package enginetest

import (
	"bytes"
	"context"
	"net"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/engine/rescue"
)

// The same test in a terminal.
func TestSpeedInATerminal(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		w.fast(true)
		type answer struct {
			code int
			text string
		}
		run := func(ctx context.Context, lang, typed string, server string, more func(*rescue.Console)) answer {
			t.Helper()
			out := &bytes.Buffer{}
			c := &rescue.Console{Lang: lang, In: strings.NewReader(typed), Out: out, Command: "sudo cavevpn", Start: "START-IT", Stop: "STOP-IT",
				Dial: func() (net.Conn, error) {
					here, there := net.Pipe()
					w.line.in <- named{there, agentapi.Caller{UID: ann, PID: 2}}
					return here, nil
				}}
			if more != nil {
				more(c)
			}
			var chosen *contracts.SpeedServer
			if server != "" {
				s, ok := rescue.SpeedServer(server)
				if !ok {
					t.Fatalf("%s is no server", server)
				}
				chosen = &s
			}
			code := c.Speed(ctx, chosen)
			if strings.Contains(out.String(), "%!") {
				t.Errorf("a text is broken: %s", out)
			}
			return answer{code, out.String()}
		}
		ctx := context.Background()
		if r := run(ctx, "en", "", "", nil); r.code != rescue.Attention || !strings.Contains(r.text, "You have not chosen a server") || !strings.Contains(r.text, ": cavevpn speed --server cloudflare") || strings.Contains(r.text, "sudo") {
			t.Errorf("without a server %+v", r)
		}
		if r := run(ctx, "en", "n\n", "https://"+speedHost+"/backend", nil); r.code != rescue.Attention || !strings.Contains(r.text, speedHost) || !strings.Contains(r.text, "Nothing was changed.") || len(w.asksForSpeed()) != 0 {
			t.Errorf("after a no %+v, asked %v", r, w.asksForSpeed())
		}
		a.connect("p1")
		if r := run(ctx, "en", "y\n", "https://"+speedHost+"/backend", nil); r.code != rescue.Fine ||
			!strings.HasSuffix(r.text, "Measuring the response.\nMeasuring the download.\nMeasuring the upload.\n\nThrough the exit: Athens\nServer: "+speedHost+"\nDownload: 100 Mbps\nUpload: 20 Mbps\nResponse: 20 ms (jitter 1.5 ms)\nResponse in download: 31 ms, in upload: 42 ms\nData used: 150 MB\n") {
			t.Errorf("%d\n%s", r.code, r.text)
		}
		if n := w.asksForSpeed(); len(n) != 1 || n[0].URL != "https://"+speedHost+"/backend/" {
			t.Errorf("asked %v", n)
		}
		if r := run(ctx, "el", "", "", nil); r.code != rescue.Fine || !strings.Contains(r.text, "Μέσα από την έξοδο: Athens\n") || !strings.Contains(r.text, "διακύμανση 1,5 ms") {
			t.Errorf("%d\n%s", r.code, r.text)
		}
		r := run(ctx, "en", "", "", func(c *rescue.Console) { c.JSON = true })
		if err := w.reg.Files["speed-result.schema.json"].ValidateJSON([]byte(r.text)); err != nil || r.code != rescue.Fine {
			t.Errorf("%d %v\n%s", r.code, err, r.text)
		}

		// Ctrl+C ends the test of the service as well.
		short, stop := context.WithTimeout(ctx, 6*time.Second)
		if r := run(short, "en", "", "", nil); r.code != rescue.Attention || !strings.HasSuffix(r.text, "The test was stopped. There is no result.\n") {
			t.Errorf("%d\n%s", r.code, r.text)
		}
		stop()
		time.Sleep(time.Second)
		if a.speeds().Running != nil {
			t.Error("the service goes on although nobody wants to know")
		}

		// Also when it comes before the service has answered.
		for i := range 20 {
			early, stop := context.WithCancel(ctx)
			go func() {
				defer stop()
				for a.speeds().Running == nil {
					runtime.Gosched()
				}
			}()
			if r := run(early, "en", "", "", nil); r.code != rescue.Attention || !strings.HasSuffix(r.text, "The test was stopped. There is no result.\n") {
				t.Fatalf("number %d: %d\n%s", i, r.code, r.text)
			}
			time.Sleep(time.Second)
			if a.speeds().Running != nil {
				t.Fatalf("number %d goes on although nobody wants to know", i)
			}
		}

		// A program gets no result, and no text that it could take for one.
		w.measure = nil
		if r := run(ctx, "en", "", "", func(c *rescue.Console) { c.JSON = true }); r.code != rescue.Attention || r.text != "" {
			t.Errorf("%+v", r)
		}
		if r := run(ctx, "en", "", "", nil); r.code != rescue.Attention || !strings.Contains(r.text, "The server of the speed test did not answer") {
			t.Errorf("%d\n%s", r.code, r.text)
		}
		if r := run(ctx, "en", "", "", func(c *rescue.Console) { c.Dial = func() (net.Conn, error) { return nil, os.ErrNotExist } }); r.code != rescue.Attention || !strings.Contains(r.text, "START-IT") {
			t.Errorf("without a service %+v", r)
		}
	})
}
