package main

import (
	"fmt"
	"testing"
)

func TestZZTraceGen(t *testing.T) {
	root := "/tmp/ptest2"
	proj, err := projectForGen(root, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range proj.Protos {
		fmt.Printf("proto=%s TOMLFile=%q role=%s transport=%+v\n", p.Name, p.TOMLFile, p.Role, p.Transport)
	}
	fmt.Println("--- runProtoc + plugin as prism does:")
	for _, p := range proj.Protos {
		if p.Name != "opss" {
			continue
		}
		desc, err := runProtoc(proj, p)
		if err != nil {
			t.Fatal(err)
		}
		err = runPlugin(proj, pluginArgs{
			Descriptor: desc, Config: p.TOMLFile, Role: "client",
			Out: p.ProtoDir, APIPkg: p.PkgName, APIFile: p.Name + "_prism.go",
		})
		fmt.Println("plugin err:", err)
	}
}
