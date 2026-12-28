package rescue

import (
	"bytes"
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
