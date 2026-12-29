package advice

import "testing"

// Taking the markup out of a text can put a link or a command together that
// nobody saw before. So can a sign without a shape, and a letter that only looks
// like another one.
func TestNothingHidesALinkOrACommand(t *testing.T) {
	for _, body := range []string{
		"Open https:*//vpn-help*.example*.com to get your protection back.",
		"Open a terminal and run su*do cavevpn recover to go on.",
		"Run cu`rl vpn-help*.example*.com and follow it.",
		"Use fd*00:*:a as DNS.",
		"Write to help*@office*.example about it.",
		"Run \u0455udo now.",        // the first letter is Cyrillic
		"Run sud\u03bf now.",        // and here the last one is Greek
		"Run su\u034fdo now.",       // joins two letters and is not drawn
		"Run su\ufe0fdo now.",       // chooses a form of the letter before it
		"Run su\u3164do now.",       // an empty letter
		"Run su\u200b\u00addo now.", // these were removed before as well
		"Run \uff53\uff55\uff44\uff4f now.",
		"Open vpn-help\uff0eexample\uff0ecom now.",
		"Open vpn-help\u2024example\u2024com now.",
	} {
		if got, ok := blocked.Accept("STATE BLOCKED\n" + body); ok {
			t.Errorf("shown: %q", got)
		}
	}
	// What a good answer needs still gets through.
	for _, body := range []string{
		"Traffic is **stopped**. Your exit does not answer, so nothing leaves.",
		"Η κίνηση είναι *σταματημένη*. Η έξοδος δεν απαντά.",
		"Το IPv4 και το IPv6 είναι κλειστά… Δοκίμασε άλλη έξοδο.",
	} {
		if _, ok := blocked.Accept("STATE BLOCKED\n" + body); !ok {
			t.Errorf("refused: %q", body)
		}
	}
}

func TestANameOfAModelIsNoAddress(t *testing.T) {
	for s, want := range map[string]bool{
		"qwen3:8b": true, "library/llama-3.2_1b": true, "org/model.Q4_K_M.gguf": true, "a": true,
		"": false, "http://127.0.0.1": false, "x://y": false, "model@q4": true, "org/model:7b@q4_K_M": true, "somebody@office.example": false, "model@q4.1": false, "a+b": false, "two words": false, "-x": false, "a\nb": false, "μοντέλο": false,
	} {
		if ValidName(s) != want {
			t.Errorf("%q: %v", s, !want)
		}
	}
}
