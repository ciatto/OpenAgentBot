package main

import (
	"encoding/json"
	"testing"
)

func TestCompactModelSafeToolMapOmitsEmptySchema(t *testing.T) {
	tool := pluginToolView{PluginID: "ops", Tool: "ops.status", Description: "status", InputSchema: json.RawMessage(`{"type":"object"}`), ReadOnly: true}
	out := compactModelSafeToolMap(tool)
	if _, ok := out["input_schema"]; ok {
		t.Fatal("empty object schema should be omitted")
	}
	if out["tool"] != "ops.status" || out["read_only"] != true {
		t.Fatalf("identity lost: %+v", out)
	}
}

func TestCompactModelSafeToolMapKeepsArgumentSchema(t *testing.T) {
	tool := pluginToolView{PluginID: "ops", Tool: "coolify.get_application", InputSchema: json.RawMessage(`{"type":"object","properties":{"uuid":{"type":"string"}},"required":["uuid"]}`)}
	out := compactModelSafeToolMap(tool)
	if _, ok := out["input_schema"]; !ok {
		t.Fatal("argument schema was omitted")
	}
}

func TestCompactModelSafeToolMapDropsDescription(t *testing.T) {
	long := ""
	for i := 0; i < 500; i++ {
		long += "x"
	}
	out := compactModelSafeToolMap(pluginToolView{PluginID: "ops", Tool: "x", Description: long})
	if _, ok := out["description"]; ok {
		t.Fatal("untrusted description must not reach model catalog")
	}
}
