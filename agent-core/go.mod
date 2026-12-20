module github.com/tokove/gi/agent-core

go 1.23.0

require (
	github.com/bmatcuk/doublestar/v4 v4.10.0
	github.com/tokove/gi/ai v0.0.0
	gopkg.in/yaml.v3 v3.0.1
)

require (
	github.com/santhosh-tekuri/jsonschema/v6 v6.0.1 // indirect
	golang.org/x/text v0.14.0 // indirect
)

replace github.com/tokove/gi/ai => ../ai
