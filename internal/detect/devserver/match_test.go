package devserver

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

type fixture struct {
	Name         string   `json:"name"`
	Cmdline      []string `json:"cmdline"`
	Want         string   `json:"want"`
	NeedsMarkers bool     `json:"needsMarkers"`
	Public       bool     `json:"public"`
}

func TestMatchCommandLine(t *testing.T) {
	for _, file := range []string{"vite", "next", "django", "rails", "artisan", "http-server"} {
		b, err := os.ReadFile(filepath.Join("testdata", file+".json"))
		if err != nil {
			t.Fatal(err)
		}
		var fixtures []fixture
		if err := json.Unmarshal(b, &fixtures); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		for _, f := range fixtures {
			t.Run(file+"/"+f.Name, func(t *testing.T) {
				got, ok := matchCommandLine(f.Cmdline)

				if ok != (f.Want != "") || got.name != f.Want {
					t.Fatalf("matchCommandLine(%q) = %q, %v; want %q", f.Cmdline, got.name, ok, f.Want)
				}
				if got.needsRailsMarkers != f.NeedsMarkers || got.servesFromPublic != f.Public {
					t.Errorf("matchCommandLine(%q) = %+v; want needsMarkers=%v public=%v", f.Cmdline, got, f.NeedsMarkers, f.Public)
				}
			})
		}
	}
}
