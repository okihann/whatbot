package utils

import (
	"strings"
	"testing"
	"time"
)

func TestPackUnpackDirMovesRoundTrip(t *testing.T) {
	in := []uint8{0, 1, 2, 3, 3, 2, 1, 0, 2, 2}
	packed := PackDirMoves(in)
	out, err := UnpackDirMoves(packed, 100)
	if err != nil {
		t.Fatalf("UnpackDirMoves: %v", err)
	}
	if len(out) != len(in) {
		t.Fatalf("len mismatch: got %d want %d", len(out), len(in))
	}
	for i := range in {
		if out[i] != in[i] {
			t.Fatalf("idx %d: got %d want %d", i, out[i], in[i])
		}
	}
}

func TestReplay2048AndAntiCheat(t *testing.T) {
	const seed uint32 = 0x12345678
	// Simulate a valid deterministic 2048 game by greedily picking moves that change the board.
	rng := newXorShift32(seed)
	var board [16]int
	addTile := func() {
		var empty []int
		for i := 0; i < 16; i++ {
			if board[i] == 0 {
				empty = append(empty, i)
			}
		}
		if len(empty) == 0 {
			return
		}
		pos := empty[rng.Intn(len(empty))]
		if rng.Intn(10) == 0 {
			board[pos] = 4
		} else {
			board[pos] = 2
		}
	}
	slideLine := func(line [4]int) ([4]int, int) {
		var vals []int
		for _, v := range line {
			if v != 0 {
				vals = append(vals, v)
			}
		}
		var out [4]int
		oi, gained := 0, 0
		for i := 0; i < len(vals); i++ {
			if i+1 < len(vals) && vals[i] == vals[i+1] {
				out[oi] = vals[i] * 2
				gained += vals[i] * 2
				oi++
				i++
			} else {
				out[oi] = vals[i]
				oi++
			}
		}
		return out, gained
	}

	addTile()
	addTile()
	var moves []uint8
	expectedScore := 0
	for step := 0; step < 60; step++ {
		moved := false
		for d := uint8(0); d < 4; d++ {
			cand := board
			gainedStep := 0
			for i := 0; i < 4; i++ {
				var idx [4]int
				for j := 0; j < 4; j++ {
					switch d {
					case 0:
						idx[j] = i*4 + j
					case 1:
						idx[j] = i*4 + (3 - j)
					case 2:
						idx[j] = j*4 + i
					case 3:
						idx[j] = (3-j)*4 + i
					}
				}
				var line [4]int
				for j := 0; j < 4; j++ {
					line[j] = cand[idx[j]]
				}
				nl, g := slideLine(line)
				gainedStep += g
				for j := 0; j < 4; j++ {
					cand[idx[j]] = nl[j]
				}
			}
			if cand != board {
				board = cand
				expectedScore += gainedStep
				moves = append(moves, d)
				addTile()
				moved = true
				break
			}
		}
		if !moved {
			break
		}
	}

	proof := PackDirMoves(moves)
	if proof != "60:AQAEAAABQAQSAAAgQAkE" || expectedScore != 348 {
		t.Fatalf("JS/Go cross-engine parity drift: got score=%d proof=%q, want 348 and 60:AQAEAAABQAQSAAAgQAkE", expectedScore, proof)
	}
	gotScore, gotMoves, err := Replay2048(seed, proof)
	if err != nil {
		t.Fatalf("Replay2048 valid proof failed: %v", err)
	}
	if gotScore != expectedScore || gotMoves != len(moves) {
		t.Fatalf("Replay2048 mismatch: got (%d, %d) want (%d, %d)", gotScore, gotMoves, expectedScore, len(moves))
	}

	// Verify full claim lifecycle: too-fast rejected, wrong user rejected, valid accepted, replay rejected, cooldown enforced.
	nonce, _ := IssueGameClaimSession("6281110001", "1203630001@g.us", "2048")
	gameClaimMu.Lock()
	gameClaimSessions[nonce].Seed = seed
	created := gameClaimSessions[nonce].CreatedAt
	delete(lastClaimByUser, "6281110001")
	gameClaimMu.Unlock()

	if _, err := verifyAndConsumeGameClaimAt("6281110001", nonce, proof, created.Add(1*time.Second)); err == nil {
		t.Fatalf("expected too-fast claim (<4s) to be rejected")
	}
	if _, err := verifyAndConsumeGameClaimAt("6289999999", nonce, proof, created.Add(10*time.Second)); err == nil {
		t.Fatalf("expected wrong player to be rejected")
	}
	claim, err := verifyAndConsumeGameClaimAt("6281110001", nonce, proof, created.Add(10*time.Second))
	if err != nil {
		t.Fatalf("expected valid claim to succeed, got: %v", err)
	}
	if claim.Score != expectedScore || claim.Game != "2048" || claim.GroupID != "1203630001@g.us" {
		t.Fatalf("unexpected verified claim: %+v", claim)
	}
	// Replay of same nonce rejected.
	if _, err := verifyAndConsumeGameClaimAt("6281110001", nonce, proof, created.Add(60*time.Second)); err == nil {
		t.Fatalf("expected replay of consumed nonce to be rejected")
	}
	// Second immediate claim from same user hits cooldown.
	nonce2, _ := IssueGameClaimSession("6281110001", "1203630001@g.us", "2048")
	gameClaimMu.Lock()
	gameClaimSessions[nonce2].Seed = seed
	gameClaimSessions[nonce2].CreatedAt = created
	gameClaimMu.Unlock()
	if _, err := verifyAndConsumeGameClaimAt("6281110001", nonce2, proof, created.Add(20*time.Second)); err == nil {
		t.Fatalf("expected per-user claim cooldown to reject immediate second claim")
	}
}

func TestReplayMinesweeperTicTacToeSnake(t *testing.T) {
	// Minesweeper: reveal 6 guaranteed safe tiles from deterministic seed.
	const msSeed uint32 = 424242
	rng := newXorShift32(msSeed)
	var mines [25]bool
	for placed := 0; placed < 5; {
		x := rng.Intn(25)
		if !mines[x] {
			mines[x] = true
			placed++
		}
	}
	var safeProof strings.Builder
	for i := 0; i < 25 && safeProof.Len() < 6; i++ {
		if !mines[i] {
			safeProof.WriteByte(byte('a' + i))
		}
	}
	sc, mv, err := ReplayMinesweeper(msSeed, safeProof.String())
	if err != nil || sc != 60 || mv != 6 {
		t.Fatalf("ReplayMinesweeper: got (%d, %d, %v), want (60, 6, nil)", sc, mv, err)
	}
	// Duplicate tile rejected.
	if _, _, err := ReplayMinesweeper(msSeed, safeProof.String()[:1]+safeProof.String()[:1]); err == nil {
		t.Fatalf("expected duplicate minesweeper tile to fail")
	}

	// Snake: reject illegal 180-degree reversal immediately.
	if _, _, err := ReplaySnake(999, PackDirMoves([]uint8{0})); err == nil {
		t.Fatalf("expected 180-degree reversal (R->L) to be rejected")
	}
	// Valid right move from col 4 to col 5 succeeds.
	if _, mv, err := ReplaySnake(999, PackDirMoves([]uint8{1, 1})); err != nil || mv != 2 {
		t.Fatalf("expected valid snake moves to replay cleanly: mv=%d err=%v", mv, err)
	}

	// Tic-Tac-Toe: occupied cell rejected.
	if _, _, err := ReplayTicTacToe(777, "44"); err == nil {
		t.Fatalf("expected occupied cell in tictactoe to fail")
	}
}

func TestRenderAllRichGamesWithinSizeLimit(t *testing.T) {
	for _, g := range SupportedRichGames {
		html, err := RenderRichGameHTML(g, "NopeBot", ".", "ABC123", 123456789, "id")
		if err != nil {
			t.Fatalf("RenderRichGameHTML(%q): %v", g, err)
		}
		if !strings.Contains(html, "<!doctype html>") || !strings.Contains(html, "claimscore") {
			t.Fatalf("expected valid HTML with claimscore helper for %q", g)
		}
		if len(html) > MaxRichHTMLBytes {
			t.Fatalf("game %q HTML (%d bytes) exceeds 64 KiB cap", g, len(html))
		}
		msg, err := BuildRichGameCardMessage(g, "NopeBot", ".", "ABC123", 123456789, "en")
		if err != nil || msg.GetBotForwardedMessage().GetMessage().GetRichResponseMessage() == nil {
			t.Fatalf("BuildRichGameCardMessage(%q) failed: %v", g, err)
		}
	}
}
