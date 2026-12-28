package db

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestChatStorePruneQuotaTTLAndMessages(t *testing.T) {
	dir := t.TempDir()
	mediaRoot := filepath.Join(dir, "webmedia")
	cs, err := OpenChatStore(filepath.Join(dir, "webchat.db"), mediaRoot)
	if err != nil {
		t.Fatalf("OpenChatStore: %v", err)
	}
	defer cs.Close()

	now := time.Now()
	const acct = "628111"

	// Create 3 media files of 1000 bytes each with distinct modification times.
	payload := bytes.Repeat([]byte("A"), 1000)
	for i := 0; i < 3; i++ {
		msgID := fmt.Sprintf("M-%d", i)
		rel, err := cs.SaveMediaFile(acct, msgID, ".jpg", payload)
		if err != nil {
			t.Fatalf("SaveMediaFile %d: %v", i, err)
		}
		full := filepath.Join(mediaRoot, rel)
		// M-0 is expired (10 days old), M-1 is 2 days old, M-2 is fresh.
		mod := now.Add(-time.Duration(2-i) * 24 * time.Hour)
		if i == 0 {
			mod = now.Add(-10 * 24 * time.Hour)
		}
		if err := os.Chtimes(full, mod, mod); err != nil {
			t.Fatalf("Chtimes: %v", err)
		}

		ts := now.Add(-time.Duration(2-i) * time.Hour).Unix()
		if i == 0 {
			ts = now.Add(-10 * 24 * time.Hour).Unix()
		}
		cs.RecordMessage(StoredMessage{
			AccountID:  acct,
			MsgID:      msgID,
			ChatJID:    "628222@s.whatsapp.net",
			SenderJID:  "628222@s.whatsapp.net",
			SenderName: "Alice",
			MsgType:    "image",
			MediaMime:  "image/jpeg",
			MediaPath:  rel,
			MediaProto: []byte("proto-bytes"),
			Timestamp:  ts,
		})
	}

	// Add an expired avatar file (>24h old).
	avatarDir := filepath.Join(mediaRoot, "avatars", acct)
	if err := os.MkdirAll(avatarDir, 0755); err != nil {
		t.Fatalf("mkdir avatars: %v", err)
	}
	avatarPath := filepath.Join(avatarDir, "old.jpg")
	if err := os.WriteFile(avatarPath, payload, 0644); err != nil {
		t.Fatalf("write avatar: %v", err)
	}
	oldAvatarTime := now.Add(-48 * time.Hour)
	_ = os.Chtimes(avatarPath, oldAvatarTime, oldAvatarTime)

	cs.Flush()

	// Cap media at 1500 bytes (so only 1 fresh 1000B file fits), TTL 7 days, MaxMessages 2.
	res := cs.PruneStorage(StoragePolicy{
		MaxMediaBytes:    1500,
		MediaTTL:         7 * 24 * time.Hour,
		AvatarTTL:        24 * time.Hour,
		MaxMessages:      2,
		MessageRetention: 30 * 24 * time.Hour,
		MediaProtoTTL:    7 * 24 * time.Hour,
	})

	if res.FilesRemoved < 3 {
		t.Fatalf("expected at least 3 files removed (expired avatar + M-0 TTL + M-1 quota), got %+v", res)
	}
	if res.RemainingMediaBytes > 1500 {
		t.Fatalf("expected remaining media <= 1500B, got %d", res.RemainingMediaBytes)
	}
	if res.MessagesDeleted != 1 {
		t.Fatalf("expected 1 oldest message deleted by MaxMessages=2, got %d", res.MessagesDeleted)
	}

	// Newest message M-2 must remain intact with its media file still on disk.
	m2, err := cs.GetMessage(acct, "M-2")
	if err != nil || m2 == nil || m2.MediaPath == "" {
		t.Fatalf("expected M-2 intact with media path, got %+v (err=%v)", m2, err)
	}
	if _, err := os.Stat(filepath.Join(mediaRoot, m2.MediaPath)); err != nil {
		t.Fatalf("expected M-2 media file to still exist: %v", err)
	}

	// M-1 was evicted by byte quota, so its DB media_path should be cleared.
	m1, err := cs.GetMessage(acct, "M-1")
	if err != nil || m1 == nil {
		t.Fatalf("expected M-1 row to remain, err=%v", err)
	}
	if m1.MediaPath != "" {
		t.Fatalf("expected evicted M-1 media_path to be cleared, got %q", m1.MediaPath)
	}

	// Expired avatar must be gone.
	if _, err := os.Stat(avatarPath); !os.IsNotExist(err) {
		t.Fatalf("expected expired avatar to be removed")
	}
}

func TestChatStorePurgeAndDeleteAccountData(t *testing.T) {
	dir := t.TempDir()
	mediaRoot := filepath.Join(dir, "webmedia")
	cs, err := OpenChatStore(filepath.Join(dir, "webchat.db"), mediaRoot)
	if err != nil {
		t.Fatalf("OpenChatStore: %v", err)
	}
	defer cs.Close()

	for _, acct := range []string{"acctA", "acctB"} {
		rel, err := cs.SaveMediaFile(acct, "ID-1", ".jpg", []byte("jpeg-data"))
		if err != nil {
			t.Fatalf("SaveMediaFile %s: %v", acct, err)
		}
		cs.RecordMessage(StoredMessage{
			AccountID:  acct,
			MsgID:      "ID-1",
			ChatJID:    "628999@s.whatsapp.net",
			SenderJID:  "628999@s.whatsapp.net",
			SenderName: "User",
			MsgType:    "image",
			MediaMime:  "image/jpeg",
			MediaPath:  rel,
			MediaProto: []byte("proto"),
			Timestamp:  time.Now().Unix(),
		})
	}
	cs.Flush()

	// Delete acctA only; acctB must remain untouched.
	cs.DeleteAccountData("acctA")
	if _, err := cs.GetMessage("acctA", "ID-1"); err == nil {
		t.Fatalf("expected acctA message to be deleted")
	}
	if _, err := os.Stat(filepath.Join(mediaRoot, "acctA")); !os.IsNotExist(err) {
		t.Fatalf("expected acctA media directory to be removed")
	}
	if bMsg, err := cs.GetMessage("acctB", "ID-1"); err != nil || bMsg == nil || bMsg.MediaPath == "" {
		t.Fatalf("expected acctB to remain intact, got %+v (err=%v)", bMsg, err)
	}

	// PurgeWebMedia clears acctB's media files and media_proto while keeping the message row.
	purgeRes := cs.PurgeWebMedia()
	if purgeRes.FilesRemoved != 1 {
		t.Fatalf("expected 1 purged file, got %+v", purgeRes)
	}
	bMsg, err := cs.GetMessage("acctB", "ID-1")
	if err != nil || bMsg == nil {
		t.Fatalf("expected acctB row preserved after PurgeWebMedia, err=%v", err)
	}
	if bMsg.MediaPath != "" || len(bMsg.MediaProto) != 0 {
		t.Fatalf("expected acctB media path and media_proto cleared, got path=%q proto=%dB", bMsg.MediaPath, len(bMsg.MediaProto))
	}
}
