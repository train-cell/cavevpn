// Command ask talks to a real agent the way the app does. The lab uses it as an
// ordinary user.
//
//	ask COMMAND [JSON]   send one request and print the answer
//	ask run COMMAND JSON start an operation and wait for its end
//	ask until STATE      wait for a state of the connection, print the snapshot
//	ask states SECONDS   print every state the agent reports in that time
//	ask advice JSON      ask for advice and wait for the model as well
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/ipc"
	"github.com/train-cell/cavevpn/internal/ipc/schema"
)

type app struct {
	c   *ipc.Client
	reg *schema.Registry
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: ask COMMAND [JSON] | run COMMAND JSON | until STATE | states SECONDS | advice JSON")
	}
	path := os.Getenv("CAVEVPN_AGENT_SOCKET")
	if path == "" {
		path = "/run/cavevpn/agent.sock"
	}
	nc, err := net.Dial("unix", path)
	if err != nil {
		return err
	}
	a := app{c: ipc.NewClient(nc)}
	defer a.c.Close()
	if a.reg, err = schema.Load(); err != nil {
		return err
	}
	switch {
	case args[0] == "until" && len(args) == 2:
		return a.until(args[1])
	case args[0] == "states" && len(args) == 2:
		return a.states(args[1])
	case args[0] == "advice" && len(args) == 2:
		return a.advice(args[1])
	case args[0] == "run" && len(args) == 3:
		return a.operation(args[1], args[2])
	}
	payload := "{}"
	if len(args) > 1 {
		payload = args[1]
	}
	b, err := a.ask(args[0], payload)
	if err == nil {
		fmt.Println(string(b))
	}
	return err
}

// ask checks every answer against the contract.
func (a app) ask(command, payload string) (json.RawMessage, error) {
	c := a.reg.Commands[command]
	if c == nil {
		return nil, errors.New("no such command")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second) // two looks of a check on a bad line take 11
	defer cancel()
	env := contracts.Envelope{Command: command, Payload: json.RawMessage(payload)}
	if c.Kind != "read" {
		f, err := a.c.Do(ctx, contracts.Envelope{Command: "core.snapshot"})
		if err != nil {
			return nil, err
		}
		env.ExpectedRevision, env.IdempotencyKey = &f.Revision, "ask-"+strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	f, err := a.c.Do(ctx, env)
	for err == nil && f.Error != nil && f.Error.ReasonCode == "TIMEOUT" && f.Error.Retryable {
		f, err = a.c.Do(ctx, env) // the same key, so it is not done twice
	}
	if err != nil {
		return nil, err
	}
	if f.Error != nil {
		b, _ := json.Marshal(f.Error)
		return nil, errors.New(string(b))
	}
	return f.Result, c.Response.ValidateJSON(f.Result)
}

func (a app) operation(command, payload string) error {
	b, err := a.ask(command, payload)
	if err != nil {
		return err
	}
	var started struct {
		OperationID string `json:"operationId"`
	}
	if err := json.Unmarshal(b, &started); err != nil {
		return err
	}
	for end := time.Now().Add(2 * time.Minute); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if b, err = a.ask("operations.get", `{"operationId":"`+started.OperationID+`"}`); err != nil {
			return err
		}
		var o contracts.Operation
		if err := json.Unmarshal(b, &o); err != nil {
			return err
		}
		if o.Result != "pending" {
			fmt.Println(string(b))
			return nil
		}
	}
	return errors.New("the operation does not end")
}

func (a app) until(want string) error {
	var b json.RawMessage
	for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		var err error
		if b, err = a.ask("core.snapshot", "{}"); err != nil {
			return err
		}
		var s contracts.Snapshot
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		if s.State == want {
			fmt.Println(string(b))
			return nil
		}
	}
	return errors.New("it never got there: " + string(b))
}

func (a app) states(seconds string) error {
	n, err := strconv.ParseFloat(seconds, 64)
	if err != nil {
		return err
	}
	if _, err := a.ask("core.snapshot", `{"subscribe":true}`); err != nil {
		return err
	}
	end := time.After(time.Duration(n * float64(time.Second)))
	last := ""
	for {
		select {
		case ev, ok := <-a.c.Events:
			if !ok {
				return errors.New("the agent hung up")
			}
			var s contracts.Snapshot
			if ev.Event != "connection.state" || json.Unmarshal(ev.Data, &s) != nil {
				continue
			}
			now := s.State
			if s.ReasonCode != nil {
				now += " " + *s.ReasonCode
			}
			if now = strings.TrimSpace(now); now != last {
				fmt.Println(now)
				last = now
			}
		case <-end:
			return nil
		}
	}
}

// advice prints the text of the rules together with what the model said.
func (a app) advice(payload string) error {
	if _, err := a.ask("core.snapshot", `{"subscribe":true}`); err != nil {
		return err
	}
	b, err := a.ask("advice.ask", payload)
	if err != nil {
		return err
	}
	var now contracts.AdviceAskResponse
	if err := json.Unmarshal(b, &now); err != nil {
		return err
	}
	out := map[string]any{"rules": now.Rules, "text": nil, "reasonCode": now.ReasonCode}
	late := time.After(70 * time.Second)
	for now.Waiting {
		select {
		case ev, ok := <-a.c.Events:
			if !ok {
				return errors.New("the agent hung up")
			}
			var said contracts.AdviceAnsweredEvent
			if ev.Event != "advice.answered" || json.Unmarshal(ev.Data, &said) != nil || said.AdviceID != now.AdviceID {
				continue
			}
			if err := a.reg.Events[ev.Event].Data.ValidateJSON(ev.Data); err != nil {
				return err
			}
			out["text"], out["reasonCode"], now.Waiting = said.Text, said.ReasonCode, false
		case <-late:
			return errors.New("the model was asked and nobody says what came of it")
		}
	}
	if b, err = json.Marshal(out); err == nil {
		fmt.Println(string(b))
	}
	return err
}
