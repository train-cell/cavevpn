package secrets

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"os/exec"
	"strings"
)

const (
	securityTool   = "/usr/bin/security"
	systemKeychain = "/Library/Keychains/System.keychain"
	keychainName   = "io.github.train-cell.cavevpn.store"
	keychainUser   = "cavevpn"
)

// keychain keeps the key as one item of the system keychain, which macOS opens
// at startup without a person. The agent runs as a service and has no screen, so
// the tool cannot show a prompt there and reports a refusal instead.
type keychain struct {
	path string
	run  func(ctx context.Context, in string, args ...string) (out string, status int, err error)
}

// Exit states of the tool are the low byte of the Security framework's codes.
const (
	secNotFound      = 44 // errSecItemNotFound, also for a missing keychain file
	secNoInteraction = 36 // errSecInteractionNotAllowed
	secAuthFailed    = 51 // errSecAuthFailed
)

func (k *keychain) load(ctx context.Context) ([]byte, error) {
	out, status, err := k.run(ctx, "", "find-generic-password", "-a", keychainUser, "-s", keychainName, "-w", k.path)
	switch {
	case err != nil:
		return nil, err
	case status == secNotFound:
		return nil, errNoKey
	case status == secNoInteraction, status == secAuthFailed:
		return nil, errLocked
	case status != 0:
		return nil, errUnavailable
	}
	key, err := hex.DecodeString(strings.TrimSpace(out))
	if err != nil {
		return nil, errLocked // the item is not what we stored
	}
	return key, nil
}

func (k *keychain) create(ctx context.Context, key []byte) error {
	// The command travels through standard input, because every account can read
	// the arguments of a running program.
	line := "add-generic-password -a " + keychainUser + " -s " + keychainName +
		` -D "Cave VPN store key" -T ` + securityTool + " -w " + hex.EncodeToString(key) + ` "` + k.path + "\"\n"
	_, status, err := k.run(ctx, line, "-i")
	if err != nil {
		return err
	}
	if status != 0 {
		return errUnavailable
	}
	return nil // the store reads the key back before it uses it
}

func runSecurity(ctx context.Context, in string, args ...string) (string, int, error) {
	cmd := exec.CommandContext(ctx, securityTool, args...)
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/bin:/usr/sbin", "HOME=/var/root"}
	cmd.Stdin = strings.NewReader(in)
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	var ee *exec.ExitError
	switch {
	case err == nil:
		return out.String(), 0, nil
	case ctx.Err() != nil:
		return "", 0, ctx.Err()
	case errors.As(err, &ee):
		return "", ee.ExitCode(), nil
	}
	return "", 0, errUnavailable
}
