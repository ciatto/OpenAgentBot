package main

import (
	"strings"
	"testing"
)

func TestActionCatalogIsStableAndLargeEnoughForCachePrefix(t *testing.T) {
	catalog := actionCatalogV2()
	if len(catalog) < 1024 {
		t.Fatalf("action catalog unexpectedly small for stable cache prefix: %d bytes", len(catalog))
	}
	for _, dynamic := range []string{"Pedido recebido:", "Objetivo efetivo desta tarefa:", "Receipts persistentes"} {
		if strings.Contains(catalog, dynamic) {
			t.Fatalf("stable action catalog contains dynamic marker %q", dynamic)
		}
	}
}
