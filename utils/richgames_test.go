package utils

import (
	"strings"
	"testing"
)

func TestRichGameClaimLifecycle(t *testing.T) {
	nonce, salt := IssueGameClaimSession("6281110001", "1203630001@g.us", "2048")
	sig := ComputeGameClaimSignature(nonce, "2048", 1024, salt)
	token := nonce + "-" + sig

	// Wrong player rejected.
	if _, err := VerifyAndConsumeGameClaim("6289999999", "2048", 1024, token); err == nil {
		t.Fatalf("expected different player to be rejected")
	}
	// Wrong score rejected.
	if _, err := VerifyAndConsumeGameClaim("6281110001", "2048", 2048, token); err == nil {
		t.Fatalf("expected tampered score to be rejected")
	}
	// Valid claim succeeds and returns groupID.
	gid, err := VerifyAndConsumeGameClaim("6281110001", "2048", 1024, token)
	if err != nil {
		t.Fatalf("expected valid claim to succeed, got: %v", err)
	}
	if gid != "1203630001@g.us" {
		t.Fatalf("expected group ID 1203630001@g.us, got %q", gid)
	}
	// Replay rejected.
	if _, err := VerifyAndConsumeGameClaim("6281110001", "2048", 1024, token); err == nil {
		t.Fatalf("expected replay claim to be rejected")
	}
}

func TestRenderAllRichGamesWithinSizeLimit(t *testing.T) {
	for _, g := range SupportedRichGames {
		html, err := RenderRichGameHTML(g, "NopeBot", ".", "ABC123", "SALT9999", "id")
		if err != nil {
			t.Fatalf("RenderRichGameHTML(%q): %v", g, err)
		}
		if !strings.Contains(html, "<!doctype html>") || !strings.Contains(html, "claimscore") {
			t.Fatalf("expected valid HTML with claimscore helper for %q", g)
		}
		if len(html) > MaxRichHTMLBytes {
			t.Fatalf("game %q HTML (%d bytes) exceeds 64 KiB cap", g, len(html))
		}
		msg, err := BuildRichGameCardMessage(g, "NopeBot", ".", "ABC123", "SALT9999", "en")
		if err != nil || msg.GetBotForwardedMessage().GetMessage().GetRichResponseMessage() == nil {
			t.Fatalf("BuildRichGameCardMessage(%q) failed: %v", g, err)
		}
	}
}
