package botcmd

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"bot/config"
	db "bot/databases"
	"bot/handlers"
	"bot/i18n"
	"bot/types"
	"bot/utils"

	"github.com/dop251/goja"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types/events"
	waTypes "go.mau.fi/whatsmeow/types"
    "google.golang.org/protobuf/proto"
)

const (
	customMediaDir       = "db/custom_media"
	maxCustomMediaBytes  = 10 * 1024 * 1024 // 10 MB per saved custom media reply
	maxCustomHTTPBytes   = 2 * 1024 * 1024  // 2 MB cap per HTTP API response
	customJSTimeout      = 10 * time.Second // hard watchdog timeout for JS scripts
	customHTTPTimeout    = 10 * time.Second
	maxCustomSleepMillis = 3000
)

var (
	validCustomCmdNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
	inlineBtnRe          = regexp.MustCompile(`\[btn:([^|\]]+)\|([^\]]+)\]`)
)

func init() {
	cmds := []types.Command{
		{
			Name:        "addcommand",
			Aliases:     []string{"addcmd", "newcmd", "editcmd"},
			Category:    "owner",
			OwnerOnly:   true,
			Description: "Create or update a live custom command (text template, media reply, HTTP API, or JavaScript) without restarting. Usage: .addcommand <name> [flags] <text|api|js>",
			Usage:       ".addcommand <name> [--owner|--group|--admin|--cat=...] <text|api <url> [path]|js <code>|docs>",
			Execute:     cmdAddCommand,
		},
		{
			Name:        "delcommand",
			Aliases:     []string{"delcmd", "rmcmd"},
			Category:    "owner",
			OwnerOnly:   true,
			Description: "Delete a custom command created with .addcommand. Usage: .delcommand <name>",
			Usage:       ".delcommand <name>",
			Execute:     cmdDelCommand,
		},
		{
			Name:        "listcommand",
			Aliases:     []string{"listcmd", "customcmds"},
			Category:    "owner",
			OwnerOnly:   true,
			Description: "Browse, inspect, test, or delete custom commands interactively. Usage: .listcommand [name]",
			Usage:       ".listcommand [name]",
			Execute:     cmdListCommand,
		},
	}
	for _, c := range cmds {
		handlers.RegisterCommand(c)
	}
}

// LoadCustomCommands loads all persisted custom commands from SQLite BotStore
// and dynamically registers them into handlers.Commands on startup.
func LoadCustomCommands() int {
	store := db.GetBotStore()
	if store == nil {
		return 0
	}
	recs, err := store.ListCustomCommands()
	if err != nil {
		fmt.Printf("⚠️ Failed to load custom commands: %v\n", err)
		return 0
	}
	loaded := 0
	for _, rec := range recs {
		if rec == nil {
			continue
		}
		if err := registerCustomCommandRecord(rec); err == nil {
			loaded++
		}
	}
	if loaded > 0 {
		fmt.Printf("⚡ Loaded %d custom command(s) from SQLite\n", loaded)
	}
	return loaded
}

func registerCustomCommandRecord(rec *db.CustomCommandRecord) error {
	if rec == nil {
		return fmt.Errorf("nil custom command record")
	}
	name := strings.ToLower(strings.TrimSpace(rec.Name))
	desc := strings.TrimSpace(rec.Description)
	if desc == "" {
		desc = defaultCustomDesc(rec.Kind)
	}
	cmd := types.Command{
		Name:        name,
		Category:    rec.Category,
		Description: desc,
		Usage:       "." + name,
		OwnerOnly:   rec.OwnerOnly,
		GroupOnly:   rec.GroupOnly,
		AdminOnly:   rec.AdminOnly,
		Execute: func(client *whatsmeow.Client, msg *events.Message, args []string) {
			executeCustomCommand(name, client, msg, args)
		},
	}
	return handlers.RegisterCustomCommand(cmd)
}

func defaultCustomDesc(kind string) string {
	switch kind {
	case "js":
		return "Custom JavaScript command."
	case "api":
		return "Custom HTTP API command."
	case "media":
		return "Custom media reply command."
	default:
		return "Custom text command."
	}
}

func customKindBadge(kind string) string {
	switch kind {
	case "js":
		return "⚡ JS"
	case "api":
		return "🌐 API"
	case "media":
		return "🖼️ Media"
	default:
		return "📝 Text"
	}
}

func stripCodeFence(code string) string {
	s := strings.TrimSpace(code)
	if strings.HasPrefix(s, "```") {
		if nl := strings.IndexByte(s, '\n'); nl >= 0 {
			s = s[nl+1:]
		} else {
			s = strings.TrimPrefix(s, "```")
		}
		if idx := strings.LastIndex(s, "```"); idx >= 0 {
			s = s[:idx]
		}
	}
	return strings.TrimSpace(s)
}

func parseCustomFlags(rest string) (ownerOnly, groupOnly, adminOnly bool, category, remaining string) {
	category = i18n.CatGeneral
	s := strings.TrimSpace(rest)
	for {
		if !strings.HasPrefix(s, "--") {
			break
		}
		tok := s
		after := ""
		if idx := strings.IndexAny(s, " \t\n\r"); idx >= 0 {
			tok = s[:idx]
			after = strings.TrimLeft(s[idx:], " \t\r")
			after = strings.TrimPrefix(after, "\n")
		} else {
			after = ""
		}
		lower := strings.ToLower(tok)
		switch {
		case lower == "--owner":
			ownerOnly = true
		case lower == "--group":
			groupOnly = true
		case lower == "--admin":
			adminOnly = true
			groupOnly = true
		case strings.HasPrefix(lower, "--cat="):
			category = i18n.NormalizeCategory(strings.TrimPrefix(lower, "--cat="))
		default:
			// Unknown flag token: stop flag parsing and keep it in body.
			return ownerOnly, groupOnly, adminOnly, category, s
		}
		s = strings.TrimSpace(after)
	}
	return ownerOnly, groupOnly, adminOnly, category, s
}

func renderCustomTemplate(tpl string, client *whatsmeow.Client, msg *events.Message, args []string) (string, []utils.QuickReply, []string) {
	rawArgs := strings.TrimSpace(strings.Join(args, " "))
	fields := strings.Fields(rawArgs)
	arg1, arg2 := "", ""
	if len(fields) >= 1 {
		arg1 = fields[0]
	}
	if len(fields) >= 2 {
		arg2 = fields[1]
	}

	pushName := "Friend"
	senderPhone := ""
	mentionToken := ""
	var mentions []string
	groupName := ""
	if msg != nil {
		if strings.TrimSpace(msg.Info.PushName) != "" {
			pushName = strings.TrimSpace(msg.Info.PushName)
		}
		senderPhone = utils.ResolvePhoneNumber(client, msg.Info.Sender, msg.Info.SenderAlt)
		cleanSender := msg.Info.Sender.ToNonAD()
		if !cleanSender.IsEmpty() {
			mentionToken = "@" + cleanSender.User
			if strings.Contains(tpl, "{mention}") {
				mentions = append(mentions, cleanSender.String())
			}
		}
		if msg.Info.IsGroup && client != nil && strings.Contains(tpl, "{group}") {
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			if gi, err := client.GetGroupInfo(ctx, msg.Info.Chat); err == nil && gi != nil {
				groupName = gi.Name
			}
			cancel()
		}
	}

	now := time.Now()
	out := strings.NewReplacer(
		"{name}", pushName,
		"{sender}", senderPhone,
		"{group}", groupName,
		"{args}", rawArgs,
		"{arg1}", arg1,
		"{arg2}", arg2,
		"{time}", now.Format("15:04:05"),
		"{date}", now.Format("2006-01-02"),
		"{mention}", mentionToken,
	).Replace(tpl)

	var buttons []utils.QuickReply
	matches := inlineBtnRe.FindAllStringSubmatch(out, -1)
	for _, m := range matches {
		if len(m) == 3 {
			label := strings.TrimSpace(m[1])
			cmdID := strings.TrimSpace(m[2])
			if label != "" && cmdID != "" {
				buttons = append(buttons, utils.QuickReply{ID: cmdID, Text: label})
			}
		}
	}
	if len(buttons) > 0 {
		out = strings.TrimSpace(inlineBtnRe.ReplaceAllString(out, ""))
	}
	return out, buttons, mentions
}

// extractJSONPath walks dot/index paths like "data.quote" or "items.0.name" or "items[0].name".
func extractJSONPath(doc any, path string) (any, bool) {
	p := strings.TrimSpace(path)
	p = strings.TrimPrefix(p, "$.")
	p = strings.TrimPrefix(p, "$")
	p = strings.ReplaceAll(p, "[", ".")
	p = strings.ReplaceAll(p, "]", "")
	if p == "" {
		return doc, true
	}
	cur := doc
	for _, seg := range strings.Split(p, ".") {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		switch node := cur.(type) {
		case map[string]any:
			val, ok := node[seg]
			if !ok {
				return nil, false
			}
			cur = val
		case []any:
			idx, err := strconv.Atoi(seg)
			if err != nil || idx < 0 || idx >= len(node) {
				return nil, false
			}
			cur = node[idx]
		default:
			return nil, false
		}
	}
	return cur, true
}

func formatJSONValue(v any) string {
	switch val := v.(type) {
	case nil:
		return ""
	case string:
		return val
	case float64:
		if val == float64(int64(val)) {
			return strconv.FormatInt(int64(val), 10)
		}
		return strconv.FormatFloat(val, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(val)
	default:
		b, err := json.MarshalIndent(val, "", "  ")
		if err != nil {
			return fmt.Sprint(val)
		}
		return string(b)
	}
}

func doBoundedHTTP(method, rawURL string, bodyStr string, headers map[string]string) (int, []byte, string, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return 0, nil, "", fmt.Errorf("invalid http/https URL")
	}
	var bodyReader io.Reader
	if bodyStr != "" {
		bodyReader = strings.NewReader(bodyStr)
	}
	ctx, cancel := context.WithTimeout(context.Background(), customHTTPTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, u.String(), bodyReader)
	if err != nil {
		return 0, nil, "", err
	}
	req.Header.Set("User-Agent", "NopeBot-CustomCmd/1.0")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := (&http.Client{Timeout: customHTTPTimeout}).Do(req)
	if err != nil {
		return 0, nil, "", err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxCustomHTTPBytes))
	if err != nil {
		return resp.StatusCode, nil, resp.Header.Get("Content-Type"), err
	}
	return resp.StatusCode, data, resp.Header.Get("Content-Type"), nil
}

// runCustomJS executes a sandboxed JavaScript custom command in a fresh Goja VM
// bounded by a 10-second interrupt timer and panic recovery.
func runCustomJS(rec *db.CustomCommandRecord, client *whatsmeow.Client, msg *events.Message, args []string) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("script panic: %v", r)
		}
	}()

	vm := goja.New()
	timer := time.AfterFunc(customJSTimeout, func() {
		vm.Interrupt("script execution timed out (10s limit)")
	})
	defer timer.Stop()

	rawArgs := strings.TrimSpace(strings.Join(args, " "))
	argList := strings.Fields(rawArgs)
	conf, _ := config.LoadConfig()
	prefix := activeCommandPrefix()
	lang := i18n.LangEN
	isOwner := false
	isAdmin := false
	senderPhone := ""
	senderJID := ""
	senderName := ""
	chatJID := ""
	isGroup := false
	quotedText := ""
	var mentions []string

	if msg != nil {
		lang = i18n.ResolveLang(client, msg)
		isOwner = handlers.IsBotOrTenantOwner(client, msg, conf)
		if msg.Info.IsGroup {
			isAdmin, _ = handlers.IsMessageGroupAdmin(client, msg)
		}
		senderPhone = utils.ResolvePhoneNumber(client, msg.Info.Sender, msg.Info.SenderAlt)
		senderJID = msg.Info.Sender.ToNonAD().String()
		senderName = msg.Info.PushName
		chatJID = msg.Info.Chat.ToNonAD().String()
		isGroup = msg.Info.IsGroup
		if ci := utils.ExtractContextInfo(msg.Message); ci != nil {
			mentions = ci.GetMentionedJID()
			if ci.QuotedMessage != nil {
				quotedText = strings.TrimSpace(utils.GetTextFromMessage(ci.QuotedMessage))
			}
		}
	}

	_ = vm.Set("msg", map[string]any{
		"text":       rawArgs,
		"rawArgs":    rawArgs,
		"args":       argList,
		"sender":     senderPhone,
		"senderJID":  senderJID,
		"senderName": senderName,
		"chat":       chatJID,
		"isGroup":    isGroup,
		"isOwner":    isOwner,
		"isAdmin":    isAdmin,
		"prefix":     prefix,
		"lang":       lang,
		"mentions":   mentions,
		"quotedText": quotedText,
	})

	_ = vm.Set("reply", func(text string) {
		if client != nil && msg != nil && strings.TrimSpace(text) != "" {
			_, _ = utils.SendReply(client, msg.Info.Chat, text)
		}
	})

	_ = vm.Set("mention", func(text string, jids []string) {
		if client != nil && msg != nil && strings.TrimSpace(text) != "" {
			_, _ = utils.SendMentionReply(client, msg.Info.Chat, text, jids)
		}
	})

	_ = vm.Set("react", func(emoji string) {
		if client != nil && msg != nil && strings.TrimSpace(emoji) != "" {
			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
			defer cancel()
			_, _ = client.SendMessage(ctx, msg.Info.Chat, client.BuildReaction(msg.Info.Chat, msg.Info.Sender, msg.Info.ID, emoji))
		}
	})

	_ = vm.Set("sendButtons", func(title, body, footer string, rawBtns []map[string]any) {
		if client == nil || msg == nil {
			return
		}
		var btns []utils.QuickReply
		for _, rb := range rawBtns {
			id := strings.TrimSpace(fmt.Sprint(rb["id"]))
			txt := strings.TrimSpace(fmt.Sprint(rb["text"]))
			if rb["id"] == nil {
				id = ""
			}
			if rb["text"] == nil {
				txt = ""
			}
			if id != "" && txt != "" {
				btns = append(btns, utils.QuickReply{ID: id, Text: txt})
			}
		}
		if len(btns) == 0 {
			_, _ = utils.SendReply(client, msg.Info.Chat, body)
			return
		}
		_, _ = utils.SendQuickButtonsOrText(client, msg.Info.Chat, title, body, footer, btns)
	})

	_ = vm.Set("sendList", func(title, body, footer, btnLabel string, rawSections []map[string]any) {
		if client == nil || msg == nil {
			return
		}
		var sections []utils.SelectSection
		for _, rs := range rawSections {
			secTitle := fmt.Sprint(rs["title"])
			if rs["title"] == nil {
				secTitle = "Options"
			}
			var rows []utils.SelectRow
			if rList, ok := rs["rows"].([]any); ok {
				for _, item := range rList {
					if rm, ok := item.(map[string]any); ok {
						rt := strings.TrimSpace(fmt.Sprint(rm["title"]))
						rd := ""
						if rm["desc"] != nil {
							rd = strings.TrimSpace(fmt.Sprint(rm["desc"]))
						} else if rm["description"] != nil {
							rd = strings.TrimSpace(fmt.Sprint(rm["description"]))
						}
						rid := strings.TrimSpace(fmt.Sprint(rm["id"]))
						if rt != "" && rid != "" {
							rows = append(rows, utils.SelectRow{Title: rt, Description: rd, ID: rid})
						}
					}
				}
			}
			if len(rows) > 0 {
				sections = append(sections, utils.SelectSection{Title: secTitle, Rows: rows})
			}
		}
		_, _ = utils.SendSingleSelectOrText(client, msg.Info.Chat, title, body, footer, btnLabel, sections, nil)
	})

	_ = vm.Set("sendImage", func(urlOrB64, caption string) string {
		if client == nil || msg == nil {
			return "no client"
		}
		var imgBytes []byte
		mime := "image/jpeg"
		if strings.HasPrefix(urlOrB64, "http://") || strings.HasPrefix(urlOrB64, "https://") {
			status, data, ct, hErr := doBoundedHTTP(http.MethodGet, urlOrB64, "", nil)
			if hErr != nil || status >= 400 || len(data) == 0 {
				return fmt.Sprintf("image fetch failed (status=%d err=%v)", status, hErr)
			}
			imgBytes = data
			if ct != "" {
				mime = strings.Split(ct, ";")[0]
			}
		} else {
			clean := urlOrB64
			if idx := strings.Index(clean, ","); idx >= 0 && strings.HasPrefix(clean, "data:") {
				clean = clean[idx+1:]
			}
			decoded, dErr := base64.StdEncoding.DecodeString(clean)
			if dErr != nil {
				return "invalid base64 image"
			}
			imgBytes = decoded
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if _, sErr := utils.SendImageData(ctx, client, msg.Info.Chat, imgBytes, mime, caption); sErr != nil {
			return sErr.Error()
		}
		return ""
	})

	makeHTTPFn := func(method string) func(call goja.FunctionCall) goja.Value {
		return func(call goja.FunctionCall) goja.Value {
			rawURL := call.Argument(0).String()
			bodyStr := ""
			hdrIdx := 1
			if method == http.MethodPost {
				if len(call.Arguments) >= 2 && !goja.IsUndefined(call.Argument(1)) && !goja.IsNull(call.Argument(1)) {
					v := call.Argument(1).Export()
					if s, ok := v.(string); ok {
						bodyStr = s
					} else if b, err := json.Marshal(v); err == nil {
						bodyStr = string(b)
					}
				}
				hdrIdx = 2
			}
			hdrs := map[string]string{}
			if len(call.Arguments) > hdrIdx && !goja.IsUndefined(call.Argument(hdrIdx)) && !goja.IsNull(call.Argument(hdrIdx)) {
				if m, ok := call.Argument(hdrIdx).Export().(map[string]any); ok {
					for k, v := range m {
						hdrs[k] = fmt.Sprint(v)
					}
				}
			}
			status, data, _, hErr := doBoundedHTTP(method, rawURL, bodyStr, hdrs)
			res := map[string]any{
				"status": status,
				"body":   string(data),
				"json":   nil,
				"error":  "",
			}
			if hErr != nil {
				res["error"] = hErr.Error()
			} else if len(data) > 0 {
				var parsed any
				if json.Unmarshal(data, &parsed) == nil {
					res["json"] = parsed
				}
			}
			return vm.ToValue(res)
		}
	}
	_ = vm.Set("httpGet", makeHTTPFn(http.MethodGet))
	_ = vm.Set("httpPost", makeHTTPFn(http.MethodPost))

	// Per-command persistent SQLite KV store.
	_ = vm.Set("kv", map[string]any{
		"get": func(key string) any {
			if store := db.GetBotStore(); store != nil {
				if val, ok := store.GetCustomKV(rec.Name, key); ok {
					return val
				}
			}
			return nil
		},
		"set": func(key, val string) {
			if store := db.GetBotStore(); store != nil {
				_ = store.SetCustomKV(rec.Name, key, val)
			}
		},
		"del": func(key string) {
			if store := db.GetBotStore(); store != nil {
				_ = store.DeleteCustomKV(rec.Name, key)
			}
		},
	})

	// User economy & XP bridge.
	_ = vm.Set("user", map[string]any{
		"get": func(call goja.FunctionCall) goja.Value {
			phone := senderPhone
			if len(call.Arguments) >= 1 && !goja.IsUndefined(call.Argument(0)) && strings.TrimSpace(call.Argument(0).String()) != "" {
				phone = utils.NormalizeTarget(call.Argument(0).String())
			}
			if store := db.GetBotStore(); store != nil && phone != "" {
				if u, err := store.GetUser(phone); err == nil && u != nil {
					return vm.ToValue(map[string]any{
						"jid":     u.JID,
						"name":    u.Name,
						"balance": u.Balance,
						"xp":      u.XP,
						"level":   u.Level,
						"lang":    u.Lang,
					})
				}
			}
			return goja.Null()
		},
		"addBalance": func(delta int64, reason string) int64 {
			if store := db.GetBotStore(); store != nil && senderPhone != "" {
				if u, err := store.GetUser(senderPhone); err == nil && u != nil {
					u.Balance += delta
					if u.Balance < 0 {
						u.Balance = 0
					}
					_ = store.SaveUser(u)
					return u.Balance
				}
			}
			return 0
		},
		"addXP": func(delta int64) int64 {
			if store := db.GetBotStore(); store != nil && senderPhone != "" {
				if u, err := store.GetUser(senderPhone); err == nil && u != nil {
					u.XP += delta
					if u.XP < 0 {
						u.XP = 0
					}
					_ = store.SaveUser(u)
					return u.XP
				}
			}
			return 0
		},
	})

	_ = vm.Set("sleep", func(ms int64) {
		if ms <= 0 {
			return
		}
		if ms > maxCustomSleepMillis {
			ms = maxCustomSleepMillis
		}
		time.Sleep(time.Duration(ms) * time.Millisecond)
	})
	_ = vm.Set("log", func(call goja.FunctionCall) goja.Value {
		var parts []string
		for _, a := range call.Arguments {
			parts = append(parts, a.String())
		}
		fmt.Printf("[custom:%s] %s\n", rec.Name, strings.Join(parts, " "))
		return goja.Undefined()
	})
		// sendTextTo(jid, text) — send a raw text message to ANY WhatsApp chat.
	_ = vm.Set("sendTextTo", func(jidStr, text string) string {
		if client == nil || strings.TrimSpace(text) == "" {
			return "no client or empty text"
		}
		jid, err := waTypes.ParseJID(strings.TrimSpace(jidStr))
		if err != nil || jid.IsEmpty() {
			return "invalid JID"
		}
		if jid.Server != waTypes.GroupServer && jid.Server != waTypes.DefaultUserServer {
			return "JID must be @g.us or @s.whatsapp.net"
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, err = client.SendMessage(ctx, jid, &waE2E.Message{
			ExtendedTextMessage: &waE2E.ExtendedTextMessage{
				Text: proto.String(text),
			},
		})
		if err != nil {
			return err.Error()
		}
		return ""
	})

	// relayRaw(jidStr, text) — literal Baileys-style relayMessage:
	// encrypt ExtendedTextMessage into a raw <message> node and push via SendNode.
	_ = vm.Set("relayRaw", func(jidStr, text string) string {
		if client == nil {
			return "no client"
		}
		jid, err := waTypes.ParseJID(strings.TrimSpace(jidStr))
		if err != nil || jid.IsEmpty() {
			return "invalid JID"
		}
		msg := &waE2E.Message{
			ExtendedTextMessage: &waE2E.ExtendedTextMessage{
				Text: proto.String(text),
			},
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
	
		di := client.DangerousInternals()
		node, eerr := di.EncryptMessage(ctx, jid, msg)
		if eerr != nil {
			return eerr.Error()
		}
		if serr := di.SendNode(ctx, node); serr != nil {
			return serr.Error()
		}
		return ""
	})

	// resolveGroupJID(input) — accepts a chat.whatsapp.com invite link OR a
	// canonical "120363...@g.us" JID and returns the group JID string.
	_ = vm.Set("resolveGroupJID", func(input string) string {
		s := strings.TrimSpace(input)
		if s == "" {
			return ""
		}
		if idx := strings.Index(s, "chat.whatsapp.com/"); idx >= 0 {
			code := s[idx+len("chat.whatsapp.com/"):]
			if q := strings.IndexAny(code, "?&# \t\r\n"); q >= 0 {
				code = code[:q]
			}
			if code == "" {
				return ""
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			info, err := client.GetGroupInfoFromLink(ctx, code)
			cancel()
			if err != nil || info == nil {
				return ""
			}
			return info.JID.String()
		}
		if jid, err := waTypes.ParseJID(s); err == nil && jid.Server == waTypes.GroupServer {
			return jid.String()
		}
		return ""
	})

	val, runErr := vm.RunString(rec.Body)
	if runErr != nil {
		return runErr
	}
	// If the script didn't call reply() directly but returned a string value, send it.
	if val != nil && !goja.IsUndefined(val) && !goja.IsNull(val) {
		if s, ok := val.Export().(string); ok && strings.TrimSpace(s) != "" && client != nil && msg != nil {
			_, _ = utils.SendReply(client, msg.Info.Chat, s)
		}
	}
	return nil
}

func executeCustomCommand(name string, client *whatsmeow.Client, msg *events.Message, args []string) {
	store := db.GetBotStore()
	if store == nil {
		return
	}
	rec, err := store.GetCustomCommand(name)
	if err != nil || rec == nil {
		return
	}
	if client == nil || msg == nil {
		return
	}

	switch rec.Kind {
	case "js":
		if err := runCustomJS(rec, client, msg, args); err != nil {
			_, _ = utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("❌ Custom script `.%s` error:\n`%v`", rec.Name, err))
		}

	case "api":
		rawArgs := strings.TrimSpace(strings.Join(args, " "))
		targetURL := strings.ReplaceAll(rec.APIURL, "{args}", url.QueryEscape(rawArgs))
		status, data, ct, hErr := doBoundedHTTP(http.MethodGet, targetURL, "", nil)
		if hErr != nil {
			_, _ = utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("❌ API error: %v", hErr))
			return
		}
		if status >= 400 {
			_, _ = utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("❌ API returned HTTP `%d`.", status))
			return
		}
		if strings.HasPrefix(strings.ToLower(ct), "image/") {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			mime := strings.Split(ct, ";")[0]
			_, _ = utils.SendImageData(ctx, client, msg.Info.Chat, data, mime, "")
			return
		}
		out := strings.TrimSpace(string(data))
		if rec.APIJSONPath != "" {
			var parsed any
			if json.Unmarshal(data, &parsed) == nil {
				if val, ok := extractJSONPath(parsed, rec.APIJSONPath); ok {
					out = formatJSONValue(val)
				} else {
					out = fmt.Sprintf("⚠️ JSON path `%s` not found in API response.", rec.APIJSONPath)
				}
			}
		}
		if len(out) > 3500 {
			out = out[:3500] + "…"
		}
		if out == "" {
			out = "(empty API response)"
		}
		_, _ = utils.SendReply(client, msg.Info.Chat, out)

	case "media":
		data, rErr := os.ReadFile(rec.MediaPath)
		if rErr != nil {
			_, _ = utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("❌ Saved media for `.%s` is missing: %v", rec.Name, rErr))
			return
		}
		caption, _, _ := renderCustomTemplate(rec.Body, client, msg, args)
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		switch rec.MediaType {
		case "sticker":
			isAnim := bytes.Contains(data, []byte("ANIM"))
			_, _ = utils.SendSticker(ctx, client, msg.Info.Chat, data, isAnim, msg)
		case "image":
			_, _ = utils.SendImageData(ctx, client, msg.Info.Chat, data, rec.MediaMime, caption)
		case "video":
			_, _ = utils.SendVideoData(ctx, client, msg.Info.Chat, data, caption, 0, nil)
		case "audio":
			_, _ = utils.SendAudioData(ctx, client, msg.Info.Chat, data, rec.MediaMime, 0, false)
		default:
			_, _ = utils.SendDocumentData(ctx, client, msg.Info.Chat, data, rec.MediaMime, filepath.Base(rec.MediaPath), caption)
		}

	default: // "text"
		text, buttons, mentions := renderCustomTemplate(rec.Body, client, msg, args)
		if len(buttons) > 0 {
			_, _ = utils.SendQuickButtonsOrText(client, msg.Info.Chat, "", text, "NopeBot", buttons)
		} else if len(mentions) > 0 {
			_, _ = utils.SendMentionReply(client, msg.Info.Chat, text, mentions)
		} else {
			_, _ = utils.SendReply(client, msg.Info.Chat, text)
		}
	}
}

func sendAddCommandDocs(client *whatsmeow.Client, msg *events.Message) {
	p := activeCommandPrefix()
	docs := fmt.Sprintf(
		"⚡ *Custom Command Guide (`%saddcommand`)*\n\n"+
			"*1️⃣ Text Template + Buttons:*\n"+
			"`%saddcommand rules Halo {name}! [btn:Menu|%shelp]`\n"+
			"_Vars: `{name}`, `{sender}`, `{group}`, `{args}`, `{arg1}`, `{time}`, `{date}`, `{mention}`_\n\n"+
			"*2️⃣ HTTP / JSON / Image API:*\n"+
			"`%saddcommand catfact api https://catfact.ninja/fact fact`\n"+
			"_Supports `{args}` in URL, dot JSON paths (`data.0.text`), and direct image URLs._\n\n"+
			"*3️⃣ Media / Sticker Replay:*\n"+
			"Reply to any image, sticker, audio, or video with:\n"+
			"`%saddcommand mymeme [optional caption]`\n\n"+
			"*4️⃣ Full JavaScript Engine (Goja ES6, 10s sandbox):*\n"+
			"`%saddcommand roll js`\n"+
			"```js\n"+
			"const n = Math.floor(Math.random() * 6) + 1;\n"+
			"react(\"🎲\");\n"+
			"reply(\"Halo \" + msg.senderName + \"! Rolled: *\" + n + \"*\");\n"+
			"```\n"+
			"_(Or reply to any `.js` file / code message with `%saddcommand <name> js`!)_\n\n"+
			"*JS Built-in API:*\n"+
			"• `msg` (`args`, `rawArgs`, `sender`, `senderName`, `chat`, `isGroup`, `isOwner`, `isAdmin`, `prefix`, `lang`, `quotedText`)\n"+
			"• `reply(text)` • `mention(text, jids)` • `react(emoji)`\n"+
			"• `sendButtons(title, body, footer, [{id, text}])`\n"+
			"• `sendList(title, body, footer, btnLabel, sections)`\n"+
			"• `sendImage(urlOrBase64, caption)`\n"+
			"• `httpGet(url, headers?)` • `httpPost(url, body, headers?)`\n"+
			"• `kv.get(k)` / `kv.set(k, v)` / `kv.del(k)` _(persistent SQLite!)_\n"+
			"• `user.get()` / `user.addBalance(n, reason)` / `user.addXP(n)`\n\n"+
			"*Optional flags (after command name):*\n"+
			"`--owner` • `--group` • `--admin` • `--cat=fun`",
		p, p, p, p, p, p, p,
	)

	sampleJS := fmt.Sprintf(`%saddcommand roll js const n = Math.floor(Math.random()*6)+1; react("🎲"); reply("🎲 " + msg.senderName + " rolled *" + n + "*!");`, p)
	_, _ = utils.SendInteractiveButtonsOrText(
		client, msg.Info.Chat,
		"🧩 .addcommand Docs",
		docs,
		"NopeBot Dynamic Commands",
		[]utils.InteractiveButton{
			{Name: "cta_copy", DisplayText: "📋 Copy Sample JS Cmd", ID: "copy_addcmd_js", CopyCode: sampleJS},
			{Name: "quick_reply", DisplayText: "📋 List Custom Cmds", ID: p + "listcommand"},
		},
	)
}

func cmdAddCommand(client *whatsmeow.Client, msg *events.Message, args []string) {
	if client == nil || msg == nil {
		return
	}
	store := db.GetBotStore()
	if store == nil {
		_, _ = utils.SendReply(client, msg.Info.Chat, "❌ Database store is not initialized.")
		return
	}

	raw := strings.TrimSpace(strings.Join(args, " "))
	if raw == "" || strings.EqualFold(raw, "docs") || strings.EqualFold(raw, "template") || strings.EqualFold(raw, "help") {
		sendAddCommandDocs(client, msg)
		return
	}

	// Extract command name (first token before space/newline).
	name := raw
	rest := ""
	if idx := strings.IndexAny(raw, " \t\n\r"); idx >= 0 {
		name = raw[:idx]
		rest = strings.TrimSpace(raw[idx:])
	}
	name = strings.ToLower(strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(name), "."), "/"))

	if !validCustomCmdNameRe.MatchString(name) {
		_, _ = utils.SendReply(client, msg.Info.Chat, "⚠️ Invalid command name. Use 1–32 lowercase letters, numbers, `-`, or `_` (e.g. `.addcommand roll js ...`).")
		return
	}
	if handlers.IsBuiltinCommand(name) {
		_, _ = utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("⛔ Cannot overwrite built-in command `.%s`. Pick a different name.", name))
		return
	}

	ownerOnly, groupOnly, adminOnly, category, bodyRest := parseCustomFlags(rest)
	creator := utils.ResolvePhoneNumber(client, msg.Info.Sender, msg.Info.SenderAlt)

	rec := &db.CustomCommandRecord{
		Name:      name,
		Category:  category,
		OwnerOnly: ownerOnly,
		GroupOnly: groupOnly,
		AdminOnly: adminOnly,
		CreatedBy: creator,
		UpdatedAt: time.Now().Unix(),
	}

	// Detect mode token ("js" or "api") at the start of bodyRest.
	modeTok := bodyRest
	modeBody := ""
	if idx := strings.IndexAny(bodyRest, " \t\n\r"); idx >= 0 {
		modeTok = bodyRest[:idx]
		modeBody = strings.TrimSpace(bodyRest[idx:])
	}
	modeLower := strings.ToLower(modeTok)

	switch {
	case modeLower == "js" || modeLower == "javascript":
		code := stripCodeFence(modeBody)
		// Also support replying to a message containing JS code or a .js document attachment!
		if code == "" {
			if ctxInfo := utils.ExtractContextInfo(msg.Message); ctxInfo != nil && ctxInfo.QuotedMessage != nil {
				qCore := utils.UnwrapMessage(ctxInfo.QuotedMessage)
				if qCore != nil && qCore.DocumentMessage != nil {
					ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
					docBytes, _, _, dErr := utils.DownloadMedia(ctx, client, qCore)
					cancel()
					if dErr == nil && len(docBytes) > 0 {
						code = stripCodeFence(string(docBytes))
					}
				}
				if code == "" {
					code = stripCodeFence(utils.GetTextFromMessage(ctxInfo.QuotedMessage))
				}
			}
		}
		if code == "" {
			_, _ = utils.SendReply(client, msg.Info.Chat, "⚠️ Provide JavaScript code after `js` (or reply to a `.js` file / code message).\nExample: `.addcommand roll js reply(\"🎲 \" + (Math.floor(Math.random()*6)+1));`")
			return
		}
		// Compile-check JS syntax immediately before saving!
		if _, compErr := goja.Compile(name+".js", code, false); compErr != nil {
			_, _ = utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("❌ JavaScript syntax error:\n`%v`", compErr))
			return
		}
		rec.Kind = "js"
		rec.Body = code
		rec.Description = "Custom JavaScript command."

	case modeLower == "api" || modeLower == "http":
		apiFields := strings.Fields(modeBody)
		if len(apiFields) == 0 {
			_, _ = utils.SendReply(client, msg.Info.Chat, "⚠️ Usage: `.addcommand <name> api <https://url> [json.path]`")
			return
		}
		u, uErr := url.Parse(apiFields[0])
		if uErr != nil || (u.Scheme != "http" && u.Scheme != "https") {
			_, _ = utils.SendReply(client, msg.Info.Chat, "⚠️ API URL must start with `http://` or `https://`.")
			return
		}
		rec.Kind = "api"
		rec.APIURL = apiFields[0]
		if len(apiFields) >= 2 {
			rec.APIJSONPath = apiFields[1]
		}
		rec.Description = "Custom HTTP API command."

	default:
		// Check if user replied to (or attached) media -> Media replay command!
		mediaTarget := utils.ExtractQuotedOrOwnMessage(msg)
		if mediaTarget != nil && utils.HasDownloadableMedia(mediaTarget) {
			ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
			data, mediaType, mime, dErr := utils.DownloadMedia(ctx, client, mediaTarget)
			cancel()
			if dErr != nil {
				_, _ = utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("❌ Failed to download replied media: %v", dErr))
				return
			}
			if len(data) > maxCustomMediaBytes {
				_, _ = utils.SendReply(client, msg.Info.Chat, "⚠️ Media is larger than the 10 MB custom command cap.")
				return
			}
			if err := os.MkdirAll(customMediaDir, 0o755); err != nil {
				_, _ = utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("❌ Could not create media dir: %v", err))
				return
			}
			kindStr, ext := classifySavedMedia(mediaTarget, mediaType, mime)
			outPath := filepath.Join(customMediaDir, name+ext)
			if err := os.WriteFile(outPath, data, 0o644); err != nil {
				_, _ = utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("❌ Failed to save media: %v", err))
				return
			}
			rec.Kind = "media"
			rec.MediaPath = outPath
			rec.MediaMime = mime
			rec.MediaType = kindStr
			rec.Body = bodyRest // optional caption
			rec.Description = fmt.Sprintf("Custom %s reply command.", kindStr)
		} else {
			if bodyRest == "" {
				sendAddCommandDocs(client, msg)
				return
			}
			rec.Kind = "text"
			rec.Body = bodyRest
			rec.Description = "Custom text command."
		}
	}

	if err := store.SaveCustomCommand(rec); err != nil {
		_, _ = utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("❌ Failed to save custom command: %v", err))
		return
	}
	if err := registerCustomCommandRecord(rec); err != nil {
		_, _ = utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("❌ Failed to register custom command: %v", err))
		return
	}

	p := activeCommandPrefix()
	flags := []string{}
	if rec.OwnerOnly {
		flags = append(flags, "OwnerOnly")
	}
	if rec.GroupOnly {
		flags = append(flags, "GroupOnly")
	}
	if rec.AdminOnly {
		flags = append(flags, "AdminOnly")
	}
	flagLine := "Public"
	if len(flags) > 0 {
		flagLine = strings.Join(flags, ", ")
	}

	_, _ = utils.SendQuickButtonsOrText(
		client, msg.Info.Chat,
		"✅ Custom Command Saved & Live!",
		fmt.Sprintf("• Command: `%s%s`\n• Type: *%s*\n• Category: `%s`\n• Access: `%s`\n\n_Active immediately — no restart needed!_",
			p, rec.Name, customKindBadge(rec.Kind), rec.Category, flagLine),
		"NopeBot Dynamic Commands",
		[]utils.QuickReply{
			{ID: p + rec.Name, Text: "▶️ Test " + p + rec.Name},
			{ID: p + "listcommand", Text: "📋 All Custom Cmds"},
			{ID: p + "delcommand " + rec.Name, Text: "🗑️ Delete"},
		},
	)
}

func classifySavedMedia(core *waE2E.Message, mediaType whatsmeow.MediaType, mime string) (string, string) {
	if core != nil && core.GetStickerMessage() != nil {
		return "sticker", ".webp"
	}
	lowerMime := strings.ToLower(strings.TrimSpace(mime))
	switch {
	case mediaType == whatsmeow.MediaImage || strings.HasPrefix(lowerMime, "image/"):
		if strings.Contains(lowerMime, "webp") {
			return "sticker", ".webp"
		}
		if strings.Contains(lowerMime, "png") {
			return "image", ".png"
		}
		return "image", ".jpg"
	case mediaType == whatsmeow.MediaVideo || strings.HasPrefix(lowerMime, "video/"):
		return "video", ".mp4"
	case mediaType == whatsmeow.MediaAudio || strings.HasPrefix(lowerMime, "audio/"):
		if strings.Contains(lowerMime, "ogg") {
			return "audio", ".ogg"
		}
		return "audio", ".mp3"
	default:
		return "document", ".bin"
	}
}

func cmdDelCommand(client *whatsmeow.Client, msg *events.Message, args []string) {
	if client == nil || msg == nil {
		return
	}
	store := db.GetBotStore()
	if store == nil {
		return
	}
	name := strings.ToLower(strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(strings.Join(args, " ")), "."), "/"))
	if name == "" {
		_, _ = utils.SendReply(client, msg.Info.Chat, "Usage: `.delcommand <name>`")
		return
	}
	if handlers.IsBuiltinCommand(name) {
		_, _ = utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("⛔ `.%s` is a built-in command and cannot be deleted.", name))
		return
	}
	rec, _ := store.GetCustomCommand(name)
	if rec == nil {
		_, _ = utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("❌ Custom command `.%s` was not found.", name))
		return
	}
	if rec.MediaPath != "" {
		_ = os.Remove(rec.MediaPath)
	}
	if err := store.DeleteCustomCommand(name); err != nil {
		_, _ = utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("❌ Failed to delete `.%s`: %v", name, err))
		return
	}
	handlers.UnregisterCustomCommand(name)
	_, _ = utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("🗑️ Deleted custom command `.%s`.", name))
}

func cmdListCommand(client *whatsmeow.Client, msg *events.Message, args []string) {
	if client == nil || msg == nil {
		return
	}
	store := db.GetBotStore()
	if store == nil {
		return
	}
	p := activeCommandPrefix()
	query := strings.ToLower(strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(strings.Join(args, " ")), "."), "/"))

	// Detail view for a specific custom command: .listcommand <name>
	if query != "" {
		rec, _ := store.GetCustomCommand(query)
		if rec == nil {
			_, _ = utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("❌ Custom command `%s%s` not found.", p, query))
			return
		}
		var detail strings.Builder
		fmt.Fprintf(&detail, "🧩 *Custom Command `%s%s`*\n• Type: *%s*\n• Category: `%s`\n", p, rec.Name, customKindBadge(rec.Kind), rec.Category)
		if rec.OwnerOnly || rec.GroupOnly || rec.AdminOnly {
			fmt.Fprintf(&detail, "• Flags: Owner=`%v` Group=`%v` Admin=`%v`\n", rec.OwnerOnly, rec.GroupOnly, rec.AdminOnly)
		}
		copySource := rec.Body
		switch rec.Kind {
		case "api":
			fmt.Fprintf(&detail, "• URL: `%s`\n", rec.APIURL)
			if rec.APIJSONPath != "" {
				fmt.Fprintf(&detail, "• JSON Path: `%s`\n", rec.APIJSONPath)
			}
			copySource = fmt.Sprintf("%saddcommand %s api %s %s", p, rec.Name, rec.APIURL, rec.APIJSONPath)
		case "media":
			fmt.Fprintf(&detail, "• Media: `%s` (`%s`)\n", rec.MediaType, rec.MediaMime)
			if rec.Body != "" {
				fmt.Fprintf(&detail, "• Caption: %s\n", rec.Body)
			}
			copySource = p + rec.Name
		case "js":
			preview := rec.Body
			if len(preview) > 900 {
				preview = preview[:900] + "\n// ..."
			}
			fmt.Fprintf(&detail, "\n```js\n%s\n```", preview)
			copySource = fmt.Sprintf("%saddcommand %s js\n%s", p, rec.Name, rec.Body)
		default:
			preview := rec.Body
			if len(preview) > 900 {
				preview = preview[:900] + "…"
			}
			fmt.Fprintf(&detail, "\n*Template:*\n%s", preview)
			copySource = fmt.Sprintf("%saddcommand %s %s", p, rec.Name, rec.Body)
		}

		_, _ = utils.SendInteractiveButtonsOrText(
			client, msg.Info.Chat,
			fmt.Sprintf("🧩 %s%s", p, rec.Name),
			strings.TrimSpace(detail.String()),
			"NopeBot Dynamic Commands",
			[]utils.InteractiveButton{
				{Name: "quick_reply", DisplayText: "▶️ Run " + p + rec.Name, ID: p + rec.Name},
				{Name: "cta_copy", DisplayText: "📋 Copy Command", ID: "copy_cc_" + rec.Name, CopyCode: copySource},
				{Name: "quick_reply", DisplayText: "🗑️ Delete", ID: p + "delcommand " + rec.Name},
				{Name: "quick_reply", DisplayText: "📋 All Custom Cmds", ID: p + "listcommand"},
			},
		)
		return
	}

	recs, err := store.ListCustomCommands()
	if err != nil {
		_, _ = utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("❌ Failed to list custom commands: %v", err))
		return
	}
	if len(recs) == 0 {
		_, _ = utils.SendQuickButtonsOrText(
			client, msg.Info.Chat,
			"🧩 No Custom Commands Yet",
			fmt.Sprintf("You haven't created any custom commands yet.\nTap below to view the `%saddcommand` guide & examples!", p),
			"NopeBot Dynamic Commands",
			[]utils.QuickReply{
				{ID: p + "addcommand docs", Text: "📖 .addcommand Docs"},
			},
		)
		return
	}

	rows := make([]utils.SelectRow, 0, len(recs))
	var lines []string
	for i, r := range recs {
		badge := customKindBadge(r.Kind)
		rows = append(rows, utils.SelectRow{
			Title:       fmt.Sprintf("%s%s", p, r.Name),
			Description: fmt.Sprintf("%s • %s", badge, r.Category),
			ID:          p + "listcommand " + r.Name,
		})
		if i < 20 {
			lines = append(lines, fmt.Sprintf("• `%s%s` — %s (`%s`)", p, r.Name, badge, r.Category))
		}
	}

	body := fmt.Sprintf("You have *%d* live custom command(s):\n\n%s\n\n_Tap below to inspect, copy, test, or delete any command._", len(recs), strings.Join(lines, "\n"))
	_, _ = utils.SendSingleSelectOrText(
		client, msg.Info.Chat,
		"🧩 Custom Commands",
		body,
		"NopeBot Dynamic Commands",
		"📋 Inspect Command",
		[]utils.SelectSection{{Title: fmt.Sprintf("Custom Commands (%d)", len(rows)), Rows: rows}},
		[]utils.InteractiveButton{
			{Name: "quick_reply", DisplayText: "📖 .addcommand Docs", ID: p + "addcommand docs"},
		},
	)
}
