package rescue

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net"
	"os"
	"strings"
	"testing"

	"github.com/train-cell/cavevpn/internal/contracts"
)

func TestWhatDoctorSaysAboutUnbound(t *testing.T) {
	version := "1.26.3"
	for want, s := range map[string]contracts.ServiceStatus{
		"": {},
		"The DNS program Unbound is missing, so local filters do not work.\n":                                                      {AgentVersion: "1"},
		"DNS program: Unbound 1.26.3. The Unbound that comes with Cave VPN is used. It is running now.\n":                          {AgentVersion: "1", Resolver: "running", ResolverProgram: &contracts.ServiceStatusResolverProgram{Origin: "bundled", State: "ready", Version: &version}},
		"The Unbound of the system is used. It has not said yet which version it is.\n":                                            {AgentVersion: "1", ResolverProgram: &contracts.ServiceStatusResolverProgram{Origin: "system", State: "checking"}},
		"The Unbound that comes with Cave VPN is used. It does not work, so local filters do not work either. Install it again.\n": {AgentVersion: "1", ResolverProgram: &contracts.ServiceStatusResolverProgram{Origin: "bundled", State: "broken"}},
	} {
		var out bytes.Buffer
		(&Console{Lang: "en", Out: &out}).program(s)
		if out.String() != want {
			t.Errorf("%q instead of %q", out.String(), want)
		}
		out.Reset()
		(&Console{Lang: "el", Out: &out}).program(s)
		if strings.Contains(out.String(), "%!") || (out.Len() == 0) != (want == "") {
			t.Errorf("in Greek %q", out.String())
		}
	}
}

func TestStatusUsesTheWordsOfTheWindow(t *testing.T) {
	window, err := os.ReadFile("../../../packages/ui/src/i18n/state.ts")
	if err != nil {
		t.Fatal(err)
	}
	for state, l := range labels {
		for _, text := range l {
			if !strings.Contains(string(window), state+": \""+text+"\",") {
				t.Errorf("the window does not say %q for %s", text, state)
			}
		}
	}
	block, _, _ := strings.Cut(string(window), "export interface")
	if n := strings.Count(block, "\",\n"); n != 2*len(labels) {
		t.Errorf("the window has %d texts and the console %d", n, 2*len(labels))
	}
}

// While nothing is connected no check runs, so doctor asks what the part of the system
// says about itself. Then it does not end with "there is nothing to do".
func TestDoctorSaysWhatIsWrongWithoutAConnection(t *testing.T) {
	older := "OLDER_CONNECTIONS_AROUND"
	for name, c := range map[string]struct {
		item contracts.CapabilitiesItemsItem
		code int
		said string
		not  string
	}{
		"older connections":  {contracts.CapabilitiesItemsItem{Name: "firewall-guard", Supported: true, ReasonCode: &older}, Attention, "Restart the computer once.", "There is nothing to do."},
		"all is well":        {contracts.CapabilitiesItemsItem{Name: "firewall-guard", Supported: true}, Fine, "There is nothing to do.", "Restart"},
		"while connected":    {contracts.CapabilitiesItemsItem{Name: "firewall-guard", Supported: true, Configured: true, ReasonCode: &older}, Fine, "There is nothing to do.", "Restart"},
		"not on this system": {contracts.CapabilitiesItemsItem{Name: "firewall-guard", ReasonCode: &older}, Fine, "There is nothing to do.", "Restart"},
	} {
		var out bytes.Buffer
		console := &Console{Lang: "en", Out: &out, Dial: func() (net.Conn, error) { return service(t, c.item), nil }}
		if code := console.Doctor(context.Background()); code != c.code || !strings.Contains(out.String(), c.said) || strings.Contains(out.String(), c.not) {
			t.Errorf("%s: %d\n%s", name, code, out.String())
		}
	}
}

// service answers like a service that is off, with one part of the system.
func service(t *testing.T, item contracts.CapabilitiesItemsItem) net.Conn {
	here, there := net.Pipe()
	t.Cleanup(func() { there.Close() })
	answers := map[string]any{
		"core.snapshot":    contracts.Snapshot{State: "OFF"},
		"recovery.inspect": contracts.RecoveryReport{},
		"capabilities.get": contracts.Capabilities{Items: []contracts.CapabilitiesItemsItem{item}},
	}
	go func() {
		for lines := bufio.NewScanner(there); lines.Scan(); {
			var asked contracts.Envelope
			if json.Unmarshal(lines.Bytes(), &asked) != nil {
				return
			}
			result, _ := json.Marshal(answers[asked.Command])
			b, _ := json.Marshal(contracts.ResponseFrame{RequestID: asked.RequestID, OK: true, Result: result})
			if _, err := there.Write(append(b, '\n')); err != nil {
				return
			}
		}
	}()
	return here
}
