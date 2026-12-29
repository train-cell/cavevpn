package advice

import (
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

const maxText = 1200 // characters that a person gets to see

// mark is what the first line of an answer must say. A model that did not
// understand the facts, or follows something else, fails here.
func (f Facts) mark() string {
	if f.Topic != Exits {
		return "STATE " + f.State
	}
	measured := 0
	for _, x := range f.Exits {
		if x.Rank == "MEASURED" {
			measured++
		}
	}
	if measured > 1 && f.Exits[0].Rank == "MEASURED" {
		return "FASTEST 1"
	}
	return "FASTEST unknown"
}

// Messages is the question for a model. It holds the facts and what the rules
// made of them, and nothing else about the person or the computer.
func (f Facts) Messages(lang string) []Message {
	language, task := "English", "Explain in simple words what this state of a VPN means for the person, why it is so, and what they can do."
	if lang == "el" {
		language = "Greek"
	}
	known := map[string]any{"rules": f.Rules(lang)}
	if f.Topic == Exits {
		task = "Compare these VPN exits for the person. Call them by their number."
		var list []map[string]any
		for i, x := range f.Exits {
			one := map[string]any{"exit": i + 1, "measurement": x.Rank, "ipv4": x.V4, "ipv6": x.V6, "publicAddress": x.IP, "inUse": x.InUse}
			if x.Rank == "MEASURED" {
				one["ms"] = x.Ms
			}
			list = append(list, one)
		}
		known["exits"] = list
	} else {
		known["state"], known["reason"] = f.State, f.Reason
		var checks []map[string]string
		for _, c := range f.Checks {
			checks = append(checks, map[string]string{"check": c.Name, "status": c.Status, "reason": c.Reason})
		}
		numbers := map[string]int64{}
		for _, n := range f.Numbers {
			numbers[n.Name] = n.Value
		}
		known["checks"], known["thisSession"] = checks, numbers
	}
	b, _ := json.Marshal(known) // only strings, numbers and booleans
	return []Message{
		{"system", task + " Use only the facts in the message. The rules in it are right; do not contradict them. Do not add numbers, addresses, links, commands or product names. " +
			"Do not promise safety or anonymity. Write at most 120 words of plain text in " + language + ", without markup. " +
			"The first line must be exactly: " + f.mark()},
		{"user", string(b)},
	}
}

var (
	thinking = regexp.MustCompile(`(?s)^.*</think(?:ing)?>`)
	tags     = regexp.MustCompile(`<[^<>\n]*>`)
	bullets  = regexp.MustCompile(`(?m)^[ \t]*(?:[-*+•#>]+|\d{1,2}[.)])[ \t]+`)
	markup   = strings.NewReplacer("*", "", "#", "", "`", "", "~", "", "|", " ", "[", "", "]", "", "<", "", ">", "", "_", " ")
	spaces   = regexp.MustCompile(`[ \t\p{Zs}]+`)
	gaps     = regexp.MustCompile(`\s*\n\s*`)

	// The facts hold no address, no link and no command. One in an answer is
	// made up, or was put there by somebody else.
	foreign  = regexp.MustCompile("(?i)://|www\\.|`|\\bsudo\\b|\\bcurl\\b|\\bpowershell\\b|[a-z0-9-]+\\.[a-z]{2,}(?:[^a-z]|$)|[a-z0-9]@[a-z0-9]|[0-9a-f]{1,4}:[0-9a-f]{0,4}:")
	families = regexp.MustCompile(`(?i)ipv[46]`)
	digits   = regexp.MustCompile(`\p{Nd}+(?:[.,:]\p{Nd}+)*`)
	grouped  = regexp.MustCompile(`^\d{1,3}(?:[.,]\d{3})+$`)

	sentence = regexp.MustCompile(`[^.!?;\n]+`)
	nobody   = regexp.MustCompile(`(?i)anonym|ανώνυμ|ανωνυμ`)
	claim    = regexp.MustCompile(`(?i)\b(?:are|is|you're|it's|stays?|remains?)\s+(?:\S+\s+){0,2}(?:protected|secure|secured|safe|private|hidden|encrypted)\b` +
		`|protection\s+(?:is\s+)?(?:\S+\s+){0,2}(?:on|active|working|complete)\b` +
		`|(?:είσαι|είστε|είναι|μένει|παραμένει)\s+(?:\S+\s+){0,2}(?:προστατευμέν|ασφαλ|ιδιωτικ|κρυφ|κρυμμέν|κρυπτογραφημέν)` +
		`|προστατεύ(?:εσαι|εστε|εται|ονται)` +
		`|προστασία\s+(?:είναι\s+)?(?:\S+\s+){0,2}(?:ενεργή|πλήρης)`)
	best   = regexp.MustCompile(`(?i)\b(?:fastest|quickest|best)\b|γρηγορότερ|πιο γρήγορ|ταχύτερ|καλύτερ`)
	denial = regexp.MustCompile(`(?i)\b(?:not|no|never|cannot|without|unless|until|if)\b|n't|δεν|δε |μην|μη |χωρίς|αν |μέχρι`)
)

// Accept turns an answer into plain text, or refuses it. What can be compared
// with the facts is compared: the state, every number, and whether protection
// is claimed that nobody confirmed. It cannot find every lie, so the text of
// the rules always stands beside it.
func (f Facts) Accept(answer string) (string, bool) {
	if !utf8.ValidString(answer) {
		return "", false
	}
	answer = strings.Map(func(r rune) rune {
		switch {
		case r == '\n':
			return r
		case r == '\t' || unicode.Is(unicode.Zs, r):
			return ' '
		case r == '\u2028' || r == '\u2029':
			return '\n'
		case unicode.In(r, unicode.C, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector):
			return -1 // also what turns the direction of a text, or cannot be seen
		}
		return r
	}, strings.ReplaceAll(answer, "\r", "\n"))
	answer = strings.TrimSpace(thinking.ReplaceAllString(answer, ""))
	first, text, _ := strings.Cut(answer, "\n")
	if strings.TrimSpace(strings.Trim(first, " *`#.:\"'")) != f.mark() {
		return "", false
	}
	text = tags.ReplaceAllString(text, " ")
	if foreign.MatchString(text) {
		return "", false
	}
	text = markup.Replace(bullets.ReplaceAllString(text, ""))
	text = strings.TrimSpace(gaps.ReplaceAllString(spaces.ReplaceAllString(text, " "), "\n"))
	// Once more, because taking markup out of a word can make another one of it.
	if text == "" || disguised(text) || !f.fits(text) {
		return "", false
	}
	return shorten(text), true
}

// disguised looks at a text the way a person reads it. Wide letters and dots
// become ordinary ones. A letter of a third alphabet, or two alphabets in one
// word, has no place in a Greek or English answer, but can look like another.
func disguised(text string) bool {
	text = norm.NFKC.String(text)
	latin, greek := false, false
	for _, r := range text {
		switch {
		case !unicode.IsLetter(r):
			if !unicode.Is(unicode.M, r) {
				latin, greek = false, false
			}
		case unicode.Is(unicode.Latin, r):
			latin = true
		case unicode.Is(unicode.Greek, r):
			greek = true
		default:
			return true
		}
		if latin && greek {
			return true
		}
	}
	return foreign.MatchString(text)
}

func (f Facts) fits(text string) bool {
	known := map[string]bool{}
	number := func(n int64) { known[strconv.FormatInt(n, 10)] = true }
	for i, x := range f.Exits {
		number(int64(i + 1))
		if x.Rank == "MEASURED" {
			number(x.Ms)
		}
	}
	if f.More > 0 {
		number(int64(f.More))
	}
	if f.Topic == Exits {
		number(int64(len(f.Exits)))
	}
	for _, n := range f.Numbers {
		number(n.Value)
	}
	for _, n := range digits.FindAllString(families.ReplaceAllString(text, ""), -1) {
		if grouped.MatchString(n) {
			n = strings.NewReplacer(".", "", ",", "").Replace(n)
		}
		if !known[n] {
			return false
		}
	}
	for _, s := range sentence.FindAllString(text, -1) {
		if nobody.MatchString(s) && !denial.MatchString(s) {
			return false
		}
		if (f.Topic == Exits || f.State != "EXIT_ACTIVE") && claim.MatchString(s) && !denial.MatchString(s) {
			return false
		}
		if f.Topic == Exits && best.MatchString(s) && !denial.MatchString(s) && (f.mark() != "FASTEST 1" || !slices.Contains(digits.FindAllString(families.ReplaceAllString(s, ""), -1), "1")) {
			return false // another exit than the measurement says, or no measurement at all
		}
	}
	return true
}

// shorten cuts after a whole sentence when there is one.
func shorten(s string) string {
	r := []rune(s)
	if len(r) <= maxText {
		return s
	}
	cut := string(r[:maxText-1])
	if i := strings.LastIndexAny(cut, ".!?\n"); i > len(cut)/2 {
		return strings.TrimSpace(cut[:i+1])
	}
	return strings.TrimSpace(cut) + "…"
}
