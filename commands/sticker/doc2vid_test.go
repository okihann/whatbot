package stickercmd

import (
	"bot/utils"
	"testing"
)

func TestParseDoc2VidArgs(t *testing.T) {
	tests := []struct {
		args         []string
		wantCaption  string
		wantCompress bool
	}{
		{[]string{"Full", "movie", "clip"}, "Full movie clip", false},
		{[]string{"--compress", "Full", "clip"}, "Full clip", true},
		{[]string{"My", "video", "--small"}, "My video", true},
		{[]string{"-c"}, "", true},
		{nil, "", false},
	}
	for _, tc := range tests {
		gotCap, gotComp := parseDoc2VidArgs(tc.args)
		if gotCap != tc.wantCaption || gotComp != tc.wantCompress {
			t.Fatalf("parseDoc2VidArgs(%q) = (%q, %v), want (%q, %v)", tc.args, gotCap, gotComp, tc.wantCaption, tc.wantCompress)
		}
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
