package api

import (
	"crypto/sha256"
	"encoding/base64"
	"html/template"
)

const selfStyle = `:root{color-scheme:light dark;--bg:#f6f4ef;--fg:#1d1f1e;--soft:#5b605d;--line:#d9d5ca;--go:#1f6b4f;--on:#fff}
@media (prefers-color-scheme:dark){:root{--bg:#141716;--fg:#eceae4;--soft:#a7ada9;--line:#333a37;--go:#8fd3b4;--on:#0f1a15}}
*{box-sizing:border-box}body{margin:0;background:var(--bg);color:var(--fg);font:17px/1.55 system-ui,sans-serif}
main{max-width:34rem;margin:0 auto;padding:2.5rem 1.25rem}h1{font-size:1.5rem;margin:0 0 .25rem}p{margin:.5rem 0}
.soft{color:var(--soft)}code{display:block;font:600 1.35rem/1.7 ui-monospace,monospace;letter-spacing:.04em;border:1px solid var(--line);border-radius:.75rem;padding:1rem;margin:1rem 0;overflow-wrap:anywhere}
button{font:inherit;font-weight:600;min-height:3rem;width:100%;border:0;border-radius:.75rem;background:var(--go);color:var(--on)}
button:focus-visible{outline:3px solid var(--fg);outline-offset:3px}section+section{border-top:1px solid var(--line);margin-top:2rem;padding-top:1.5rem}`

var selfStyleHash = func() string {
	sum := sha256.Sum256([]byte(selfStyle))
	return base64.StdEncoding.EncodeToString(sum[:])
}()

var selfTemplate = template.Must(template.New("self").Parse(`<!doctype html>
<html lang="el"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Cave VPN</title><style>{{.Style}}</style></head>
<body><main>
<h1>{{.V.Gateway}}</h1><p class="soft">{{.V.Device}} · {{.V.Group}}</p>
{{if .Waiting}}
<section><p>Σύγκρινε αυτόν τον κωδικό με εκείνον που δείχνει ο πίνακας της πύλης. Αν είναι ίδιος, επιβεβαίωσε. Αν διαφέρει, κλείσε τη σύνδεση και σβήσε αυτό το προφίλ.</p>
<p lang="en" class="soft">Compare this code with the one the gateway's panel shows. If it is the same, confirm. If it differs, turn the connection off and delete this profile.</p>
<code>{{.V.Code}}</code>
<form method="post" action="/"><input type="hidden" name="code" value="{{.V.Code}}"><button>Είναι ίδιος, επιβεβαίωση<br><span lang="en">It is the same, confirm</span></button></form></section>
{{else if .Open}}
<section><p>Η συσκευή είναι συνδεδεμένη και η προστασία της λειτουργεί.</p><p lang="en" class="soft">This device is connected and its protection works.</p></section>
{{else}}
<section><p>Η συσκευή είναι γνωστή στην πύλη, αλλά αυτή τη στιγμή δεν έχει δρόμο προς το διαδίκτυο. Δες τον πίνακα της πύλης.</p><p lang="en" class="soft">The gateway knows this device, but right now it has no way to the Internet. Look at the gateway's panel.</p></section>
{{end}}
</main></body></html>
`))
