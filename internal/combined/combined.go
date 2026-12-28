// Package combined implements «Συνδυασμένη προστασία» (P09-06, Section 1 criteria 1-6):
// evaluates preconditions 1-5 for the current network, reports exact gaps,
// forbids silent downgrade (offers local filters separately only if external
// exit is missing), and never opens app traffic before required checks pass.
package combined

type Input struct {
	HasExternalExit  bool
	ExitVerified     bool
	FiltersActive    bool
	DNSTunnelActive  bool
	IPv4Covered      bool
	IPv6Covered      bool
	StrictBlockReady bool
	PublicWiFiMode   bool
	LanBlocked       bool
}

type Check struct {
	Criterion int    `json:"criterion"`
	Name      string `json:"name"`
	OK        bool   `json:"ok"`
	Detail    string `json:"detail"`
}

type Verdict struct {
	Eligible          bool     `json:"eligible"`
	OpenAppTraffic    bool     `json:"openAppTraffic"`
	OfferLocalOnlySep bool     `json:"offerLocalOnlySeparately"`
	Checks            []Check  `json:"checks"`
	Gaps              []string `json:"gaps"`
}

func Evaluate(in Input) Verdict {
	cs := []Check{
		{1, "public-ip", in.HasExternalExit && in.ExitVerified, "Εξωτερική έξοδος & επαλήθευση δημόσιας IP"},
		{2, "isp-visibility", in.HasExternalExit && in.DNSTunnelActive, "Κίνηση και DNS μέσω εξωτερικής σήραγγας"},
		{3, "lan-isolation", !in.PublicWiFiMode || in.LanBlocked, "Περιορισμός LAN σε δημόσιο Wi-Fi"},
		{4, "dual-stack", in.IPv4Covered && in.IPv6Covered, "Κάλυψη IPv4 και IPv6 χωρίς διαρροή"},
		{5, "filters", in.FiltersActive, "Ενεργά φίλτρα διαφημίσεων/trackers/phishing/malware"},
		{6, "strict-block", in.StrictBlockReady, "Επιβεβαιωμένος αυστηρός αποκλεισμός"},
	}
	var gaps []string
	for _, c := range cs {
		if !c.OK {
			gaps = append(gaps, c.Name)
		}
	}
	eligible := len(gaps) == 0
	return Verdict{
		Eligible:          eligible,
		OpenAppTraffic:    eligible,
		OfferLocalOnlySep: !in.HasExternalExit && in.FiltersActive,
		Checks:            cs,
		Gaps:              gaps,
	}
}
