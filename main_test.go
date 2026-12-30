package main

import (
	"testing"

	"go.mau.fi/whatsmeow/proto/waCompanionReg"
	"go.mau.fi/whatsmeow/proto/waWa6"
	"go.mau.fi/whatsmeow/store"
)

func TestApplyCompanionProfileKeepsConsistentWebBasePayload(t *testing.T) {
	// Android companion profile must NOT mutate BaseClientPayload to an inconsistent
	// ANDROID UserAgent + nil WebInfo while keeping whatsmeow's Web 2.3000.x BuildHash.
	applyCompanionProfile("android")

	if store.BaseClientPayload == nil || store.BaseClientPayload.UserAgent == nil {
		t.Fatalf("expected non-nil BaseClientPayload and UserAgent")
	}
	if got := store.BaseClientPayload.UserAgent.GetPlatform(); got != waWa6.ClientPayload_UserAgent_WEB {
		t.Fatalf("android companion profile mutated UserAgent.Platform to %v, want WEB to match whatsmeow BuildHash", got)
	}
	if store.BaseClientPayload.WebInfo == nil {
		t.Fatalf("android companion profile cleared WebInfo; expected WebInfo preserved")
	}
	if store.DeviceProps == nil {
		t.Fatalf("expected non-nil DeviceProps")
	}
	if got := store.DeviceProps.GetPlatformType(); got != waCompanionReg.DeviceProps_ANDROID_PHONE {
		t.Fatalf("android companion DeviceProps.PlatformType = %v, want ANDROID_PHONE", got)
	}
	if got := store.DeviceProps.GetHistorySyncConfig().GetSupportMessageAssociation(); !got {
		t.Fatalf("expected SupportMessageAssociation=true in HistorySyncConfig")
	}
	if got := store.DeviceProps.GetHistorySyncConfig().GetFullSyncDaysLimit(); got != 30 {
		t.Fatalf("expected FullSyncDaysLimit=30, got %d", got)
	}

	// Switching to standard Web (Chrome) companion must restore CHROME cleanly.
	applyCompanionProfile("web")
	if got := store.DeviceProps.GetPlatformType(); got != waCompanionReg.DeviceProps_CHROME {
		t.Fatalf("web companion DeviceProps.PlatformType = %v, want CHROME", got)
	}
	if got := store.BaseClientPayload.UserAgent.GetPlatform(); got != waWa6.ClientPayload_UserAgent_WEB {
		t.Fatalf("web companion UserAgent.Platform = %v, want WEB", got)
	}
	if got := store.DeviceProps.GetHistorySyncConfig().GetSupportMessageAssociation(); !got {
		t.Fatalf("expected SupportMessageAssociation=true in web HistorySyncConfig")
	}
}

func TestConfiguredPairingModeOverrideIsOneShot(t *testing.T) {
	companionProfileMu.Lock()
	nextPairModeOverride = "web"
	companionProfileMu.Unlock()

	if got := configuredPairingMode(); got != "web" {
		t.Fatalf("expected one-shot override web, got %q", got)
	}
	// Second call should fall back to config/default ("auto" when no override set).
	companionProfileMu.Lock()
	if nextPairModeOverride != "" {
		companionProfileMu.Unlock()
		t.Fatalf("expected nextPairModeOverride to be cleared after consumption")
	}
	companionProfileMu.Unlock()
}
