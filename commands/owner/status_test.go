package owner

import "testing"

func TestParseStatusArgs(t *testing.T) {
	tests := []struct {
		name        string
		args        []string
		wantCaption string
		wantSplit   bool
		wantSec     int
	}{
		{
			name:        "plain caption",
			args:        []string{"Hello", "world"},
			wantCaption: "Hello world",
			wantSplit:   false,
			wantSec:     0,
		},
		{
			name:        "default split flag",
			args:        []string{"--split", "Full", "clip"},
			wantCaption: "Full clip",
			wantSplit:   true,
			wantSec:     60,
		},
		{
			name:        "split equals duration",
			args:        []string{"--split=30", "Part", "caption"},
			wantCaption: "Part caption",
			wantSplit:   true,
			wantSec:     30,
		},
		{
			name:        "split space duration with s suffix",
			args:        []string{"My", "video", "--split", "45s"},
			wantCaption: "My video",
			wantSplit:   true,
			wantSec:     45,
		},
		{
			name:        "split clamps low and high values",
			args:        []string{"--split=3"},
			wantCaption: "",
			wantSplit:   true,
			wantSec:     10,
		},
		{
			name:        "split clamps high value",
			args:        []string{"--split=300", "long"},
			wantCaption: "long",
			wantSplit:   true,
			wantSec:     90,
		},
		{
			name:        "split single joined arg string",
			args:        []string{"--split=60s Vacation vlog"},
			wantCaption: "Vacation vlog",
			wantSplit:   true,
			wantSec:     60,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotCap, gotSplit, gotSec := parseStatusArgs(tc.args)
			if gotCap != tc.wantCaption || gotSplit != tc.wantSplit || gotSec != tc.wantSec {
				t.Fatalf("parseStatusArgs(%q) = (%q, %v, %d), want (%q, %v, %d)",
					tc.args, gotCap, gotSplit, gotSec, tc.wantCaption, tc.wantSplit, tc.wantSec)
			}
		})
	}
}

func TestFormatSplitPartCaption(t *testing.T) {
	if got := formatSplitPartCaption("", 1, 3); got != "" {
		t.Fatalf("expected empty caption when base is empty, got %q", got)
	}
	if got := formatSplitPartCaption("Trip", 1, 1); got != "Trip" {
		t.Fatalf("expected unchanged caption for 1 part, got %q", got)
	}
	if got := formatSplitPartCaption("Trip", 2, 3); got != "Trip (2/3)" {
		t.Fatalf("expected numbered caption, got %q", got)
	}
}
