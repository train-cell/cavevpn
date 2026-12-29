// Package bundled embeds the filter lists that ship with the product, so a
// first start without a network has them.
package bundled

import "embed"

//go:embed bundled/*.txt bundled/manifest.json
var Files embed.FS
