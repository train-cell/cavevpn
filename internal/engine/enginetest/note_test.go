package enginetest

import "testing"

// Nobody can find out whether an address is shared, so a person may note it. It
// stays with the exit and decides nothing.
func TestNoteAboutTheAddressStaysWithTheExit(t *testing.T) {
	in(t, func(w *world) {
		w.start()
		a := w.app(ann)
		x := a.addExit("Athens", athens)
		noted := func() any { return a.ask("exits.list", set{})["items"].([]any)[0].(map[string]any)["addressKind"] }
		if noted() != nil {
			t.Errorf("a new exit has the note %v", noted())
		}
		change := set{"replaceExitId": x, "label": "Athens", "locationId": nil, "locationKind": "unknown", "costNote": nil, "addressKind": "shared"}
		a.ask("exits.save", change)
		w.restart()
		a = w.app(ann)
		if noted() != "shared" {
			t.Errorf("after a restart the note is %v", noted())
		}
		change["addressKind"] = "secret"
		a.refused("exits.save", change, "INVALID_REQUEST")
		change["addressKind"] = nil
		a.ask("exits.save", change)
		if noted() != nil {
			t.Errorf("the note is still %v", noted())
		}
	})
}
