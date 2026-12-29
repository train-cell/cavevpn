package relay

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"os/exec"
	"sync"
	"time"

	"github.com/train-cell/cavevpn/internal/dns"
)

// ErrGone means the relay process ended or stopped answering.
var ErrGone = errors.New("the DNS relay is not running")

// ErrRefused means the relay kept its previous setup.
var ErrRefused = errors.New("the DNS relay refused the rules")

const replyTimeout = 5 * time.Second

// quietly is all that a child gets as its environment. The real one could carry
// settings of whoever started the agent.
var quietly = []string{"GOTRACEBACK=none"}

// Options say how to start the relay.
type Options struct {
	// Command starts this program in its relay role, such as
	// {"/usr/libexec/cavevpn-agent", "dns-relay"}.
	Command []string
	Sockets *Sockets
	Account *Account // nil keeps the account of the caller, which must not be root
}

// Setup is one complete set of rules.
type Setup struct {
	Backend    netip.AddrPort
	Lists      map[string]*dns.Index
	Exceptions []dns.Exception
}

// Process is a running relay, seen from the agent.
type Process struct {
	cmd     *exec.Cmd
	in      io.WriteCloser
	replies chan reply
	done    chan struct{}

	mu   sync.Mutex
	sent map[string]bool // hashes of the lists the relay holds
}

// Start runs the relay. It answers nothing until the first Apply.
func Start(o Options) (*Process, error) {
	args, files, err := o.Sockets.handOver()
	if err != nil {
		return nil, err
	}
	defer func() {
		for _, f := range files {
			f.Close()
		}
	}()
	cmd := exec.Command(o.Command[0], append(append([]string(nil), o.Command[1:]...), args...)...)
	cmd.Env, cmd.Dir, cmd.ExtraFiles = quietly, rootDir, files
	if err := restrict(cmd, o.Account); err != nil {
		return nil, err
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &Process{cmd: cmd, in: in, replies: make(chan reply), done: make(chan struct{}), sent: map[string]bool{}}
	go func() {
		defer close(p.done)
		defer cmd.Wait()
		defer cmd.Process.Kill()
		for {
			_, b, err := readFrame(out)
			var r reply
			if err != nil || json.Unmarshal(b, &r) != nil {
				return
			}
			select {
			case p.replies <- r:
			case <-time.After(replyTimeout):
				return
			}
		}
	}()
	return p, nil
}

// Done is closed when the process has ended.
func (p *Process) Done() <-chan struct{} { return p.done }

func (p *Process) call(ctx context.Context, kind byte, body []byte) (reply, error) {
	ctx, cancel := context.WithTimeout(ctx, replyTimeout)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { p.cmd.Process.Kill() })
	defer stop()
	if err := writeFrame(p.in, kind, body); err != nil {
		return reply{}, ErrGone
	}
	select {
	case r := <-p.replies:
		if r.Error != "" {
			return r, ErrRefused
		}
		return r, nil
	case <-p.done:
		return reply{}, ErrGone
	}
}

// Apply replaces rules, exceptions and resolver together. After an error other
// than ErrGone the relay still works with what it had.
func (p *Process) Apply(ctx context.Context, s Setup) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := setup{Backend: s.Backend, Lists: map[string]string{}}
	for c, x := range s.Lists {
		if x.Len() == 0 {
			continue
		}
		if !p.sent[x.Sum()] {
			if _, err := p.call(ctx, frameList, x.Bytes()); err != nil {
				return err
			}
			p.sent[x.Sum()] = true
		}
		out.Lists[c] = x.Sum()
	}
	now := time.Now()
	for _, e := range s.Exceptions {
		out.Exceptions = append(out.Exceptions, exception{Domain: e.Domain, Below: e.Below, Categories: e.Categories, Left: e.Until.Sub(now), Until: e.Until})
	}
	b, err := json.Marshal(out)
	if err != nil {
		return err
	}
	if _, err := p.call(ctx, frameSetup, b); err != nil {
		return err
	}
	clear(p.sent)
	for _, sum := range out.Lists {
		p.sent[sum] = true
	}
	return nil
}

// Totals reads the counters.
func (p *Process) Totals(ctx context.Context) (Totals, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	r, err := p.call(ctx, frameStats, nil)
	if err != nil || r.Totals == nil {
		return Totals{}, ErrGone
	}
	return *r.Totals, nil
}

// Close ends the process and waits for it.
func (p *Process) Close() {
	p.in.Close()
	select {
	case <-p.done:
	case <-time.After(time.Second):
		p.cmd.Process.Kill()
		<-p.done
	}
}

// PID is for measurements.
func (p *Process) PID() int { return p.cmd.Process.Pid }
