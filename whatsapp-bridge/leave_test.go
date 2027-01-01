package main

import "testing"

func TestSameGroupName(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{{"Teste MCP", "Teste MCP", true}, {" teste mcp ", "Teste MCP", true}, {"Teste", "Teste MCP", false}, {"", "", false}, {"", "Teste MCP", false}} {
		if got := sameGroupName(c.a, c.b); got != c.want {
			t.Errorf("%q x %q: %v", c.a, c.b, got)
		}
	}
}
