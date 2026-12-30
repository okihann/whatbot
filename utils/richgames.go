package utils

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	waTypes "go.mau.fi/whatsmeow/types"
)

const (
	gameClaimTTL         = 30 * time.Minute
	gameClaimMinElapsed  = 4 * time.Second
	gameClaimCooldown    = 45 * time.Second
	maxActiveGameClaims  = 500
	maxProofLength       = 2500
	defaultRichGameLimit = 64 * 1024
)

const base64URL64 = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"

// VerifiedGameClaim holds the server-computed result of replaying a rich HTML5
// minigame proof against the session's original deterministic seed.
type VerifiedGameClaim struct {
	Game    string
	GroupID string
	Score   int
	Moves   int
}

type gameClaimSession struct {
	UserID    string
	GroupID   string
	Game      string
	Seed      uint32
	CreatedAt time.Time
	ExpiresAt time.Time
	Used      bool
}

var (
	gameClaimMu       sync.Mutex
	gameClaimSessions = make(map[string]*gameClaimSession)
	lastClaimByUser   = make(map[string]time.Time)
)

// SupportedRichGames lists the playable in-bubble HTML5 minigame slugs.
var SupportedRichGames = []string{"2048", "minesweeper", "snake", "tictactoe"}

// NormalizeRichGame maps aliases to canonical rich HTML5 game slugs.
func NormalizeRichGame(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "2048":
		return "2048"
	case "minesweeper", "mine", "ms":
		return "minesweeper"
	case "snake", "ular":
		return "snake"
	case "tictactoe", "ttt":
		return "tictactoe"
	default:
		return ""
	}
}

func minClaimableScore(game string) int {
	switch game {
	case "2048":
		return 64
	case "minesweeper":
		return 50
	case "snake":
		return 20
	case "tictactoe":
		return 10
	default:
		return 10
	}
}

// xorShift32 is a bit-exact deterministic PRNG shared between Go server replay
// and the sandboxed JavaScript HTML5 games (using >>> 0 unsigned 32-bit math).
type xorShift32 struct {
	state uint32
}

func newXorShift32(seed uint32) *xorShift32 {
	if seed == 0 {
		seed = 0x9e3779b9
	}
	return &xorShift32{state: seed}
}

func (r *xorShift32) Next() uint32 {
	x := r.state
	x ^= x << 13
	x ^= x >> 17
	x ^= x << 5
	r.state = x
	return x
}

func (r *xorShift32) Intn(n int) int {
	if n <= 1 {
		return 0
	}
	return int(r.Next() % uint32(n))
}

// PackDirMoves encodes a slice of 2-bit directions (0..3) at 3 moves per
// base64url character, prefixed with "<count>:" for exact length recovery.
func PackDirMoves(moves []uint8) string {
	var b strings.Builder
	b.WriteString(strconv.Itoa(len(moves)))
	b.WriteByte(':')
	for i := 0; i < len(moves); i += 3 {
		var v uint8
		v |= (moves[i] & 3)
		if i+1 < len(moves) {
			v |= (moves[i+1] & 3) << 2
		}
		if i+2 < len(moves) {
			v |= (moves[i+2] & 3) << 4
		}
		b.WriteByte(base64URL64[v])
	}
	return b.String()
}

// UnpackDirMoves decodes "<count>:<base64url>" back into a slice of 2-bit directions.
func UnpackDirMoves(proof string, maxMoves int) ([]uint8, error) {
	parts := strings.SplitN(strings.TrimSpace(proof), ":", 2)
	if len(parts) != 2 {
		return nil, fmt.Errorf("invalid move proof format")
	}
	count, err := strconv.Atoi(parts[0])
	if err != nil || count <= 0 || count > maxMoves {
		return nil, fmt.Errorf("invalid move count (%d)", count)
	}
	encoded := parts[1]
	expectedChars := (count + 2) / 3
	if len(encoded) != expectedChars {
		return nil, fmt.Errorf("corrupted move proof length")
	}
	out := make([]uint8, 0, count)
	for i := 0; i < len(encoded); i++ {
		idx := strings.IndexByte(base64URL64, encoded[i])
		if idx < 0 {
			return nil, fmt.Errorf("invalid character in move proof")
		}
		v := uint8(idx)
		out = append(out, v&3)
		if len(out) < count {
			out = append(out, (v>>2)&3)
		}
		if len(out) < count {
			out = append(out, (v>>4)&3)
		}
	}
	return out, nil
}

// Replay2048 deterministically replays packed 2048 moves (0:L, 1:R, 2:U, 3:D)
// from seed and returns the true server-computed score and valid move count.
func Replay2048(seed uint32, proof string) (int, int, error) {
	moves, err := UnpackDirMoves(proof, 4000)
	if err != nil {
		return 0, 0, err
	}
	rng := newXorShift32(seed)
	var board [16]int

	addTile := func() {
		var empty [16]int
		n := 0
		for i := 0; i < 16; i++ {
			if board[i] == 0 {
				empty[n] = i
				n++
			}
		}
		if n == 0 {
			return
		}
		pos := empty[rng.Intn(n)]
		if rng.Intn(10) == 0 {
			board[pos] = 4
		} else {
			board[pos] = 2
		}
	}

	slideLine := func(line [4]int) ([4]int, int) {
		var vals [4]int
		vn := 0
		for _, v := range line {
			if v != 0 {
				vals[vn] = v
				vn++
			}
		}
		var out [4]int
		oi := 0
		gained := 0
		for i := 0; i < vn; i++ {
			if i+1 < vn && vals[i] == vals[i+1] {
				m := vals[i] * 2
				out[oi] = m
				gained += m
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

	score := 0
	for step, d := range moves {
		prev := board
		for i := 0; i < 4; i++ {
			var idx [4]int
			for j := 0; j < 4; j++ {
				switch d {
				case 0: // left
					idx[j] = i*4 + j
				case 1: // right
					idx[j] = i*4 + (3 - j)
				case 2: // up
					idx[j] = j*4 + i
				case 3: // down
					idx[j] = (3-j)*4 + i
				}
			}
			var line [4]int
			for j := 0; j < 4; j++ {
				line[j] = board[idx[j]]
			}
			nl, gained := slideLine(line)
			score += gained
			for j := 0; j < 4; j++ {
				board[idx[j]] = nl[j]
			}
		}
		if board == prev {
			return 0, step, fmt.Errorf("invalid no-op move at step %d", step+1)
		}
		addTile()
	}
	return score, len(moves), nil
}

// ReplayMinesweeper deterministically replays 5x5 Minesweeper dig moves
// ('a'..'y' -> tile 0..24) from seed and returns the true server-computed score.
func ReplayMinesweeper(seed uint32, proof string) (int, int, error) {
	p := strings.TrimSpace(proof)
	if len(p) == 0 || len(p) > 25 {
		return 0, 0, fmt.Errorf("invalid minesweeper move log")
	}
	rng := newXorShift32(seed)
	var mines [25]bool
	placed := 0
	for placed < 5 {
		x := rng.Intn(25)
		if !mines[x] {
			mines[x] = true
			placed++
		}
	}

	var revealed [25]bool
	score := 0
	safeRevealed := 0
	for i := 0; i < len(p); i++ {
		ch := p[i]
		if ch < 'a' || ch > 'y' {
			return 0, i, fmt.Errorf("invalid tile coordinate in proof")
		}
		idx := int(ch - 'a')
		if revealed[idx] {
			return 0, i, fmt.Errorf("duplicate tile in proof")
		}
		revealed[idx] = true
		if mines[idx] {
			// Game ends on mine; no further moves may follow.
			if i != len(p)-1 {
				return 0, i, fmt.Errorf("moves recorded after hitting a mine")
			}
			break
		}
		safeRevealed++
		score += 10
		if safeRevealed == 20 {
			score += 50
			if i != len(p)-1 {
				return 0, i, fmt.Errorf("moves recorded after board cleared")
			}
			break
		}
	}
	return score, len(p), nil
}

// ReplayTicTacToe deterministically replays up to 5 rounds of Tic-Tac-Toe vs
// the deterministic PRNG bot (rounds separated by '.', player moves '0'..'8').
func ReplayTicTacToe(seed uint32, proof string) (int, int, error) {
	raw := strings.TrimSpace(proof)
	if raw == "" {
		return 0, 0, fmt.Errorf("empty tictactoe move log")
	}
	rounds := strings.Split(raw, ".")
	if len(rounds) > 5 {
		return 0, 0, fmt.Errorf("too many rounds in one session (max 5)")
	}

	rng := newXorShift32(seed)
	winLines := [8][3]int{{0, 1, 2}, {3, 4, 5}, {6, 7, 8}, {0, 3, 6}, {1, 4, 7}, {2, 5, 8}, {0, 4, 8}, {2, 4, 6}}
	checkWin := func(b [9]byte) byte {
		for _, l := range winLines {
			if b[l[0]] != 0 && b[l[0]] == b[l[1]] && b[l[1]] == b[l[2]] {
				return b[l[0]]
			}
		}
		for _, c := range b {
			if c == 0 {
				return 0
			}
		}
		return 'D'
	}

	totalScore := 0
	totalMoves := 0
	for rIdx, rd := range rounds {
		if len(rd) == 0 || len(rd) > 5 {
			return 0, totalMoves, fmt.Errorf("invalid round %d length", rIdx+1)
		}
		var b [9]byte
		var outcome byte
		for i := 0; i < len(rd); i++ {
			ch := rd[i]
			if ch < '0' || ch > '8' {
				return 0, totalMoves, fmt.Errorf("invalid cell in round %d", rIdx+1)
			}
			cell := int(ch - '0')
			if b[cell] != 0 {
				return 0, totalMoves, fmt.Errorf("occupied cell %d in round %d", cell, rIdx+1)
			}
			b[cell] = 'X'
			totalMoves++
			if w := checkWin(b); w != 0 {
				outcome = w
				if i != len(rd)-1 {
					return 0, totalMoves, fmt.Errorf("extra moves after round %d ended", rIdx+1)
				}
				break
			}
			// Bot picks a deterministic empty cell.
			var empties [9]int
			en := 0
			for k := 0; k < 9; k++ {
				if b[k] == 0 {
					empties[en] = k
					en++
				}
			}
			if en > 0 {
				b[empties[rng.Intn(en)]] = 'O'
			}
			if w := checkWin(b); w != 0 {
				outcome = w
				if i != len(rd)-1 {
					return 0, totalMoves, fmt.Errorf("extra moves after bot won round %d", rIdx+1)
				}
				break
			}
		}
		if outcome == 'X' {
			totalScore += 30
		} else if outcome == 'D' {
			totalScore += 10
		}
	}
	if totalScore > 150 {
		totalScore = 150
	}
	return totalScore, totalMoves, nil
}

// ReplaySnake deterministically replays tick-by-tick Snake directions
// (0:L, 1:R, 2:U, 3:D) on the 10x10 board from seed and returns the true score.
func ReplaySnake(seed uint32, proof string) (int, int, error) {
	moves, err := UnpackDirMoves(proof, 3000)
	if err != nil {
		return 0, 0, err
	}
	const sz = 10
	rng := newXorShift32(seed)
	snake := []int{44, 43, 42}
	contains := func(cell int) bool {
		for _, v := range snake {
			if v == cell {
				return true
			}
		}
		return false
	}
	spawnFood := func() int {
		var empty [100]int
		n := 0
		for i := 0; i < sz*sz; i++ {
			if !contains(i) {
				empty[n] = i
				n++
			}
		}
		if n == 0 {
			return -1
		}
		return empty[rng.Intn(n)]
	}

	food := spawnFood()
	curDir := uint8(1) // right
	score := 0
	for step, d := range moves {
		// Prevent illegal 180-degree instant reversal.
		if (curDir == 0 && d == 1) || (curDir == 1 && d == 0) || (curDir == 2 && d == 3) || (curDir == 3 && d == 2) {
			return 0, step, fmt.Errorf("illegal 180-degree turn at tick %d", step+1)
		}
		curDir = d
		h := snake[0]
		r, c := h/sz, h%sz
		switch d {
		case 0:
			c--
		case 1:
			c++
		case 2:
			r--
		case 3:
			r++
		}
		if r < 0 || r >= sz || c < 0 || c >= sz {
			if step != len(moves)-1 {
				return 0, step, fmt.Errorf("moves recorded after wall collision")
			}
			break
		}
		nh := r*sz + c
		if contains(nh) {
			if step != len(moves)-1 {
				return 0, step, fmt.Errorf("moves recorded after self collision")
			}
			break
		}
		snake = append([]int{nh}, snake...)
		if nh == food {
			score += 10
			food = spawnFood()
		} else {
			snake = snake[:len(snake)-1]
		}
	}
	return score, len(moves), nil
}

func randomHexToken(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return strings.ToUpper(hex.EncodeToString(b))
}

func randomNonZeroSeed() uint32 {
	var b [4]byte
	_, _ = rand.Read(b[:])
	s := binary.BigEndian.Uint32(b[:])
	if s == 0 {
		s = 0x9e3779b9
	}
	return s
}

func pruneExpiredGameClaimsLocked(now time.Time) {
	for k, s := range gameClaimSessions {
		if now.After(s.ExpiresAt) || s.Used {
			delete(gameClaimSessions, k)
		}
	}
	for u, ts := range lastClaimByUser {
		if now.Sub(ts) > 10*time.Minute {
			delete(lastClaimByUser, u)
		}
	}
	if len(gameClaimSessions) > maxActiveGameClaims {
		excess := len(gameClaimSessions) - maxActiveGameClaims
		for k := range gameClaimSessions {
			delete(gameClaimSessions, k)
			excess--
			if excess <= 0 {
				break
			}
		}
	}
}

// IssueGameClaimSession registers a one-time deterministic seed session for a
// playable rich HTML5 game card and returns (nonce, seed).
func IssueGameClaimSession(userID, groupID, game string) (nonce string, seed uint32) {
	now := time.Now()
	nonce = randomHexToken(3) // 6 uppercase hex chars
	seed = randomNonZeroSeed()

	gameClaimMu.Lock()
	pruneExpiredGameClaimsLocked(now)
	gameClaimSessions[nonce] = &gameClaimSession{
		UserID:    strings.TrimSpace(userID),
		GroupID:   strings.TrimSpace(groupID),
		Game:      NormalizeRichGame(game),
		Seed:      seed,
		CreatedAt: now,
		ExpiresAt: now.Add(gameClaimTTL),
	}
	gameClaimMu.Unlock()
	return nonce, seed
}

// VerifyAndConsumeGameClaim replays a player's move proof against the server-stored
// deterministic seed to compute the true score (never trusting client numbers),
// enforces anti-farming cooldowns and minimum score thresholds, and consumes the
// one-time session so it cannot be replayed.
func VerifyAndConsumeGameClaim(userID, nonce, proof string) (VerifiedGameClaim, error) {
	return verifyAndConsumeGameClaimAt(userID, nonce, proof, time.Now())
}

func verifyAndConsumeGameClaimAt(userID, nonce, proof string, now time.Time) (VerifiedGameClaim, error) {
	cleanNonce := strings.ToUpper(strings.TrimSpace(nonce))
	cleanProof := strings.TrimSpace(proof)
	cleanUser := strings.TrimSpace(userID)

	if cleanNonce == "" || cleanProof == "" {
		return VerifiedGameClaim{}, fmt.Errorf("missing claim code or move proof")
	}
	if len(cleanProof) > maxProofLength {
		return VerifiedGameClaim{}, fmt.Errorf("move proof too large")
	}

	gameClaimMu.Lock()
	defer gameClaimMu.Unlock()

	sess, ok := gameClaimSessions[cleanNonce]
	if !ok {
		return VerifiedGameClaim{}, fmt.Errorf("claim code expired or not found (start a fresh card game)")
	}
	if now.After(sess.ExpiresAt) {
		delete(gameClaimSessions, cleanNonce)
		return VerifiedGameClaim{}, fmt.Errorf("claim code expired (valid for 30m)")
	}
	if sess.Used {
		return VerifiedGameClaim{}, fmt.Errorf("this game session was already claimed")
	}
	if sess.UserID != "" && cleanUser != "" && sess.UserID != cleanUser {
		return VerifiedGameClaim{}, fmt.Errorf("this claim code belongs to another player")
	}
	if elapsed := now.Sub(sess.CreatedAt); elapsed < gameClaimMinElapsed {
		wait := (gameClaimMinElapsed - elapsed).Round(time.Second)
		if wait < time.Second {
			wait = time.Second
		}
		return VerifiedGameClaim{}, fmt.Errorf("submitted too fast — play a few moves first (wait %s)", wait)
	}
	if cleanUser != "" {
		if last, hasLast := lastClaimByUser[cleanUser]; hasLast && now.Sub(last) < gameClaimCooldown {
			rem := (gameClaimCooldown - now.Sub(last)).Round(time.Second)
			return VerifiedGameClaim{}, fmt.Errorf("claim cooldown active — wait %s before claiming another score", rem)
		}
	}

	var (
		score int
		moves int
		err   error
	)
	switch sess.Game {
	case "2048":
		score, moves, err = Replay2048(sess.Seed, cleanProof)
	case "minesweeper":
		score, moves, err = ReplayMinesweeper(sess.Seed, cleanProof)
	case "tictactoe":
		score, moves, err = ReplayTicTacToe(sess.Seed, cleanProof)
	case "snake":
		score, moves, err = ReplaySnake(sess.Seed, cleanProof)
	default:
		err = fmt.Errorf("unsupported game %q", sess.Game)
	}
	if err != nil {
		return VerifiedGameClaim{}, fmt.Errorf("replay verification failed: %w", err)
	}

	minScore := minClaimableScore(sess.Game)
	if score < minScore {
		return VerifiedGameClaim{}, fmt.Errorf("score %d is below the minimum %d required for %s leaderboard", score, minScore, sess.Game)
	}

	sess.Used = true
	if cleanUser != "" {
		lastClaimByUser[cleanUser] = now
	}
	res := VerifiedGameClaim{
		Game:    sess.Game,
		GroupID: sess.GroupID,
		Score:   score,
		Moves:   moves,
	}
	delete(gameClaimSessions, cleanNonce)
	return res, nil
}

// RenderRichGameHTML produces a self-contained, playable dark-theme HTML5
// minigame card (< 64 KiB) backed by the exact xorshift32 PRNG and compact
// move-log proof verified server-side by VerifyAndConsumeGameClaim.
func RenderRichGameHTML(game, botName, prefix, nonce string, seed uint32, lang string) (string, error) {
	normGame := NormalizeRichGame(game)
	if normGame == "" {
		return "", fmt.Errorf("unsupported rich game %q", game)
	}
	if strings.TrimSpace(botName) == "" {
		botName = "NopeBot"
	}
	if strings.TrimSpace(prefix) == "" {
		prefix = "."
	}
	if seed == 0 {
		seed = 0x9e3779b9
	}

	isID := strings.EqualFold(strings.TrimSpace(lang), "id")
	claimBtn := "🏆 Claim Score"
	newBtn := "🔄 New"
	copiedTxt := "✅ Copied! Paste in chat"
	hintTxt := "Verified move proof — copy & send in chat to save to .leaderboard:"
	if isID {
		claimBtn = "🏆 Klaim Skor"
		newBtn = "🔄 Ulang"
		copiedTxt = "✅ Tersalin! Kirim di chat"
		hintTxt = "Bukti langkah terverifikasi — salin & kirim di chat untuk .leaderboard:"
	}

	// Shared bit-exact xorshift32 PRNG + 3-moves/char packer matching Go's Replay* functions.
	sharedJS := fmt.Sprintf(`const P=%q,N=%q,SEED=%d>>>0,COPIED=%q,B64=%q;let rs=SEED;function resetRng(){rs=SEED}function rng(){let x=rs>>>0;x=(x^((x<<13)>>>0))>>>0;x=(x^(x>>>17))>>>0;x=(x^((x<<5)>>>0))>>>0;rs=x>>>0;return rs}function rnd(n){return n<=1?0:rng()%%n}function packDirs(m){let o=m.length+":";for(let i=0;i<m.length;i+=3){let v=(m[i]&3)|((i+1<m.length?m[i+1]&3:0)<<2)|((i+2<m.length?m[i+2]&3:0)<<4);o+=B64[v]}return o}function showProof(proof){const box=$("cl"),cmd=$("cm");if(!proof){box.style.display="none";return}const txt=P+"claimscore "+N+" "+proof;cmd.textContent=txt;box.style.display="block";if(navigator.clipboard&&navigator.clipboard.writeText){navigator.clipboard.writeText(txt).then(()=>{$("cp").textContent=COPIED}).catch(()=>{})}}$("cp").onclick=()=>{const t=$("cm").textContent;if(navigator.clipboard&&navigator.clipboard.writeText){navigator.clipboard.writeText(t).then(()=>{$("cp").textContent=COPIED}).catch(()=>{})}else{const r=document.createRange();r.selectNodeContents($("cm"));const s=window.getSelection();s.removeAllRanges();s.addRange(r);try{document.execCommand("copy");$("cp").textContent=COPIED}catch(e){}}};`,
		prefix, nonce, seed, copiedTxt, base64URL64)

	var title, bodyHTML, gameJS string
	switch normGame {
	case "2048":
		title = "🔢 2048"
		bodyHTML = `<div class="g2048" id="bd"></div><div class="pad"><div></div><button class="b" id="bu">▲</button><div></div><button class="b" id="bl">◀</button><button class="b" id="bdn">▼</button><button class="b" id="br">▶</button></div>`
		gameJS = `let a,sc=0,mvLog=[];const C={0:"#1f2c34",2:"#2a3942",4:"#354a54",8:"#008069",16:"#00a884",32:"#25d366",64:"#1fa855",128:"#eab308",256:"#f59e0b",512:"#f97316",1024:"#ef4444",2048:"#a855f7"};function add(){let e=[];for(let i=0;i<16;i++)if(!a[i])e.push(i);if(e.length){let p=e[rnd(e.length)];a[p]=rnd(10)===0?4:2}}function slide(r){let v=r.filter(x=>x),o=[];for(let i=0;i<v.length;i++){if(v[i]===v[i+1]){o.push(v[i]*2);sc+=v[i]*2;i++}else o.push(v[i])}while(o.length<4)o.push(0);return o}function mv(d){let prev=a.join(",");for(let i=0;i<4;i++){let idx=[0,1,2,3].map(j=>d===0?i*4+j:d===1?i*4+(3-j):d===2?j*4+i:(3-j)*4+i);let nl=slide(idx.map(k=>a[k]));idx.forEach((k,j)=>a[k]=nl[j])}if(a.join(",")!==prev){mvLog.push(d);add();R()}}function R(){$("sc").textContent=sc;const bd=$("bd");bd.textContent="";a.forEach(v=>{const c=document.createElement("div");c.className="t2";c.style.background=C[v]||"#ec4899";c.textContent=v||"";bd.appendChild(c)})}function init(){resetRng();a=Array(16).fill(0);sc=0;mvLog=[];$("cl").style.display="none";add();add();R()}$("bl").onclick=()=>mv(0);$("br").onclick=()=>mv(1);$("bu").onclick=()=>mv(2);$("bdn").onclick=()=>mv(3);$("nw").onclick=init;$("clb").onclick=()=>{if(mvLog.length>0)showProof(packDirs(mvLog))};init();`
	case "minesweeper":
		title = "💣 Minesweeper 5×5"
		bodyHTML = `<div class="bar2"><button class="b sm" id="fm">⛏️ Dig</button><span id="st">Mines: 5</span></div><div class="gms" id="bd"></div>`
		gameJS = `let m,rv,fl,sc=0,over=false,flag=false,mvLog="";function cnt(r,c){let n=0;for(let dr=-1;dr<=1;dr++)for(let dc=-1;dc<=1;dc++){let nr=r+dr,nc=c+dc;if(nr>=0&&nr<5&&nc>=0&&nc<5&&m[nr*5+nc])n++}return n}function R(){$("sc").textContent=sc;const bd=$("bd");bd.textContent="";for(let i=0;i<25;i++){const b=document.createElement("button");b.className="tms"+(rv[i]?" open":"");if(rv[i]){b.textContent=m[i]?"💥":(cnt(Math.floor(i/5),i%5)||"·")}else if(over&&m[i]){b.textContent="💣"}else if(fl[i]){b.textContent="🚩"}b.onclick=()=>tap(i);bd.appendChild(b)}}function tap(i){if(over||rv[i])return;if(flag){fl[i]=!fl[i];R();return}if(fl[i])return;rv[i]=1;mvLog+=String.fromCharCode(97+i);if(m[i]){over=true;$("st").textContent="💥 Boom!";R();if(sc>0)showProof(mvLog);return}sc+=10;let left=0;for(let k=0;k<25;k++)if(!m[k]&&!rv[k])left++;if(!left){over=true;sc+=50;$("st").textContent="🎉 Cleared!";showProof(mvLog)}R()}function init(){resetRng();m=Array(25).fill(0);rv=Array(25).fill(0);fl=Array(25).fill(0);sc=0;over=false;flag=false;mvLog="";$("cl").style.display="none";$("st").textContent="Mines: 5";$("fm").textContent="⛏️ Dig";let p=0;while(p<5){let x=rnd(25);if(!m[x]){m[x]=1;p++}}R()}$("fm").onclick=()=>{flag=!flag;$("fm").textContent=flag?"🚩 Flag":"⛏️ Dig"};$("nw").onclick=init;$("clb").onclick=()=>{if(mvLog.length>0)showProof(mvLog)};init();`
	case "tictactoe":
		title = "❌⭕ Tic-Tac-Toe"
		bodyHTML = `<div class="bar2"><span id="st">Your turn (X) • Round 1/5</span></div><div class="gttt" id="bd"></div>`
		gameJS = `let a,sc=0,over=false,rounds=[],cur="",rNum=1;const W=[[0,1,2],[3,4,5],[6,7,8],[0,3,6],[1,4,7],[2,5,8],[0,4,8],[2,4,6]];function win(){for(const [x,y,z] of W)if(a[x]&&a[x]===a[y]&&a[y]===a[z])return a[x];return a.every(Boolean)?"D":""}function R(){$("sc").textContent=sc;const bd=$("bd");bd.textContent="";a.forEach((v,i)=>{const b=document.createElement("button");b.className="ttt";b.textContent=v||"";b.onclick=()=>tap(i);bd.appendChild(b)})}function tap(i){if(over||a[i])return;a[i]="X";cur+=String(i);let w=win();if(w){end(w);return}let e=[];a.forEach((v,k)=>{if(!v)e.push(k)});if(e.length){a[e[rnd(e.length)]]="O"}w=win();if(w){end(w);return}R()}function end(w){over=true;rounds.push(cur);cur="";if(w==="X"){sc=Math.min(150,sc+30);$("st").textContent="🎉 You Win! (+30)"}else if(w==="O"){$("st").textContent="🤖 Bot Wins!"}else{sc=Math.min(150,sc+10);$("st").textContent="🤝 Draw! (+10)"}R();if(sc>0)showProof(rounds.join("."))}function nextRound(){if(rounds.length>=5){resetRng();rounds=[];sc=0;rNum=1}else if(over){rNum=rounds.length+1}a=Array(9).fill("");cur="";over=false;$("cl").style.display="none";$("st").textContent="Your turn (X) • Round "+rNum+"/5";R()}$("nw").onclick=nextRound;$("clb").onclick=()=>{if(rounds.length>0)showProof(rounds.join("."))};resetRng();a=Array(9).fill("");R();`
	case "snake":
		title = "🐍 Snake"
		bodyHTML = `<div class="bar2"><span id="st">Tap ▶ to start</span></div><div class="gsnk" id="bd"></div><div class="pad"><div></div><button class="b" id="bu">▲</button><div></div><button class="b" id="bl">◀</button><button class="b" id="bdn">▼</button><button class="b" id="br">▶</button></div>`
		gameJS = `const SZ=10;let sn,dr=1,nxt=1,fd,sc=0,tm=null,over=false,mvLog=[];const OPP={0:1,1:0,2:3,3:2};function sp(){let e=[];for(let i=0;i<SZ*SZ;i++)if(!sn.includes(i))e.push(i);fd=e.length?e[rnd(e.length)]:-1}function R(){$("sc").textContent=sc;const bd=$("bd");bd.textContent="";for(let i=0;i<SZ*SZ;i++){const c=document.createElement("div");c.className="sn"+(i===sn[0]?" hd":sn.includes(i)?" bd":i===fd?" fd":"");bd.appendChild(c)}}function step(){if(over)return;dr=nxt;mvLog.push(dr);const h=sn[0],r=Math.floor(h/SZ),c=h%SZ,nr=r+(dr===2?-1:dr===3?1:0),nc=c+(dr===0?-1:dr===1?1:0);if(nr<0||nr>=SZ||nc<0||nc>=SZ){die();return}const nh=nr*SZ+nc;if(sn.includes(nh)){die();return}sn.unshift(nh);if(nh===fd){sc+=10;sp()}else sn.pop();R()}function die(){over=true;if(tm){clearInterval(tm);tm=null}$("st").textContent="💀 Game Over!";if(sc>0)showProof(packDirs(mvLog))}function go(d){if(over)return;if(OPP[dr]===d)return;nxt=d;if(!tm){$("st").textContent="Playing...";tm=setInterval(step,260)}}function init(){if(tm){clearInterval(tm);tm=null}resetRng();sn=[44,43,42];dr=1;nxt=1;sc=0;over=false;mvLog=[];$("cl").style.display="none";$("st").textContent="Tap arrow to move";sp();R()}$("bl").onclick=()=>go(0);$("br").onclick=()=>go(1);$("bu").onclick=()=>go(2);$("bdn").onclick=()=>go(3);$("nw").onclick=init;$("clb").onclick=()=>{if(mvLog.length>0)showProof(packDirs(mvLog))};init();`
	}

	htmlDoc := `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><style>*{box-sizing:border-box;margin:0;padding:0}body{background:#111b21;color:#e9edef;font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,sans-serif;padding:10px;font-size:13px}.card{background:#131c21;border:1px solid #233138;border-radius:14px;padding:12px}.top{display:flex;align-items:center;justify-content:space-between;margin-bottom:10px}.ttl{font-weight:700;font-size:15px}.sc{background:#00a88422;color:#00a884;border:1px solid #00a88455;border-radius:999px;padding:3px 10px;font-weight:700;font-size:12px}.bar2{display:flex;align-items:center;justify-content:space-between;margin-bottom:8px;color:#8696a0;font-size:12px}.g2048{display:grid;grid-template-columns:repeat(4,1fr);gap:6px;margin-bottom:10px}.t2{aspect-ratio:1;border-radius:8px;display:flex;align-items:center;justify-content:center;font-weight:800;font-size:16px;color:#fff}.gms{display:grid;grid-template-columns:repeat(5,1fr);gap:5px;margin-bottom:10px}.tms{aspect-ratio:1;background:#1f2c34;border:1px solid #2a3942;border-radius:8px;color:#e9edef;font-weight:700;font-size:15px;cursor:pointer}.tms.open{background:#182229;border-color:#233138}.gttt{display:grid;grid-template-columns:repeat(3,1fr);gap:6px;max-width:240px;margin:0 auto 10px}.ttt{aspect-ratio:1;background:#1f2c34;border:1px solid #2a3942;border-radius:10px;color:#fff;font-size:26px;font-weight:800;cursor:pointer}.gsnk{display:grid;grid-template-columns:repeat(10,1fr);gap:2px;background:#0b141a;padding:6px;border-radius:10px;margin-bottom:10px}.sn{aspect-ratio:1;background:#182229;border-radius:3px}.sn.bd{background:#00a884}.sn.hd{background:#25d366}.sn.fd{background:#ef4444;border-radius:999px}.pad{display:grid;grid-template-columns:repeat(3,1fr);gap:6px;max-width:200px;margin:0 auto 10px}.b{background:#1f2c34;color:#e9edef;border:1px solid #2a3942;border-radius:10px;padding:9px;font-size:13px;font-weight:700;cursor:pointer}.b.sm{padding:5px 10px;font-size:12px}.b.pri{background:#00a884;color:#0b141a;border-color:#00a884}.row{display:flex;gap:8px;margin-top:6px}.row .b{flex:1}.cl{display:none;margin-top:10px;background:#182229;border:1px solid #00a88466;border-radius:10px;padding:8px}.clh{font-size:11px;color:#8696a0;margin-bottom:4px}.cm{font-family:ui-monospace,monospace;font-size:11.5px;color:#53bdeb;word-break:break-all;background:#0b141a;padding:6px 8px;border-radius:6px;margin-bottom:6px}</style></head><body><div class="card"><div class="top"><div class="ttl">` + title + `</div><div class="sc">Score: <span id="sc">0</span></div></div>` + bodyHTML + `<div class="row"><button class="b" id="nw">` + newBtn + `</button><button class="b pri" id="clb">` + claimBtn + `</button></div><div class="cl" id="cl"><div class="clh">` + hintTxt + `</div><div class="cm" id="cm"></div><button class="b sm pri" id="cp" style="width:100%">📋 Copy Command</button></div></div><script>const $=id=>document.getElementById(id);` + sharedJS + gameJS + `</script></body></html>`

	if len(htmlDoc) > defaultRichGameLimit {
		return "", fmt.Errorf("rendered HTML game (%d bytes) exceeds 64 KiB cap", len(htmlDoc))
	}
	return htmlDoc, nil
}

// BuildRichGameCardMessage wraps a playable HTML5 game card inside WhatsApp's
// Meta AI BotForwardedMessage -> RichResponseMessage container.
func BuildRichGameCardMessage(game, botName, prefix, nonce string, seed uint32, lang string) (*waE2E.Message, error) {
	htmlDoc, err := RenderRichGameHTML(game, botName, prefix, nonce, seed, lang)
	if err != nil {
		return nil, err
	}
	sections := []map[string]any{
		{
			"__typename": "GenAIUnifiedResponseSection",
			"view_model": map[string]any{
				"__typename": "GenAISingleLayoutViewModel",
				"primitive": map[string]any{
					"__typename":      HTMLPrimitiveFOA,
					"trusted_sources": []string{},
					"payload":         htmlDoc,
				},
			},
		},
	}
	fallback := fmt.Sprintf("🎮 *%s — %s*\nPlay inside WhatsApp or use `%s%s chat` for classic chat mode.", botName, strings.ToUpper(game), prefix, game)
	return wrapBotForwardedRichResponse(sections, fallback, DefaultMetaAIBotJID)
}

// SendRichGameCard sends a playable HTML5 minigame card with rich-fix hydration.
func SendRichGameCard(client *whatsmeow.Client, jid waTypes.JID, game, botName, prefix, nonce string, seed uint32, lang string) (whatsmeow.SendResponse, error) {
	msg, err := BuildRichGameCardMessage(game, botName, prefix, nonce, seed, lang)
	if err != nil {
		return whatsmeow.SendResponse{}, err
	}
	return sendBotForwardedRichWithFix(client, jid, msg)
}
