package handlers

import (
	"testing"

	"bot/ai"
	"bot/types"
)

func TestRequiresWebCommandAvailability(t *testing.T) {
	origPort := ai.AppConfig.ServerPort
	ai.AppConfig.ServerPort = "127.0.0.1:0"
	defer func() {
		_ = ai.StopWebServer()
		ai.AppConfig.ServerPort = origPort
	}()

	_ = ai.StopWebServer()

	normalCmd := types.Command{Name: "ping", RequiresWeb: false}
	webCmd := types.Command{Name: "snake", RequiresWeb: true}

	if !IsCommandAvailable(normalCmd) {
		t.Fatal("expected normal command to be available when web is OFF")
	}
	if IsCommandAvailable(webCmd) {
		t.Fatal("expected RequiresWeb command to be disabled when web is OFF")
	}

	if err := ai.StartWebServer(); err != nil {
		t.Fatalf("StartWebServer: %v", err)
	}
	if !IsCommandAvailable(webCmd) {
		t.Fatal("expected RequiresWeb command to be enabled when web is ON")
	}

	if err := ai.StopWebServer(); err != nil {
		t.Fatalf("StopWebServer: %v", err)
	}
	if IsCommandAvailable(webCmd) {
		t.Fatal("expected RequiresWeb command to be disabled again after StopWebServer")
	}
}
