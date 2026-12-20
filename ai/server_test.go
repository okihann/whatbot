package ai

import (
	"fmt"
	"net"
	"net/http"
	"testing"
)

func getFreePort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to allocate free port: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func TestWebServerToggleLifecycle(t *testing.T) {
	prevPort := AppConfig.ServerPort
	defer func() {
		_ = StopWebServer()
		SetServerMount(nil)
		AppConfig.ServerPort = prevPort
	}()

	addr := getFreePort(t)
	AppConfig.ServerPort = addr

	SetServerMount(func(mux *http.ServeMux) {
		mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
		})
	})

	if IsWebServerRunning() {
		t.Fatal("expected web server to start OFF")
	}

	// Turn ON
	if err := StartWebServer(); err != nil {
		t.Fatalf("StartWebServer failed: %v", err)
	}
	if !IsWebServerRunning() {
		t.Fatal("expected IsWebServerRunning() == true after StartWebServer")
	}

	resp, err := http.Get(fmt.Sprintf("http://%s/healthz", addr))
	if err != nil {
		t.Fatalf("GET /healthz failed while server ON: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
	}

	// Second start should fail cleanly
	if err := StartWebServer(); err == nil {
		t.Fatal("expected error when starting an already-running web server")
	}

	// Turn OFF
	if err := StopWebServer(); err != nil {
		t.Fatalf("StopWebServer failed: %v", err)
	}
	if IsWebServerRunning() {
		t.Fatal("expected IsWebServerRunning() == false after StopWebServer")
	}

	// Should refuse connections now
	if _, err := http.Get(fmt.Sprintf("http://%s/healthz", addr)); err == nil {
		t.Fatal("expected connection error after StopWebServer")
	}

	// Turn back ON on the same port
	if err := StartWebServer(); err != nil {
		t.Fatalf("second StartWebServer failed: %v", err)
	}
	if !IsWebServerRunning() {
		t.Fatal("expected IsWebServerRunning() == true after restart")
	}
}
