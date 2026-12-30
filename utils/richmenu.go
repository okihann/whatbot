package utils

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"go.mau.fi/whatsmeow"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/proto/waAICommon"
	"go.mau.fi/whatsmeow/proto/waAICommonDeprecated"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	waTypes "go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

const (
	// DefaultMetaAIBotJID is Meta AI's official bot JID used in forwarded
	// AIRichResponseMessage metadata.
	DefaultMetaAIBotJID = "867051314767696@bot"

	// MaxRichHTMLBytes is the client safety cap for HTML rich response payloads.
	MaxRichHTMLBytes = 64 * 1024

	// A2UIBasicCatalogID is the v0.9 basic catalog URI used by WhatsApp's im_a2ui widget renderer.
	A2UIBasicCatalogID = "https://a2ui.org/specification/v0_9/catalogs/basic/catalog.json"

	// HTMLPrimitiveFOA is the FOA demo HTML primitive typename.
	HTMLPrimitiveFOA = "FOAHtmlPrimitiveDemoDONOTUSE"

	// HTMLPrimitiveGenAI is the alternate GenAI HTML primitive typename used by richbot/wabot.
	HTMLPrimitiveGenAI = "GenAIaeacdsnwHtmlPrimitive"
)

// defaultRichBotCapabilities mirrors the capability list declared by richbot/wabot-aq
// for richResponseMessage rendering across WhatsApp clients.
var defaultRichBotCapabilities = []waAICommon.BotCapabilityMetadata_BotCapabilityType{
	34, 58, 29, 1, 67, 60, 55, 8,
}

// RichMenuCommand represents a single command entry inside an experimental rich menu.
type RichMenuCommand struct {
	Name string `json:"n"`
	Desc string `json:"d,omitempty"`
}

// RichMenuCategory groups commands under a category tab/section.
type RichMenuCategory struct {
	Key      string            `json:"k"`
	Title    string            `json:"t"`
	Emoji    string            `json:"e,omitempty"`
	Commands []RichMenuCommand `json:"c"`
}

// RichMenuData holds the structured menu payload rendered into HTML, Table, or A2UI formats.
type RichMenuData struct {
	BotName    string
	Subtitle   string
	Prefix     string
	Footer     string
	PrevLabel  string
	NextLabel  string
	CmdsUnit   string
	TotalCmds  int
	Categories []RichMenuCategory
	BotJID     string
}

func randomUUIDv4() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func randomSecret32() []byte {
	sec := make([]byte, 32)
	_, _ = rand.Read(sec)
	return sec
}

func buildRichMenuFallbackText(menu RichMenuData) string {
	var b strings.Builder
	name := strings.TrimSpace(menu.BotName)
	if name == "" {
		name = "NopeBot"
	}
	fmt.Fprintf(&b, "*%s* — %s\n", name, strings.TrimSpace(menu.Subtitle))
	for _, cat := range menu.Categories {
		fmt.Fprintf(&b, "• %s %s (%d)\n", cat.Emoji, cat.Title, len(cat.Commands))
	}
	if menu.Footer != "" {
		b.WriteString("\n" + menu.Footer)
	}
	out := strings.TrimSpace(b.String())
	if len(out) > 3500 {
		out = out[:3500] + "…"
	}
	return out
}

func wrapBotForwardedRichResponse(sections []map[string]any, fallbackText, botJID string) (*waE2E.Message, error) {
	if strings.TrimSpace(botJID) == "" {
		botJID = DefaultMetaAIBotJID
	}
	responseID := randomUUIDv4()
	unifiedPayload := map[string]any{
		"__typename":  "GenAIUnifiedResponse",
		"response_id": responseID,
		"sections":    sections,
	}
	rawJSON, err := json.Marshal(unifiedPayload)
	if err != nil {
		return nil, fmt.Errorf("marshal unified rich response: %w", err)
	}

	var subs []*waAICommonDeprecated.AIRichResponseSubMessage
	if strings.TrimSpace(fallbackText) != "" {
		subs = append(subs, &waAICommonDeprecated.AIRichResponseSubMessage{
			MessageType: waAICommonDeprecated.AIRichResponseSubMessageType_AI_RICH_RESPONSE_TEXT.Enum(),
			MessageText: proto.String(fallbackText),
		})
	}

	caps := make([]waAICommon.BotCapabilityMetadata_BotCapabilityType, len(defaultRichBotCapabilities))
	copy(caps, defaultRichBotCapabilities)

	return &waE2E.Message{
		MessageContextInfo: &waE2E.MessageContextInfo{
			DeviceListMetadata:        &waE2E.DeviceListMetadata{},
			DeviceListMetadataVersion: proto.Int32(2),
			MessageSecret:             randomSecret32(),
			BotMetadata: &waAICommon.BotMetadata{
				BotResponseID: proto.String(responseID),
				CapabilityMetadata: &waAICommon.BotCapabilityMetadata{
					Capabilities: caps,
				},
			},
		},
		BotForwardedMessage: &waE2E.FutureProofMessage{
			Message: &waE2E.Message{
				RichResponseMessage: &waE2E.AIRichResponseMessage{
					MessageType: waAICommonDeprecated.AIRichResponseMessageType_AI_RICH_RESPONSE_TYPE_STANDARD.Enum(),
					Submessages: subs,
					UnifiedResponse: &waAICommon.AIRichResponseUnifiedResponse{
						Data: rawJSON,
					},
					ContextInfo: &waE2E.ContextInfo{
						ForwardingScore: proto.Uint32(1),
						IsForwarded:     proto.Bool(true),
						ForwardOrigin:   waE2E.ContextInfo_META_AI.Enum(),
						ForwardedAiBotMessageInfo: &waAICommon.ForwardedAIBotMessageInfo{
							BotJID: proto.String(botJID),
						},
						BotMessageSharingInfo: &waAICommon.BotMessageSharingInfo{
							BotEntryPointOrigin: waAICommon.BotMetricsEntryPoint_FAVICON.Enum(),
							ForwardScore:        proto.Uint32(1),
						},
					},
				},
			},
		},
	}, nil
}

// BuildRichEditHydrationMessage builds the follow-up BotForwardedMessage
// ProtocolMessage(MESSAGE_EDIT) ("rich-fix" / bypassDownload) packet that
// forces Android/iOS WhatsApp clients to hydrate and render a freshly sent
// RichResponseMessage instead of showing an unsupported-version placeholder.
func BuildRichEditHydrationMessage(chatJID, targetMsgID string, originalMsg *waE2E.Message) *waE2E.Message {
	return &waE2E.Message{
		BotForwardedMessage: &waE2E.FutureProofMessage{
			Message: &waE2E.Message{
				ProtocolMessage: &waE2E.ProtocolMessage{
					Key: &waCommon.MessageKey{
						RemoteJID: proto.String(chatJID),
						FromMe:    proto.Bool(true),
						ID:        proto.String(targetMsgID),
					},
					Type:          waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(),
					TimestampMS:   proto.Int64(time.Now().UnixMilli()),
					EditedMessage: originalMsg,
				},
			},
		},
	}
}

// formatMenuDesc aligns usage example prefixes (Usage: .cmd / Contoh: .cmd)
// with the active bot prefix and trims cleanly at sentence/word boundaries
// without cutting UTF-8 runes or leaving broken "<I..." fragments.
func formatMenuDesc(desc, prefix string, maxRunes int) string {
	d := strings.TrimSpace(desc)
	if d == "" {
		return ""
	}
	if prefix != "" && prefix != "." {
		d = strings.ReplaceAll(d, "Usage: .", "Usage: "+prefix)
		d = strings.ReplaceAll(d, "Contoh: .", "Contoh: "+prefix)
		d = strings.ReplaceAll(d, "`. ", "`"+prefix+" ")
		d = strings.ReplaceAll(d, "`.", "`"+prefix)
	}
	runes := []rune(d)
	if len(runes) <= maxRunes {
		return d
	}
	// If the description exceeds maxRunes because of a trailing Usage:/Contoh:
	// suffix, prefer the clean main sentence over a half-cut usage hint.
	for _, marker := range []string{" Usage:", " Contoh:"} {
		if idx := strings.Index(d, marker); idx > 0 {
			head := strings.TrimSpace(d[:idx])
			if len([]rune(head)) <= maxRunes {
				return head
			}
		}
	}
	cut := runes[:maxRunes-1]
	trimmed := string(cut)
	if sp := strings.LastIndex(trimmed, " "); sp > len(trimmed)/2 {
		trimmed = strings.TrimRight(trimmed[:sp], " ,;:-(")
	}
	return strings.TrimSpace(trimmed) + "…"
}

// RenderRichMenuHTML builds a compact, self-contained dark tabbed & paginated HTML
// menu card modeled after WhatsApp's assistant card layout (< 64 KiB) with i18n labels.
func RenderRichMenuHTML(menu RichMenuData) (string, error) {
	if len(menu.Categories) == 0 {
		return "", fmt.Errorf("rich menu requires at least one category")
	}

	botName := strings.TrimSpace(menu.BotName)
	if botName == "" {
		botName = "NopeBot"
	}
	prefix := menu.Prefix
	if prefix == "" {
		prefix = "."
	}
	prevLabel := strings.TrimSpace(menu.PrevLabel)
	if prevLabel == "" {
		prevLabel = "◀ Prev"
	}
	nextLabel := strings.TrimSpace(menu.NextLabel)
	if nextLabel == "" {
		nextLabel = "Next ▶"
	}
	cmdsUnit := strings.TrimSpace(menu.CmdsUnit)
	if cmdsUnit == "" {
		cmdsUnit = "cmds"
	}
	initial := "B"
	for _, r := range botName {
		initial = strings.ToUpper(string(r))
		break
	}

	type htmlPayload struct {
		Name   string             `json:"name"`
		Init   string             `json:"init"`
		Sub    string             `json:"sub"`
		Prefix string             `json:"prefix"`
		Total  int                `json:"total"`
		Unit   string             `json:"unit"`
		Prev   string             `json:"prev"`
		Next   string             `json:"next"`
		Cats   []RichMenuCategory `json:"cats"`
	}

	// Keep descriptions clean and concise so the full HTML stays well below 64 KiB even with 450+ commands.
	compactCats := make([]RichMenuCategory, 0, len(menu.Categories))
	for _, c := range menu.Categories {
		cmds := make([]RichMenuCommand, 0, len(c.Commands))
		for _, cmd := range c.Commands {
			cmds = append(cmds, RichMenuCommand{
				Name: cmd.Name,
				Desc: formatMenuDesc(cmd.Desc, prefix, 78),
			})
		}
		compactCats = append(compactCats, RichMenuCategory{
			Key:      c.Key,
			Title:    c.Title,
			Emoji:    c.Emoji,
			Commands: cmds,
		})
	}

	dataJSON, err := json.Marshal(htmlPayload{
		Name:   botName,
		Init:   initial,
		Sub:    strings.TrimSpace(menu.Subtitle),
		Prefix: prefix,
		Total:  menu.TotalCmds,
		Unit:   cmdsUnit,
		Prev:   prevLabel,
		Next:   nextLabel,
		Cats:   compactCats,
	})
	if err != nil {
		return "", fmt.Errorf("marshal html menu data: %w", err)
	}
	// Prevent closing the script tag if any description contains "</".
	safeJSON := strings.ReplaceAll(string(dataJSON), "</", `<\/`)

	htmlDoc := `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><style>*{box-sizing:border-box;margin:0;padding:0;-webkit-tap-highlight-color:transparent}body{background:#111b21;color:#e9edef;font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,sans-serif;padding:10px;font-size:13px}.card{background:#131c21;border:1px solid #233138;border-radius:14px;overflow:hidden}.hd{display:flex;align-items:center;gap:11px;padding:12px 14px 8px}.av{width:38px;height:38px;border-radius:999px;background:#00d26a;color:#0b141a;font-weight:800;font-size:17px;display:flex;align-items:center;justify-content:center;flex:0 0 auto}.brand{font-weight:700;font-size:15.5px;color:#fff;line-height:1.2}.sub{font-size:11.5px;color:#8696a0;margin-top:2px}.tabs{display:flex;flex-wrap:wrap;gap:5px;padding:8px 12px 10px;border-bottom:1px solid #233138}.tab{background:#1f2c34;border:1px solid #2a3942;border-radius:999px;color:#aebac1;padding:5px 9px;font-size:11.5px;font-weight:600;cursor:pointer;line-height:1.2}.tab.on{background:#00a884;border-color:#00a884;color:#0b141a;font-weight:700}.sec{display:flex;align-items:center;justify-content:space-between;padding:7px 14px 4px;font-size:11.5px;font-weight:700;color:#00a884;letter-spacing:.2px}.cnt{color:#8696a0;font-weight:600}.list{padding:0 14px 2px;min-height:210px}.row{padding:7px 2px;border-bottom:1px solid #1f2c34}.row:last-child{border-bottom:none}.cmd{color:#e9edef;font-weight:600;font-size:13.5px;letter-spacing:.1px}.desc{color:#8696a0;font-size:11.5px;margin-top:2px;line-height:1.3}.ft{display:flex;align-items:center;gap:8px;padding:9px 12px 11px;border-top:1px solid #1f2c34}.fbtn{flex:1;background:#1f2c34;color:#e9edef;border:1px solid #2a3942;border-radius:10px;padding:9px 6px;font-size:12.5px;font-weight:600;cursor:pointer}.fbtn:disabled{opacity:.35;cursor:default}.pind{min-width:64px;text-align:center;background:#1a262d;border:1px solid #2a3942;border-radius:10px;padding:9px 10px;font-size:12.5px;font-weight:700;color:#e9edef}</style></head><body><div class="card"><div class="hd"><div class="av" id="av"></div><div><div class="brand" id="bn"></div><div class="sub" id="sb"></div></div></div><div class="tabs" id="tb"></div><div class="sec"><span id="st"></span><span class="cnt" id="sc"></span></div><div class="list" id="ls"></div><div class="ft"><button class="fbtn" id="up"></button><div class="pind" id="pi"></div><button class="fbtn" id="dn"></button></div></div><script>const D=` + safeJSON + `;const S=6;let ci=0,pg=0;const $=id=>document.getElementById(id);$('av').textContent=D.init;$('bn').textContent=D.name;$('sb').textContent=D.sub||(D.name+' • '+D.total+' '+D.unit);$('up').textContent=D.prev;$('dn').textContent=D.next;const sh=t=>{const p=t.split('&')[0].trim();return p||t};const btns=[];const tb=$('tb');D.cats.forEach((c,i)=>{const b=document.createElement('button');b.className='tab';b.textContent=(c.e?c.e+' ':'')+sh(c.t);b.onclick=()=>{if(ci!==i){ci=i;pg=0;R()}};tb.appendChild(b);btns.push(b)});function R(){btns.forEach((b,i)=>b.className='tab'+(i===ci?' on':''));const cat=D.cats[ci]||D.cats[0];const tot=Math.max(1,Math.ceil(cat.c.length/S));if(pg>=tot)pg=tot-1;$('st').textContent=(cat.e?cat.e+' ':'')+cat.t;$('sc').textContent=cat.c.length+' '+D.unit;$('pi').textContent=(pg+1)+' / '+tot;$('up').disabled=pg<=0;$('dn').disabled=pg>=tot-1;const ls=$('ls');ls.textContent='';cat.c.slice(pg*S,(pg+1)*S).forEach(x=>{const d=document.createElement('div');d.className='row';const c=document.createElement('div');c.className='cmd';c.textContent=D.prefix+x.n;d.appendChild(c);if(x.d){const s=document.createElement('div');s.className='desc';s.textContent=x.d;d.appendChild(s)}ls.appendChild(d)})}const go=d=>{const cat=D.cats[ci]||D.cats[0];const tot=Math.max(1,Math.ceil(cat.c.length/S));const n=pg+d;if(n>=0&&n<tot){pg=n;R()}};$('up').onclick=()=>go(-1);$('dn').onclick=()=>go(1);R();</script></body></html>`

	if len(htmlDoc) > MaxRichHTMLBytes {
		return "", fmt.Errorf("rendered HTML menu (%d bytes) exceeds 64 KiB cap", len(htmlDoc))
	}
	return htmlDoc, nil
}

// BuildRichHTMLMenuMessageWithPrimitive constructs a Meta AI forwarded
// AIRichResponseMessage embedding an interactive tabbed HTML menu using the
// specified HTML primitive typename (HTMLPrimitiveFOA or HTMLPrimitiveGenAI).
func BuildRichHTMLMenuMessageWithPrimitive(menu RichMenuData, primitiveName string) (*waE2E.Message, error) {
	if strings.TrimSpace(primitiveName) == "" {
		primitiveName = HTMLPrimitiveFOA
	}
	htmlDoc, err := RenderRichMenuHTML(menu)
	if err != nil {
		return nil, err
	}
	sections := []map[string]any{
		{
			"__typename": "GenAIUnifiedResponseSection",
			"view_model": map[string]any{
				"__typename": "GenAISingleLayoutViewModel",
				"primitive": map[string]any{
					"__typename":      primitiveName,
					"trusted_sources": []string{},
					"payload":         htmlDoc,
				},
			},
		},
	}
	return wrapBotForwardedRichResponse(sections, buildRichMenuFallbackText(menu), menu.BotJID)
}

// BuildRichHTMLMenuMessage constructs an experimental Meta AI forwarded
// AIRichResponseMessage embedding an interactive tabbed HTML menu using
// FOAHtmlPrimitiveDemoDONOTUSE.
func BuildRichHTMLMenuMessage(menu RichMenuData) (*waE2E.Message, error) {
	return BuildRichHTMLMenuMessageWithPrimitive(menu, HTMLPrimitiveFOA)
}

// BuildRichTableMenuMessage constructs a Meta AI forwarded AIRichResponseMessage
// using standard markdown + table primitives (GenAIMarkdownTextUXPrimitive and
// GenAITableUXPrimitive).
func BuildRichTableMenuMessage(menu RichMenuData) (*waE2E.Message, error) {
	if len(menu.Categories) == 0 {
		return nil, fmt.Errorf("rich menu requires at least one category")
	}
	botName := strings.TrimSpace(menu.BotName)
	if botName == "" {
		botName = "NopeBot"
	}
	prefix := menu.Prefix
	if prefix == "" {
		prefix = "."
	}

	rows := make([]map[string]any, 0, len(menu.Categories)+1)
	rows = append(rows, map[string]any{
		"is_header": true,
		"cells":     []string{"Category", "Cmds", "Sample Commands"},
	})
	for _, cat := range menu.Categories {
		samples := make([]string, 0, 3)
		for i, c := range cat.Commands {
			if i >= 3 {
				break
			}
			samples = append(samples, prefix+c.Name)
		}
		rows = append(rows, map[string]any{
			"is_header": false,
			"cells": []string{
				strings.TrimSpace(cat.Emoji + " " + cat.Title),
				strconv.Itoa(len(cat.Commands)),
				strings.Join(samples, ", "),
			},
		})
	}

	sections := []map[string]any{
		{
			"__typename": "GenAIUnifiedResponseSection",
			"view_model": map[string]any{
				"__typename": "GenAISingleLayoutViewModel",
				"primitive": map[string]any{
					"__typename": "GenAIMarkdownTextUXPrimitive",
					"text":       fmt.Sprintf("## %s Menu\n%s • Prefix `%s` • **%d** commands", botName, strings.TrimSpace(menu.Subtitle), prefix, menu.TotalCmds),
				},
			},
		},
		{
			"__typename": "GenAIUnifiedResponseSection",
			"view_model": map[string]any{
				"__typename": "GenAISingleLayoutViewModel",
				"primitive": map[string]any{
					"__typename": "GenATableUXPrimitive",
					"rows":       rows,
				},
			},
		},
	}
	if strings.TrimSpace(menu.Footer) != "" {
		sections = append(sections, map[string]any{
			"__typename": "GenAIUnifiedResponseSection",
			"view_model": map[string]any{
				"__typename": "GenAISingleLayoutViewModel",
				"primitive": map[string]any{
					"__typename": "GenAIMarkdownTextUXPrimitive",
					"text":       menu.Footer,
				},
			},
		})
	}

	return wrapBotForwardedRichResponse(sections, buildRichMenuFallbackText(menu), menu.BotJID)
}

// BuildA2UIMenuMessage constructs an experimental WhatsApp A2UI widget menu
// (InteractiveMessage.BloksWidget with type="im_a2ui") plus NativeFlow buttons
// and matching <biz> / <quality_control> AdditionalNodes.
func BuildA2UIMenuMessage(menu RichMenuData) (*waE2E.Message, []waBinary.Node, error) {
	if len(menu.Categories) == 0 {
		return nil, nil, fmt.Errorf("a2ui menu requires at least one category")
	}
	botName := strings.TrimSpace(menu.BotName)
	if botName == "" {
		botName = "NopeBot"
	}
	prefix := menu.Prefix
	if prefix == "" {
		prefix = "."
	}

	widgetUUID := randomUUIDv4()
	var components []map[string]any
	rootChildren := []string{"title", "subtitle", "div_0"}

	components = append(components,
		map[string]any{"id": "title", "component": "Text", "text": botName + " Menu", "variant": "h1"},
		map[string]any{"id": "subtitle", "component": "Text", "text": fmt.Sprintf("%s • %d commands • prefix %s", strings.TrimSpace(menu.Subtitle), menu.TotalCmds, prefix), "variant": "caption"},
		map[string]any{"id": "div_0", "component": "Divider"},
	)

	for i, cat := range menu.Categories {
		if i >= 6 {
			break
		}
		headID := fmt.Sprintf("cat_h_%d", i)
		descID := fmt.Sprintf("cat_d_%d", i)
		colID := fmt.Sprintf("cat_col_%d", i)
		cardID := fmt.Sprintf("cat_card_%d", i)

		samples := make([]string, 0, 4)
		for j, cmd := range cat.Commands {
			if j >= 4 {
				break
			}
			samples = append(samples, prefix+cmd.Name)
		}

		components = append(components,
			map[string]any{"id": headID, "component": "Text", "text": fmt.Sprintf("%s %s (%d)", cat.Emoji, cat.Title, len(cat.Commands)), "variant": "h2"},
			map[string]any{"id": descID, "component": "Text", "text": strings.Join(samples, " • "), "variant": "body"},
			map[string]any{"id": colID, "component": "Column", "children": []string{headID, descID}},
			map[string]any{"id": cardID, "component": "Card", "child": colID},
		)
		rootChildren = append(rootChildren, cardID)
	}

	rootComp := map[string]any{
		"id":        "root",
		"component": "Column",
		"children":  rootChildren,
	}
	allComponents := append([]map[string]any{rootComp}, components...)

	a2uiData, err := json.Marshal(map[string]any{
		"version": "v0.9",
		"createSurface": map[string]any{
			"surfaceId":  "starcore-widget=" + widgetUUID,
			"catalogId":  A2UIBasicCatalogID,
			"components": allComponents,
		},
	})
	if err != nil {
		return nil, nil, fmt.Errorf("marshal a2ui surface: %w", err)
	}

	qrAll, _ := json.Marshal(map[string]any{"display_text": "📜 All Commands", "id": prefix + "menu all"})
	qrPing, _ := json.Marshal(map[string]any{"display_text": "🏓 Ping", "id": prefix + "ping"})

	fallback := buildRichMenuFallbackText(menu)
	footer := strings.TrimSpace(menu.Footer)
	if footer == "" {
		footer = "Experimental • A2UI BloksWidget"
	}

	msg := &waE2E.Message{
		MessageContextInfo: &waE2E.MessageContextInfo{
			DeviceListMetadataVersion: proto.Int32(2),
			MessageSecret:             randomSecret32(),
		},
		InteractiveMessage: &waE2E.InteractiveMessage{
			Header: &waE2E.InteractiveMessage_Header{
				HasMediaAttachment: proto.Bool(false),
			},
			Body: &waE2E.InteractiveMessage_Body{
				Text: proto.String(""),
			},
			Footer: &waE2E.InteractiveMessage_Footer{
				Text: proto.String(footer),
			},
			InteractiveMessage: &waE2E.InteractiveMessage_NativeFlowMessage_{
				NativeFlowMessage: &waE2E.InteractiveMessage_NativeFlowMessage{
					Buttons: []*waE2E.InteractiveMessage_NativeFlowMessage_NativeFlowButton{
						{Name: proto.String("quick_reply"), ButtonParamsJSON: proto.String(string(qrAll))},
						{Name: proto.String("quick_reply"), ButtonParamsJSON: proto.String(string(qrPing))},
					},
					MessageParamsJSON: proto.String("{}"),
					MessageVersion:    proto.Int32(1),
				},
			},
			BloksWidget: &waE2E.InteractiveMessage_BloksWidget{
				Uuid:     proto.String(widgetUUID),
				Data:     proto.String(string(a2uiData)),
				Type:     proto.String("im_a2ui"),
				Fallback: proto.String(fallback),
			},
		},
	}

	var decisionBytes [16]byte
	_, _ = rand.Read(decisionBytes[:])
	nodes := []waBinary.Node{
		{
			Tag: "biz",
			Attrs: waBinary.Attrs{
				"actual_actors":   "2",
				"host_storage":    "2",
				"privacy_mode_ts": strconv.FormatInt(time.Now().Unix(), 10),
			},
			Content: []waBinary.Node{
				{
					Tag:   "interactive",
					Attrs: waBinary.Attrs{"type": "native_flow", "v": "1"},
					Content: []waBinary.Node{
						{
							Tag:   "native_flow",
							Attrs: waBinary.Attrs{"v": "9", "name": "mixed"},
						},
					},
				},
				{
					Tag: "quality_control",
					Attrs: waBinary.Attrs{
						"decision_id": hex.EncodeToString(decisionBytes[:]),
						"source_type": "third_party",
					},
					Content: []waBinary.Node{
						{
							Tag:   "decision_source",
							Attrs: waBinary.Attrs{"value": "df"},
						},
					},
				},
			},
		},
	}

	return msg, nodes, nil
}

func sendBotForwardedRichWithFix(client *whatsmeow.Client, jid waTypes.JID, msg *waE2E.Message) (whatsmeow.SendResponse, error) {
	ctx := context.Background()
	resp, err := client.SendMessage(ctx, jid, msg)
	if err != nil {
		return resp, err
	}
	// Follow-up MESSAGE_EDIT hydration ("rich-fix" / bypassDownload) so Android &
	// iOS WhatsApp clients render the unified rich response instead of showing
	// "your version of WhatsApp doesn't support it".
	editMsg := BuildRichEditHydrationMessage(jid.ToNonAD().String(), resp.ID, msg)
	_, _ = client.SendMessage(ctx, jid, editMsg)
	return resp, nil
}

// SendRichHTMLMenu sends the experimental HTML tabbed menu (FOAHtmlPrimitiveDemoDONOTUSE)
// via BotForwardedMessage -> RichResponseMessage + MESSAGE_EDIT rich-fix hydration.
func SendRichHTMLMenu(client *whatsmeow.Client, jid waTypes.JID, menu RichMenuData) (whatsmeow.SendResponse, error) {
	msg, err := BuildRichHTMLMenuMessageWithPrimitive(menu, HTMLPrimitiveFOA)
	if err != nil {
		return whatsmeow.SendResponse{}, err
	}
	return sendBotForwardedRichWithFix(client, jid, msg)
}

// SendRichHTML2Menu sends the experimental HTML tabbed menu (GenAIaeacdsnwHtmlPrimitive)
// via BotForwardedMessage -> RichResponseMessage + MESSAGE_EDIT rich-fix hydration.
func SendRichHTML2Menu(client *whatsmeow.Client, jid waTypes.JID, menu RichMenuData) (whatsmeow.SendResponse, error) {
	msg, err := BuildRichHTMLMenuMessageWithPrimitive(menu, HTMLPrimitiveGenAI)
	if err != nil {
		return whatsmeow.SendResponse{}, err
	}
	return sendBotForwardedRichWithFix(client, jid, msg)
}

// SendRichTableMenu sends the experimental Meta AI Markdown+Table menu via
// BotForwardedMessage -> RichResponseMessage + MESSAGE_EDIT rich-fix hydration.
func SendRichTableMenu(client *whatsmeow.Client, jid waTypes.JID, menu RichMenuData) (whatsmeow.SendResponse, error) {
	msg, err := BuildRichTableMenuMessage(menu)
	if err != nil {
		return whatsmeow.SendResponse{}, err
	}
	return sendBotForwardedRichWithFix(client, jid, msg)
}

// SendA2UIMenu sends the experimental A2UI BloksWidget menu via InteractiveMessage + AdditionalNodes.
func SendA2UIMenu(client *whatsmeow.Client, jid waTypes.JID, menu RichMenuData) (whatsmeow.SendResponse, error) {
	msg, nodes, err := BuildA2UIMenuMessage(menu)
	if err != nil {
		return whatsmeow.SendResponse{}, err
	}
	return client.SendMessage(context.Background(), jid, msg, whatsmeow.SendRequestExtra{
		AdditionalNodes: &nodes,
	})
}
