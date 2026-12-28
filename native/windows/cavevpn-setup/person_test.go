package main

import (
	"errors"
	"testing"
)

func TestWhoInstalls(t *testing.T) {
	const (
		maria = "S-1-5-21-1004336348-1177238915-682003330-1001"
		admin = "S-1-5-21-1004336348-1177238915-682003330-500"
		cloud = "S-1-12-1-2571134712-1148923345-3411298999-1234567890"
	)
	known := map[string]string{`PC\maria`: maria, `PC\Administrator`: admin, `PC\Users`: "S-1-5-32-545"}
	lookup := func(n string) (string, error) {
		if s, ok := known[n]; ok {
			return s, nil
		}
		return "", errors.New("no such account")
	}
	for name, c := range map[string]struct {
		session string
		runsAs  account
		want    string
	}{
		"an administrator installs for himself":        {`PC\Administrator`, account{admin, `PC\Administrator`}, admin},
		"the names differ only in case":                {`pc\MARIA`, account{maria, `PC\maria`}, maria},
		"a person with an administrator's password":    {`PC\maria`, account{admin, `PC\Administrator`}, maria},
		"an account of the cloud needs no lookup":      {`AzureAD\Maria`, account{cloud, `AzureAD\Maria`}, cloud},
		"the system in the session of a person":        {`PC\maria`, account{"S-1-5-18", `NT AUTHORITY\SYSTEM`}, maria},
		"nobody in the session":                        {``, account{admin, `PC\Administrator`}, ""},
		"half a name":                                  {`\`, account{admin, `PC\Administrator`}, ""},
		"no domain, so the name may mean two people":   {`maria`, account{admin, `PC\Administrator`}, ""},
		"unknown person, never the administrator":      {`PC\nikos`, account{admin, `PC\Administrator`}, ""},
		"never the system":                             {`NT AUTHORITY\SYSTEM`, account{"S-1-5-18", `NT AUTHORITY\SYSTEM`}, ""},
		"never a group, which could mean every person": {`PC\Users`, account{admin, `PC\Administrator`}, ""},
	} {
		if got := whoInstalls(c.session, c.runsAs, lookup); got != c.want {
			t.Errorf("%s: got %q, want %q", name, got, c.want)
		}
	}
}
