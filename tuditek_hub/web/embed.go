// Package web holds the hub's web view files. They are compiled into the hub binary, so the add-on needs no extra files.
package web

import "embed"

//go:embed index.html cards.js ronin routines inbox home boards search pair
var Assets embed.FS
