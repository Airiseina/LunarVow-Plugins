package main

import (
	_ "embed"
	"os"

	"github.com/Airiseina/local-plugins/briefing"
)

//go:embed config/sections.yaml
var defaultSections []byte

func main() { os.Exit(briefing.MainWithDefaultConfig(true, defaultSections)) }
