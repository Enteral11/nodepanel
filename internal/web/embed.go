package web

import "embed"

//go:embed static/* static/icons/* templates/*
var EmbeddedFS embed.FS
