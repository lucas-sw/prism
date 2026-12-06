module example.com/ogcp-server

go 1.21

require (
	github.com/lucas-sw/prism v0.0.0
	google.golang.org/protobuf v1.31.0
)

require github.com/BurntSushi/toml v1.5.0 // indirect

replace github.com/lucas-sw/prism => ../../
