module github.com/Airiseina/local-plugins/cloud-briefing

go 1.26.0

require (
	github.com/Airiseina/LunarVow/sdk/external v0.1.0
	github.com/Airiseina/local-plugins/briefing v0.0.0
	gopkg.in/yaml.v3 v3.0.1
)

require (
	golang.org/x/image v0.25.0 // indirect
	golang.org/x/net v0.61.0 // indirect
	golang.org/x/text v0.43.0 // indirect
)

replace github.com/Airiseina/local-plugins/briefing => ../briefing

replace github.com/Airiseina/LunarVow/sdk/external => ../../LunarVow/sdk/external
