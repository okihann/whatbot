package utils

import (
	"testing"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/proto"
)

func TestBuildInteractiveMessageAndExtractButtonID(t *testing.T) {
	msg, nodes, err := BuildInteractiveMessage(
		"Test Header",
		"Test Body",
		"Test Footer",
		[]InteractiveButton{
			{Name: "quick_reply", DisplayText: "Ping", ID: ".ping"},
			{Name: "cta_copy", DisplayText: "Copy", ID: "copy1", CopyCode: "ABC123"},
			{Name: "cta_url", DisplayText: "Site", URL: "https://example.com"},
		},
		InteractiveOptions{IncludeBizBotNode: true},
	)
	if err != nil {
		t.Fatalf("BuildInteractiveMessage: %v", err)
	}
	if msg.GetInteractiveMessage().GetNativeFlowMessage() == nil {
		t.Fatalf("expected NativeFlowMessage inside InteractiveMessage")
	}
	if got := len(msg.GetInteractiveMessage().GetNativeFlowMessage().GetButtons()); got != 3 {
		t.Fatalf("expected 3 buttons, got %d", got)
	}
	if len(nodes) != 2 || nodes[0].Tag != "biz" || nodes[1].Tag != "bot" {
		t.Fatalf("expected [biz, bot] AdditionalNodes, got %+v", nodes)
	}

	// Verify ExtractButtonID & GetTextFromMessage parse NativeFlowResponseMessage JSON id.
	resp := &waE2E.Message{
		InteractiveResponseMessage: &waE2E.InteractiveResponseMessage{
			Body: &waE2E.InteractiveResponseMessage_Body{
				Text: proto.String("Ping"),
			},
			InteractiveResponseMessage: &waE2E.InteractiveResponseMessage_NativeFlowResponseMessage_{
				NativeFlowResponseMessage: &waE2E.InteractiveResponseMessage_NativeFlowResponseMessage{
					Name:       proto.String("quick_reply"),
					ParamsJSON: proto.String(`{"id":".ping","display_text":"Ping"}`),
				},
			},
		},
	}
	if id := ExtractButtonID(resp); id != ".ping" {
		t.Fatalf("expected ExtractButtonID=.ping, got %q", id)
	}
	if txt := GetTextFromMessage(resp); txt != ".ping" {
		t.Fatalf("expected GetTextFromMessage=.ping, got %q", txt)
	}
}
