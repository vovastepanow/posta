package web

import (
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestProxyImportPublicKey(t *testing.T) {
	dir := t.TempDir()
	handler, err := proxyImportPublicKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	read := func(h http.HandlerFunc) map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		h(w, httptest.NewRequest(http.MethodGet, "/proxy-import-key", nil))
		if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("unexpected public key response: %d", w.Code)
		}
		var payload map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
			t.Fatal(err)
		}
		return payload
	}
	first := read(handler)
	public, _ := first["public_key"].(string)
	block, rest := pem.Decode([]byte(public))
	if block == nil || block.Type != "PUBLIC KEY" || len(rest) != 0 {
		t.Fatal("expected only a public key")
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	key, ok := parsed.(*rsa.PublicKey)
	if !ok || key.N.BitLen() != 3072 {
		t.Fatal("unexpected RSA key")
	}
	hash := sha256.Sum256(block.Bytes)
	if first["sha256"] != hex.EncodeToString(hash[:]) {
		t.Fatal("fingerprint mismatch")
	}
	path := filepath.Join(dir, ".proxy-import-v1", "private.pem")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatal("private key permissions")
	}
	secondHandler, err := proxyImportPublicKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	if read(secondHandler)["public_key"] != public {
		t.Fatal("key changed on restart")
	}
	w := httptest.NewRecorder()
	handler(w, httptest.NewRequest(http.MethodPost, "/proxy-import-key", nil))
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatal("write method accepted")
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := proxyImportPublicKey(dir); err == nil {
		t.Fatal("insecure key permissions accepted")
	}
}

func TestProxyImportExternalDataDir(t *testing.T) {
	root := t.TempDir()
	external := t.TempDir()
	if !proxyImportExternalDataDir(root, external) {
		t.Fatal("external directory rejected")
	}
	if proxyImportExternalDataDir(root, root) {
		t.Fatal("repository accepted")
	}
	inside := filepath.Join(root, "data")
	if err := os.Mkdir(inside, 0o700); err != nil {
		t.Fatal(err)
	}
	if proxyImportExternalDataDir(root, inside) {
		t.Fatal("directory within repository accepted")
	}
}
