package utils

import (
	"encoding/json"
	"strings"
	"testing"

	"go.mau.fi/whatsmeow/proto/waE2E"
)

func sampleRichMenuData() RichMenuData {
	return RichMenuData{
		BotName:   "NopeBot",
		Subtitle:  "Experimental Rich Menu",
		Prefix:    ".",
		Footer:    "Tap tabs or arrows to browse",
		TotalCmds: 4,
		Categories: []RichMenuCategory{
			{
				Key:   "general",
				Title: "General",
				Emoji: "📌",
				Commands: []RichMenuCommand{
					{Name: "menu", Desc: "Open command menu"},
					{Name: "ping", Desc: "Check latency </script>"},
				},
			},
			{
				Key:   "media",
				Title: "Media",
				Emoji: "🎬",
				Commands: []RichMenuCommand{
					{Name: "dl", Desc: "Download video or audio"},
					{Name: "sticker", Desc: "Convert image to sticker"},
				},
			},
		},
	}
}

func TestBuildRichHTMLMenuMessage(t *testing.T) {
	msg, err := BuildRichHTMLMenuMessage(sampleRichMenuData())
	if err != nil {
		t.Fatalf("BuildRichHTMLMenuMessage: %v", err)
	}
	rr := msg.GetBotForwardedMessage().GetMessage().GetRichResponseMessage()
	if rr == nil {
		t.Fatalf("expected RichResponseMessage inside BotForwardedMessage")
	}
	if rr.GetContextInfo().GetForwardOrigin() != waE2E.ContextInfo_META_AI {
		t.Fatalf("expected META_AI forward origin, got %v", rr.GetContextInfo().GetForwardOrigin())
	}
	if rr.GetContextInfo().GetForwardedAiBotMessageInfo().GetBotJID() != DefaultMetaAIBotJID {
		t.Fatalf("unexpected bot JID: %q", rr.GetContextInfo().GetForwardedAiBotMessageInfo().GetBotJID())
	}
	if len(rr.GetSubmessages()) == 0 || !strings.Contains(rr.GetSubmessages()[0].GetMessageText(), "NopeBot") {
		t.Fatalf("expected text fallback submessage")
	}

	var parsed struct {
		Typename string `json:"__typename"`
		Sections []struct {
			ViewModel struct {
				Primitive struct {
					Typename string `json:"__typename"`
					Payload  string `json:"payload"`
				} `json:"primitive"`
			} `json:"view_model"`
		} `json:"sections"`
	}
	if err := json.Unmarshal(rr.GetUnifiedResponse().GetData(), &parsed); err != nil {
		t.Fatalf("unmarshal unifiedResponse.data: %v", err)
	}
	if parsed.Typename != "GenAIUnifiedResponse" || len(parsed.Sections) != 1 {
		t.Fatalf("unexpected unified payload: %+v", parsed)
	}
	prim := parsed.Sections[0].ViewModel.Primitive
	if prim.Typename != "FOAHtmlPrimitiveDemoDONOTUSE" {
		t.Fatalf("expected FOAHtmlPrimitiveDemoDONOTUSE, got %q", prim.Typename)
	}
	if !strings.Contains(prim.Payload, "<!doctype html>") {
		t.Fatalf("expected HTML payload")
	}
	// Ensure script closing tags inside data JSON are escaped.
	if strings.Count(prim.Payload, "</script>") != 1 {
		t.Fatalf("expected exactly one </script> tag in HTML payload, got %d", strings.Count(prim.Payload, "</script>"))
	}
	if len(prim.Payload) > MaxRichHTMLBytes {
		t.Fatalf("HTML payload exceeds 64 KiB cap: %d", len(prim.Payload))
	}
}

func TestBuildRichTableMenuMessage(t *testing.T) {
	msg, err := BuildRichTableMenuMessage(sampleRichMenuData())
	if err != nil {
		t.Fatalf("BuildRichTableMenuMessage: %v", err)
	}
	data := string(msg.GetBotForwardedMessage().GetMessage().GetRichResponseMessage().GetUnifiedResponse().GetData())
	if !strings.Contains(data, "GenAIMarkdownTextUXPrimitive") || !strings.Contains(data, "GenATableUXPrimitive") {
		t.Fatalf("expected markdown and table primitives in unified response: %s", data)
	}
}

func TestBuildA2UIMenuMessage(t *testing.T) {
	msg, nodes, err := BuildA2UIMenuMessage(sampleRichMenuData())
	if err != nil {
		t.Fatalf("BuildA2UIMenuMessage: %v", err)
	}
	bw := msg.GetInteractiveMessage().GetBloksWidget()
	if bw == nil || bw.GetType() != "im_a2ui" {
		t.Fatalf("expected im_a2ui BloksWidget, got %+v", bw)
	}
	if !strings.Contains(bw.GetData(), A2UIBasicCatalogID) {
		t.Fatalf("expected A2UI catalog ID in BloksWidget data: %s", bw.GetData())
	}
	if len(nodes) != 1 || nodes[0].Tag != "biz" {
		t.Fatalf("expected <biz> AdditionalNode, got %+v", nodes)
	}
}

func TestRichFixHydrationAndGenAIPrimitive(t *testing.T) {
	msg, err := BuildRichHTMLMenuMessageWithPrimitive(sampleRichMenuData(), HTMLPrimitiveGenAI)
	if err != nil {
		t.Fatalf("BuildRichHTMLMenuMessageWithPrimitive: %v", err)
	}
	bm := msg.GetMessageContextInfo().GetBotMetadata()
	if bm == nil || bm.GetBotResponseID() == "" || len(bm.GetCapabilityMetadata().GetCapabilities()) == 0 {
		t.Fatalf("expected BotMetadata with BotResponseID and Capabilities, got %+v", bm)
	}
	data := string(msg.GetBotForwardedMessage().GetMessage().GetRichResponseMessage().GetUnifiedResponse().GetData())
	if !strings.Contains(data, HTMLPrimitiveGenAI) {
		t.Fatalf("expected %s in unified data", HTMLPrimitiveGenAI)
	}

	edit := BuildRichEditHydrationMessage("628123@s.whatsapp.net", "MSG123", msg)
	pm := edit.GetBotForwardedMessage().GetMessage().GetProtocolMessage()
	if pm == nil || pm.GetType() != waE2E.ProtocolMessage_MESSAGE_EDIT {
		t.Fatalf("expected MESSAGE_EDIT ProtocolMessage inside BotForwardedMessage")
	}
	if pm.GetKey().GetID() != "MSG123" || !pm.GetKey().GetFromMe() {
		t.Fatalf("unexpected edit key: %+v", pm.GetKey())
	}
	if pm.GetEditedMessage() != msg {
		t.Fatalf("expected EditedMessage to reference original message")
	}
}

func TestFormatMenuDescPrefixAndCleanTruncation(t *testing.T) {
	// Prefix alignment: "/" replaces "Usage: ." and "Contoh: ."
	got := formatMenuDesc("Set your AFK status with an optional reason. Usage: .afk [reason]", "/", 78)
	if !strings.Contains(got, "Usage: /afk [reason]") || strings.Contains(got, ".afk") {
		t.Fatalf("expected slash prefix in description, got %q", got)
	}

	// Long description with trailing Usage: trims cleanly at the main sentence instead of "<I..."
	longDesc := "Reply anonymously to a confession thread. Usage: .balasconfess <ID> <message>"
	trimmed := formatMenuDesc(longDesc, "/", 68)
	if trimmed != "Reply anonymously to a confession thread." {
		t.Fatalf("expected clean sentence trim, got %q", trimmed)
	}
}
