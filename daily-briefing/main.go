package main

import (
	"github.com/Airiseina/local-plugins/daily-briefing/internal/briefing"
	"os"
)

func main() { os.Exit(briefing.Main(false)) }
