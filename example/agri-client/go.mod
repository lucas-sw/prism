module example.com/agri-client

go 1.21

require (
	example.com/agri-pb v0.0.0
	github.com/lucas-sw/prism v0.0.0
	google.golang.org/protobuf v1.31.0
)

require github.com/BurntSushi/toml v1.5.0 // indirect

replace (
	example.com/agri-pb => ../agri-pb
	github.com/lucas-sw/prism => ../../
)
