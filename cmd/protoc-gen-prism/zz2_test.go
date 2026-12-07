package main

import (
	"fmt"
	"os"
	"testing"

	"github.com/BurntSushi/toml"
)

func TestZZDecode(t *testing.T) {
	p := "/tmp/ptest2/protocol/opss/opss.toml"
	var rt routeTable
	md, err := toml.DecodeFile(p, &rt)
	fmt.Println("err:", err)
	for _, k := range md.Undecoded() {
		fmt.Println("undecoded:", k.String())
	}
	fmt.Printf("env: %+v\n", rt.Envelope)
	fmt.Println("---- via loadRouteTable")
	if _, err := loadRouteTable(p); err != nil {
		fmt.Println("loadRouteTable err:", err)
	}
	_ = os.Stdout.Sync()
}
