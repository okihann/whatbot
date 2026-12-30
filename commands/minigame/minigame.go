package minigame

import (
	"fmt"
	"math/rand"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"bot/ai"
	"bot/config"
	db "bot/databases"
	"bot/handlers"
	"bot/i18n"
	"bot/types"
	"bot/utils"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types/events"
)

type miniSession struct {
	Kind      string
	Board2048 [4][4]int
	Score     int
	// Minesweeper 5x5
	Mines    [25]bool
	Revealed [25]bool
	Expires  time.Time
}

var (
	miniMu       sync.Mutex
	miniSessions = map[string]*miniSession{}
)

func init() {
	handlers.RegisterInteractiveSessionHandler(handleMiniReply)

	cmds := []types.Command{
		{Name: "minigame", Category: "games", RequiresWeb: true, Description: "Open the NopeBot Web Arcade hub (12 playable HTML5 games + in-chat boards).", Execute: cmdArcade("snake")},
		{Name: "cardgame", Aliases: []string{"htmlgame", "bubblegame"}, Category: "games", Description: "Play a rich HTML5 minigame inside a WhatsApp bubble with verified .leaderboard score claiming! Usage: .cardgame [2048|minesweeper|snake|tictactoe]", Usage: ".cardgame [2048|minesweeper|snake|tictactoe]", Execute: cmdCardGame},
		{Name: "claimscore", Aliases: []string{"submitscore", "cscore"}, Category: "games", Description: "Submit a verified move proof from a rich HTML5 card game onto .leaderboard. Usage: .claimscore <token> <proof>", Usage: ".claimscore <token> <proof>", Execute: cmdClaimScore},
		{Name: "2048", Category: "games", Description: "Play 2048 inside a WhatsApp bubble card (or `.2048 chat` for chat buttons).", Execute: cmd2048},
		{Name: "minesweeper", Category: "games", Description: "Play 5x5 Minesweeper inside a WhatsApp bubble card (or `.minesweeper chat` for chat mode).", Execute: cmdMinesweeper},
		{Name: "sudoku", Category: "games", RequiresWeb: true, Description: "Play Sudoku in the Web Arcade.", Execute: cmdArcade("sudoku")},
		{Name: "snake", Category: "games", Description: "Play Snake inside a WhatsApp bubble card (or Web Arcade when `.web on`).", Execute: cmdSnake},
		{Name: "tetris", Category: "games", RequiresWeb: true, Description: "Play Tetris in the Web Arcade.", Execute: cmdArcade("tetris")},
		{Name: "flappybird", Category: "games", RequiresWeb: true, Description: "Play Flappy Bird in the Web Arcade.", Execute: cmdArcade("flappybird")},
		{Name: "breakout", Category: "games", RequiresWeb: true, Description: "Play Breakout in the Web Arcade.", Execute: cmdArcade("breakout")},
		{Name: "dinorun", Category: "games", RequiresWeb: true, Description: "Play Dino Run in the Web Arcade.", Execute: cmdArcade("dinorun")},
		{Name: "frogger", Category: "games", RequiresWeb: true, Description: "Play Frogger in the Web Arcade.", Execute: cmdArcade("frogger")},
		{Name: "galaga", Category: "games", RequiresWeb: true, Description: "Play Galaga in the Web Arcade.", Execute: cmdArcade("galaga")},
		{Name: "pacman", Category: "games", RequiresWeb: true, Description: "Play Pacman in the Web Arcade.", Execute: cmdArcade("pacman")},
		{Name: "racing", Category: "games", RequiresWeb: true, Description: "Play Racing in the Web Arcade.", Execute: cmdArcade("racing")},
	}
	for _, c := range cmds {
		handlers.RegisterCommand(c)
	}
}

func arcadeURL(slug, user, group string) string {
	base := "http://localhost" + ai.AppConfig.ServerPort
	if dom := strings.TrimSpace(os.Getenv("NGROK_DOMAIN")); dom != "" {
		if !strings.HasPrefix(dom, "http") {
			base = "https://" + dom
		} else {
			base = strings.TrimRight(dom, "/")
		}
	}
	return fmt.Sprintf("%s/games/%s?user=%s&group=%s", base, slug, user, group)
}

var (
	buttons2048 = []utils.QuickReply{
		{ID: "w", Text: "⬆️ Up"},
		{ID: "a", Text: "⬅️ Left"},
		{ID: "s", Text: "⬇️ Down"},
		{ID: "d", Text: "➡️ Right"},
		{ID: "stop", Text: "🛑 Stop"},
	}
	buttonsMinesweeper = []utils.QuickReply{
		{ID: "stop", Text: "🛑 Stop"},
	}
)

func cmdArcade(slug string) func(*whatsmeow.Client, *events.Message, []string) {
	return func(client *whatsmeow.Client, msg *events.Message, args []string) {
		uid := utils.ResolvePhoneNumber(client, msg.Info.Sender, msg.Info.SenderAlt)
		gid := ""
		if msg.Info.IsGroup {
			gid = msg.Info.Chat.ToNonAD().String()
		}
		link := arcadeURL(slug, uid, gid)
		utils.SendInteractiveButtonsOrText(
			client, msg.Info.Chat,
			"🕹️ NopeBot Arcade — "+handlers.Title(slug),
			fmt.Sprintf("Play directly in your browser (scores auto-save to `.leaderboard`):\n%s\n\n_Available games: 2048, Breakout, DinoRun, FlappyBird, Frogger, Galaga, Minesweeper, Pacman, Racing, Snake, Sudoku, Tetris._", link),
			"NopeBot Arcade",
			[]utils.InteractiveButton{
				{Name: "cta_url", DisplayText: "🕹️ Open " + handlers.Title(slug), URL: link},
				{Name: "quick_reply", DisplayText: "🏆 Leaderboard", ID: ".leaderboard"},
			},
		)
	}
}

// Slide2048Row merges a single 4-cell 2048 row to the left and returns (newRow, gainedScore).
func Slide2048Row(row [4]int) ([4]int, int) {
	var vals []int
	for _, v := range row {
		if v != 0 {
			vals = append(vals, v)
		}
	}
	gained := 0
	var out [4]int
	idx := 0
	for i := 0; i < len(vals); i++ {
		if i+1 < len(vals) && vals[i] == vals[i+1] {
			merged := vals[i] * 2
			out[idx] = merged
			gained += merged
			idx++
			i++
		} else {
			out[idx] = vals[i]
			idx++
		}
	}
	return out, gained
}

func addTile2048(b *[4][4]int) {
	var empty [][2]int
	for r := 0; r < 4; r++ {
		for c := 0; c < 4; c++ {
			if b[r][c] == 0 {
				empty = append(empty, [2]int{r, c})
			}
		}
	}
	if len(empty) == 0 {
		return
	}
	p := empty[rand.Intn(len(empty))]
	v := 2
	if rand.Intn(10) == 0 {
		v = 4
	}
	b[p[0]][p[1]] = v
}

func render2048(b [4][4]int, score int) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "🔢 *2048* (Score: `%d`)\n```\n", score)
	for r := 0; r < 4; r++ {
		for c := 0; c < 4; c++ {
			if b[r][c] == 0 {
				sb.WriteString("   . ")
			} else {
				fmt.Fprintf(&sb, "%4d ", b[r][c])
			}
		}
		sb.WriteByte('\n')
	}
	sb.WriteString("```\nTap a direction button or reply `w`/`a`/`s`/`d` or `stop`.")
	return sb.String()
}

func launchRichCardGame(client *whatsmeow.Client, msg *events.Message, slug string) error {
	conf, _ := config.LoadConfig()
	botName := "NopeBot"
	prefix := "."
	if conf != nil {
		if strings.TrimSpace(conf.Settings.BotName) != "" {
			botName = conf.Settings.BotName
		}
		if strings.TrimSpace(conf.Settings.Prefix) != "" {
			prefix = conf.Settings.Prefix
		}
	}
	uid := utils.ResolvePhoneNumber(client, msg.Info.Sender, msg.Info.SenderAlt)
	gid := ""
	if msg.Info.IsGroup {
		gid = msg.Info.Chat.ToNonAD().String()
	}
	lang := i18n.ResolveLang(client, msg)
	nonce, seed := utils.IssueGameClaimSession(uid, gid, slug)
	_, err := utils.SendRichGameCard(client, msg.Info.Chat, slug, botName, prefix, nonce, seed, lang)
	return err
}

func cmdSnake(client *whatsmeow.Client, msg *events.Message, args []string) {
	mode := strings.ToLower(strings.TrimSpace(strings.Join(args, " ")))
	if (mode == "web" || mode == "arcade") && ai.IsWebServerRunning() {
		cmdArcade("snake")(client, msg, args)
		return
	}
	if err := launchRichCardGame(client, msg, "snake"); err == nil {
		return
	}
	if ai.IsWebServerRunning() {
		cmdArcade("snake")(client, msg, args)
		return
	}
	utils.SendReply(client, msg.Info.Chat, "❌ Could not send the Snake bubble card. Enable `.web on` to use the Web Arcade fallback.")
}

func cmdCardGame(client *whatsmeow.Client, msg *events.Message, args []string) {
	raw := strings.ToLower(strings.TrimSpace(strings.Join(args, " ")))
	if raw == "" {
		utils.SendQuickButtonsOrText(
			client, msg.Info.Chat,
			"🎮 Playable Bubble Minigames",
			"Pick a minigame below to play directly inside a WhatsApp bubble (zero chat spam + server-verified `.claimscore` for `.leaderboard`!):",
			"Rich HTML5 Arcade",
			[]utils.QuickReply{
				{ID: ".cardgame 2048", Text: "🔢 2048"},
				{ID: ".cardgame minesweeper", Text: "💣 Minesweeper"},
				{ID: ".cardgame snake", Text: "🐍 Snake"},
				{ID: ".cardgame tictactoe", Text: "❌⭕ Tic-Tac-Toe"},
			},
		)
		return
	}
	slug := utils.NormalizeRichGame(raw)
	if slug == "" {
		utils.SendReply(client, msg.Info.Chat, "⚠️ Available bubble games: `2048`, `minesweeper`, `snake`, `tictactoe`.\nExample: `.cardgame 2048`")
		return
	}
	if err := launchRichCardGame(client, msg, slug); err != nil {
		utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("❌ Failed to send `%s` rich game card: %v\n_Tip: Try `.%s chat` for chat mode._", slug, err, slug))
	}
}

func cmdClaimScore(client *whatsmeow.Client, msg *events.Message, args []string) {
	fields := strings.Fields(strings.Join(args, " "))
	if len(fields) < 2 {
		utils.SendReply(client, msg.Info.Chat, "🏆 Usage: `.claimscore <token> <proof>`\n_(Tap *Claim Score* inside a `.cardgame` bubble to copy your verified move proof — scores are replayed and computed on the server.)_")
		return
	}
	uid := utils.ResolvePhoneNumber(client, msg.Info.Sender, msg.Info.SenderAlt)
	claim, verifyErr := utils.VerifyAndConsumeGameClaim(uid, fields[0], fields[1])
	if verifyErr != nil {
		utils.SendReply(client, msg.Info.Chat, "❌ Could not verify score: "+verifyErr.Error())
		return
	}

	// Scale leaderboard points & coins fairly across games from the server-replayed score.
	pts := int64(claim.Score)
	if claim.Game == "2048" {
		pts = max(int64(10), int64(claim.Score)/20)
	}
	if pts > 250 {
		pts = 250
	}
	coins := max(int64(5), pts/2)

	if store := db.GetBotStore(); store != nil {
		groupID := claim.GroupID
		if groupID == "" && msg.Info.IsGroup {
			groupID = msg.Info.Chat.ToNonAD().String()
		}
		_ = store.RecordGameResult(uid, groupID, claim.Game, true, false, pts)
		_, _ = store.AddBalance(uid, coins, "CardGame verified score: "+claim.Game)
	}

	utils.SendQuickButtonsOrText(
		client, msg.Info.Chat, "",
		fmt.Sprintf("🏆 *Verified Score Claimed!*\n• Game: *%s* (`%d` moves replayed)\n• Verified Score: `%d`\n• Leaderboard: `+%d pts` | Coins: `+%d`", handlers.Title(claim.Game), claim.Moves, claim.Score, pts, coins),
		"NopeBot Leaderboard",
		[]utils.QuickReply{
			{ID: ".leaderboard", Text: "🏆 Leaderboard"},
			{ID: ".cardgame " + claim.Game, Text: "🔄 Play Again"},
		},
	)
}

func cmd2048(client *whatsmeow.Client, msg *events.Message, args []string) {
	mode := strings.ToLower(strings.TrimSpace(strings.Join(args, " ")))
	if mode != "chat" && mode != "text" {
		if err := launchRichCardGame(client, msg, "2048"); err == nil {
			return
		}
	}

	s := &miniSession{Kind: "2048", Expires: time.Now().Add(10 * time.Minute)}
	addTile2048(&s.Board2048)
	addTile2048(&s.Board2048)
	miniMu.Lock()
	miniSessions[msg.Info.Chat.ToNonAD().String()] = s
	miniMu.Unlock()

	out := render2048(s.Board2048, 0)
	if ai.IsWebServerRunning() {
		uid := utils.ResolvePhoneNumber(client, msg.Info.Sender, msg.Info.SenderAlt)
		gid := ""
		if msg.Info.IsGroup {
			gid = msg.Info.Chat.ToNonAD().String()
		}
		out += "\n🌐 Web version: " + arcadeURL("2048", uid, gid)
	}
	utils.SendQuickButtonsOrText(client, msg.Info.Chat, "", out, "2048 MiniGame", buttons2048)
}

func cmdMinesweeper(client *whatsmeow.Client, msg *events.Message, args []string) {
	mode := strings.ToLower(strings.TrimSpace(strings.Join(args, " ")))
	if mode != "chat" && mode != "text" {
		if err := launchRichCardGame(client, msg, "minesweeper"); err == nil {
			return
		}
	}

	s := &miniSession{Kind: "minesweeper", Expires: time.Now().Add(10 * time.Minute)}
	placed := 0
	for placed < 5 {
		p := rand.Intn(25)
		if !s.Mines[p] {
			s.Mines[p] = true
			placed++
		}
	}
	miniMu.Lock()
	miniSessions[msg.Info.Chat.ToNonAD().String()] = s
	miniMu.Unlock()
	utils.SendQuickButtonsOrText(client, msg.Info.Chat, "", renderMinesweeper(s, false)+"\nReply `row,col` (1-5, e.g. `2,3`) or tap Stop.", "Minesweeper 5x5", buttonsMinesweeper)
}

func countMines(s *miniSession, r, c int) int {
	n := 0
	for dr := -1; dr <= 1; dr++ {
		for dc := -1; dc <= 1; dc++ {
			nr, nc := r+dr, c+dc
			if nr >= 0 && nr < 5 && nc >= 0 && nc < 5 && s.Mines[nr*5+nc] {
				n++
			}
		}
	}
	return n
}

func renderMinesweeper(s *miniSession, showMines bool) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "💣 *Minesweeper 5x5* (Score: `%d`)\n   1  2  3  4  5\n", s.Score)
	for r := 0; r < 5; r++ {
		fmt.Fprintf(&sb, "%d ", r+1)
		for c := 0; c < 5; c++ {
			i := r*5 + c
			if s.Revealed[i] {
				if s.Mines[i] {
					sb.WriteString("💥 ")
				} else {
					sb.WriteString(strconv.Itoa(countMines(s, r, c)) + "️⃣ ")
				}
			} else if showMines && s.Mines[i] {
				sb.WriteString("💣 ")
			} else {
				sb.WriteString("⬜ ")
			}
		}
		sb.WriteByte('\n')
	}
	return sb.String()
}

func handleMiniReply(client *whatsmeow.Client, msg *events.Message) bool {
	if msg == nil || msg.Info.IsFromMe {
		return false
	}
	text := strings.ToLower(strings.TrimSpace(utils.GetTextFromMessage(msg.Message)))
	if text == "" || strings.HasPrefix(text, ".") || strings.HasPrefix(text, "/") {
		return false
	}
	key := msg.Info.Chat.ToNonAD().String()
	miniMu.Lock()
	s, ok := miniSessions[key]
	if ok && time.Now().After(s.Expires) {
		delete(miniSessions, key)
		ok = false
	}
	miniMu.Unlock()
	if !ok || s == nil {
		return false
	}

	if text == "stop" || text == "nyerah" {
		miniMu.Lock()
		delete(miniSessions, key)
		miniMu.Unlock()
		utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("🛑 MiniGame stopped. Final score: `%d`.", s.Score))
		return true
	}

	switch s.Kind {
	case "2048":
		if text != "w" && text != "a" && text != "s" && text != "d" && text != "up" && text != "left" && text != "down" && text != "right" {
			return false
		}
		before := s.Board2048
		gained := 0
		switch text {
		case "a", "left":
			for r := 0; r < 4; r++ {
				nr, g := Slide2048Row(s.Board2048[r])
				s.Board2048[r] = nr
				gained += g
			}
		case "d", "right":
			for r := 0; r < 4; r++ {
				rev := [4]int{s.Board2048[r][3], s.Board2048[r][2], s.Board2048[r][1], s.Board2048[r][0]}
				nr, g := Slide2048Row(rev)
				s.Board2048[r] = [4]int{nr[3], nr[2], nr[1], nr[0]}
				gained += g
			}
		case "w", "up":
			for c := 0; c < 4; c++ {
				col := [4]int{s.Board2048[0][c], s.Board2048[1][c], s.Board2048[2][c], s.Board2048[3][c]}
				nr, g := Slide2048Row(col)
				for r := 0; r < 4; r++ {
					s.Board2048[r][c] = nr[r]
				}
				gained += g
			}
		case "s", "down":
			for c := 0; c < 4; c++ {
				col := [4]int{s.Board2048[3][c], s.Board2048[2][c], s.Board2048[1][c], s.Board2048[0][c]}
				nr, g := Slide2048Row(col)
				for r := 0; r < 4; r++ {
					s.Board2048[3-r][c] = nr[r]
				}
				gained += g
			}
		}
		if s.Board2048 != before {
			s.Score += gained
			addTile2048(&s.Board2048)
		}
		utils.SendQuickButtonsOrText(client, msg.Info.Chat, "", render2048(s.Board2048, s.Score), "2048 MiniGame", buttons2048)
		return true

	case "minesweeper":
		parts := strings.Split(strings.ReplaceAll(text, " ", ","), ",")
		if len(parts) != 2 {
			return false
		}
		r, err1 := strconv.Atoi(parts[0])
		c, err2 := strconv.Atoi(parts[1])
		if err1 != nil || err2 != nil || r < 1 || r > 5 || c < 1 || c > 5 {
			return false
		}
		idx := (r-1)*5 + (c - 1)
		if s.Revealed[idx] {
			return true
		}
		s.Revealed[idx] = true
		if s.Mines[idx] {
			miniMu.Lock()
			delete(miniSessions, key)
			miniMu.Unlock()
			utils.SendQuickButtonsOrText(client, msg.Info.Chat, "", "💥 *BOOM! You hit a mine!*\n"+renderMinesweeper(s, true), "Minesweeper 5x5", []utils.QuickReply{{ID: ".minesweeper", Text: "🔄 Play Again"}})
			return true
		}
		s.Score += 10
		safeLeft := 0
		for i := 0; i < 25; i++ {
			if !s.Mines[i] && !s.Revealed[i] {
				safeLeft++
			}
		}
		if safeLeft == 0 {
			miniMu.Lock()
			delete(miniSessions, key)
			miniMu.Unlock()
			if store := db.GetBotStore(); store != nil {
				uid := utils.ResolvePhoneNumber(client, msg.Info.Sender, msg.Info.SenderAlt)
				gid := ""
				if msg.Info.IsGroup {
					gid = msg.Info.Chat.ToNonAD().String()
				}
				_ = store.RecordGameResult(uid, gid, "minesweeper", true, false, int64(s.Score))
			}
			utils.SendQuickButtonsOrText(client, msg.Info.Chat, "", "🎉 *MINESWEEPER CLEARED!*\n"+renderMinesweeper(s, true), "Minesweeper 5x5", []utils.QuickReply{{ID: ".minesweeper", Text: "🔄 Play Again"}})
			return true
		}
		utils.SendQuickButtonsOrText(client, msg.Info.Chat, "", renderMinesweeper(s, false), "Minesweeper 5x5", buttonsMinesweeper)
		return true
	}
	return false
}
