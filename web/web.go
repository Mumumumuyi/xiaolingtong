// Package web holds the mirror window's page.
package web

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"sync"
)

//go:embed index.html app.js style.css icons.svg icon.svg
var FS embed.FS

// Build identifies this version of the page, so that windows opened before an update reload themselves.
var Build = sync.OnceValue(func() string {
	h := sha256.New()
	for _, n := range []string{"index.html", "app.js", "style.css", "icons.svg"} {
		b, _ := FS.ReadFile(n)
		h.Write(b)
	}
	return hex.EncodeToString(h.Sum(nil)[:8])
})
