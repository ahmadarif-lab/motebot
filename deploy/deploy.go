// Package deploy embeds the files the installer writes.
package deploy

import _ "embed"

// Unit is the systemd template; one instance per bot.
//
//go:embed motebot@.service
var Unit []byte
