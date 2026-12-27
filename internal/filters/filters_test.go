package filters

import (
	"errors"
	"fmt"
	"testing"
)

func TestE06_05OriginSSRFAnomalyAndRetentionOfLastGoodPack(t *testing.T) {
	st := New()
	if err := st.ValidateOrigin("https://raw.githubusercontent.com/StevenBlack/hosts/master/hosts"); err != nil {
		t.Fatalf("allowlisted HTTPS origin should pass: %v", err)
	}
	if err := st.ValidateOrigin("http://raw.githubusercontent.com/hosts"); !errors.Is(err, ErrOriginRejected) {
		t.Fatalf("plaintext HTTP must fail: %v", err)
	}
	if err := st.ValidateOrigin("https://127.0.0.1/hosts"); !errors.Is(err, ErrSSRFBlocked) {
		t.Fatalf("loopback SSRF must fail: %v", err)
	}
	if err := st.ValidateOrigin("https://169.254.169.254/latest/meta-data"); !errors.Is(err, ErrSSRFBlocked) {
		t.Fatalf("metadata SSRF must fail: %v", err)
	}

	// Load initial valid 20-rule pack
	var rules20 []string
	for i := 0; i < 20; i++ {
		rules20 = append(rules20, fmt.Sprintf("ad-%02d.test", i))
	}
	good := Pack{Category: "ads", Version: "v1", Rules: rules20, Hash: Hash(rules20)}
	if err := st.Update(good); err != nil {
		t.Fatal(err)
	}

	// Empty, bad hash, and sudden >50% collapse MUST all be rejected while retaining v1
	if err := st.Update(Pack{Category: "ads", Version: "v2-empty"}); err == nil {
		t.Fatal("empty pack must fail")
	}
	if err := st.Update(Pack{Category: "ads", Version: "v2-badhash", Rules: rules20, Hash: "deadbeef"}); err == nil {
		t.Fatal("bad hash must fail")
	}
	tiny := []string{"ad-01.test", "ad-02.test"}
	if err := st.Update(Pack{Category: "ads", Version: "v2-collapse", Rules: tiny, Hash: Hash(tiny)}); err == nil {
		t.Fatal("anomalous rule count drop must fail")
	}
	if cur := st.Current("ads"); cur == nil || cur.Version != "v1" || len(cur.Rules) != 20 {
		t.Fatalf("previous valid pack must be retained untouched: %+v", cur)
	}
}
