package webauth

import (
	"bytes"
	"context"
	"dfolan/internal/game/wire"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestOpenSSLRSAChunkedRoundTrip(t *testing.T) {
	kp, err := GenerateKeyPair(DefaultRSAKeyBits)
	if err != nil {
		t.Fatalf("GenerateKeyPair: %v", err)
	}
	// Larger than RSA_size - 11 (245 bytes) so multiple PKCS#1 v1.5 blocks are exercised.
	plain := bytes.Repeat([]byte{0x5a, 0x3c, 0x11, 0x7e}, 300)
	cipher, err := kp.EncryptPKCS1v15Chunked(plain)
	if err != nil {
		t.Fatalf("EncryptPKCS1v15Chunked: %v", err)
	}
	if len(cipher)%kp.Private.Size() != 0 {
		t.Fatalf("expected block-aligned RSA ciphertext")
	}
	got, err := kp.DecryptPKCS1v15Chunked(cipher)
	if err != nil {
		t.Fatalf("DecryptPKCS1v15Chunked: %v", err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("decrypted mismatch: got %d bytes want %d", len(got), len(plain))
	}
}

func TestGetPCSessionKeyHTTPAndLimit(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	srv, addr, err := ListenAndStart(ctx, "127.0.0.1:0", nil)
	if err != nil {
		t.Fatalf("ListenAndStart: %v", err)
	}
	baseURL := "http://" + addr

	// Normal request returns RSA-encrypted 1024-byte US100 key table.
	resp, err := http.Post(baseURL+"/GetPCSessionKey.php?account=tester", "text/plain", strings.NewReader("client_nonce=1"))
	if err != nil {
		t.Fatalf("POST /GetPCSessionKey.php: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d want 200", resp.StatusCode)
	}
	var issued IssuedSession
	if err := json.NewDecoder(resp.Body).Decode(&issued); err != nil {
		t.Fatalf("decode JSON: %v", err)
	}
	if issued.Account != "tester" || issued.Token == "" {
		t.Fatalf("unexpected issued session: %+v", issued)
	}
	cipher, err := base64.StdEncoding.DecodeString(issued.SessionKey)
	if err != nil {
		t.Fatalf("base64 decode: %v", err)
	}
	keys, err := srv.KeyPair().DecryptPKCS1v15Chunked(cipher)
	if err != nil {
		t.Fatalf("RSA decrypt session key: %v", err)
	}
	if err := wire.ValidateSessionKeys(keys); err != nil {
		t.Fatalf("invalid US100 key table: %v", err)
	}

	// Body > 0x1FFF bytes must be rejected with 413.
	oversize := bytes.Repeat([]byte("A"), MaxSessionKeyRequestBytes+10)
	respBig, err := http.Post(baseURL+"/GetPCSessionKey.php", "application/octet-stream", bytes.NewReader(oversize))
	if err != nil {
		t.Fatalf("POST oversize: %v", err)
	}
	respBig.Body.Close()
	if respBig.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for >0x1FFF body, got %d", respBig.StatusCode)
	}
}

func TestPruneSessionsLockedEvictsExpiredAndOverflow(t *testing.T) {
	srv, err := NewServer(nil)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	now := time.Now().UTC()
	srv.mu.Lock()
	srv.sessions["expired"] = IssuedSession{Token: "expired", IssuedAt: now.Add(-defaultSessionTTL - time.Minute)}
	for i := 0; i < maxIssuedSessions+5; i++ {
		tok := "tok-" + strconv.Itoa(i)
		srv.sessions[tok] = IssuedSession{Token: tok, IssuedAt: now.Add(time.Duration(i) * time.Millisecond)}
	}
	srv.pruneSessionsLocked(now.Add(maxIssuedSessions * time.Millisecond))
	_, hasExpired := srv.sessions["expired"]
	remaining := len(srv.sessions)
	srv.mu.Unlock()

	if hasExpired {
		t.Fatalf("expected expired session to be pruned")
	}
	if remaining >= maxIssuedSessions {
		t.Fatalf("expected remaining sessions < %d after prune, got %d", maxIssuedSessions, remaining)
	}
}
