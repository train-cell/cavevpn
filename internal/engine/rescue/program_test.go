package rescue

import (
	"bytes"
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
