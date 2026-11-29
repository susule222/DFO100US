package webauth

import (
	"context"
	"crypto/rand"
	"dfolan/internal/game/wire"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// MaxSessionKeyRequestBytes matches the US100 HTTP /GetPCSessionKey.php 0x1FFF limit.
const MaxSessionKeyRequestBytes = 0x1FFF

// IssuedSession represents a short-lived PC session key grant.
type IssuedSession struct {
	Token      string    `json:"token"`
	Account    string    `json:"account"`
	SessionKey string    `json:"session_key_b64"`
	IssuedAt   time.Time `json:"issued_at"`
}

// Server provides HTTP /GetPCSessionKey.php session key issuance and RSA key export.
type Server struct {
	keys *KeyPair
	http *http.Server

	mu       sync.RWMutex
	sessions map[string]IssuedSession
}

// NewServer constructs a webauth HTTP server with a fresh or provided RSA KeyPair.
func NewServer(keys *KeyPair) (*Server, error) {
	if keys == nil {
		var err error
		keys, err = GenerateKeyPair(DefaultRSAKeyBits)
		if err != nil {
			return nil, err
		}
	}
	s := &Server{
		keys:     keys,
		sessions: make(map[string]IssuedSession),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/GetPCSessionKey.php", s.handleGetPCSessionKey)
	mux.HandleFunc("/healthz", s.handleHealth)
	s.http = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	return s, nil
}

// ListenAndStart binds tcp4 addr and runs the webauth HTTP server in background.
func ListenAndStart(ctx context.Context, addr string, keys *KeyPair) (*Server, string, error) {
	ln, err := net.Listen("tcp4", addr)
	if err != nil {
		return nil, "", err
	}
	s, err := NewServer(keys)
	if err != nil {
		_ = ln.Close()
		return nil, "", err
	}
	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = s.http.Shutdown(shutCtx)
	}()
	go func() {
		err := s.http.Serve(ln)
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			_ = err
		}
	}()
	return s, ln.Addr().String(), nil
}

// KeyPair returns the RSA key pair used by the server.
func (s *Server) KeyPair() *KeyPair {
	return s.keys
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	count := len(s.sessions)
	s.mu.RUnlock()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok":       true,
		"sessions": count,
	})
}

func (s *Server) handleGetPCSessionKey(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("pubkey") == "1" {
		pemBytes, err := s.keys.PublicPEM()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/x-pem-file")
		_, _ = w.Write(pemBytes)
		return
	}

	if r.ContentLength > MaxSessionKeyRequestBytes {
		http.Error(w, "request exceeds 0x1FFF limit", http.StatusRequestEntityTooLarge)
		return
	}
	limited := io.LimitReader(r.Body, MaxSessionKeyRequestBytes+1)
	body, err := io.ReadAll(limited)
	if err != nil {
		http.Error(w, "read body failed", http.StatusBadRequest)
		return
	}
	if len(body) > MaxSessionKeyRequestBytes {
		http.Error(w, "request exceeds 0x1FFF limit", http.StatusRequestEntityTooLarge)
		return
	}

	account := strings.TrimSpace(r.URL.Query().Get("account"))
	if account == "" {
		account = strings.TrimSpace(r.FormValue("account"))
	}
	if account == "" {
		account = strings.TrimSpace(string(body))
	}
	if account == "" {
		account = "default"
	}

	sessionBytes, err := wire.GenerateSessionKeys()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	cipher, err := s.keys.EncryptPKCS1v15Chunked(sessionBytes)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	var tokRaw [16]byte
	_, _ = rand.Read(tokRaw[:])
	token := hex.EncodeToString(tokRaw[:])
	issued := IssuedSession{
		Token:      token,
		Account:    account,
		SessionKey: base64.StdEncoding.EncodeToString(cipher),
		IssuedAt:   time.Now().UTC(),
	}
	s.mu.Lock()
	s.sessions[token] = issued
	s.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(issued)
}
