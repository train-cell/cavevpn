package secrets

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/train-cell/cavevpn/internal/platform/local"
)

const (
	credsTool = "/usr/bin/systemd-creds"
	credName  = "cavevpn-store"
	credFile  = "store-key.cred"
)

// New opens the store in dir, usually /var/lib/cavevpn/secrets.
//
// The key is a systemd credential. With a TPM it opens only on this computer,
// even for somebody who has the whole disk. Without one it is bound to a key of
// this installation that only the administrator can read. That still protects a
// copy of the folder, but not a copy of the whole disk.
func New(dir string) *Store { return newStore(dir, &credentials{dir: dir, tool: credsTool}) }

type credentials struct{ dir, tool string }

func (c *credentials) load(ctx context.Context) ([]byte, error) {
	// A unit may hand the key over itself with LoadCredentialEncrypted.
	if d := os.Getenv("CREDENTIALS_DIRECTORY"); d != "" {
		if b, err := os.ReadFile(filepath.Join(d, credName)); err == nil {
			return b, nil
		}
	}
	if _, err := os.Stat(c.tool); err != nil {
		return nil, errUnavailable
	}
	path := filepath.Join(c.dir, credFile)
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return nil, errNoKey
	}
	key, err := c.run(ctx, nil, "decrypt", "--name="+credName, path, "-")
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errLocked
	}
	return key, nil
}

func (c *credentials) create(ctx context.Context, key []byte) error {
	// "auto" uses a TPM together with the key of the installation where there is
	// one. The empty register list keeps the store usable after a firmware
	// update, which would otherwise lock the person out for good.
	out, err := c.run(ctx, key, "encrypt", "--name="+credName, "--with-key=auto", "--tpm2-pcrs=", "-", "-")
	if err != nil || len(out) == 0 {
		return errUnavailable
	}
	return local.WriteFile(filepath.Join(c.dir, credFile), out)
}

// run passes the key only through pipes, never in an argument or a variable.
func (c *credentials) run(ctx context.Context, in []byte, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, c.tool, args...)
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/bin:/usr/sbin"}
	cmd.Stdin = bytes.NewReader(in)
	return cmd.Output()
}
