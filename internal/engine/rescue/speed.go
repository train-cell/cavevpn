package rescue

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/ipc"
	"github.com/train-cell/cavevpn/internal/speed"
)

const speedLook = 250 * time.Millisecond

// SpeedServer reads what a person typed: the name of the one service that has
// a name, or the address of a server with LibreSpeed.
func SpeedServer(s string) (contracts.SpeedServer, bool) {
	out := contracts.SpeedServer{Kind: speed.LibreSpeed, URL: s}
	if strings.EqualFold(s, speed.Cloudflare) {
		out = contracts.SpeedServer{Kind: speed.Cloudflare, URL: speed.CloudflareURL}
	} else if !strings.HasSuffix(s, "/") {
		out.URL += "/" // the way the window writes it
	}
	return out, speed.Server{Kind: out.Kind, URL: out.URL}.Valid()
}

// Speed measures the line the way the window does. The service does the work, so
// the numbers are the same and are found there as well.
func (c *Console) Speed(ctx context.Context, server *contracts.SpeedServer) int {
	nc, err := c.Dial()
	if err != nil {
		if errors.Is(err, fs.ErrPermission) {
			return c.unanswered("PERMISSION_DENIED")
		}
		return c.unanswered("")
	}
	s := &scene{client: ipc.NewClient(nc)}
	defer s.close()
	if server != nil {
		if code := c.choose(ctx, s, *server); code != Fine {
			return code
		}
	}
	// The answer is waited for also after Ctrl+C. Only then is it known whether a
	// test runs that has to be stopped.
	var begun contracts.SpeedRunResponse
	if err := c.change(context.WithoutCancel(ctx), s, "speed.run", struct{}{}, &begun); err != nil {
		code := c.refused(err)
		if err.Error() == "SPEED_NO_SERVER" && !c.JSON {
			me := strings.TrimPrefix(c.Command, "sudo ") // the choice belongs to the person and not to the administrator
			c.say("speed choose", me+" speed --server cloudflare", me+" speed --server https://speed.example.net")
		}
		return code
	}
	phase := ""
	for {
		select {
		case <-ctx.Done():
			// Nobody is left who wants to know, and it uses up data.
			last, cancel := context.WithTimeout(context.WithoutCancel(ctx), patience)
			defer cancel()
			_ = c.change(last, s, "speed.cancel", struct{}{}, &struct{}{})
			c.tell("speed stopped")
			return Attention
		case <-time.After(speedLook):
		}
		var now contracts.SpeedResultsResponse
		if err := c.ask(ctx, s, "speed.results", struct{}{}, &now); err != nil {
			if ctx.Err() != nil {
				continue
			}
			return c.refused(err)
		}
		if now.Running != nil && now.Running.OperationID == begun.OperationID {
			if now.Running.Phase != phase {
				phase = now.Running.Phase
				c.tell("speed " + phase)
			}
			continue
		}
		var op contracts.Operation
		if err := c.ask(ctx, s, "operations.get", contracts.OperationsGetRequest{OperationID: begun.OperationID}, &op); err != nil {
			return c.refused(err)
		}
		switch {
		case op.Result == "pending":
			continue // it ends in this moment
		case op.Result == "cancelled":
			c.tell("speed stopped")
			return Attention
		case op.Result != "ok" || len(now.Results) == 0:
			code := "INTERNAL"
			if op.ReasonCode != nil {
				code = *op.ReasonCode
			}
			return c.refused(errors.New(code))
		}
		c.numbers(ctx, s, now.Results[0])
		return Fine
	}
}

// choose keeps the server for the next times. Before, it says who gets to know
// what.
func (c *Console) choose(ctx context.Context, s *scene, server contracts.SpeedServer) int {
	if !c.JSON {
		u, _ := url.Parse(server.URL) // it was read before
		c.say("speed who", u.Host)
	}
	if !c.Yes && !c.agreed() {
		c.tell("nothing changed")
		return Attention
	}
	if err := c.change(ctx, s, "preferences.patch", map[string]any{"speedServer": server}, &struct{}{}); err != nil {
		return c.refused(err)
	}
	return Fine
}

// change sends a request that changes something. Somebody else may have changed
// something in between, and then it is asked again on top of that.
func (c *Console) change(ctx context.Context, s *scene, command string, payload, into any) error {
	key := "console-" + rand.Text()
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	for try := 0; ; try++ {
		var now json.RawMessage
		if err := c.ask(ctx, s, "core.snapshot", struct{}{}, &now); err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(ctx, patience)
		base := s.revision
		f, err := s.client.Do(ctx, contracts.Envelope{Command: command, Payload: b, IdempotencyKey: key + strconv.Itoa(try), ExpectedRevision: &base})
		cancel()
		switch {
		case err != nil:
			return err
		case f.Error == nil:
			s.revision = f.Revision
			return json.Unmarshal(f.Result, into)
		case f.Error.ReasonCode == "STALE_REVISION" && try < 5:
			continue
		}
		code := f.Error.ReasonCode
		if why, ok := f.Error.SafeParams["reason"].(string); ok && code == "CONFLICT" {
			code = why
		}
		return errors.New(code)
	}
}

// refused says why there is nothing to show.
func (c *Console) refused(err error) int {
	code := err.Error()
	if code != strings.ToUpper(code) {
		return c.unanswered("silent") // the channel broke, and that has no code
	}
	if !c.JSON {
		c.why(code)
	}
	if code == "PERMISSION_DENIED" {
		return Cannot
	}
	return Attention
}

// tell is say for a person. A program gets the result and nothing else.
func (c *Console) tell(key string) {
	if !c.JSON {
		c.say(key)
	}
}

func (c *Console) numbers(ctx context.Context, s *scene, r contracts.SpeedResult) {
	if c.JSON {
		b, _ := json.MarshalIndent(r, "", "  ")
		fmt.Fprintln(c.Out, string(b))
		return
	}
	fmt.Fprintln(c.Out)
	exit := ""
	var exits contracts.ExitsListResponse
	if r.ExitID != nil && c.ask(ctx, s, "exits.list", struct{}{}, &exits) == nil {
		for _, x := range exits.Items {
			if x.ExitID == *r.ExitID {
				exit = x.Label
			}
		}
	}
	switch {
	case r.Way != "tunnel":
		c.say("speed direct")
	case exit != "":
		c.say("speed exit", exit)
	default:
		c.say("speed tunnel")
	}
	c.say("speed server", r.ServerHost)
	c.say("speed down", c.number(r.DownMbps, "%s Mbps"))
	c.say("speed up", c.number(r.UpMbps, "%s Mbps"))
	c.say("speed idle", c.number(r.IdleMs, "%s ms"), c.number(r.JitterMs, "%s ms"))
	c.say("speed loaded", c.number(r.DownLoadedMs, "%s ms"), c.number(r.UpLoadedMs, "%s ms"))
	used := math.Round(float64(r.BytesUsed) / 1e6)
	c.say("speed data", c.number(&used, "%s MB"))
	if r.ReasonCode != nil {
		c.why(*r.ReasonCode)
	}
}

func (c *Console) number(v *float64, as string) string {
	if v == nil {
		return c.text("speed none")
	}
	n := strconv.FormatFloat(*v, 'f', -1, 64)
	if c.Lang == "el" {
		n = strings.ReplaceAll(n, ".", ",")
	}
	return fmt.Sprintf(as, n)
}
