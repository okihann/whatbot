package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"bot/types"
)

var (
	serverMu     sync.Mutex
	httpServer   *http.Server
	serverCancel context.CancelFunc
	serverMount  func(mux *http.ServeMux)
	modelsOnce   sync.Once
)

// SetServerMount registers the extra route mounter (e.g. the WhatsApp Web UI)
// used whenever StartWebServer starts the HTTP server.
func SetServerMount(mount func(mux *http.ServeMux)) {
	serverMu.Lock()
	serverMount = mount
	serverMu.Unlock()
}

func buildServerMux(mount func(mux *http.ServeMux)) *http.ServeMux {
	mux := http.NewServeMux()

	mux.HandleFunc("/v1/models", authMiddleware(handleGetModels))
	mux.HandleFunc("/v1/chat/completions", authMiddleware(handleChat))

	// Serve workspace files for download
	fileServer := http.FileServer(http.Dir(WorkspaceDir))
	mux.Handle("/files/", http.StripPrefix("/files/", fileServer))

	// Direct upload endpoint into sandbox workspace
	mux.HandleFunc("/upload", authMiddleware(handleFileUpload))
	mux.HandleFunc("/v1/upload", authMiddleware(handleFileUpload)) // fallback

	if mount != nil {
		mount(mux)
	}
	return mux
}

// StartWebServer starts the toggleable HTTP + WhatsApp Web server on AppConfig.ServerPort.
// Returns an error if the server is already running or the port cannot be bound.
func StartWebServer() error {
	serverMu.Lock()
	if httpServer != nil {
		addr := httpServer.Addr
		serverMu.Unlock()
		return fmt.Errorf("web server is already running on %s", addr)
	}
	mount := serverMount
	addr := AppConfig.ServerPort
	if addr == "" {
		addr = ":8080"
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		serverMu.Unlock()
		return fmt.Errorf("failed to listen on %s: %w", addr, err)
	}

	baseCtx, baseCancel := context.WithCancel(context.Background())
	srv := &http.Server{
		Addr:    addr,
		Handler: buildServerMux(mount),
		BaseContext: func(net.Listener) context.Context {
			return baseCtx
		},
	}

	httpServer = srv
	serverCancel = baseCancel
	serverMu.Unlock()

	log.Printf("🌐 [SERVER] HTTP + WhatsApp Web Server started on port %s...\n", addr)

	modelsOnce.Do(func() {
		go RefreshModels()
	})

	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("⚠️ [SERVER] HTTP server stopped unexpectedly: %v\n", err)
		}
		serverMu.Lock()
		if httpServer == srv {
			httpServer = nil
			if serverCancel != nil {
				serverCancel()
				serverCancel = nil
			}
		}
		serverMu.Unlock()
	}()

	return nil
}

// StopWebServer gracefully shuts down the running HTTP + WhatsApp Web server
// and terminates any active SSE streams so the port is released immediately.
func StopWebServer() error {
	serverMu.Lock()
	srv := httpServer
	cancel := serverCancel
	httpServer = nil
	serverCancel = nil
	serverMu.Unlock()

	if srv == nil {
		return nil
	}

	// Cancel base context first so long-lived SSE connections (/api/wa/events) exit immediately.
	if cancel != nil {
		cancel()
	}

	ctx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()

	err := srv.Shutdown(ctx)
	if err != nil {
		_ = srv.Close()
	}
	log.Println("🔒 [SERVER] HTTP + WhatsApp Web Server stopped.")
	return err
}

// IsWebServerRunning reports whether the HTTP + WhatsApp Web server is currently listening.
func IsWebServerRunning() bool {
	serverMu.Lock()
	defer serverMu.Unlock()
	return httpServer != nil
}

func StartServer() {
	StartServerWithExtra(nil)
}

// StartServerWithExtra registers extra routes and starts the HTTP server on AppConfig.ServerPort.
func StartServerWithExtra(mount func(mux *http.ServeMux)) {
	SetServerMount(mount)
	if err := StartWebServer(); err != nil {
		log.Printf("⚠️ [SERVER] %v\n", err)
	}
}

func authMiddleware(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")

		if r.Method == "OPTIONS" {
			w.WriteHeader(http.StatusOK)
			return
		}

		authHeader := r.Header.Get("Authorization")
		token := strings.TrimPrefix(authHeader, "Bearer ")

		// If a server secret exists, enforce it
		if AppConfig.ServerSecret != "" && token != AppConfig.ServerSecret {
			http.Error(w, `{"error": {"message": "Unauthorized"}}`, http.StatusUnauthorized)
			return
		}

		next(w, r)
	}
}

func handleFileUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	file, header, err := r.FormFile("file")
	if err != nil {
		http.Error(w, "Failed to read file", http.StatusBadRequest)
		return
	}
	defer file.Close()

	safeFilename := filepath.Base(header.Filename)
	targetPath := filepath.Join(WorkspaceDir, safeFilename)

	out, err := os.Create(targetPath)
	if err != nil {
		http.Error(w, "Failed to save file", http.StatusInternalServerError)
		return
	}
	defer out.Close()

	io.Copy(out, file)

	log.Printf("📁 [FILE UPLOAD] Uploaded '%s' to sandbox.\n", safeFilename)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{
		"filename": safeFilename,
		"file_url": fmt.Sprintf("/files/%s", safeFilename),
		"status":   "success",
	})
}

func handleGetModels(w http.ResponseWriter, r *http.Request) {
	cacheMu.RLock()
	defer cacheMu.RUnlock()

	var data []types.Model
	now := time.Now().Unix()

	for name := range modelCache {
		data = append(data, types.Model{
			ID:      name,
			Object:  "model",
			Created: now,
			OwnedBy: "custom-provider",
		})
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(types.ModelList{Object: "list", Data: data})
}

func handleChat(w http.ResponseWriter, r *http.Request) {
	var req types.OpenAIChatRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, `{"error": {"message": "Invalid JSON"}}`, http.StatusBadRequest)
		return
	}

	// Use tools from request if provided; otherwise fall back to defaults
	var tools interface{}
	if req.Tools != nil {
		tools = req.Tools
	} else {
		// Existing default tools (backward compatibility)
		defaultTools := []interface{}{RunCommandTool, UnzipTool}
		if req.WebSearchEnabled {
			defaultTools = append(defaultTools, WebSearchTool)
		}
		tools = defaultTools
	}

	session := &types.AISession{
		ID:       "web-client-session",
		Model:    req.Model,
		Messages: req.Messages,
		Tools:    tools,
	}

	if req.ThinkEnabled {
		systemMsg := types.ChatMessage{
			Role:    "system",
			Content: "You are in deep-think mode. Think step by step, reason carefully, and provide a detailed answer.",
		}
		session.Messages = append([]types.ChatMessage{systemMsg}, session.Messages...)
	}

	var processBuilder strings.Builder
	var searchOutputBuilder strings.Builder

	// GenerateAIResponseWithTrace now returns a ChatMessage (may include ToolCalls)
	assistantMsg, err := GenerateAIResponseWithTrace(session, &processBuilder, &searchOutputBuilder)
	if err != nil {
		http.Error(w, fmt.Sprintf(`{"error": {"message": "%s"}}`, err.Error()), http.StatusInternalServerError)
		return
	}

	// Embed process and search output into the assistant message content
	var finalContent strings.Builder
	if processBuilder.Len() > 0 {
		finalContent.WriteString("<process>")
		finalContent.WriteString(processBuilder.String())
		finalContent.WriteString("</process>\n")
	}
	if searchOutputBuilder.Len() > 0 {
		finalContent.WriteString("<search_output>")
		finalContent.WriteString(searchOutputBuilder.String())
		finalContent.WriteString("</search_output>\n")
	}
	finalContent.WriteString(assistantMsg.Content)

	// Update assistant message content with embedded process/search
	assistantMsg.Content = finalContent.String()

	timestamp := time.Now().Unix()
	baseID := fmt.Sprintf("chatcmpl-%d", timestamp)

	resp := types.OpenAIChatResponse{
		ID:      baseID,
		Object:  "chat.completion",
		Created: timestamp,
		Model:   req.Model,
		Choices: []types.OpenAIChoice{
			{
				Index:        0,
				Message:      assistantMsg,
				FinishReason: "stop",
			},
		},
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}
