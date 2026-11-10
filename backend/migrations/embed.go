// Package migrations embeds the SQL schema migrations so the binary is self-contained.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS

// LatestVersion is the highest migration number embedded in this binary. The readiness probe
// compares it with what the database has applied.
func LatestVersion() int64 {
	entries, err := FS.ReadDir(".")
	if err != nil {
		return 0
	}
	var latest int64
	for _, e := range entries {
		name := e.Name()
		var n int64
		for _, r := range name {
			if r < '0' || r > '9' {
				break
			}
			n = n*10 + int64(r-'0')
		}
		if n > latest {
			latest = n
		}
	}
	return latest
}
