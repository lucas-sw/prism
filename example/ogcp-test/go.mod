module example.com/ogcp-test

go 1.21

require (
	example.com/ogcp-client v0.0.0
	example.com/ogcp-pb v0.0.0
	example.com/ogcp-server v0.0.0
	github.com/lucas-sw/prism v0.0.0
	github.com/lucas-sw/prism/test v0.0.0
	google.golang.org/protobuf v1.31.0
)

require github.com/BurntSushi/toml v1.5.0 // indirect

replace (
	example.com/ogcp-client => ../ogcp-client
	example.com/ogcp-pb => ../ogcp-pb
	example.com/ogcp-server => ../ogcp-server
	github.com/lucas-sw/prism => ../..
	github.com/lucas-sw/prism/test => ../../test
)
