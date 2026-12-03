package transport

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"time"

	"github.com/mc373906408/codex-mobile-bridge-server/internal/store"
)

type WebCredential struct {
	Scope      string `json:"scope"`
	Generation int64  `json:"generation"`
	Account    string `json:"account"`
	Gateway    string `json:"gateway"`
	Session    string `json:"session"`
	Expires    int64  `json:"expires"`
}

func WebToken(s *store.Store, scope store.TransportScope) (string, error) {
	data, err := json.Marshal(WebCredential{scope.ID, scope.Generation, scope.AccountID, scope.GatewayID, scope.WebSessionID, time.Now().Add(5 * time.Minute).Unix()})
	if err != nil {
		return "", err
	}
	data, err = s.Vault.Seal("vnt-web-admission-v1", data)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(data), nil
}
func AuthenticateWeb(ctx context.Context, s *store.Store, token string) (store.TransportScope, error) {
	data, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return store.TransportScope{}, store.ErrDenied
	}
	data, err = s.Vault.Open("vnt-web-admission-v1", data)
	if err != nil {
		return store.TransportScope{}, store.ErrDenied
	}
	var c WebCredential
	if json.Unmarshal(data, &c) != nil || c.Expires <= time.Now().Unix() {
		return store.TransportScope{}, store.ErrDenied
	}
	scope, err := s.WebTransport(ctx, c.Gateway, c.Session, c.Account)
	if err == nil && (scope.ID != c.Scope || scope.Generation != c.Generation) {
		err = store.ErrDenied
	}
	return scope, err
}
func Settings(scope store.TransportScope, origin, credential string) map[string]any {
	return map[string]any{"scope_id": scope.ID, "generation": scope.Generation, "role": scope.Role, "node": scope.Node, "peer": scope.Peer, "group": scope.Group, "secret": scope.Secret, "service": scope.Service, "server": origin, "credential": credential}
}
