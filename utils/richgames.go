package utils

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	waTypes "go.mau.fi/whatsmeow/types"
)

const (
	gameClaimTTL         = 30 * time.Minute
	maxActiveGameClaims  = 500
	defaultRichGameLimit = 64 * 1024
)

type gameClaimSession struct {
	UserID    string
	GroupID   string
	Game      string
	Salt      string
	ExpiresAt time.Time
	Used      bool
}

var (
	gameClaimMu       sync.Mutex
	gameClaimSessions = make(map[string]*gameClaimSession)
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

func maxClaimableScore(game string) int {
	switch game {
	case "2048":
		return 131072
	case "minesweeper":
		return 250
	case "snake":
		return 500
	case "tictactoe":
		return 150
	default:
		return 1000
	}
}

// ComputeGameClaimSignature computes a deterministic 8-hex-char FNV-1a 32-bit
// digest shared between Go verification and the sandboxed HTML5 game JS.
func ComputeGameClaimSignature(nonce, game string, score int, salt string) string {
	input := fmt.Sprintf("%s:%s:%d:%s", strings.ToUpper(strings.TrimSpace(nonce)), strings.ToLower(strings.TrimSpace(game)), score, salt)
	var h uint32 = 2166136261
	for i := 0; i < len(input); i++ {
		h ^= uint32(input[i])
		h *= 16777619
	}
	return fmt.Sprintf("%08x", h)
}

func randomHexToken(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return strings.ToUpper(hex.EncodeToString(b))
}

func pruneExpiredGameClaimsLocked(now time.Time) {
	for k, s := range gameClaimSessions {
		if now.After(s.ExpiresAt) || s.Used {
			delete(gameClaimSessions, k)
		}
	}
	if len(gameClaimSessions) > maxActiveGameClaims {
		// Evict oldest arbitrary entries to keep memory bounded.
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

// IssueGameClaimSession registers a one-time claimable score session for a
// playable rich HTML5 game card and returns (nonce, salt).
func IssueGameClaimSession(userID, groupID, game string) (nonce, salt string) {
	now := time.Now()
	nonce = randomHexToken(3) // 6 uppercase hex chars
	salt = randomHexToken(4)  // 8 uppercase hex chars

	gameClaimMu.Lock()
	pruneExpiredGameClaimsLocked(now)
	gameClaimSessions[nonce] = &gameClaimSession{
		UserID:    strings.TrimSpace(userID),
		GroupID:   strings.TrimSpace(groupID),
		Game:      NormalizeRichGame(game),
		Salt:      salt,
		ExpiresAt: now.Add(gameClaimTTL),
	}
	gameClaimMu.Unlock()
	return nonce, salt
}

// VerifyAndConsumeGameClaim validates a `.claimscore <game> <score> <nonce>-<sig>`
// submission, marks the session as used (preventing replays), and returns the
// originating groupID so scores credit the right leaderboard.
func VerifyAndConsumeGameClaim(userID, game string, score int, token string) (string, error) {
	normGame := NormalizeRichGame(game)
	if normGame == "" {
		return "", fmt.Errorf("unknown game %q", game)
	}
	if score <= 0 || score > maxClaimableScore(normGame) {
		return "", fmt.Errorf("invalid score %d for %s (allowed 1..%d)", score, normGame, maxClaimableScore(normGame))
	}

	parts := strings.SplitN(strings.TrimSpace(token), "-", 2)
	if len(parts) != 2 {
		return "", fmt.Errorf("invalid claim token format (expected NONCE-SIG)")
	}
	nonce := strings.ToUpper(strings.TrimSpace(parts[0]))
	sig := strings.ToLower(strings.TrimSpace(parts[1]))

	now := time.Now()
	gameClaimMu.Lock()
	defer gameClaimMu.Unlock()

	sess, ok := gameClaimSessions[nonce]
	if !ok {
		return "", fmt.Errorf("claim code expired or not found (start a fresh card game)")
	}
	if now.After(sess.ExpiresAt) {
		delete(gameClaimSessions, nonce)
		return "", fmt.Errorf("claim code expired (valid for 30m)")
	}
	if sess.Used {
		return "", fmt.Errorf("this game score was already claimed")
	}
	if sess.Game != normGame {
		return "", fmt.Errorf("claim code belongs to %s, not %s", sess.Game, normGame)
	}
	if sess.UserID != "" && strings.TrimSpace(userID) != "" && sess.UserID != strings.TrimSpace(userID) {
		return "", fmt.Errorf("this claim code belongs to another player")
	}

	expected := ComputeGameClaimSignature(nonce, normGame, score, sess.Salt)
	if sig != expected {
		return "", fmt.Errorf("invalid claim signature")
	}

	sess.Used = true
	groupID := sess.GroupID
	delete(gameClaimSessions, nonce)
	return groupID, nil
}

// RenderRichGameHTML produces a self-contained, playable dark-theme HTML5
// minigame card (< 64 KiB) with a built-in signed Leaderboard Claim box.
func RenderRichGameHTML(game, botName, prefix, nonce, salt, lang string) (string, error) {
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

	isID := strings.EqualFold(strings.TrimSpace(lang), "id")
	claimBtn := "🏆 Claim Score"
	newBtn := "🔄 New"
	copiedTxt := "✅ Copied! Paste in chat"
	hintTxt := "Copy & send this command in chat to save to .leaderboard:"
	if isID {
		claimBtn = "🏆 Klaim Skor"
		newBtn = "🔄 Ulang"
		copiedTxt = "✅ Tersalin! Kirim di chat"
		hintTxt = "Salin & kirim perintah ini di chat untuk masuk .leaderboard:"
	}

	// Shared FNV-1a claim helper matching ComputeGameClaimSignature in Go.
	claimJS := fmt.Sprintf(`const P=%q,G=%q,N=%q,K=%q,COPIED=%q;function sig(sc){let s=N+":"+G+":"+sc+":"+K,h=2166136261>>>0;for(let i=0;i<s.length;i++){h^=s.charCodeAt(i);h=Math.imul(h,16777619)>>>0}return h.toString(16).padStart(8,"0")}function showClaim(sc){const box=$("cl"),cmd=$("cm");if(sc<=0){box.style.display="none";return}const txt=P+"claimscore "+G+" "+sc+" "+N+"-"+sig(sc);cmd.textContent=txt;box.style.display="block";if(navigator.clipboard&&navigator.clipboard.writeText){navigator.clipboard.writeText(txt).then(()=>{$("cp").textContent=COPIED}).catch(()=>{})}}$("cp").onclick=()=>{const t=$("cm").textContent;if(navigator.clipboard&&navigator.clipboard.writeText){navigator.clipboard.writeText(t).then(()=>{$("cp").textContent=COPIED}).catch(()=>{})}else{const r=document.createRange();r.selectNodeContents($("cm"));const s=window.getSelection();s.removeAllRanges();s.addRange(r);try{document.execCommand("copy");$("cp").textContent=COPIED}catch(e){}}};`,
		prefix, normGame, nonce, salt, copiedTxt)

	var title, bodyHTML, gameJS string
	switch normGame {
	case "2048":
		title = "🔢 2048"
		bodyHTML = `<div class="g2048" id="bd"></div><div class="pad"><div></div><button class="b" id="bu">▲</button><div></div><button class="b" id="bl">◀</button><button class="b" id="bdn">▼</button><button class="b" id="br">▶</button></div>`
		gameJS = `let a,sc=0;const C={0:"#1f2c34",2:"#2a3942",4:"#354a54",8:"#008069",16:"#00a884",32:"#25d366",64:"#1fa855",128:"#eab308",256:"#f59e0b",512:"#f97316",1024:"#ef4444",2048:"#a855f7"};function add(){let e=[];for(let i=0;i<16;i++)if(!a[i])e.push(i);if(e.length)a[e[Math.floor(Math.random()*e.length)]]=Math.random()<.1?4:2}function slide(r){let v=r.filter(x=>x),o=[];for(let i=0;i<v.length;i++){if(v[i]===v[i+1]){o.push(v[i]*2);sc+=v[i]*2;i++}else o.push(v[i])}while(o.length<4)o.push(0);return o}function mv(d){let prev=a.join(",");for(let i=0;i<4;i++){let idx=[0,1,2,3].map(j=>d===0?i*4+j:d===1?i*4+(3-j):d===2?j*4+i:(3-j)*4+i);let nl=slide(idx.map(k=>a[k]));idx.forEach((k,j)=>a[k]=nl[j])}if(a.join(",")!==prev){add();R()}}function R(){$("sc").textContent=sc;const bd=$("bd");bd.textContent="";a.forEach(v=>{const c=document.createElement("div");c.className="t2";c.style.background=C[v]||"#ec4899";c.textContent=v||"";bd.appendChild(c)})}function init(){a=Array(16).fill(0);sc=0;$("cl").style.display="none";add();add();R()}$("bl").onclick=()=>mv(0);$("br").onclick=()=>mv(1);$("bu").onclick=()=>mv(2);$("bdn").onclick=()=>mv(3);$("nw").onclick=init;$("clb").onclick=()=>showClaim(sc);init();`
	case "minesweeper":
		title = "💣 Minesweeper 5×5"
		bodyHTML = `<div class="bar2"><button class="b sm" id="fm">⛏️ Dig</button><span id="st">Mines: 5</span></div><div class="gms" id="bd"></div>`
		gameJS = `let m,rv,fl,sc=0,over=false,flag=false;function cnt(r,c){let n=0;for(let dr=-1;dr<=1;dr++)for(let dc=-1;dc<=1;dc++){let nr=r+dr,nc=c+dc;if(nr>=0&&nr<5&&nc>=0&&nc<5&&m[nr*5+nc])n++}return n}function R(){$("sc").textContent=sc;const bd=$("bd");bd.textContent="";for(let i=0;i<25;i++){const b=document.createElement("button");b.className="tms"+(rv[i]?" open":"");if(rv[i]){b.textContent=m[i]?"💥":(cnt(Math.floor(i/5),i%5)||"·")}else if(over&&m[i]){b.textContent="💣"}else if(fl[i]){b.textContent="🚩"}b.onclick=()=>tap(i);bd.appendChild(b)}}function tap(i){if(over||rv[i])return;if(flag){fl[i]=!fl[i];R();return}if(fl[i])return;rv[i]=1;if(m[i]){over=true;$("st").textContent="💥 Boom!";R();showClaim(sc);return}sc+=10;let left=0;for(let k=0;k<25;k++)if(!m[k]&&!rv[k])left++;if(!left){over=true;sc+=50;$("st").textContent="🎉 Cleared!";showClaim(sc)}R()}function init(){m=Array(25).fill(0);rv=Array(25).fill(0);fl=Array(25).fill(0);sc=0;over=false;flag=false;$("cl").style.display="none";$("st").textContent="Mines: 5";$("fm").textContent="⛏️ Dig";let p=0;while(p<5){let x=Math.floor(Math.random()*25);if(!m[x]){m[x]=1;p++}}R()}$("fm").onclick=()=>{flag=!flag;$("fm").textContent=flag?"🚩 Flag":"⛏️ Dig"};$("nw").onclick=init;$("clb").onclick=()=>showClaim(sc);init();`
	case "tictactoe":
		title = "❌⭕ Tic-Tac-Toe"
		bodyHTML = `<div class="bar2"><span id="st">Your turn (X)</span></div><div class="gttt" id="bd"></div>`
		gameJS = `let a,sc=0,over=false;const W=[[0,1,2],[3,4,5],[6,7,8],[0,3,6],[1,4,7],[2,5,8],[0,4,8],[2,4,6]];function win(){for(const [x,y,z] of W)if(a[x]&&a[x]===a[y]&&a[y]===a[z])return a[x];return a.every(Boolean)?"D":""}function R(){$("sc").textContent=sc;const bd=$("bd");bd.textContent="";a.forEach((v,i)=>{const b=document.createElement("button");b.className="ttt";b.textContent=v||"";b.onclick=()=>tap(i);bd.appendChild(b)})}function tap(i){if(over||a[i])return;a[i]="X";let w=win();if(w){end(w);return}let e=[];a.forEach((v,k)=>{if(!v)e.push(k)});if(e.length){a[e[Math.floor(Math.random()*e.length)]]="O"}w=win();if(w){end(w);return}R()}function end(w){over=true;if(w==="X"){sc=Math.min(150,sc+30);$("st").textContent="🎉 You Win! (+30)";showClaim(sc)}else if(w==="O"){$("st").textContent="🤖 Bot Wins!"}else{sc=Math.min(150,sc+10);$("st").textContent="🤝 Draw! (+10)";showClaim(sc)}R()}function init(){a=Array(9).fill("");over=false;$("st").textContent="Your turn (X)";R()}$("nw").onclick=init;$("clb").onclick=()=>showClaim(sc);init();`
	case "snake":
		title = "🐍 Snake"
		bodyHTML = `<div class="bar2"><span id="st">Tap ▶ to start</span></div><div class="gsnk" id="bd"></div><div class="pad"><div></div><button class="b" id="bu">▲</button><div></div><button class="b" id="bl">◀</button><button class="b" id="bdn">▼</button><button class="b" id="br">▶</button></div>`
		gameJS = `const SZ=10;let sn,dr,fd,sc=0,tm=null,over=false;function sp(){let e=[];for(let i=0;i<SZ*SZ;i++)if(!sn.includes(i))e.push(i);fd=e.length?e[Math.floor(Math.random()*e.length)]:-1}function R(){$("sc").textContent=sc;const bd=$("bd");bd.textContent="";for(let i=0;i<SZ*SZ;i++){const c=document.createElement("div");c.className="sn"+(i===sn[0]?" hd":sn.includes(i)?" bd":i===fd?" fd":"");bd.appendChild(c)}}function step(){if(over)return;const h=sn[0],r=Math.floor(h/SZ),c=h%SZ,nr=r+dr[0],nc=c+dr[1];if(nr<0||nr>=SZ||nc<0||nc>=SZ){die();return}const nh=nr*SZ+nc;if(sn.includes(nh)){die();return}sn.unshift(nh);if(nh===fd){sc+=10;sp()}else sn.pop();R()}function die(){over=true;if(tm){clearInterval(tm);tm=null}$("st").textContent="💀 Game Over!";showClaim(sc)}function go(r,c){if(over)return;if(dr[0]===-r&&dr[1]===-c)return;dr=[r,c];if(!tm){$("st").textContent="Playing...";tm=setInterval(step,260)}}function init(){if(tm){clearInterval(tm);tm=null}sn=[44,43,42];dr=[0,1];sc=0;over=false;$("cl").style.display="none";$("st").textContent="Tap arrow to move";sp();R()}$("bu").onclick=()=>go(-1,0);$("bdn").onclick=()=>go(1,0);$("bl").onclick=()=>go(0,-1);$("br").onclick=()=>go(0,1);$("nw").onclick=init;$("clb").onclick=()=>showClaim(sc);init();`
	}

	htmlDoc := `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><style>*{box-sizing:border-box;margin:0;padding:0}body{background:#111b21;color:#e9edef;font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,sans-serif;padding:10px;font-size:13px}.card{background:#131c21;border:1px solid #233138;border-radius:14px;padding:12px}.top{display:flex;align-items:center;justify-content:space-between;margin-bottom:10px}.ttl{font-weight:700;font-size:15px}.sc{background:#00a88422;color:#00a884;border:1px solid #00a88455;border-radius:999px;padding:3px 10px;font-weight:700;font-size:12px}.bar2{display:flex;align-items:center;justify-content:space-between;margin-bottom:8px;color:#8696a0;font-size:12px}.g2048{display:grid;grid-template-columns:repeat(4,1fr);gap:6px;margin-bottom:10px}.t2{aspect-ratio:1;border-radius:8px;display:flex;align-items:center;justify-content:center;font-weight:800;font-size:16px;color:#fff}.gms{display:grid;grid-template-columns:repeat(5,1fr);gap:5px;margin-bottom:10px}.tms{aspect-ratio:1;background:#1f2c34;border:1px solid #2a3942;border-radius:8px;color:#e9edef;font-weight:700;font-size:15px;cursor:pointer}.tms.open{background:#182229;border-color:#233138}.gttt{display:grid;grid-template-columns:repeat(3,1fr);gap:6px;max-width:240px;margin:0 auto 10px}.ttt{aspect-ratio:1;background:#1f2c34;border:1px solid #2a3942;border-radius:10px;color:#fff;font-size:26px;font-weight:800;cursor:pointer}.gsnk{display:grid;grid-template-columns:repeat(10,1fr);gap:2px;background:#0b141a;padding:6px;border-radius:10px;margin-bottom:10px}.sn{aspect-ratio:1;background:#182229;border-radius:3px}.sn.bd{background:#00a884}.sn.hd{background:#25d366}.sn.fd{background:#ef4444;border-radius:999px}.pad{display:grid;grid-template-columns:repeat(3,1fr);gap:6px;max-width:200px;margin:0 auto 10px}.b{background:#1f2c34;color:#e9edef;border:1px solid #2a3942;border-radius:10px;padding:9px;font-size:13px;font-weight:700;cursor:pointer}.b.sm{padding:5px 10px;font-size:12px}.b.pri{background:#00a884;color:#0b141a;border-color:#00a884}.row{display:flex;gap:8px;margin-top:6px}.row .b{flex:1}.cl{display:none;margin-top:10px;background:#182229;border:1px solid #00a88466;border-radius:10px;padding:8px}.clh{font-size:11px;color:#8696a0;margin-bottom:4px}.cm{font-family:ui-monospace,monospace;font-size:11.5px;color:#53bdeb;word-break:break-all;background:#0b141a;padding:6px 8px;border-radius:6px;margin-bottom:6px}</style></head><body><div class="card"><div class="top"><div class="ttl">` + title + `</div><div class="sc">Score: <span id="sc">0</span></div></div>` + bodyHTML + `<div class="row"><button class="b" id="nw">` + newBtn + `</button><button class="b pri" id="clb">` + claimBtn + `</button></div><div class="cl" id="cl"><div class="clh">` + hintTxt + `</div><div class="cm" id="cm"></div><button class="b sm pri" id="cp" style="width:100%">📋 Copy Command</button></div></div><script>const $=id=>document.getElementById(id);` + claimJS + gameJS + `</script></body></html>`

	if len(htmlDoc) > defaultRichGameLimit {
		return "", fmt.Errorf("rendered HTML game (%d bytes) exceeds 64 KiB cap", len(htmlDoc))
	}
	return htmlDoc, nil
}

// BuildRichGameCardMessage wraps a playable HTML5 game card inside WhatsApp's
// Meta AI BotForwardedMessage -> RichResponseMessage container.
func BuildRichGameCardMessage(game, botName, prefix, nonce, salt, lang string) (*waE2E.Message, error) {
	htmlDoc, err := RenderRichGameHTML(game, botName, prefix, nonce, salt, lang)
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
func SendRichGameCard(client *whatsmeow.Client, jid waTypes.JID, game, botName, prefix, nonce, salt, lang string) (whatsmeow.SendResponse, error) {
	msg, err := BuildRichGameCardMessage(game, botName, prefix, nonce, salt, lang)
	if err != nil {
		return whatsmeow.SendResponse{}, err
	}
	return sendBotForwardedRichWithFix(client, jid, msg)
}
