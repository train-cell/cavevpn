package gatewayhost_test

import (
	"reflect"
	"testing"

	"github.com/train-cell/cavevpn/internal/gatewayhost"
	"github.com/train-cell/cavevpn/internal/resolver"
)

// A person who chose a service in the app finds the same one at the gateway,
// with the same promise behind it.
func TestResolversAreTheOnesOfTheApp(t *testing.T) {
	theirs := resolver.Catalog()
	if len(theirs) == 0 || len(theirs) != len(gatewayhost.Resolvers) {
		t.Fatalf("%d services here, %d in the app", len(gatewayhost.Resolvers), len(theirs))
	}
	for i, r := range gatewayhost.Resolvers {
		p := theirs[i]
		if r.ProviderID != p.ID || r.Name != p.DisplayName || r.TLSName != p.TLSName || r.Policy != p.PolicyURL || !reflect.DeepEqual(r.Servers, p.Endpoints()) {
			t.Errorf("the gateway has\n%+v\nand the app\n%+v", r, p)
		}
	}
}
