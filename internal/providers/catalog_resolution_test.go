package providers

import "testing"

func TestResolveCodexAuthenticatedCatalog(t *testing.T) {
	models := []ModelOption{{ID: ""}, {ID: "catalog-default"}, {ID: "catalog-other"}}
	for _, tc := range []struct {
		name, preferred, want string
		models                []ModelOption
		fail                  bool
	}{
		{"automatic", "", "catalog-default", models, false},
		{"explicit", "catalog-other", "catalog-other", models, false},
		{"unsupported", "unavailable", "", models, true},
		{"empty", "", "", nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolveCodexModel(tc.preferred, tc.models)
			if got != tc.want || (err != nil) != tc.fail {
				t.Fatalf("got %q, %v", got, err)
			}
		})
	}
}

func TestAntigravityCatalogIgnoresProgress(t *testing.T) {
	models := parseAgyModelsOutput("Fetching available models...\nAvailable models:\nmodel-real\tReal Model\n")
	if len(models) != 1 || models[0].ID != "model-real" {
		t.Fatalf("unexpected catalog: %+v", models)
	}
}
