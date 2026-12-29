package stickercmd

import (
	"bot/utils"
	"errors"
	"testing"
)

func TestParseDoc2VidArgs(t *testing.T) {
	tests := []struct {
		args         []string
		wantCaption  string
		wantCompress bool
		wantHD       bool
	}{
		{[]string{"Full", "movie", "clip"}, "Full movie clip", false, false},
		{[]string{"--compress", "Full", "clip"}, "Full clip", true, false},
		{[]string{"--compress", "--hd", "Clip"}, "Clip", true, true},
		{[]string{"My", "video", "--small"}, "My video", true, false},
		{[]string{"-c"}, "", true, false},
		{nil, "", false, false},
	}
	for _, tc := range tests {
		gotCap, gotComp, gotHD := parseDoc2VidArgs(tc.args)
		if gotCap != tc.wantCaption || gotComp != tc.wantCompress || gotHD != tc.wantHD {
			t.Fatalf("parseDoc2VidArgs(%q) = (%q, %v, %v), want (%q, %v, %v)",
				tc.args, gotCap, gotComp, gotHD, tc.wantCaption, tc.wantCompress, tc.wantHD)
		}
	}
}

func TestIsHTTP413AndTargetBitrate(t *testing.T) {
	if !isHTTP413Error(errors.New("upload video: upload failed with status code 413")) {
		t.Fatal("expected HTTP 413 error to be detected")
	}
	if isHTTP413Error(errors.New("timeout")) {
		t.Fatal("did not expect timeout to be detected as HTTP 413")
	}

	// 15 MB over 120s with 64k audio -> ~836 kbps video bitrate.
	kbps := utils.TargetVideoBitrateKbps(15, 120, 64)
	if kbps < 700 || kbps > 1000 {
		t.Fatalf("expected ~836 kbps for 15MB/120s, got %d", kbps)
	}
	// Very long video clamps to floor 150 kbps.
	if floor := utils.TargetVideoBitrateKbps(10, 3600, 64); floor != 150 {
		t.Fatalf("expected bitrate floor 150 kbps, got %d", floor)
	}
}

func TestIsVideoDocument(t *testing.T) {
	cases := []struct {
		mime, file string
		want       bool
	}{
		{"video/mp4", "clip.mp4", true},
		{"video/quicktime", "", true},
		{"application/octet-stream", "movie.mkv", true},
		{"application/octet-stream", "CLIP.MOV", true},
		{"application/pdf", "notes.pdf", false},
		{"image/png", "photo.png", false},
	}
	for _, c := range cases {
		if got := utils.IsVideoDocument(c.mime, c.file); got != c.want {
			t.Fatalf("IsVideoDocument(%q, %q) = %v, want %v", c.mime, c.file, got, c.want)
		}
	}
}
