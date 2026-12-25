package center

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"testing"

	"github.com/fxamacker/cbor/v2"
)

// Exercise both WebAuthn ceremonies with a test-only authenticator and no OS keychain.
func TestPasskeyLifecycle(t *testing.T) {
	s := fixture(t)
	b, pass := testConsole(t, s)
	const settings = "/settings/passkey"
	const login = "/session/passkey"
	proof := jsonText(map[string]string{"password": pass})
	var options struct {
		PublicKey struct {
			Challenge              string
			User                   struct{ ID string }
			AuthenticatorSelection struct{ UserVerification, ResidentKey string }
			UserVerification       string
		}
	}
	b.call("POST", settings, `{"password":"bad"}`, 403, nil)
	b.call("POST", settings, proof, 200, &options)
	if a := options.PublicKey.AuthenticatorSelection; a.UserVerification != "required" || a.ResidentKey != "required" {
		t.Fatal("user verification and discoverable credential required")
	}
	enc := base64.RawURLEncoding.EncodeToString
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	id := []byte(token())
	handle := options.PublicKey.User.ID
	hash := sha256.Sum256([]byte("mesh.test"))
	marshal := func(v any) []byte {
		d, err := cbor.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	client := func(kind, origin string) []byte {
		return []byte(jsonText(map[string]string{"type": "webauthn." + kind, "challenge": options.PublicKey.Challenge, "origin": origin}))
	}
	body := func(response map[string]any) string {
		return jsonText(map[string]any{"credential": map[string]any{"id": enc(id), "rawId": enc(id), "type": "public-key", "response": response, "clientExtensionResults": map[string]any{}}})
	}
	data := append(hash[:], 0x45, 0, 0, 0, 0)
	data = append(data, make([]byte, 16)...)
	data = append(data, 0, byte(len(id)))
	data = append(data, id...)
	data = append(data, marshal(map[int]any{1: 1, 3: -8, -1: 6, -2: []byte(pub)})...)
	attestation := marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": data})
	b.call("PUT", settings, body(map[string]any{"clientDataJSON": enc(client("create", b.origin)), "attestationObject": enc(attestation)}), 204, nil)
	b.call("POST", settings, proof, 409, nil)
	b.call("DELETE", "/session", "", 204, nil)
	s = newServer(s.cfg, s.db, s.pin)
	b.h = s.web()
	var ss session
	b.call("GET", "/session", "", 200, &ss)
	if !ss.Passkey || ss.Auth {
		t.Fatal("expected anonymous passkey option after restart")
	}
	b.call("POST", login, `{}`, 403, nil)
	b.csrf = ss.CSRF
	b.call("POST", settings, proof, 401, nil)
	assertion := func(origin string, flags byte) string {
		clientData := client("get", origin)
		digest := sha256.Sum256(clientData)
		auth := append(hash[:], flags, 0, 0, 0, 1)
		signature := ed25519.Sign(priv, append(auth, digest[:]...))
		return body(map[string]any{"clientDataJSON": enc(clientData), "authenticatorData": enc(auth), "signature": enc(signature), "userHandle": handle})
	}
	b.call("POST", login, `{}`, 200, &options)
	if options.PublicKey.UserVerification != "required" {
		t.Fatal("login must require user verification")
	}
	b.call("PUT", login, assertion("https://other.test", 5), 403, nil)
	b.call("PUT", login, assertion(b.origin, 5), 409, nil)
	b.call("POST", login, `{}`, 200, &options)
	b.call("PUT", login, assertion(b.origin, 1), 403, nil)
	b.call("POST", login, `{}`, 200, &options)
	b.call("PUT", login, assertion(b.origin, 5), 200, &ss)
	if !ss.Auth || b.csrf == ss.CSRF {
		t.Fatal("expected authenticated session rotation")
	}
	b.csrf = ss.CSRF
	b.call("GET", "/nodes", "", 200, nil)
	b.call("DELETE", settings, `{"password":"bad"}`, 403, nil)
	b.call("DELETE", settings, proof, 204, nil)
	b.call("DELETE", "/session", "", 204, nil)
	ss = session{}
	b.call("GET", "/session", "", 200, &ss)
	if ss.Passkey {
		t.Fatal("passkey still advertised after removal")
	}
	b.csrf = ss.CSRF
	b.call("POST", login, `{}`, 409, nil)
	b.call("POST", "/session", proof, 200, nil)
}
