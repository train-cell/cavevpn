// Command signer prepares an update for publishing. It runs on the computer
// of the person who holds the signing key and never uses the network.
//
//	signer -new-key FILE
//	signer -key FILE -channel service -platform linux-x64 -version 1.2.0 \
//	       -package cavevpn-1.2.0-linux-x64.tar.gz > linux-x64.json
//
// The private key is read from a file that only its owner may open. It is never
// taken from the command line or the environment, where other programs could
// see it.
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/updates"
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "signer:", err)
		os.Exit(1)
	}
}

func run(arguments []string, out io.Writer) error {
	flags := flag.NewFlagSet("signer", flag.ContinueOnError)
	newKey := flags.String("new-key", "", "write a new private key to this file and print the public key")
	keyFile := flags.String("key", "", "file with the private key")
	archive := flags.String("package", "", "the .tar.gz to publish")
	valid := flags.Duration("valid", 90*24*time.Hour, "how long the manifest may be used")
	m := updates.Manifest{Schema: 1, Protocol: contracts.SupportedSchemaVersion}
	flags.StringVar(&m.Channel, "channel", "", "app, service, atlas or filters")
	flags.StringVar(&m.Platform, "platform", "", "such as linux-x64, or any for data")
	flags.StringVar(&m.Version, "version", "", "such as 1.2.0")
	flags.StringVar(&m.UpgradeFrom, "upgrade-from", "", "oldest version that can go straight to this one")
	if err := flags.Parse(arguments); err != nil {
		return err
	}
	if *newKey != "" {
		return makeKey(*newKey, out)
	}
	if *keyFile == "" || *archive == "" || m.Channel == "" || m.Platform == "" || m.Version == "" {
		flags.Usage()
		return errors.New("something is missing")
	}
	key, err := readKey(*keyFile)
	if err != nil {
		return err
	}
	f, err := os.Open(*archive)
	if err != nil {
		return err
	}
	defer f.Close()
	digest := sha256.New()
	if m.Size, err = io.Copy(digest, f); err != nil {
		return err
	}
	m.File, m.SHA256 = filepath.Base(*archive), hex.EncodeToString(digest.Sum(nil))
	m.Released = time.Now().UTC().Truncate(time.Second)
	m.Expires = m.Released.Add(*valid)
	signed, err := updates.Sign(m, key)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "%s\n", signed)
	return err
}

func makeKey(path string, out io.Writer) error {
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	// Never over an existing key: losing it would end updates for everybody.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(f, base64.StdEncoding.EncodeToString(private.Seed()))
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, base64.StdEncoding.EncodeToString(public))
	return err
}

func readKey(path string) (ed25519.PrivateKey, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return nil, errors.New("other people can read the key file; run chmod 600 on it")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, errors.New("this is not a key made by signer")
	}
	return ed25519.NewKeyFromSeed(seed), nil
}
