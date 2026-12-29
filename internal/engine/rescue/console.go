package rescue

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/explain"
	"github.com/train-cell/cavevpn/internal/ipc"
	"github.com/train-cell/cavevpn/internal/journal"
	"github.com/train-cell/cavevpn/internal/platform"
)

// Exit codes of the program.
const (
	Fine      = 0
	Attention = 1 // something is wrong, or was not undone
	Usage     = 2
	Cannot    = 3 // no rights, or the service does not let go
)

// Console is the program for the moment when the app does not open and there is
// no Internet. It needs neither.
type Console struct {
	Lang      string // el or en
	JSON, Yes bool
	In        io.Reader
	Out       io.Writer
	Journal   string // path
	Admin     bool
	// What a person types: this program, and starting and stopping the service.
	Command, Start, Stop string

	Dial   func() (net.Conn, error)
	System func() (System, error)
	// Lock is what the service holds while it runs.
	Lock func(wait time.Duration) (io.Closer, error)
}

// scene is everything that is known about this computer.
type scene struct {
	agent   string // running | silent | absent
	state   string
	reason  string
	report  contracts.RecoveryReport
	service contracts.ServiceStatusResponse
	starts  bool // a connection would come up again at the next start
	damaged bool // the journal
	// What is wrong although nothing is connected, by reason.
	wrong    []string
	unlooked error // the system could not be asked
	client   *ipc.Client
	revision int64
}

const patience = 5 * time.Second

func (c *Console) ask(ctx context.Context, s *scene, command string, payload, into any) error {
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	env := contracts.Envelope{Command: command, Payload: b}
	if command == "recovery.restore" {
		env.IdempotencyKey, env.ExpectedRevision = "recover-"+strconv.FormatInt(time.Now().UnixNano(), 36), &s.revision
	}
	f, err := s.client.Do(ctx, env)
	if err != nil {
		return err
	}
	s.revision = f.Revision
	if f.Error != nil {
		return errors.New(f.Error.ReasonCode)
	}
	return json.Unmarshal(f.Result, into)
}

// look finds out what is there and changes nothing.
func (c *Console) look(ctx context.Context) *scene {
	s := &scene{agent: "absent", report: contracts.RecoveryReport{PendingOperations: []contracts.Operation{}, OwnedResources: []contracts.RecoveryReportOwnedResourcesItem{}, Conflicts: []string{}}}
	if nc, err := c.Dial(); err == nil {
		s.agent, s.client = "running", ipc.NewClient(nc)
		var snap contracts.Snapshot
		err := c.ask(ctx, s, "core.snapshot", struct{}{}, &snap)
		if err == nil {
			err = c.ask(ctx, s, "recovery.inspect", struct{}{}, &s.report)
		}
		if err == nil {
			// Good to know, but nothing depends on it.
			_ = c.ask(ctx, s, "service.status", struct{}{}, &s.service)
			var can contracts.Capabilities
			_ = c.ask(ctx, s, "capabilities.get", struct{}{}, &can)
			s.wrong = wrong(can)
			s.state = snap.State
			if snap.ReasonCode != nil {
				s.reason = *snap.ReasonCode
			}
			return s
		}
		s.agent = "silent"
		s.client.Close()
		s.client = nil
		if err.Error() == "PERMISSION_DENIED" && !c.Admin {
			s.agent, s.unlooked = "running", fs.ErrPermission
			return s
		}
	}
	if !c.Admin {
		s.unlooked = fs.ErrPermission
		return s
	}
	jn, err := journal.Read(c.Journal)
	switch {
	case err == nil:
		defer jn.Close()
	case errors.Is(err, fs.ErrNotExist):
	default:
		s.damaged = true
	}
	s.survey(ctx, c, jn)
	return s
}

// wrong names what a part of the system says about itself although it is there and
// nothing is connected. With a connection the state and its checks say it.
func wrong(can contracts.Capabilities) (reasons []string) {
	for _, it := range can.Items {
		if it.Supported && !it.Configured && it.ReasonCode != nil && !slices.Contains(reasons, *it.ReasonCode) {
			reasons = append(reasons, *it.ReasonCode)
		}
	}
	return reasons
}

// survey asks the system itself.
func (s *scene) survey(ctx context.Context, c *Console, jn *journal.Journal) {
	sys, err := c.System()
	if err != nil {
		s.unlooked = err
		return
	}
	if jn != nil {
		mode := jn.Desired().Mode
		s.starts = mode != "" && mode != "OFF"
	}
	var recorded []platform.Resource
	if jn != nil {
		recorded = jn.Resources()
	}
	states, err := sys.Inspect(ctx, recorded)
	if err != nil {
		s.unlooked = err
		return
	}
	items, conflicts, guard := Items(states, false)
	s.report.OwnedResources, s.report.Conflicts, s.report.GuardActive = items, conflicts, &guard
	s.report.Needed = s.damaged || slices.ContainsFunc(items, func(i contracts.RecoveryReportOwnedResourcesItem) bool { return i.State != missing })
}

func (s *scene) close() {
	if s.client != nil {
		s.client.Close()
	}
}

func (s *scene) guarded() bool { return s.report.GuardActive != nil && *s.report.GuardActive }

func (s *scene) things(state string) (out []contracts.RecoveryReportOwnedResourcesItem) {
	for _, i := range s.report.OwnedResources {
		if i.State == state {
			out = append(out, i)
		}
	}
	return out
}

func (c *Console) say(key string, args ...any) {
	fmt.Fprintf(c.Out, c.text(key)+"\n", args...)
}

func (c *Console) text(key string) string {
	if c.Lang == "el" {
		return words[key][0]
	}
	return words[key][1]
}

// name says what a thing is, and then how the system calls it.
func (c *Console) name(kind, id string) string {
	what := c.text("id " + id)
	if what == "" {
		what = c.text("kind " + kind)
	}
	return what + " (" + id + ")"
}

func (c *Console) list(items []contracts.RecoveryReportOwnedResourcesItem) {
	for _, i := range items {
		fmt.Fprintf(c.Out, "  - %s\n", c.name(i.Kind, i.ID))
	}
}

func (c *Console) why(code string) {
	t := explain.For(code, c.Lang)
	fmt.Fprintln(c.Out, strings.TrimSpace(t.What+" "+t.Do))
}

// Doctor says what is going on. It only reads.
func (c *Console) Doctor(ctx context.Context) int {
	s := c.look(ctx)
	defer s.close()
	code := Fine
	if s.agent != "running" || s.report.Needed || len(s.wrong) > 0 || slices.Contains([]string{"BLOCKED", "ERROR", "DEGRADED"}, s.state) {
		code = Attention
	}
	if s.unlooked != nil {
		code = Cannot
	}
	if c.JSON {
		b, _ := json.MarshalIndent(s.report, "", "  ")
		fmt.Fprintln(c.Out, string(b))
		return code
	}
	c.say("agent " + s.agent)
	if s.state != "" {
		fmt.Fprintln(c.Out, explain.State(s.state, c.Lang))
	}
	if s.reason != "" {
		c.why(s.reason)
	}
	c.program(s.service.Service)
	if s.unlooked != nil {
		if errors.Is(s.unlooked, fs.ErrPermission) {
			c.say("rights", c.Command+" doctor")
		} else {
			c.say("cannot look")
		}
		return code
	}
	if s.guarded() {
		c.say("stopped")
	} else {
		c.say("not stopped")
	}
	if s.damaged {
		c.why("RECOVERY_RECORD_DAMAGED")
	}
	if own := s.things("owned"); len(own) > 0 {
		c.say("there")
		c.list(own)
	} else if len(s.things(foreign)) == 0 {
		c.say("nothing there")
	}
	if other := s.things(foreign); len(other) > 0 {
		c.say("changed")
		c.list(other)
	}
	fmt.Fprintln(c.Out)
	for _, reason := range s.wrong {
		c.why(reason)
	}
	switch {
	case s.report.Needed || s.guarded() && s.agent != "running" || s.state == "BLOCKED" || s.state == "ERROR":
		c.say("next recover", c.Command+" recover")
		if s.agent == "absent" {
			c.say("next start", c.Start)
		}
	case s.agent == "absent":
		c.say("next start", c.Start)
	case s.agent == "silent":
		c.say("next stop", c.Stop, c.Start)
	case len(s.wrong) > 0: // what to do has just been said
	default:
		c.say("next nothing")
	}
	return code
}

// program says which Unbound there is. The agent knows it, so nothing is said
// when it does not answer.
func (c *Console) program(s contracts.ServiceStatus) {
	p := s.ResolverProgram
	switch {
	case s.AgentVersion == "":
	case p == nil:
		c.say("dns none")
	default:
		line := c.text("dns " + p.Origin)
		if p.Version != nil {
			line = fmt.Sprintf(c.text("dns version"), *p.Version) + " " + line
		} else {
			line += " " + c.text("dns "+p.State)
		}
		if s.Resolver == "running" {
			line += " " + c.text("dns running")
		}
		fmt.Fprintln(c.Out, line)
	}
}

// Recover undoes everything of ours after asking.
func (c *Console) Recover(ctx context.Context) int {
	s := c.look(ctx)
	defer func() { s.close() }()
	var jn *journal.Journal
	if s.agent != "running" {
		if !c.Admin {
			c.say("rights", c.Command+" recover")
			return Cannot
		}
		// From here on the service cannot start in the middle of this.
		lock, err := c.Lock(patience)
		if err != nil {
			c.say("held", c.Stop, c.Command+" recover")
			return Cannot
		}
		defer lock.Close()
		s = &scene{agent: "absent", report: s.report}
		if jn, err = journal.Open(c.Journal, journal.Options{}); err != nil {
			jn, s.damaged = nil, true
		} else {
			defer func() { jn.Close() }()
		}
		s.survey(ctx, c, jn)
	}
	if s.unlooked != nil {
		if errors.Is(s.unlooked, fs.ErrPermission) {
			c.say("rights", c.Command+" recover")
		} else {
			c.say("cannot look")
		}
		return Cannot
	}
	own, other := s.things("owned"), s.things(foreign)
	if len(own)+len(other) == 0 && !s.damaged && !s.starts && (s.state == "" || s.state == "OFF") {
		c.say("nothing to undo")
		return Fine
	}
	if len(own) > 0 {
		c.say("will undo")
		c.list(own)
	}
	if len(other) > 0 {
		c.say("will leave")
		c.list(other)
	}
	if s.starts || s.agent == "running" && s.state != "OFF" {
		c.say("will not start")
	}
	c.say("warning")
	if !c.Yes && !c.agreed() {
		c.say("nothing changed")
		return Attention
	}

	var left []string
	var err error
	if s.agent == "running" {
		left, err = c.through(ctx, s)
	} else {
		left, err = c.alone(ctx, jn)
	}
	if err != nil {
		c.say("failed")
		if code := err.Error(); explain.Has(code) {
			c.why(code)
		}
		c.say("next again", c.Command+" recover")
		return Attention
	}
	c.say("done")
	if len(left) > 0 {
		c.say("left alone")
		for _, l := range left {
			fmt.Fprintln(c.Out, "  - "+l)
		}
	}
	return Fine
}

func (c *Console) agreed() bool {
	fmt.Fprint(c.Out, c.text("question")+" ")
	line, _ := bufio.NewReader(c.In).ReadString('\n')
	fmt.Fprintln(c.Out)
	return slices.Contains([]string{"y", "yes", "ν", "ναι"}, strings.ToLower(strings.TrimSpace(line)))
}

// through lets the running service do it, so the network has one owner.
func (c *Console) through(ctx context.Context, s *scene) ([]string, error) {
	var started struct {
		OperationID string `json:"operationId"`
	}
	req := contracts.RecoveryRestoreRequest{ResourceIDs: []string{}}
	err := c.ask(ctx, s, "recovery.restore", req, &started)
	for range 3 {
		if err == nil || err.Error() != "STALE_REVISION" {
			break
		}
		err = c.ask(ctx, s, "recovery.restore", req, &started) // now with the revision of the refusal
	}
	if err != nil {
		return nil, err
	}
	for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		var o contracts.Operation
		if err := c.ask(ctx, s, "operations.get", contracts.OperationsGetRequest{OperationID: started.OperationID}, &o); err != nil {
			return nil, err
		}
		if o.Result == "pending" {
			continue
		}
		if o.Result != "ok" {
			if o.ReasonCode != nil {
				return nil, errors.New(*o.ReasonCode)
			}
			return nil, errors.New("INTERNAL")
		}
		var left []string
		for _, i := range s.things(foreign) {
			left = append(left, c.name(i.Kind, i.ID))
		}
		return left, nil
	}
	return nil, errors.New("TIMEOUT")
}

// alone works without the service, from the journal and the marks.
func (c *Console) alone(ctx context.Context, jn *journal.Journal) ([]string, error) {
	sys, err := c.System()
	if err != nil {
		return nil, err
	}
	left, err := Undo(ctx, sys, jn, false, "recover")
	switch {
	case errors.Is(err, ErrStillThere):
		return nil, errors.New("STILL_THERE")
	case errors.Is(err, journal.ErrFull):
		return nil, errors.New("STORAGE_FULL")
	case err != nil:
		return nil, errors.New("INTERNAL")
	}
	if jn == nil {
		fresh, err := journal.Renew(c.Journal, time.Now(), journal.Options{})
		if err != nil {
			return nil, errors.New("STORAGE_FULL")
		}
		fresh.Close()
	}
	var names []string
	for _, r := range left {
		names = append(names, c.name(r.Kind, r.ID))
	}
	return names, nil
}
