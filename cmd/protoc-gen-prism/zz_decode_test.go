package main

import (
	"fmt"
	"testing"

	"github.com/BurntSushi/toml"
)

func TestZZTransportDecode(t *testing.T) {
	p := "/tmp/ptest2/protocol/opss/opss.toml"
	var rt routeTable
	md, err := toml.DecodeFile(p, &rt)
	fmt.Println("err:", err)
	for _, k := range md.Undecoded() {
		fmt.Println("undecoded:", k.String())
	}
	fmt.Printf("transport=%+v\nenvelope=%+v\n", rt.Transport, rt.Envelope)
	if _, err := loadRouteTable(p); err != nil {
		fmt.Println("loadRouteTable:", err)
	}
}
