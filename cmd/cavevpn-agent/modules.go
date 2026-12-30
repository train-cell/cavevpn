package main

import (
	"path/filepath"

	lists "github.com/train-cell/cavevpn/data/filters"
	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/engine"
	"github.com/train-cell/cavevpn/internal/filters"
	"github.com/train-cell/cavevpn/internal/gatewayclient"
	"github.com/train-cell/cavevpn/internal/telemetry"
	"github.com/train-cell/cavevpn/internal/updates"
)

// This is the one place where the other parts of the agent join the engine.

// parts are what an update may replace. The files belong to the installer of
// the system, so they are only compared. The app and its map are not here: this
// program cannot see which ones a person runs, and they know it themselves.
func parts() map[string]updates.Part {
	return map[string]updates.Part{"service": {Version: version}, "filters": {Version: filters.ShippedVersion(lists.Files)}}
}

// undoUpdate brings the version before back when a new one keeps dying at its
// start. It comes before everything else, because everything else may be what
// kills it.
func undoUpdate(dir string) bool {
	return updates.Guard(filepath.Join(dir, "updates"), "service", parts()["service"])
}

// join adds the modules. Some of them read from the engine, so they are made
// when it exists.
func join(o *engine.Options) func(*engine.Engine) []agentapi.Module {
	home := gatewayclient.New(o.Secrets)
	o.Tunnels = home
	news := updates.New(updates.Options{Parts: parts()})
	o.Updates = func() []contracts.UpdateStatus { return news.Statuses() }
	var numbers *telemetry.Module
	o.SpeedArchive = func() engine.SpeedArchive {
		if numbers == nil {
			return nil // nothing has joined yet
		}
		return numbers
	}
	return func(e *engine.Engine) []agentapi.Module {
		numbers = telemetry.New(telemetry.Options{Counters: e.Counters(), Began: e.Began, ClearAudit: e.ClearAudit, ForgetSpeed: e.ForgetSpeed, FilterAge: e.FilterAge, Status: e.Status})
		return []agentapi.Module{home, numbers, news}
	}
}
