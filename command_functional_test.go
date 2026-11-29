package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"bot/ai"
	db "bot/databases"
	"bot/handlers"
	"bot/utils"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	waTypes "go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"
	"google.golang.org/protobuf/proto"
)

func newTestClientAndStore(t *testing.T) (*whatsmeow.Client, *db.BotStore, func()) {
	t.Helper()
	dir := t.TempDir()
	botStore, err := db.OpenBotStore(filepath.Join(dir, "botdata.db"))
	if err != nil {
		t.Fatalf("OpenBotStore: %v", err)
	}
	prevStore := db.GetBotStore()
	db.SetBotStore(botStore)

	noop := &store.NoopStore{}
	selfJID := waTypes.NewJID("628111222333", waTypes.DefaultUserServer)
	dev := &store.Device{
		ID:            &selfJID,
		PushName:      "TestBot",
		Identities:    noop,
		Sessions:      noop,
		PreKeys:       noop,
		SenderKeys:    noop,
		AppStateKeys:  noop,
		AppState:      noop,
		Contacts:      noop,
		ChatSettings:  noop,
		MsgSecrets:    noop,
		PrivacyTokens: noop,
		EventBuffer:   noop,
		LIDs:          noop,
		Container:     noop,
		Initialized:   true,
	}
	cli := whatsmeow.NewClient(dev, waLog.Noop)

	cleanup := func() {
		db.SetBotStore(prevStore)
		botStore.Close()
	}
	return cli, botStore, cleanup
}

func makeEventMsg(chat, sender waTypes.JID, isGroup, isFromMe bool, text string) *events.Message {
	return &events.Message{
		Info: waTypes.MessageInfo{
			MessageSource: waTypes.MessageSource{
				Chat:     chat,
				Sender:   sender,
				IsGroup:  isGroup,
				IsFromMe: isFromMe,
			},
			ID:        "TEST-ID-1",
			PushName:  "Alice",
			Timestamp: time.Now(),
		},
		Message: &waE2E.Message{Conversation: proto.String(text)},
	}
}

func makeTestWAV(durationSec float64, sampleRate int) []byte {
	numSamples := int(durationSec * float64(sampleRate))
	dataSize := numSamples * 2 // 16-bit mono PCM
	var buf bytes.Buffer
	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(36+dataSize))
	buf.WriteString("WAVEfmt ")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(16))           // PCM chunk size
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))            // PCM format
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))            // mono
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sampleRate))   // sample rate
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sampleRate*2)) // byte rate
	_ = binary.Write(&buf, binary.LittleEndian, uint16(2))            // block align
	_ = binary.Write(&buf, binary.LittleEndian, uint16(16))           // bits per sample
	buf.WriteString("data")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(dataSize))
	for i := 0; i < numSamples; i++ {
		s := int16(12000 * math.Sin(2*math.Pi*440*float64(i)/float64(sampleRate)))
		_ = binary.Write(&buf, binary.LittleEndian, s)
	}
	return buf.Bytes()
}

func makeTestPNG(w, h int, col color.RGBA) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, col)
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func TestSubcommandAliasesFunctional(t *testing.T) {
	cli, botStore, cleanup := newTestClientAndStore(t)
	defer cleanup()

	groupJID := waTypes.NewJID("120363000999888", waTypes.GroupServer)
	ownerJID := waTypes.NewJID("628111222333", waTypes.DefaultUserServer)
	memberJID := waTypes.NewJID("628555444333", waTypes.DefaultUserServer)
	gid := groupJID.ToNonAD().String()

	// 1. Attendance aliases: mulaiabsen (owner/admin), absen (regular non-admin member!), cekabsen, delabsen
	handlers.HandleCommand(cli, makeEventMsg(groupJID, ownerJID, true, true, ".mulaiabsen Rapat Mingguan"))
	rec, err := botStore.GetAttendance(gid)
	if err != nil || rec == nil || rec.Title != "Rapat Mingguan" {
		t.Fatalf(".mulaiabsen failed to create attendance record: rec=%+v err=%v", rec, err)
	}

	// Regular non-admin member marks attendance via .absen (must NOT require admin!)
	if cmd := handlers.Commands["absen"]; cmd.Name != "present" || cmd.AdminOnly {
		t.Fatalf(".absen must route to non-admin 'present' command, got name=%q adminOnly=%v", cmd.Name, cmd.AdminOnly)
	}
	handlers.HandleCommand(cli, makeEventMsg(groupJID, memberJID, true, false, ".absen"))
	rec, _ = botStore.GetAttendance(gid)
	if rec == nil || rec.Present["628555444333"] == "" {
		t.Fatalf(".absen did not record member attendance: %+v", rec)
	}

	handlers.HandleCommand(cli, makeEventMsg(groupJID, ownerJID, true, true, ".cekabsen"))
	handlers.HandleCommand(cli, makeEventMsg(groupJID, ownerJID, true, true, ".delabsen"))
	if rec, _ = botStore.GetAttendance(gid); rec != nil {
		t.Fatalf(".delabsen failed to clear attendance: %+v", rec)
	}

	// 2. BadWord aliases: addbadword, listbadword, delbadword
	handlers.HandleCommand(cli, makeEventMsg(groupJID, ownerJID, true, true, ".addbadword toxicword"))
	cfg, _ := botStore.GetGroupConfig(gid)
	if !cfg.BadWordEnabled || len(cfg.BadWords) != 1 || cfg.BadWords[0] != "toxicword" {
		t.Fatalf(".addbadword failed: enabled=%v words=%v", cfg.BadWordEnabled, cfg.BadWords)
	}
	handlers.HandleCommand(cli, makeEventMsg(groupJID, ownerJID, true, true, ".listbadword"))
	handlers.HandleCommand(cli, makeEventMsg(groupJID, ownerJID, true, true, ".delbadword toxicword"))
	cfg, _ = botStore.GetGroupConfig(gid)
	if len(cfg.BadWords) != 0 {
		t.Fatalf(".delbadword failed to remove word: %v", cfg.BadWords)
	}

	// 3. AutoRespon aliases: addrespon, listrespon, delrespon, resetrespon
	handlers.HandleCommand(cli, makeEventMsg(groupJID, ownerJID, true, true, ".addrespon halo | hai juga"))
	cfg, _ = botStore.GetGroupConfig(gid)
	if cfg.AutoRespon["halo"] != "hai juga" {
		t.Fatalf(".addrespon failed: %+v", cfg.AutoRespon)
	}
	handlers.HandleCommand(cli, makeEventMsg(groupJID, ownerJID, true, true, ".listrespon"))
	handlers.HandleCommand(cli, makeEventMsg(groupJID, ownerJID, true, true, ".delrespon halo"))
	cfg, _ = botStore.GetGroupConfig(gid)
	if _, exists := cfg.AutoRespon["halo"]; exists {
		t.Fatalf(".delrespon failed: %+v", cfg.AutoRespon)
	}
	handlers.HandleCommand(cli, makeEventMsg(groupJID, ownerJID, true, true, ".addrespon ping | pong"))
	handlers.HandleCommand(cli, makeEventMsg(groupJID, ownerJID, true, true, ".resetrespon"))
	cfg, _ = botStore.GetGroupConfig(gid)
	if len(cfg.AutoRespon) != 0 {
		t.Fatalf(".resetrespon failed to clear auto-responses: %+v", cfg.AutoRespon)
	}

	// 4. Downloader short aliases must all resolve to their primary commands
	dlAliases := map[string]string{
		"igdl":      "instagram",
		"ig":        "instagram",
		"igreel":    "instagram",
		"fbdl":      "facebook",
		"twdl":      "twitter",
		"xdl":       "twitter",
		"ttdl":      "tiktok",
		"tiktokdl":  "tiktok",
		"pindl":     "pinterestdownloader",
		"ytdl":      "youtube",
		"threadsdl": "threads",
	}
	for alias, wantPrimary := range dlAliases {
		cmd, ok := handlers.Commands[alias]
		if !ok || cmd.Name != wantPrimary {
			t.Fatalf("downloader alias %q resolved to ok=%v name=%q, want %q", alias, ok, cmd.Name, wantPrimary)
		}
	}
}

func TestStatefulGroupAndEconomyCommands(t *testing.T) {
	cli, botStore, cleanup := newTestClientAndStore(t)
	defer cleanup()

	groupJID := waTypes.NewJID("120363000777666", waTypes.GroupServer)
	ownerJID := waTypes.NewJID("628111222333", waTypes.DefaultUserServer)
	userJID := waTypes.NewJID("628777888999", waTypes.DefaultUserServer)
	gid := groupJID.ToNonAD().String()

	// Rules
	handlers.HandleCommand(cli, makeEventMsg(groupJID, ownerJID, true, true, ".setrules Be kind and respectful."))
	val, ok, _ := botStore.GetKV("rules:" + gid)
	if !ok || val != "Be kind and respectful." {
		t.Fatalf(".setrules failed: ok=%v val=%q", ok, val)
	}
	handlers.HandleCommand(cli, makeEventMsg(groupJID, ownerJID, true, true, ".delrules"))
	val, _, _ = botStore.GetKV("rules:" + gid)
	if val != "" {
		t.Fatalf(".delrules failed: val=%q", val)
	}

	// Owner economy commands with @phone target & transfer with @phone target
	// Note: new users start with a default balance of 100 coins in BotStore.
	handlers.HandleCommand(cli, makeEventMsg(groupJID, ownerJID, true, true, ".addpoint @628777888999 500"))
	u, _ := botStore.GetUser("628777888999")
	if u.Balance != 600 {
		t.Fatalf(".addpoint @phone failed: got balance=%d want 600", u.Balance)
	}
	handlers.HandleCommand(cli, makeEventMsg(groupJID, ownerJID, true, true, ".delpoint @628777888999 100"))
	u, _ = botStore.GetUser("628777888999")
	if u.Balance != 500 {
		t.Fatalf(".delpoint @phone failed: got balance=%d want 500", u.Balance)
	}
	handlers.HandleCommand(cli, makeEventMsg(groupJID, userJID, true, false, ".transfer @628111222333 150"))
	uSender, _ := botStore.GetUser("628777888999")
	uRecv, _ := botStore.GetUser("628111222333")
	if uSender.Balance != 350 || uRecv.Balance != 250 {
		t.Fatalf(".transfer @phone failed: sender=%d recv=%d (want 350, 250)", uSender.Balance, uRecv.Balance)
	}
	uBefore, _ := botStore.GetUser("628777888999")
	handlers.HandleCommand(cli, makeEventMsg(groupJID, ownerJID, true, true, ".addexp @628777888999 600"))
	u, _ = botStore.GetUser("628777888999")
	if u.XP != uBefore.XP+600 || u.Level != 3 {
		t.Fatalf(".addexp @phone failed: xp=%d (before=%d) level=%d", u.XP, uBefore.XP, u.Level)
	}
	handlers.HandleCommand(cli, makeEventMsg(groupJID, ownerJID, true, true, ".delexp @628777888999 100"))
	uAfterDel, _ := botStore.GetUser("628777888999")
	if uAfterDel.XP != u.XP-100 {
		t.Fatalf(".delexp @phone failed: xp=%d want %d", uAfterDel.XP, u.XP-100)
	}
	handlers.HandleCommand(cli, makeEventMsg(groupJID, ownerJID, true, true, ".resetpoint @628777888999"))
	u, _ = botStore.GetUser("628777888999")
	if u.Balance != 0 {
		t.Fatalf(".resetpoint @phone failed: bal=%d", u.Balance)
	}

	// Group voting lifecycle
	handlers.HandleCommand(cli, makeEventMsg(groupJID, ownerJID, true, true, ".vote Pizza for Friday?"))
	handlers.HandleCommand(cli, makeEventMsg(groupJID, userJID, true, false, ".upvote"))
	handlers.HandleCommand(cli, makeEventMsg(groupJID, userJID, true, false, ".devote"))
	handlers.HandleCommand(cli, makeEventMsg(groupJID, userJID, true, false, ".cekvote"))
	handlers.HandleCommand(cli, makeEventMsg(groupJID, ownerJID, true, true, ".delvote"))

	// Family100 + hint + nyerah lifecycle
	handlers.HandleCommand(cli, makeEventMsg(groupJID, userJID, true, false, ".family100"))
	handlers.HandleCommand(cli, makeEventMsg(groupJID, userJID, true, false, ".hint"))
	handlers.HandleCommand(cli, makeEventMsg(groupJID, userJID, true, false, ".nyerah"))

	// Custom group list
	handlers.HandleCommand(cli, makeEventMsg(groupJID, ownerJID, true, true, ".addlist promo | Diskon 50%"))
	handlers.HandleCommand(cli, makeEventMsg(groupJID, userJID, true, false, ".list promo"))
	handlers.HandleCommand(cli, makeEventMsg(groupJID, ownerJID, true, true, ".dellist promo"))

	// Watermark persistence
	handlers.HandleCommand(cli, makeEventMsg(groupJID, userJID, true, false, ".setwm MyPack | Alice"))
	wm, ok, _ := botStore.GetKV("wm:628777888999")
	if !ok || wm != "MyPack | Alice" {
		t.Fatalf(".setwm failed: ok=%v wm=%q", ok, wm)
	}
	handlers.HandleCommand(cli, makeEventMsg(groupJID, userJID, true, false, ".resetwm"))
}

func TestRealFFmpegAudioFXAndOpusAndAnimatedWebP(t *testing.T) {
	ffPath, cleanup, err := utils.GetFFmpegPath()
	if err != nil {
		t.Fatalf("GetFFmpegPath: %v", err)
	}
	defer cleanup()
	if err := exec.Command(ffPath, "-version").Run(); err != nil {
		t.Skipf("real ffmpeg not executable in this environment: %v", err)
	}

	tmpDir := t.TempDir()
	wavPath := filepath.Join(tmpDir, "tone.wav")
	wavBytes := makeTestWAV(1.5, 44100)
	if err := os.WriteFile(wavPath, wavBytes, 0600); err != nil {
		t.Fatalf("write wav: %v", err)
	}

	// 1. Test ALL 13 audiofx FFmpeg filters with -ar 44100 (especially deep/fat/nightcore/squirrel!)
	filters := map[string]string{
		"bass":      "equalizer=f=54:width_type=o:width=2:g=18",
		"blown":     "acrusher=.1:1:64:0:log",
		"deep":      "atempo=4/4,asetrate=44500*2/3",
		"earrape":   "volume=12",
		"fast":      "atempo=1.63,asetrate=44100",
		"fat":       "atempo=1.6,asetrate=22100",
		"nightcore": "aresample=48000,asetrate=48000*1.25",
		"reverse":   "areverse",
		"robot":     "afftfilt=real='hypot(re,im)*sin(0)':imag='hypot(re,im)*cos(0)':win_size=512:overlap=0.75",
		"slow":      "atempo=0.7,asetrate=44100",
		"squirrel":  "atempo=0.5,asetrate=65100",
		"8d":        "apulsator=hz=0.125",
		"echo":      "aecho=0.8:0.9:1000:0.3",
	}
	for name, flt := range filters {
		outMP3 := filepath.Join(tmpDir, name+".mp3")
		out, err := exec.Command(ffPath, "-y", "-i", wavPath, "-vn", "-af", flt, "-ar", "44100", "-c:a", "libmp3lame", "-b:a", "128k", outMP3).CombinedOutput()
		if err != nil {
			t.Errorf("audiofx preset %q failed: %v\n%s", name, err, string(out))
			continue
		}
		info, err := os.Stat(outMP3)
		if err != nil || info.Size() < 1000 {
			t.Errorf("audiofx preset %q produced invalid mp3 size=%d err=%v", name, info.Size(), err)
		}
	}

	// 2. Test ConvertToOpus (voice note up to 180s) vs ConvertToStickerOpus (capped at 10s)
	longWAV := makeTestWAV(13.0, 16000)
	oggFull, durFull, err := utils.ConvertToOpus(longWAV, 180)
	if err != nil || len(oggFull) < 1000 || durFull < 12 {
		t.Fatalf("ConvertToOpus failed or truncated 13s voice note: len=%d dur=%d err=%v", len(oggFull), durFull, err)
	}
	oggSticker, durSticker, err := utils.ConvertToStickerOpus(longWAV, 99)
	if err != nil || len(oggSticker) < 1000 || durSticker > 11 {
		t.Fatalf("ConvertToStickerOpus failed or didn't cap duration: len=%d dur=%d err=%v", len(oggSticker), durSticker, err)
	}

	// 3. Test static PNG -> WebP -> EXIF -> PNG roundtrip
	srcPNG := makeTestPNG(200, 150, color.RGBA{30, 180, 90, 255})
	staticWebP, err := utils.ConvertImageToWebP(srcPNG, false, "TestPack", "TestAuthor")
	if err != nil || len(staticWebP) < 100 {
		t.Fatalf("ConvertImageToWebP failed: len=%d err=%v", len(staticWebP), err)
	}
	if !bytes.Contains(staticWebP, []byte("TestPack")) {
		t.Fatalf("static WebP missing EXIF pack name")
	}
	roundPNG, err := utils.WebPToPNG(staticWebP)
	if err != nil || len(roundPNG) < 100 {
		t.Fatalf("WebPToPNG (static) failed: err=%v", err)
	}
	if _, err := png.Decode(bytes.NewReader(roundPNG)); err != nil {
		t.Fatalf("WebPToPNG (static) produced invalid PNG: %v", err)
	}

	// 4. Test animated MP4 -> Animated WebP -> SWM EXIF re-injection -> WebPToPNG -> WebPToMP4
	mp4Path := filepath.Join(tmpDir, "anim.mp4")
	if out, err := exec.Command(ffPath, "-y", "-f", "lavfi", "-i", "testsrc=duration=1.2:size=128x128:rate=8", "-c:v", "libx264", "-pix_fmt", "yuv420p", mp4Path).CombinedOutput(); err != nil {
		t.Fatalf("generate test mp4 failed: %v\n%s", err, string(out))
	}
	mp4Bytes, _ := os.ReadFile(mp4Path)
	animWebP, err := utils.ConvertVideoToAnimatedWebP(mp4Bytes, 4, false, "AnimPack", "AnimAuthor")
	if err != nil || len(animWebP) < 500 {
		t.Fatalf("ConvertVideoToAnimatedWebP failed: len=%d err=%v", len(animWebP), err)
	}
	if !bytes.Contains(animWebP, []byte("ANMF")) {
		t.Fatalf("animated WebP missing ANMF chunks")
	}

	// Re-inject EXIF like .swm does — must preserve ANMF animation chunks AND update pack name!
	retagged := utils.InjectWebPEXIF(animWebP, utils.BuildStickerEXIF("NewPack", "NewAuthor", []string{"🔥"}))
	if !bytes.Contains(retagged, []byte("ANMF")) || !bytes.Contains(retagged, []byte("NewPack")) {
		t.Fatalf("InjectWebPEXIF on animated WebP broke animation or EXIF")
	}

	// .toimage on animated WebP
	animPNG, err := utils.WebPToPNG(retagged)
	if err != nil {
		t.Fatalf("WebPToPNG (animated) failed: %v", err)
	}
	if _, err := png.Decode(bytes.NewReader(animPNG)); err != nil {
		t.Fatalf("WebPToPNG (animated) produced invalid PNG: %v", err)
	}

	// .tovideo / .togif on animated WebP
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	outMP4, secs, thumb, err := utils.WebPToMP4(ctx, retagged)
	if err != nil || len(outMP4) < 1000 {
		t.Fatalf("WebPToMP4 (animated) failed: len=%d secs=%d err=%v", len(outMP4), secs, err)
	}
	if len(thumb) == 0 {
		t.Logf("note: thumbnail empty for short clip (secs=%d)", secs)
	}
}

func TestHelpersMIMEAndTargetAndUTF8AndAIModel(t *testing.T) {
	// MediaMIME must NEVER return caption text!
	imgMsg := &waE2E.Message{
		ImageMessage: &waE2E.ImageMessage{
			Caption:  proto.String("hello this is a caption"),
			Mimetype: proto.String("image/png"),
		},
	}
	if got := utils.MediaMIME(imgMsg, nil); got != "image/png" {
		t.Fatalf("MediaMIME got %q want image/png", got)
	}
	// Fallback sniffing when protobuf MIME is empty
	pngBytes := makeTestPNG(16, 16, color.RGBA{255, 0, 0, 255})
	if got := utils.MediaMIME(&waE2E.Message{ImageMessage: &waE2E.ImageMessage{Caption: proto.String("cap")}}, pngBytes); got != "image/png" {
		t.Fatalf("MediaMIME sniff got %q want image/png", got)
	}

	// NormalizeTarget
	cases := map[string]string{
		"@628123456789":                  "628123456789",
		"+62 812-3456-789":               "628123456789",
		"628123456789@s.whatsapp.net":    "628123456789",
		"628123456789:12@s.whatsapp.net": "628123456789",
		"ALL":                            "all",
	}
	for in, want := range cases {
		if got := utils.NormalizeTarget(in); got != want {
			t.Errorf("NormalizeTarget(%q) = %q, want %q", in, got, want)
		}
	}

	// TruncateRunes must preserve UTF-8 validity with emoji/Japanese
	s := "🌸🔥🎉こんにちは世界HaloDunia"
	tr := utils.TruncateRunes(s, 5, "...")
	if !utf8.ValidString(tr) || tr != "🌸🔥🎉こん..." {
		t.Fatalf("TruncateRunes broken: %q", tr)
	}

	// AI GetDefaultModel + GetCachedModel fallback
	prevProviders := ai.AppConfig.Providers
	ai.AppConfig.Providers = []ai.ProviderConfig{
		{Name: "groq", BaseURL: "https://api.groq.com/openai/v1", APIKeys: []string{"test-key"}},
	}
	defer func() { ai.AppConfig.Providers = prevProviders }()

	defModel := ai.GetDefaultModel()
	if !strings.HasPrefix(defModel, "groq/") {
		t.Fatalf("GetDefaultModel() = %q, want groq/...", defModel)
	}
	cm, err := ai.GetCachedModel(defModel)
	if err != nil || cm.Provider == nil || cm.ActualID == "" {
		t.Fatalf("GetCachedModel(%q) failed: %+v err=%v", defModel, cm, err)
	}
}
