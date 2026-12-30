package utils

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"go.mau.fi/whatsmeow"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/proto/waE2E"
	waTypes "go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

// QuickReply is a single tappable button.
type QuickReply struct {
	ID   string
	Text string
}

// InteractiveButton describes a WhatsApp NativeFlow interactive button.
// Supported Name values:
//   - "quick_reply" (uses DisplayText, ID)
//   - "cta_url"     (uses DisplayText, URL)
//   - "cta_copy"    (uses DisplayText, CopyCode)
//   - any custom native flow button name with RawParamsJSON set.
type InteractiveButton struct {
	Name          string
	DisplayText   string
	ID            string
	URL           string
	CopyCode      string
	RawParamsJSON string
}

// InteractiveOptions configures optional experimental WhatsApp stanza flags
// for SendInteractiveButtons.
type InteractiveOptions struct {
	// IncludeBizBotNode appends <bot biz_bot="1"/> alongside the <biz> node.
	// Some personal/business accounts render interactive buttons better with it,
	// though it is experimental and may still be filtered by WhatsApp clients.
	IncludeBizBotNode bool
	// WrapViewOnce wraps InteractiveMessage inside ViewOnceMessage (legacy workaround).
	WrapViewOnce bool
	// MessageParamsJSON overrides NativeFlowMessage.MessageParamsJSON (defaults to "{}").
	MessageParamsJSON string
	// MessageVersion overrides NativeFlowMessage.MessageVersion (defaults to 1).
	MessageVersion int32
}

// SendButtons sends a legacy ButtonsMessage.
//
// whatsmeow only wraps an outgoing message in WhatsApp's interactive envelope
// when getButtonTypeFromMessage recognises the type (send.go). InteractiveMessage
// is not in that switch, ButtonsMessage is - so that is what we send.
func SendButtons(client *whatsmeow.Client, jid waTypes.JID, title, body, footer string, buttons []QuickReply) (whatsmeow.SendResponse, error) {
	if len(buttons) == 0 {
		return whatsmeow.SendResponse{}, fmt.Errorf("no buttons provided")
	}
	if len(buttons) > 3 {
		buttons = buttons[:3]
	}

	btns := make([]*waE2E.ButtonsMessage_Button, 0, len(buttons))
	for _, b := range buttons {
		btns = append(btns, &waE2E.ButtonsMessage_Button{
			ButtonID:   proto.String(b.ID),
			ButtonText: &waE2E.ButtonsMessage_Button_ButtonText{DisplayText: proto.String(b.Text)},
			Type:       waE2E.ButtonsMessage_Button_RESPONSE.Enum(),
		})
	}

	msg := &waE2E.Message{
		ButtonsMessage: &waE2E.ButtonsMessage{
			HeaderType:  waE2E.ButtonsMessage_TEXT.Enum(),
			Header:      &waE2E.ButtonsMessage_Text{Text: title},
			ContentText: proto.String(body),
			FooterText:  proto.String(footer),
			Buttons:     btns,
		},
	}
	return client.SendMessage(context.Background(), jid, msg)
}

// BuildButtonsV2Message builds the modern ButtonsMessage + Location header +
// <biz><interactive type="native_flow" v="1"><native_flow v="9" name="mixed"/></interactive></biz>
// envelope used by Baileys ButtonV2 builders.
func BuildButtonsV2Message(title, subtitle, body, footer string, buttons []QuickReply) (*waE2E.Message, []waBinary.Node, error) {
	if len(buttons) == 0 {
		return nil, nil, fmt.Errorf("no buttons provided")
	}
	if len(buttons) > 3 {
		buttons = buttons[:3]
	}

	btns := make([]*waE2E.ButtonsMessage_Button, 0, len(buttons))
	for _, b := range buttons {
		btns = append(btns, &waE2E.ButtonsMessage_Button{
			ButtonID:   proto.String(b.ID),
			ButtonText: &waE2E.ButtonsMessage_Button_ButtonText{DisplayText: proto.String(b.Text)},
			Type:       waE2E.ButtonsMessage_Button_RESPONSE.Enum(),
		})
	}

	msg := &waE2E.Message{
		MessageContextInfo: &waE2E.MessageContextInfo{
			DeviceListMetadata:        &waE2E.DeviceListMetadata{},
			DeviceListMetadataVersion: proto.Int32(2),
			MessageSecret:             randomSecret32(),
		},
		ViewOnceMessage: &waE2E.FutureProofMessage{
			Message: &waE2E.Message{
				ButtonsMessage: &waE2E.ButtonsMessage{
					HeaderType: waE2E.ButtonsMessage_LOCATION.Enum(),
					Header: &waE2E.ButtonsMessage_LocationMessage{
						LocationMessage: &waE2E.LocationMessage{
							DegreesLatitude:  proto.Float64(0),
							DegreesLongitude: proto.Float64(0),
							Name:             proto.String(title),
							Address:          proto.String(subtitle),
						},
					},
					ContentText: proto.String(body),
					FooterText:  proto.String(footer),
					Buttons:     btns,
				},
			},
		},
	}

	nodes := []waBinary.Node{
		{
			Tag: "biz",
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
			},
		},
	}
	return msg, nodes, nil
}

// SendButtonsV2 sends a ButtonV2-style ButtonsMessage with mixed native_flow biz node.
func SendButtonsV2(client *whatsmeow.Client, jid waTypes.JID, title, subtitle, body, footer string, buttons []QuickReply) (whatsmeow.SendResponse, error) {
	msg, nodes, err := BuildButtonsV2Message(title, subtitle, body, footer, buttons)
	if err != nil {
		return whatsmeow.SendResponse{}, err
	}
	return client.SendMessage(context.Background(), jid, msg, whatsmeow.SendRequestExtra{
		AdditionalNodes: &nodes,
	})
}

// BuildInteractiveMessage constructs a NativeFlow InteractiveMessage protobuf
// and its matching AdditionalNodes (<biz><interactive .../></biz>) for whatsmeow.
func BuildInteractiveMessage(title, body, footer string, buttons []InteractiveButton, opts InteractiveOptions) (*waE2E.Message, []waBinary.Node, error) {
	if len(buttons) == 0 {
		return nil, nil, fmt.Errorf("no buttons provided")
	}

	nfButtons := make([]*waE2E.InteractiveMessage_NativeFlowMessage_NativeFlowButton, 0, len(buttons))
	for _, b := range buttons {
		name := strings.TrimSpace(b.Name)
		if name == "" {
			name = "quick_reply"
		}

		paramsJSON := strings.TrimSpace(b.RawParamsJSON)
		if paramsJSON == "" {
			var payload map[string]any
			switch name {
			case "cta_url":
				payload = map[string]any{
					"display_text": b.DisplayText,
					"url":          b.URL,
					"merchant_url": b.URL,
				}
			case "cta_copy":
				code := b.CopyCode
				if code == "" {
					code = b.ID
				}
				payload = map[string]any{
					"display_text": b.DisplayText,
					"id":           b.ID,
					"copy_code":    code,
				}
			default:
				payload = map[string]any{
					"display_text": b.DisplayText,
					"id":           b.ID,
				}
			}
			raw, err := json.Marshal(payload)
			if err != nil {
				return nil, nil, fmt.Errorf("marshal button params: %w", err)
			}
			paramsJSON = string(raw)
		}

		nfButtons = append(nfButtons, &waE2E.InteractiveMessage_NativeFlowMessage_NativeFlowButton{
			Name:             proto.String(name),
			ButtonParamsJSON: proto.String(paramsJSON),
		})
	}

	msgParams := strings.TrimSpace(opts.MessageParamsJSON)
	if msgParams == "" {
		msgParams = "{}"
	}
	msgVersion := opts.MessageVersion
	if msgVersion <= 0 {
		msgVersion = 1
	}

	interactive := &waE2E.InteractiveMessage{
		Body: &waE2E.InteractiveMessage_Body{
			Text: proto.String(body),
		},
		InteractiveMessage: &waE2E.InteractiveMessage_NativeFlowMessage_{
			NativeFlowMessage: &waE2E.InteractiveMessage_NativeFlowMessage{
				Buttons:           nfButtons,
				MessageParamsJSON: proto.String(msgParams),
				MessageVersion:    proto.Int32(msgVersion),
			},
		},
	}
	if strings.TrimSpace(title) != "" {
		interactive.Header = &waE2E.InteractiveMessage_Header{
			Title:              proto.String(title),
			HasMediaAttachment: proto.Bool(false),
		}
	}
	if strings.TrimSpace(footer) != "" {
		interactive.Footer = &waE2E.InteractiveMessage_Footer{
			Text: proto.String(footer),
		}
	}

	ctxInfo := &waE2E.MessageContextInfo{
		DeviceListMetadata:        &waE2E.DeviceListMetadata{},
		DeviceListMetadataVersion: proto.Int32(2),
		MessageSecret:             randomSecret32(),
	}

	var msg *waE2E.Message
	if opts.WrapViewOnce {
		msg = &waE2E.Message{
			MessageContextInfo: ctxInfo,
			ViewOnceMessage: &waE2E.FutureProofMessage{
				Message: &waE2E.Message{
					InteractiveMessage: interactive,
				},
			},
		}
	} else {
		msg = &waE2E.Message{
			MessageContextInfo: ctxInfo,
			InteractiveMessage: interactive,
		}
	}

	// WhatsApp expects name="mixed" and v="9" for general native_flow button
	// cards across personal and business accounts.
	nodes := []waBinary.Node{
		{
			Tag: "biz",
			Content: []waBinary.Node{
				{
					Tag: "interactive",
					Attrs: waBinary.Attrs{
						"type": "native_flow",
						"v":    "1",
					},
					Content: []waBinary.Node{
						{
							Tag: "native_flow",
							Attrs: waBinary.Attrs{
								"v":    "9",
								"name": "mixed",
							},
						},
					},
				},
			},
		},
	}
	if opts.IncludeBizBotNode {
		nodes = append(nodes, waBinary.Node{
			Tag: "bot",
			Attrs: waBinary.Attrs{
				"biz_bot": "1",
			},
		})
	}

	return msg, nodes, nil
}

// SendOfferCopyButton sends a limited_time_offer copy-code interactive card,
// which renders on consumer Android/iOS where bare text-only cta_copy is dropped.
func SendOfferCopyButton(client *whatsmeow.Client, jid waTypes.JID, title, body, footer, offerText, copyCode, offerURL string) (whatsmeow.SendResponse, error) {
	params, err := json.Marshal(map[string]any{
		"limited_time_offer": map[string]any{
			"text":      offerText,
			"copy_code": copyCode,
			"url":       offerURL,
		},
	})
	if err != nil {
		return whatsmeow.SendResponse{}, err
	}
	return SendInteractiveButtons(client, jid, title, body, footer, []InteractiveButton{
		{Name: "cta_url", DisplayText: "🌐 Open Link", URL: offerURL},
	}, InteractiveOptions{
		MessageParamsJSON: string(params),
	})
}

// SendInteractiveButtons sends an experimental NativeFlow InteractiveMessage
// via whatsmeow SendRequestExtra.AdditionalNodes.
func SendInteractiveButtons(client *whatsmeow.Client, jid waTypes.JID, title, body, footer string, buttons []InteractiveButton, opts InteractiveOptions) (whatsmeow.SendResponse, error) {
	msg, nodes, err := BuildInteractiveMessage(title, body, footer, buttons, opts)
	if err != nil {
		return whatsmeow.SendResponse{}, err
	}
	return client.SendMessage(context.Background(), jid, msg, whatsmeow.SendRequestExtra{
		AdditionalNodes: &nodes,
	})
}

// SendInteractiveQuickReplies is a convenience wrapper around SendInteractiveButtons
// for simple quick-reply buttons.
func SendInteractiveQuickReplies(client *whatsmeow.Client, jid waTypes.JID, title, body, footer string, buttons []QuickReply, opts InteractiveOptions) (whatsmeow.SendResponse, error) {
	items := make([]InteractiveButton, 0, len(buttons))
	for _, b := range buttons {
		items = append(items, InteractiveButton{
			Name:        "quick_reply",
			DisplayText: b.Text,
			ID:          b.ID,
		})
	}
	return SendInteractiveButtons(client, jid, title, body, footer, items, opts)
}

// SendQuickButtonsOrText sends a NativeFlow quick-reply interactive card and
// transparently falls back to a regular text reply if sending fails.
func SendQuickButtonsOrText(client *whatsmeow.Client, jid waTypes.JID, title, body, footer string, buttons []QuickReply) (whatsmeow.SendResponse, error) {
	if len(buttons) > 0 {
		if resp, err := SendInteractiveQuickReplies(client, jid, title, body, footer, buttons, InteractiveOptions{}); err == nil {
			return resp, nil
		}
	}
	fallback := body
	if strings.TrimSpace(title) != "" && !strings.HasPrefix(strings.TrimSpace(body), strings.TrimSpace(title)) {
		fallback = "*" + strings.TrimSpace(title) + "*\n\n" + body
	}
	return SendReply(client, jid, strings.TrimSpace(fallback))
}

// SendInteractiveButtonsOrText sends a NativeFlow card with mixed button types
// (e.g. quick_reply + cta_url) and falls back to plain text on error.
func SendInteractiveButtonsOrText(client *whatsmeow.Client, jid waTypes.JID, title, body, footer string, buttons []InteractiveButton) (whatsmeow.SendResponse, error) {
	if len(buttons) > 0 {
		if resp, err := SendInteractiveButtons(client, jid, title, body, footer, buttons, InteractiveOptions{}); err == nil {
			return resp, nil
		}
	}
	fallback := body
	if strings.TrimSpace(title) != "" && !strings.HasPrefix(strings.TrimSpace(body), strings.TrimSpace(title)) {
		fallback = "*" + strings.TrimSpace(title) + "*\n\n" + body
	}
	return SendReply(client, jid, strings.TrimSpace(fallback))
}

// SendImageQuickButtonsOrImage uploads imgBytes and sends an interactive card
// with an image header and NativeFlow quick-reply buttons, falling back to a
// normal SendImageData message if sending the interactive card fails.
func SendImageQuickButtonsOrImage(
	ctx context.Context,
	client *whatsmeow.Client,
	jid waTypes.JID,
	imgBytes []byte,
	mime, title, caption, footer string,
	buttons []QuickReply,
) (whatsmeow.SendResponse, error) {
	if len(buttons) == 0 || len(imgBytes) == 0 {
		return SendImageData(ctx, client, jid, imgBytes, mime, caption)
	}
	uploaded, err := client.Upload(ctx, imgBytes, whatsmeow.MediaImage)
	if err != nil {
		return SendImageData(ctx, client, jid, imgBytes, mime, caption)
	}
	if strings.TrimSpace(mime) == "" {
		mime = "image/jpeg"
	}

	items := make([]InteractiveButton, 0, len(buttons))
	for _, b := range buttons {
		items = append(items, InteractiveButton{
			Name:        "quick_reply",
			DisplayText: b.Text,
			ID:          b.ID,
		})
	}
	msg, nodes, buildErr := BuildInteractiveMessage(title, caption, footer, items, InteractiveOptions{})
	if buildErr != nil {
		return SendImageData(ctx, client, jid, imgBytes, mime, caption)
	}
	imgMsg := &waE2E.ImageMessage{
		URL:           proto.String(uploaded.URL),
		DirectPath:    proto.String(uploaded.DirectPath),
		MediaKey:      uploaded.MediaKey,
		Mimetype:      proto.String(mime),
		FileSHA256:    uploaded.FileSHA256,
		FileEncSHA256: uploaded.FileEncSHA256,
		FileLength:    proto.Uint64(uploaded.FileLength),
	}
	if im := msg.GetInteractiveMessage(); im != nil {
		if im.Header == nil {
			im.Header = &waE2E.InteractiveMessage_Header{}
		}
		im.Header.HasMediaAttachment = proto.Bool(true)
		im.Header.Media = &waE2E.InteractiveMessage_Header_ImageMessage{ImageMessage: imgMsg}
	}

	resp, sendErr := client.SendMessage(ctx, jid, msg, whatsmeow.SendRequestExtra{
		AdditionalNodes: &nodes,
	})
	if sendErr != nil {
		return SendImageData(ctx, client, jid, imgBytes, mime, caption)
	}
	return resp, nil
}

// RenderButtonsAsText is the fallback listing for clients without button support.
func RenderButtonsAsText(buttons []QuickReply) string {
	var b strings.Builder
	for i, br := range buttons {
		fmt.Fprintf(&b, "%d. %s\n", i+1, br.Text)
	}
	return strings.TrimRight(b.String(), "\n")
}

// SelectRow is a single selectable item inside a NativeFlow single_select list menu.
type SelectRow struct {
	Title       string
	Description string
	ID          string
}

// SelectSection groups rows under a section heading inside a single_select menu.
type SelectSection struct {
	Title string
	Rows  []SelectRow
}

// SendSingleSelectOrText sends a NativeFlow interactive single_select dropdown
// menu (with optional extra quick-reply buttons) and falls back cleanly to
// plain numbered text if NativeFlow delivery fails.
func SendSingleSelectOrText(
	client *whatsmeow.Client,
	jid waTypes.JID,
	title, body, footer, buttonLabel string,
	sections []SelectSection,
	extraButtons []InteractiveButton,
) (whatsmeow.SendResponse, error) {
	if client == nil {
		return whatsmeow.SendResponse{}, nil
	}
	if strings.TrimSpace(buttonLabel) == "" {
		buttonLabel = "📋 Select Option"
	}

	type wireRow struct {
		Title       string `json:"title"`
		Description string `json:"description,omitempty"`
		ID          string `json:"id"`
	}
	type wireSection struct {
		Title string    `json:"title"`
		Rows  []wireRow `json:"rows"`
	}
	wireSections := make([]wireSection, 0, len(sections))
	for _, sec := range sections {
		if len(sec.Rows) == 0 {
			continue
		}
		rows := make([]wireRow, 0, len(sec.Rows))
		for _, r := range sec.Rows {
			rows = append(rows, wireRow{
				Title:       r.Title,
				Description: r.Description,
				ID:          r.ID,
			})
		}
		wireSections = append(wireSections, wireSection{
			Title: sec.Title,
			Rows:  rows,
		})
	}

	if len(wireSections) > 0 {
		params, err := json.Marshal(map[string]any{
			"title":    buttonLabel,
			"sections": wireSections,
		})
		if err == nil {
			btns := make([]InteractiveButton, 0, 1+len(extraButtons))
			btns = append(btns, InteractiveButton{
				Name:          "single_select",
				DisplayText:   buttonLabel,
				RawParamsJSON: string(params),
			})
			btns = append(btns, extraButtons...)
			if resp, sendErr := SendInteractiveButtons(client, jid, title, body, footer, btns, InteractiveOptions{}); sendErr == nil {
				return resp, nil
			}
		}
	}

	// Clean plain-text fallback when interactive single_select cannot be delivered.
	var b strings.Builder
	if strings.TrimSpace(title) != "" {
		b.WriteString("*" + strings.TrimSpace(title) + "*\n")
	}
	if strings.TrimSpace(body) != "" {
		b.WriteString(strings.TrimSpace(body) + "\n")
	}
	for _, sec := range sections {
		if len(sec.Rows) == 0 {
			continue
		}
		b.WriteString("\n*" + sec.Title + "*\n")
		for _, r := range sec.Rows {
			if r.Description != "" {
				b.WriteString("• " + r.Title + " — `" + r.Description + "`\n")
			} else {
				b.WriteString("• " + r.Title + "\n")
			}
		}
	}
	if strings.TrimSpace(footer) != "" {
		b.WriteString("\n_" + strings.TrimSpace(footer) + "_")
	}
	return SendReply(client, jid, strings.TrimSpace(b.String()))
}

// ExtractButtonID returns the chosen button ID, or "" for non-button messages.
func ExtractButtonID(msg *waE2E.Message) string {
	core := UnwrapMessage(msg)
	if core == nil {
		return ""
	}
	if br := core.GetButtonsResponseMessage(); br != nil {
		return br.GetSelectedButtonID()
	}
	if lr := core.GetListResponseMessage(); lr != nil {
		if ssr := lr.GetSingleSelectReply(); ssr != nil && ssr.GetSelectedRowID() != "" {
			return ssr.GetSelectedRowID()
		}
		return lr.GetTitle()
	}
	if tr := core.GetTemplateButtonReplyMessage(); tr != nil {
		return tr.GetSelectedID()
	}
	if ir := core.GetInteractiveResponseMessage(); ir != nil {
		if nf := ir.GetNativeFlowResponseMessage(); nf != nil {
			raw := strings.TrimSpace(nf.GetParamsJSON())
			if raw != "" {
				var parsed struct {
					ID            string `json:"id"`
					SelectedRowID string `json:"selectedRowId"`
				}
				if json.Unmarshal([]byte(raw), &parsed) == nil {
					if parsed.ID != "" {
						return parsed.ID
					}
					if parsed.SelectedRowID != "" {
						return parsed.SelectedRowID
					}
				}
				return raw
			}
		}
		if body := ir.GetBody(); body != nil && body.GetText() != "" {
			return body.GetText()
		}
	}
	return ""
}
