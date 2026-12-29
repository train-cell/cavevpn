package updates

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

const notesFile = "updates.json"

// record is what survives a restart, for each part.
type record struct {
	// Highest is the newest version ever seen in a signed manifest.
	Highest string `json:"highest,omitempty"`
	// Manifest is the signed file of the version on offer. It is checked again
	// after every start instead of being trusted because it is on this disk.
	Manifest []byte `json:"manifest,omitempty"`
	Previous string `json:"previous,omitempty"`
	Trial    *trial `json:"trial,omitempty"`
	// Failed is a version that did not work here. It is not offered again.
	Failed  string `json:"failed,omitempty"`
	Reason  string `json:"reason,omitempty"`
	Checked string `json:"checked,omitempty"`
}

// trial is a new version that has not proven itself yet.
type trial struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Starts int    `json:"starts"`
}

type notes struct {
	path  string
	parts map[string]*record
}

// readNotes never fails. Lost notes cost a new check and the memory of older
// manifests; the versions themselves are folders and a link.
func readNotes(folder string) *notes {
	n := &notes{path: filepath.Join(folder, notesFile)}
	if raw, err := os.ReadFile(n.path); err != nil || json.Unmarshal(raw, &n.parts) != nil || n.parts == nil {
		n.parts = map[string]*record{}
	}
	for name, r := range n.parts {
		if r == nil {
			delete(n.parts, name)
		}
	}
	return n
}

func (n *notes) part(channel string) *record {
	r := n.parts[channel]
	if r == nil {
		r = &record{}
		n.parts[channel] = r
	}
	return r
}

// save replaces the file in one step. A power cut leaves the old notes or the
// new ones.
func (n *notes) save() error {
	raw, err := json.Marshal(n.parts)
	if err != nil {
		return err
	}
	temporary := n.path + ".new"
	f, err := os.OpenFile(temporary, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(raw)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err := os.Rename(temporary, n.path); err != nil {
		return err
	}
	return syncFolder(filepath.Dir(n.path))
}
