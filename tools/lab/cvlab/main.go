//go:build linux

// Command cvlab is the test driver of the disposable lab.
//
// It drives the product's own Linux adapter and, in other containers, plays the
// provider that watches the line, the web server that reports who called, and
// the programs of a person that keep trying to reach the Internet.
package main

import (
	"encoding/json"
	"fmt"
	"os"
)

var commands = map[string]func(args []string) error{
	"driver":   driver,
	"keygen":   keygen,
	"watch":    watch,
	"ask":      askWatch,
	"traffic":  traffic,
	"inet":     inet,
	"state":    state,
	"bench":    bench,
	"flow":     flow,
	"arrivals": arrivals,
	"lookup":   lookup,
	"serve":    serve,
	"reach":    reach,
}

func main() {
	if len(os.Args) < 2 || commands[os.Args[1]] == nil {
		fmt.Fprintln(os.Stderr, "usage: cvlab driver|keygen|watch|ask|traffic|flow|lookup|serve|reach|arrivals|inet|state|bench ...")
		os.Exit(2)
	}
	if err := commands[os.Args[1]](os.Args[2:]); err != nil {
		fmt.Fprintln(os.Stderr, "cvlab:", err)
		os.Exit(1)
	}
}

func printJSON(v any) error {
	e := json.NewEncoder(os.Stdout)
	e.SetEscapeHTML(false)
	return e.Encode(v)
}
