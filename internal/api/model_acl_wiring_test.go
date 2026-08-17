package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
	sdkaccess "github.com/router-for-me/CLIProxyAPI/v7/sdk/access"
)

// staticKeyProvider is a minimal access provider that accepts a fixed set of
// bearer keys and reports the matched key as the Principal, mirroring what
// internal/access/config_access does for config-file api keys.
type staticKeyProvider struct {
	keys map[string]struct{}
}

func (p *staticKeyProvider) Identifier() string { return "static-test-provider" }

func (p *staticKeyProvider) Authenticate(_ context.Context, r *http.Request) (*sdkaccess.Result, *sdkaccess.AuthError) {
	authz := strings.TrimSpace(r.Header.Get("Authorization"))
	key := strings.TrimSpace(strings.TrimPrefix(authz, "Bearer "))
	if key == "" {
		return nil, sdkaccess.NewNoCredentialsError()
	}
	if _, ok := p.keys[key]; !ok {
		return nil, sdkaccess.NewInvalidCredentialError()
	}
	return &sdkaccess.Result{Provider: p.Identifier(), Principal: key}, nil
}

// TestModelACL_WiredThroughRealAuthMiddleware guards the contract between the
// access middleware and the ACL middleware: the ACL reads the client api key
// from the gin context key that accessAuthMiddleware writes. Upstream renamed
// that key once already ("apiKey" -> "userApiKey"), which silently disabled
// enforcement because the unit tests installed the key by hand. This test goes
// through the real AuthMiddleware so a future rename fails loudly here.
func TestModelACL_WiredThroughRealAuthMiddleware(t *testing.T) {
	cfg := &config.Config{}
	cfg.APIKeys = []string{"sk-open", "sk-restricted"}
	cfg.SetAPIKeyPolicies([]config.APIKeyPolicy{
		{Key: "sk-restricted", AllowedModels: []string{"gpt-5.4"}},
	})

	manager := sdkaccess.NewManager()
	manager.SetProviders([]sdkaccess.Provider{&staticKeyProvider{keys: map[string]struct{}{
		"sk-open":       {},
		"sk-restricted": {},
	}}})

	router := gin.New()
	group := router.Group("/v1")
	group.Use(AuthMiddleware(manager))
	group.Use(ModelACLMiddleware(func() *config.Config { return cfg }))
	group.POST("/chat/completions", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})

	do := func(key, model string) int {
		body := `{"model":"` + model + `","messages":[{"role":"user","content":"hi"}]}`
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
		rr := httptest.NewRecorder()
		router.ServeHTTP(rr, req)
		return rr.Code
	}

	if got := do("sk-restricted", "minimax-m3"); got != http.StatusForbidden {
		t.Fatalf("restricted key on disallowed model: got %d, want %d (ACL not enforcing — is the access middleware context key still one of %v?)", got, http.StatusForbidden, clientAPIKeyContextKeys)
	}
	if got := do("sk-restricted", "gpt-5.4"); got != http.StatusOK {
		t.Fatalf("restricted key on allowed model: got %d, want %d", got, http.StatusOK)
	}
	if got := do("sk-open", "minimax-m3"); got != http.StatusOK {
		t.Fatalf("unrestricted key: got %d, want %d", got, http.StatusOK)
	}
	if got := do("sk-unknown", "gpt-5.4"); got != http.StatusUnauthorized {
		t.Fatalf("unknown key: got %d, want %d", got, http.StatusUnauthorized)
	}
}
